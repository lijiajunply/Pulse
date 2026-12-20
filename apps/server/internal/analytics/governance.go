package analytics

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"pulse/apps/server/internal/httpapi"
	"pulse/apps/server/internal/iam"
	"pulse/apps/server/internal/registry"
	"pulse/apps/server/internal/storage"
)

// ---------------- G01 路径分析 ----------------

type pathRequest struct {
	EnvironmentID string   `json:"environment_id"`
	ApplicationID string   `json:"application_id"`
	From          string   `json:"from"`
	To            string   `json:"to"`
	Events        []string `json:"events"`
	Depth         int      `json:"depth"`
	MinSupport    int      `json:"min_support"`
}

func pathNodeLabel(ev *rawEvent) string {
	ev.parseProps()
	if ev.EventName == "screen_viewed" {
		if value, ok := ev.ParsedProps["screen_name"].(string); ok && value != "" {
			return value
		}
		return ""
	}
	if value, ok := ev.ParsedProps["action_id"].(string); ok && value != "" && strings.HasPrefix(ev.EventName, "action_") {
		return "action:" + value
	}
	return ev.EventName
}

func (h *Handler) computePaths(scope insightScope, from, to time.Time, req pathRequest, defs map[string]registry.EventDefinition) (map[string]any, error) {
	if len(req.Events) == 0 {
		req.Events = []string{"screen_viewed"}
	}
	if len(req.Events) > 5 {
		return nil, errors.New("at most 5 events allowed in path definition")
	}
	for _, name := range req.Events {
		if _, ok := defs[name]; !ok {
			return nil, fmt.Errorf("event %q is not registered", name)
		}
	}
	if req.Depth == 0 {
		req.Depth = 5
	}
	if req.Depth < 1 || req.Depth > 10 {
		return nil, errors.New("depth must be between 1 and 10")
	}
	if req.MinSupport < 0 {
		return nil, errors.New("min_support cannot be negative")
	}
	events, err := h.fetchEvents(scope, from, to, req.Events)
	if err != nil {
		return nil, err
	}
	sessions := map[string][]string{}
	var sampleSize int64
	for i := range events {
		ev := &events[i]
		if !ev.SessionID.Valid || ev.SessionID.String == "" {
			continue
		}
		label := pathNodeLabel(ev)
		if label == "" {
			continue
		}
		sampleSize++
		list := sessions[ev.SessionID.String]
		if len(list) > 0 && list[len(list)-1] == label {
			continue // 连续相同节点折叠
		}
		sessions[ev.SessionID.String] = append(list, label)
	}
	if len(sessions) == 0 {
		return map[string]any{
			"paths": []gin.H{}, "sessions": 0, "depth": req.Depth, "events": req.Events,
			"min_support": req.MinSupport, "max_depth": 10, "low_frequency_merged": 0,
			"last_observation_note": "路径末端为最后观察点；不存在结束回调时不推断用户主动退出",
		}, nil
	}
	truncated := map[string]int{}
	fullPaths := map[string]int{}
	for _, nodes := range sessions {
		if len(nodes) > req.Depth {
			nodes = nodes[:req.Depth]
			truncated[strings.Join(nodes, "\x1f")]++
		}
		key := strings.Join(nodes, "\x1f")
		fullPaths[key]++
	}
	totalSessions := len(sessions)
	minSupport := req.MinSupport
	if minSupport == 0 {
		minSupport = int(math.Ceil(float64(totalSessions) * 0.01))
		if minSupport < 1 {
			minSupport = 1
		}
	}
	// 计算每个前缀频次，低频分支替换为“其他”。
	prefixCounts := map[string]int{}
	for key, count := range fullPaths {
		parts := strings.Split(key, "\x1f")
		for i := range parts {
			prefixCounts[strings.Join(parts[:i+1], "\x1f")] += count
		}
	}
	finalPaths := map[string]int{}
	finalMerged := map[string]bool{}
	mergedSessions := 0
	for key, count := range fullPaths {
		parts := strings.Split(key, "\x1f")
		changed := false
		for i := range parts {
			if prefixCounts[strings.Join(parts[:i+1], "\x1f")] < minSupport {
				if i == 0 {
					parts = []string{"其他"}
				} else {
					parts = append(append([]string{}, parts[:i]...), "其他")
				}
				changed = true
				break
			}
		}
		newKey := strings.Join(parts, "\x1f")
		finalPaths[newKey] += count
		finalMerged[newKey] = finalMerged[newKey] || changed
		if changed {
			mergedSessions += count
		}
	}
	type pathRow struct {
		key   string
		steps []string
		count int
	}
	rows := make([]pathRow, 0, len(finalPaths))
	for key, count := range finalPaths {
		rows = append(rows, pathRow{key: key, steps: strings.Split(key, "\x1f"), count: count})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].count == rows[j].count {
			return rows[i].key < rows[j].key
		}
		return rows[i].count > rows[j].count
	})
	if len(rows) > 100 {
		rows = rows[:100]
	}
	outPaths := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		outPaths = append(outPaths, gin.H{
			"steps": row.steps, "count": row.count, "share": round4(float64(row.count) / float64(totalSessions)),
			"merged_to_other": finalMerged[row.key],
		})
	}
	_ = truncated
	return map[string]any{
		"paths": outPaths, "sessions": totalSessions, "depth": req.Depth, "events": req.Events,
		"min_support": minSupport, "max_depth": 10, "low_frequency_merged": mergedSessions,
		"sample_size": sampleSize,
		"last_observation_note": "路径末端为最后观察点；不存在结束回调时不推断用户主动退出",
	}, nil
}

func (h *Handler) insightsPaths(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	var req pathRequest
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	scope, from, to, ok := resolveInsightRequestScope(c, h, pid, req.EnvironmentID, req.ApplicationID, req.From, req.To, 7, 730*24*time.Hour)
	if !ok {
		return
	}
	defs, err := h.latestDefinitions(pid)
	if err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "定义读取失败")
		return
	}
	data, err := h.computePaths(scope, from, to, req, defs)
	if err != nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "query", err.Error())
		return
	}
	sessions, _ := data["sessions"].(int)
	warnings := []string{}
	if sessions == 0 {
		warnings = append(warnings, "no_data")
	}
	var sample int64
	if value, ok := data["sample_size"].(int64); ok {
		sample = value
	}
	c.JSON(http.StatusOK, gin.H{
		"data": data, "as_of": time.Now().UTC().Format(time.RFC3339), "timezone": scope.Project.Timezone,
		"sample_size": sample, "warnings": warnings,
	})
}

// ---------------- G01 可关联分群 ----------------

type cohortDefinition struct {
	EnvironmentID string          `json:"environment_id"`
	ApplicationID string          `json:"application_id"`
	Event         string          `json:"event"`
	Filters       []queryFilter   `json:"filters"`
	From          string          `json:"from"`
	To            string          `json:"to"`
	MinCount      int             `json:"min_count"`
	Unit          string          `json:"unit"`
}

func (h *Handler) validateCohortDefinition(c *gin.Context, pid uuid.UUID, raw json.RawMessage) (*cohortDefinition, error) {
	if len(raw) == 0 || len(raw) > 32768 {
		return nil, errors.New("definition must be a JSON object")
	}
	var def cohortDefinition
	if err := json.Unmarshal(raw, &def); err != nil {
		return nil, errors.New("invalid cohort definition JSON")
	}
	if def.Event == "" {
		return nil, errors.New("definition.event required")
	}
	defs, err := h.latestDefinitions(pid)
	if err != nil {
		return nil, err
	}
	eventDef, ok := defs[def.Event]
	if !ok {
		return nil, fmt.Errorf("event %q is not registered", def.Event)
	}
	cat, err := h.currentCatalog()
	if err != nil {
		return nil, err
	}
	if err := validateFilterList(def.Filters, eventDef, cat); err != nil {
		return nil, err
	}
	if def.MinCount == 0 {
		def.MinCount = 1
	}
	if def.MinCount < 1 || def.MinCount > 100000 {
		return nil, errors.New("min_count out of range")
	}
	if def.Unit == "" {
		def.Unit = "installation"
	}
	if def.Unit != "installation" && def.Unit != "person" {
		return nil, errors.New("unit must be installation or person")
	}
	if def.From != "" {
		if _, err := parseInsightTime(def.From, time.UTC); err != nil {
			return nil, errors.New("invalid from")
		}
	}
	if def.To != "" {
		if _, err := parseInsightTime(def.To, time.UTC); err != nil {
			return nil, errors.New("invalid to")
		}
	}
	return &def, nil
}

func cohortDefJSON(def *cohortDefinition) storage.JSON {
	b, _ := json.Marshal(def)
	return b
}

func (h *Handler) listCohorts(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	var rows []storage.Cohort
	if err := h.DB.Where("project_id = ?", pid).Order("updated_at DESC, id DESC").Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

func (h *Handler) createCohort(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionCreateInsight, false); !ok {
		return
	}
	var req struct {
		Name       string          `json:"name"`
		Definition json.RawMessage `json:"definition"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "name 与 definition 必填")
		return
	}
	def, err := h.validateCohortDefinition(c, pid, req.Definition)
	if err != nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "definition", err.Error())
		return
	}
	var envID, appID *uuid.UUID
	if def.EnvironmentID != "" {
		id, err := uuid.Parse(def.EnvironmentID)
		if err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "definition.environment_id", "环境不存在")
			return
		}
		if h.DB.Where("id = ? AND project_id = ?", id, pid).First(&storage.Environment{}).Error != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "definition.environment_id", "环境不存在")
			return
		}
		envID = &id
	}
	if def.ApplicationID != "" {
		id, err := uuid.Parse(def.ApplicationID)
		if err != nil || h.DB.Where("id = ? AND project_id = ?", id, pid).First(&storage.Application{}).Error != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "definition.application_id", "应用不存在")
			return
		}
		appID = &id
	}
	actor, _ := iam.ActorFrom(c)
	accID, _ := uuid.Parse(actor.AccountID)
	now := time.Now().UTC()
	row := storage.Cohort{
		ID: uuid.New(), ProjectID: pid, EnvironmentID: envID, ApplicationID: appID,
		Name: strings.TrimSpace(req.Name), Version: 1, Definition: cohortDefJSON(def),
		CreatedBy: &accID, CreatedAt: now, UpdatedAt: now,
	}
	if err := h.DB.Create(&row).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "创建失败")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "cohort.create", "cohort", row.ID.String(), "success", nil)
	c.JSON(http.StatusCreated, gin.H{"data": row})
}

func (h *Handler) getCohort(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	cid, err := uuid.Parse(c.Param("cohortId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "分群不存在")
		return
	}
	var row storage.Cohort
	if err := h.DB.Where("id = ? AND project_id = ?", cid, pid).First(&row).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "分群不存在")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": row})
}

func (h *Handler) updateCohort(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionCreateInsight, false); !ok {
		return
	}
	cid, err := uuid.Parse(c.Param("cohortId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "分群不存在")
		return
	}
	var row storage.Cohort
	if err := h.DB.Where("id = ? AND project_id = ?", cid, pid).First(&row).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "分群不存在")
		return
	}
	var req struct {
		Name       *string         `json:"name"`
		Definition json.RawMessage `json:"definition"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	if req.Name != nil {
		row.Name = strings.TrimSpace(*req.Name)
	}
	if len(req.Definition) > 0 {
		def, err := h.validateCohortDefinition(c, pid, req.Definition)
		if err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "definition", err.Error())
			return
		}
		row.Definition = cohortDefJSON(def)
		if def.EnvironmentID != "" {
			id, _ := uuid.Parse(def.EnvironmentID)
			row.EnvironmentID = &id
		} else {
			row.EnvironmentID = nil
		}
		if def.ApplicationID != "" {
			id, _ := uuid.Parse(def.ApplicationID)
			row.ApplicationID = &id
		} else {
			row.ApplicationID = nil
		}
	}
	row.Version++
	row.UpdatedAt = time.Now().UTC()
	if err := h.DB.Save(&row).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "更新失败")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "cohort.update", "cohort", row.ID.String(), "success", map[string]any{"version": row.Version})
	c.JSON(http.StatusOK, gin.H{"data": row})
}

func (h *Handler) deleteCohort(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionCreateInsight, false); !ok {
		return
	}
	cid, err := uuid.Parse(c.Param("cohortId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "分群不存在")
		return
	}
	res := h.DB.Where("id = ? AND project_id = ?", cid, pid).Delete(&storage.Cohort{})
	if res.Error != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "删除失败")
		return
	}
	if res.RowsAffected == 0 {
		httpapi.Error(c, http.StatusNotFound, "not_found", "分群不存在")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) evaluateCohort(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	cid, err := uuid.Parse(c.Param("cohortId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "分群不存在")
		return
	}
	var row storage.Cohort
	if err := h.DB.Where("id = ? AND project_id = ?", cid, pid).First(&row).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "分群不存在")
		return
	}
	var def cohortDefinition
	if err := json.Unmarshal(row.Definition, &def); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", "分群定义损坏")
		return
	}
	scope, ok := h.resolveInsightScope(c, pid, def.EnvironmentID, def.ApplicationID)
	if !ok {
		return
	}
	defs, err := h.latestDefinitions(pid)
	if err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "定义读取失败")
		return
	}
	cat, err := h.currentCatalog()
	if err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "目录不可用")
		return
	}
	eventDef, okDef := defs[def.Event]
	if !okDef {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", "分群事件未登记")
		return
	}
	filterSQL, filterArgs, err := buildSQLFilters(def.Filters, eventDef, cat)
	if err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", err.Error())
		return
	}
	now := time.Now().UTC()
	var to time.Time
	if def.To != "" {
		to, err = parseInsightTime(def.To, scope.Loc)
		if err != nil {
			httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", "to 不合法")
			return
		}
	} else {
		to = now
	}
	var from time.Time
	if def.From != "" {
		from, err = parseInsightTime(def.From, scope.Loc)
		if err != nil {
			httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", "from 不合法")
			return
		}
	}
	baseCond, baseArgs := scope.scopeWhere("a")
	where := baseCond + " AND a.event_name = ? AND a.occurred_at < ?" + filterSQL
	args := append([]any{}, baseArgs...)
	args = append(args, def.Event, to.UTC())
	if !from.IsZero() {
		where += " AND a.occurred_at >= ?"
		args = append(args, from.UTC())
	}
	args = append(args, filterArgs...)
	joinSQL := ""
	entityExpr := "COALESCE(a.anonymous_id::text, a.subject_ref)"
	if def.Unit == "person" {
		joinSQL = ` LEFT JOIN LATERAL (
			SELECT p.subject_ref FROM person_identities pi JOIN persons p ON p.id = pi.person_id
			WHERE pi.project_id = a.project_id AND pi.application_id = a.application_id AND pi.environment_id = a.environment_id
			  AND pi.anonymous_id = a.anonymous_id
			  AND a.occurred_at >= pi.valid_from AND (pi.valid_to IS NULL OR a.occurred_at < pi.valid_to)
			ORDER BY pi.valid_from DESC LIMIT 1
		) ident ON true`
		entityExpr = "COALESCE(ident.subject_ref, a.subject_ref, a.anonymous_id::text)"
	}
	var size int64
	var sample int64
	_ = h.DB.Raw("SELECT COUNT(*) FROM events a"+joinSQL+" WHERE "+where, args...).Scan(&sample).Error
	query := fmt.Sprintf(`SELECT COUNT(*) FROM (
		SELECT %s AS entity, COUNT(*) AS c FROM events a%s WHERE %s GROUP BY 1 HAVING COUNT(*) >= ?
	) t`, entityExpr, joinSQL, where)
	qArgs := append(append([]any{}, args...), def.MinCount)
	if err := h.DB.Raw(query, qArgs...).Scan(&size).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "分群计算失败")
		return
	}
	warnings := []string{}
	if sample == 0 {
		warnings = append(warnings, "no_data")
	}
	c.JSON(http.StatusOK, gin.H{
		"data": gin.H{
			"cohort_id": row.ID, "name": row.Name, "version": row.Version, "size": size,
			"unit": def.Unit, "event": def.Event, "min_count": def.MinCount,
			"evaluated_at": now.Format(time.RFC3339),
			"deletion_note": "成员按当前存活事件动态计算；主体删除或到期清理后自动扣减",
		},
		"as_of": now.Format(time.RFC3339), "timezone": scope.Project.Timezone,
		"sample_size": sample, "warnings": warnings,
	})
}

// ---------------- G02 看板与拖拽布局 ----------------

type layoutItem struct {
	ID       string `json:"id"`
	Position int    `json:"position"`
	Size     string `json:"size"`
}

func validWidgetSize(size string) bool {
	switch size {
	case "", "small", "medium", "large", "full":
		return true
	}
	return false
}

func (h *Handler) getDashboard(c *gin.Context) {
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
	var dash storage.Dashboard
	if err := h.DB.Where("id = ? AND project_id = ?", did, pid).First(&dash).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "看板不存在")
		return
	}
	var widgets []storage.DashboardWidget
	h.DB.Where("dashboard_id = ?", did).Order("position ASC, id ASC").Find(&widgets)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"dashboard": dash, "widgets": widgets}})
}

func (h *Handler) updateDashboardWidget(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionCreateInsight, false); !ok {
		return
	}
	did, err1 := uuid.Parse(c.Param("dashboardId"))
	wid, err2 := uuid.Parse(c.Param("widgetId"))
	if err1 != nil || err2 != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "组件不存在")
		return
	}
	var dash storage.Dashboard
	if err := h.DB.Where("id = ? AND project_id = ?", did, pid).First(&dash).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "看板不存在")
		return
	}
	var widget storage.DashboardWidget
	if err := h.DB.Where("id = ? AND dashboard_id = ?", wid, did).First(&widget).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "组件不存在")
		return
	}
	var req struct {
		Title    *string         `json:"title"`
		Position *int            `json:"position"`
		Size     *string         `json:"size"`
		Kind     *string         `json:"kind"`
		Config   json.RawMessage `json:"config"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	if req.Title != nil {
		widget.Title = strings.TrimSpace(*req.Title)
	}
	if req.Position != nil {
		if *req.Position < 0 {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "position", "position 必须为非负整数")
			return
		}
		widget.Position = *req.Position
	}
	if req.Size != nil {
		if !validWidgetSize(*req.Size) {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "size", "size 只能是 small/medium/large/full")
			return
		}
		if *req.Size != "" {
			widget.Size = *req.Size
		}
	}
	if req.Kind != nil && *req.Kind != "" {
		widget.Kind = *req.Kind
	}
	if len(req.Config) > 0 {
		widget.Config = storage.JSON(req.Config)
	}
	if err := h.DB.Save(&widget).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "更新失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": widget})
}

func (h *Handler) deleteDashboardWidget(c *gin.Context) {
	pid, ok := h.parseProjectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionCreateInsight, false); !ok {
		return
	}
	did, err1 := uuid.Parse(c.Param("dashboardId"))
	wid, err2 := uuid.Parse(c.Param("widgetId"))
	if err1 != nil || err2 != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "组件不存在")
		return
	}
	var cnt int64
	h.DB.Model(&storage.Dashboard{}).Where("id = ? AND project_id = ?", did, pid).Count(&cnt)
	if cnt == 0 {
		httpapi.Error(c, http.StatusNotFound, "not_found", "看板不存在")
		return
	}
	res := h.DB.Where("id = ? AND dashboard_id = ?", wid, did).Delete(&storage.DashboardWidget{})
	if res.Error != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "删除失败")
		return
	}
	if res.RowsAffected == 0 {
		httpapi.Error(c, http.StatusNotFound, "not_found", "组件不存在")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *Handler) updateDashboardLayout(c *gin.Context) {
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
		Widgets []layoutItem `json:"widgets"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil || len(req.Widgets) == 0 {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "widgets 必填")
		return
	}
	var existing []storage.DashboardWidget
	if err := h.DB.Where("dashboard_id = ?", did).Find(&existing).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	existingMap := map[uuid.UUID]storage.DashboardWidget{}
	for _, w := range existing {
		existingMap[w.ID] = w
	}
	seen := map[uuid.UUID]bool{}
	for _, item := range req.Widgets {
		id, err := uuid.Parse(item.ID)
		if err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "widgets", "组件 ID 不合法")
			return
		}
		if _, exists := existingMap[id]; !exists {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "widgets", "组件不属于当前看板")
			return
		}
		if seen[id] {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "widgets", "组件重复")
			return
		}
		seen[id] = true
		if item.Position < 0 {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "widgets", "position 必须非负")
			return
		}
		if !validWidgetSize(item.Size) {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "widgets", "size 不合法")
			return
		}
	}
	err = h.DB.Transaction(func(tx *gorm.DB) error {
		for _, item := range req.Widgets {
			id, _ := uuid.Parse(item.ID)
			updates := map[string]any{"position": item.Position}
			if item.Size != "" {
				updates["size"] = item.Size
			}
			if err := tx.Model(&storage.DashboardWidget{}).Where("id = ? AND dashboard_id = ?", id, did).Updates(updates).Error; err != nil {
				return err
			}
		}
		return tx.Model(&storage.Dashboard{}).Where("id = ?", did).Update("updated_at", time.Now().UTC()).Error
	})
	if err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "保存布局失败")
		return
	}
	var widgets []storage.DashboardWidget
	h.DB.Where("dashboard_id = ?", did).Order("position ASC, id ASC").Find(&widgets)
	iam.WriteAudit(h.DB, c, &pid, "dashboard.layout.update", "dashboard", did.String(), "success", map[string]any{"widget_count": len(widgets)})
	c.JSON(http.StatusOK, gin.H{"data": widgets})
}
