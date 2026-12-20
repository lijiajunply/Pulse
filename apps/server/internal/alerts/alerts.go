package alerts

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"pulse/apps/server/internal/httpapi"
	"pulse/apps/server/internal/iam"
	"pulse/apps/server/internal/storage"
)

const (
	windowDuration = 5 * time.Minute
	minSample      = 100
	recoveryWindows = 2
)

var validRuleTypes = map[string]bool{
	"rejection_rate": true, "aggregation_lag": true, "storage_usage": true,
}

type Handler struct {
	DB *gorm.DB
}

func NewHandler(db *gorm.DB) *Handler { return &Handler{DB: db} }

func (h *Handler) RegisterManagement(r *gin.Engine, requireAuth, requireCSRF gin.HandlerFunc) {
	api := r.Group("/api/v1/projects/:projectId")
	api.Use(requireAuth)
	api.GET("/alerts", h.listRules)
	api.POST("/alerts", requireCSRF, h.createRule)
	api.PATCH("/alerts/:ruleId", requireCSRF, h.updateRule)
	api.DELETE("/alerts/:ruleId", requireCSRF, h.deleteRule)
	api.GET("/alerts/events", h.listEvents)
	api.GET("/capacity", h.capacity)
}

func validateRule(ruleType string, threshold float64, windows, cooldown int) error {
	if !validRuleTypes[ruleType] {
		return fmt.Errorf("rule_type must be rejection_rate, aggregation_lag or storage_usage")
	}
	if windows < 1 || windows > 12 {
		return errors.New("windows must be between 1 and 12")
	}
	if cooldown < 0 || cooldown > 1440 {
		return errors.New("cooldown_minutes must be between 0 and 1440")
	}
	switch ruleType {
	case "rejection_rate":
		if threshold <= 0 || threshold > 1 {
			return errors.New("rejection_rate threshold must be in (0, 1]")
		}
	case "aggregation_lag":
		if threshold <= 0 || threshold > 1440 {
			return errors.New("aggregation_lag threshold must be minutes in (0, 1440]")
		}
	case "storage_usage":
		if threshold <= 0 || threshold > 100 {
			return errors.New("storage_usage threshold must be percent in (0, 100]")
		}
	}
	return nil
}

type ruleView struct {
	ID              uuid.UUID  `json:"id"`
	ProjectID       uuid.UUID  `json:"project_id"`
	EnvironmentID   *uuid.UUID `json:"environment_id,omitempty"`
	Name            string     `json:"name"`
	RuleType        string     `json:"rule_type"`
	Threshold       float64    `json:"threshold"`
	Windows         int        `json:"windows"`
	CooldownMinutes int        `json:"cooldown_minutes"`
	Enabled         bool       `json:"enabled"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	State           *storage.AlertState `json:"state,omitempty"`
}

func (h *Handler) listRules(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	var rules []storage.AlertRule
	if err := h.DB.Where("project_id = ?", pid).Order("created_at ASC").Find(&rules).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	var states []storage.AlertState
	h.DB.Where("rule_id IN ?", func() []uuid.UUID {
		ids := make([]uuid.UUID, 0, len(rules))
		for _, r := range rules {
			ids = append(ids, r.ID)
		}
		return ids
	}()).Find(&states)
	stateMap := map[uuid.UUID]*storage.AlertState{}
	for i := range states {
		stateMap[states[i].RuleID] = &states[i]
	}
	out := make([]ruleView, 0, len(rules))
	for _, r := range rules {
		out = append(out, ruleView{
			ID: r.ID, ProjectID: r.ProjectID, EnvironmentID: r.EnvironmentID, Name: r.Name,
			RuleType: r.RuleType, Threshold: r.Threshold, Windows: r.Windows,
			CooldownMinutes: r.CooldownMinutes, Enabled: r.Enabled, CreatedAt: r.CreatedAt,
			UpdatedAt: r.UpdatedAt, State: stateMap[r.ID],
		})
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

func (h *Handler) createRule(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionManageProject, false); !ok {
		return
	}
	var req struct {
		EnvironmentID   string  `json:"environment_id"`
		Name            string  `json:"name"`
		RuleType        string  `json:"rule_type"`
		Threshold       float64 `json:"threshold"`
		Windows         int     `json:"windows"`
		CooldownMinutes int     `json:"cooldown_minutes"`
		Enabled         *bool   `json:"enabled"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	if req.Windows == 0 {
		req.Windows = 2
	}
	if req.CooldownMinutes == 0 {
		req.CooldownMinutes = 30
	}
	if req.Threshold == 0 {
		switch req.RuleType {
		case "rejection_rate":
			req.Threshold = 0.05
		case "aggregation_lag":
			req.Threshold = 15
		case "storage_usage":
			req.Threshold = 80
		}
	}
	if err := validateRule(req.RuleType, req.Threshold, req.Windows, req.CooldownMinutes); err != nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_request", "rule", err.Error())
		return
	}
	var envID *uuid.UUID
	if req.EnvironmentID != "" {
		id, err := uuid.Parse(req.EnvironmentID)
		if err != nil || h.DB.Where("id = ? AND project_id = ?", id, pid).First(&storage.Environment{}).Error != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "environment_id", "环境不存在")
			return
		}
		envID = &id
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	now := time.Now().UTC()
	rule := storage.AlertRule{
		ID: uuid.New(), ProjectID: pid, EnvironmentID: envID, Name: strings.TrimSpace(req.Name),
		RuleType: req.RuleType, Threshold: req.Threshold, Windows: req.Windows,
		CooldownMinutes: req.CooldownMinutes, Enabled: enabled, CreatedAt: now, UpdatedAt: now,
	}
	if err := h.DB.Create(&rule).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "创建失败")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "alert_rule.create", "alert_rule", rule.ID.String(), "success", map[string]any{"rule_type": rule.RuleType})
	c.JSON(http.StatusCreated, gin.H{"data": rule})
}

func (h *Handler) updateRule(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	rid, err2 := uuid.Parse(c.Param("ruleId"))
	if err != nil || err2 != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "规则不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionManageProject, false); !ok {
		return
	}
	var rule storage.AlertRule
	if err := h.DB.Where("id = ? AND project_id = ?", rid, pid).First(&rule).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "规则不存在")
		return
	}
	var req struct {
		Name            *string  `json:"name"`
		Threshold       *float64 `json:"threshold"`
		Windows         *int     `json:"windows"`
		CooldownMinutes *int     `json:"cooldown_minutes"`
		Enabled         *bool    `json:"enabled"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	if req.Name != nil {
		rule.Name = strings.TrimSpace(*req.Name)
	}
	if req.Threshold != nil {
		rule.Threshold = *req.Threshold
	}
	if req.Windows != nil {
		rule.Windows = *req.Windows
	}
	if req.CooldownMinutes != nil {
		rule.CooldownMinutes = *req.CooldownMinutes
	}
	if req.Enabled != nil {
		rule.Enabled = *req.Enabled
	}
	if err := validateRule(rule.RuleType, rule.Threshold, rule.Windows, rule.CooldownMinutes); err != nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_request", "rule", err.Error())
		return
	}
	rule.UpdatedAt = time.Now().UTC()
	if err := h.DB.Save(&rule).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "更新失败")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "alert_rule.update", "alert_rule", rule.ID.String(), "success", nil)
	c.JSON(http.StatusOK, gin.H{"data": rule})
}

func (h *Handler) deleteRule(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	rid, err2 := uuid.Parse(c.Param("ruleId"))
	if err != nil || err2 != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "规则不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionManageProject, false); !ok {
		return
	}
	res := h.DB.Where("id = ? AND project_id = ?", rid, pid).Delete(&storage.AlertRule{})
	if res.Error != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "删除失败")
		return
	}
	if res.RowsAffected == 0 {
		httpapi.Error(c, http.StatusNotFound, "not_found", "规则不存在")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "alert_rule.delete", "alert_rule", rid.String(), "success", nil)
	c.Status(http.StatusNoContent)
}

func (h *Handler) listEvents(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	params, err := httpapi.ParseList(c)
	if err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", err.Error())
		return
	}
	q := h.DB.Where("project_id = ?", pid).Order("created_at DESC, id DESC").Limit(params.Limit + 1)
	if rid := c.Query("rule_id"); rid != "" {
		id, err := uuid.Parse(rid)
		if err != nil {
			httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", "rule_id 不合法")
			return
		}
		q = q.Where("rule_id = ?", id)
	}
	if params.CursorTime != nil {
		q = q.Where("created_at < ? OR (created_at = ? AND id < ?)", *params.CursorTime, *params.CursorTime, params.CursorID)
	}
	var rows []storage.AlertEvent
	if err := q.Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	next := ""
	if len(rows) > params.Limit {
		rows = rows[:params.Limit]
		last := rows[len(rows)-1]
		next = httpapi.EncodeCursor(last.CreatedAt, strconv.FormatInt(last.ID, 10))
	}
	out := gin.H{"data": rows}
	if next != "" {
		out["next_cursor"] = next
	}
	c.JSON(http.StatusOK, out)
}

// capacity 返回项目容量/运行指标：事件量、估算存储、索引、WAL、聚合积压、连接池与查询/接收延迟。
func (h *Handler) capacity(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewUsage, false); !ok {
		return
	}
	now := time.Now().UTC()
	cutoff := now.AddDate(0, 0, -30)
	var stats struct {
		EventCount     int64 `gorm:"column:event_count"`
		Events30d      int64 `gorm:"column:events_30d"`
		EstimatedBytes int64 `gorm:"column:estimated_bytes"`
	}
	_ = h.DB.Raw(`SELECT COUNT(*) AS event_count,
		COUNT(*) FILTER (WHERE occurred_at >= ?) AS events_30d,
		COALESCE(SUM(octet_length(properties::text) + octet_length(context::text) + 256), 0) AS estimated_bytes
		FROM events WHERE project_id = ?`, cutoff, pid).Scan(&stats).Error
	var global struct {
		DatabaseBytes int64 `gorm:"column:database_bytes"`
		IndexBytes    int64 `gorm:"column:index_bytes"`
		WalBytes      int64 `gorm:"column:wal_bytes"`
	}
	_ = h.DB.Raw(`SELECT pg_database_size(current_database()) AS database_bytes,
		COALESCE((SELECT SUM(pg_relation_size(indexrelid)) FROM pg_index WHERE indrelid IN (SELECT oid FROM pg_class WHERE relname IN ('events','event_dedup'))),0) AS index_bytes,
		COALESCE(pg_wal_lsn_diff(pg_current_wal_lsn(), '0/0')::bigint, 0) AS wal_bytes`).Scan(&global).Error
	var pending struct {
		QueueDepth          int64   `gorm:"column:queue_depth"`
		OldestPendingSeconds float64 `gorm:"column:oldest_pending_seconds"`
	}
	_ = h.DB.Raw(`SELECT COUNT(*) AS queue_depth,
		COALESCE(EXTRACT(EPOCH FROM (? - MIN(created_at))), 0) AS oldest_pending_seconds
		FROM dirty_windows WHERE project_id = ? AND status IN ('pending','leased')`, now, pid).Scan(&pending).Error
	var latency struct {
		IngestP95MS *float64 `gorm:"column:ingest_p95_ms"`
		EventP95MS  *float64 `gorm:"column:event_p95_ms"`
	}
	_ = h.DB.Raw(`SELECT
		percentile_disc(0.95) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM (received_at - occurred_at)) * 1000) AS ingest_p95_ms
		FROM events WHERE project_id = ? AND occurred_at >= ?`, pid, cutoff).Scan(&latency.IngestP95MS).Error
	_ = h.DB.Raw(`SELECT percentile_disc(0.95) WITHIN GROUP (ORDER BY duration_ms) AS event_p95_ms
		FROM events WHERE project_id = ? AND occurred_at >= ? AND duration_ms IS NOT NULL`, pid, cutoff).Scan(&latency.EventP95MS).Error
	var conns map[string]any = map[string]any{}
	if sqlDB, err := h.DB.DB(); err == nil {
		s := sqlDB.Stats()
		conns = map[string]any{
			"open": s.OpenConnections, "in_use": s.InUse, "idle": s.Idle,
			"max_open": s.MaxOpenConnections, "wait_count": s.WaitCount,
			"wait_duration_ms": s.WaitDuration.Milliseconds(),
		}
	}
	costPerMillion, _ := strconv.ParseFloat(os.Getenv("PULSE_COST_PER_MILLION_USD"), 64)
	estimatedCost := 0.0
	if stats.EventCount > 0 && costPerMillion > 0 {
		estimatedCost = float64(stats.EventCount) / 1_000_000 * costPerMillion
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"event_count": stats.EventCount, "events_30d": stats.Events30d,
		"estimated_event_bytes": stats.EstimatedBytes,
		"database_bytes": global.DatabaseBytes, "index_bytes": global.IndexBytes, "wal_bytes": global.WalBytes,
		"queue_depth": pending.QueueDepth, "oldest_pending_seconds": pending.OldestPendingSeconds,
		"ingest_latency_p95_ms": latency.IngestP95MS, "event_duration_p95_ms": latency.EventP95MS,
		"connections": conns,
		"cost": gin.H{
			"unit": "per_million_events", "configured_usd": costPerMillion,
			"estimated_usd": estimatedCost,
			"basis": "PULSE_COST_PER_MILLION_USD; 0 表示未配置计费模型",
		},
		"measured_at": now.Format(time.RFC3339),
	}, "warnings": []string{}})
}
