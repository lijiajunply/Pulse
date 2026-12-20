package iam

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"pulse/apps/server/internal/httpapi"
	"pulse/apps/server/internal/storage"
)

// RequireProjectAccess 统一校验项目成员关系与权限矩阵；跨项目对象返回 404。
func RequireProjectAccess(c *gin.Context, db *gorm.DB, projectID uuid.UUID, action Action, production bool) (storage.Project, storage.ProjectMember, bool) {
	actor, ok := ActorFrom(c)
	if !ok {
		httpapi.Error(c, http.StatusUnauthorized, "unauthorized", "需要登录")
		return storage.Project{}, storage.ProjectMember{}, false
	}
	var p storage.Project
	if err := db.Where("id = ?", projectID).First(&p).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return p, storage.ProjectMember{}, false
	}
	var pm storage.ProjectMember
	if err := db.Where("project_id = ? AND account_id = ?", projectID, actor.AccountID).First(&pm).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return p, pm, false
	}
	if action != "" && !Can(ProjectRole(pm.Role), action, production) {
		WriteAudit(db, c, &projectID, string(action), "project", projectID.String(), "denied", map[string]any{"role": pm.Role})
		httpapi.Error(c, http.StatusForbidden, "forbidden", "没有执行该操作的权限")
		return p, pm, false
	}
	return p, pm, true
}

func IsProductionEnvironment(db *gorm.DB, projectID, environmentID uuid.UUID) bool {
	var slug string
	if err := db.Table("environments").Select("slug").Where("project_id = ? AND id = ?", projectID, environmentID).Scan(&slug).Error; err != nil {
		return true
	}
	return slug == "production"
}

// WriteAudit 记录成功或拒绝的敏感操作；metadata 只放受控字段。
func WriteAudit(db *gorm.DB, c *gin.Context, projectID *uuid.UUID, action, targetType, targetID, result string, meta map[string]any) {
	actor, _ := ActorFrom(c)
	var actorID *uuid.UUID
	if actor.AccountID != "" {
		if id, err := uuid.Parse(actor.AccountID); err == nil {
			actorID = &id
		}
	}
	raw, _ := json.Marshal(httpapi.AuditMeta(c, meta))
	row := storage.AuditLog{
		ProjectID: projectID, ActorAccountID: actorID, Action: action, TargetType: targetType,
		TargetID: targetID, Result: result, Metadata: raw, CreatedAt: time.Now().UTC(),
	}
	_ = db.Create(&row).Error
}
