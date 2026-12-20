package integration

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func (e *testEnv) rawRequest(method, path string, body []byte, headers map[string]string) (int, map[string]any, http.Header) {
	e.t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, bytes.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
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
	_ = json.Unmarshal(raw, &decoded)
	return resp.StatusCode, decoded, resp.Header
}

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestIngestProtocolBoundaries(t *testing.T) {
	e := setup(t)
	now := time.Now().UTC()
	email := "proto-" + uuid.NewString()[:8] + "@local.test"
	sc := e.setupProject(email, "lumaris")
	keyHeader := map[string]string{"X-Pulse-Key": sc.Key, "Content-Type": "application/json"}

	// /v1/capture 仅允许 1 条
	single := readFixture(t, e.root, "valid_batch", now)
	single["events"].([]any)[0].(map[string]any)["event_id"] = uuid.NewString()
	status, res, _ := e.request(http.MethodPost, "/v1/capture", single, keyHeader)
	if status != http.StatusOK || res["accepted"].(float64) != 1 {
		t.Fatalf("capture single = %d %v", status, res)
	}
	two := readFixture(t, e.root, "valid_batch", now)
	ev0 := two["events"].([]any)[0].(map[string]any)
	ev0["event_id"] = uuid.NewString()
	ev1 := copyMap(ev0)
	ev1["event_id"] = uuid.NewString()
	ev1["sequence"] = 2
	ev1["occurred_at"] = now.Add(-9*time.Second).UTC().Format(time.RFC3339)
	two["events"] = []any{ev0, ev1}
	status, res, _ = e.request(http.MethodPost, "/v1/capture", two, keyHeader)
	if status != http.StatusUnprocessableEntity || res["code"] != "capture_requires_single_event" {
		t.Fatalf("capture multi = %d %v", status, res)
	}

	// gzip 批次正常解压处理
	gzBatch := readFixture(t, e.root, "valid_batch", now)
	gzBatch["events"].([]any)[0].(map[string]any)["event_id"] = uuid.NewString()
	raw, _ := json.Marshal(gzBatch)
	status, res, _ = e.rawRequest(http.MethodPost, "/v1/batch", gzipBytes(t, raw), map[string]string{
		"X-Pulse-Key": sc.Key, "Content-Type": "application/json", "Content-Encoding": "gzip",
	})
	if status != http.StatusOK || res["accepted"].(float64) != 1 {
		t.Fatalf("gzip batch = %d %v", status, res)
	}

	// 解压体超过 512 KiB 流式拒绝
	huge := `{"padding":"` + strings.Repeat("a", 600*1024) + `"}`
	status, res, _ = e.rawRequest(http.MethodPost, "/v1/batch", gzipBytes(t, []byte(huge)), map[string]string{
		"X-Pulse-Key": sc.Key, "Content-Type": "application/json", "Content-Encoding": "gzip",
	})
	if status != http.StatusRequestEntityTooLarge || res["code"] != "payload_too_large" {
		t.Fatalf("gzip bomb = %d %v", status, res)
	}
	// 传输体超过 512 KiB
	status, res, _ = e.rawRequest(http.MethodPost, "/v1/batch", []byte(huge), map[string]string{
		"X-Pulse-Key": sc.Key, "Content-Type": "application/json",
	})
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize body = %d %v", status, res)
	}

	// 媒体类型、编码与损坏 gzip
	status, _, _ = e.rawRequest(http.MethodPost, "/v1/batch", []byte(`{}`), map[string]string{
		"X-Pulse-Key": sc.Key, "Content-Type": "text/plain",
	})
	if status != http.StatusUnsupportedMediaType {
		t.Fatalf("wrong content type = %d", status)
	}
	status, _, _ = e.rawRequest(http.MethodPost, "/v1/batch", []byte(`{}`), map[string]string{
		"X-Pulse-Key": sc.Key, "Content-Type": "application/json", "Content-Encoding": "br",
	})
	if status != http.StatusUnsupportedMediaType {
		t.Fatalf("wrong encoding = %d", status)
	}
	status, res, _ = e.rawRequest(http.MethodPost, "/v1/batch", []byte("not-gzip"), map[string]string{
		"X-Pulse-Key": sc.Key, "Content-Type": "application/json", "Content-Encoding": "gzip",
	})
	if status != http.StatusBadRequest || res["code"] != "invalid_encoding" {
		t.Fatalf("bad gzip = %d %v", status, res)
	}

	// 来源隔离：服务端 Key 不能复用客户端上下文，客户端 Key 不能发送服务端事件
	serverPayload := e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/keys", map[string]any{
		"application_id": sc.AppID, "environment_id": sc.EnvID, "kind": "server", "name": "server key",
	}, dev(email), http.StatusCreated)
	serverKey := serverPayload["data"].(map[string]any)["key"].(string)
	clientBatch := readFixture(t, e.root, "valid_batch", now)
	clientBatch["events"].([]any)[0].(map[string]any)["event_id"] = uuid.NewString()
	status, res, _ = e.request(http.MethodPost, "/v1/batch", clientBatch, map[string]string{"X-Pulse-Key": serverKey})
	if status != http.StatusUnprocessableEntity || res["field"] != "context.device" {
		t.Fatalf("server key with client context = %d %v", status, res)
	}
	serverFixture := readFixture(t, e.root, "server_event", now)
	status, res, _ = e.request(http.MethodPost, "/v1/batch", serverFixture, map[string]string{"X-Pulse-Key": sc.Key})
	if status != http.StatusUnprocessableEntity || res["field"] != "context.device" {
		t.Fatalf("client key with server context = %d %v", status, res)
	}
	// server key 读取配置被拒绝
	status, _, _ = e.request(http.MethodGet, "/v1/config", nil, map[string]string{"X-Pulse-Key": serverKey})
	if status != http.StatusUnauthorized {
		t.Fatalf("server key config = %d", status)
	}
}

func copyMap(src map[string]any) map[string]any {
	raw, _ := json.Marshal(src)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func TestPublishedConfigDisablesLateEvents(t *testing.T) {
	e := setup(t)
	now := time.Now().UTC()
	email := "cfg-enforce-" + uuid.NewString()[:8] + "@local.test"
	sc := e.setupProject(email, "lumaris")
	keyHeader := map[string]string{"X-Pulse-Key": sc.Key, "Content-Type": "application/json"}

	// 通过草稿接口（JSON body 携带 scope）保存并发布配置，仅开启 app_startup_completed。
	snapshot := map[string]any{
		"enabled": true, "ttl_seconds": 3600, "flush_interval_seconds": 30, "batch_size": 20,
		"events": map[string]any{
			"app_startup_completed": map[string]any{"enabled": true, "sample_rate": 1},
		},
	}
	status, putRes, _ := e.request(http.MethodPut, "/api/v1/projects/"+sc.ProjectID+"/config",
		map[string]any{
			"application_id": sc.AppID, "environment_id": sc.EnvID, "snapshot": snapshot,
		}, merge(dev(email), "If-Match", `"draft-0"`))
	if status != http.StatusOK {
		t.Fatalf("put draft by body = %d %v", status, putRes)
	}
	e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/config/publish",
		map[string]any{"application_id": sc.AppID, "environment_id": sc.EnvID}, dev(email), http.StatusCreated)

	// 已启用事件允许
	enabled := readFixture(t, e.root, "valid_batch", now)
	enabled["events"].([]any)[0].(map[string]any)["event"] = "app_startup_completed"
	enabled["events"].([]any)[0].(map[string]any)["type"] = "performance"
	enabled["events"].([]any)[0].(map[string]any)["properties"] = map[string]any{"duration_ms": 100}
	enabled["events"].([]any)[0].(map[string]any)["event_id"] = uuid.NewString()
	status, res, _ := e.request(http.MethodPost, "/v1/batch", enabled, keyHeader)
	if status != http.StatusOK || res["accepted"].(float64) != 1 {
		t.Fatalf("enabled event = %d %v", status, res)
	}
	// 未列入配置的事件立即按 disabled 拒绝迟到事件
	disabled := readFixture(t, e.root, "valid_batch", now)
	disabled["events"].([]any)[0].(map[string]any)["event_id"] = uuid.NewString()
	status, res, _ = e.request(http.MethodPost, "/v1/batch", disabled, keyHeader)
	if status != http.StatusOK || res["rejected"].(float64) != 1 {
		t.Fatalf("disabled event = %d %v", status, res)
	}
	r0 := res["results"].([]any)[0].(map[string]any)
	if r0["reason"] != "disabled" {
		t.Fatalf("expected disabled reason, got %v", r0)
	}
}
