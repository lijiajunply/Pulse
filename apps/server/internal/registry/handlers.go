package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"pulse/apps/server/internal/iam"
	"pulse/apps/server/internal/httpapi"
	"pulse/apps/server/internal/storage"
)

type Handler struct {
	DB *gorm.DB
}

func NewHandler(db *gorm.DB) *Handler { return &Handler{DB: db} }

type EventConfig struct {
	Enabled    bool    `json:"enabled"`
	SampleRate float64 `json:"sample_rate"`
}

type ConfigSnapshot struct {
	Revision              int                    `json:"revision"`
	Enabled               bool                   `json:"enabled"`
	TTLSeconds            int                    `json:"ttl_seconds"`
	FlushIntervalSeconds  int                    `json:"flush_interval_seconds"`
	BatchSize             int                    `json:"batch_size"`
	Events                map[string]EventConfig `json:"events"`
}

var eventNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func DefaultSnapshot() ConfigSnapshot {
	return ConfigSnapshot{
		Revision:             0,
		Enabled:              true,
		TTLSeconds:           21600,
		FlushIntervalSeconds: 30,
		BatchSize:            20,
		Events: map[string]EventConfig{
			"app_first_opened":        {Enabled: true, SampleRate: 1},
			"app_opened":              {Enabled: true, SampleRate: 1},
			"app_updated":             {Enabled: true, SampleRate: 1},
			"app_startup_completed":   {Enabled: true, SampleRate: 1},
			"screen_viewed":           {Enabled: true, SampleRate: 1},
		},
	}
}

func ParseSnapshot(raw []byte, definitions map[string]bool) (ConfigSnapshot, error) {
	var s ConfigSnapshot
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return s, fmt.Errorf("invalid snapshot JSON")
	}
	if s.TTLSeconds == 0 {
		s.TTLSeconds = 21600
	}
	if s.FlushIntervalSeconds == 0 {
		s.FlushIntervalSeconds = 30
	}
	if s.BatchSize == 0 {
		s.BatchSize = 20
	}
	if s.TTLSeconds < 300 || s.TTLSeconds > 86400 {
		return s, fmt.Errorf("ttl_seconds out of range")
	}
	if s.FlushIntervalSeconds < 5 || s.FlushIntervalSeconds > 300 {
		return s, fmt.Errorf("flush_interval_seconds out of range")
	}
	if s.BatchSize < 1 || s.BatchSize > 100 {
		return s, fmt.Errorf("batch_size out of range")
	}
	if s.Events == nil {
		s.Events = map[string]EventConfig{}
	}
	if len(s.Events) > 200 {
		return s, fmt.Errorf("too many events")
	}
	for name, ev := range s.Events {
		if !eventNameRe.MatchString(name) {
			return s, fmt.Errorf("invalid event name")
		}
		if definitions != nil && !definitions[name] {
			return s, fmt.Errorf("unregistered event %s", name)
		}
		if math.IsNaN(ev.SampleRate) || math.IsInf(ev.SampleRate, 0) || ev.SampleRate < 0 || ev.SampleRate > 1 {
			return s, fmt.Errorf("sample_rate out of range for %s", name)
		}
	}
	return s, nil
}

func snapshotDigest(s ConfigSnapshot) string {
	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func etagFor(revision int, digest string) string {
	return fmt.Sprintf(`"r%d-%s"`, revision, digest[:16])
}

func (h *Handler) definitionSet(projectID uuid.UUID) (map[string]EventDefinition, map[string]bool, error) {
	var rows []storage.EventDefinition
	if err := h.DB.Where("project_id = ? AND status IN ('published','disabled')", projectID).Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	out := make(map[string]EventDefinition, len(rows))
	names := make(map[string]bool, len(rows))
	for _, row := range rows {
		// 仅取每个事件的最新已发布版本用于配置允许列表校验。
		if existing, ok := out[row.EventName]; ok && existing.Version >= row.EventVersion {
			continue
		}
		var props map[string]PropertyDef
		_ = json.Unmarshal(row.Properties, &props)
		var rules []RequiredRule
		_ = json.Unmarshal(row.RequiredWhen, &rules)
		out[row.EventName] = EventDefinition{
			Version: row.EventVersion, Type: row.EventType, Description: row.Description,
			Sources: []string(row.Sources), Foreground: row.Foreground, Required: []string(row.RequiredProperties),
			Properties: props, RequiredWhen: rules, SubjectRefRequired: row.SubjectRefRequired,
		}
		names[row.EventName] = true
	}
	return out, names, nil
}

// RegisterManagement 注册字典与配置管理 API。
func (h *Handler) RegisterManagement(r *gin.Engine, requireAuth, requireCSRF gin.HandlerFunc) {
	api := r.Group("/api/v1/projects/:projectId")
	api.Use(requireAuth)
	api.GET("/definitions", h.listDefinitions)
	api.POST("/definitions", requireCSRF, h.createDefinition)
	api.GET("/definitions/:name/versions", h.listDefinitionVersions)
	api.PATCH("/definitions/:name/versions/:version", requireCSRF, h.patchDefinition)
	api.GET("/config", h.getConfigDraft)
	api.PUT("/config", requireCSRF, h.putConfigDraft)
	api.POST("/config/publish", requireCSRF, h.publishConfig)
	api.POST("/config/rollback", requireCSRF, h.rollbackConfig)
	api.GET("/config/history", h.listConfigHistory)
}

// RegisterPublic 注册 /v1/config 客户端配置读取。
func (h *Handler) RegisterPublic(r *gin.Engine) {
	r.GET("/v1/config", h.publicConfig)
}

func (h *Handler) projectID(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return uuid.Nil, false
	}
	return id, true
}

func (h *Handler) listDefinitions(c *gin.Context) {
	pid, ok := h.projectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	q := h.DB.Where("project_id = ?", pid).Order("event_name ASC, event_version DESC")
	if name := c.Query("event"); name != "" {
		q = q.Where("event_name = ?", name)
	}
	var rows []storage.EventDefinition
	if err := q.Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

func (h *Handler) listDefinitionVersions(c *gin.Context) {
	pid, ok := h.projectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	var rows []storage.EventDefinition
	if err := h.DB.Where("project_id = ? AND event_name = ?", pid, c.Param("name")).Order("event_version DESC").Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	if len(rows) == 0 {
		httpapi.Error(c, http.StatusNotFound, "not_found", "事件定义不存在")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

type createDefinitionReq struct {
	EventName          string                         `json:"event_name"`
	EventVersion       int                            `json:"event_version"`
	EventType          string                         `json:"event_type"`
	Description        string                         `json:"description"`
	TriggerNote        string                         `json:"trigger_note"`
	Sources            []string                       `json:"sources"`
	RequiredProperties []string                       `json:"required_properties"`
	Properties         map[string]PropertyDef         `json:"properties"`
	RequiredWhen       []RequiredRule                 `json:"required_when"`
	Foreground         *bool                          `json:"foreground"`
	SubjectRefRequired bool                           `json:"subject_ref_required"`
	Status             string                         `json:"status"`
}

func validEventType(t string) bool {
	switch t {
	case "lifecycle", "page", "track", "exposure", "performance", "error":
		return true
	}
	return false
}

func (h *Handler) createDefinition(c *gin.Context) {
	pid, ok := h.projectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionEditDefinitions, false); !ok {
		return
	}
	var req createDefinitionReq
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	if !eventNameRe.MatchString(req.EventName) {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "event_name", "事件名不合法")
		return
	}
	if req.EventVersion <= 0 {
		req.EventVersion = 1
	}
	if !validEventType(req.EventType) {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "event_type", "事件类型不合法")
		return
	}
	if len(req.Sources) == 0 {
		req.Sources = []string{"client"}
	}
	for _, s := range req.Sources {
		if s != "client" && s != "server" {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "sources", "来源只能是 client/server")
			return
		}
	}
	if req.Properties == nil {
		req.Properties = map[string]PropertyDef{}
	}
	if len(req.Properties) > 30 {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "properties", "属性数量超过上限")
		return
	}
	cat, err := LoadCatalog()
	if err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "目录不可用")
		return
	}
	for name, p := range req.Properties {
		switch p.Type {
		case "boolean", "integer", "number", "string", "uuid", "enum", "ref":
		default:
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "properties."+name, "属性类型不合法")
			return
		}
		if p.Type == "enum" && len(cat.EnumValues(p.EnumRef)) == 0 {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "properties."+name, "未登记枚举")
			return
		}
	}
	for _, reqProp := range req.RequiredProperties {
		if _, ok := req.Properties[reqProp]; !ok {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "required_properties", "必填属性未声明")
			return
		}
	}
	var maxVersion int
	if err := h.DB.Model(&storage.EventDefinition{}).Where("project_id = ? AND event_name = ?", pid, req.EventName).Select("COALESCE(MAX(event_version),0)").Scan(&maxVersion).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	if req.EventVersion <= maxVersion {
		httpapi.Error(c, http.StatusConflict, "version_conflict", "新定义必须使用更高版本号，历史语义不可原地修改")
		return
	}
	status := req.Status
	if status == "" {
		status = "published"
	}
	if status != "draft" && status != "published" {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "status", "status 不合法")
		return
	}
	foreground := true
	if req.Foreground != nil {
		foreground = *req.Foreground
	}
	propsJSON, _ := json.Marshal(req.Properties)
	rulesJSON, _ := json.Marshal(req.RequiredWhen)
	now := time.Now().UTC()
	row := storage.EventDefinition{
		ID: uuid.New(), ProjectID: pid, EventName: req.EventName, EventVersion: req.EventVersion,
		EventType: req.EventType, Description: req.Description, TriggerNote: req.TriggerNote,
		Sources: storage.StringArray(req.Sources), RequiredProperties: storage.StringArray(req.RequiredProperties),
		Properties: propsJSON, RequiredWhen: rulesJSON, Foreground: foreground,
		SubjectRefRequired: req.SubjectRefRequired, Status: status, CreatedAt: now,
	}
	if status == "published" {
		row.PublishedAt = &now
	}
	err = h.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		for name, p := range req.Properties {
			constraints, _ := json.Marshal(p)
			var enumRef *string
			if p.EnumRef != "" {
				e := p.EnumRef
				enumRef = &e
			}
			pd := storage.PropertyDefinition{
				ID: uuid.New(), ProjectID: pid, EventName: req.EventName, EventVersion: req.EventVersion,
				Name: name, Type: p.Type, EnumRef: enumRef, Required: contains(req.RequiredProperties, name), Constraints: constraints,
			}
			if err := tx.Create(&pd).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			httpapi.Error(c, http.StatusConflict, "conflict", "定义版本已存在")
			return
		}
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "创建失败")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "definition.create", "event_definition", fmt.Sprintf("%s@%d", req.EventName, req.EventVersion), "success", map[string]any{"version": req.EventVersion, "status": status})
	c.JSON(http.StatusCreated, gin.H{"data": row})
}

func (h *Handler) patchDefinition(c *gin.Context) {
	pid, ok := h.projectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionEditDefinitions, false); !ok {
		return
	}
	var req struct {
		Description *string `json:"description"`
		TriggerNote *string `json:"trigger_note"`
		Status      *string `json:"status"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	version := 0
	if _, err := fmt.Sscanf(c.Param("version"), "%d", &version); err != nil || version <= 0 {
		httpapi.Error(c, http.StatusNotFound, "not_found", "事件定义不存在")
		return
	}
	var row storage.EventDefinition
	if err := h.DB.Where("project_id = ? AND event_name = ? AND event_version = ?", pid, c.Param("name"), version).First(&row).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "事件定义不存在")
		return
	}
	if req.Description != nil {
		row.Description = *req.Description
	}
	if req.TriggerNote != nil {
		row.TriggerNote = *req.TriggerNote
	}
	if req.Status != nil {
		switch *req.Status {
		case "published", "disabled", "retired":
			row.Status = *req.Status
		default:
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "status", "status 不合法")
			return
		}
	}
	if err := h.DB.Model(&storage.EventDefinition{}).Where("id = ?", row.ID).Updates(map[string]any{
		"description": row.Description, "trigger_note": row.TriggerNote, "status": row.Status,
	}).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "更新失败")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "definition.update", "event_definition", fmt.Sprintf("%s@%d", row.EventName, row.EventVersion), "success", map[string]any{"status": row.Status})
	c.JSON(http.StatusOK, gin.H{"data": row})
}


type configScope struct {
	ApplicationID uuid.UUID
	EnvironmentID uuid.UUID
}

func parseConfigScope(c *gin.Context) (configScope, error) {
	appID, err1 := uuid.Parse(c.Query("application_id"))
	envID, err2 := uuid.Parse(c.Query("environment_id"))
	if err1 != nil || err2 != nil {
		return configScope{}, errors.New("application_id 与 environment_id 必填")
	}
	return configScope{ApplicationID: appID, EnvironmentID: envID}, nil
}

func (h *Handler) getConfigDraft(c *gin.Context) {
	pid, ok := h.projectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	scope, err := parseConfigScope(c)
	if err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", err.Error())
		return
	}
	var draft storage.ConfigDraft
	err = h.DB.Where("project_id = ? AND application_id = ? AND environment_id = ?", pid, scope.ApplicationID, scope.EnvironmentID).First(&draft).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		def := DefaultSnapshot()
		etag := `"draft-0"`
		c.Header("ETag", etag)
		c.JSON(http.StatusOK, gin.H{"data": gin.H{
			"project_id": pid, "application_id": scope.ApplicationID, "environment_id": scope.EnvironmentID,
			"revision": 0, "snapshot": def, "etag": etag,
		}})
		return
	}
	if err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	var snap any
	_ = json.Unmarshal(draft.Snapshot, &snap)
	etag := fmt.Sprintf(`"draft-%d"`, draft.Revision)
	c.Header("ETag", etag)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"project_id": pid, "application_id": scope.ApplicationID, "environment_id": scope.EnvironmentID,
		"revision": draft.Revision, "snapshot": snap, "etag": etag,
	}})
}

func (h *Handler) putConfigDraft(c *gin.Context) {
	pid, ok := h.projectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionEditDefinitions, false); !ok {
		return
	}
	var req struct {
		Snapshot      json.RawMessage `json:"snapshot"`
		ApplicationID string          `json:"application_id"`
		EnvironmentID string          `json:"environment_id"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil || len(req.Snapshot) == 0 {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "snapshot 必填")
		return
	}
	var scope configScope
	if appID, err1 := uuid.Parse(c.Query("application_id")); err1 == nil {
		if envID, err2 := uuid.Parse(c.Query("environment_id")); err2 == nil {
			scope = configScope{ApplicationID: appID, EnvironmentID: envID}
		}
	}
	if scope.ApplicationID == uuid.Nil || scope.EnvironmentID == uuid.Nil {
		appID, err1 := uuid.Parse(req.ApplicationID)
		envID, err2 := uuid.Parse(req.EnvironmentID)
		if err1 != nil || err2 != nil {
			httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", "application_id 与 environment_id 必填")
			return
		}
		scope = configScope{ApplicationID: appID, EnvironmentID: envID}
	}
	var ae storage.ApplicationEnvironment
	if err := h.DB.Where("project_id = ? AND application_id = ? AND environment_id = ?", pid, scope.ApplicationID, scope.EnvironmentID).First(&ae).Error; err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_scope", "应用与环境未绑定或不属于该项目")
		return
	}
	_, names, err := h.definitionSet(pid)
	if err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	snap, err := ParseSnapshot(req.Snapshot, names)
	if err != nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_snapshot", "snapshot", err.Error())
		return
	}
	var draft storage.ConfigDraft
	err = h.DB.Where("project_id = ? AND application_id = ? AND environment_id = ?", pid, scope.ApplicationID, scope.EnvironmentID).First(&draft).Error
	notFound := errors.Is(err, gorm.ErrRecordNotFound)
	if err != nil && !notFound {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	currentRevision := 0
	if !notFound {
		currentRevision = draft.Revision
	}
	ifMatch := strings.Trim(c.GetHeader("If-Match"), `"W/`)
	if ifMatch == "" {
		httpapi.Error(c, http.StatusPreconditionRequired, "precondition_required", "草稿更新需要 If-Match")
		return
	}
	if ifMatch != "*" && ifMatch != fmt.Sprintf("draft-%d", currentRevision) && ifMatch != fmt.Sprintf("%d", currentRevision) {
		httpapi.Error(c, http.StatusConflict, "revision_conflict", "草稿已被其他人修改")
		return
	}
	if notFound {
		draft = storage.ConfigDraft{ProjectID: pid, ApplicationID: scope.ApplicationID, EnvironmentID: scope.EnvironmentID}
	}
	snap.Revision = currentRevision + 1
	raw, _ := json.Marshal(snap)
	actor, _ := iam.ActorFrom(c)
	accID, _ := uuid.Parse(actor.AccountID)
	draft.Revision = currentRevision + 1
	draft.Snapshot = raw
	draft.UpdatedBy = &accID
	draft.UpdatedAt = time.Now().UTC()
	if notFound {
		err = h.DB.Create(&draft).Error
	} else {
		err = h.DB.Model(&storage.ConfigDraft{}).Where("project_id = ? AND application_id = ? AND environment_id = ? AND revision = ?", pid, scope.ApplicationID, scope.EnvironmentID, currentRevision).
			Updates(map[string]any{"revision": draft.Revision, "snapshot": draft.Snapshot, "updated_by": accID, "updated_at": draft.UpdatedAt}).Error
	}
	if err != nil {
		httpapi.Error(c, http.StatusConflict, "revision_conflict", "草稿更新冲突")
		return
	}
	etag := fmt.Sprintf(`"draft-%d"`, draft.Revision)
	c.Header("ETag", etag)
	iam.WriteAudit(h.DB, c, &pid, "config.draft.update", "config_draft", fmt.Sprintf("%s/%s", scope.ApplicationID, scope.EnvironmentID), "success", map[string]any{"revision": draft.Revision})
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"project_id": pid, "application_id": scope.ApplicationID, "environment_id": scope.EnvironmentID,
		"revision": draft.Revision, "snapshot": snap, "etag": etag,
	}})
}

type configScopeReq struct {
	ApplicationID string `json:"application_id"`
	EnvironmentID string `json:"environment_id"`
}

func (h *Handler) publishConfig(c *gin.Context) {
	pid, ok := h.projectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionPublishConfig, false); !ok {
		return
	}
	var req configScopeReq
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	appID, err1 := uuid.Parse(req.ApplicationID)
	envID, err2 := uuid.Parse(req.EnvironmentID)
	if err1 != nil || err2 != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "application_id/environment_id 不合法")
		return
	}
	result, err := h.publishFromDraft(pid, appID, envID, c)
	if err != nil {
		writeRegistryError(c, err)
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "config.publish", "config_version", fmt.Sprintf("%d", result.Revision), "success", map[string]any{"revision": result.Revision, "environment_id": envID.String()})
	c.JSON(http.StatusCreated, gin.H{"data": result})
}

type registryError struct {
	status int
	code   string
	msg    string
}

func (e registryError) Error() string { return e.msg }

func writeRegistryError(c *gin.Context, err error) {
	var re registryError
	if errors.As(err, &re) {
		httpapi.Error(c, re.status, re.code, re.msg)
		return
	}
	httpapi.Error(c, http.StatusInternalServerError, "internal_error", "操作失败")
}

func (h *Handler) publishFromDraft(pid, appID, envID uuid.UUID, c *gin.Context) (*storage.ConfigVersion, error) {
	var draft storage.ConfigDraft
	if err := h.DB.Where("project_id = ? AND application_id = ? AND environment_id = ?", pid, appID, envID).First(&draft).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, registryError{http.StatusUnprocessableEntity, "draft_missing", "尚未保存配置草稿"}
		}
		return nil, err
	}
	_, names, err := h.definitionSet(pid)
	if err != nil {
		return nil, err
	}
	snap, err := ParseSnapshot(draft.Snapshot, names)
	if err != nil {
		return nil, registryError{http.StatusUnprocessableEntity, "invalid_snapshot", err.Error()}
	}
	var maxRev int
	if err := h.DB.Model(&storage.ConfigVersion{}).Where("project_id = ? AND application_id = ? AND environment_id = ?", pid, appID, envID).
		Select("COALESCE(MAX(revision),0)").Scan(&maxRev).Error; err != nil {
		return nil, err
	}
	snap.Revision = maxRev + 1
	raw, _ := json.Marshal(snap)
	parent := maxRev
	if maxRev == 0 {
		parent = 0
	}
	actor, _ := iam.ActorFrom(c)
	accID, _ := uuid.Parse(actor.AccountID)
	version := storage.ConfigVersion{
		ID: uuid.New(), ProjectID: pid, ApplicationID: appID, EnvironmentID: envID,
		Revision: snap.Revision, ParentRevision: &parent, Snapshot: raw, SchemaDigest: CatalogDigest,
		EffectiveAt: time.Now().UTC(), AuthorAccountID: &accID, CreatedAt: time.Now().UTC(),
	}
	if err := h.DB.Create(&version).Error; err != nil {
		return nil, err
	}
	return &version, nil
}

func (h *Handler) rollbackConfig(c *gin.Context) {
	pid, ok := h.projectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionPublishConfig, false); !ok {
		return
	}
	var req struct {
		ApplicationID string `json:"application_id"`
		EnvironmentID string `json:"environment_id"`
		ToRevision    int    `json:"to_revision"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	appID, err1 := uuid.Parse(req.ApplicationID)
	envID, err2 := uuid.Parse(req.EnvironmentID)
	if err1 != nil || err2 != nil || req.ToRevision <= 0 {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "参数不合法")
		return
	}
	var target storage.ConfigVersion
	if err := h.DB.Where("project_id = ? AND application_id = ? AND environment_id = ? AND revision = ?", pid, appID, envID, req.ToRevision).First(&target).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "目标版本不存在")
		return
	}
	var snap ConfigSnapshot
	if err := json.Unmarshal(target.Snapshot, &snap); err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "版本快照损坏")
		return
	}
	var maxRev int
	h.DB.Model(&storage.ConfigVersion{}).Where("project_id = ? AND application_id = ? AND environment_id = ?", pid, appID, envID).Select("COALESCE(MAX(revision),0)").Scan(&maxRev)
	newRev := maxRev + 1
	snap.Revision = newRev
	raw, _ := json.Marshal(snap)
	actor, _ := iam.ActorFrom(c)
	accID, _ := uuid.Parse(actor.AccountID)
	parent := maxRev
	version := storage.ConfigVersion{
		ID: uuid.New(), ProjectID: pid, ApplicationID: appID, EnvironmentID: envID,
		Revision: newRev, ParentRevision: &parent, Snapshot: raw, SchemaDigest: CatalogDigest,
		EffectiveAt: time.Now().UTC(), AuthorAccountID: &accID, CreatedAt: time.Now().UTC(),
	}
	if err := h.DB.Create(&version).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "回滚失败")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "config.rollback", "config_version", fmt.Sprintf("%d", newRev), "success", map[string]any{"from_revision": maxRev, "to_revision": req.ToRevision, "new_revision": newRev})
	c.JSON(http.StatusCreated, gin.H{"data": version})
}

func (h *Handler) listConfigHistory(c *gin.Context) {
	pid, ok := h.projectID(c)
	if !ok {
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionViewAggregate, false); !ok {
		return
	}
	scope, err := parseConfigScope(c)
	if err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", err.Error())
		return
	}
	params, err := httpapi.ParseList(c)
	if err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", err.Error())
		return
	}
	q := h.DB.Where("project_id = ? AND application_id = ? AND environment_id = ?", pid, scope.ApplicationID, scope.EnvironmentID).Order("revision DESC").Limit(params.Limit + 1)
	if params.CursorTime != nil {
		var rev int
		if _, err := fmt.Sscanf(params.CursorID, "%d", &rev); err == nil {
			q = q.Where("revision < ?", rev)
		}
	}
	var rows []storage.ConfigVersion
	if err := q.Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	next := ""
	if len(rows) > params.Limit {
		rows = rows[:params.Limit]
		last := rows[len(rows)-1]
		next = httpapi.EncodeCursor(last.CreatedAt, fmt.Sprintf("%d", last.Revision))
	}
	out := gin.H{"data": rows}
	if next != "" {
		out["next_cursor"] = next
	}
	c.JSON(http.StatusOK, out)
}

// ResolveConfig 返回当前生效配置（无发布版本返回内置最小集合）。
func (h *Handler) ResolveConfig(projectID, appID, envID uuid.UUID) (ConfigSnapshot, string, error) {
	var version storage.ConfigVersion
	err := h.DB.Where("project_id = ? AND application_id = ? AND environment_id = ? AND effective_at <= ?", projectID, appID, envID, time.Now().UTC()).
		Order("revision DESC").First(&version).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		snap := DefaultSnapshot()
		return snap, etagFor(0, snapshotDigest(snap)), nil
	}
	if err != nil {
		return ConfigSnapshot{}, "", err
	}
	var snap ConfigSnapshot
	if err := json.Unmarshal(version.Snapshot, &snap); err != nil {
		return ConfigSnapshot{}, "", err
	}
	snap.Revision = version.Revision
	return snap, etagFor(version.Revision, snapshotDigest(snap)), nil
}

func (h *Handler) publicConfig(c *gin.Context) {
	key, err := storage.LookupAPIKey(h.DB, c.GetHeader("X-Pulse-Key"), "client")
	if err != nil {
		httpapi.Error(c, http.StatusUnauthorized, "invalid_key", "采集 Key 无效或已停用")
		return
	}
	snap, etag, err := h.ResolveConfig(key.ProjectID, key.ApplicationID, key.EnvironmentID)
	if err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "配置不可用")
		return
	}
	c.Header("ETag", etag)
	c.Header("Cache-Control", "private, max-age=0, must-revalidate")
	if inm := strings.TrimSpace(c.GetHeader("If-None-Match")); inm != "" {
		for _, candidate := range strings.Split(inm, ",") {
			if strings.TrimSpace(candidate) == etag || strings.TrimSpace(candidate) == "*" {
				c.Status(http.StatusNotModified)
				return
			}
		}
	}
	// ETag 命中前不返回正文。
	c.Header("Vary", "X-Pulse-Key")
	c.JSON(http.StatusOK, snap)
}

// inactive helper to keep clause import if unused in future edits.
var _ = clause.OnConflict{}
var _ io.Reader
