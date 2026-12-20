package analytics

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"pulse/apps/server/internal/httpapi"
	"pulse/apps/server/internal/iam"
	"pulse/apps/server/internal/registry"
)

type trendRequest struct {
	EnvironmentID string          `json:"environment_id"`
	ApplicationID string          `json:"application_id"`
	From          string          `json:"from"`
	To            string          `json:"to"`
	Event         string          `json:"event"`
	Aggregation   string          `json:"aggregation"`
	Interval      string          `json:"interval"`
	Breakdown     flexibleStrings `json:"breakdown"`
	Filters       []queryFilter   `json:"filters"`
}

var validAggregations = map[string]bool{
	"event_count": true, "unique_installations": true, "unique_users": true,
	"identified_users": true, "success_rate": true,
	"p50_duration_ms": true, "p95_duration_ms": true, "avg_duration_ms": true,
}

var validIntervals = map[string]bool{"hour": true, "day": true, "week": true, "month": true}

func aggregateExpr(agg string, hasIdentJoin bool) string {
	identKey := "COALESCE(a.anonymous_id::text, a.subject_ref)"
	if hasIdentJoin {
		identKey = "COALESCE(ident.subject_ref, a.subject_ref, a.anonymous_id::text)"
	}
	switch agg {
	case "unique_installations":
		return "COUNT(DISTINCT COALESCE(a.anonymous_id::text, a.subject_ref))"
	case "unique_users":
		return "COUNT(DISTINCT " + identKey + ")"
	case "identified_users":
		return "COUNT(DISTINCT ident.subject_ref)"
	case "success_rate":
		return "CASE WHEN COUNT(*) FILTER (WHERE a.result IN ('success','failed')) = 0 THEN NULL ELSE COUNT(*) FILTER (WHERE a.result = 'success')::double precision / COUNT(*) FILTER (WHERE a.result IN ('success','failed')) END"
	case "p50_duration_ms":
		return "percentile_disc(0.5) WITHIN GROUP (ORDER BY a.duration_ms) FILTER (WHERE a.duration_ms IS NOT NULL)"
	case "p95_duration_ms":
		return "percentile_disc(0.95) WITHIN GROUP (ORDER BY a.duration_ms) FILTER (WHERE a.duration_ms IS NOT NULL)"
	case "avg_duration_ms":
		return "AVG(a.duration_ms) FILTER (WHERE a.duration_ms IS NOT NULL)"
	default:
		return "COUNT(*)"
	}
}

type trendComputation struct {
	Data       map[string]any `json:"data"`
	AsOf       string         `json:"as_of"`
	Timezone   string         `json:"timezone"`
	SampleSize int64          `json:"sample_size"`
	Warnings   []string       `json:"warnings"`
}

func bucketLabel(t time.Time, loc *time.Location, interval string) string {
	lt := t.In(loc)
	switch interval {
	case "hour":
		return lt.Format("2006-01-02 15:04")
	case "week", "month":
		return lt.Format("2006-01-02")
	default:
		return lt.Format("2006-01-02")
	}
}

func truncBucket(t time.Time, loc *time.Location, interval string) time.Time {
	lt := t.In(loc)
	switch interval {
	case "hour":
		return time.Date(lt.Year(), lt.Month(), lt.Day(), lt.Hour(), 0, 0, 0, loc)
	case "week":
		weekday := int(lt.Weekday())
		if weekday == 0 {
			weekday = 7
		}
		d := lt.AddDate(0, 0, -(weekday - 1))
		return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc)
	case "month":
		return time.Date(lt.Year(), lt.Month(), 1, 0, 0, 0, 0, loc)
	default:
		return time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc)
	}
}

func nextBucket(t time.Time, interval string) time.Time {
	switch interval {
	case "hour":
		return t.Add(time.Hour)
	case "week":
		return t.AddDate(0, 0, 7)
	case "month":
		return t.AddDate(0, 1, 0)
	default:
		return t.AddDate(0, 0, 1)
	}
}

func (h *Handler) computeTrends(scope insightScope, from, to time.Time, req trendRequest, defs map[string]registry.EventDefinition) (*trendComputation, error) {
	cat, err := h.currentCatalog()
	if err != nil {
		return nil, err
	}
	if req.Event == "" {
		return nil, errors.New("event required")
	}
	def, ok := defs[req.Event]
	if !ok {
		return nil, fmt.Errorf("event %q is not registered", req.Event)
	}
	if req.Interval == "" {
		req.Interval = "day"
	}
	if !validIntervals[req.Interval] {
		return nil, fmt.Errorf("unsupported interval %q", req.Interval)
	}
	if req.Aggregation == "" {
		req.Aggregation = "event_count"
	}
	if !validAggregations[req.Aggregation] {
		return nil, fmt.Errorf("unsupported aggregation %q", req.Aggregation)
	}
	if len(req.Breakdown) > 2 {
		return nil, errors.New("too many breakdown dimensions (max 2)")
	}
	filterSQL, filterArgs, err := buildSQLFilters(req.Filters, def, cat)
	if err != nil {
		return nil, err
	}
	dimSQL := make([]string, 0, len(req.Breakdown))
	dimNames := make([]string, 0, len(req.Breakdown))
	for _, dim := range req.Breakdown {
		expr, err := breakdownExpr(dim, def, cat)
		if err != nil {
			return nil, err
		}
		dimSQL = append(dimSQL, expr)
		dimNames = append(dimNames, dim)
	}
	baseCond, baseArgs := scope.scopeWhere("a")
	where := baseCond + " AND a.event_name = ? AND a.occurred_at >= ? AND a.occurred_at < ?" + filterSQL
	whereArgs := append([]any{}, baseArgs...)
	whereArgs = append(whereArgs, req.Event, from.UTC(), to.UTC())
	whereArgs = append(whereArgs, filterArgs...)

	hasIdent := req.Aggregation == "unique_users" || req.Aggregation == "identified_users"
	joinSQL := ""
	if hasIdent {
		joinSQL = ` LEFT JOIN LATERAL (
			SELECT p.subject_ref FROM person_identities pi JOIN persons p ON p.id = pi.person_id
			WHERE pi.project_id = a.project_id AND pi.application_id = a.application_id AND pi.environment_id = a.environment_id
			  AND pi.anonymous_id = a.anonymous_id
			  AND a.occurred_at >= pi.valid_from AND (pi.valid_to IS NULL OR a.occurred_at < pi.valid_to)
			ORDER BY pi.valid_from DESC LIMIT 1
		) ident ON true`
	}
	selectDims := ""
	groupDims := ""
	for i, expr := range dimSQL {
		selectDims += fmt.Sprintf(", %s AS dim%d", expr, i+1)
		groupDims += fmt.Sprintf(", %d", i+2)
	}
	aggSQL := aggregateExpr(req.Aggregation, hasIdent)
	bucketExpr := "date_trunc(?, a.occurred_at AT TIME ZONE ?) AT TIME ZONE ?"
	query := fmt.Sprintf(`SELECT %s AS bucket%s, (%s)::double precision AS value
		FROM events a%s
		WHERE %s
		GROUP BY 1%s
		ORDER BY 1`, bucketExpr, selectDims, aggSQL, joinSQL, where, groupDims)
	args := []any{req.Interval, scope.Project.Timezone, scope.Project.Timezone}
	args = append(args, whereArgs...)

	type rawPoint struct {
		Bucket time.Time
		Dims   []string
		Value  *float64
	}
	rows, err := h.DB.Raw(query, args...).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var raw []rawPoint
	for rows.Next() {
		var bucket time.Time
		targets := []any{&bucket}
		dimVals := make([]sql.NullString, len(dimNames))
		for i := range dimVals {
			targets = append(targets, &dimVals[i])
		}
		var value sql.NullFloat64
		targets = append(targets, &value)
		if err := rows.Scan(targets...); err != nil {
			return nil, err
		}
		pt := rawPoint{Bucket: bucket, Dims: make([]string, len(dimNames))}
		for i, dv := range dimVals {
			if dv.Valid {
				pt.Dims[i] = dv.String
			} else {
				pt.Dims[i] = ""
			}
		}
		if value.Valid {
			v := value.Float64
			pt.Value = &v
		}
		raw = append(raw, pt)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Top 20 分组 + 其他
	type dimAgg struct {
		key   string
		vals  []string
		total float64
	}
	aggMap := map[string]*dimAgg{}
	for _, pt := range raw {
		key := strings.Join(pt.Dims, "\x1f")
		da, ok := aggMap[key]
		if !ok {
			da = &dimAgg{key: key, vals: pt.Dims}
			aggMap[key] = da
		}
		if pt.Value != nil {
			da.total += *pt.Value
		}
	}
	aggs := make([]*dimAgg, 0, len(aggMap))
	for _, a := range aggMap {
		aggs = append(aggs, a)
	}
	sort.Slice(aggs, func(i, j int) bool {
		if aggs[i].total == aggs[j].total {
			return aggs[i].key < aggs[j].key
		}
		return aggs[i].total > aggs[j].total
	})
	topKeys := map[string]bool{}
	for i, a := range aggs {
		if i < 20 {
			topKeys[a.key] = true
		}
	}
	// 构造展示维度键与缺失桶填充
	displayVals := func(vals []string) []string {
		out := make([]string, len(vals))
		copy(out, vals)
		return out
	}
	keyToDisplay := map[string][]string{}
	seriesMap := map[string]map[string]*float64{}
	seriesDims := map[string]map[string]string{}
	for _, pt := range raw {
		key := strings.Join(pt.Dims, "\x1f")
		disp := displayVals(pt.Dims)
		if len(dimNames) > 0 && !topKeys[key] {
			for i := range disp {
				disp[i] = "other"
			}
		}
		dispKey := strings.Join(disp, "\x1f")
		if _, ok := keyToDisplay[key]; !ok {
			keyToDisplay[key] = disp
		}
		if seriesMap[dispKey] == nil {
			seriesMap[dispKey] = map[string]*float64{}
			dimsObj := map[string]string{}
			for i, name := range dimNames {
				dimsObj[name] = disp[i]
			}
			seriesDims[dispKey] = dimsObj
		}
		label := bucketLabel(pt.Bucket, scope.Loc, req.Interval)
		v := 0.0
		if pt.Value != nil {
			v = *pt.Value
		}
		if cur, ok := seriesMap[dispKey][label]; ok && cur != nil {
			combined := *cur + v
			seriesMap[dispKey][label] = &combined
		} else {
			val := v
			seriesMap[dispKey][label] = &val
		}
	}
	if len(dimNames) == 0 {
		if seriesMap[""] == nil {
			seriesMap[""] = map[string]*float64{}
			seriesDims[""] = map[string]string{}
		}
	}
	// 时间桶列表
	startBuckets := truncBucket(from, scope.Loc, req.Interval)
	var buckets []string
	for bt := startBuckets; bt.Before(to); bt = nextBucket(bt, req.Interval) {
		buckets = append(buckets, bucketLabel(bt, scope.Loc, req.Interval))
	}
	seriesKeys := make([]string, 0, len(seriesMap))
	for k := range seriesMap {
		seriesKeys = append(seriesKeys, k)
	}
	sort.Strings(seriesKeys)
	points := make([]gin.H, 0)
	seriesOut := make([]gin.H, 0, len(seriesKeys))
	for _, sk := range seriesKeys {
		dimsObj := seriesDims[sk]
		seriesPoints := make([]gin.H, 0, len(buckets))
		for _, b := range buckets {
			val, ok := seriesMap[sk][b]
			var outVal any
			if ok && val != nil {
				outVal = *val
			} else if req.Aggregation == "event_count" || req.Aggregation == "unique_installations" || req.Aggregation == "unique_users" || req.Aggregation == "identified_users" {
				outVal = 0.0
			} else {
				outVal = nil
			}
			seriesPoints = append(seriesPoints, gin.H{"bucket": b, "value": outVal})
			points = append(points, gin.H{"bucket": b, "dimensions": dimsObj, "value": outVal})
		}
		seriesOut = append(seriesOut, gin.H{"dimensions": dimsObj, "points": seriesPoints})
	}

	// sample_size 与 as_of
	var sample struct {
		Count     int64
		MaxRecv   *time.Time
	}
	sampleQ := fmt.Sprintf(`SELECT COUNT(*) AS count, MAX(a.received_at) AS max_recv FROM events a%s WHERE %s`, joinSQL, where)
	if err := h.DB.Raw(sampleQ, whereArgs...).Scan(&sample).Error; err != nil {
		return nil, err
	}
	asOf := time.Now().UTC().Format(time.RFC3339)
	if sample.MaxRecv != nil {
		asOf = sample.MaxRecv.UTC().Format(time.RFC3339)
	}
	warnings := []string{}
	if sample.Count == 0 {
		warnings = append(warnings, "no_data")
	}
	return &trendComputation{
		Data: map[string]any{
			"event": req.Event, "aggregation": req.Aggregation, "interval": req.Interval,
			"breakdown": req.Breakdown, "points": points, "series": seriesOut,
		},
		AsOf: asOf, Timezone: scope.Project.Timezone, SampleSize: sample.Count, Warnings: warnings,
	}, nil
}

func (h *Handler) insightsTrends(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	_, pm, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false)
	if !ok {
		return
	}
	var req trendRequest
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
	reqJSON, _ := json.Marshal(req)
	watermark := h.latestEventWatermark(scope)
	cacheKeyRaw := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s|%s", pid, scope.EnvID, scope.AppID, scope.Project.Timezone, pm.Role, definitionsDigest(defs), reqJSON, watermark)
	sum := sha256.Sum256([]byte(cacheKeyRaw))
	cacheKey := hex.EncodeToString(sum[:])
	if entry, hit := h.cache.get(cacheKey, time.Now().UTC()); hit {
		for k, v := range entry.headers {
			c.Header(k, v)
		}
		c.Header("X-Pulse-Cache", "hit")
		c.Data(entry.status, "application/json", entry.body)
		return
	}
	result, err := h.computeTrends(scope, from, to, req, defs)
	if err != nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "query", err.Error())
		return
	}
	body, _ := json.Marshal(result)
	h.cache.set(cacheKey, cacheEntry{status: http.StatusOK, body: body, headers: map[string]string{"X-Pulse-Cache": "miss"}}, time.Now().UTC())
	c.Header("X-Pulse-Cache", "miss")
	c.Data(http.StatusOK, "application/json", body)
}
