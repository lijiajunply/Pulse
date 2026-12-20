package analytics

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"pulse/apps/server/internal/httpapi"
	"pulse/apps/server/internal/iam"
	"pulse/apps/server/internal/registry"
	"pulse/apps/server/internal/storage"
)

var validInsightKinds = map[string]bool{
	"trend": true, "breakdown": true, "funnel": true, "retention": true, "path": true,
}

func (h *Handler) validateInsightQuery(kind string, raw json.RawMessage, defs map[string]registry.EventDefinition) error {
	if !validInsightKinds[kind] {
		return fmt.Errorf("unsupported insight kind %q", kind)
	}
	if len(raw) == 0 || len(raw) > 65536 {
		return errors.New("query must be a JSON object up to 64 KiB")
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return errors.New("query must be a JSON object")
	}
	cat, err := h.currentCatalog()
	if err != nil {
		return err
	}
	switch kind {
	case "trend", "breakdown":
		var req trendRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return errors.New("invalid trend query")
		}
		if req.Event == "" {
			return errors.New("event required")
		}
		def, ok := defs[req.Event]
		if !ok {
			return fmt.Errorf("event %q is not registered", req.Event)
		}
		if req.Interval == "" {
			req.Interval = "day"
		}
		if !validIntervals[req.Interval] {
			return fmt.Errorf("unsupported interval %q", req.Interval)
		}
		if req.Aggregation == "" {
			req.Aggregation = "event_count"
		}
		if !validAggregations[req.Aggregation] {
			return fmt.Errorf("unsupported aggregation %q", req.Aggregation)
		}
		if len(req.Breakdown) > 2 {
			return errors.New("too many breakdown dimensions (max 2)")
		}
		for _, dim := range req.Breakdown {
			if _, err := breakdownExpr(dim, def, cat); err != nil {
				return err
			}
		}
		if _, _, err := buildSQLFilters(req.Filters, def, cat); err != nil {
			return err
		}
	case "funnel":
		var req funnelRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return errors.New("invalid funnel query")
		}
		if err := validateFunnelRequest(&req, defs, cat); err != nil {
			return err
		}
	case "retention":
		var req retentionRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return errors.New("invalid retention query")
		}
		if err := validateRetentionRequest(&req, defs, cat); err != nil {
			return err
		}
	case "path":
		if len(obj) == 0 {
			return errors.New("path query must not be empty")
		}
	}
	return nil
}

func (h *Handler) parseProjectID(c *gin.Context) (uuid.UUID, bool) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return uuid.Nil, false
	}
	return pid, true
}

func (h *Handler) listInsights(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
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
	q := h.DB.Where("project_id = ?", pid).Order("updated_at DESC, id DESC").Limit(params.Limit + 1)
	if kind := c.Query("kind"); kind != "" {
		q = q.Where("kind = ?", kind)
	}
	if params.CursorTime != nil {
		cid, _ := uuid.Parse(params.CursorID)
		q = q.Where("(updated_at, id) < (?, ?)", *params.CursorTime, cid)
	}
	var rows []storage.Insight
	if err := q.Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	next := ""
	if len(rows) > params.Limit {
		rows = rows[:params.Limit]
		last := rows[len(rows)-1]
		next = httpapi.EncodeCursor(last.UpdatedAt, last.ID.String())
	}
	out := gin.H{"data": rows}
	if next != "" {
		out["next_cursor"] = next
	}
	c.JSON(http.StatusOK, out)
}

func (h *Handler) createInsight(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionCreateInsight, false); !ok {
		return
	}
	var req struct {
		Name   string          `json:"name"`
		Kind   string          `json:"kind"`
		Query  json.RawMessage `json:"query"`
		Shared bool            `json:"shared"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "name 与 query 必填")
		return
	}
	defs, err := h.latestDefinitions(pid)
	if err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "定义读取失败")
		return
	}
	if err := h.validateInsightQuery(req.Kind, req.Query, defs); err != nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "query", err.Error())
		return
	}
	actor, _ := iam.ActorFrom(c)
	accID, _ := uuid.Parse(actor.AccountID)
	now := time.Now().UTC()
	row := storage.Insight{
		ID: uuid.New(), ProjectID: pid, Name: strings.TrimSpace(req.Name), Kind: req.Kind,
		Query: storage.JSON(req.Query), Version: 1, QueryVersion: 1, Shared: req.Shared,
		CreatedBy: &accID, CreatedAt: now, UpdatedAt: now,
	}
	if err := h.DB.Create(&row).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "保存失败")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "insight.create", "insight", row.ID.String(), "success", map[string]any{"kind": row.Kind, "version": row.Version})
	c.JSON(http.StatusCreated, gin.H{"data": row})
}

func (h *Handler) loadInsight(c *gin.Context, pid, insightID uuid.UUID) (*storage.Insight, bool) {
	var row storage.Insight
	if err := h.DB.Where("id = ? AND project_id = ?", insightID, pid).First(&row).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "分析不存在")
		return nil, false
	}
	return &row, true
}

func (h *Handler) getInsight(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	iid, err := uuid.Parse(c.Param("insightId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "分析不存在")
		return
	}
	row, ok := h.loadInsight(c, pid, iid)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": row})
}

func (h *Handler) updateInsight(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionCreateInsight, false); !ok {
		return
	}
	iid, err := uuid.Parse(c.Param("insightId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "分析不存在")
		return
	}
	row, ok := h.loadInsight(c, pid, iid)
	if !ok {
		return
	}
	var req struct {
		Name   *string          `json:"name"`
		Query  *json.RawMessage `json:"query"`
		Shared *bool            `json:"shared"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	if req.Name != nil {
		if strings.TrimSpace(*req.Name) == "" {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "name", "name 不能为空")
			return
		}
		row.Name = strings.TrimSpace(*req.Name)
	}
	if req.Query != nil {
		defs, err := h.latestDefinitions(pid)
		if err != nil {
			httpapi.Error(c, http.StatusInternalServerError, "internal_error", "定义读取失败")
			return
		}
		if err := h.validateInsightQuery(row.Kind, *req.Query, defs); err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "query", err.Error())
			return
		}
		row.Query = storage.JSON(*req.Query)
		row.QueryVersion++
	}
	if req.Shared != nil {
		row.Shared = *req.Shared
	}
	row.Version++
	row.UpdatedAt = time.Now().UTC()
	if err := h.DB.Save(row).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "更新失败")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "insight.update", "insight", row.ID.String(), "success", map[string]any{"version": row.Version, "query_version": row.QueryVersion})
	c.JSON(http.StatusOK, gin.H{"data": row})
}

func (h *Handler) deleteInsight(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionCreateInsight, false); !ok {
		return
	}
	iid, err := uuid.Parse(c.Param("insightId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "分析不存在")
		return
	}
	res := h.DB.Where("id = ? AND project_id = ?", iid, pid).Delete(&storage.Insight{})
	if res.Error != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "删除失败")
		return
	}
	if res.RowsAffected == 0 {
		httpapi.Error(c, http.StatusNotFound, "not_found", "分析不存在")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "insight.delete", "insight", iid.String(), "success", nil)
	c.Status(http.StatusNoContent)
}

func (h *Handler) duplicateInsight(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionCreateInsight, false); !ok {
		return
	}
	iid, err := uuid.Parse(c.Param("insightId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "分析不存在")
		return
	}
	orig, ok := h.loadInsight(c, pid, iid)
	if !ok {
		return
	}
	actor, _ := iam.ActorFrom(c)
	accID, _ := uuid.Parse(actor.AccountID)
	now := time.Now().UTC()
	row := storage.Insight{
		ID: uuid.New(), ProjectID: pid, Name: orig.Name + " 副本", Kind: orig.Kind,
		Query: orig.Query, Version: 1, QueryVersion: 1, Shared: false,
		CreatedBy: &accID, CreatedAt: now, UpdatedAt: now,
	}
	if err := h.DB.Create(&row).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "复制失败")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "insight.duplicate", "insight", row.ID.String(), "success", map[string]any{"source_id": orig.ID.String()})
	c.JSON(http.StatusCreated, gin.H{"data": row})
}

func (h *Handler) listDashboards(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	var rows []storage.Dashboard
	if err := h.DB.Where("project_id = ?", pid).Order("updated_at DESC, id DESC").Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

func (h *Handler) createDashboard(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionCreateInsight, false); !ok {
		return
	}
	var req struct {
		Name     string          `json:"name"`
		Template *string         `json:"template"`
		Config   json.RawMessage `json:"config"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "name 必填")
		return
	}
	cfg := req.Config
	if req.Template != nil && *req.Template != "" {
		if *req.Template != "general" && *req.Template != "utility" && *req.Template != "community" {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "template", "template 不合法")
			return
		}
	}
	if len(cfg) == 0 {
		cfg = json.RawMessage(`{}`)
	}
	actor, _ := iam.ActorFrom(c)
	accID, _ := uuid.Parse(actor.AccountID)
	now := time.Now().UTC()
	row := storage.Dashboard{
		ID: uuid.New(), ProjectID: pid, Name: strings.TrimSpace(req.Name), Template: req.Template,
		Config: storage.JSON(cfg), CreatedBy: &accID, UpdatedBy: &accID, CreatedAt: now, UpdatedAt: now,
	}
	if err := h.DB.Create(&row).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "创建失败")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": row})
}

func (h *Handler) updateDashboard(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionCreateInsight, false); !ok {
		return
	}
	did, err := uuid.Parse(c.Param("dashboardId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "看板不存在")
		return
	}
	var row storage.Dashboard
	if err := h.DB.Where("id = ? AND project_id = ?", did, pid).First(&row).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "看板不存在")
		return
	}
	var req struct {
		Name     *string         `json:"name"`
		Template *string         `json:"template"`
		Config   json.RawMessage `json:"config"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	if req.Name != nil {
		row.Name = strings.TrimSpace(*req.Name)
	}
	if req.Template != nil {
		if *req.Template != "" && *req.Template != "general" && *req.Template != "utility" && *req.Template != "community" {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "template", "template 不合法")
			return
		}
		row.Template = req.Template
	}
	if len(req.Config) > 0 {
		row.Config = storage.JSON(req.Config)
	}
	actor, _ := iam.ActorFrom(c)
	accID, _ := uuid.Parse(actor.AccountID)
	row.UpdatedBy = &accID
	row.UpdatedAt = time.Now().UTC()
	if err := h.DB.Save(&row).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "更新失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": row})
}

func (h *Handler) deleteDashboard(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionCreateInsight, false); !ok {
		return
	}
	did, err := uuid.Parse(c.Param("dashboardId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "看板不存在")
		return
	}
	res := h.DB.Where("id = ? AND project_id = ?", did, pid).Delete(&storage.Dashboard{})
	if res.Error != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "删除失败")
		return
	}
	if res.RowsAffected == 0 {
		httpapi.Error(c, http.StatusNotFound, "not_found", "看板不存在")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) listDashboardWidgets(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	did, err := uuid.Parse(c.Param("dashboardId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "看板不存在")
		return
	}
	var count int64
	h.DB.Model(&storage.Dashboard{}).Where("id = ? AND project_id = ?", did, pid).Count(&count)
	if count == 0 {
		httpapi.Error(c, http.StatusNotFound, "not_found", "看板不存在")
		return
	}
	var rows []storage.DashboardWidget
	if err := h.DB.Where("dashboard_id = ?", did).Order("position ASC, id ASC").Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

func (h *Handler) addDashboardWidget(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionCreateInsight, false); !ok {
		return
	}
	did, err := uuid.Parse(c.Param("dashboardId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "看板不存在")
		return
	}
	var dash storage.Dashboard
	if err := h.DB.Where("id = ? AND project_id = ?", did, pid).First(&dash).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "看板不存在")
		return
	}
	var req struct {
		InsightID *string         `json:"insight_id"`
		Kind      string          `json:"kind"`
		Title     string          `json:"title"`
		Position  int             `json:"position"`
		Size      string          `json:"size"`
		Config    json.RawMessage `json:"config"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil || req.Kind == "" {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "kind 必填")
		return
	}
	var insightID *uuid.UUID
	if req.InsightID != nil && *req.InsightID != "" {
		parsed, err := uuid.Parse(*req.InsightID)
		if err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "insight_id", "insight_id 不合法")
			return
		}
		var cnt int64
		h.DB.Model(&storage.Insight{}).Where("id = ? AND project_id = ?", parsed, pid).Count(&cnt)
		if cnt == 0 {
			httpapi.Error(c, http.StatusNotFound, "not_found", "分析不存在")
			return
		}
		insightID = &parsed
	}
	cfg := req.Config
	if len(cfg) == 0 {
		cfg = json.RawMessage(`{}`)
	}
	size := req.Size
	if size == "" {
		size = "medium"
	}
	if !validWidgetSize(size) {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "size", "size 只能是 small/medium/large/full")
		return
	}
	row := storage.DashboardWidget{
		ID: uuid.New(), DashboardID: did, InsightID: insightID, Kind: req.Kind, Title: req.Title,
		Position: req.Position, Size: size, Config: storage.JSON(cfg),
	}
	if err := h.DB.Create(&row).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "添加失败")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": row})
}
