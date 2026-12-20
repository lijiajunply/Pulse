package analytics

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"pulse/apps/server/internal/registry"
	"pulse/apps/server/internal/storage"
)

type rawEvent struct {
	InternalID   int64
	EventName    string
	EventType    string
	OccurredAt   time.Time
	ReceivedAt   time.Time
	AnonymousID  sql.NullString
	SubjectRef   sql.NullString
	SessionID    sql.NullString
	AppVersion   string
	Platform     string
	Source       string
	Result       sql.NullString
	DurationMS   sql.NullInt64
	Properties   storage.JSON
	ParsedProps  map[string]any
}

func (e *rawEvent) parseProps() {
	if e.ParsedProps != nil {
		return
	}
	e.ParsedProps = map[string]any{}
	if len(e.Properties) > 0 {
		_ = json.Unmarshal(e.Properties, &e.ParsedProps)
	}
}

func (e *rawEvent) entityKey() string {
	if e.AnonymousID.Valid && e.AnonymousID.String != "" {
		return "anon:" + e.AnonymousID.String
	}
	if e.SubjectRef.Valid && e.SubjectRef.String != "" {
		return "subj:" + e.SubjectRef.String
	}
	return ""
}

func (e *rawEvent) unitKey(unit string) string {
	e.parseProps()
	switch unit {
	case "session":
		if !e.SessionID.Valid || e.SessionID.String == "" {
			return ""
		}
		return "sess:" + e.SessionID.String
	case "attempt":
		if v, ok := e.ParsedProps["attempt_id"].(string); ok && v != "" {
			return "att:" + v
		}
		return ""
	default:
		return e.entityKey()
	}
}

func validateFilterList(filters []queryFilter, def registry.EventDefinition, cat *registry.Catalog) error {
	if len(filters) > 10 {
		return fmt.Errorf("too many filters (max 10)")
	}
	for _, f := range filters {
		field, err := resolveField(f.Property, def, cat)
		if err != nil {
			return err
		}
		if !filterOps[f.Operator] {
			return fmt.Errorf("unsupported operator %q", f.Operator)
		}
		switch f.Operator {
		case "exists", "not_exists":
			continue
		case "in", "not_in":
			list, ok := f.Value.([]any)
			if !ok || len(list) == 0 {
				return fmt.Errorf("in/not_in requires non-empty array")
			}
			for _, item := range list {
				if _, err := validateFilterValue(field, item, cat); err != nil {
					return err
				}
			}
		default:
			if f.Value == nil {
				return fmt.Errorf("filter %q requires value", f.Property)
			}
			if _, err := validateFilterValue(field, f.Value, cat); err != nil {
				return err
			}
		}
	}
	return nil
}

func eventValue(e *rawEvent, field filterField, propName string, def registry.EventDefinition) (any, bool) {
	switch propName {
	case "platform":
		if e.Platform == "" {
			return "unknown", true
		}
		return e.Platform, true
	case "app_version":
		if e.AppVersion == "" {
			return "unknown", true
		}
		return e.AppVersion, true
	case "result":
		if !e.Result.Valid {
			return "", true
		}
		return e.Result.String, true
	case "source":
		return e.Source, true
	case "event_name":
		return e.EventName, true
	case "duration_ms":
		if !e.DurationMS.Valid {
			return nil, false
		}
		return e.DurationMS.Int64, true
	case "event_version":
		return float64(1), true
	}
	if _, ok := def.Properties[propName]; ok {
		e.parseProps()
		v, ok := e.ParsedProps[propName]
		return v, ok
	}
	return nil, false
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case int32:
		return float64(x), true
	}
	return 0, false
}

func equalsValue(actual, expected any, kind string) bool {
	switch kind {
	case "integer", "number":
		a, ok1 := toFloat(actual)
		b, ok2 := toFloat(expected)
		return ok1 && ok2 && a == b
	case "boolean":
		a, ok1 := actual.(bool)
		b, ok2 := expected.(bool)
		return ok1 && ok2 && a == b
	default:
		a, ok1 := actual.(string)
		b, ok2 := expected.(string)
		return ok1 && ok2 && a == b
	}
}

func matchesFilters(e *rawEvent, filters []queryFilter, def registry.EventDefinition, cat *registry.Catalog) bool {
	for _, f := range filters {
		field, err := resolveField(f.Property, def, cat)
		if err != nil {
			return false
		}
		actual, exists := eventValue(e, field, f.Property, def)
		switch f.Operator {
		case "exists":
			if !exists {
				return false
			}
			continue
		case "not_exists":
			if exists {
				return false
			}
			continue
		}
		if !exists {
			return false
		}
		switch f.Operator {
		case "in", "not_in":
			list, _ := f.Value.([]any)
			found := false
			for _, raw := range list {
				expected, _ := validateFilterValue(field, raw, cat)
				if equalsValue(actual, expected, field.kind) {
					found = true
					break
				}
			}
			if f.Operator == "in" && !found {
				return false
			}
			if f.Operator == "not_in" && found {
				return false
			}
		default:
			expected, _ := validateFilterValue(field, f.Value, cat)
			if f.Operator == "eq" && !equalsValue(actual, expected, field.kind) {
				return false
			}
			if f.Operator == "neq" && equalsValue(actual, expected, field.kind) {
				return false
			}
			if f.Operator == "gt" || f.Operator == "gte" || f.Operator == "lt" || f.Operator == "lte" {
				if field.kind == "string" {
					as, ok1 := actual.(string)
					bs, ok2 := expected.(string)
					if !ok1 || !ok2 {
						return false
					}
					switch f.Operator {
					case "gt":
						if !(as > bs) {
							return false
						}
					case "gte":
						if !(as >= bs) {
							return false
						}
					case "lt":
						if !(as < bs) {
							return false
						}
					case "lte":
						if !(as <= bs) {
							return false
						}
					}
				} else {
					av, ok1 := toFloat(actual)
					bv, ok2 := toFloat(expected)
					if !ok1 || !ok2 {
						return false
					}
					switch f.Operator {
					case "gt":
						if !(av > bv) {
							return false
						}
					case "gte":
						if !(av >= bv) {
							return false
						}
					case "lt":
						if !(av < bv) {
							return false
						}
					case "lte":
						if !(av <= bv) {
							return false
						}
					}
				}
			}
		}
	}
	return true
}

func (h *Handler) fetchEvents(scope insightScope, from, to time.Time, eventNames []string) ([]rawEvent, error) {
	cond, args := scope.scopeWhere("a")
	q := `SELECT a.internal_id, a.event_name, a.event_type, a.occurred_at, a.received_at,
		a.anonymous_id::text, a.subject_ref, a.session_id::text, COALESCE(a.app_version,''), COALESCE(a.platform,''),
		a.source, a.result, a.duration_ms, a.properties
		FROM events a WHERE ` + cond + ` AND a.occurred_at >= ? AND a.occurred_at < ?`
	args = append(args, from.UTC(), to.UTC())
	if len(eventNames) > 0 {
		placeholders := make([]string, len(eventNames))
		for i, n := range eventNames {
			placeholders[i] = "?"
			args = append(args, n)
		}
		q += " AND a.event_name IN (" + strings.Join(placeholders, ",") + ")"
	}
	q += " ORDER BY a.occurred_at ASC, a.internal_id ASC"
	var out []rawEvent
	if err := h.DB.Raw(q, args...).Scan(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func medianValues(vals []int64) *float64 {
	if len(vals) == 0 {
		return nil
	}
	s := append([]int64{}, vals...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	n := len(s)
	var m float64
	if n%2 == 1 {
		m = float64(s[n/2])
	} else {
		m = (float64(s[n/2-1]) + float64(s[n/2])) / 2
	}
	return &m
}

func round4(v float64) float64 { return math.Round(v*10000) / 10000 }
