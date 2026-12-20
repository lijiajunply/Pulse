package integration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"gorm.io/gorm"

	"pulse/apps/server/internal/aggregation"
	"pulse/apps/server/internal/app"
	"pulse/apps/server/internal/config"
	"pulse/apps/server/internal/privacy"
	"pulse/apps/server/internal/storage"
)

type testEnv struct {
	t    *testing.T
	srv  *httptest.Server
	db   *gorm.DB
	cfg  *config.Config
	root string
}

func setup(t *testing.T) *testEnv {
	t.Helper()
	if os.Getenv("PULSE_INTEGRATION") != "1" {
		t.Skip("set PULSE_INTEGRATION=1 and DB_* env to run Postgres integration tests")
	}
	root := findRoot(t)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Env = "development"
	cfg.Auth.DevAuth = true
	cfg.Auth.SessionSecret = "pulse-integration-test-secret-key"
	db, err := storage.NewPostgres(cfg)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err := goose.Up(sqlDB, filepath.Join(root, "apps/server/migrations")); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	srv := httptest.NewServer(app.NewRouter(cfg, db))
	t.Cleanup(srv.Close)
	return &testEnv{t: t, srv: srv, db: db, cfg: cfg, root: root}
}

func findRoot(t *testing.T) string {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "apps/server/migrations/00001_init.sql")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("repo root not found")
		}
		dir = parent
	}
}

func (e *testEnv) request(method, path string, body any, headers map[string]string) (int, map[string]any, http.Header) {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, e.srv.URL+path, reader)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var decoded map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &decoded)
	}
	return resp.StatusCode, decoded, resp.Header
}

func (e *testEnv) mustJSON(method, path string, body any, headers map[string]string, want int) map[string]any {
	e.t.Helper()
	status, payload, _ := e.request(method, path, body, headers)
	if status != want {
		e.t.Fatalf("%s %s = %d, want %d: %v", method, path, status, want, payload)
	}
	return payload
}

func dev(email string) map[string]string {
	return map[string]string{"X-Pulse-Dev-Account": email}
}

type scope struct {
	WorkspaceID string
	ProjectID   string
	EnvID       string
	AppID       string
	Key         string
	KeyID       string
}

func (e *testEnv) setupProject(email, catalog string) scope {
	e.t.Helper()
	u := uuid.NewString()[:8]
	ws := e.mustJSON(http.MethodPost, "/api/v1/workspaces", map[string]any{"name": "WS", "slug": "ws-" + u}, dev(email), http.StatusCreated)
	wsid := ws["data"].(map[string]any)["id"].(string)
	pr := e.mustJSON(http.MethodPost, "/api/v1/projects", map[string]any{
		"workspace_id": wsid, "name": "Project", "slug": "proj-" + u, "catalog_template": catalog,
	}, dev(email), http.StatusCreated)
	pid := pr["data"].(map[string]any)["id"].(string)
	envs := e.mustJSON(http.MethodGet, "/api/v1/projects/"+pid+"/environments", nil, dev(email), http.StatusOK)
	envID := ""
	for _, raw := range envs["data"].([]any) {
		env := raw.(map[string]any)
		if env["slug"] == "production" {
			envID = env["id"].(string)
		}
	}
	if envID == "" {
		e.t.Fatal("production environment missing")
	}
	appPayload := e.mustJSON(http.MethodPost, "/api/v1/projects/"+pid+"/apps", map[string]any{
		"name": "App", "slug": "app-" + u, "platform": "flutter",
	}, dev(email), http.StatusCreated)
	appID := appPayload["data"].(map[string]any)["id"].(string)
	keyPayload := e.mustJSON(http.MethodPost, "/api/v1/projects/"+pid+"/keys", map[string]any{
		"application_id": appID, "environment_id": envID, "kind": "client", "name": "client key",
	}, dev(email), http.StatusCreated)
	keyData := keyPayload["data"].(map[string]any)
	return scope{WorkspaceID: wsid, ProjectID: pid, EnvID: envID, AppID: appID,
		Key: keyData["key"].(string), KeyID: keyData["id"].(string)}
}

func readFixture(t *testing.T, root, name string, now time.Time) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "packages/fixtures/v1", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["sent_at"] = now.UTC().Format(time.RFC3339)
	if events, ok := doc["events"].([]any); ok {
		for i, rawEv := range events {
			ev := rawEv.(map[string]any)
			if _, ok := ev["event_id"]; ok {
				ev["occurred_at"] = now.Add(-10*time.Second + time.Duration(i)*time.Second).UTC().Format(time.RFC3339)
			}
		}
	}
	return doc
}

func TestP0Pipeline(t *testing.T) {
	e := setup(t)
	now := time.Now().UTC()
	email := "owner-" + uuid.NewString()[:8] + "@local.test"
	sc := e.setupProject(email, "lumaris")

	// 就绪探针
	status, ready, _ := e.request(http.MethodGet, "/readyz", nil, nil)
	if status != http.StatusOK || ready["migration_version"].(float64) < 1 {
		t.Fatalf("readyz = %d %v", status, ready)
	}

	// 合法批次、幂等重复、ID 冲突
	batch := readFixture(t, e.root, "valid_batch", now)
	keyHeader := map[string]string{"X-Pulse-Key": sc.Key}
	status, payload, _ := e.request(http.MethodPost, "/v1/batch", batch, keyHeader)
	if status != http.StatusOK {
		t.Fatalf("ingest = %d %v", status, payload)
	}
	if payload["accepted"].(float64) != 1 || payload["rejected"].(float64) != 0 {
		t.Fatalf("ingest result = %v", payload)
	}
	_, dup, _ := e.request(http.MethodPost, "/v1/batch", batch, keyHeader)
	if dup["duplicated"].(float64) != 1 || dup["accepted"].(float64) != 0 {
		t.Fatalf("duplicate result = %v", dup)
	}
	batch["events"].([]any)[0].(map[string]any)["properties"].(map[string]any)["duration_ms"] = 999
	_, conflict, _ := e.request(http.MethodPost, "/v1/batch", batch, keyHeader)
	res0 := conflict["results"].([]any)[0].(map[string]any)
	if conflict["rejected"].(float64) != 1 || res0["reason"] != "id_conflict" {
		t.Fatalf("conflict result = %v", conflict)
	}

	// 混合批次逐条回执（同项目不同事件 ID，时间调整后仍在窗口内）
	mixed := readFixture(t, e.root, "mixed_batch", now)
	// 调整事件 ID 避免与后续测试共享；混合夹具本身不重复
	status, mixedRes, _ := e.request(http.MethodPost, "/v1/batch", mixed, keyHeader)
	if status != http.StatusOK {
		t.Fatalf("mixed = %d %v", status, mixedRes)
	}
	if mixedRes["accepted"].(float64) != 1 || mixedRes["rejected"].(float64) != 5 {
		t.Fatalf("mixed counts = %v", mixedRes)
	}

	// 配置草稿并发控制、发布、ETag 304
	cfgPath := fmt.Sprintf("/api/v1/projects/%s/config?application_id=%s&environment_id=%s", sc.ProjectID, sc.AppID, sc.EnvID)
	getCfg := e.mustJSON(http.MethodGet, cfgPath, nil, dev(email), http.StatusOK)
	etag0 := getCfg["data"].(map[string]any)["etag"].(string)
	snap := getCfg["data"].(map[string]any)["snapshot"].(map[string]any)
	snap["events"].(map[string]any)["schedule_refresh_completed"] = map[string]any{"enabled": true, "sample_rate": 1}
	put := e.mustJSON(http.MethodPut, cfgPath, map[string]any{"snapshot": snap}, merge(dev(email), "If-Match", etag0), http.StatusOK)
	if put["data"].(map[string]any)["revision"].(float64) != 1 {
		t.Fatalf("draft revision = %v", put)
	}
	_, stale, _ := e.request(http.MethodPut, cfgPath, map[string]any{"snapshot": snap}, merge(dev(email), "If-Match", etag0))
	if _, ok := stale["code"]; !ok {
		t.Fatalf("stale draft accepted?")
	}
	pub := e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/config/publish",
		map[string]any{"application_id": sc.AppID, "environment_id": sc.EnvID}, dev(email), http.StatusCreated)
	if pub["data"].(map[string]any)["revision"].(float64) != 1 {
		t.Fatalf("publish revision = %v", pub)
	}
	_, liveCfg, cfgHeaders := e.request(http.MethodGet, "/v1/config", nil, keyHeader)
	if liveCfg["revision"].(float64) != 1 {
		t.Fatalf("config revision = %v", liveCfg)
	}
	etag := cfgHeaders.Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag")
	}
	status, _, _ = e.request(http.MethodGet, "/v1/config", nil, merge(keyHeader, "If-None-Match", etag))
	if status != http.StatusNotModified {
		t.Fatalf("If-None-Match status = %d", status)
	}

	// 跨项目隔离与权限矩阵
	otherEmail := "other-" + uuid.NewString()[:8] + "@local.test"
	other := e.setupProject(otherEmail, "lumaris")
	status, _, _ = e.request(http.MethodGet, "/api/v1/projects/"+other.ProjectID+"/overview", nil, dev(email))
	if status != http.StatusNotFound {
		t.Fatalf("cross project overview = %d, want 404", status)
	}
	e.mustJSON(http.MethodPost, "/api/v1/projects/"+other.ProjectID+"/members",
		map[string]any{"email": email, "role": "analyst"}, dev(otherEmail), http.StatusCreated)
	e.mustJSON(http.MethodGet, "/api/v1/projects/"+other.ProjectID+"/overview", nil, dev(email), http.StatusOK)
	livePath := fmt.Sprintf("/api/v1/projects/%s/events/live?environment_id=%s", other.ProjectID, other.EnvID)
	e.mustJSON(http.MethodGet, livePath, nil, dev(email), http.StatusForbidden)
	e.mustJSON(http.MethodPut, fmt.Sprintf("/api/v1/projects/%s/config?application_id=%s&environment_id=%s", other.ProjectID, other.AppID, other.EnvID),
		map[string]any{"snapshot": snap}, dev(email), http.StatusForbidden)

	// 安装登记、删除证明、幂等回执与主体清理
	anon := uuid.NewString()
	token := "delete-token-" + uuid.NewString()
	enroll := map[string]any{"anonymous_id": anon, "delete_token": token}
	e.mustJSON(http.MethodPost, "/v1/privacy/enroll", enroll, keyHeader, http.StatusCreated)
	e.mustJSON(http.MethodPost, "/v1/privacy/enroll", enroll, keyHeader, http.StatusOK)
	e.mustJSON(http.MethodPost, "/v1/privacy/enroll", map[string]any{"anonymous_id": anon, "delete_token": "other-token-123456"}, keyHeader, http.StatusConflict)
	anonEvent := readFixture(t, e.root, "valid_batch", now)
	anonEvent["events"].([]any)[0].(map[string]any)["anonymous_id"] = anon
	anonEvent["events"].([]any)[0].(map[string]any)["event_id"] = uuid.NewString()
	e.mustJSON(http.MethodPost, "/v1/batch", anonEvent, keyHeader, http.StatusOK)
	// 错误证明不得删除
	e.mustJSON(http.MethodPost, "/v1/privacy/delete", map[string]any{"anonymous_id": anon, "delete_token": "wrong-token-123456"}, keyHeader, http.StatusForbidden)
	startResp := e.mustJSON(http.MethodPost, "/v1/privacy/delete", enroll, keyHeader, http.StatusAccepted)
	receipt := startResp["receipt"].(string)
	againResp := e.mustJSON(http.MethodPost, "/v1/privacy/delete", enroll, keyHeader, http.StatusAccepted)
	if againResp["receipt"] != receipt {
		t.Fatalf("receipt not idempotent: %v vs %s", againResp["receipt"], receipt)
	}
	statusPayload := e.mustJSON(http.MethodGet, "/v1/privacy/status", nil, map[string]string{"X-Pulse-Receipt": receipt}, http.StatusOK)
	if statusPayload["stage"] != "verified" {
		t.Fatalf("initial deletion stage = %v", statusPayload)
	}
	for i := 0; i < 6; i++ {
		if _, err := privacy.ProcessDeletions(e.db); err != nil {
			t.Fatal(err)
		}
	}
	donePayload := e.mustJSON(http.MethodGet, "/v1/privacy/status", nil, map[string]string{"X-Pulse-Receipt": receipt}, http.StatusOK)
	if donePayload["stage"] != "completed" || donePayload["completed_at"] == nil {
		t.Fatalf("deletion not completed: %v", donePayload)
	}
	var remaining int64
	e.db.Raw(`SELECT COUNT(*) FROM events WHERE project_id = ? AND anonymous_id = ?`, sc.ProjectID, anon).Scan(&remaining)
	if remaining != 0 {
		t.Fatalf("deleted subject still has %d events", remaining)
	}
	// 删除后的队列重放不得复活
	replayed := readFixture(t, e.root, "valid_batch", now)
	replayed["events"].([]any)[0].(map[string]any)["anonymous_id"] = anon
	replayed["events"].([]any)[0].(map[string]any)["event_id"] = uuid.NewString()
	_, replayRes, _ := e.request(http.MethodPost, "/v1/batch", replayed, keyHeader)
	if replayRes["results"].([]any)[0].(map[string]any)["reason"] != "deleted_subject" {
		t.Fatalf("deleted subject replay = %v", replayRes)
	}

	// Worker 聚合：可重跑且不累加
	processed := 0
	for i := 0; i < 5; i++ {
		n, err := aggregation.ProcessDirtyWindows(e.db, time.Now().UTC(), 20)
		if err != nil {
			t.Fatal(err)
		}
		processed += n
		if n == 0 {
			break
		}
	}
	var activeCount int64
	e.db.Raw(`SELECT COUNT(*) FROM daily_active WHERE project_id = ?`, sc.ProjectID).Scan(&activeCount)
	if activeCount == 0 {
		t.Fatalf("daily_active empty after aggregation (processed=%d)", processed)
	}
	// 再跑一次结果不累加
	if _, err := aggregation.ProcessDirtyWindows(e.db, time.Now().UTC(), 20); err != nil {
		t.Fatal(err)
	}
	var activeCount2 int64
	e.db.Raw(`SELECT COUNT(*) FROM daily_active WHERE project_id = ?`, sc.ProjectID).Scan(&activeCount2)
	if activeCount2 != activeCount {
		t.Fatalf("aggregation rerun changed counts: %d -> %d", activeCount, activeCount2)
	}

	// 吊销 Key 后拒绝采集
	e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/keys/"+sc.KeyID+"/revoke", nil, dev(email), http.StatusOK)
	status, _, _ = e.request(http.MethodPost, "/v1/batch", batch, keyHeader)
	if status != http.StatusUnauthorized {
		t.Fatalf("revoked key ingest status = %d", status)
	}

	// 审计日志存在成功记录
	audit := e.mustJSON(http.MethodGet, "/api/v1/projects/"+sc.ProjectID+"/audit-logs", nil, dev(email), http.StatusOK)
	if len(audit["data"].([]any)) == 0 {
		t.Fatal("expected audit logs")
	}
}

func merge(base map[string]string, k, v string) map[string]string {
	out := map[string]string{}
	for key, val := range base {
		out[key] = val
	}
	out[k] = v
	return out
}

// 保证 sql 包引用使用（用于可选的事务隔离检查）。
var _ = sql.ErrNoRows
var _ = strings.TrimSpace
