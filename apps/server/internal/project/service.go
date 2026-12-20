package project

import (
	"crypto/rand"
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
	"gorm.io/gorm/clause"

	"pulse/apps/server/internal/httpapi"
	"pulse/apps/server/internal/iam"
	"pulse/apps/server/internal/registry"
	"pulse/apps/server/internal/storage"
)

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,63}$`)

type Service struct {
	DB *gorm.DB
}

func New(db *gorm.DB) *Service { return &Service{DB: db} }

func (s *Service) Register(r *gin.Engine, auth *iam.Auth, requireAuth, requireCSRF gin.HandlerFunc) {
	api := r.Group("/api/v1")

	api.POST("/auth/dev-login", s.devLogin(auth))
	api.GET("/auth/me", requireAuth, s.me)
	api.POST("/auth/logout", auth.RequireCSRF(), s.logout(auth))

	api.GET("/workspaces", requireAuth, s.listWorkspaces)
	api.POST("/workspaces", requireAuth, requireCSRF, s.createWorkspace)
	api.GET("/workspaces/:workspaceId/members", requireAuth, s.listWorkspaceMembers)
	api.POST("/workspaces/:workspaceId/members", requireAuth, requireCSRF, s.addWorkspaceMember)

	api.GET("/projects", requireAuth, s.listProjects)
	api.POST("/projects", requireAuth, requireCSRF, s.createProject)
	api.GET("/projects/:projectId", requireAuth, s.getProject)
	api.PATCH("/projects/:projectId", requireAuth, requireCSRF, s.updateProject)
	api.GET("/projects/:projectId/apps", requireAuth, s.listApps)
	api.POST("/projects/:projectId/apps", requireAuth, requireCSRF, s.createApp)
	api.GET("/projects/:projectId/environments", requireAuth, s.listEnvironments)
	api.POST("/projects/:projectId/environments", requireAuth, requireCSRF, s.createEnvironment)
	api.GET("/projects/:projectId/keys", requireAuth, s.listKeys)
	api.POST("/projects/:projectId/keys", requireAuth, requireCSRF, s.createKey)
	api.POST("/projects/:projectId/keys/:keyId/revoke", requireAuth, requireCSRF, s.revokeKey)
	api.GET("/projects/:projectId/members", requireAuth, s.listMembers)
	api.POST("/projects/:projectId/members", requireAuth, requireCSRF, s.addMember)
	api.DELETE("/projects/:projectId/members/:accountId", requireAuth, requireCSRF, s.removeMember)
	api.GET("/projects/:projectId/audit-logs", requireAuth, s.listAuditLogs)
	api.GET("/projects/:projectId/usage", requireAuth, s.getUsage)
}

func (s *Service) devLogin(auth *iam.Auth) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !auth.Cfg.Auth.DevAuth {
			httpapi.Error(c, http.StatusNotFound, "not_found", "未找到")
			return
		}
		var req struct {
			Email       string `json:"email"`
			DisplayName string `json:"display_name"`
		}
		if err := httpapi.DecodeJSON(c, &req); err != nil || req.Email == "" {
			httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "email 必填")
			return
		}
		acc, err := auth.EnsureAccount(req.Email, req.DisplayName)
		if err != nil {
			httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_email", "邮箱格式不合法")
			return
		}
		// 首次登录自动创建个人空间。
		var count int64
		if err := s.DB.Table("workspace_members").Where("account_id = ?", acc.ID).Count(&count).Error; err != nil {
			httpapi.Error(c, http.StatusInternalServerError, "internal_error", "服务暂时不可用")
			return
		}
		if count == 0 {
			ws := storage.Workspace{ID: uuid.New(), Name: "个人空间", Slug: "personal-" + acc.ID.String()[:8], CreatedAt: time.Now().UTC()}
			if err := s.DB.Transaction(func(tx *gorm.DB) error {
				if err := tx.Create(&ws).Error; err != nil {
					return err
				}
				return tx.Create(&storage.WorkspaceMember{WorkspaceID: ws.ID, AccountID: acc.ID, Role: string(iam.WorkspaceOwner), CreatedAt: time.Now().UTC()}).Error
			}); err != nil {
				httpapi.Error(c, http.StatusInternalServerError, "internal_error", "服务暂时不可用")
				return
			}
		}
		csrf, err := auth.SetSessionCookies(c, acc.ID)
		if err != nil {
			httpapi.Error(c, http.StatusInternalServerError, "internal_error", "服务暂时不可用")
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": gin.H{
			"account_id": acc.ID, "email": acc.Email, "display_name": acc.DisplayName, "csrf_token": csrf,
		}})
	}
}

func (s *Service) me(c *gin.Context) {
	actor, _ := iam.ActorFrom(c)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"account_id": actor.AccountID, "email": actor.Email, "display_name": actor.DisplayName}})
}

func (s *Service) logout(auth *iam.Auth) gin.HandlerFunc {
	return func(c *gin.Context) {
		auth.ClearSessionCookies(c)
		c.Status(http.StatusNoContent)
	}
}

func validSlug(s string) bool { return slugPattern.MatchString(s) }

// Access 校验当前账号对项目的角色，未授权项目统一 404 避免泄露存在性。
func (s *Service) access(c *gin.Context, projectID uuid.UUID, action iam.Action, production bool) (storage.Project, storage.ProjectMember, bool) {
	actor, ok := iam.ActorFrom(c)
	if !ok {
		httpapi.Error(c, http.StatusUnauthorized, "unauthorized", "需要登录")
		return storage.Project{}, storage.ProjectMember{}, false
	}
	var p storage.Project
	if err := s.DB.Where("id = ?", projectID).First(&p).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return p, storage.ProjectMember{}, false
	}
	var pm storage.ProjectMember
	if err := s.DB.Where("project_id = ? AND account_id = ?", projectID, actor.AccountID).First(&pm).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return p, pm, false
	}
	if action != "" && !iam.Can(iam.ProjectRole(pm.Role), action, production) {
		httpapi.Error(c, http.StatusForbidden, "forbidden", "没有执行该操作的权限")
		return p, pm, false
	}
	return p, pm, true
}

func (s *Service) audit(c *gin.Context, project *uuid.UUID, workspace *uuid.UUID, action, targetType, targetID string, result string, meta map[string]any) {
	actor, _ := iam.ActorFrom(c)
	var actorID *uuid.UUID
	if actor.AccountID != "" {
		if id, err := uuid.Parse(actor.AccountID); err == nil {
			actorID = &id
		}
	}
	raw, _ := json.Marshal(httpapi.AuditMeta(c, meta))
	row := storage.AuditLog{
		WorkspaceID: workspace, ProjectID: project, ActorAccountID: actorID,
		Action: action, TargetType: targetType, TargetID: targetID, Result: result,
		Metadata: raw, CreatedAt: time.Now().UTC(),
	}
	_ = s.DB.Create(&row).Error
}

func (s *Service) listWorkspaces(c *gin.Context) {
	actor, _ := iam.ActorFrom(c)
	params, err := httpapi.ParseList(c)
	if err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", err.Error())
		return
	}
	q := s.DB.Table("workspaces w").
		Select("w.*").
		Joins("JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.account_id = ?", actor.AccountID).
		Order("w.created_at DESC, w.id DESC").Limit(params.Limit + 1)
	if params.CursorTime != nil {
		cid, _ := uuid.Parse(params.CursorID)
		q = q.Where("(w.created_at, w.id) < (?, ?)", *params.CursorTime, cid)
	}
	var rows []storage.Workspace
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
	out := gin.H{"data": rows}
	if next != "" {
		out["next_cursor"] = next
	}
	c.JSON(http.StatusOK, out)
}

func (s *Service) createWorkspace(c *gin.Context) {
	actor, _ := iam.ActorFrom(c)
	var req struct {
		Name string `json:"name"`
		Slug string `json:"slug"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "name 必填")
		return
	}
	if req.Slug == "" {
		req.Slug = "ws-" + uuid.NewString()[:8]
	}
	if !validSlug(req.Slug) {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "slug", "slug 格式不合法")
		return
	}
	ws := storage.Workspace{ID: uuid.New(), Name: strings.TrimSpace(req.Name), Slug: req.Slug, CreatedAt: time.Now().UTC()}
	accID, _ := uuid.Parse(actor.AccountID)
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&ws).Error; err != nil {
			return err
		}
		return tx.Create(&storage.WorkspaceMember{WorkspaceID: ws.ID, AccountID: accID, Role: string(iam.WorkspaceOwner), CreatedAt: time.Now().UTC()}).Error
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") || errors.Is(err, gorm.ErrDuplicatedKey) {
			httpapi.Error(c, http.StatusConflict, "conflict", "slug 已存在")
			return
		}
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "创建失败")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": ws})
}

func (s *Service) listWorkspaceMembers(c *gin.Context) {
	wsID, err := uuid.Parse(c.Param("workspaceId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "工作空间不存在")
		return
	}
	actor, _ := iam.ActorFrom(c)
	if !s.isWorkspaceMember(wsID, actor.AccountID) {
		httpapi.Error(c, http.StatusNotFound, "not_found", "工作空间不存在")
		return
	}
	var rows []storage.WorkspaceMember
	if err := s.DB.Where("workspace_id = ?", wsID).Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

func (s *Service) addWorkspaceMember(c *gin.Context) {
	wsID, err := uuid.Parse(c.Param("workspaceId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "工作空间不存在")
		return
	}
	actor, _ := iam.ActorFrom(c)
	role, ok := s.workspaceRole(wsID, actor.AccountID)
	if !ok || role != string(iam.WorkspaceOwner) {
		httpapi.Error(c, http.StatusNotFound, "not_found", "工作空间不存在")
		return
	}
	var req struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil || req.Email == "" || !iam.IsValidWorkspaceRole(req.Role) || req.Role == string(iam.WorkspaceOwner) {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "email/role 不合法")
		return
	}
	acc, err := s.findOrCreateAccount(req.Email)
	if err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_email", "邮箱不合法")
		return
	}
	row := storage.WorkspaceMember{WorkspaceID: wsID, AccountID: acc.ID, Role: req.Role, CreatedAt: time.Now().UTC()}
	if err := s.DB.Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "添加失败")
		return
	}
	s.audit(c, nil, &wsID, "workspace_member.add", "account", acc.ID.String(), "success", map[string]any{"role": req.Role})
	c.JSON(http.StatusCreated, gin.H{"data": row})
}

func (s *Service) findOrCreateAccount(email string) (*storage.Account, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || !strings.Contains(email, "@") || len(email) > 254 {
		return nil, errors.New("invalid email")
	}
	var acc storage.Account
	err := s.DB.Where("email = ?", email).First(&acc).Error
	if err == nil {
		return &acc, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	acc = storage.Account{ID: uuid.New(), Email: email, DisplayName: strings.Split(email, "@")[0], CreatedAt: time.Now().UTC()}
	if err := s.DB.Create(&acc).Error; err != nil {
		return nil, err
	}
	return &acc, nil
}

func (s *Service) isWorkspaceMember(wsID uuid.UUID, accountID string) bool {
	var role string
	err := s.DB.Table("workspace_members").Select("role").Where("workspace_id = ? AND account_id = ?", wsID, accountID).Scan(&role).Error
	return err == nil && role != ""
}

func (s *Service) workspaceRole(wsID uuid.UUID, accountID string) (string, bool) {
	var role string
	err := s.DB.Table("workspace_members").Select("role").Where("workspace_id = ? AND account_id = ?", wsID, accountID).Scan(&role).Error
	return role, err == nil && role != ""
}

func (s *Service) listProjects(c *gin.Context) {
	actor, _ := iam.ActorFrom(c)
	params, err := httpapi.ParseList(c)
	if err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", err.Error())
		return
	}
	q := s.DB.Table("projects p").
		Select("p.*").
		Joins("JOIN project_members pm ON pm.project_id = p.id AND pm.account_id = ?", actor.AccountID).
		Order("p.created_at DESC, p.id DESC").Limit(params.Limit + 1)
	if ws := c.Query("workspace_id"); ws != "" {
		q = q.Where("p.workspace_id = ?", ws)
	}
	if params.CursorTime != nil {
		cid, _ := uuid.Parse(params.CursorID)
		q = q.Where("(p.created_at, p.id) < (?, ?)", *params.CursorTime, cid)
	}
	var rows []storage.Project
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
	out := gin.H{"data": rows}
	if next != "" {
		out["next_cursor"] = next
	}
	c.JSON(http.StatusOK, out)
}

func (s *Service) createProject(c *gin.Context) {
	actor, _ := iam.ActorFrom(c)
	var req struct {
		WorkspaceID     string `json:"workspace_id"`
		Name            string `json:"name"`
		Slug            string `json:"slug"`
		Template        string `json:"template"`
		CatalogTemplate string `json:"catalog_template"`
		Timezone        string `json:"timezone"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	wsID, err := uuid.Parse(req.WorkspaceID)
	if err != nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "workspace_id", "workspace_id 不合法")
		return
	}
	role, ok := s.workspaceRole(wsID, actor.AccountID)
	if !ok {
		httpapi.Error(c, http.StatusNotFound, "not_found", "工作空间不存在")
		return
	}
	if !iam.CanManageWorkspace(iam.WorkspaceRole(role)) {
		httpapi.Error(c, http.StatusForbidden, "forbidden", "没有创建项目的权限")
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "name", "name 必填")
		return
	}
	if req.Slug == "" {
		req.Slug = "project-" + uuid.NewString()[:8]
	}
	if !validSlug(req.Slug) {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "slug", "slug 格式不合法")
		return
	}
	if req.Template == "" {
		req.Template = "general"
	}
	if req.Template != "general" && req.Template != "utility" && req.Template != "community" {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "template", "template 不合法")
		return
	}
	if req.CatalogTemplate == "" {
		req.CatalogTemplate = "lumaris"
	}
	if req.CatalogTemplate != "lumaris" && req.CatalogTemplate != "marketours" {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "catalog_template", "catalog_template 不合法")
		return
	}
	if req.Timezone == "" {
		req.Timezone = "Asia/Shanghai"
	}
	if _, err := time.LoadLocation(req.Timezone); err != nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "timezone", "时区不合法")
		return
	}
	p := storage.Project{
		ID: uuid.New(), WorkspaceID: wsID, Name: strings.TrimSpace(req.Name), Slug: req.Slug,
		Template: req.Template, CatalogTemplate: req.CatalogTemplate, Timezone: req.Timezone,
		IdentityMode: "anonymous", Status: "active", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	accID, _ := uuid.Parse(actor.AccountID)
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&p).Error; err != nil {
			return err
		}
		if err := tx.Create(&storage.ProjectMember{ProjectID: p.ID, AccountID: accID, Role: string(iam.RoleProjectAdmin), CreatedAt: time.Now().UTC()}).Error; err != nil {
			return err
		}
		// 默认创建 development / production 两个环境，默认生产环境。
		for _, env := range []struct {
			name, slug string
			def        bool
		}{{"开发环境", "development", false}, {"生产环境", "production", true}} {
			row := storage.Environment{ID: uuid.New(), ProjectID: p.ID, Name: env.name, Slug: env.slug, IsDefault: env.def, CreatedAt: time.Now().UTC()}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		return seedDefinitions(tx, p.ID, p.CatalogTemplate)
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			httpapi.Error(c, http.StatusConflict, "conflict", "slug 已存在")
			return
		}
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "创建失败")
		return
	}
	s.audit(c, &p.ID, &wsID, "project.create", "project", p.ID.String(), "success", map[string]any{"template": p.Template, "catalog_template": p.CatalogTemplate})
	c.JSON(http.StatusCreated, gin.H{"data": p})
}

func seedDefinitions(tx *gorm.DB, projectID uuid.UUID, catalogTemplate string) error {
	cat, err := registry.LoadCatalog()
	if err != nil {
		return err
	}
	events, err := cat.EventsForProject(catalogTemplate)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	names := make([]string, 0, len(events))
	for name := range events {
		names = append(names, name)
	}
	// 稳定顺序便于测试与迁移对账。
	sortStrings(names)
	for _, name := range names {
		def := events[name]
		props, _ := json.Marshal(def.Properties)
		when, _ := json.Marshal(def.RequiredWhen)
		row := storage.EventDefinition{
			ID: uuid.New(), ProjectID: projectID, EventName: name, EventVersion: def.Version,
			EventType: def.Type, Description: def.Description, Sources: storage.StringArray(def.Sources),
			RequiredProperties: storage.StringArray(def.Required), Properties: props, RequiredWhen: when,
			Foreground: def.Foreground, SubjectRefRequired: def.SubjectRefRequired,
			Status: "published", CreatedAt: now, PublishedAt: &now,
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		for propName, propDef := range def.Properties {
			constraints, _ := json.Marshal(propDef)
			var enumRef *string
			if propDef.EnumRef != "" {
				e := propDef.EnumRef
				enumRef = &e
			} else if propDef.Ref != "" {
				e := propDef.Ref
				enumRef = &e
			}
			required := containsString(def.Required, propName)
			pd := storage.PropertyDefinition{
				ID: uuid.New(), ProjectID: projectID, EventName: name, EventVersion: def.Version,
				Name: propName, Type: propDef.Type, EnumRef: enumRef, Required: required,
				Constraints: constraints, Description: "",
			}
			if err := tx.Create(&pd).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Service) getProject(c *gin.Context) {
	id, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	p, _, ok := s.access(c, id, iam.ActionViewAggregate, false)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": p})
}

func (s *Service) updateProject(c *gin.Context) {
	id, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	p, _, ok := s.access(c, id, iam.ActionManageProject, false)
	if !ok {
		return
	}
	var req struct {
		Name         *string `json:"name"`
		Timezone     *string `json:"timezone"`
		Status       *string `json:"status"`
		Template     *string `json:"template"`
		IdentityMode *string `json:"identity_mode"`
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
		p.Name = strings.TrimSpace(*req.Name)
	}
	if req.Timezone != nil {
		if _, err := time.LoadLocation(*req.Timezone); err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "timezone", "时区不合法")
			return
		}
		// 时区更改创建新口径：记录审计，不移动历史日期。
		p.Timezone = *req.Timezone
	}
	if req.Status != nil {
		if *req.Status != "active" && *req.Status != "disabled" {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "status", "status 不合法")
			return
		}
		p.Status = *req.Status
	}
	if req.Template != nil {
		if *req.Template != "general" && *req.Template != "utility" && *req.Template != "community" {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "template", "template 不合法")
			return
		}
		p.Template = *req.Template
	}
	if req.IdentityMode != nil {
		if *req.IdentityMode != "anonymous" && *req.IdentityMode != "verified" {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "identity_mode", "identity_mode 不合法")
			return
		}
		p.IdentityMode = *req.IdentityMode
	}
	p.UpdatedAt = time.Now().UTC()
	if err := s.DB.Save(&p).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "更新失败")
		return
	}
	s.audit(c, &p.ID, &p.WorkspaceID, "project.update", "project", p.ID.String(), "success", map[string]any{"status": p.Status, "timezone": p.Timezone, "identity_mode": p.IdentityMode})
	c.JSON(http.StatusOK, gin.H{"data": p})
}

func (s *Service) listApps(c *gin.Context) {
	id, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := s.access(c, id, iam.ActionViewAggregate, false); !ok {
		return
	}
	var rows []storage.Application
	if err := s.DB.Where("project_id = ?", id).Order("created_at ASC, id ASC").Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

func (s *Service) createApp(c *gin.Context) {
	id, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := s.access(c, id, iam.ActionManageProject, false); !ok {
		return
	}
	var req struct {
		Name     string `json:"name"`
		Slug     string `json:"slug"`
		Platform string `json:"platform"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "name 必填")
		return
	}
	if req.Slug == "" {
		req.Slug = "app-" + uuid.NewString()[:8]
	}
	if !validSlug(req.Slug) {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "slug", "slug 格式不合法")
		return
	}
	if req.Platform == "" {
		req.Platform = "flutter"
	}
	switch req.Platform {
	case "flutter", "ios", "android", "web", "api", "other":
	default:
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "platform", "platform 不合法")
		return
	}
	app := storage.Application{ID: uuid.New(), ProjectID: id, Name: strings.TrimSpace(req.Name), Slug: req.Slug, Platform: req.Platform, CreatedAt: time.Now().UTC()}
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&app).Error; err != nil {
			return err
		}
		var envs []storage.Environment
		if err := tx.Where("project_id = ?", id).Find(&envs).Error; err != nil {
			return err
		}
		for _, env := range envs {
			if err := tx.Create(&storage.ApplicationEnvironment{ApplicationID: app.ID, EnvironmentID: env.ID, ProjectID: id, CreatedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			httpapi.Error(c, http.StatusConflict, "conflict", "slug 已存在")
			return
		}
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "创建失败")
		return
	}
	s.audit(c, &id, nil, "application.create", "application", app.ID.String(), "success", map[string]any{"platform": app.Platform})
	c.JSON(http.StatusCreated, gin.H{"data": app})
}

func (s *Service) listEnvironments(c *gin.Context) {
	id, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := s.access(c, id, iam.ActionViewAggregate, false); !ok {
		return
	}
	var rows []storage.Environment
	if err := s.DB.Where("project_id = ?", id).Order("created_at ASC, id ASC").Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

func (s *Service) createEnvironment(c *gin.Context) {
	id, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := s.access(c, id, iam.ActionManageProject, false); !ok {
		return
	}
	var req struct {
		Name      string `json:"name"`
		Slug      string `json:"slug"`
		IsDefault bool   `json:"is_default"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "name 必填")
		return
	}
	if req.Slug == "" {
		req.Slug = "env-" + uuid.NewString()[:8]
	}
	if !validSlug(req.Slug) {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "slug", "slug 格式不合法")
		return
	}
	env := storage.Environment{ID: uuid.New(), ProjectID: id, Name: strings.TrimSpace(req.Name), Slug: req.Slug, IsDefault: req.IsDefault, CreatedAt: time.Now().UTC()}
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		if req.IsDefault {
			if err := tx.Model(&storage.Environment{}).Where("project_id = ?", id).Update("is_default", false).Error; err != nil {
				return err
			}
		}
		if err := tx.Create(&env).Error; err != nil {
			return err
		}
		var apps []storage.Application
		if err := tx.Where("project_id = ?", id).Find(&apps).Error; err != nil {
			return err
		}
		for _, app := range apps {
			if err := tx.Create(&storage.ApplicationEnvironment{ApplicationID: app.ID, EnvironmentID: env.ID, ProjectID: id, CreatedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			httpapi.Error(c, http.StatusConflict, "conflict", "slug 已存在")
			return
		}
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "创建失败")
		return
	}
	s.audit(c, &id, nil, "environment.create", "environment", env.ID.String(), "success", map[string]any{"slug": env.Slug})
	c.JSON(http.StatusCreated, gin.H{"data": env})
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return hex.EncodeToString(b)
}

func (s *Service) listKeys(c *gin.Context) {
	id, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := s.access(c, id, iam.ActionViewAggregate, false); !ok {
		return
	}
	var rows []storage.APIKey
	if err := s.DB.Where("project_id = ?", id).Order("created_at DESC, id DESC").Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

func (s *Service) createKey(c *gin.Context) {
	id, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := s.access(c, id, iam.ActionManageKeys, false); !ok {
		return
	}
	var req struct {
		ApplicationID string     `json:"application_id"`
		EnvironmentID string     `json:"environment_id"`
		Kind          string     `json:"kind"`
		Name          string     `json:"name"`
		ExpiresAt     *time.Time `json:"expires_at"`
	}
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
	if req.Kind != "client" && req.Kind != "server" {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "kind", "kind 只能是 client/server")
		return
	}
	var ae storage.ApplicationEnvironment
	if err := s.DB.Where("application_id = ? AND environment_id = ? AND project_id = ?", appID, envID, id).First(&ae).Error; err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_scope", "应用与环境未绑定或不属于该项目")
		return
	}
	if req.ExpiresAt != nil && req.ExpiresAt.Before(time.Now()) {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "expires_at", "到期时间必须晚于当前时间")
		return
	}
	prefix := randomHex(6)
	secret := randomHex(24)
	plain := "pk_" + req.Kind + "_" + prefix + "." + secret
	actor, _ := iam.ActorFrom(c)
	accID, _ := uuid.Parse(actor.AccountID)
	key := storage.APIKey{
		ID: uuid.New(), ProjectID: id, ApplicationID: appID, EnvironmentID: envID,
		Kind: req.Kind, Prefix: prefix, KeyHash: hashKey(plain), Name: req.Name,
		ExpiresAt: req.ExpiresAt, CreatedBy: &accID, CreatedAt: time.Now().UTC(),
	}
	if err := s.DB.Create(&key).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "创建失败")
		return
	}
	s.audit(c, &id, nil, "api_key.create", "api_key", key.ID.String(), "success", map[string]any{"kind": key.Kind, "application_id": appID.String(), "environment_id": envID.String()})
	c.JSON(http.StatusCreated, gin.H{"data": gin.H{
		"id": key.ID, "project_id": key.ProjectID, "application_id": key.ApplicationID, "environment_id": key.EnvironmentID,
		"kind": key.Kind, "name": key.Name, "prefix": key.Prefix, "expires_at": key.ExpiresAt, "created_at": key.CreatedAt,
		"key": plain,
	}})
}

func (s *Service) revokeKey(c *gin.Context) {
	id, err := uuid.Parse(c.Param("projectId"))
	keyID, err2 := uuid.Parse(c.Param("keyId"))
	if err != nil || err2 != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "凭据不存在")
		return
	}
	if _, _, ok := s.access(c, id, iam.ActionManageKeys, false); !ok {
		return
	}
	now := time.Now().UTC()
	res := s.DB.Model(&storage.APIKey{}).Where("id = ? AND project_id = ? AND revoked_at IS NULL", keyID, id).Update("revoked_at", now)
	if res.Error != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "吊销失败")
		return
	}
	if res.RowsAffected == 0 {
		httpapi.Error(c, http.StatusNotFound, "not_found", "凭据不存在")
		return
	}
	s.audit(c, &id, nil, "api_key.revoke", "api_key", keyID.String(), "success", nil)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"id": keyID, "revoked_at": now}})
}

func (s *Service) listMembers(c *gin.Context) {
	id, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := s.access(c, id, iam.ActionViewUsage, false); !ok {
		return
	}
	var rows []storage.ProjectMember
	if err := s.DB.Where("project_id = ?", id).Order("created_at ASC").Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows})
}

func (s *Service) addMember(c *gin.Context) {
	id, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := s.access(c, id, iam.ActionManageMembers, false); !ok {
		return
	}
	var req struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := httpapi.DecodeJSON(c, &req); err != nil || req.Email == "" || !iam.IsValidProjectRole(req.Role) {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "email/role 不合法")
		return
	}
	acc, err := s.findOrCreateAccount(req.Email)
	if err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_email", "邮箱不合法")
		return
	}
	row := storage.ProjectMember{ProjectID: id, AccountID: acc.ID, Role: req.Role, CreatedAt: time.Now().UTC()}
	if err := s.DB.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "project_id"}, {Name: "account_id"}}, DoUpdates: clause.AssignmentColumns([]string{"role"})}).Create(&row).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "添加失败")
		return
	}
	s.audit(c, &id, nil, "project_member.add", "account", acc.ID.String(), "success", map[string]any{"role": req.Role})
	c.JSON(http.StatusCreated, gin.H{"data": row})
}

func (s *Service) removeMember(c *gin.Context) {
	id, err := uuid.Parse(c.Param("projectId"))
	accID, err2 := uuid.Parse(c.Param("accountId"))
	if err != nil || err2 != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "成员不存在")
		return
	}
	if _, _, ok := s.access(c, id, iam.ActionManageMembers, false); !ok {
		return
	}
	var target storage.ProjectMember
	if err := s.DB.Where("project_id = ? AND account_id = ?", id, accID).First(&target).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "成员不存在")
		return
	}
	if target.Role == string(iam.RoleProjectAdmin) {
		var admins int64
		s.DB.Model(&storage.ProjectMember{}).Where("project_id = ? AND role = ?", id, iam.RoleProjectAdmin).Count(&admins)
		if admins <= 1 {
			httpapi.Error(c, http.StatusConflict, "last_admin", "项目至少保留一个管理员")
			return
		}
	}
	if err := s.DB.Where("project_id = ? AND account_id = ?", id, accID).Delete(&storage.ProjectMember{}).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "移除失败")
		return
	}
	s.audit(c, &id, nil, "project_member.remove", "account", accID.String(), "success", nil)
	c.Status(http.StatusNoContent)
}

func (s *Service) listAuditLogs(c *gin.Context) {
	id, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := s.access(c, id, iam.ActionViewAudit, false); !ok {
		return
	}
	params, err := httpapi.ParseList(c)
	if err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", err.Error())
		return
	}
	q := s.DB.Where("project_id = ?", id).Order("created_at DESC, id DESC").Limit(params.Limit + 1)
	if params.CursorTime != nil {
		q = q.Where("created_at < ? OR (created_at = ? AND id < ?)", *params.CursorTime, *params.CursorTime, params.CursorID)
	}
	var rows []storage.AuditLog
	if err := q.Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	next := ""
	if len(rows) > params.Limit {
		rows = rows[:params.Limit]
		last := rows[len(rows)-1]
		next = httpapi.EncodeCursor(last.CreatedAt, strconvFormatInt(last.ID))
	}
	out := gin.H{"data": rows}
	if next != "" {
		out["next_cursor"] = next
	}
	c.JSON(http.StatusOK, out)
}

func strconvFormatInt(v int64) string {
	return fmt.Sprintf("%d", v)
}

func (s *Service) getUsage(c *gin.Context) {
	id, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := s.access(c, id, iam.ActionViewUsage, false); !ok {
		return
	}
	var eventCount, installationCount, batchCount int64
	s.DB.Model(&storage.Event{}).Where("project_id = ?", id).Count(&eventCount)
	s.DB.Model(&storage.Installation{}).Where("project_id = ?", id).Count(&installationCount)
	s.DB.Model(&storage.IngestBatch{}).Where("project_id = ?", id).Count(&batchCount)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{
		"event_count": eventCount, "installation_count": installationCount, "batch_count": batchCount,
	}})
}
