package analytics

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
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

var validExportKinds = map[string]bool{"trends": true, "funnels": true, "retention": true, "overview": true}

func randomTokenHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return strings.Repeat("0", n*2)
	}
	return hex.EncodeToString(b)
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ProcessExports 由 Worker 调用：执行 pending 导出任务并写出短时有效载荷。
func ProcessExports(db *gorm.DB, now time.Time) (int, error) {
	var jobs []storage.ExportJob
	if err := db.Where("status = ?", "pending").Order("created_at ASC").Limit(20).Find(&jobs).Error; err != nil {
		return 0, err
	}
	// 标记过期 ready/revoked 对象。
	_ = db.Model(&storage.ExportJob{}).
		Where("status = ? AND expires_at IS NOT NULL AND expires_at < ?", "ready", now.UTC()).
		Update("status", "expired").Error
	processed := 0
	for i := range jobs {
		job := &jobs[i]
		_ = db.Model(&storage.ExportJob{}).Where("id = ? AND status = ?", job.ID, "pending").
			Updates(map[string]any{"status": "running", "updated_at": now.UTC()}).Error
		payload, rowCount, err := buildExportPayload(db, *job, now)
		if err != nil {
			code := "export_failed"
			_ = db.Model(&storage.ExportJob{}).Where("id = ?", job.ID).Updates(map[string]any{
				"status": "failed", "error_code": code, "updated_at": now.UTC(),
			}).Error
			continue
		}
		expires := now.UTC().Add(15 * time.Minute)
		filename := fmt.Sprintf("pulse-%s-%s.json", job.Kind, now.UTC().Format("20060102T150405Z"))
		if err := db.Model(&storage.ExportJob{}).Where("id = ?", job.ID).Updates(map[string]any{
			"status": "ready", "payload": storage.JSON(payload), "row_count": rowCount,
			"filename": filename, "expires_at": expires, "updated_at": now.UTC(), "error_code": nil,
		}).Error; err != nil {
			continue
		}
		processed++
	}
	return processed, nil
}

func buildExportPayload(db *gorm.DB, job storage.ExportJob, now time.Time) ([]byte, int64, error) {
	h := &Handler{DB: db}
	var query map[string]any
	if len(job.Query) > 0 {
		_ = json.Unmarshal(job.Query, &query)
	}
	envRaw, _ := query["environment_id"].(string)
	appRaw, _ := query["application_id"].(string)
	fromRaw, _ := query["from"].(string)
	toRaw, _ := query["to"].(string)
	var proj storage.Project
	if err := db.Where("id = ?", job.ProjectID).First(&proj).Error; err != nil {
		return nil, 0, err
	}
	loc, err := time.LoadLocation(proj.Timezone)
	if err != nil {
		loc = time.UTC
	}
	scope := insightScope{Project: proj, Loc: loc}
	if envRaw != "" {
		envID, err := uuid.Parse(envRaw)
		if err != nil {
			return nil, 0, errors.New("invalid environment_id")
		}
		scope.EnvID = envID
	} else if job.EnvironmentID != uuid.Nil {
		scope.EnvID = job.EnvironmentID
	}
	if appRaw != "" {
		appID, err := uuid.Parse(appRaw)
		if err == nil {
			scope.AppID = appID
		}
	} else if job.ApplicationID != nil {
		scope.AppID = *job.ApplicationID
	}
	var from, to time.Time
	if fromRaw != "" {
		from, err = parseInsightTime(fromRaw, loc)
		if err != nil {
			return nil, 0, errors.New("invalid from")
		}
	}
	if toRaw != "" {
		to, err = parseInsightTime(toRaw, loc)
		if err != nil {
			return nil, 0, errors.New("invalid to")
		}
	}
	if from.IsZero() || to.IsZero() {
		day := time.Date(now.In(loc).Year(), now.In(loc).Month(), now.In(loc).Day(), 0, 0, 0, 0, loc)
		to = day.AddDate(0, 0, 1)
		from = to.AddDate(0, 0, -7)
	}
	if !from.Before(to) {
		return nil, 0, errors.New("from must precede to")
	}
	defs, err := h.latestDefinitions(job.ProjectID)
	if err != nil {
		return nil, 0, err
	}
	var result any
	switch job.Kind {
	case "trends":
		var req trendRequest
		raw, _ := json.Marshal(query)
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, 0, err
		}
		comp, err := h.computeTrends(scope, from, to, req, defs)
		if err != nil {
			return nil, 0, err
		}
		result = comp
	case "funnels":
		var req funnelRequest
		raw, _ := json.Marshal(query)
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, 0, err
		}
		comp, err := h.computeFunnels(scope, from, to, req, defs, now)
		if err != nil {
			return nil, 0, err
		}
		result = comp
	case "retention":
		var req retentionRequest
		raw, _ := json.Marshal(query)
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, 0, err
		}
		comp, err := h.computeRetention(scope, from, to, req, defs, now)
		if err != nil {
			return nil, 0, err
		}
		result = comp
	case "overview":
		comp, err := h.computeOverviewExport(scope, from, to)
		if err != nil {
			return nil, 0, err
		}
		result = comp
	default:
		return nil, 0, errors.New("unsupported export kind")
	}
	payload, err := json.Marshal(map[string]any{
		"export_kind": job.Kind, "generated_at": now.UTC().Format(time.RFC3339),
		"project_id": job.ProjectID, "result": result,
	})
	if err != nil {
		return nil, 0, err
	}
	return payload, estimateRows(result), nil
}

func estimateRows(result any) int64 {
	raw, _ := json.Marshal(result)
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return 1
	}
	data, _ := obj["data"].(map[string]any)
	for _, key := range []string{"points", "steps", "cohorts", "features"} {
		if list, ok := data[key].([]any); ok {
			return int64(len(list))
		}
	}
	return 1
}

func (h *Handler) computeOverviewExport(scope insightScope, from, to time.Time) (gin.H, error) {
	cond, args := scope.scopeWhere("a")
	activeCond := cond + ` AND a.source = 'client' AND a.anonymous_id IS NOT NULL AND a.event_type <> 'performance' AND COALESCE(a.properties->>'trigger','') <> 'background'`
	var active struct {
		DAU int64
		WAU int64
		MAU int64
	}
	// 以窗口最后自然日截至计算，保持与概览口径一致。
	endLocal := to.In(scope.Loc)
	dayStart := time.Date(endLocal.Year(), endLocal.Month(), endLocal.Day(), 0, 0, 0, 0, scope.Loc)
	if endLocal.Equal(dayStart) {
		dayStart = dayStart.AddDate(0, 0, -1)
	}
	for idx, days := range []int{1, 7, 30} {
		q := `SELECT COUNT(DISTINCT a.anonymous_id) FROM events a WHERE ` + activeCond + ` AND a.occurred_at >= ? AND a.occurred_at < ?`
		a := append([]any{}, args...)
		a = append(a, dayStart.AddDate(0, -days, 0).UTC(), dayStart.AddDate(0, 0, 1).UTC())
		var n int64
		if err := h.DB.Raw(q, a...).Scan(&n).Error; err != nil {
			return nil, err
		}
		switch idx {
		case 0:
			active.DAU = n
		case 1:
			active.WAU = n
		case 2:
			active.MAU = n
		}
	}
	var features []struct {
		EventName string
		Count     int64
		Success   int64
		Failed    int64
	}
	fa := append([]any{}, args...)
	fa = append(fa, from.UTC(), to.UTC())
	if err := h.DB.Raw(`SELECT a.event_name, COUNT(*) AS count,
		COUNT(*) FILTER (WHERE a.result='success') AS success,
		COUNT(*) FILTER (WHERE a.result='failed') AS failed
		FROM events a WHERE `+cond+` AND a.occurred_at >= ? AND a.occurred_at < ? GROUP BY a.event_name ORDER BY count DESC LIMIT 50`, fa...).Scan(&features).Error; err != nil {
		return nil, err
	}
	featureRows := make([]gin.H, 0, len(features))
	var sample int64
	for _, f := range features {
		sample += f.Count
		featureRows = append(featureRows, gin.H{"event": f.EventName, "count": f.Count, "success": f.Success, "failed": f.Failed})
	}
	return gin.H{
		"data": gin.H{"active": active, "features": featureRows},
		"as_of": time.Now().UTC().Format(time.RFC3339), "timezone": scope.Project.Timezone, "sample_size": sample,
	}, nil
}

func (h *Handler) validateExportQuery(kind string, query json.RawMessage, pid uuid.UUID) (json.RawMessage, error) {
	defs, err := h.latestDefinitions(pid)
	if err != nil {
		return nil, err
	}
	if kind == "overview" {
		var obj map[string]any
		if err := json.Unmarshal(query, &obj); err != nil || obj == nil {
			return nil, errors.New("query must be a JSON object")
		}
		return query, nil
	}
	insightKind := kind
	switch kind {
	case "trends":
		insightKind = "trend"
	case "funnels":
		insightKind = "funnel"
	}
	if err := h.validateInsightQuery(insightKind, query, defs); err != nil {
		return nil, err
	}
	return query, nil
}

func (h *Handler) createExport(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionRequestExport, false); !ok {
		return
	}
	var req struct {
		Kind      string          `json:"kind"`
		Query     json.RawMessage `json:"query"`
		InsightID string          `json:"insight_id"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	var kind string
	var query json.RawMessage
	if req.InsightID != "" {
		iid, err := uuid.Parse(req.InsightID)
		if err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "insight_id", "insight_id 不合法")
			return
		}
		row, ok := h.loadInsight(c, pid, iid)
		if !ok {
			return
		}
		switch row.Kind {
		case "trend", "breakdown":
			kind = "trends"
		case "funnel":
			kind = "funnels"
		case "retention":
			kind = "retention"
		default:
			httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_kind", "该分析类型暂不支持聚合导出")
			return
		}
		query = json.RawMessage(row.Query)
	} else {
		kind = req.Kind
		query = req.Query
	}
	if !validExportKinds[kind] {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "kind", "kind 不合法")
		return
	}
	if len(query) == 0 {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "query 必填")
		return
	}
	// 规范化环境/应用范围，保证导出来源明确且限定单项目。
	var obj map[string]any
	if err := json.Unmarshal(query, &obj); err != nil || obj == nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "query", "query 必须是 JSON 对象")
		return
	}
	envRaw, _ := obj["environment_id"].(string)
	appRaw, _ := obj["application_id"].(string)
	scope, ok := h.resolveInsightScope(c, pid, envRaw, appRaw)
	if !ok {
		return
	}
	obj["environment_id"] = scope.EnvID.String()
	if scope.AppID != uuid.Nil {
		obj["application_id"] = scope.AppID.String()
	} else {
		delete(obj, "application_id")
	}
	query, _ = json.Marshal(obj)
	if _, err := h.validateExportQuery(kind, query, pid); err != nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "query", err.Error())
		return
	}
	token := randomTokenHex(24)
	expires := time.Now().UTC().Add(15 * time.Minute)
	actor, _ := iam.ActorFrom(c)
	accID, _ := uuid.Parse(actor.AccountID)
	var appID *uuid.UUID
	if scope.AppID != uuid.Nil {
		appID = &scope.AppID
	}
	now := time.Now().UTC()
	job := storage.ExportJob{
		ID: uuid.New(), ProjectID: pid, ApplicationID: appID, EnvironmentID: scope.EnvID,
		Kind: kind, Query: storage.JSON(query), Status: "pending", RowCount: 0,
		DownloadTokenHash: tokenHash(token), ExpiresAt: &expires, CreatedBy: &accID,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := h.DB.Create(&job).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "创建导出失败")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "export.create", "export", job.ID.String(), "success", map[string]any{"kind": kind, "environment_id": scope.EnvID.String()})
	c.JSON(http.StatusAccepted, gin.H{"data": gin.H{
		"id": job.ID, "kind": job.Kind, "status": job.Status, "created_at": job.CreatedAt,
		"expires_at": job.ExpiresAt, "download_token": token,
		"download_hint": "短时有效；下载需当前项目权限与 X-Pulse-Export-Token 请求头",
	}})
}

func (h *Handler) listExports(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionRequestExport, false); !ok {
		return
	}
	params, err := httpapi.ParseList(c)
	if err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", err.Error())
		return
	}
	q := h.DB.Where("project_id = ?", pid).Order("created_at DESC, id DESC").Limit(params.Limit + 1)
	if params.CursorTime != nil {
		cid, _ := uuid.Parse(params.CursorID)
		q = q.Where("(created_at, id) < (?, ?)", *params.CursorTime, cid)
	}
	var rows []storage.ExportJob
	if err := q.Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	next := ""
	if len(rows) > params.Limit {
		rows = rows[:params.Limit]
		last := rows[len(rows)-1]
		next = httpapi.EncodeCursor(last.CreatedAt, last.ID.String())
	}
	items := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		items = append(items, exportView(r, time.Now().UTC()))
	}
	out := gin.H{"data": items}
	if next != "" {
		out["next_cursor"] = next
	}
	c.JSON(http.StatusOK, out)
}

func exportView(job storage.ExportJob, now time.Time) gin.H {
	status := job.Status
	if status == "ready" && job.ExpiresAt != nil && !job.ExpiresAt.After(now) {
		status = "expired"
	}
	return gin.H{
		"id": job.ID, "project_id": job.ProjectID, "environment_id": job.EnvironmentID,
		"application_id": job.ApplicationID, "kind": job.Kind, "status": status,
		"filename": job.Filename, "row_count": job.RowCount, "expires_at": job.ExpiresAt,
		"created_at": job.CreatedAt, "updated_at": job.UpdatedAt, "error_code": job.ErrorCode,
	}
}

func (h *Handler) getExport(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionRequestExport, false); !ok {
		return
	}
	eid, err := uuid.Parse(c.Param("exportId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "导出不存在")
		return
	}
	var job storage.ExportJob
	if err := h.DB.Where("id = ? AND project_id = ?", eid, pid).First(&job).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "导出不存在")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": exportView(job, time.Now().UTC())})
}

func (h *Handler) downloadExport(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	// 每次下载重新鉴权：成员被移除或降权后立即拒绝。
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionRequestExport, false); !ok {
		return
	}
	eid, err := uuid.Parse(c.Param("exportId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "导出不存在")
		return
	}
	token := c.GetHeader("X-Pulse-Export-Token")
	if token == "" {
		token = c.Query("token")
	}
	if token == "" {
		httpapi.Error(c, http.StatusForbidden, "missing_token", "缺少导出下载凭证")
		return
	}
	var job storage.ExportJob
	if err := h.DB.Where("id = ? AND project_id = ?", eid, pid).First(&job).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "导出不存在")
		return
	}
	if job.Status != "ready" {
		httpapi.Error(c, http.StatusGone, "export_not_ready", "导出不可下载或已过期/撤销")
		return
	}
	if job.ExpiresAt == nil || !job.ExpiresAt.After(time.Now().UTC()) {
		_ = h.DB.Model(&storage.ExportJob{}).Where("id = ?", job.ID).Update("status", "expired").Error
		httpapi.Error(c, http.StatusGone, "export_expired", "导出已过期")
		return
	}
	if tokenHash(token) != job.DownloadTokenHash {
		httpapi.Error(c, http.StatusForbidden, "invalid_token", "导出下载凭证无效")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "export.download", "export", job.ID.String(), "success", map[string]any{"kind": job.Kind})
	wantCSV := strings.Contains(c.GetHeader("Accept"), "text/csv") || c.Query("format") == "csv"
	filename := job.Filename
	if filename == "" {
		filename = "pulse-export.json"
	}
	if wantCSV {
		csvData, err := payloadToCSV(job.Payload)
		if err != nil {
			httpapi.Error(c, http.StatusInternalServerError, "internal_error", "导出内容损坏")
			return
		}
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, strings.TrimSuffix(filename, ".json")+".csv"))
		c.Data(http.StatusOK, "text/csv; charset=utf-8", csvData)
		return
	}
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Data(http.StatusOK, "application/json", []byte(job.Payload))
}

func payloadToCSV(payload storage.JSON) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(payload, &doc); err != nil {
		return nil, err
	}
	// 展开 result.data 下的首个数组（points/steps/cohorts/features）为扁平行。
	var rows []map[string]any
	result, _ := doc["result"].(map[string]any)
	data, _ := result["data"].(map[string]any)
	for _, key := range []string{"points", "steps", "cohorts", "features"} {
		if list, ok := data[key].([]any); ok {
			for _, item := range list {
				if m, ok := item.(map[string]any); ok {
					rows = append(rows, flattenRow(m))
				}
			}
			break
		}
	}
	if len(rows) == 0 {
		rows = append(rows, map[string]any{"export_kind": doc["export_kind"], "generated_at": doc["generated_at"]})
	}
	colSet := map[string]bool{}
	for _, r := range rows {
		for k := range r {
			colSet[k] = true
		}
	}
	cols := make([]string, 0, len(colSet))
	for k := range colSet {
		cols = append(cols, k)
	}
	sort.Strings(cols)
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write(cols)
	for _, r := range rows {
		record := make([]string, len(cols))
		for i, col := range cols {
			record[i] = fmt.Sprint(r[col])
		}
		_ = w.Write(record)
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

func flattenRow(in map[string]any, prefix ...string) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		key := k
		if len(prefix) > 0 {
			key = strings.Join(append(prefix, k), ".")
		}
		switch typed := v.(type) {
		case map[string]any:
			for kk, vv := range flattenRow(typed, key) {
				out[kk] = vv
			}
		default:
			out[key] = typed
		}
	}
	return out
}

func (h *Handler) revokeExport(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionManageExport, false); !ok {
		return
	}
	eid, err := uuid.Parse(c.Param("exportId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "导出不存在")
		return
	}
	res := h.DB.Model(&storage.ExportJob{}).Where("id = ? AND project_id = ?", eid, pid).
		Updates(map[string]any{"status": "revoked", "updated_at": time.Now().UTC()})
	if res.Error != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "撤销失败")
		return
	}
	if res.RowsAffected == 0 {
		httpapi.Error(c, http.StatusNotFound, "not_found", "导出不存在")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "export.revoke", "export", eid.String(), "success", nil)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"id": eid, "status": "revoked"}})
}

var _ = strconv.Itoa
