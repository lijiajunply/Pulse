package identity

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"pulse/apps/server/internal/httpapi"
	"pulse/apps/server/internal/iam"
	"pulse/apps/server/internal/storage"
)

var subjectRefPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{7,127}$`)

type Handler struct {
	DB *gorm.DB
}

func NewHandler(db *gorm.DB) *Handler { return &Handler{DB: db} }

// RegisterPublic 注册经验证的项目内身份关联 API（仅服务端 Key 可调用）。
func (h *Handler) RegisterPublic(r *gin.Engine) {
	r.POST("/v1/identities/link", h.link)
	r.POST("/v1/identities/unlink", h.unlink)
}

type linkReq struct {
	SubjectRef   string     `json:"subject_ref"`
	AnonymousID  string     `json:"anonymous_id"`
	InstallToken string     `json:"install_token"`
	InstallProof string     `json:"install_proof"`
	BindingProof string     `json:"binding_proof"`
	RequestID    string     `json:"request_id"`
	EffectiveAt  *time.Time `json:"effective_at"`
	EffectiveFrom *time.Time `json:"effective_from"`
}

func (r linkReq) proof() string {
	for _, v := range []string{r.InstallToken, r.InstallProof, r.BindingProof} {
		if v != "" {
			return v
		}
	}
	return ""
}

func (h *Handler) trustedScope(c *gin.Context) (*storage.APIKey, storage.Project, bool) {
	key, err := storage.LookupAPIKey(h.DB, c.GetHeader("X-Pulse-Key"), "server")
	if err != nil {
		httpapi.Error(c, http.StatusUnauthorized, "invalid_key", "服务端 Key 无效或已停用")
		return nil, storage.Project{}, false
	}
	var proj storage.Project
	if err := h.DB.Where("id = ?", key.ProjectID).First(&proj).Error; err != nil {
		httpapi.Error(c, http.StatusUnauthorized, "invalid_key", "服务端 Key 无效或已停用")
		return nil, proj, false
	}
	if proj.IdentityMode != "verified" {
		httpapi.Error(c, http.StatusUnprocessableEntity, "identity_disabled", "项目未启用身份关联模式")
		return key, proj, false
	}
	return key, proj, true
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (h *Handler) link(c *gin.Context) {
	key, proj, ok := h.trustedScope(c)
	if !ok {
		return
	}
	var req linkReq
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	if !subjectRefPattern.MatchString(req.SubjectRef) {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "subject_ref", "subject_ref 必须是已验证的项目随机主体引用")
		return
	}
	anonID, err := uuid.Parse(req.AnonymousID)
	if err != nil {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "anonymous_id", "anonymous_id 必须是 UUID")
		return
	}
	proof := req.proof()
	if len(proof) < 8 {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "install_token", "缺少安装绑定证明")
		return
	}
	reqID := uuid.New()
	if req.RequestID != "" {
		parsed, err := uuid.Parse(req.RequestID)
		if err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "request_id", "request_id 必须是 UUID")
			return
		}
		reqID = parsed
	}
	effectiveAt := time.Now().UTC()
	if req.EffectiveAt != nil {
		effectiveAt = req.EffectiveAt.UTC()
	} else if req.EffectiveFrom != nil {
		effectiveAt = req.EffectiveFrom.UTC()
	}

	var inst storage.Installation
	if err := h.DB.Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?",
		key.ProjectID, key.ApplicationID, key.EnvironmentID, anonID).First(&inst).Error; err != nil {
		httpapi.Error(c, http.StatusForbidden, "invalid_proof", "安装归属证明无效")
		return
	}
	if inst.Status != "active" {
		httpapi.Error(c, http.StatusConflict, "subject_deleted", "安装已处于删除流程")
		return
	}
	if subtle.ConstantTimeCompare([]byte(hashToken(proof)), []byte(inst.DeleteTokenHash)) != 1 {
		httpapi.Error(c, http.StatusForbidden, "invalid_proof", "安装归属证明无效")
		return
	}

	var response gin.H
	status := http.StatusCreated
	err = h.DB.Transaction(func(tx *gorm.DB) error {
		var existingReq storage.IdentityLinkRequest
		err := tx.Where("project_id = ? AND request_id = ?", key.ProjectID, reqID).First(&existingReq).Error
		if err == nil {
			if existingReq.Kind != "link" || existingReq.SubjectRef != req.SubjectRef || existingReq.AnonymousID != anonID {
				return errRequestConflict
			}
			status = http.StatusOK
			var pidRaw string
			_ = tx.Raw(`SELECT p.id::text FROM persons p JOIN person_identities pi ON pi.person_id = p.id
				WHERE p.project_id = ? AND p.environment_id = ? AND p.subject_ref = ?
				AND pi.application_id = ? AND pi.anonymous_id = ? LIMIT 1`,
				key.ProjectID, key.EnvironmentID, req.SubjectRef, key.ApplicationID, anonID).Scan(&pidRaw).Error
			pid, _ := uuid.Parse(pidRaw)
			response = gin.H{"data": gin.H{
				"person_id": pid, "subject_ref": req.SubjectRef, "anonymous_id": anonID,
				"valid_from": existingReq.EffectiveAt, "idempotent": true,
			}}
			return nil
		}
		if err != gorm.ErrRecordNotFound {
			return err
		}

		lockKey := "identity|" + key.ProjectID.String() + "|" + key.ApplicationID.String() + "|" + key.EnvironmentID.String() + "|" + anonID.String()
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", lockKey).Error; err != nil {
			return err
		}
		var open struct {
			ID         uuid.UUID
			PersonID   uuid.UUID
			SubjectRef string
			ValidFrom  time.Time
		}
		err = tx.Raw(`SELECT pi.id, pi.person_id, p.subject_ref, pi.valid_from
			FROM person_identities pi JOIN persons p ON p.id = pi.person_id
			WHERE pi.project_id = ? AND pi.application_id = ? AND pi.environment_id = ?
			  AND pi.anonymous_id = ? AND pi.valid_to IS NULL FOR UPDATE OF pi`,
			key.ProjectID, key.ApplicationID, key.EnvironmentID, anonID).Scan(&open).Error
		if err != nil {
			return err
		}
		if open.ID != uuid.Nil {
			if open.SubjectRef != req.SubjectRef {
				return errIdentityConflict
			}
			// 同一安装重复关联到同一主体：保持幂等。
			reqRow := storage.IdentityLinkRequest{
				ID: uuid.New(), ProjectID: key.ProjectID, ApplicationID: key.ApplicationID, EnvironmentID: key.EnvironmentID,
				RequestID: reqID, Kind: "link", SubjectRef: req.SubjectRef, AnonymousID: anonID,
				EffectiveAt: open.ValidFrom, CreatedAt: time.Now().UTC(),
			}
			if err := tx.Create(&reqRow).Error; err != nil {
				return err
			}
			status = http.StatusOK
			response = gin.H{"data": gin.H{
				"person_id": open.PersonID, "subject_ref": req.SubjectRef, "anonymous_id": anonID,
				"valid_from": open.ValidFrom, "idempotent": true,
			}}
			return nil
		}

		now := time.Now().UTC()
		var personIDRaw string
		if err := tx.Raw(`INSERT INTO persons (id, project_id, environment_id, subject_ref, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (project_id, environment_id, subject_ref)
			DO UPDATE SET updated_at = EXCLUDED.updated_at
			RETURNING id::text`, uuid.New(), key.ProjectID, key.EnvironmentID, req.SubjectRef, now, now).Scan(&personIDRaw).Error; err != nil {
			return err
		}
		personID, err := uuid.Parse(personIDRaw)
		if err != nil {
			return err
		}
		identityRow := storage.PersonIdentity{
			ID: uuid.New(), PersonID: personID, ProjectID: key.ProjectID, ApplicationID: key.ApplicationID,
			EnvironmentID: key.EnvironmentID, AnonymousID: anonID, ValidFrom: effectiveAt, CreatedAt: now,
		}
		if err := tx.Create(&identityRow).Error; err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "duplicate") || strings.Contains(strings.ToLower(err.Error()), "unique") {
				return errIdentityConflict
			}
			return err
		}
		reqRow := storage.IdentityLinkRequest{
			ID: uuid.New(), ProjectID: key.ProjectID, ApplicationID: key.ApplicationID, EnvironmentID: key.EnvironmentID,
			RequestID: reqID, Kind: "link", SubjectRef: req.SubjectRef, AnonymousID: anonID,
			EffectiveAt: effectiveAt, CreatedAt: now,
		}
		if err := tx.Create(&reqRow).Error; err != nil {
			return err
		}
		response = gin.H{"data": gin.H{
			"person_id": personID, "subject_ref": req.SubjectRef, "anonymous_id": anonID,
			"valid_from": effectiveAt, "idempotent": false,
		}}
		return nil
	})
	if err != nil {
		switch err {
		case errIdentityConflict:
			httpapi.Error(c, http.StatusConflict, "identity_conflict", "同一安装同一时刻只能关联一个账号，请先解除旧关联")
		case errRequestConflict:
			httpapi.Error(c, http.StatusConflict, "request_conflict", "request_id 已用于不同的关联请求")
		default:
			httpapi.Error(c, http.StatusInternalServerError, "internal_error", "关联失败")
		}
		return
	}
	iam.WriteAudit(h.DB, c, &proj.ID, "identity.link", "subject_ref", req.SubjectRef, "success", map[string]any{"anonymous_id": anonID.String()})
	c.JSON(status, response)
}

type unlinkReq struct {
	SubjectRef  string     `json:"subject_ref"`
	AnonymousID string     `json:"anonymous_id"`
	RequestID   string     `json:"request_id"`
	EffectiveAt *time.Time `json:"effective_at"`
}

func (h *Handler) unlink(c *gin.Context) {
	key, proj, ok := h.trustedScope(c)
	if !ok {
		return
	}
	var req unlinkReq
	if err := httpapi.DecodeJSON(c, &req); err != nil {
		httpapi.Error(c, http.StatusUnprocessableEntity, "invalid_request", "请求体不合法")
		return
	}
	if !subjectRefPattern.MatchString(req.SubjectRef) {
		httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "subject_ref", "subject_ref 不合法")
		return
	}
	var anonID *uuid.UUID
	if req.AnonymousID != "" {
		id, err := uuid.Parse(req.AnonymousID)
		if err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "anonymous_id", "anonymous_id 必须是 UUID")
			return
		}
		anonID = &id
	}
	reqID := uuid.New()
	if req.RequestID != "" {
		parsed, err := uuid.Parse(req.RequestID)
		if err != nil {
			httpapi.ErrorField(c, http.StatusUnprocessableEntity, "invalid_field", "request_id", "request_id 必须是 UUID")
			return
		}
		reqID = parsed
	}
	effectiveAt := time.Now().UTC()
	if req.EffectiveAt != nil {
		effectiveAt = req.EffectiveAt.UTC()
	}

	var response gin.H
	status := http.StatusOK
	err := h.DB.Transaction(func(tx *gorm.DB) error {
		var existing storage.IdentityLinkRequest
		err := tx.Where("project_id = ? AND request_id = ?", key.ProjectID, reqID).First(&existing).Error
		if err == nil {
			if existing.Kind != "unlink" || existing.SubjectRef != req.SubjectRef {
				return errRequestConflict
			}
			status = http.StatusOK
			response = gin.H{"data": gin.H{"subject_ref": req.SubjectRef, "effective_at": effectiveAt, "idempotent": true}}
			return nil
		}
		if err != gorm.ErrRecordNotFound {
			return err
		}
		// 只关闭属于当前项目的开放区间；若给 anonymous_id 则只关闭该安装的关联。
		q := tx.Exec(`UPDATE person_identities pi SET valid_to = ?
			FROM persons p
			WHERE pi.person_id = p.id AND pi.project_id = ? AND pi.application_id = ? AND pi.environment_id = ?
			  AND pi.valid_to IS NULL AND p.subject_ref = ? AND pi.valid_to IS NULL
			  AND (?::uuid IS NULL OR pi.anonymous_id = ?::uuid)`,
			effectiveAt, key.ProjectID, key.ApplicationID, key.EnvironmentID, req.SubjectRef, anonID, anonID)
		if q.Error != nil {
			return q.Error
		}
		now := time.Now().UTC()
		recordAnon := uuid.Nil
		if anonID != nil {
			recordAnon = *anonID
		}
		reqRow := storage.IdentityLinkRequest{
			ID: uuid.New(), ProjectID: key.ProjectID, ApplicationID: key.ApplicationID, EnvironmentID: key.EnvironmentID,
			RequestID: reqID, Kind: "unlink", SubjectRef: req.SubjectRef, AnonymousID: recordAnon,
			EffectiveAt: effectiveAt, CreatedAt: now,
		}
		if err := tx.Create(&reqRow).Error; err != nil {
			return err
		}
		var unlinked int64
		if q.RowsAffected > 0 {
			unlinked = q.RowsAffected
		}
		response = gin.H{"data": gin.H{"subject_ref": req.SubjectRef, "effective_at": effectiveAt, "unlinked": unlinked}}
		return nil
	})
	if err != nil {
		if err == errRequestConflict {
			httpapi.Error(c, http.StatusConflict, "request_conflict", "request_id 已用于不同的关联请求")
			return
		}
		httpapi.Error(c, http.StatusInternalServerError, "internal_error", "解除关联失败")
		return
	}
	iam.WriteAudit(h.DB, c, &proj.ID, "identity.unlink", "subject_ref", req.SubjectRef, "success", nil)
	c.JSON(status, response)
}

var (
	errIdentityConflict = &identityError{"identity_conflict"}
	errRequestConflict  = &identityError{"request_conflict"}
)

type identityError struct{ code string }

func (e *identityError) Error() string { return e.code }
