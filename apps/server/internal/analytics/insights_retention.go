package analytics

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"pulse/apps/server/internal/httpapi"
	"pulse/apps/server/internal/iam"
	"pulse/apps/server/internal/registry"
)

type retentionRequest struct {
	EnvironmentID string          `json:"environment_id"`
	ApplicationID string          `json:"application_id"`
	From          string          `json:"from"`
	To            string          `json:"to"`
	StartEvent    string          `json:"start_event"`
	ReturnEvent   string          `json:"return_event"`
	Period        string          `json:"period"`
	Days          []int           `json:"days"`
	Weeks         []int           `json:"weeks"`
	Unit          string          `json:"unit"`
	Filters       []queryFilter   `json:"filters"`
}

type retentionComputation struct {
	Data       map[string]any `json:"data"`
	AsOf       string         `json:"as_of"`
	Timezone   string         `json:"timezone"`
	SampleSize int64          `json:"sample_size"`
	Warnings   []string       `json:"warnings"`
}

func validateRetentionRequest(req *retentionRequest, defs map[string]registry.EventDefinition, cat *registry.Catalog) error {
	if req.StartEvent == "" || req.ReturnEvent == "" {
		return errors.New("start_event and return_event required")
	}
	startDef, ok := defs[req.StartEvent]
	if !ok {
		return fmt.Errorf("start_event %q is not registered", req.StartEvent)
	}
	if _, ok := defs[req.ReturnEvent]; !ok {
		return fmt.Errorf("return_event %q is not registered", req.ReturnEvent)
	}
	if req.Period == "" {
		req.Period = "day"
	}
	if req.Period != "day" && req.Period != "week" {
		return errors.New("period must be day or week")
	}
	if req.Unit == "" {
		req.Unit = "installation"
	}
	if req.Unit != "installation" && req.Unit != "person" {
		return errors.New("unit must be installation or person")
	}
	if err := validateFilterList(req.Filters, startDef, cat); err != nil {
		return err
	}
	if req.Period == "day" {
		if len(req.Days) == 0 {
			req.Days = []int{1, 3, 7, 14, 30}
		}
		for _, d := range req.Days {
			if d < 1 || d > 365 {
				return errors.New("days must be between 1 and 365")
			}
		}
		req.Days = uniqueSortedInts(req.Days)
	} else {
		if len(req.Weeks) == 0 {
			req.Weeks = []int{1, 2, 4}
		}
		for _, w := range req.Weeks {
			if w < 1 || w > 52 {
				return errors.New("weeks must be between 1 and 52")
			}
		}
		req.Weeks = uniqueSortedInts(req.Weeks)
	}
	return nil
}

func uniqueSortedInts(in []int) []int {
	seen := map[int]bool{}
	out := make([]int, 0, len(in))
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Ints(out)
	return out
}

type identityInterval struct {
	SubjectRef string
	ValidFrom  time.Time
	ValidTo    *time.Time
}

func (h *Handler) loadIdentityIntervals(scope insightScope) (map[string][]identityInterval, error) {
	cond, args := scope.scopeWhere("pi")
	rows, err := h.DB.Raw(`SELECT pi.anonymous_id::text AS anonymous_id, p.subject_ref, pi.valid_from, pi.valid_to
		FROM person_identities pi JOIN persons p ON p.id = pi.person_id WHERE `+cond, args...).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]identityInterval{}
	for rows.Next() {
		var anon, subject string
		var from time.Time
		var to *time.Time
		if err := rows.Scan(&anon, &subject, &from, &to); err != nil {
			return nil, err
		}
		out[anon] = append(out[anon], identityInterval{SubjectRef: subject, ValidFrom: from, ValidTo: to})
	}
	return out, rows.Err()
}

func retentionUnitKey(ev *rawEvent, unit string, intervals map[string][]identityInterval) string {
	if unit == "person" && ev.AnonymousID.Valid {
		for _, iv := range intervals[ev.AnonymousID.String] {
			if !ev.OccurredAt.Before(iv.ValidFrom) && (iv.ValidTo == nil || ev.OccurredAt.Before(*iv.ValidTo)) {
				return "subj:" + iv.SubjectRef
			}
		}
	}
	return ev.entityKey()
}

func (h *Handler) computeRetention(scope insightScope, from, to time.Time, req retentionRequest, defs map[string]registry.EventDefinition, now time.Time) (*retentionComputation, error) {
	cat, err := h.currentCatalog()
	if err != nil {
		return nil, err
	}
	if err := validateRetentionRequest(&req, defs, cat); err != nil {
		return nil, err
	}
	startDef := defs[req.StartEvent]
	period := req.Period
	var offsets []int
	var maxOffsetDays int
	if period == "day" {
		offsets = req.Days
		maxOffsetDays = offsets[len(offsets)-1] + 1
	} else {
		offsets = req.Weeks
		maxOffsetDays = offsets[len(offsets)-1]*7 + 7
	}
	observationEnd := to.AddDate(0, 0, maxOffsetDays)
	startEvents, err := h.fetchEvents(scope, from, to, []string{req.StartEvent})
	if err != nil {
		return nil, err
	}
	// 返回事件查询范围覆盖完整观察窗口（至少到 from 与 to+offset）。
	obsEnd := observationEnd
	if !obsEnd.After(to) {
		obsEnd = to.AddDate(0, 0, 1)
	}
	returnEvents, err := h.fetchEvents(scope, from, obsEnd, []string{req.ReturnEvent})
	if err != nil {
		return nil, err
	}
	var intervals map[string][]identityInterval
	if req.Unit == "person" {
		intervals, err = h.loadIdentityIntervals(scope)
		if err != nil {
			return nil, err
		}
	}

	// 每个单位取窗口内最早起始事件作为 cohort 归属。
	type cohortUnit struct {
		start time.Time
		key   string
	}
	unitStart := map[string]time.Time{}
	for i := range startEvents {
		ev := &startEvents[i]
		if !matchesFilters(ev, req.Filters, startDef, cat) {
			continue
		}
		key := retentionUnitKey(ev, req.Unit, intervals)
		if key == "" {
			continue
		}
		if prev, ok := unitStart[key]; !ok || ev.OccurredAt.Before(prev) {
			unitStart[key] = ev.OccurredAt
		}
	}
	// 返回事件按单位整理。
	unitReturns := map[string][]time.Time{}
	for i := range returnEvents {
		ev := &returnEvents[i]
		key := retentionUnitKey(ev, req.Unit, intervals)
		if key == "" {
			continue
		}
		unitReturns[key] = append(unitReturns[key], ev.OccurredAt)
	}
	type cohortBucket struct {
		date  string
		start time.Time // local bucket start
		units []cohortUnit
	}
	cohortsMap := map[string]*cohortBucket{}
	for key, st := range unitStart {
		local := st.In(scope.Loc)
		var bStart time.Time
		var label string
		if period == "week" {
			weekday := int(local.Weekday())
			if weekday == 0 {
				weekday = 7
			}
			d := local.AddDate(0, 0, -(weekday - 1))
			bStart = time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, scope.Loc)
			label = bStart.Format("2006-01-02")
		} else {
			bStart = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, scope.Loc)
			label = bStart.Format("2006-01-02")
		}
		b, ok := cohortsMap[label]
		if !ok {
			b = &cohortBucket{date: label, start: bStart}
			cohortsMap[label] = b
		}
		b.units = append(b.units, cohortUnit{start: st, key: key})
	}
	labels := make([]string, 0, len(cohortsMap))
	for label := range cohortsMap {
		labels = append(labels, label)
	}
	sort.Strings(labels)

	type offsetSummary struct {
		returned int64
		size     int64
		cohorts  int64
	}
	summaries := map[int]*offsetSummary{}
	for _, o := range offsets {
		summaries[o] = &offsetSummary{}
	}
	matureCount, immatureCount := 0, 0
	cohortRows := make([]gin.H, 0, len(labels))
	for _, label := range labels {
		b := cohortsMap[label]
		rowRet := map[string]any{}
		rowMature := true
		for _, o := range offsets {
			var targetStart, targetEnd time.Time
			if period == "day" {
				targetStart = b.start.AddDate(0, 0, o)
				targetEnd = targetStart.AddDate(0, 0, 1)
			} else {
				targetStart = b.start.AddDate(0, 0, o*7)
				targetEnd = targetStart.AddDate(0, 0, 7)
			}
			matured := !targetEnd.UTC().After(now.UTC())
			if !matured {
				rowMature = false
				rowRet[strconv.Itoa(o)] = gin.H{"returned": nil, "rate": nil, "matured": false}
				continue
			}
			var returned int64
			for _, u := range b.units {
				hit := false
				for _, rt := range unitReturns[u.key] {
					if !rt.Before(targetStart.UTC()) && rt.Before(targetEnd.UTC()) && !rt.Before(u.start) {
						hit = true
						break
					}
				}
				if hit {
					returned++
				}
			}
			rate := 0.0
			if len(b.units) > 0 {
				rate = float64(returned) / float64(len(b.units))
			}
			rowRet[strconv.Itoa(o)] = gin.H{"returned": returned, "rate": round4(rate), "matured": true}
			s := summaries[o]
			s.returned += returned
			s.size += int64(len(b.units))
			s.cohorts++
		}
		if rowMature {
			matureCount++
		} else {
			immatureCount++
		}
		cohortRows = append(cohortRows, gin.H{
			"cohort_date": label, "cohort_size": len(b.units), "retention": rowRet,
		})
	}
	summaryRows := make([]gin.H, 0, len(offsets))
	for _, o := range offsets {
		s := summaries[o]
		rate := 0.0
		if s.size > 0 {
			rate = float64(s.returned) / float64(s.size)
		}
		summaryRows = append(summaryRows, gin.H{
			"offset": o, "returned": s.returned, "cohort_size": s.size,
			"matured_cohorts": s.cohorts, "rate": round4(rate),
		})
	}
	sampleSize := int64(0)
	for i := range startEvents {
		ev := &startEvents[i]
		if !ev.OccurredAt.Before(from) && ev.OccurredAt.Before(to) {
			sampleSize++
		}
	}
	warnings := []string{}
	if len(cohortRows) == 0 {
		warnings = append(warnings, "no_data")
	}
	if immatureCount > 0 {
		warnings = append(warnings, "immature_cohorts")
	}
	return &retentionComputation{
		Data: map[string]any{
			"period": period, "unit": req.Unit, "start_event": req.StartEvent, "return_event": req.ReturnEvent,
			"offsets": offsets, "cohorts": cohortRows, "summary": summaryRows,
			"mature_cohorts": matureCount, "immature_cohorts": immatureCount,
		},
		AsOf: now.UTC().Format(time.RFC3339), Timezone: scope.Project.Timezone,
		SampleSize: sampleSize, Warnings: warnings,
	}, nil
}

func (h *Handler) insightsRetention(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	var req retentionRequest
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
	result, err := h.computeRetention(scope, from, to, req, defs, time.Now().UTC())
	if err != nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "query", err.Error())
		return
	}
	c.JSON(http.StatusOK, result)
}
