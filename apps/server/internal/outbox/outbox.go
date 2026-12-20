// Package outbox 提供业务数据库侧的事务内事实登记与提交后异步投递参考实现。
// 关键约束：业务事务内只写本地 outbox 表，绝不调用 Pulse HTTP；提交后由独立 worker 投递。
package outbox

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	StatusPending   = "pending"
	StatusDelivered = "delivered"
	StatusDropped   = "dropped"
	StatusFailed    = "failed"
)

type Fact struct {
	ID            uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	OperationID   uuid.UUID  `gorm:"type:uuid;uniqueIndex:outbox_operation_unique" json:"operation_id"`
	FactType      string     `gorm:"uniqueIndex:outbox_operation_unique" json:"fact_type"`
	EventID       uuid.UUID  `gorm:"type:uuid" json:"event_id"`
	EventVersion  int        `json:"event_version"`
	SubjectRef    string     `json:"subject_ref"`
	OccurredAt    time.Time  `json:"occurred_at"`
	Properties    []byte     `gorm:"type:jsonb" json:"properties"`
	Status        string     `json:"status"`
	Attempts      int        `json:"attempts"`
	NextAttemptAt *time.Time `json:"next_attempt_at,omitempty"`
	DeliveredAt   *time.Time `json:"delivered_at,omitempty"`
	ExpiresAt     time.Time  `json:"expires_at"`
	LastError     *string    `json:"last_error,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func (Fact) TableName() string { return "outbox_facts" }

// EnsureSchema 在业务数据库创建 outbox 表；生产由业务仓库迁移管理，测试/示例可用此函数初始化。
func (s *Store) EnsureSchema() error {
	return s.DB.Exec(`
CREATE TABLE IF NOT EXISTS outbox_facts (
  id uuid PRIMARY KEY,
  operation_id uuid NOT NULL,
  fact_type text NOT NULL,
  event_id uuid NOT NULL,
  event_version integer NOT NULL DEFAULT 1,
  subject_ref text NOT NULL,
  occurred_at timestamptz NOT NULL,
  properties jsonb NOT NULL DEFAULT '{}'::jsonb,
  status text NOT NULL DEFAULT 'pending',
  attempts integer NOT NULL DEFAULT 0,
  next_attempt_at timestamptz,
  delivered_at timestamptz,
  expires_at timestamptz NOT NULL,
  last_error text,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (operation_id, fact_type)
);
CREATE INDEX IF NOT EXISTS outbox_facts_ready_idx ON outbox_facts(status, next_attempt_at, expires_at);`).Error
}

type Store struct {
	DB *gorm.DB
}

func NewStore(db *gorm.DB) *Store { return &Store{DB: db} }

// EnqueueTx 必须在业务数据变更的同一数据库事务内调用。
// 同一 operation_id + fact_type 仅登记一次；event_id 在创建时固定，重试投递始终复用同一 event_id。
func (s *Store) EnqueueTx(tx *gorm.DB, fact Fact) (*Fact, bool, error) {
	if tx == nil {
		return nil, false, errors.New("outbox: EnqueueTx requires transaction; never call Pulse inside business transaction")
	}
	if fact.OperationID == uuid.Nil {
		return nil, false, errors.New("outbox: operation_id required")
	}
	if fact.EventID == uuid.Nil {
		fact.EventID = uuid.New()
	}
	if fact.ID == uuid.Nil {
		fact.ID = uuid.New()
	}
	if fact.FactType == "" {
		return nil, false, errors.New("outbox: fact_type required")
	}
	if !strings.HasPrefix(fact.SubjectRef, "subj_") && len(fact.SubjectRef) < 8 {
		return nil, false, errors.New("outbox: verified subject_ref required")
	}
	now := time.Now().UTC()
	if fact.OccurredAt.IsZero() {
		fact.OccurredAt = now
	}
	if fact.EventVersion <= 0 {
		fact.EventVersion = 1
	}
	if len(fact.Properties) == 0 {
		fact.Properties = []byte(`{"operation_id":"` + fact.OperationID.String() + `"}`)
	}
	fact.Status = StatusPending
	fact.Attempts = 0
	fact.CreatedAt = now
	fact.UpdatedAt = now
	fact.ExpiresAt = now.Add(7 * 24 * time.Hour)

	var existing Fact
	err := tx.Where("operation_id = ? AND fact_type = ?", fact.OperationID, fact.FactType).First(&existing).Error
	if err == nil {
		return &existing, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}
	if err := tx.Create(&fact).Error; err != nil {
		// 并发重复登记按幂等处理。
		var again Fact
		if e2 := tx.Where("operation_id = ? AND fact_type = ?", fact.OperationID, fact.FactType).First(&again).Error; e2 == nil {
			return &again, false, nil
		}
		return nil, false, err
	}
	return &fact, true, nil
}

type Deliverer struct {
	Store     *Store
	BaseURL   string
	ServerKey string
	Client    *http.Client
	AppVersion string
	AppBuild   string
}

type DeliveryStats struct {
	Delivered int `json:"delivered"`
	Dropped   int `json:"dropped"`
	Retried   int `json:"retried"`
	Expired   int `json:"expired"`
}

type batchResponse struct {
	Results []struct {
		Index  int    `json:"index"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"results"`
}

// Deliver 投递到期的 pending 事实：200 逐条确认后标记 delivered；永久拒绝或过期丢弃；
// 网络/5xx/429 按退避重试，超过 7 天转脱敏计数并停止重放。
func (d *Deliverer) Deliver(ctx context.Context, now time.Time, limit int) (DeliveryStats, error) {
	var stats DeliveryStats
	if limit <= 0 {
		limit = 50
	}
	client := d.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	var facts []Fact
	err := d.Store.DB.Where("status IN ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?)",
		[]string{StatusPending, StatusFailed}, now.UTC()).
		Order("created_at ASC").Limit(limit).Find(&facts).Error
	if err != nil {
		return stats, err
	}
	for i := range facts {
		f := &facts[i]
		select {
		case <-ctx.Done():
			return stats, ctx.Err()
		default:
		}
		if !f.ExpiresAt.After(now.UTC()) {
			d.drop(f, "expired", now)
			stats.Expired++
			stats.Dropped++
			continue
		}
		status, reason, retryAfter, err := d.sendOne(ctx, client, f, now)
		if err != nil {
			d.retry(f, "network", 0, now)
			stats.Retried++
			continue
		}
		switch status {
		case http.StatusOK:
			var br batchResponse
			if json.Unmarshal(reason, &br) != nil || len(br.Results) == 0 {
				d.retry(f, "malformed_response", 0, now)
				stats.Retried++
				continue
			}
			res := br.Results[0]
			if res.Status == "accepted" || res.Status == "duplicated" {
				delivered := now.UTC()
				_ = d.Store.DB.Model(&Fact{}).Where("id = ?", f.ID).Updates(map[string]any{
					"status": StatusDelivered, "delivered_at": delivered, "next_attempt_at": nil, "updated_at": delivered,
				}).Error
				stats.Delivered++
			} else if res.Status == "rejected" {
				d.drop(f, "rejected:"+res.Reason, now)
				stats.Dropped++
			} else {
				d.retry(f, "unknown_status", 0, now)
				stats.Retried++
			}
		case http.StatusTooManyRequests:
			d.retry(f, "rate_limited", retryAfter, now)
			stats.Retried++
		case http.StatusUnauthorized, http.StatusForbidden:
			d.retry(f, "unauthorized", 60*time.Second, now)
			stats.Retried++
		case http.StatusRequestEntityTooLarge:
			d.drop(f, "payload_too_large", now)
			stats.Dropped++
		case http.StatusBadRequest, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
			d.drop(f, "envelope_rejected", now)
			stats.Dropped++
		default:
			if status >= 500 || status == http.StatusRequestTimeout {
				d.retry(f, fmt.Sprintf("http_%d", status), retryAfter, now)
				stats.Retried++
			} else {
				d.retry(f, fmt.Sprintf("http_%d", status), 0, now)
				stats.Retried++
			}
		}
	}
	return stats, nil
}

func (d *Deliverer) sendOne(ctx context.Context, client *http.Client, f *Fact, now time.Time) (int, []byte, time.Duration, error) {
	props := map[string]any{}
	if len(f.Properties) > 0 {
		_ = json.Unmarshal(f.Properties, &props)
	}
	if _, ok := props["operation_id"]; !ok {
		props["operation_id"] = f.OperationID.String()
	}
	event := map[string]any{
		"event_id":      f.EventID.String(),
		"event_version": f.EventVersion,
		"subject_ref":   f.SubjectRef,
		"event":         f.FactType,
		"type":          "track",
		"occurred_at":   f.OccurredAt.UTC().Format(time.RFC3339),
		"properties":    props,
	}
	appVersion := d.AppVersion
	if appVersion == "" {
		appVersion = "1.0.0"
	}
	appBuild := d.AppBuild
	if appBuild == "" {
		appBuild = "1"
	}
	body, _ := json.Marshal(map[string]any{
		"schema_version": 1,
		"batch_id":       uuid.NewString(),
		"sent_at":        now.UTC().Format(time.RFC3339),
		"context": map[string]any{
			"sdk": map[string]string{"name": "pulse_http", "version": "1.0.0"},
			"app": map[string]string{"version": appVersion, "build": appBuild},
		},
		"events": []any{event},
	})
	expires := now.Add(10 * time.Second)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(expires) {
		expires = deadline
	}
	reqCtx, cancel := context.WithDeadline(ctx, expires)
	defer cancel()
	url := strings.TrimRight(d.BaseURL, "/") + "/v1/batch"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, strings.NewReader(string(body)))
	if err != nil {
		return 0, nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Pulse-Key", d.ServerKey)
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var retryAfter time.Duration
	if rawHeader := resp.Header.Get("Retry-After"); rawHeader != "" {
		if secs, err := strconv.Atoi(strings.TrimSpace(rawHeader)); err == nil && secs > 0 {
			retryAfter = time.Duration(secs) * time.Second
		}
	}
	return resp.StatusCode, raw, retryAfter, nil
}

func (d *Deliverer) drop(f *Fact, reason string, now time.Time) {
	_ = d.Store.DB.Model(&Fact{}).Where("id = ?", f.ID).Updates(map[string]any{
		"status": StatusDropped, "last_error": reason, "next_attempt_at": nil, "updated_at": now.UTC(),
	}).Error
}

func (d *Deliverer) retry(f *Fact, reason string, retryAfter time.Duration, now time.Time) {
	attempts := f.Attempts + 1
	if retryAfter <= 0 {
		seconds := 2 << min(attempts-1, 9) // 2s 起指数退避，上限约 17 分钟
		if seconds > 900 {
			seconds = 900
		}
		retryAfter = time.Duration(seconds) * time.Second
	}
	next := now.UTC().Add(retryAfter)
	if !f.ExpiresAt.After(now.UTC()) {
		d.drop(f, "expired", now)
		return
	}
	_ = d.Store.DB.Model(&Fact{}).Where("id = ?", f.ID).Updates(map[string]any{
		"status": StatusFailed, "attempts": attempts, "next_attempt_at": next,
		"last_error": reason, "updated_at": now.UTC(),
	}).Error
}

// EqualToken 比较下载/演示凭据摘要（常量时间）。
func EqualToken(hashHex, token string) bool {
	sum := sha256.Sum256([]byte(token))
	expected, err := hex.DecodeString(hashHex)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(sum[:], expected) == 1
}
