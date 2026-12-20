package iam

import "github.com/gin-gonic/gin"

// ProjectRole 是项目内角色；工作空间角色不能自动绕过项目明细授权。
type ProjectRole string

const (
	RoleProjectAdmin ProjectRole = "project_admin"
	RoleDeveloper    ProjectRole = "developer"
	RoleAnalyst      ProjectRole = "analyst"
	RoleViewer       ProjectRole = "viewer"
)

// WorkspaceRole 是空间级角色，只覆盖空间/项目生命周期，不自动获得项目数据权限。
type WorkspaceRole string

const (
	WorkspaceOwner WorkspaceRole = "owner"
	WorkspaceAdmin WorkspaceRole = "admin"
	WorkspaceMember WorkspaceRole = "member"
)

// Action 是权限矩阵中的受控操作。
type Action string

const (
	ActionViewAggregate     Action = "view_aggregate"
	ActionViewRealtime      Action = "view_realtime_detail"
	ActionEditDefinitions   Action = "edit_definitions"
	ActionPublishConfig     Action = "publish_config"
	ActionManageKeys        Action = "manage_keys"
	ActionManageMembers     Action = "manage_members"
	ActionCreateInsight     Action = "create_insight"
	ActionRequestExport     Action = "request_export"
	ActionManageExport      Action = "manage_export"
	ActionManageDeletion    Action = "manage_deletion"
	ActionViewAudit         Action = "view_audit"
	ActionViewUsage         Action = "view_usage"
	ActionManageProject     Action = "manage_project"
)

// Can 按设计 §5.3 的权限矩阵判定项目内操作。
// production 仅影响开发角色的实时明细访问：开发角色只能看非生产环境。
func Can(role ProjectRole, action Action, production bool) bool {
	switch role {
	case RoleProjectAdmin:
		return true
	case RoleDeveloper:
		switch action {
		case ActionViewAggregate, ActionEditDefinitions, ActionCreateInsight, ActionViewUsage:
			return true
		case ActionViewRealtime:
			return !production
		default:
			return false
		}
	case RoleAnalyst:
		switch action {
		case ActionViewAggregate, ActionCreateInsight, ActionViewUsage, ActionRequestExport:
			return true
		default:
			return false
		}
	case RoleViewer:
		return action == ActionViewAggregate
	default:
		return false
	}
}

func IsValidProjectRole(role string) bool {
	switch ProjectRole(role) {
	case RoleProjectAdmin, RoleDeveloper, RoleAnalyst, RoleViewer:
		return true
	}
	return false
}

func IsValidWorkspaceRole(role string) bool {
	switch WorkspaceRole(role) {
	case WorkspaceOwner, WorkspaceAdmin, WorkspaceMember:
		return true
	}
	return false
}

// CanManageWorkspace 判定空间管理权限：只有 owner/admin 可以创建项目、管理空间与配额。
func CanManageWorkspace(role WorkspaceRole) bool {
	return role == WorkspaceOwner || role == WorkspaceAdmin
}

const actorKey = "pulse_actor"

type Actor struct {
	AccountID  string `json:"account_id"`
	Email      string `json:"email"`
	DisplayName string `json:"display_name"`
	ViaCookie  bool   `json:"-"`
	CSRFToken  string `json:"-"`
}

func SetActor(c *gin.Context, actor Actor) {
	c.Set(actorKey, actor)
}

func ActorFrom(c *gin.Context) (Actor, bool) {
	v, ok := c.Get(actorKey)
	if !ok {
		return Actor{}, false
	}
	a, ok := v.(Actor)
	return a, ok
}
