package app

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"pulse/apps/server/internal/alerts"
	"pulse/apps/server/internal/analytics"
	"pulse/apps/server/internal/config"
	"pulse/apps/server/internal/httpapi"
	"pulse/apps/server/internal/iam"
	"pulse/apps/server/internal/identity"
	"pulse/apps/server/internal/ingest"
	"pulse/apps/server/internal/privacy"
	"pulse/apps/server/internal/project"
	"pulse/apps/server/internal/registry"
)

const RequiredMigrationVersion = 3

// NewRouter 组装全部 HTTP 路由与中间件。管理与采集 CORS 策略分离。
func NewRouter(cfg *config.Config, db *gorm.DB) *gin.Engine {
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery(), httpapi.RequestID(), corsMiddleware(cfg))
	auth := &iam.Auth{DB: db, Cfg: cfg}
	r.Use(auth.Authenticate())

	r.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	r.GET("/readyz", func(c *gin.Context) {
		sqlDB, err := db.DB()
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready", "db": "unavailable"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if err := sqlDB.PingContext(ctx); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready", "db": "unavailable"})
			return
		}
		var version int64
		if err := db.WithContext(ctx).Raw(`SELECT COALESCE(MAX(version_id),0) FROM goose_db_version WHERE is_applied = true`).Scan(&version).Error; err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready", "db": "ok", "migration": "unavailable"})
			return
		}
		if version < RequiredMigrationVersion {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready", "db": "ok", "migration": "pending"})
			return
		}
		if privacy.RecoveryPending(db) {
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"status": "not_ready", "db": "ok", "migration_version": version, "recovery": "pending",
			})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready", "env": cfg.Env, "migration_version": version})
	})

	requireAuth := iam.RequireAuth()
	requireCSRF := auth.RequireCSRF()

	project.New(db).Register(r, auth, requireAuth, requireCSRF)
	reg := registry.NewHandler(db)
	reg.RegisterManagement(r, requireAuth, requireCSRF)
	reg.RegisterPublic(r)
	priv := privacy.NewHandler(db, cfg)
	priv.RegisterPublic(r)
	priv.RegisterManagement(r, requireAuth, requireCSRF)
	identity.NewHandler(db).RegisterPublic(r)
	ingest.NewHandler(db, cfg).RegisterPublic(r)
	analytics.NewHandler(db).RegisterManagement(r, requireAuth, requireCSRF)
	alerts.NewHandler(db).RegisterManagement(r, requireAuth, requireCSRF)

	r.NoRoute(func(c *gin.Context) {
		httpapi.Error(c, http.StatusNotFound, "not_found", "未找到")
	})
	return r
}

// corsMiddleware 分离管理 API 与采集 API 的 CORS 策略：
// 管理端允许凭据与 CSRF 头；采集端不携带 Cookie，允许采集专用请求头。
func corsMiddleware(cfg *config.Config) gin.HandlerFunc {
	allowed := map[string]bool{}
	for _, o := range cfg.CORSAllowOrigins {
		allowed[o] = true
	}
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		isIngest := strings.HasPrefix(c.Request.URL.Path, "/v1/")
		if origin != "" && allowed[origin] {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Vary", "Origin")
			if isIngest {
				c.Header("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
				c.Header("Access-Control-Allow-Headers", "Content-Type, Content-Encoding, X-Pulse-Key, X-Pulse-Receipt, If-None-Match, X-Request-Id")
				c.Header("Access-Control-Max-Age", "600")
			} else {
				c.Header("Access-Control-Allow-Credentials", "true")
				c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
				c.Header("Access-Control-Allow-Headers", "Content-Type, Accept, Authorization, X-CSRF-Token, X-Request-Id, If-Match, X-Pulse-Dev-Account")
				c.Header("Access-Control-Max-Age", "600")
			}
		}
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}
