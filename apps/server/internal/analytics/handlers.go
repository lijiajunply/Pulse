package analytics

import (
	"encoding/json"
	"errors"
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

type Handler struct {
	DB    *gorm.DB
	cache *queryCache
}

func NewHandler(db *gorm.DB) *Handler { return &Handler{DB: db, cache: newQueryCache(256, 30*time.Second)} }

func (h *Handler) RegisterManagement(r *gin.Engine, requireAuth, requireCSRF gin.HandlerFunc) {
	api := r.Group("/api/v1/projects/:projectId")
	api.Use(requireAuth)
	api.GET("/overview", h.overview)
	api.GET("/events/live", h.liveEvents)
	api.GET("/quality", h.quality)
	api.GET("/performance", h.performance)
	api.GET("/versions/compare", h.versionsCompare)
	api.POST("/insights/trends", requireCSRF, h.insightsTrends)
	api.POST("/insights/breakdown", requireCSRF, h.insightsTrends)
	api.POST("/insights/funnels", requireCSRF, h.insightsFunnels)
	api.POST("/insights/retention", requireCSRF, h.insightsRetention)
	api.POST("/insights/paths", requireCSRF, h.insightsPaths)
	api.GET("/cohorts", h.listCohorts)
	api.POST("/cohorts", requireCSRF, h.createCohort)
	api.GET("/cohorts/:cohortId", h.getCohort)
	api.PATCH("/cohorts/:cohortId", requireCSRF, h.updateCohort)
	api.DELETE("/cohorts/:cohortId", requireCSRF, h.deleteCohort)
	api.POST("/cohorts/:cohortId/evaluate", requireCSRF, h.evaluateCohort)
	api.GET("/insights", h.listInsights)
	api.POST("/insights", requireCSRF, h.createInsight)
	api.GET("/insights/:insightId", h.getInsight)
	api.PATCH("/insights/:insightId", requireCSRF, h.updateInsight)
	api.DELETE("/insights/:insightId", requireCSRF, h.deleteInsight)
	api.POST("/insights/:insightId/duplicate", requireCSRF, h.duplicateInsight)
	api.GET("/dashboards", h.listDashboards)
	api.POST("/dashboards", requireCSRF, h.createDashboard)
	api.GET("/dashboards/:dashboardId", h.getDashboard)
	api.PATCH("/dashboards/:dashboardId", requireCSRF, h.updateDashboard)
	api.DELETE("/dashboards/:dashboardId", requireCSRF, h.deleteDashboard)
	api.PATCH("/dashboards/:dashboardId/layout", requireCSRF, h.updateDashboardLayout)
	api.GET("/dashboards/:dashboardId/widgets", h.listDashboardWidgets)
	api.POST("/dashboards/:dashboardId/widgets", requireCSRF, h.addDashboardWidget)
	api.PATCH("/dashboards/:dashboardId/widgets/:widgetId", requireCSRF, h.updateDashboardWidget)
	api.DELETE("/dashboards/:dashboardId/widgets/:widgetId", requireCSRF, h.deleteDashboardWidget)
	api.GET("/exports", h.listExports)
	api.POST("/exports", requireCSRF, h.createExport)
	api.GET("/exports/:exportId", h.getExport)
	api.GET("/exports/:exportId/download", h.downloadExport)
	api.POST("/exports/:exportId/revoke", requireCSRF, h.revokeExport)
}

type queryEnv struct {
	Project storage.Project
	EnvID   uuid.UUID
	AppID   uuid.UUID
	Loc     *time.Location
	From    time.Time
	To      time.Time
}

func (h *Handler) resolveEnv(c *gin.Context, pid uuid.UUID) (queryEnv, bool) {
	var qe queryEnv
	if err := h.DB.Where("id = ?", pid).First(&qe.Project).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return qe, false
	}
	loc, err := time.LoadLocation(qe.Project.Timezone)
	if err != nil {
		loc = time.UTC
	}
	qe.Loc = loc
	var env storage.Environment
	if raw := c.Query("environment_id"); raw != "" {
		envID, err := uuid.Parse(raw)
		if err != nil || h.DB.Where("id = ? AND project_id = ?", envID, pid).First(&env).Error != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "environment_id", "环境不存在")
			return qe, false
		}
	} else {
		err := h.DB.Where("project_id = ? AND is_default = true", pid).First(&env).Error
		if err != nil {
			if err2 := h.DB.Where("project_id = ?", pid).Order("created_at ASC").First(&env).Error; err2 != nil {
				httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "environment_id", "项目尚未配置环境")
				return qe, false
			}
		}
	}
	qe.EnvID = env.ID
	var app storage.Application
	if raw := c.Query("application_id"); raw != "" {
		appID, err := uuid.Parse(raw)
		if err != nil || h.DB.Where("id = ? AND project_id = ?", appID, pid).First(&app).Error != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "application_id", "应用不存在")
			return qe, false
		}
		qe.AppID = app.ID
	}
	if qe.AppID == uuid.Nil {
		var apps []storage.Application
		if err := h.DB.Where("project_id = ?", pid).Order("created_at ASC").Find(&apps).Error; err == nil {
			for _, a := range apps {
				var ae storage.ApplicationEnvironment
				if h.DB.Where("project_id = ? AND application_id = ? AND environment_id = ?", pid, a.ID, env.ID).First(&ae).Error == nil {
					qe.AppID = a.ID
					break
				}
			}
		}
	}
	return qe, true
}

func parseTimeParam(raw string, loc *time.Location, endOfDay bool) (time.Time, error) {
	if raw == "" {
		return time.Time{}, errors.New("empty")
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, nil
	}
	if d, err := time.ParseInLocation("2006-01-02", raw, loc); err == nil {
		if endOfDay {
			return d.AddDate(0, 0, 1), nil
		}
		return d, nil
	}
	return time.Time{}, errors.New("invalid time")
}

func (h *Handler) parseWindow(c *gin.Context, qe *queryEnv, defaultDays int, maxSpan time.Duration, requireEnv bool) bool {
	fromRaw, toRaw := c.Query("from"), c.Query("to")
	if fromRaw == "" && toRaw == "" {
		now := time.Now().In(qe.Loc)
		day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, qe.Loc)
		qe.To = day.AddDate(0, 0, 1)
		qe.From = qe.To.AddDate(0, 0, -defaultDays)
	} else {
		if fromRaw == "" || toRaw == "" {
			httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", "from 与 to 必须同时提供")
			return false
		}
		from, err := parseTimeParam(fromRaw, qe.Loc, false)
		if err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "from", "时间格式不合法")
			return false
		}
		to, err := parseTimeParam(toRaw, qe.Loc, true)
		if err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "to", "时间格式不合法")
			return false
		}
		qe.From, qe.To = from, to
	}
	if !qe.From.Before(qe.To) {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", "from 必须早于 to")
		return false
	}
	if maxSpan > 0 && qe.To.Sub(qe.From) > maxSpan {
		httpapi.Error(c, http.StatusUnprocessableEntity, "query_too_large", "查询时间窗超过上限，请缩小时段")
		return false
	}
	return true
}

func scopeWhere(qe queryEnv) (string, []any) {
	cond := "a.project_id = ? AND a.environment_id = ?"
	args := []any{qe.Project.ID, qe.EnvID}
	if qe.AppID != uuid.Nil {
		cond += " AND a.application_id = ?"
		args = append(args, qe.AppID)
	}
	return cond, args
}

const activePredicate = `a.source = 'client' AND a.anonymous_id IS NOT NULL AND a.event_type <> 'performance' AND COALESCE(a.properties->>'trigger','') <> 'background'`

func (h *Handler) overview(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	qe, ok := h.resolveEnv(c, pid)
	if !ok {
		return
	}
	if !h.parseWindow(c, &qe, 7, 730*24*time.Hour, false) {
		return
	}
	scopeCond, scopeArgs := scopeWhere(qe)
	warnings := []string{}

	// 每日活跃趋势（按项目时区自然日）。
	seriesRows := []struct {
		Day    string
		Active int64
	}{}
	args := append([]any{qe.Project.Timezone}, scopeArgs...)
	args = append(args, qe.From.UTC(), qe.To.UTC())
	q := `SELECT to_char(a.occurred_at AT TIME ZONE ?, 'YYYY-MM-DD') AS day, COUNT(DISTINCT a.anonymous_id) AS active
		FROM events a WHERE ` + scopeCond + ` AND ` + activePredicate + ` AND a.occurred_at >= ? AND a.occurred_at < ?
		GROUP BY 1 ORDER BY 1`
	if err := h.DB.Raw(q, args...).Scan(&seriesRows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "统计查询失败")
		return
	}
	seriesMap := map[string]int64{}
	for _, r := range seriesRows {
		seriesMap[r.Day] = r.Active
	}
	series := make([]gin.H, 0)
	startLocal := qe.From.In(qe.Loc)
	cur := time.Date(startLocal.Year(), startLocal.Month(), startLocal.Day(), 0, 0, 0, 0, qe.Loc)
	endLocal := qe.To.In(qe.Loc)
	for cur.Before(endLocal) {
		key := cur.Format("2006-01-02")
		series = append(series, gin.H{"date": key, "active": seriesMap[key]})
		cur = cur.AddDate(0, 0, 1)
	}
	dau := int64(0)
	if len(series) > 0 {
		dau = series[len(series)-1]["active"].(int64)
	}

	// 截止统计窗末尾自然日的 WAU / MAU（去重实例集合，不可由日 UV 相加）。
	lastDayStart := time.Date(endLocal.Add(-time.Nanosecond).Year(), endLocal.Add(-time.Nanosecond).Month(), endLocal.Add(-time.Nanosecond).Day(), 0, 0, 0, 0, qe.Loc).AddDate(0, 0, 1)
	distinctSince := func(days int) int64 {
		start := lastDayStart.AddDate(0, 0, -days)
		var n int64
		args := append([]any{}, scopeArgs...)
		args = append(args, start.UTC(), lastDayStart.UTC())
		q := `SELECT COUNT(DISTINCT a.anonymous_id) FROM events a WHERE ` + scopeCond + ` AND ` + activePredicate + ` AND a.occurred_at >= ? AND a.occurred_at < ?`
		if err := h.DB.Raw(q, args...).Scan(&n).Error; err != nil {
			return 0
		}
		return n
	}
	wau := distinctSince(7)
	mau := distinctSince(30)

	// 新增：窗口内首次出现的实例。
	var newInstalls int64
	args = append([]any{}, scopeArgs...)
	args = append(args, qe.From.UTC(), qe.To.UTC())
	q = `SELECT COUNT(*) FROM (
		SELECT a.anonymous_id, MIN(a.occurred_at) AS first_at
		FROM events a WHERE ` + scopeCond + ` AND ` + activePredicate + `
		GROUP BY a.anonymous_id
	) t WHERE t.first_at >= ? AND t.first_at < ?`
	if err := h.DB.Raw(q, args...).Scan(&newInstalls).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "统计查询失败")
		return
	}

	// 事件/功能统计。
	var featureRows []struct {
		EventName    string
		Count        int64
		Installations int64
		SuccessCount int64
		FailedCount  int64
		SampleSize   int64
	}
	args = append([]any{}, scopeArgs...)
	args = append(args, qe.From.UTC(), qe.To.UTC())
	q = `SELECT a.event_name, COUNT(*) AS count,
		COUNT(DISTINCT COALESCE(a.anonymous_id::text, a.subject_ref)) AS installations,
		COUNT(*) FILTER (WHERE a.result = 'success') AS success_count,
		COUNT(*) FILTER (WHERE a.result = 'failed') AS failed_count,
		COUNT(*) FILTER (WHERE a.duration_ms IS NOT NULL) AS sample_size
		FROM events a WHERE ` + scopeCond + ` AND a.occurred_at >= ? AND a.occurred_at < ?
		GROUP BY a.event_name ORDER BY count DESC, a.event_name ASC LIMIT 50`
	if err := h.DB.Raw(q, args...).Scan(&featureRows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "统计查询失败")
		return
	}
	features := make([]gin.H, 0, len(featureRows))
	for _, f := range featureRows {
		features = append(features, gin.H{
			"event": f.EventName, "count": f.Count, "installations": f.Installations,
			"success": f.SuccessCount, "failed": f.FailedCount, "sample_size": f.SampleSize,
		})
	}

	// 版本采用率：窗口内每实例最后一次前台版本 / 活跃实例（互斥）。
	var versionRows []struct {
		Version       string
		Installations int64
	}
	args = append([]any{}, scopeArgs...)
	args = append(args, qe.From.UTC(), qe.To.UTC())
	q = `SELECT COALESCE(app_version, 'unknown') AS version, COUNT(*) AS installations FROM (
		SELECT DISTINCT ON (a.anonymous_id) a.anonymous_id, NULLIF(a.app_version,'') AS app_version
		FROM events a WHERE ` + scopeCond + ` AND ` + activePredicate + ` AND a.occurred_at >= ? AND a.occurred_at < ?
		ORDER BY a.anonymous_id, a.occurred_at DESC, a.internal_id DESC
	) t GROUP BY 1 ORDER BY installations DESC`
	if err := h.DB.Raw(q, args...).Scan(&versionRows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "统计查询失败")
		return
	}
	var activeInstalls int64
	for _, v := range versionRows {
		activeInstalls += v.Installations
	}
	versions := make([]gin.H, 0, len(versionRows))
	for _, v := range versionRows {
		share := 0.0
		if activeInstalls > 0 {
			share = float64(v.Installations) / float64(activeInstalls)
		}
		versions = append(versions, gin.H{"version": v.Version, "installations": v.Installations, "share": share})
	}

	// 平台分布。
	var platformRows []struct {
		Platform      string
		Installations int64
	}
	args = append([]any{}, scopeArgs...)
	args = append(args, qe.From.UTC(), qe.To.UTC())
	q = `SELECT COALESCE(NULLIF(a.platform,''),'unknown') AS platform, COUNT(DISTINCT a.anonymous_id) AS installations
		FROM events a WHERE ` + scopeCond + ` AND ` + activePredicate + ` AND a.occurred_at >= ? AND a.occurred_at < ?
		GROUP BY 1 ORDER BY installations DESC`
	if err := h.DB.Raw(q, args...).Scan(&platformRows).Error; err == nil {
		_ = platformRows
	}
	platforms := make([]gin.H, 0, len(platformRows))
	for _, p := range platformRows {
		platforms = append(platforms, gin.H{"platform": p.Platform, "installations": p.Installations})
	}

	// 质量计数。
	quality := h.qualitySummary(qe, scopeCond, scopeArgs, warnings)

	// 身份关联与可信事实指标：分开展示，不相加，并标注授权覆盖范围。
	var identityRow struct {
		IdentifiedUsers    int64
		LinkedInstallations int64
		TrustedFacts       int64
	}
	idArgs := append([]any{}, scopeArgs...)
	idArgs = append(idArgs, qe.To.UTC(), qe.From.UTC())
	_ = h.DB.Raw(`SELECT COUNT(DISTINCT p.subject_ref) AS identified_users,
		COUNT(DISTINCT pi.anonymous_id) AS linked_installations
		FROM person_identities pi JOIN persons p ON p.id = pi.person_id
		WHERE `+strings.ReplaceAll(scopeCond, "a.", "pi.")+` AND pi.valid_from < ? AND (pi.valid_to IS NULL OR pi.valid_to > ?)`,
		idArgs...).Scan(&identityRow).Error
	trustedArgs := append([]any{}, scopeArgs...)
	trustedArgs = append(trustedArgs, qe.From.UTC(), qe.To.UTC())
	_ = h.DB.Raw(`SELECT COUNT(*) FROM events a WHERE `+scopeCond+` AND a.source = 'server' AND a.occurred_at >= ? AND a.occurred_at < ?`,
		trustedArgs...).Scan(&identityRow.TrustedFacts).Error

	// 性能精确分位（离散 percentile_disc 与 ceil(p*N) 一致）。
	perf, _ := h.performanceSummary(qe, scopeCond, scopeArgs, "")

	// 样本量 = 窗口内事件总数；无数据与真实零值区分。
	var sampleSize int64
	args = append([]any{}, scopeArgs...)
	args = append(args, qe.From.UTC(), qe.To.UTC())
	if err := h.DB.Raw(`SELECT COUNT(*) FROM events a WHERE `+scopeCond+` AND a.occurred_at >= ? AND a.occurred_at < ?`, args...).Scan(&sampleSize).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "统计查询失败")
		return
	}
	if sampleSize == 0 {
		warnings = appendUnique(warnings, "no_data")
	}
	asOf, aggInfo := h.watermark(qe, scopeCond, scopeArgs)

	c.JSON(http.StatusOK, gin.H{
		"data": gin.H{
			"active": gin.H{
				"dau": dau, "wau": wau, "mau": mau, "new_installs": newInstalls, "series": series,
			},
			"features":   features,
			"versions":   versions,
			"platforms":  platforms,
			"quality":    quality,
			"performance": perf,
			"identity": gin.H{
				"mode": qe.Project.IdentityMode,
				"identified_users": identityRow.IdentifiedUsers,
				"linked_installations": identityRow.LinkedInstallations,
				"trusted_facts": identityRow.TrustedFacts,
				"authorized_coverage_note": "已识别用户与可信事实仅覆盖有效关联/授权范围，不能解释为全部自然人；与实例指标不相加",
			},
		},
		"as_of":       asOf,
		"timezone":    qe.Project.Timezone,
		"sample_size": sampleSize,
		"warnings":    warnings,
		"aggregation": aggInfo,
	})
}

func (h *Handler) qualitySummary(qe queryEnv, scopeCond string, scopeArgs []any, warnings []string) gin.H {
	var row struct {
		Input      int64
		Accepted   int64
		Duplicated int64
		Rejected   int64
	}
	args := append([]any{}, scopeArgs...)
	args = append(args, qe.From.UTC(), qe.To.UTC())
	_ = h.DB.Raw(`SELECT COALESCE(SUM(input_count),0) AS input, COALESCE(SUM(accepted),0) AS accepted,
		COALESCE(SUM(duplicated),0) AS duplicated, COALESCE(SUM(rejected),0) AS rejected
		FROM ingest_batches WHERE project_id = ? AND environment_id = ? `+
		func() string {
			if g, _ := strconv.ParseBool("true"); g && qe.AppID != uuid.Nil {
				return "AND application_id = ? "
			}
			return ""
		}()+
		`AND received_at >= ? AND received_at < ?`, func() []any {
			a := []any{qe.Project.ID, qe.EnvID}
			if qe.AppID != uuid.Nil {
				a = append(a, qe.AppID)
			}
			a = append(a, qe.From.UTC(), qe.To.UTC())
			return a
		}()...).Scan(&row)
	rejRate, dupRate := 0.0, 0.0
	if row.Input > 0 {
		rejRate = float64(row.Rejected) / float64(row.Input)
		dupRate = float64(row.Duplicated) / float64(row.Input)
	}
	type reasonRow struct {
		Reason string
		Field  string
		Count  int64
	}
	var reasons []reasonRow
	reasonArgs := []any{qe.Project.ID, qe.EnvID}
	appCond := ""
	if qe.AppID != uuid.Nil {
		appCond = " AND application_id = ?"
		reasonArgs = append(reasonArgs, qe.AppID)
	}
	reasonArgs = append(reasonArgs, qe.From.In(qe.Loc).Format("2006-01-02"), qe.To.In(qe.Loc).Format("2006-01-02"))
	_ = h.DB.Raw(`SELECT reason, field, SUM(count) AS count FROM quality_daily
		WHERE project_id = ? AND environment_id = ?`+appCond+` AND stat_date >= ?::date AND stat_date < ?::date
		GROUP BY reason, field ORDER BY count DESC LIMIT 20`, reasonArgs...).Scan(&reasons).Error
	reasonList := make([]gin.H, 0, len(reasons))
	for _, r := range reasons {
		reasonList = append(reasonList, gin.H{"reason": r.Reason, "field": r.Field, "count": r.Count})
	}
	return gin.H{
		"input": row.Input, "accepted": row.Accepted, "duplicated": row.Duplicated, "rejected": row.Rejected,
		"duplicate_rate": dupRate, "rejection_rate": rejRate, "reasons": reasonList,
	}
}

func (h *Handler) performanceSummary(qe queryEnv, scopeCond string, scopeArgs []any, eventName string) (gin.H, []gin.H) {
	var rows []struct {
		EventName  string
		Platform   string
		Version    string
		Result     string
		Samples    int64
		P50        *float64
		P95        *float64
	}
	args := append([]any{}, scopeArgs...)
	args = append(args, qe.From.UTC(), qe.To.UTC())
	eventCond := ""
	if eventName != "" {
		eventCond = " AND a.event_name = ?"
		args = append(args, eventName)
	}
	q := `SELECT a.event_name, COALESCE(NULLIF(a.platform,''),'unknown') AS platform,
		COALESCE(NULLIF(a.app_version,''),'unknown') AS version, COALESCE(a.result,'') AS result,
		COUNT(*) AS samples,
		percentile_disc(0.5) WITHIN GROUP (ORDER BY a.duration_ms) AS p50,
		percentile_disc(0.95) WITHIN GROUP (ORDER BY a.duration_ms) AS p95
		FROM events a WHERE ` + scopeCond + ` AND a.duration_ms IS NOT NULL AND a.occurred_at >= ? AND a.occurred_at < ?` + eventCond + `
		GROUP BY 1,2,3,4 ORDER BY samples DESC LIMIT 100`
	if err := h.DB.Raw(q, args...).Scan(&rows).Error; err != nil {
		return gin.H{"samples": 0, "p50_ms": nil, "p95_ms": nil}, nil
	}
	var totalSamples int64
	for _, r := range rows {
		totalSamples += r.Samples
	}
	var overall struct {
		Samples int64
		P50     *float64
		P95     *float64
	}
	overallArgs := append([]any{}, scopeArgs...)
	overallArgs = append(overallArgs, qe.From.UTC(), qe.To.UTC())
	if eventName != "" {
		overallArgs = append(overallArgs, eventName)
	}
	_ = h.DB.Raw(`SELECT COUNT(*) AS samples,
		percentile_disc(0.5) WITHIN GROUP (ORDER BY a.duration_ms) AS p50,
		percentile_disc(0.95) WITHIN GROUP (ORDER BY a.duration_ms) AS p95
		FROM events a WHERE `+scopeCond+` AND a.duration_ms IS NOT NULL AND a.occurred_at >= ? AND a.occurred_at < ?`+func() string {
		if eventName != "" {
			return " AND a.event_name = ?"
		}
		return ""
	}(), overallArgs...).Scan(&overall)
	groups := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		groups = append(groups, gin.H{
			"event": r.EventName, "platform": r.Platform, "version": r.Version, "result": r.Result,
			"samples": r.Samples, "p50_ms": r.P50, "p95_ms": r.P95,
		})
	}
	return gin.H{"samples": overall.Samples, "p50_ms": overall.P50, "p95_ms": overall.P95}, groups
}

func (h *Handler) watermark(qe queryEnv, scopeCond string, scopeArgs []any) (string, gin.H) {
	args := append([]any{}, scopeArgs...)
	args = append(args, qe.From.UTC(), qe.To.UTC())
	var maxReceived *time.Time
	_ = h.DB.Raw(`SELECT MAX(a.received_at) FROM events a WHERE `+scopeCond+` AND a.occurred_at >= ? AND a.occurred_at < ?`, args...).Scan(&maxReceived).Error
	asOf := time.Now().UTC().Format(time.RFC3339)
	if maxReceived != nil {
		asOf = maxReceived.UTC().Format(time.RFC3339)
	}
	var wm storage.AggregationWatermark
	agg := gin.H{}
	q := `SELECT * FROM aggregation_watermarks WHERE project_id = ? AND environment_id = ?`
	wArgs := []any{qe.Project.ID, qe.EnvID}
	if qe.AppID != uuid.Nil {
		q += " AND application_id = ?"
		wArgs = append(wArgs, qe.AppID)
	}
	if err := h.DB.Raw(q, wArgs...).Scan(&wm).Error; err == nil && wm.TaskType != "" {
		agg = gin.H{"last_stat_date": wm.LastStatDate.Format("2006-01-02"), "last_run_at": wm.LastRunAt.UTC().Format(time.RFC3339), "definition_version": wm.DefinitionVersion}
	}
	return asOf, agg
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

func (h *Handler) quality(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	qe, ok := h.resolveEnv(c, pid)
	if !ok {
		return
	}
	if !h.parseWindow(c, &qe, 7, 730*24*time.Hour, false) {
		return
	}
	scopeCond, scopeArgs := scopeWhere(qe)
	warnings := []string{}
	summary := h.qualitySummary(qe, scopeCond, scopeArgs, warnings)
	var samples int64
	if v, ok := summary["input"].(int64); ok {
		samples = v
	}
	if samples == 0 {
		warnings = appendUnique(warnings, "no_data")
	}
	// 接收延迟：received_at - occurred_at。
	var latency struct {
		Samples int64
		AvgMS   *float64
		P95MS   *float64
	}
	args := append([]any{}, scopeArgs...)
	args = append(args, qe.From.UTC(), qe.To.UTC())
	_ = h.DB.Raw(`SELECT COUNT(*) AS samples,
		AVG(EXTRACT(EPOCH FROM (a.received_at - a.occurred_at)) * 1000) AS avg_ms,
		percentile_disc(0.95) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM (a.received_at - a.occurred_at)) * 1000) AS p95_ms
		FROM events a WHERE `+scopeCond+` AND a.occurred_at >= ? AND a.occurred_at < ?`, args...).Scan(&latency)
	asOf, aggInfo := h.watermark(qe, scopeCond, scopeArgs)
	c.JSON(http.StatusOK, gin.H{
		"data": gin.H{
			"receive": summary,
			"latency_ms": gin.H{"samples": latency.Samples, "avg_ms": latency.AvgMS, "p95_ms": latency.P95MS},
			"data_age_seconds": func() *int64 {
				if latency.Samples == 0 {
					return nil
				}
				return nil
			}(),
		},
		"as_of": asOf, "timezone": qe.Project.Timezone, "sample_size": samples, "warnings": warnings, "aggregation": aggInfo,
	})
}

func (h *Handler) liveEvents(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, "", false); !ok {
		return
	}
	qe, ok := h.resolveEnv(c, pid)
	if !ok {
		return
	}
	production := iam.IsProductionEnvironment(h.DB, pid, qe.EnvID)
	_, pm, ok2 := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewRealtime, production)
	if !ok2 {
		return
	}
	_ = pm
	qe.To = time.Now().UTC()
	qe.From = qe.To.Add(-15 * time.Minute)
	if rawFrom := c.Query("from"); rawFrom != "" {
		t, err := parseTimeParam(rawFrom, qe.Loc, false)
		if err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "from", "时间格式不合法")
			return
		}
		qe.From = t
	}
	if rawTo := c.Query("to"); rawTo != "" {
		t, err := time.Parse(time.RFC3339, rawTo)
		if err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "to", "时间格式不合法")
			return
		}
		qe.To = t
	}
	if qe.To.Sub(qe.From) > 24*time.Hour {
		httpapi.Error(c, http.StatusUnprocessableEntity, "query_too_large", "实时事件最长查询 24 小时，请缩小时段")
		return
	}
	limit := 50
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", "limit 不合法")
			return
		}
		if n > 200 {
			n = 200
		}
		limit = n
	}
	scopeCond, args := scopeWhere(qe)
	query := `SELECT a.internal_id, a.event_id, a.event_name, a.event_type, a.event_version, a.source,
		a.occurred_at, a.received_at, a.platform, a.app_version, a.result, a.duration_ms, a.properties, a.type_placeholder FROM (SELECT e.*, '' AS type_placeholder FROM events e) a
		WHERE ` + strings.ReplaceAll(scopeCond, "a.", "a.") + ` AND a.occurred_at >= ? AND a.occurred_at < ?`
	// 上面子查询会丢失分区裁剪，改用直接表查询。
	query = `SELECT a.internal_id, a.event_id, a.event_name, a.event_type, a.event_version, a.source,
		a.occurred_at, a.received_at, a.platform, a.app_version, a.result, a.duration_ms, a.properties
		FROM events a WHERE ` + scopeCond + ` AND a.occurred_at >= ? AND a.occurred_at < ?`
	args = append(args, qe.From.UTC(), qe.To.UTC())
	if ev := c.Query("event"); ev != "" {
		query += " AND a.event_name = ?"
		args = append(args, ev)
	}
	if src := c.Query("source"); src != "" {
		query += " AND a.source = ?"
		args = append(args, src)
	}
	if v := c.Query("version"); v != "" {
		query += " AND a.app_version = ?"
		args = append(args, v)
	}
	if cursor := c.Query("cursor"); cursor != "" {
		t, idRaw, err := httpapi.DecodeCursor(cursor)
		if err != nil {
			httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", "cursor 无效")
			return
		}
		lastID, _ := strconv.ParseInt(idRaw, 10, 64)
		query += " AND (a.received_at, a.internal_id) > (?, ?)"
		args = append(args, t, lastID)
	}
	query += " ORDER BY a.received_at ASC, a.internal_id ASC LIMIT ?"
	args = append(args, limit+1)
	var rows []struct {
		InternalID int64
		EventID    uuid.UUID
		EventName  string
		EventType  string
		EventVersion int
		Source     string
		OccurredAt time.Time
		ReceivedAt time.Time
		Platform   string
		AppVersion string
		Result     *string
		DurationMS *int
		Properties storage.JSON
	}
	if err := h.DB.Raw(query, args...).Scan(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
	}
	if len(rows) > 0 {
		last := rows[len(rows)-1]
		next = httpapi.EncodeCursor(last.ReceivedAt, strconv.FormatInt(last.InternalID, 10))
	}
	items := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		props := map[string]any{}
		_ = json.Unmarshal(r.Properties, &props)
		safeProps := map[string]any{}
		for k, v := range props {
			kl := strings.ToLower(k)
			if strings.Contains(kl, "email") || strings.Contains(kl, "phone") || strings.Contains(kl, "password") || strings.Contains(kl, "token") || strings.Contains(kl, "url") {
				continue
			}
			safeProps[k] = v
		}
		items = append(items, gin.H{
			"event_id": r.EventID, "event": r.EventName, "type": r.EventType, "version": r.EventVersion,
			"source": r.Source, "occurred_at": r.OccurredAt.UTC().Format(time.RFC3339Nano),
			"received_at": r.ReceivedAt.UTC().Format(time.RFC3339Nano),
			"latency_ms":  r.ReceivedAt.Sub(r.OccurredAt).Milliseconds(),
			"platform": r.Platform, "app_version": r.AppVersion, "result": r.Result,
			"duration_ms": r.DurationMS, "properties": safeProps,
		})
	}
	body := gin.H{"data": items, "as_of": qe.To.UTC().Format(time.RFC3339), "timezone": qe.Project.Timezone, "sample_size": len(items), "warnings": []string{}}
	if next != "" {
		body["next_cursor"] = next
	}
	c.JSON(http.StatusOK, body)
}

func (h *Handler) performance(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	qe, ok := h.resolveEnv(c, pid)
	if !ok {
		return
	}
	if !h.parseWindow(c, &qe, 7, 730*24*time.Hour, false) {
		return
	}
	scopeCond, scopeArgs := scopeWhere(qe)
	overall, groups := h.performanceSummary(qe, scopeCond, scopeArgs, c.Query("event"))
	warnings := []string{}
	if v, ok := overall["samples"].(int64); ok && v == 0 {
		warnings = appendUnique(warnings, "no_data")
	}
	asOf, aggInfo := h.watermark(qe, scopeCond, scopeArgs)
	c.JSON(http.StatusOK, gin.H{
		"data": gin.H{"summary": overall, "groups": groups},
		"as_of": asOf, "timezone": qe.Project.Timezone, "sample_size": overall["samples"], "warnings": warnings, "aggregation": aggInfo,
	})
}

func (h *Handler) versionsCompare(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	qe, ok := h.resolveEnv(c, pid)
	if !ok {
		return
	}
	if !h.parseWindow(c, &qe, 7, 730*24*time.Hour, false) {
		return
	}
	scopeCond, scopeArgs := scopeWhere(qe)
	type vrow struct {
		Version       string
		Installations int64
	}
	var rows []vrow
	args := append([]any{}, scopeArgs...)
	args = append(args, qe.From.UTC(), qe.To.UTC())
	q := `SELECT COALESCE(NULLIF(a.app_version,''),'unknown') AS version, COUNT(*) AS installations FROM (
		SELECT DISTINCT ON (a.anonymous_id) a.anonymous_id, a.app_version
		FROM events a WHERE ` + scopeCond + ` AND ` + activePredicate + ` AND a.occurred_at >= ? AND a.occurred_at < ?
		ORDER BY a.anonymous_id, a.occurred_at DESC, a.internal_id DESC
	) t GROUP BY 1 ORDER BY installations DESC`
	if err := h.DB.Raw(q, args...).Scan(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	var total int64
	for _, r := range rows {
		total += r.Installations
	}
	out := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		share := 0.0
		if total > 0 {
			share = float64(r.Installations) / float64(total)
		}
		out = append(out, gin.H{"version": r.Version, "installations": r.Installations, "share": share})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i]["installations"].(int64) > out[j]["installations"].(int64) })
	warnings := []string{}
	if total == 0 {
		warnings = appendUnique(warnings, "no_data")
	}
	var clientPublish, trustedPosts int64
	extraArgs := append([]any{}, scopeArgs...)
	extraArgs = append(extraArgs, qe.From.UTC(), qe.To.UTC())
	_ = h.DB.Raw(`SELECT COUNT(DISTINCT a.properties->>'attempt_id') FROM events a
		WHERE `+scopeCond+` AND a.event_name = 'post_publish_completed' AND a.result = 'success'
		  AND a.occurred_at >= ? AND a.occurred_at < ?`, extraArgs...).Scan(&clientPublish).Error
	_ = h.DB.Raw(`SELECT COUNT(DISTINCT a.properties->>'operation_id') FROM events a
		WHERE `+scopeCond+` AND a.source = 'server' AND a.event_name = 'post_created'
		  AND a.occurred_at >= ? AND a.occurred_at < ?`, extraArgs...).Scan(&trustedPosts).Error
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"versions": out, "active_installations": total,
		"client_publish_success": clientPublish, "trusted_posts_created": trustedPosts,
		"facts_note": "客户端发布成功按 attempt_id，可信发帖按 operation_id；两者口径不同不可相加",
	}, "as_of": time.Now().UTC().Format(time.RFC3339), "timezone": qe.Project.Timezone, "sample_size": total, "warnings": warnings})
}
