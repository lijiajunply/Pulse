package analytics

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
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

type flexibleStrings []string

func (f *flexibleStrings) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	if data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		if strings.TrimSpace(s) == "" {
			return nil
		}
		for _, part := range strings.Split(s, ",") {
			if p := strings.TrimSpace(part); p != "" {
				*f = append(*f, p)
			}
		}
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	*f = list
	return nil
}

type queryFilter struct {
	Property string `json:"property"`
	Operator string `json:"operator"`
	Value    any    `json:"value"`
}

type insightScope struct {
	Project storage.Project
	EnvID   uuid.UUID
	AppID   uuid.UUID
	Loc     *time.Location
}

func (h *Handler) resolveInsightScope(c *gin.Context, projectID uuid.UUID, envIDRaw, appIDRaw string) (insightScope, bool) {
	var out insightScope
	var proj storage.Project
	if err := h.DB.Where("id = ?", projectID).First(&proj).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return out, false
	}
	loc, err := time.LoadLocation(proj.Timezone)
	if err != nil {
		loc = time.UTC
	}
	out.Project = proj
	out.Loc = loc
	var env storage.Environment
	if envIDRaw != "" {
		id, err := uuid.Parse(envIDRaw)
		if err != nil || h.DB.Where("id = ? AND project_id = ?", id, projectID).First(&env).Error != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "environment_id", "环境不存在")
			return out, false
		}
	} else {
		if err := h.DB.Where("project_id = ? AND is_default = true", projectID).First(&env).Error; err != nil {
			if err2 := h.DB.Where("project_id = ?", projectID).Order("created_at ASC").First(&env).Error; err2 != nil {
				httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "environment_id", "项目尚未配置环境")
				return out, false
			}
		}
	}
	out.EnvID = env.ID
	if appIDRaw != "" {
		appID, err := uuid.Parse(appIDRaw)
		if err != nil || h.DB.Where("id = ? AND project_id = ?", appID, projectID).First(&storage.Application{}).Error != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "application_id", "应用不存在")
			return out, false
		}
		out.AppID = appID
	}
	return out, true
}

func parseInsightTime(raw string, loc *time.Location) (time.Time, error) {
	if raw == "" {
		return time.Time{}, errors.New("empty time")
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, nil
	}
	if d, err := time.ParseInLocation("2006-01-02", raw, loc); err == nil {
		return d, nil
	}
	return time.Time{}, errors.New("invalid time")
}

func (s insightScope) scopeWhere(alias string) (string, []any) {
	cond := fmt.Sprintf("%s.project_id = ? AND %s.environment_id = ?", alias, alias)
	args := []any{s.Project.ID, s.EnvID}
	if s.AppID != uuid.Nil {
		cond += fmt.Sprintf(" AND %s.application_id = ?", alias)
		args = append(args, s.AppID)
	}
	return cond, args
}

func (h *Handler) latestDefinitions(projectID uuid.UUID) (map[string]registry.EventDefinition, error) {
	versions, _, err := registry.LoadProjectDefinitions(h.DB, projectID)
	if err != nil {
		return nil, err
	}
	out := map[string]registry.EventDefinition{}
	for name, byVer := range versions {
		var def registry.EventDefinition
		found := false
		for ver, d := range byVer {
			if !found || ver > def.Version {
				def = d
				found = true
			}
		}
		if found {
			out[name] = def
		}
	}
	return out, nil
}

type filterField struct {
	expr string
	kind string // string, integer, number, boolean
	enum string
}

var builtinFields = map[string]filterField{
	"platform":    {expr: "COALESCE(NULLIF(a.platform,''),'unknown')", kind: "string"},
	"app_version": {expr: "COALESCE(NULLIF(a.app_version,''),'unknown')", kind: "string"},
	"result":      {expr: "COALESCE(a.result,'')", kind: "string"},
	"source":      {expr: "a.source", kind: "string"},
	"event_name":  {expr: "a.event_name", kind: "string"},
	"duration_ms": {expr: "a.duration_ms", kind: "integer"},
	"event_version": {expr: "a.event_version", kind: "integer"},
	"sdk_name":    {expr: "a.sdk_name", kind: "string"},
	"sdk_version": {expr: "a.sdk_version", kind: "string"},
}

func resolveField(name string, def registry.EventDefinition, cat *registry.Catalog) (filterField, error) {
	if f, ok := builtinFields[name]; ok {
		return f, nil
	}
	prop, ok := def.Properties[name]
	if !ok {
		return filterField{}, fmt.Errorf("field %q is not declared for event", name)
	}
	kind := "string"
	switch prop.Type {
	case "boolean":
		kind = "boolean"
	case "integer":
		kind = "integer"
	case "number":
		kind = "number"
	case "enum":
		kind = "string"
		// 枚举值校验仍在 filterValueValid 处理。
	case "string", "uuid", "ref":
		kind = "string"
	default:
		return filterField{}, fmt.Errorf("unsupported property type %q", prop.Type)
	}
	return filterField{expr: fmt.Sprintf("(a.properties->>'%s')", strings.ReplaceAll(name, "'", "")) , kind: kind, enum: prop.EnumRef}, nil
}

var filterOps = map[string]bool{
	"eq": true, "neq": true, "in": true, "not_in": true,
	"gt": true, "gte": true, "lt": true, "lte": true,
	"exists": true, "not_exists": true,
}

func validateFilterValue(f filterField, value any, cat *registry.Catalog) (any, error) {
	switch f.kind {
	case "boolean":
		b, ok := value.(bool)
		if !ok {
			return nil, errors.New("boolean value required")
		}
		return b, nil
	case "integer":
		switch v := value.(type) {
		case float64:
			if v != float64(int64(v)) {
				return nil, errors.New("integer value required")
			}
			return int64(v), nil
		case int:
			return int64(v), nil
		case int64:
			return v, nil
		default:
			return nil, errors.New("integer value required")
		}
	case "number":
		switch v := value.(type) {
		case float64:
			return v, nil
		case int:
			return float64(v), nil
		case int64:
			return float64(v), nil
		default:
			return nil, errors.New("number value required")
		}
	default:
		s, ok := value.(string)
		if !ok {
			return nil, errors.New("string value required")
		}
		if f.enum != "" {
			if _, ok := cat.EnumValues(f.enum)[s]; !ok {
				return nil, fmt.Errorf("value %q is not in declared enum", s)
			}
		}
		return s, nil
	}
}

func buildSQLFilters(filters []queryFilter, def registry.EventDefinition, cat *registry.Catalog) (string, []any, error) {
	if len(filters) > 10 {
		return "", nil, errors.New("too many filters (max 10)")
	}
	var clauses []string
	var args []any
	for _, filter := range filters {
		if !regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,63}$`).MatchString(filter.Property) {
			return "", nil, fmt.Errorf("invalid filter property %q", filter.Property)
		}
		f, err := resolveField(filter.Property, def, cat)
		if err != nil {
			return "", nil, err
		}
		if !filterOps[filter.Operator] {
			return "", nil, fmt.Errorf("unsupported operator %q", filter.Operator)
		}
		expr := f.expr
		switch filter.Operator {
		case "exists":
			if strings.HasPrefix(expr, "(a.properties->>") {
				clauses = append(clauses, fmt.Sprintf("(a.properties ? '%s')", strings.TrimSuffix(strings.TrimPrefix(expr, "(a.properties->>'"), "'")))
			} else {
				clauses = append(clauses, expr+" IS NOT NULL")
			}
			continue
		case "not_exists":
			if strings.HasPrefix(expr, "(a.properties->>") {
				clauses = append(clauses, fmt.Sprintf("NOT (a.properties ? '%s')", strings.TrimSuffix(strings.TrimPrefix(expr, "(a.properties->>'"), "'")))
			} else {
				clauses = append(clauses, expr+" IS NULL")
			}
			continue
		}
		if filter.Operator == "in" || filter.Operator == "not_in" {
			list, ok := filter.Value.([]any)
			if !ok || len(list) == 0 {
				return "", nil, errors.New("in/not_in requires non-empty array")
			}
			var placeholders []string
			for _, raw := range list {
				v, err := validateFilterValue(f, raw, cat)
				if err != nil {
					return "", nil, err
				}
				placeholders = append(placeholders, "?")
				args = append(args, v)
			}
			op := "IN"
			if filter.Operator == "not_in" {
				op = "NOT IN"
			}
			castExpr := castExprFor(f)
			clauses = append(clauses, fmt.Sprintf("%s %s (%s)", castExpr, op, strings.Join(placeholders, ", ")))
			continue
		}
		if filter.Value == nil {
			return "", nil, errors.New("value required")
		}
		v, err := validateFilterValue(f, filter.Value, cat)
		if err != nil {
			return "", nil, err
		}
		castExpr := castExprFor(f)
		op := map[string]string{
			"eq": "=", "neq": "<>",
			"gt": ">", "gte": ">=", "lt": "<", "lte": "<=",
		}[filter.Operator]
		clauses = append(clauses, fmt.Sprintf("%s %s ?", castExpr, op))
		args = append(args, v)
	}
	if len(clauses) == 0 {
		return "", args, nil
	}
	return " AND " + strings.Join(clauses, " AND "), args, nil
}

func castExprFor(f filterField) string {
	switch f.kind {
	case "boolean":
		if strings.HasPrefix(f.expr, "(a.properties->>") {
			return "NULLIF(" + f.expr + ",'')::boolean"
		}
		return f.expr
	case "integer":
		if strings.HasPrefix(f.expr, "(a.properties->>") {
			return "NULLIF(" + f.expr + ",'')::bigint"
		}
		return f.expr
	case "number":
		if strings.HasPrefix(f.expr, "(a.properties->>") {
			return "NULLIF(" + f.expr + ",'')::double precision"
		}
		return f.expr
	default:
		return f.expr
	}
}

func breakdownExpr(name string, def registry.EventDefinition, cat *registry.Catalog) (string, error) {
	f, err := resolveField(name, def, cat)
	if err != nil {
		return "", err
	}
	if f.kind == "string" {
		return f.expr, nil
	}
	return castExprFor(f) + "::text", nil
}

func (h *Handler) currentCatalog() (*registry.Catalog, error) { return registry.LoadCatalog() }

// latestEventWatermark 把最新事件接收时间纳入缓存键，避免迟到/新事件命中旧缓存。
func (h *Handler) latestEventWatermark(scope insightScope) string {
	cond, args := scope.scopeWhere("a")
	var latest *time.Time
	_ = h.DB.Raw("SELECT MAX(a.received_at) FROM events a WHERE "+cond, args...).Scan(&latest).Error
	if latest == nil {
		return "empty"
	}
	return latest.UTC().Format(time.RFC3339Nano)
}

func definitionsDigest(defs map[string]registry.EventDefinition) string {
	b, _ := json.Marshal(defs)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:14])
}

// resolveInsightRequestScope 解析 JSON 请求体中的 environment/application/from/to 与时间窗。
func resolveInsightRequestScope(c *gin.Context, h *Handler, projectID uuid.UUID, envID, appID, fromRaw, toRaw string, defaultDays int, maxSpan time.Duration) (insightScope, time.Time, time.Time, bool) {
	scope, ok := h.resolveInsightScope(c, projectID, envID, appID)
	if !ok {
		return scope, time.Time{}, time.Time{}, false
	}
	var from, to time.Time
	if fromRaw == "" && toRaw == "" {
		now := time.Now().In(scope.Loc)
		day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, scope.Loc)
		to = day.AddDate(0, 0, 1)
		from = to.AddDate(0, 0, -defaultDays)
	} else {
		if fromRaw == "" || toRaw == "" {
			httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", "from 与 to 必须同时提供")
			return scope, time.Time{}, time.Time{}, false
		}
		var err error
		from, err = parseInsightTime(fromRaw, scope.Loc)
		if err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "from", "时间格式不合法")
			return scope, time.Time{}, time.Time{}, false
		}
		to, err = parseInsightTime(toRaw, scope.Loc)
		if err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_query", "to", "时间格式不合法")
			return scope, time.Time{}, time.Time{}, false
		}
	}
	if !from.Before(to) {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", "from 必须早于 to")
		return scope, time.Time{}, time.Time{}, false
	}
	if maxSpan > 0 && to.Sub(from) > maxSpan {
		httpapi.Error(c, http.StatusUnprocessableEntity, "query_too_large", "查询时间窗超过上限，请缩小时段")
		return scope, time.Time{}, time.Time{}, false
	}
	return scope, from, to, true
}

func (h *Handler) ensureInsightAccess(c *gin.Context, projectID uuid.UUID, action iam.Action) bool {
	_, _, ok := iam.RequireProjectAccess(c, h.DB, projectID, action, false)
	return ok
}

var _ = gorm.ErrRecordNotFound
