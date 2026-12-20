package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"pulse/apps/server/internal/analytics"
	"pulse/apps/server/internal/outbox"
)

func createKey(e *testEnv, email, projectID, appID, envID, kind string) (string, string) {
	e.t.Helper()
	payload := e.mustJSON(http.MethodPost, "/api/v1/projects/"+projectID+"/keys", map[string]any{
		"application_id": appID, "environment_id": envID, "kind": kind, "name": kind + " key",
	}, dev(email), http.StatusCreated)
	data := payload["data"].(map[string]any)
	return data["key"].(string), data["id"].(string)
}

func enrollInstall(e *testEnv, clientKey string, anon uuid.UUID, token string) {
	e.t.Helper()
	e.mustJSON(http.MethodPost, "/v1/privacy/enroll", map[string]any{
		"anonymous_id": anon.String(), "delete_token": token,
	}, map[string]string{"X-Pulse-Key": clientKey, "Content-Type": "application/json"}, http.StatusCreated)
}

func syntheticEvent(eventName, eventType string, anon, session uuid.UUID, seq int, occurred time.Time, props map[string]any) map[string]any {
	return map[string]any{
		"event_id": uuid.NewString(), "event_version": 1,
		"anonymous_id": anon.String(), "session_id": session.String(), "sequence": seq,
		"event": eventName, "type": eventType,
		"occurred_at": occurred.UTC().Format(time.RFC3339Nano),
		"properties":  props,
	}
}

func clientContext(now time.Time) map[string]any {
	return map[string]any{
		"sdk":  map[string]any{"name": "pulse_flutter", "version": "1.0.0"},
		"app":  map[string]any{"version": "1.5.0", "build": "128"},
		"device": map[string]any{"platform": "ios", "os_version": "26", "device_type": "phone", "locale": "zh_CN"},
		"config_version": 12,
	}
}

func (e *testEnv) ingestEvents(clientKey string, now time.Time, events ...map[string]any) map[string]any {
	e.t.Helper()
	batch := map[string]any{
		"schema_version": 1, "batch_id": uuid.NewString(),
		"sent_at": now.UTC().Format(time.RFC3339), "context": clientContext(now),
		"events": events,
	}
	status, res, _ := e.request(http.MethodPost, "/v1/batch", batch, map[string]string{
		"X-Pulse-Key": clientKey, "Content-Type": "application/json",
	})
	if status != http.StatusOK {
		e.t.Fatalf("ingest failed: %d %v", status, res)
	}
	return res
}

func TestIdentityLinkAndTrustedFacts(t *testing.T) {
	e := setup(t)
	now := time.Now().UTC()
	email := "ident-" + uuid.NewString()[:8] + "@local.test"
	sc := e.setupProject(email, "lumaris")
	// 使用光序项目启用 identity_mode 验证关联 API（正式项目由 MarketOurs 显式启用）。
	e.mustJSON(http.MethodPatch, "/api/v1/projects/"+sc.ProjectID, map[string]any{"identity_mode": "verified"}, dev(email), http.StatusOK)
	serverKey, _ := createKey(e, email, sc.ProjectID, sc.AppID, sc.EnvID, "server")
	anon := uuid.New()
	token := "delete-token-" + uuid.NewString()
	enrollInstall(e, sc.Key, anon, token)
	subject := "subj_verified_" + uuid.NewString()[:8]
	reqID := uuid.NewString()
	linkBody := map[string]any{
		"subject_ref": subject, "anonymous_id": anon.String(), "install_token": token, "request_id": reqID,
	}
	linkKey := map[string]string{"X-Pulse-Key": serverKey, "Content-Type": "application/json"}
	status, res, _ := e.request(http.MethodPost, "/v1/identities/link", linkBody, linkKey)
	if status != http.StatusCreated {
		t.Fatalf("link = %d %v", status, res)
	}
	// 重复同一 request_id 幂等
	status, again, _ := e.request(http.MethodPost, "/v1/identities/link", linkBody, linkKey)
	if status != http.StatusOK || again["data"].(map[string]any)["idempotent"] != true {
		t.Fatalf("idempotent link = %d %v", status, again)
	}
	// 同一安装另一账号冲突
	conflictBody := map[string]any{
		"subject_ref": "subj_other_account_1", "anonymous_id": anon.String(), "install_token": token,
	}
	status, res, _ = e.request(http.MethodPost, "/v1/identities/link", conflictBody, linkKey)
	if status != http.StatusConflict || res["code"] != "identity_conflict" {
		t.Fatalf("identity conflict = %d %v", status, res)
	}
	// 错误安装证明
	status, _, _ = e.request(http.MethodPost, "/v1/identities/link", map[string]any{
		"subject_ref": subject, "anonymous_id": anon.String(), "install_token": "wrong-token-123456",
	}, linkKey)
	if status != http.StatusForbidden {
		t.Fatalf("bad proof = %d", status)
	}
	// 客户端 Key 不能用于可信关联
	status, _, _ = e.request(http.MethodPost, "/v1/identities/link", linkBody, map[string]string{
		"X-Pulse-Key": sc.Key, "Content-Type": "application/json",
	})
	if status != http.StatusUnauthorized {
		t.Fatalf("client key link = %d", status)
	}
	// 解除关联后可为该安装关联新账号
	status, res, _ = e.request(http.MethodPost, "/v1/identities/unlink", map[string]any{
		"subject_ref": subject, "anonymous_id": anon.String(),
	}, linkKey)
	if status != http.StatusOK || res["data"].(map[string]any)["unlinked"].(float64) != 1 {
		t.Fatalf("unlink = %d %v", status, res)
	}
	status, res, _ = e.request(http.MethodPost, "/v1/identities/link", map[string]any{
		"subject_ref": "subj_new_account_002", "anonymous_id": anon.String(), "install_token": token,
	}, linkKey)
	if status != http.StatusCreated {
		t.Fatalf("relink = %d %v", status, res)
	}
	// 关联后事件在概览 identitiy 指标中按已识别主体计数（与实例口径分列）
	linkedEvent := syntheticEvent("app_startup_completed", "performance", anon, uuid.New(), 0, now.Add(-10*time.Second), map[string]any{"duration_ms": 100})
	linkRes := e.ingestEvents(sc.Key, now, linkedEvent)
	if linkRes["accepted"].(float64) != 1 {
		t.Fatalf("linked event ingest = %v", linkRes)
	}
	overviewPath := fmt.Sprintf("/api/v1/projects/%s/overview?environment_id=%s&application_id=%s", sc.ProjectID, sc.EnvID, sc.AppID)
	ov := e.mustJSON(http.MethodGet, overviewPath, nil, dev(email), http.StatusOK)
	identityData := ov["data"].(map[string]any)["identity"].(map[string]any)
	if identityData["identified_users"].(float64) < 1 || identityData["linked_installations"].(float64) < 1 {
		t.Fatalf("identity metrics = %v", identityData)
	}

	// 自报账号 ID 被拒绝
	selfReport := syntheticEvent("app_startup_completed", "performance", uuid.New(), uuid.New(), 0, now.Add(-10*time.Second), map[string]any{"duration_ms": 100})
	selfReport["account_id"] = "user-123"
	batch := map[string]any{
		"schema_version": 1, "batch_id": uuid.NewString(), "sent_at": now.Format(time.RFC3339),
		"context": clientContext(now), "events": []any{selfReport},
	}
	_, selfRes := e.ingestEventsExpectReject(t, sc.Key, batch)
	if selfRes["results"].([]any)[0].(map[string]any)["reason"] != "forbidden_field" {
		t.Fatalf("self-reported account not rejected: %v", selfRes)
	}

	// 跨项目隔离：另一个项目的服务端 Key 无法关联本项目安装
	otherEmail := "ident-other-" + uuid.NewString()[:8] + "@local.test"
	other := e.setupProject(otherEmail, "marketours")
	_ = e.mustJSON(http.MethodPatch, "/api/v1/projects/"+other.ProjectID, map[string]any{"identity_mode": "verified"}, dev(otherEmail), http.StatusOK)
	otherServer, _ := createKey(e, otherEmail, other.ProjectID, other.AppID, other.EnvID, "server")
	status, _, _ = e.request(http.MethodPost, "/v1/identities/link", map[string]any{
		"subject_ref": "subj_cross_project", "anonymous_id": anon.String(), "install_token": token,
	}, map[string]string{"X-Pulse-Key": otherServer, "Content-Type": "application/json"})
	if status != http.StatusForbidden {
		t.Fatalf("cross-project link = %d", status)
	}

	// 可信事实：post_created 按 operation_id 业务唯一、event_id 重试去重
	mEmail := "factowner-" + uuid.NewString()[:8] + "@local.test"
	m := e.setupProject(mEmail, "marketours")
	mServer, _ := createKey(e, mEmail, m.ProjectID, m.AppID, m.EnvID, "server")
	serverCtx := map[string]any{
		"sdk": map[string]any{"name": "pulse_http", "version": "1.0.0"},
		"app": map[string]any{"version": "2.0.0", "build": "200"},
	}
	opID := uuid.NewString()
	evID := uuid.NewString()
	factEvent := map[string]any{
		"event_id": evID, "event_version": 1, "subject_ref": "subj_trusted_0001",
		"event": "post_created", "type": "track", "occurred_at": now.Add(-5 * time.Second).Format(time.RFC3339),
		"properties": map[string]any{"operation_id": opID},
	}
	factBatch := map[string]any{
		"schema_version": 1, "batch_id": uuid.NewString(), "sent_at": now.Format(time.RFC3339),
		"context": serverCtx, "events": []any{factEvent},
	}
	status, firstFact, _ := e.request(http.MethodPost, "/v1/batch", factBatch, map[string]string{
		"X-Pulse-Key": mServer, "Content-Type": "application/json",
	})
	if status != http.StatusOK || firstFact["accepted"].(float64) != 1 {
		t.Fatalf("trusted fact ingest = %d %v", status, firstFact)
	}
	// 同 event_id 重试 -> duplicated
	_, dupFact, _ := e.request(http.MethodPost, "/v1/batch", factBatch, map[string]string{
		"X-Pulse-Key": mServer, "Content-Type": "application/json",
	})
	if dupFact["duplicated"].(float64) != 1 {
		t.Fatalf("trusted fact retry = %v", dupFact)
	}
	// 新 event_id 但相同 operation_id -> 业务唯一 duplicated（不写第二条）
	factEvent2 := copyMap(factEvent)
	factEvent2["event_id"] = uuid.NewString()
	factBatch2 := copyMap(factBatch)
	factBatch2["events"] = []any{factEvent2}
	_, dupOp, _ := e.request(http.MethodPost, "/v1/batch", factBatch2, map[string]string{
		"X-Pulse-Key": mServer, "Content-Type": "application/json",
	})
	if dupOp["duplicated"].(float64) != 1 {
		t.Fatalf("trusted fact operation dedup = %v", dupOp)
	}
	var factCount int64
	e.db.Raw(`SELECT COUNT(*) FROM trusted_facts WHERE project_id = ?`, m.ProjectID).Scan(&factCount)
	if factCount != 1 {
		t.Fatalf("trusted_facts count = %d", factCount)
	}
}

func (e *testEnv) ingestEventsExpectReject(t *testing.T, clientKey string, batch map[string]any) (int, map[string]any) {
	t.Helper()
	status, res, _ := e.request(http.MethodPost, "/v1/batch", batch, map[string]string{
		"X-Pulse-Key": clientKey, "Content-Type": "application/json",
	})
	return status, res
}

func TestOutboxBusinessTransactionAndDelivery(t *testing.T) {
	e := setup(t)
	now := time.Now().UTC()
	email := "outbox-" + uuid.NewString()[:8] + "@local.test"
	sc := e.setupProject(email, "marketours")
	e.mustJSON(http.MethodPatch, "/api/v1/projects/"+sc.ProjectID, map[string]any{"identity_mode": "verified"}, dev(email), http.StatusOK)
	serverKey, _ := createKey(e, email, sc.ProjectID, sc.AppID, sc.EnvID, "server")
	store := outbox.NewStore(e.db)
	if err := store.EnsureSchema(); err != nil {
		t.Fatal(err)
	}
	opID := uuid.New()
	props, _ := json.Marshal(map[string]any{"operation_id": opID.String()})
	fact := outbox.Fact{
		OperationID: opID, FactType: "post_created", SubjectRef: "subj_outbox_0001",
		OccurredAt: now.Add(-5 * time.Second), Properties: props,
	}
	// 业务事务回滚不得留下 outbox 记录，也不得访问 Pulse
	tx := e.db.Begin()
	if _, _, err := store.EnqueueTx(tx, fact); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	var count int64
	e.db.Model(&outbox.Fact{}).Where("operation_id = ?", opID).Count(&count)
	if count != 0 {
		t.Fatalf("rolled back outbox persisted: %d", count)
	}
	// 提交事务
	created, inserted, err := store.EnqueueTx(e.db, fact)
	if err != nil || !inserted {
		t.Fatalf("enqueue = %v %v %v", created, inserted, err)
	}
	_, dupInserted, err := store.EnqueueTx(e.db, fact)
	if err != nil || dupInserted {
		t.Fatalf("duplicate enqueue inserted=%v err=%v", dupInserted, err)
	}
	// 投递到 Pulse
	deliverer := &outbox.Deliverer{
		Store: store, BaseURL: e.srv.URL, ServerKey: serverKey,
		Client: &http.Client{Timeout: 5 * time.Second}, AppVersion: "2.0.0", AppBuild: "200",
	}
	stats, err := deliverer.Deliver(context.Background(), time.Now().UTC(), 10)
	if err != nil || stats.Delivered < 1 {
		t.Fatalf("deliver = %+v err=%v", stats, err)
	}
	var factRow outbox.Fact
	e.db.Where("operation_id = ?", opID).First(&factRow)
	if factRow.Status != outbox.StatusDelivered {
		t.Fatalf("fact status = %s", factRow.Status)
	}
	var eventCount int64
	e.db.Raw(`SELECT COUNT(*) FROM events WHERE project_id = ? AND event_id = ? AND event_name = 'post_created'`, sc.ProjectID, factRow.EventID).Scan(&eventCount)
	if eventCount != 1 {
		t.Fatalf("delivered event count = %d", eventCount)
	}
	// 投递网络失败：保留 event_id 重试，成功后只落一条
	op2 := uuid.New()
	props2, _ := json.Marshal(map[string]any{"operation_id": op2.String()})
	fact2 := outbox.Fact{OperationID: op2, FactType: "post_created", SubjectRef: "subj_outbox_0002", OccurredAt: now, Properties: props2}
	created2, _, err := store.EnqueueTx(e.db, fact2)
	if err != nil {
		t.Fatal(err)
	}
	failDeliverer := &outbox.Deliverer{Store: store, BaseURL: "http://127.0.0.1:1", ServerKey: serverKey, Client: &http.Client{Timeout: 300 * time.Millisecond}}
	stats, _ = failDeliverer.Deliver(context.Background(), time.Now().UTC().Add(time.Second), 10)
	if stats.Retried < 1 {
		t.Fatalf("expected retry, got %+v", stats)
	}
	var retried outbox.Fact
	e.db.Where("operation_id = ?", op2).First(&retried)
	if retried.Status != outbox.StatusFailed || retried.EventID != created2.EventID {
		t.Fatalf("retry state = %+v", retried)
	}
	stats, err = deliverer.Deliver(context.Background(), time.Now().UTC().Add(45*time.Second), 10)
	if err != nil || stats.Delivered < 1 {
		t.Fatalf("retry delivery = %+v err=%v", stats, err)
	}
	e.db.Raw(`SELECT COUNT(*) FROM events WHERE project_id = ? AND event_id = ?`, sc.ProjectID, created2.EventID).Scan(&eventCount)
	if eventCount != 1 {
		t.Fatalf("retried event count = %d", eventCount)
	}
	// 过期未确认：丢弃并停止重放
	op3 := uuid.New()
	props3, _ := json.Marshal(map[string]any{"operation_id": op3.String()})
	fact3 := outbox.Fact{OperationID: op3, FactType: "post_created", SubjectRef: "subj_outbox_0003", OccurredAt: now, Properties: props3}
	store.EnqueueTx(e.db, fact3)
	e.db.Model(&outbox.Fact{}).Where("operation_id = ?", op3).Update("expires_at", now.Add(-time.Hour))
	stats, _ = deliverer.Deliver(context.Background(), time.Now().UTC(), 10)
	var expired outbox.Fact
	e.db.Where("operation_id = ?", op3).First(&expired)
	if expired.Status != outbox.StatusDropped {
		t.Fatalf("expired fact status = %s stats=%+v", expired.Status, stats)
	}
}

func TestInsightsFunnelsRetentionExports(t *testing.T) {
	e := setup(t)
	now := time.Now().UTC()
	loc, _ := time.LoadLocation("Asia/Shanghai")
	email := "analytics-" + uuid.NewString()[:8] + "@local.test"
	sc := e.setupProject(email, "lumaris")
	day0 := time.Date(now.In(loc).Year(), now.In(loc).Month(), now.In(loc).Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -3)
	batchNow := time.Now().UTC()

	// 趋势/质量/性能测试事件：A 成功 3 次，B 失败 1 次
	anonA, anonB := uuid.New(), uuid.New()
	sessA, sessB := uuid.New(), uuid.New()
	evs := []map[string]any{
		syntheticEvent("schedule_refresh_completed", "track", anonA, sessA, 0, day0.Add(10*time.Hour), map[string]any{
			"attempt_id": uuid.NewString(), "result": "success", "duration_ms": 100, "trigger": "manual", "data_source": "education_api",
		}),
		syntheticEvent("schedule_refresh_completed", "track", anonA, sessA, 1, day0.Add(10*time.Hour+time.Minute), map[string]any{
			"attempt_id": uuid.NewString(), "result": "success", "duration_ms": 200, "trigger": "manual", "data_source": "education_api",
		}),
		syntheticEvent("schedule_refresh_completed", "track", anonA, sessA, 2, day0.AddDate(0, 0, 1).Add(11*time.Hour), map[string]any{
			"attempt_id": uuid.NewString(), "result": "success", "duration_ms": 300, "trigger": "automatic", "data_source": "cache",
		}),
		syntheticEvent("schedule_refresh_completed", "track", anonB, sessB, 0, day0.Add(12*time.Hour), map[string]any{
			"attempt_id": uuid.NewString(), "result": "failed", "failure_reason": "network", "duration_ms": 500, "trigger": "manual",
		}),
	}
	res := e.ingestEvents(sc.Key, batchNow, evs...)
	if res["accepted"].(float64) != 4 {
		t.Fatalf("trend seed ingest = %v", res)
	}
	trendReq := map[string]any{
		"environment_id": sc.EnvID, "application_id": sc.AppID,
		"from": day0.UTC().Format(time.RFC3339), "to": day0.AddDate(0, 0, 3).UTC().Format(time.RFC3339),
		"event": "schedule_refresh_completed", "aggregation": "event_count", "interval": "day",
	}
	status, trendRes, headers := e.request(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights/trends", trendReq, dev(email))
	if status != http.StatusOK {
		t.Fatalf("trends = %d %v", status, trendRes)
	}
	if trendRes["sample_size"].(float64) != 4 {
		t.Fatalf("trend sample_size = %v", trendRes["sample_size"])
	}
	if headers.Get("X-Pulse-Cache") != "miss" {
		t.Fatalf("first trend cache header = %q", headers.Get("X-Pulse-Cache"))
	}
	_, _, cacheHeaders := e.request(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights/trends", trendReq, dev(email))
	if cacheHeaders.Get("X-Pulse-Cache") != "hit" {
		t.Fatalf("second trend cache header = %q", cacheHeaders.Get("X-Pulse-Cache"))
	}
	// 成功率与精确 P95 + 过滤器
	successReq := copyMap(trendReq)
	successReq["aggregation"] = "success_rate"
	successReq["filters"] = []any{map[string]any{"property": "result", "operator": "eq", "value": "success"}}
	_, sr, _ := e.request(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights/trends", successReq, dev(email))
	_ = sr
	rateReq := copyMap(trendReq)
	rateReq["aggregation"] = "success_rate"
	_, rateRes, _ := e.request(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights/trends", rateReq, dev(email))
	series := rateRes["data"].(map[string]any)["series"].([]any)
	points := series[0].(map[string]any)["points"].([]any)
	var foundRate bool
	for _, raw := range points {
		p := raw.(map[string]any)
		if p["value"] != nil && p["value"].(float64) > 0 {
			foundRate = true
		}
	}
	if !foundRate {
		t.Fatalf("success rate missing: %v", rateRes)
	}
	p95Req := copyMap(trendReq)
	p95Req["aggregation"] = "p95_duration_ms"
	_, p95Res, _ := e.request(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights/trends", p95Req, dev(email))
	var sawP95 bool
	for _, raw := range p95Res["data"].(map[string]any)["points"].([]any) {
		p := raw.(map[string]any)
		if p["value"] != nil && p["value"].(float64) == 500 {
			sawP95 = true
		}
	}
	if !sawP95 {
		t.Fatalf("expected p95 500, got %v", p95Res)
	}
	// 过滤字段未声明 / 分组超限 / 注入式字段名被拒绝
	badReq := copyMap(trendReq)
	badReq["filters"] = []any{map[string]any{"property": "result; DROP TABLE events", "operator": "eq", "value": "success"}}
	status, _, _ = e.request(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights/trends", badReq, dev(email))
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("injection filter status = %d", status)
	}
	badReq2 := copyMap(trendReq)
	badReq2["breakdown"] = []string{"platform", "app_version", "source"}
	status, _, _ = e.request(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights/trends", badReq2, dev(email))
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("too many breakdown status = %d", status)
	}

	// 漏斗：A/C/E 转化，D 入口流失；E 中间插入非目标事件，严格模式应失败
	base := now.Add(-3 * time.Hour)
	anonC, anonD, anonE := uuid.New(), uuid.New(), uuid.New()
	funnelEvents := []map[string]any{
		syntheticEvent("app_opened", "lifecycle", anonA, sessA, 10, base, map[string]any{"entry_source": "normal", "launch_type": "cold"}),
		syntheticEvent("screen_viewed", "page", anonA, sessA, 11, base.Add(10*time.Second), map[string]any{"screen_name": "schedule", "entry_source": "normal"}),
		syntheticEvent("schedule_ready", "track", anonA, sessA, 12, base.Add(30*time.Second), map[string]any{"has_courses": true, "data_source": "education_api", "duration_ms": 1200, "entry_source": "normal"}),
		syntheticEvent("app_opened", "lifecycle", anonC, uuid.New(), 0, base.Add(5*time.Second), map[string]any{"entry_source": "home", "launch_type": "cold"}),
		syntheticEvent("screen_viewed", "page", anonC, uuid.New(), 0, base.Add(20*time.Second), map[string]any{"screen_name": "home", "entry_source": "home"}),
		syntheticEvent("schedule_ready", "track", anonC, uuid.New(), 0, base.Add(2*time.Minute), map[string]any{"has_courses": true, "data_source": "cache", "duration_ms": 800, "entry_source": "home"}),
		syntheticEvent("app_opened", "lifecycle", anonD, uuid.New(), 0, base.Add(2*time.Second), map[string]any{"entry_source": "normal", "launch_type": "cold"}),
		syntheticEvent("app_opened", "lifecycle", anonE, uuid.New(), 0, base.Add(7*time.Second), map[string]any{"entry_source": "normal", "launch_type": "cold"}),
		syntheticEvent("action_triggered", "track", anonE, uuid.New(), 0, base.Add(8*time.Second), map[string]any{"attempt_id": uuid.NewString(), "action_id": "open_schedule", "action_source": "home"}),
		syntheticEvent("screen_viewed", "page", anonE, uuid.New(), 0, base.Add(12*time.Second), map[string]any{"screen_name": "schedule", "entry_source": "normal"}),
		syntheticEvent("schedule_ready", "track", anonE, uuid.New(), 0, base.Add(40*time.Second), map[string]any{"has_courses": false, "data_source": "cache", "duration_ms": 600, "entry_source": "normal"}),
	}
	// 为 C/E 使用各自会话 ID 保持一致
	for i := range funnelEvents {
		ev := funnelEvents[i]
		evName := ev["event"].(string)
		if evName == "screen_viewed" || evName == "schedule_ready" {
			// 若不是 A 的事件，找到同一匿名 ID 最近的 app_opened 会话
			anon := ev["anonymous_id"].(string)
			for _, other := range funnelEvents {
				if other["anonymous_id"] == anon && other["event"] == "app_opened" {
					ev["session_id"] = other["session_id"]
				}
			}
		}
	}
	res = e.ingestEvents(sc.Key, batchNow, funnelEvents...)
	if res["rejected"].(float64) != 0 {
		t.Fatalf("funnel seed rejected: %v", res)
	}
	funnelReq := map[string]any{
		"environment_id": sc.EnvID, "application_id": sc.AppID,
		"from": base.Add(-time.Hour).UTC().Format(time.RFC3339), "to": base.Add(time.Hour).UTC().Format(time.RFC3339),
		"steps": []any{
			map[string]any{"event": "app_opened"},
			map[string]any{"event": "screen_viewed"},
			map[string]any{"event": "schedule_ready"},
		},
		"unit": "installation", "window_seconds": 3600, "strict": false, "first_entry": true,
	}
	status, funnelRes, _ := e.request(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights/funnels", funnelReq, dev(email))
	if status != http.StatusOK {
		t.Fatalf("funnel = %d %v", status, funnelRes)
	}
	steps := funnelRes["data"].(map[string]any)["steps"].([]any)
	if len(steps) != 3 {
		t.Fatalf("funnel steps = %v", steps)
	}
	// 已入库事件包含 4 个 app_opened（含 A）；entries=4, step2/3=3
	if int(steps[0].(map[string]any)["entries"].(float64)) != 4 || int(steps[1].(map[string]any)["entries"].(float64)) != 3 || int(steps[2].(map[string]any)["entries"].(float64)) != 3 {
		t.Fatalf("funnel counts = %v", steps)
	}
	strictReq := copyMap(funnelReq)
	strictReq["strict"] = true
	_, strictRes, _ := e.request(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights/funnels", strictReq, dev(email))
	strictSteps := strictRes["data"].(map[string]any)["steps"].([]any)
	if int(strictSteps[1].(map[string]any)["entries"].(float64)) != 2 || int(strictSteps[2].(map[string]any)["entries"].(float64)) != 2 {
		t.Fatalf("strict funnel counts = %v", strictSteps)
	}

	// 留存：单独项目避免事件干扰
	rEmail := "retention-" + uuid.NewString()[:8] + "@local.test"
	rs := e.setupProject(rEmail, "lumaris")
	d0 := time.Date(now.In(loc).Year(), now.In(loc).Month(), now.In(loc).Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -4)
	r1, r2, r3 := uuid.New(), uuid.New(), uuid.New()
	retEvents := []map[string]any{
		syntheticEvent("app_opened", "lifecycle", r1, uuid.New(), 0, d0.Add(10*time.Hour), map[string]any{"entry_source": "normal", "launch_type": "cold"}),
		syntheticEvent("screen_viewed", "page", r1, uuid.New(), 0, d0.AddDate(0, 0, 1).Add(9*time.Hour), map[string]any{"screen_name": "home", "entry_source": "normal"}),
		syntheticEvent("app_opened", "lifecycle", r2, uuid.New(), 0, d0.Add(11*time.Hour), map[string]any{"entry_source": "normal", "launch_type": "cold"}),
		syntheticEvent("app_opened", "lifecycle", r3, uuid.New(), 0, d0.Add(12*time.Hour), map[string]any{"entry_source": "normal", "launch_type": "cold"}),
		syntheticEvent("screen_viewed", "page", r3, uuid.New(), 0, d0.Add(13*time.Hour), map[string]any{"screen_name": "home", "entry_source": "normal"}),
	}
	res = e.ingestEvents(rs.Key, batchNow, retEvents...)
	if res["accepted"].(float64) != 5 {
		t.Fatalf("retention seed = %v", res)
	}
	retReq := map[string]any{
		"environment_id": rs.EnvID, "application_id": rs.AppID,
		"from": d0.UTC().Format(time.RFC3339), "to": d0.AddDate(0, 0, 1).UTC().Format(time.RFC3339),
		"start_event": "app_opened", "return_event": "screen_viewed", "period": "day", "days": []int{1, 30},
	}
	status, retRes, _ := e.request(http.MethodPost, "/api/v1/projects/"+rs.ProjectID+"/insights/retention", retReq, dev(rEmail))
	if status != http.StatusOK {
		t.Fatalf("retention = %d %v", status, retRes)
	}
	cohorts := retRes["data"].(map[string]any)["cohorts"].([]any)
	if len(cohorts) != 1 {
		t.Fatalf("cohorts = %v", cohorts)
	}
	row := cohorts[0].(map[string]any)
	if row["cohort_size"].(float64) != 3 {
		t.Fatalf("cohort size = %v", row)
	}
	ret1 := row["retention"].(map[string]any)["1"].(map[string]any)
	if ret1["matured"] != true || ret1["returned"].(float64) != 1 {
		t.Fatalf("D1 retention = %v", ret1)
	}
	ret30 := row["retention"].(map[string]any)["30"].(map[string]any)
	if ret30["matured"] != false || ret30["returned"] != nil {
		t.Fatalf("D30 should be immature/empty: %v", ret30)
	}

	// 保存分析：创建、版本修订、复制、校验
	savedPayload := map[string]any{"name": "刷新成功率", "kind": "trend", "query": trendReq}
	saved := e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights", savedPayload, dev(email), http.StatusCreated)
	savedID := saved["data"].(map[string]any)["id"].(string)
	updated := e.mustJSON(http.MethodPatch, "/api/v1/projects/"+sc.ProjectID+"/insights/"+savedID, map[string]any{
		"name": "刷新成功率 v2", "query": rateReq,
	}, dev(email), http.StatusOK)
	if updated["data"].(map[string]any)["query_version"].(float64) != 2 {
		t.Fatalf("query_version = %v", updated)
	}
	dupInsight := e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights/"+savedID+"/duplicate", nil, dev(email), http.StatusCreated)
	if dupInsight["data"].(map[string]any)["id"] == savedID {
		t.Fatal("duplicate returned same id")
	}
	e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights", map[string]any{
		"name": "bad", "kind": "trend", "query": map[string]any{"event": "not_registered_event"},
	}, dev(email), http.StatusUnprocessableEntity)

	// 导出：申请、Worker 生成、短时下载、CSV、撤销与权限撤销
	exportReq := map[string]any{"kind": "trends", "query": trendReq}
	expResp := e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/exports", exportReq, dev(email), http.StatusAccepted)
	expData := expResp["data"].(map[string]any)
	exportID := expData["id"].(string)
	token := expData["download_token"].(string)
	if processed, err := analytics.ProcessExports(e.db, time.Now().UTC()); err != nil || processed < 1 {
		t.Fatalf("process exports = %d err=%v", processed, err)
	}
	expStatus := e.mustJSON(http.MethodGet, "/api/v1/projects/"+sc.ProjectID+"/exports/"+exportID, nil, dev(email), http.StatusOK)
	if expStatus["data"].(map[string]any)["status"] != "ready" {
		t.Fatalf("export status = %v", expStatus)
	}
	status, _, _ = e.request(http.MethodGet, "/api/v1/projects/"+sc.ProjectID+"/exports/"+exportID+"/download", nil,
		map[string]string{"X-Pulse-Dev-Account": email, "X-Pulse-Export-Token": "wrong"})
	if status != http.StatusForbidden {
		t.Fatalf("wrong token status = %d", status)
	}
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/v1/projects/"+sc.ProjectID+"/exports/"+exportID+"/download", nil)
	req.Header.Set("X-Pulse-Dev-Account", email)
	req.Header.Set("X-Pulse-Export-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body := new(bytes.Buffer)
	_, _ = body.ReadFrom(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(body.String(), "export_kind") || strings.Contains(body.String(), token) {
		t.Fatalf("download = %d body=%s", resp.StatusCode, body.String()[:min(200, body.Len())])
	}
	reqCSV, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/v1/projects/"+sc.ProjectID+"/exports/"+exportID+"/download?format=csv", nil)
	reqCSV.Header.Set("X-Pulse-Dev-Account", email)
	reqCSV.Header.Set("X-Pulse-Export-Token", token)
	csvResp, err := http.DefaultClient.Do(reqCSV)
	if err != nil {
		t.Fatal(err)
	}
	csvBody := new(bytes.Buffer)
	_, _ = csvBody.ReadFrom(csvResp.Body)
	csvResp.Body.Close()
	if csvResp.StatusCode != http.StatusOK || !strings.Contains(csvBody.String(), "bucket") {
		t.Fatalf("csv download = %d body=%s", csvResp.StatusCode, csvBody.String())
	}
	// 撤销后不可下载
	e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/exports/"+exportID+"/revoke", nil, dev(email), http.StatusOK)
	status, _, _ = e.request(http.MethodGet, "/api/v1/projects/"+sc.ProjectID+"/exports/"+exportID+"/download", nil,
		map[string]string{"X-Pulse-Dev-Account": email, "X-Pulse-Export-Token": token})
	if status != http.StatusGone {
		t.Fatalf("revoked download = %d", status)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
