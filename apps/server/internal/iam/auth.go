package iam

import (
	"crypto/hmac"
	"crypto/rand"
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

	"pulse/apps/server/internal/config"
	"pulse/apps/server/internal/httpapi"
	"pulse/apps/server/internal/storage"
)

const (
	sessionCookie = "pulse_admin"
	csrfCookie    = "pulse_csrf"
	sessionTTL    = 12 * time.Hour
)

type Auth struct {
	DB  *gorm.DB
	Cfg *config.Config
}

type sessionPayload struct {
	Sub  string `json:"sub"`
	Exp  int64  `json:"exp"`
	CSRF string `json:"csrf"`
}

var (
	ErrUnauthorized = errors.New("unauthorized")
	ErrCSRF         = errors.New("csrf")
)

func (a *Auth) sign(payload []byte) string {
	mac := hmac.New(sha256.New, []byte(a.Cfg.Auth.SessionSecret))
	mac.Write(payload)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (a *Auth) NewSessionToken(accountID uuid.UUID) (token, csrf string, err error) {
	var b [16]byte
	if _, err = rand.Read(b[:]); err != nil {
		return "", "", err
	}
	csrf = hex.EncodeToString(b[:])
	payload, err := json.Marshal(sessionPayload{Sub: accountID.String(), Exp: time.Now().Add(sessionTTL).Unix(), CSRF: csrf})
	if err != nil {
		return "", "", err
	}
	enc := base64.RawURLEncoding.EncodeToString(payload)
	return enc + "." + a.sign(payload), csrf, nil
}

func (a *Auth) parseSession(token string) (*sessionPayload, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return nil, ErrUnauthorized
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrUnauthorized
	}
	expected := a.sign(payload)
	if !hmac.Equal([]byte(expected), []byte(parts[1])) {
		return nil, ErrUnauthorized
	}
	var p sessionPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return nil, ErrUnauthorized
	}
	if p.Exp < time.Now().Unix() || p.Sub == "" {
		return nil, ErrUnauthorized
	}
	return &p, nil
}

// SetSessionCookies 写入 HttpOnly 会话 Cookie 与可读 CSRF Cookie。
func (a *Auth) SetSessionCookies(c *gin.Context, accountID uuid.UUID) (csrf string, err error) {
	token, csrf, err := a.NewSessionToken(accountID)
	if err != nil {
		return "", err
	}
	secure := a.Cfg.Env == "production"
	http.SetCookie(c.Writer, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", HttpOnly: true, Secure: secure,
		SameSite: http.SameSiteLaxMode, MaxAge: int(sessionTTL.Seconds()),
	})
	http.SetCookie(c.Writer, &http.Cookie{
		Name: csrfCookie, Value: csrf, Path: "/", HttpOnly: false, Secure: secure,
		SameSite: http.SameSiteLaxMode, MaxAge: int(sessionTTL.Seconds()),
	})
	return csrf, nil
}

func (a *Auth) ClearSessionCookies(c *gin.Context) {
	secure := a.Cfg.Env == "production"
	for _, name := range []string{sessionCookie, csrfCookie} {
		http.SetCookie(c.Writer, &http.Cookie{
			Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: name == sessionCookie,
			Secure: secure, SameSite: http.SameSiteLaxMode,
		})
	}
}

// Authenticate 解析管理会话；仅在显式开发环境允许 X-Pulse-Dev-Account 替代身份。
func (a *Auth) Authenticate() gin.HandlerFunc {
	return func(c *gin.Context) {
		if cookie, err := c.Cookie(sessionCookie); err == nil && cookie != "" {
			if p, err := a.parseSession(cookie); err == nil {
				if actor, err := a.loadActor(p.Sub, p.CSRF, true); err == nil {
					SetActor(c, actor)
					c.Next()
					return
				}
			}
		}
		if a.Cfg.Auth.DevAuth {
			email := strings.TrimSpace(c.GetHeader("X-Pulse-Dev-Account"))
			if email != "" {
				account, err := a.EnsureAccount(email, "")
				if err == nil {
					SetActor(c, Actor{AccountID: account.ID.String(), Email: account.Email, DisplayName: account.DisplayName})
				}
			}
		}
		c.Next()
	}
}

func (a *Auth) loadActor(accountID, csrf string, viaCookie bool) (Actor, error) {
	id, err := uuid.Parse(accountID)
	if err != nil {
		return Actor{}, ErrUnauthorized
	}
	var acc storage.Account
	if err := a.DB.Where("id = ?", id).First(&acc).Error; err != nil {
		return Actor{}, ErrUnauthorized
	}
	return Actor{AccountID: acc.ID.String(), Email: acc.Email, DisplayName: acc.DisplayName, ViaCookie: viaCookie, CSRFToken: csrf}, nil
}

// RequireAuth 拒绝未认证请求。
func RequireAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, ok := ActorFrom(c); !ok {
			httpapi.Error(c, http.StatusUnauthorized, "unauthorized", "需要登录")
			return
		}
		c.Next()
	}
}

// RequireCSRF 对 Cookie 会话的写请求执行双提交校验，并校验来源白名单。
func (a *Auth) RequireCSRF() gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := ActorFrom(c)
		if !ok {
			httpapi.Error(c, http.StatusUnauthorized, "unauthorized", "需要登录")
			return
		}
		method := c.Request.Method
		if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
			c.Next()
			return
		}
		if actor.ViaCookie {
			header := c.GetHeader("X-CSRF-Token")
			cookie, _ := c.Cookie(csrfCookie)
			if actor.CSRFToken == "" || header == "" || !hmac.Equal([]byte(header), []byte(actor.CSRFToken)) || !hmac.Equal([]byte(cookie), []byte(actor.CSRFToken)) {
				httpapi.Error(c, http.StatusForbidden, "csrf_failed", "CSRF 校验失败")
				return
			}
			if origin := c.GetHeader("Origin"); origin != "" && !a.originAllowed(origin) {
				httpapi.Error(c, http.StatusForbidden, "origin_denied", "请求来源不允许")
				return
			}
		}
		c.Next()
	}
}

func (a *Auth) originAllowed(origin string) bool {
	for _, o := range a.Cfg.CORSAllowOrigins {
		if o == origin {
			return true
		}
	}
	return false
}

// EnsureAccount 按邮箱查找或创建账号；输出不记录凭据。
func (a *Auth) EnsureAccount(email, displayName string) (*storage.Account, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || len(email) > 254 || !strings.Contains(email, "@") {
		return nil, errors.New("invalid email")
	}
	var acc storage.Account
	err := a.DB.Where("email = ?", email).First(&acc).Error
	if err == nil {
		return &acc, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if displayName == "" {
		displayName = strings.Split(email, "@")[0]
	}
	acc = storage.Account{ID: uuid.New(), Email: email, DisplayName: displayName, CreatedAt: time.Now().UTC()}
	if err := a.DB.Create(&acc).Error; err != nil {
		return nil, err
	}
	return &acc, nil
}
