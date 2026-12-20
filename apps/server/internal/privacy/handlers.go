package privacy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"pulse/apps/server/internal/config"
	"pulse/apps/server/internal/httpapi"
	"pulse/apps/server/internal/iam"
	"pulse/apps/server/internal/storage"
)

type Handler struct {
	DB  *gorm.DB
	Cfg *config.Config
}

func NewHandler(db *gorm.DB, cfg *config.Config) *Handler { return &Handler{DB: db, Cfg: cfg} }

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// DeriveReceipt 生成确定性不透明回执凭证，保证同一主体重复删除请求幂等返回同一凭证。
func (h *Handler) DeriveReceipt(projectID, appID, envID uuid.UUID, subject string) string {
	mac := hmac.New(sha256.New, []byte(h.Cfg.Auth.SessionSecret))
	mac.Write([]byte("pulse-delete-receipt-v1|"))
	mac.Write([]byte(projectID.String() + "|" + appID.String() + "|" + envID.String() + "|" + subject))
	return "pr_" + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// ReceiptHash 存储回执凭证验证值。
func ReceiptHash(receipt string) string { return sha256Hex(receipt) }

// RegisterPublic 注册公开的安装登记、删除与状态接口。
func (h *Handler) RegisterPublic(r *gin.Engine) {
	r.POST("/v1/privacy/enroll", h.enroll)
	r.POST("/v1/privacy/delete", h.deletePublic)
	r.GET("/v1/privacy/status", h.status)
}

// RegisterManagement 注册项目管理员触发的删除流程。
func (h *Handler) RegisterManagement(r *gin.Engine, requireAuth, requireCSRF gin.HandlerFunc) {
	api := r.Group("/api/v1/projects/:projectId/deletions")
	api.Use(requireAuth)
	api.GET("", h.listDeletions)
	api.POST("", requireCSRF, h.deleteByAdmin)
}

type enrollReq struct {
	AnonymousID      string `json:"anonymous_id"`
	DeleteToken      string `json:"delete_token"`
	DeleteCredential string `json:"delete_credential"`
	DeleteTokenHash  string `json:"delete_token_hash"`
	Verifier         string `json:"verifier"`
	Token            string `json:"token"`
}

func (r enrollReq) token() string {
	for _, v := range []string{r.DeleteToken, r.DeleteCredential, r.DeleteTokenHash, r.Verifier, r.Token} {
		if v != "" {
			return v
		}
	}
	return ""
}

func (h *Handler) enroll(c *gin.Context) {
	key, err := storage.LookupAPIKey(h.DB, c.GetHeader("X-Pulse-Key"), "client")
	if err != nil {
		httpapi.Error(c, http.StatusUnauthorized, "invalid_key", "采集 Key 无效或已停用")
		return
	}
	var req enrollReq
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	anonID, err := uuid.Parse(req.AnonymousID)
	if err != nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "anonymous_id", "anonymous_id 必须是 UUID")
		return
	}
	token := req.token()
	if len(token) < 8 || len(token) > 256 {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "delete_token", "随机删除凭证长度不合法")
		return
	}
	tokenHash := sha256Hex(token)
	now := time.Now().UTC()

	var existing storage.Installation
	err = h.DB.Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?", key.ProjectID, key.ApplicationID, key.EnvironmentID, anonID).First(&existing).Error
	if err == nil {
		if existing.DeleteTokenHash == tokenHash && existing.Status != "deleted" {
			c.JSON(http.StatusOK, gin.H{"data": gin.H{
				"project_id": key.ProjectID, "application_id": key.ApplicationID,
				"environment_id": key.EnvironmentID, "anonymous_id": anonID,
			}})
			return
		}
		httpapi.Error(c, http.StatusConflict, "binding_conflict", "安装绑定冲突，不接受覆盖")
		return
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "登记失败")
		return
	}
	inst := storage.Installation{
		ID: uuid.New(), ProjectID: key.ProjectID, ApplicationID: key.ApplicationID, EnvironmentID: key.EnvironmentID,
		AnonymousID: anonID, DeleteTokenHash: tokenHash, Status: "active",
		FirstSeenAt: now, LastSeenAt: now, CreatedAt: now,
	}
	if err := h.DB.Create(&inst).Error; err != nil {
		// 并发登记：重新读取判定是否同一绑定。
		var again storage.Installation
		if e2 := h.DB.Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?", key.ProjectID, key.ApplicationID, key.EnvironmentID, anonID).First(&again).Error; e2 == nil &&
			again.DeleteTokenHash == tokenHash && again.Status != "deleted" {
			c.JSON(http.StatusOK, gin.H{"data": gin.H{
				"project_id": key.ProjectID, "application_id": key.ApplicationID,
				"environment_id": key.EnvironmentID, "anonymous_id": anonID,
			}})
			return
		}
		httpapi.Error(c, http.StatusConflict, "binding_conflict", "安装绑定冲突，不接受覆盖")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": gin.H{
		"project_id": key.ProjectID, "application_id": key.ApplicationID,
		"environment_id": key.EnvironmentID, "anonymous_id": anonID,
	}})
}

type deleteReq struct {
	AnonymousID      string `json:"anonymous_id"`
	DeleteToken      string `json:"delete_token"`
	DeleteCredential string `json:"delete_credential"`
	Verifier         string `json:"verifier"`
	Token            string `json:"token"`
	Receipt          string `json:"receipt"`
}

func (r deleteReq) token() string {
	for _, v := range []string{r.DeleteToken, r.DeleteCredential, r.Verifier, r.Token} {
		if v != "" {
			return v
		}
	}
	return ""
}

// deletePublic 处理安装归属证明删除，返回 202 与不透明回执，重复请求幂等。
func (h *Handler) deletePublic(c *gin.Context) {
	key, err := storage.LookupAPIKey(h.DB, c.GetHeader("X-Pulse-Key"), "client")
	if err != nil {
		httpapi.Error(c, http.StatusUnauthorized, "invalid_key", "采集 Key 无效或已停用")
		return
	}
	var req deleteReq
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	anonID, err := uuid.Parse(req.AnonymousID)
	if err != nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "anonymous_id", "anonymous_id 必须是 UUID")
		return
	}
	var inst storage.Installation
	err = h.DB.Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?", key.ProjectID, key.ApplicationID, key.EnvironmentID, anonID).First(&inst).Error
	if err != nil {
		httpapi.Error(c, http.StatusForbidden, "invalid_proof", "安装归属证明无效")
		return
	}
	token := req.token()
	if token == "" || !hmac.Equal([]byte(sha256Hex(token)), []byte(inst.DeleteTokenHash)) {
		httpapi.Error(c, http.StatusForbidden, "invalid_proof", "安装归属证明无效")
		return
	}
	receipt, err := h.createDeletion(key.ProjectID, key.ApplicationID, key.EnvironmentID, &anonID, nil, "verified")
	if err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "删除申请失败")
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"receipt": receipt, "stage": "verified"})
}

type adminDeleteReq struct {
	ApplicationID string `json:"application_id"`
	EnvironmentID string `json:"environment_id"`
	AnonymousID   string `json:"anonymous_id"`
	SubjectRef    string `json:"subject_ref"`
}

func (h *Handler) deleteByAdmin(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionManageDeletion, false); !ok {
		return
	}
	var req adminDeleteReq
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
	var ae storage.ApplicationEnvironment
	if err := h.DB.Where("project_id = ? AND application_id = ? AND environment_id = ?", pid, appID, envID).First(&ae).Error; err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_scope", "应用与环境未绑定或不属于该项目")
		return
	}
	if req.AnonymousID == "" && req.SubjectRef == "" {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "anonymous_id 或 subject_ref 必填")
		return
	}
	var anon *uuid.UUID
	if req.AnonymousID != "" {
		id, err := uuid.Parse(req.AnonymousID)
		if err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "anonymous_id", "anonymous_id 必须是 UUID")
			return
		}
		anon = &id
	}
	var subj *string
	if req.SubjectRef != "" {
		s := req.SubjectRef
		subj = &s
	}
	stage := "requested"
	receipt, err := h.createDeletion(pid, appID, envID, anon, subj, stage)
	if err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "删除申请失败")
		return
	}
	iam.WriteAudit(h.DB, c, &pid, "deletion.request", "deletion_request", req.AnonymousID+req.SubjectRef, "success", nil)
	c.JSON(http.StatusAccepted, gin.H{"receipt": receipt, "stage": stage})
}

// createDeletion 创建或返回现有删除请求；receipt 为确定性不透明凭证。
func (h *Handler) createDeletion(projectID, appID, envID uuid.UUID, anonymousID *uuid.UUID, subjectRef *string, initialStage string) (string, error) {
	subjectKey := ""
	if anonymousID != nil {
		subjectKey = "anon:" + anonymousID.String()
	} else if subjectRef != nil {
		subjectKey = "subj:" + *subjectRef
	}
	receipt := h.DeriveReceipt(projectID, appID, envID, subjectKey)
	hash := ReceiptHash(receipt)
	now := time.Now().UTC()
	var existing storage.DeletionRequest
	err := h.DB.Where("receipt_hash = ?", hash).First(&existing).Error
	if err == nil {
		return receipt, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	row := storage.DeletionRequest{
		ID: uuid.New(), ProjectID: projectID, ApplicationID: appID, EnvironmentID: envID,
		AnonymousID: anonymousID, SubjectRef: subjectRef, Status: initialStage,
		ReceiptHash: hash, RequestedAt: now, UpdatedAt: now,
	}
	if initialStage == "verified" {
		row.VerifiedAt = &now
	}
	if err := h.DB.Create(&row).Error; err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			return receipt, nil
		}
		return "", err
	}
	// 立即阻断该主体写入。幂等更新安装状态。
	if anonymousID != nil {
		_ = h.DB.Model(&storage.Installation{}).
			Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?", projectID, appID, envID, *anonymousID).
			Update("status", "pending_deletion").Error
	}
	return receipt, nil
}

func (h *Handler) status(c *gin.Context) {
	receipt := strings.TrimSpace(c.GetHeader("X-Pulse-Receipt"))
	if receipt == "" {
		httpapi.Error(c, http.StatusUnauthorized, "missing_receipt", "缺少回执凭证")
		return
	}
	var row storage.DeletionRequest
	if err := h.DB.Where("receipt_hash = ?", ReceiptHash(receipt)).First(&row).Error; err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "回执不存在")
		return
	}
	body := gin.H{"stage": row.Status}
	if row.CompletedAt != nil {
		body["completed_at"] = row.CompletedAt.UTC().Format(time.RFC3339)
	}
	c.JSON(http.StatusOK, body)
}

func (h *Handler) listDeletions(c *gin.Context) {
	pid, err := uuid.Parse(c.Param("projectId"))
	if err != nil {
		httpapi.Error(c, http.StatusNotFound, "not_found", "项目不存在")
		return
	}
	if _, _, ok := iam.RequireProjectAccess(c, h.DB, pid, iam.ActionManageDeletion, false); !ok {
		return
	}
	params, err := httpapi.ParseList(c)
	if err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_query", err.Error())
		return
	}
	q := h.DB.Where("project_id = ?", pid).Order("requested_at DESC, id DESC").Limit(params.Limit + 1)
	if params.CursorTime != nil {
		cid, _ := uuid.Parse(params.CursorID)
		q = q.Where("(requested_at, id) < (?, ?)", *params.CursorTime, cid)
	}
	var rows []storage.DeletionRequest
	if err := q.Find(&rows).Error; err != nil {
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "查询失败")
		return
	}
	next := ""
	if len(rows) > params.Limit {
		rows = rows[:params.Limit]
		last := rows[len(rows)-1]
		next = httpapi.EncodeCursor(last.RequestedAt, last.ID.String())
	}
	items := make([]gin.H, 0, len(rows))
	for _, r := range rows {
		items = append(items, gin.H{
			"id": r.ID, "application_id": r.ApplicationID, "environment_id": r.EnvironmentID,
			"stage": r.Status, "requested_at": r.RequestedAt, "verified_at": r.VerifiedAt,
			"completed_at": r.CompletedAt, "updated_at": r.UpdatedAt, "last_error": r.LastError,
		})
	}
	out := gin.H{"data": items}
	if next != "" {
		out["next_cursor"] = next
	}
	c.JSON(http.StatusOK, out)
}

// BlockedSubjects 返回当前范围内被删除流程封锁的匿名主体与 subject_ref。
func BlockedSubjects(db *gorm.DB, projectID, appID, envID uuid.UUID, anonymousIDs []uuid.UUID, subjectRefs []string) (map[string]bool, error) {
	blocked := map[string]bool{}
	if len(anonymousIDs) > 0 {
		var ids []uuid.UUID
		if err := db.Model(&storage.DeletionRequest{}).
			Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id IN ? AND status IN ?",
				projectID, appID, envID, anonymousIDs, []string{"requested", "verified", "blocked", "purging", "recomputing", "completed", "failed"}).
			Pluck("anonymous_id", &ids).Error; err != nil {
			return nil, err
		}
		for _, id := range ids {
			blocked[id.String()] = true
		}
		var pending []uuid.UUID
		if err := db.Model(&storage.Installation{}).
			Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id IN ? AND status <> 'active'",
				projectID, appID, envID, anonymousIDs).Pluck("anonymous_id", &pending).Error; err != nil {
			return nil, err
		}
		for _, id := range pending {
			blocked[id.String()] = true
		}
	}
	if len(subjectRefs) > 0 {
		var refs []string
		if err := db.Model(&storage.DeletionRequest{}).
			Where("project_id = ? AND application_id = ? AND environment_id = ? AND subject_ref IN ? AND status IN ?",
				projectID, appID, envID, subjectRefs, []string{"requested", "verified", "blocked", "purging", "recomputing", "completed", "failed"}).
			Pluck("subject_ref", &refs).Error; err != nil {
			return nil, err
		}
		for _, r := range refs {
			blocked[r] = true
		}
	}
	return blocked, nil
}

// MarshalDeletionMeta 仅用于内部受控审计摘要。
func MarshalDeletionMeta(r storage.DeletionRequest) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"stage": r.Status, "request_id": r.ID})
	return b
}

var _ = clause.OnConflict{}
