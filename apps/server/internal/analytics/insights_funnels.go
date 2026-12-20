package analytics

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"pulse/apps/server/internal/httpapi"
	"pulse/apps/server/internal/iam"
	"pulse/apps/server/internal/registry"
)

type funnelStep struct {
	Event   string          `json:"event"`
	Label   string          `json:"label,omitempty"`
	Filters []queryFilter   `json:"filters"`
}

type funnelRequest struct {
	EnvironmentID string        `json:"environment_id"`
	ApplicationID string        `json:"application_id"`
	From          string        `json:"from"`
	To            string        `json:"to"`
	Steps         []funnelStep  `json:"steps"`
	Unit          string        `json:"unit"`
	WindowSeconds int           `json:"window_seconds"`
	Strict        bool          `json:"strict"`
	FirstEntry    *bool         `json:"first_entry"`
	Filters       []queryFilter `json:"filters"`
}

type funnelComputation struct {
	Data       map[string]any `json:"data"`
	AsOf       string         `json:"as_of"`
	Timezone   string         `json:"timezone"`
	SampleSize int64          `json:"sample_size"`
	Warnings   []string       `json:"warnings"`
}

func validateFunnelRequest(req *funnelRequest, defs map[string]registry.EventDefinition, cat *registry.Catalog) error {
	if len(req.Steps) < 2 {
		return errors.New("funnel requires at least 2 steps")
	}
	if len(req.Steps) > 10 {
		return errors.New("funnel supports at most 10 steps")
	}
	if req.Unit == "" {
		req.Unit = "installation"
	}
	switch req.Unit {
	case "installation", "session", "attempt":
	default:
		return fmt.Errorf("unsupported unit %q", req.Unit)
	}
	if req.WindowSeconds == 0 {
		req.WindowSeconds = 86400
	}
	if req.WindowSeconds < 1 || req.WindowSeconds > 604800 {
		return errors.New("window_seconds must be between 1 and 604800")
	}
	for i := range req.Steps {
		step := &req.Steps[i]
		if step.Event == "" {
			return fmt.Errorf("step %d event required", i+1)
		}
		def, ok := defs[step.Event]
		if !ok {
			return fmt.Errorf("step %d event %q is not registered", i+1, step.Event)
		}
		if err := validateFilterList(step.Filters, def, cat); err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
		if i == 0 && len(req.Filters) > 0 {
			if err := validateFilterList(req.Filters, def, cat); err != nil {
				return fmt.Errorf("top-level filters: %w", err)
			}
		}
	}
	if len(req.Filters) > 0 {
		def := defs[req.Steps[0].Event]
		if err := validateFilterList(req.Filters, def, cat); err != nil {
			return err
		}
		for i := 1; i < len(req.Steps); i++ {
			// 顶层过滤只对入口步骤生效，避免隐式改变后续步骤口径。
			_ = i
		}
	}
	return nil
}

type funnelTimelineEvent struct {
	raw      *rawEvent
	stepIdx  int // 匹配到的第一个步骤索引，-1 表示无
	matches  []int
}

func stepMatches(raw *rawEvent, req funnelRequest, i int, defs map[string]registry.EventDefinition, cat *registry.Catalog) bool {
	step := req.Steps[i]
	if raw.EventName != step.Event {
		return false
	}
	def := defs[step.Event]
	if i == 0 && len(req.Filters) > 0 && !matchesFilters(raw, req.Filters, def, cat) {
		return false
	}
	return matchesFilters(raw, step.Filters, def, cat)
}

func (h *Handler) computeFunnels(scope insightScope, from, to time.Time, req funnelRequest, defs map[string]registry.EventDefinition, now time.Time) (*funnelComputation, error) {
	cat, err := h.currentCatalog()
	if err != nil {
		return nil, err
	}
	if err := validateFunnelRequest(&req, defs, cat); err != nil {
		return nil, err
	}
	firstEntry := true
	if req.FirstEntry != nil {
		firstEntry = *req.FirstEntry
	}
	window := time.Duration(req.WindowSeconds) * time.Second
	obsEnd := to.Add(window)
	names := make([]string, 0, len(req.Steps))
	seen := map[string]bool{}
	for _, s := range req.Steps {
		if !seen[s.Event] {
			seen[s.Event] = true
			names = append(names, s.Event)
		}
	}
	// 严格模式需要检查插入事件，因此读取完整时间窗内事件；非严格只取目标事件。
	var events []rawEvent
	if req.Strict {
		events, err = h.fetchEvents(scope, from, obsEnd, nil)
	} else {
		events, err = h.fetchEvents(scope, from, obsEnd, names)
	}
	if err != nil {
		return nil, err
	}
	// 按单位分组并保持时间顺序。
	unitEvents := map[string][]*rawEvent{}
	for i := range events {
		ev := &events[i]
		key := ev.unitKey(req.Unit)
		if key == "" {
			continue
		}
		unitEvents[key] = append(unitEvents[key], ev)
	}

	type unitResult struct {
		reached      int
		stepTimes    []time.Time
		entryTime    time.Time
	}
	results := make([]unitResult, 0, len(unitEvents))
	immature := 0
	for _, timeline := range unitEvents {
		// 选取入口：默认取最早合格入口；非首次入口尝试所有入口并取最优路径。
		var starts []int
		for i, ev := range timeline {
			if ev.OccurredAt.Before(from) || !ev.OccurredAt.Before(to) {
				continue
			}
			if stepMatches(ev, req, 0, defs, cat) {
				starts = append(starts, i)
				if firstEntry {
					break
				}
			}
		}
		if len(starts) == 0 {
			continue
		}
		best := unitResult{}
		for _, startIdx := range starts {
			start := timeline[startIdx]
			deadline := start.OccurredAt.Add(window)
			cur := unitResult{reached: 1, entryTime: start.OccurredAt, stepTimes: []time.Time{start.OccurredAt}}
			nextStep := 1
			for j := startIdx + 1; j < len(timeline); j++ {
				ev := timeline[j]
				if ev.OccurredAt.After(deadline) {
					break
				}
				if ev.OccurredAt.Before(start.OccurredAt) {
					continue
				}
				if nextStep >= len(req.Steps) {
					break
				}
				if stepMatches(ev, req, nextStep, defs, cat) {
					cur.reached++
					cur.stepTimes = append(cur.stepTimes, ev.OccurredAt)
					nextStep++
					continue
				}
				if req.Strict {
					// 严格模式禁止插入非目标业务步骤。
					break
				}
			}
			if cur.reached > best.reached {
				best = cur
			}
			if firstEntry {
				break
			}
		}
		if best.reached > 0 {
			if best.entryTime.Add(window).After(now) {
				immature++
			}
			results = append(results, best)
		}
	}
	sort.Slice(results, func(i, j int) bool { return results[i].entryTime.Before(results[j].entryTime) })

	entries := len(results)
	stepCounts := make([]int, len(req.Steps))
	durationsFromPrev := make([][]int64, len(req.Steps))
	durationsFromStart := make([][]int64, len(req.Steps))
	for _, r := range results {
		for s := 0; s < r.reached && s < len(stepCounts); s++ {
			stepCounts[s]++
			if s > 0 {
				durationsFromPrev[s] = append(durationsFromPrev[s], r.stepTimes[s].Sub(r.stepTimes[s-1]).Milliseconds())
				durationsFromStart[s] = append(durationsFromStart[s], r.stepTimes[s].Sub(r.stepTimes[0]).Milliseconds())
			}
		}
	}
	stepsOut := make([]gin.H, 0, len(req.Steps))
	for i, step := range req.Steps {
		fromStart := 0.0
		if entries > 0 {
			fromStart = float64(stepCounts[i]) / float64(entries)
		}
		fromPrev := 0.0
		dropoff := 0.0
		if i > 0 {
			if stepCounts[i-1] > 0 {
				fromPrev = float64(stepCounts[i]) / float64(stepCounts[i-1])
			} else {
				fromPrev = 0
			}
			dropoff = 1 - fromPrev
		}
		var medPrev, medStart *float64
		if i > 0 {
			secPrev := make([]int64, 0, len(durationsFromPrev[i]))
			for _, ms := range durationsFromPrev[i] {
				secPrev = append(secPrev, ms/1000)
			}
			medPrev = medianValues(secPrev)
			secStart := make([]int64, 0, len(durationsFromStart[i]))
			for _, ms := range durationsFromStart[i] {
				secStart = append(secStart, ms/1000)
			}
			medStart = medianValues(secStart)
		}
		label := step.Label
		if label == "" {
			label = step.Event
		}
		stepsOut = append(stepsOut, gin.H{
			"index": i, "event": step.Event, "label": label,
			"entries": stepCounts[i], "converted": stepCounts[i],
			"conversion_from_start": round4(fromStart),
			"conversion_from_previous": round4(fromPrev),
			"dropoff": round4(dropoff),
			"median_seconds_from_previous": medPrev,
			"median_seconds_from_start": medStart,
		})
	}
	var sampleSize int64
	for _, ev := range events {
		if !ev.OccurredAt.Before(from) && ev.OccurredAt.Before(to) {
			sampleSize++
		}
	}
	warnings := []string{}
	if entries == 0 {
		warnings = append(warnings, "no_data")
	}
	if immature > 0 {
		warnings = append(warnings, "immature_entries")
	}
	return &funnelComputation{
		Data: map[string]any{
			"steps": stepsOut, "unit": req.Unit, "window_seconds": req.WindowSeconds,
			"strict": req.Strict, "first_entry": firstEntry,
			"denominator": entries, "entries": entries, "immature_entries": immature,
			"mature_entries": entries - immature,
		},
		AsOf: now.UTC().Format(time.RFC3339), Timezone: scope.Project.Timezone,
		SampleSize: sampleSize, Warnings: warnings,
	}, nil
}

func (h *Handler) insightsFunnels(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	var req funnelRequest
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
	result, err := h.computeFunnels(scope, from, to, req, defs, time.Now().UTC())
	if err != nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "query", err.Error())
		return
	}
	c.JSON(http.StatusOK, result)
}

var _ = registry.EventDefinition{}
