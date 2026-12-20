package ingest

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"pulse/apps/server/internal/config"
	"pulse/apps/server/internal/httpapi"
	"pulse/apps/server/internal/privacy"
	"pulse/apps/server/internal/registry"
	"pulse/apps/server/internal/storage"
)

type Handler struct {
	DB      *gorm.DB
	Cfg     *config.Config
	Limiter *RateLimiter
}

func NewHandler(db *gorm.DB, cfg *config.Config) *Handler {
	return &Handler{DB: db, Cfg: cfg, Limiter: NewRateLimiter(cfg.Ingest.RateLimitPerMinute)}
}

func (h *Handler) RegisterPublic(r *gin.Engine) {
	r.POST("/v1/batch", h.handle(false))
	r.POST("/v1/capture", h.handle(true))
}

var (
	errPayloadTooLarge = errors.New("payload too large")
)

func readBody(c *gin.Context, maxBytes int64) ([]byte, error) {
	ct := c.GetHeader("Content-Type")
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil || (mt != "application/json" && !strings.HasSuffix(mt, "+json")) {
		return nil, errUnsupportedMediaType
	}
	encoding := strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Encoding")))
	var reader io.Reader = c.Request.Body
	if encoding == "gzip" {
		// 压缩前传输体限 512 KiB。
		compressed := http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes+1)
		gz, err := gzip.NewReader(compressed)
		if err != nil {
			return nil, errInvalidEncoding
		}
		defer gz.Close()
		reader = gz
	} else if encoding != "" && encoding != "identity" {
		return nil, errUnsupportedEncoding
	}
	// 流式读取解压后 JSON，最多 maxBytes+1 字节判断超限。
	data, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, errPayloadTooLarge
		}
		if encoding == "gzip" && strings.Contains(err.Error(), "too large") {
			return nil, errPayloadTooLarge
		}
		if encoding == "gzip" {
			return nil, errInvalidEncoding
		}
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errPayloadTooLarge
	}
	return data, nil
}

var (
	errUnsupportedMediaType = errors.New("unsupported media type")
	errUnsupportedEncoding  = errors.New("unsupported encoding")
	errInvalidEncoding      = errors.New("invalid encoding")
)

func (h *Handler) handle(capture bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		now := time.Now().UTC()
		key, err := storage.LookupAPIKey(h.DB, c.GetHeader("X-Pulse-Key"), "")
		if err != nil {
			httpapi.Error(c, http.StatusUnauthorized, "invalid_key", "采集 Key 无效或已停用")
			return
		}
		allowed, retryAfter := h.Limiter.Allow(key.ID.String())
		if !allowed {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
			httpapi.Error(c, http.StatusTooManyRequests, "rate_limited", "请求过于频繁，请稍后重试")
			return
		}
		body, err := readBody(c, int64(512*1024))
		if err != nil {
			switch {
			case errors.Is(err, errUnsupportedMediaType):
				httpapi.Error(c, http.StatusUnsupportedMediaType, "unsupported_media_type", "仅支持 application/json")
			case errors.Is(err, errUnsupportedEncoding):
				httpapi.Error(c, http.StatusUnsupportedMediaType, "unsupported_encoding", "仅支持 gzip 或 identity")
			case errors.Is(err, errInvalidEncoding):
				httpapi.Error(c, http.StatusBadRequest, "invalid_encoding", "gzip 请求体无法解压")
			case errors.Is(err, errPayloadTooLarge):
				httpapi.Error(c, http.StatusRequestEntityTooLarge, "payload_too_large", "请求体超过 512 KiB 限制")
			default:
				httpapi.Error(c, http.StatusBadRequest, "invalid_request", "读取请求体失败")
			}
			return
		}

		var proj storage.Project
		if err := h.DB.Where("id = ?", key.ProjectID).First(&proj).Error; err != nil {
			httpapi.Error(c, http.StatusUnauthorized, "invalid_key", "采集 Key 无效或已停用")
			return
		}
		source := registry.SourceClient
		if key.Kind == "server" {
			source = registry.SourceServer
		}
		v, err := registry.NewValidator(proj.CatalogTemplate, source, now)
		if err != nil {
			httpapi.Error(c, http.StatusInternalServerError, "internal_error", "验证器不可用")
			return
		}
		versions, disabled, err := registry.LoadProjectDefinitions(h.DB, key.ProjectID)
		if err != nil {
			httpapi.Error(c, http.StatusServiceUnavailable, "temporary_failure", "服务暂时不可用")
			return
		}
		if len(versions) > 0 {
			v.SetVersions(versions, disabled)
		}
		if err := h.applyPublishedConfig(v, key, versions, disabled); err != nil {
			httpapi.Error(c, http.StatusServiceUnavailable, "temporary_failure", "服务暂时不可用")
			return
		}

		batch, envErr := v.ParseEnvelope(body)
		if envErr != nil {
			h.recordEnvelopeRejection(key, proj, envErr, now)
			if envErr.Field != "" {
				httpapi.ErrorField(c, envErr.Status, envErr.Code, envErr.Field, envErr.Message)
			} else {
				httpapi.Error(c, envErr.Status, envErr.Code, envErr.Message)
			}
			return
		}
		if capture && len(batch.Events) != 1 {
			c.JSON(http.StatusUnprocessableEntity, httpapi.ErrorBody{
				Code: "capture_requires_single_event", RequestID: httpapi.RequestIDOf(c), Message: "/v1/capture 仅允许 1 条事件",
			})
			return
		}

		// 查询当前范围内已请求删除/已删除的主体，避免复活。
		anonIDs, refs := extractIdentifiers(batch.Events)
		blocked, err := privacy.BlockedSubjects(h.DB, key.ProjectID, key.ApplicationID, key.EnvironmentID, anonIDs, refs)
		if err != nil {
			httpapi.Error(c, http.StatusServiceUnavailable, "temporary_failure", "服务暂时不可用")
			return
		}
		v.State.DeletedSubjects = blocked
		results := v.ValidateEvents(batch)

		final, err := h.persist(key, &proj, batch, v, results, now)
		if err != nil {
			c.Header("Retry-After", "1")
			httpapi.Error(c, http.StatusServiceUnavailable, "temporary_failure", "写入暂时失败，请使用原事件 ID 重试")
			return
		}
		c.JSON(http.StatusOK, final)
	}
}

// applyPublishedConfig 将最新已发布配置作为完整允许列表应用到服务端：
// 全局关闭时拒绝全部事件；已发布快照未列出或禁用的事件立即拒绝迟到事件。
func (h *Handler) applyPublishedConfig(v *registry.Validator, key *storage.APIKey, versions map[string]map[int]registry.EventDefinition, disabled map[string]bool) error {
	var row storage.ConfigVersion
	err := h.DB.Where("project_id = ? AND application_id = ? AND environment_id = ? AND effective_at <= ?",
		key.ProjectID, key.ApplicationID, key.EnvironmentID, time.Now().UTC()).
		Order("revision DESC").First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	var snap struct {
		Enabled bool `json:"enabled"`
		Events  map[string]struct {
			Enabled bool `json:"enabled"`
		} `json:"events"`
	}
	if err := json.Unmarshal(row.Snapshot, &snap); err != nil {
		return err
	}
	if !snap.Enabled {
		v.State.DisabledAll = true
		return nil
	}
	out := map[string]bool{}
	for k, val := range disabled {
		out[k] = val
	}
	for name, byVer := range versions {
		cfg, ok := snap.Events[name]
		if !ok || !cfg.Enabled {
			for version := range byVer {
				out[fmt.Sprintf("%s@%d", name, version)] = true
			}
		}
	}
	v.SetVersions(versions, out)
	return nil
}

func extractIdentifiers(events []registry.ParsedEvent) ([]uuid.UUID, []string) {
	seenAnon := map[uuid.UUID]bool{}
	seenRef := map[string]bool{}
	var anon []uuid.UUID
	var refs []string
	for _, pe := range events {
		var obj struct {
			AnonymousID string `json:"anonymous_id"`
			SubjectRef  string `json:"subject_ref"`
		}
		if json.Unmarshal(pe.Raw, &obj) != nil {
			continue
		}
		if id, err := uuid.Parse(obj.AnonymousID); err == nil && !seenAnon[id] {
			seenAnon[id] = true
			anon = append(anon, id)
		}
		if obj.SubjectRef != "" && !seenRef[obj.SubjectRef] {
			seenRef[obj.SubjectRef] = true
			refs = append(refs, obj.SubjectRef)
		}
	}
	return anon, refs
}

func (h *Handler) recordEnvelopeRejection(key *storage.APIKey, proj storage.Project, envErr *registry.EnvelopeError, now time.Time) {
	statDate := projectDate(proj.Timezone, now)
	_ = h.DB.Exec(`INSERT INTO quality_daily (project_id, application_id, environment_id, stat_date, reason, field, count, updated_at)
		VALUES (?, ?, ?, ?::date, ?, ?, 1, now())
		ON CONFLICT (project_id, application_id, environment_id, stat_date, reason, field)
		DO UPDATE SET count = quality_daily.count + 1, updated_at = now()`,
		key.ProjectID, key.ApplicationID, key.EnvironmentID, statDate, envErr.Code, envErr.Field).Error
	_ = h.DB.Exec(`INSERT INTO ingest_batches (id, project_id, application_id, environment_id, source, input_count, accepted, duplicated, rejected, received_at)
		VALUES (?, ?, ?, ?, ?, 0, 0, 0, 1, ?)
		ON CONFLICT (id) DO UPDATE SET rejected = ingest_batches.rejected + 1, received_at = EXCLUDED.received_at`,
		uuid.New(), key.ProjectID, key.ApplicationID, key.EnvironmentID, key.Kind, now).Error
}

func (h *Handler) persist(key *storage.APIKey, proj *storage.Project, batch *registry.ParsedBatch, v *registry.Validator, preliminary registry.BatchResult, now time.Time) (registry.BatchResult, error) {
	final := registry.BatchResult{BatchID: batch.BatchID, Results: make([]registry.EventResult, 0, len(preliminary.Results))}
	batchUUID, _ := uuid.Parse(batch.BatchID)
	err := h.DB.Transaction(func(tx *gorm.DB) error {
		for _, res := range preliminary.Results {
			pe := batch.Events[res.Index]
			switch res.Status {
			case "accepted":
				digest, err := v.DigestWithContext(batch, pe)
				if err != nil {
					return err
				}
				if key.Kind == "server" {
					outcome, err := reserveTrustedFact(tx, key, pe, res.EventID)
					if err != nil {
						return err
					}
					if outcome == dedupDuplicate {
						res.Status = "duplicated"
						res.Reason = ""
						res.Field = ""
						break
					}
					if outcome == dedupConflict {
						res.Status = "rejected"
						res.Reason = registry.ReasonIDConflict
						res.Field = ""
						break
					}
				}
				outcome, err := reserveDedup(tx, key, res.EventID, digest, now, h.Cfg.Ingest.DedupDays)
				if err != nil {
					return err
				}
				switch outcome {
				case dedupNew:
					if err := writeEvent(tx, key, proj, batch, v, pe, digest, now); err != nil {
						return err
					}
					if key.Kind == "server" {
						if err := recordTrustedFact(tx, key, pe, res.EventID, now); err != nil {
							return err
						}
					}
				case dedupDuplicate:
					res.Status = "duplicated"
					res.Reason = ""
					res.Field = ""
				case dedupConflict:
					res.Status = "rejected"
					res.Reason = registry.ReasonIDConflict
					res.Field = ""
				}
			case "rejected":
				// 已退役/停用定义仍需识别此前已确认事件的幂等重放。
				if res.Reason == registry.ReasonDisabled && res.EventID != "" {
					digest, derr := v.DigestWithContext(batch, pe)
					if derr == nil {
						existing, err := findDedup(tx, key, res.EventID, now)
						if err != nil {
							return err
						}
						if existing != nil {
							if existing.Digest == digest {
								res.Status = "duplicated"
								res.Reason = ""
								res.Field = ""
							} else {
								res.Status = "rejected"
								res.Reason = registry.ReasonIDConflict
								res.Field = ""
							}
						}
					}
				}
			}
			if res.Status == "rejected" {
				statDate := projectDate(proj.Timezone, now)
				if err := tx.Exec(`INSERT INTO quality_daily (project_id, application_id, environment_id, stat_date, reason, field, count, updated_at)
					VALUES (?, ?, ?, ?::date, ?, ?, 1, now())
					ON CONFLICT (project_id, application_id, environment_id, stat_date, reason, field)
					DO UPDATE SET count = quality_daily.count + 1, updated_at = now()`,
					key.ProjectID, key.ApplicationID, key.EnvironmentID, statDate, res.Reason, res.Field).Error; err != nil {
					return err
				}
			}
			switch res.Status {
			case "accepted":
				final.Accepted++
			case "duplicated":
				final.Duplicated++
			default:
				final.Rejected++
			}
			final.Results = append(final.Results, res)
		}
		_ = batchUUID
		if err := tx.Exec(`INSERT INTO ingest_batches (id, project_id, application_id, environment_id, source, input_count, accepted, duplicated, rejected, received_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			uuid.New(), key.ProjectID, key.ApplicationID, key.EnvironmentID, key.Kind,
			len(batch.Events), final.Accepted, final.Duplicated, final.Rejected, now).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return registry.BatchResult{}, err
	}
	return final, nil
}

type dedupOutcome int

const (
	dedupNew dedupOutcome = iota
	dedupDuplicate
	dedupConflict
)

type dedupRow struct {
	Digest    string
	ExpiresAt time.Time
}

type factInfo struct {
	EventName  string
	OperationID string
	SubjectRef string
}

func parseFactInfo(pe registry.ParsedEvent) (*factInfo, bool) {
	var obj struct {
		Event      string `json:"event"`
		SubjectRef string `json:"subject_ref"`
		Properties struct {
			OperationID string `json:"operation_id"`
		} `json:"properties"`
	}
	if json.Unmarshal(pe.Raw, &obj) != nil || obj.Event == "" || obj.SubjectRef == "" || obj.Properties.OperationID == "" {
		return nil, false
	}
	if _, err := uuid.Parse(obj.Properties.OperationID); err != nil {
		return nil, false
	}
	return &factInfo{EventName: obj.Event, OperationID: obj.Properties.OperationID, SubjectRef: obj.SubjectRef}, true
}

// reserveTrustedFact 在写事件前检查业务事实唯一性：project+scope+fact_type+operation_id。
func reserveTrustedFact(tx *gorm.DB, key *storage.APIKey, pe registry.ParsedEvent, eventID string) (dedupOutcome, error) {
	info, ok := parseFactInfo(pe)
	if !ok {
		return dedupNew, nil
	}
	lockKey := fmt.Sprintf("fact|%s|%s|%s|%s|%s", key.ProjectID, key.ApplicationID, key.EnvironmentID, info.EventName, info.OperationID)
	if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", lockKey).Error; err != nil {
		return dedupConflict, err
	}
	var row struct {
		SubjectRef string
		EventID    string
	}
	err := tx.Raw(`SELECT subject_ref, event_id::text AS event_id FROM trusted_facts
		WHERE project_id = ? AND application_id = ? AND environment_id = ? AND fact_type = ? AND operation_id = ?`,
		key.ProjectID, key.ApplicationID, key.EnvironmentID, info.EventName, info.OperationID).Scan(&row).Error
	if err != nil {
		return dedupConflict, err
	}
	if row.SubjectRef == "" {
		return dedupNew, nil
	}
	if row.SubjectRef == info.SubjectRef {
		return dedupDuplicate, nil
	}
	return dedupConflict, nil
}

func recordTrustedFact(tx *gorm.DB, key *storage.APIKey, pe registry.ParsedEvent, eventID string, now time.Time) error {
	info, ok := parseFactInfo(pe)
	if !ok {
		return nil
	}
	return tx.Exec(`INSERT INTO trusted_facts
		(project_id, application_id, environment_id, fact_type, operation_id, event_id, subject_ref, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (project_id, application_id, environment_id, fact_type, operation_id) DO NOTHING`,
		key.ProjectID, key.ApplicationID, key.EnvironmentID, info.EventName, info.OperationID, eventID, info.SubjectRef, now).Error
}

func findDedup(tx *gorm.DB, key *storage.APIKey, eventID string, now time.Time) (*dedupRow, error) {
	var row dedupRow
	err := tx.Raw(`SELECT digest, expires_at FROM event_dedup
		WHERE project_id = ? AND application_id = ? AND environment_id = ? AND event_id = ? FOR UPDATE`,
		key.ProjectID, key.ApplicationID, key.EnvironmentID, eventID).Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.Digest == "" {
		return nil, nil
	}
	if !row.ExpiresAt.After(now) {
		return nil, nil
	}
	return &row, nil
}

func reserveDedup(tx *gorm.DB, key *storage.APIKey, eventID, digest string, now time.Time, dedupDays int) (dedupOutcome, error) {
	lockKey := fmt.Sprintf("%s|%s|%s|%s", key.ProjectID, key.ApplicationID, key.EnvironmentID, eventID)
	if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", lockKey).Error; err != nil {
		return dedupConflict, err
	}
	var row dedupRow
	err := tx.Raw(`SELECT digest, expires_at FROM event_dedup
		WHERE project_id = ? AND application_id = ? AND environment_id = ? AND event_id = ? FOR UPDATE`,
		key.ProjectID, key.ApplicationID, key.EnvironmentID, eventID).Scan(&row).Error
	if err != nil {
		return dedupConflict, err
	}
	expires := now.Add(time.Duration(dedupDays) * 24 * time.Hour)
	if row.Digest == "" {
		if err := tx.Exec(`INSERT INTO event_dedup (project_id, application_id, environment_id, event_id, digest, expires_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			key.ProjectID, key.ApplicationID, key.EnvironmentID, eventID, digest, expires, now).Error; err != nil {
			return dedupConflict, err
		}
		return dedupNew, nil
	}
	if row.ExpiresAt.After(now) {
		if row.Digest == digest {
			return dedupDuplicate, nil
		}
		return dedupConflict, nil
	}
	if err := tx.Exec(`UPDATE event_dedup SET digest = ?, expires_at = ?, created_at = ?
		WHERE project_id = ? AND application_id = ? AND environment_id = ? AND event_id = ?`,
		digest, expires, now, key.ProjectID, key.ApplicationID, key.EnvironmentID, eventID).Error; err != nil {
		return dedupConflict, err
	}
	return dedupNew, nil
}

func writeEvent(tx *gorm.DB, key *storage.APIKey, proj *storage.Project, batch *registry.ParsedBatch, v *registry.Validator, pe registry.ParsedEvent, digest string, now time.Time) error {
	summary, err := v.Summarize(pe)
	if err != nil {
		return err
	}
	propsJSON, err := json.Marshal(summary.Properties)
	if err != nil {
		return err
	}
	ctxJSON, err := json.Marshal(batch.Context)
	if err != nil {
		return err
	}
	var anonID *uuid.UUID
	if summary.AnonymousID != "" {
		id, err := uuid.Parse(summary.AnonymousID)
		if err != nil {
			return err
		}
		anonID = &id
	}
	var sessionID *uuid.UUID
	if summary.SessionID != "" {
		id, err := uuid.Parse(summary.SessionID)
		if err != nil {
			return err
		}
		sessionID = &id
	}
	var subjectRef *string
	if summary.SubjectRef != "" {
		s := summary.SubjectRef
		subjectRef = &s
	}
	var result *string
	if r, ok := summary.Properties["result"].(string); ok {
		result = &r
	}
	var duration *int
	if d, ok := summary.Properties["duration_ms"]; ok {
		if n, err := strconv.Atoi(fmt.Sprint(d)); err == nil {
			duration = &n
		}
	}
	var platform, sdkName, sdkVersion string
	if batch.Context.Device != nil {
		platform = batch.Context.Device.Platform
	}
	sdkName = batch.Context.SDK.Name
	sdkVersion = batch.Context.SDK.Version
	received := now
	if err := tx.Exec(`INSERT INTO events
		(occurred_at, project_id, application_id, environment_id, source, event_id, event_name, event_version, event_type,
		 received_at, anonymous_id, subject_ref, session_id, sequence, app_version, app_build, platform, sdk_name, sdk_version,
		 config_version, properties, context, digest, result, duration_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?::jsonb, ?::jsonb, ?, ?, ?)`,
		summary.OccurredAt, key.ProjectID, key.ApplicationID, key.EnvironmentID, key.Kind,
		summary.EventID, summary.Event, summary.EventVersion, summary.Type, received,
		anonID, subjectRef, sessionID, summary.Sequence, batch.Context.App.Version, batch.Context.App.Build,
		platform, sdkName, sdkVersion, batch.Context.ConfigVersion, string(propsJSON), string(ctxJSON),
		digest, result, duration).Error; err != nil {
		return err
	}

	if sessionID != nil && anonID != nil {
		entrySource := ""
		if s, ok := summary.Properties["entry_source"].(string); ok {
			entrySource = s
		}
		lastScreen := ""
		if s, ok := summary.Properties["screen_name"].(string); ok {
			lastScreen = s
		}
		var entryPtr, screenPtr *string
		if entrySource != "" {
			entryPtr = &entrySource
		}
		if lastScreen != "" {
			screenPtr = &lastScreen
		}
		if err := tx.Exec(`INSERT INTO sessions
			(id, project_id, application_id, environment_id, anonymous_id, session_id, started_at, last_activity_at, entry_source, last_screen, foreground_duration_ms, valid)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, true)
			ON CONFLICT (project_id, application_id, environment_id, session_id)
			DO UPDATE SET
				started_at = LEAST(sessions.started_at, EXCLUDED.started_at),
				last_activity_at = GREATEST(sessions.last_activity_at, EXCLUDED.last_activity_at),
				entry_source = COALESCE(sessions.entry_source, EXCLUDED.entry_source),
				last_screen = COALESCE(EXCLUDED.last_screen, sessions.last_screen)`,
			uuid.New(), key.ProjectID, key.ApplicationID, key.EnvironmentID, *anonID, *sessionID,
			summary.OccurredAt, summary.OccurredAt, entryPtr, screenPtr).Error; err != nil {
			return err
		}
	}
	if anonID != nil {
		if err := tx.Exec(`UPDATE installations SET
			first_seen_at = LEAST(first_seen_at, ?), last_seen_at = GREATEST(last_seen_at, ?)
			WHERE project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?`,
			summary.OccurredAt, summary.OccurredAt, key.ProjectID, key.ApplicationID, key.EnvironmentID, *anonID).Error; err != nil {
			return err
		}
	}
	statDate := projectDate(proj.Timezone, summary.OccurredAt)
	if err := tx.Exec(`INSERT INTO dirty_windows
		(project_id, application_id, environment_id, stat_date, task_type, subject_key, generation, status, created_at, updated_at)
		VALUES (?, ?, ?, ?::date, 'aggregate_daily', '', 1, 'pending', now(), now())
		ON CONFLICT (project_id, application_id, environment_id, stat_date, task_type, subject_key)
		DO UPDATE SET generation = dirty_windows.generation + 1,
			status = CASE WHEN dirty_windows.status = 'leased' THEN 'leased' ELSE 'pending' END,
			updated_at = now()`,
		key.ProjectID, key.ApplicationID, key.EnvironmentID, statDate).Error; err != nil {
		return err
	}
	return nil
}

func projectDate(tz string, t time.Time) string {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	return t.In(loc).Format("2006-01-02")
}

// Ensure bytes import used (for future canonicalization).
var _ = bytes.MinRead
