package integration

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"pulse/apps/server/internal/alerts"
	"pulse/apps/server/internal/privacy"
	"pulse/apps/server/internal/storage"
)

func TestPathsCohortsDashboardsLayout(t *testing.T) {
	e := setup(t)
	now := time.Now().UTC()
	email := "gov-" + uuid.NewString()[:8] + "@local.test"
	sc := e.setupProject(email, "lumaris")
	day := now.Add(-2 * time.Hour)

	// 路径：3 个会话，home→schedule、home→schedule、home→login；连续 home 折叠。
	sessions := [][]string{
		{"home", "home", "schedule", "score"},
		{"home", "schedule"},
		{"home", "login", "settings"},
	}
	var events []map[string]any
	seq := 0
	for si, path := range sessions {
		anon := uuid.New()
		sess := uuid.New()
		for pi, screen := range path {
			seq++
			events = append(events, syntheticEvent("screen_viewed", "page", anon, sess, pi, day.Add(time.Duration(si*60+seq)*time.Second),
				map[string]any{"screen_name": screen, "entry_source": "normal"}))
		}
	}
	res := e.ingestEvents(sc.Key, now, events...)
	if res["rejected"].(float64) != 0 {
		t.Fatalf("path seed rejected: %v", res)
	}
	pathReq := map[string]any{
		"environment_id": sc.EnvID, "application_id": sc.AppID,
		"from": day.Add(-time.Hour).UTC().Format(time.RFC3339),
		"to":   now.Add(time.Hour).UTC().Format(time.RFC3339),
		"events": []string{"screen_viewed"}, "depth": 2, "min_support": 1,
	}
	status, pathsRes, _ := e.request(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights/paths", pathReq, dev(email))
	if status != http.StatusOK {
		t.Fatalf("paths = %d %v", status, pathsRes)
	}
	pdata := pathsRes["data"].(map[string]any)
	if pdata["sessions"].(float64) != 3 {
		t.Fatalf("path sessions = %v", pdata["sessions"])
	}
	paths := pdata["paths"].([]any)
	if len(paths) != 2 {
		t.Fatalf("paths = %v", paths)
	}
	first := paths[0].(map[string]any)
	steps := first["steps"].([]any)
	if steps[0] != "home" || steps[1] != "schedule" || first["count"].(float64) != 2 {
		t.Fatalf("top path = %v", first)
	}
	// 低频分支并入其他
	pathReq2 := copyMap(pathReq)
	pathReq2["min_support"] = 2
	_, mergedRes, _ := e.request(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights/paths", pathReq2, dev(email))
	merged := mergedRes["data"].(map[string]any)
	foundOther := false
	for _, raw := range merged["paths"].([]any) {
		p := raw.(map[string]any)
		if p["steps"].([]any)[1] == "其他" {
			foundOther = true
		}
	}
	if !foundOther {
		t.Fatalf("low frequency branch not merged: %v", merged)
	}
	// 深度边界与未登记事件拒绝
	badPath := copyMap(pathReq)
	badPath["depth"] = 11
	status, _, _ = e.request(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights/paths", badPath, dev(email))
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("depth>10 status = %d", status)
	}

	// 分群：A 2 次成功刷新，B 1 次成功 1 次失败；min_count=2 命中 A。
	anonA, anonB := uuid.New(), uuid.New()
	cohortEvents := []map[string]any{
		syntheticEvent("schedule_refresh_completed", "track", anonA, uuid.New(), 0, day, map[string]any{"attempt_id": uuid.NewString(), "result": "success", "duration_ms": 100, "trigger": "manual", "data_source": "cache"}),
		syntheticEvent("schedule_refresh_completed", "track", anonA, uuid.New(), 0, day.Add(time.Minute), map[string]any{"attempt_id": uuid.NewString(), "result": "success", "duration_ms": 110, "trigger": "manual", "data_source": "cache"}),
		syntheticEvent("schedule_refresh_completed", "track", anonB, uuid.New(), 0, day.Add(2*time.Minute), map[string]any{"attempt_id": uuid.NewString(), "result": "success", "duration_ms": 120, "trigger": "manual", "data_source": "cache"}),
		syntheticEvent("schedule_refresh_completed", "track", anonB, uuid.New(), 0, day.Add(3*time.Minute), map[string]any{"attempt_id": uuid.NewString(), "result": "failed", "failure_reason": "network", "duration_ms": 120, "trigger": "manual"}),
	}
	res = e.ingestEvents(sc.Key, now, cohortEvents...)
	if res["accepted"].(float64) != 4 {
		t.Fatalf("cohort seed = %v", res)
	}
	cohortPayload := map[string]any{
		"name": "高频成功刷新用户",
		"definition": map[string]any{
			"environment_id": sc.EnvID, "application_id": sc.AppID,
			"event": "schedule_refresh_completed",
			"filters": []any{
				map[string]any{"property": "result", "operator": "eq", "value": "success"},
			},
			"min_count": 2, "unit": "installation",
		},
	}
	createdCohort := e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/cohorts", cohortPayload, dev(email), http.StatusCreated)
	cohortID := createdCohort["data"].(map[string]any)["id"].(string)
	evalRes := e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/cohorts/"+cohortID+"/evaluate", nil, dev(email), http.StatusOK)
	if evalRes["data"].(map[string]any)["size"].(float64) != 1 {
		t.Fatalf("cohort size = %v", evalRes)
	}
	// 更新定义版本后评估变为 2 个实例
	e.mustJSON(http.MethodPatch, "/api/v1/projects/"+sc.ProjectID+"/cohorts/"+cohortID, map[string]any{
		"definition": map[string]any{
			"environment_id": sc.EnvID, "application_id": sc.AppID,
			"event": "schedule_refresh_completed",
			"filters": []any{map[string]any{"property": "result", "operator": "eq", "value": "success"}},
			"min_count": 1, "unit": "installation",
		},
	}, dev(email), http.StatusOK)
	evalRes = e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/cohorts/"+cohortID+"/evaluate", nil, dev(email), http.StatusOK)
	if evalRes["data"].(map[string]any)["size"].(float64) != 2 {
		t.Fatalf("cohort updated size = %v", evalRes)
	}
	// 主体事件清理后分群规模自动扣减
	e.db.Where("project_id = ? AND anonymous_id = ?", sc.ProjectID, anonA).Delete(&storage.Event{})
	evalRes = e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/cohorts/"+cohortID+"/evaluate", nil, dev(email), http.StatusOK)
	if evalRes["data"].(map[string]any)["size"].(float64) != 1 {
		t.Fatalf("cohort after deletion = %v", evalRes)
	}

	// 看板与拖拽布局：创建保存分析、看板、组件、重排与大尺寸
	insightPayload := map[string]any{
		"name": "看板趋势", "kind": "trend",
		"query": map[string]any{
			"event": "schedule_refresh_completed", "aggregation": "event_count", "interval": "day",
		},
	}
	insight := e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/insights", insightPayload, dev(email), http.StatusCreated)
	insightID := insight["data"].(map[string]any)["id"].(string)
	dash := e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/dashboards", map[string]any{
		"name": "运营看板", "template": "utility",
	}, dev(email), http.StatusCreated)
	dashID := dash["data"].(map[string]any)["id"].(string)
	w1 := e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/dashboards/"+dashID+"/widgets", map[string]any{
		"insight_id": insightID, "kind": "insight", "title": "趋势 1", "size": "medium", "position": 0,
	}, dev(email), http.StatusCreated)
	w2 := e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/dashboards/"+dashID+"/widgets", map[string]any{
		"insight_id": insightID, "kind": "insight", "title": "趋势 2", "size": "small", "position": 1,
	}, dev(email), http.StatusCreated)
	w1id := w1["data"].(map[string]any)["id"].(string)
	w2id := w2["data"].(map[string]any)["id"].(string)
	layout := map[string]any{"widgets": []any{
		map[string]any{"id": w2id, "position": 0, "size": "large"},
		map[string]any{"id": w1id, "position": 1, "size": "small"},
	}}
	layoutRes := e.mustJSON(http.MethodPatch, "/api/v1/projects/"+sc.ProjectID+"/dashboards/"+dashID+"/layout", layout, dev(email), http.StatusOK)
	ordered := layoutRes["data"].([]any)
	if len(ordered) != 2 || ordered[0].(map[string]any)["id"] != w2id || ordered[0].(map[string]any)["size"] != "large" {
		t.Fatalf("layout result = %v", layoutRes)
	}
	// 非法尺寸/跨看板组件被拒绝
	e.mustJSON(http.MethodPatch, "/api/v1/projects/"+sc.ProjectID+"/dashboards/"+dashID+"/layout", map[string]any{
		"widgets": []any{map[string]any{"id": w1id, "position": 0, "size": "huge"}},
	}, dev(email), http.StatusUnprocessableEntity)
	e.mustJSON(http.MethodPatch, "/api/v1/projects/"+sc.ProjectID+"/dashboards/"+dashID+"/layout", map[string]any{
		"widgets": []any{map[string]any{"id": uuid.NewString(), "position": 0, "size": "small"}},
	}, dev(email), http.StatusUnprocessableEntity)
	// 删除组件
	e.mustJSON(http.MethodDelete, "/api/v1/projects/"+sc.ProjectID+"/dashboards/"+dashID+"/widgets/"+w1id, nil, dev(email), http.StatusNoContent)
}

func TestAlertsCapacityRecovery(t *testing.T) {
	e := setup(t)
	now := time.Now().UTC()
	base := now.Truncate(5 * time.Minute)
	email := "alert-" + uuid.NewString()[:8] + "@local.test"
	sc := e.setupProject(email, "lumaris")

	// 告警规则：拒绝率连续两个 5 分钟窗口 >5%，冷却 30 分钟，连续两个健康窗口恢复
	rule := e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/alerts", map[string]any{
		"name": "拒绝率告警", "rule_type": "rejection_rate", "threshold": 0.05,
		"windows": 2, "cooldown_minutes": 30, "environment_id": sc.EnvID,
	}, dev(email), http.StatusCreated)
	ruleID := rule["data"].(map[string]any)["id"].(string)
	// 非法阈值被拒绝
	e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/alerts", map[string]any{
		"rule_type": "rejection_rate", "threshold": 2,
	}, dev(email), http.StatusUnprocessableEntity)

	insertBatch := func(start time.Time, input, rejected int) {
		if err := e.db.Exec(`INSERT INTO ingest_batches
			(id, project_id, application_id, environment_id, source, input_count, accepted, duplicated, rejected, received_at)
			VALUES (?, ?, ?, ?, 'client', ?, ?, 0, ?, ?)`,
			uuid.New(), sc.ProjectID, sc.AppID, sc.EnvID, input, input-rejected, rejected, start.Add(time.Minute)).Error; err != nil {
			t.Fatal(err)
		}
	}
	ruleEvents := func(ruleID string) int64 {
		var n int64
		e.db.Raw(`SELECT COUNT(*) FROM alert_events WHERE rule_id = ?`, ruleID).Scan(&n)
		return n
	}
	// 低样本窗口：不触发也不计恢复
	insertBatch(base, 50, 25)
	if _, err := alerts.EvaluateAlerts(e.db, base.Add(5*time.Minute)); err != nil {
		t.Fatalf("low sample evaluate err=%v", err)
	}
	if ruleEvents(ruleID) != 0 {
		t.Fatalf("low sample triggered")
	}
	// 窗口 1 bad（count=1 未达 2）
	insertBatch(base.Add(5*time.Minute), 100, 10)
	if _, err := alerts.EvaluateAlerts(e.db, base.Add(10*time.Minute)); err != nil {
		t.Fatalf("bad window1 err=%v", err)
	}
	if ruleEvents(ruleID) != 0 {
		t.Fatalf("window1 triggered too early")
	}
	// 窗口 2 bad -> triggered
	insertBatch(base.Add(10*time.Minute), 100, 8)
	if _, err := alerts.EvaluateAlerts(e.db, base.Add(15*time.Minute)); err != nil {
		t.Fatalf("bad window2 err=%v", err)
	}
	if ruleEvents(ruleID) != 1 {
		t.Fatalf("window2 events = %d", ruleEvents(ruleID))
	}
	// 冷却期内第三个 bad 窗口不重复触发
	insertBatch(base.Add(15*time.Minute), 100, 9)
	if _, err := alerts.EvaluateAlerts(e.db, base.Add(20*time.Minute)); err != nil {
		t.Fatalf("cooldown err=%v", err)
	}
	if ruleEvents(ruleID) != 1 {
		t.Fatalf("cooldown triggered duplicate: %d", ruleEvents(ruleID))
	}
	// 两个健康窗口 -> recovered
	insertBatch(base.Add(20*time.Minute), 100, 1)
	if _, err := alerts.EvaluateAlerts(e.db, base.Add(25*time.Minute)); err != nil {
		t.Fatalf("healthy1 err=%v", err)
	}
	if ruleEvents(ruleID) != 1 {
		t.Fatalf("healthy1 recovered early")
	}
	insertBatch(base.Add(25*time.Minute), 100, 0)
	if _, err := alerts.EvaluateAlerts(e.db, base.Add(30*time.Minute)); err != nil {
		t.Fatalf("recovery err=%v", err)
	}
	if ruleEvents(ruleID) != 2 {
		t.Fatalf("recovery events = %d", ruleEvents(ruleID))
	}
	// 状态与事件可通过 API 查看
	rules := e.mustJSON(http.MethodGet, "/api/v1/projects/"+sc.ProjectID+"/alerts", nil, dev(email), http.StatusOK)
	list := rules["data"].([]any)
	if len(list) != 1 {
		t.Fatalf("rules = %v", rules)
	}
	state := list[0].(map[string]any)["state"].(map[string]any)
	if state["status"] != "recovered" {
		t.Fatalf("rule state = %v", state)
	}
	evs := e.mustJSON(http.MethodGet, "/api/v1/projects/"+sc.ProjectID+"/alerts/events?rule_id="+ruleID, nil, dev(email), http.StatusOK)
	if len(evs["data"].([]any)) != 2 {
		t.Fatalf("alert events = %v", evs)
	}

	// 聚合落后规则：存在超过阈值分钟的待处理脏窗口，连续两窗触发
	lagRule := e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/alerts", map[string]any{
		"name": "聚合落后", "rule_type": "aggregation_lag", "threshold": 15,
		"windows": 2, "cooldown_minutes": 30, "environment_id": sc.EnvID,
	}, dev(email), http.StatusCreated)
	lagRuleID := lagRule["data"].(map[string]any)["id"].(string)
	_ = lagRuleID
	storeRule := e.mustJSON(http.MethodPost, "/api/v1/projects/"+sc.ProjectID+"/alerts", map[string]any{
		"name": "存储容量", "rule_type": "storage_usage", "threshold": 99.999,
		"windows": 2, "cooldown_minutes": 30, "environment_id": sc.EnvID,
	}, dev(email), http.StatusCreated)
	if storeRule["data"].(map[string]any)["id"] == "" {
		t.Fatal("storage rule id missing")
	}
	if err := e.db.Exec(`INSERT INTO dirty_windows
		(project_id, application_id, environment_id, stat_date, task_type, subject_key, generation, status, created_at, updated_at)
		VALUES (?, ?, ?, ?::date, 'aggregate_daily', 'lag-test', 1, 'pending', ?, ?)`,
		sc.ProjectID, sc.AppID, sc.EnvID, base.Format("2006-01-02"), base.Add(-20*time.Minute), base.Add(-20*time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := alerts.EvaluateAlerts(e.db, base.Add(35*time.Minute)); err != nil {
		t.Fatalf("lag window1 err=%v", err)
	}
	if ruleEvents(lagRuleID) != 0 {
		t.Fatalf("lag triggered early")
	}
	if _, err := alerts.EvaluateAlerts(e.db, base.Add(40*time.Minute)); err != nil {
		t.Fatalf("lag window2 err=%v", err)
	}
	if ruleEvents(lagRuleID) != 1 {
		t.Fatalf("lag events = %d", ruleEvents(lagRuleID))
	}
	lagEvents := e.mustJSON(http.MethodGet, "/api/v1/projects/"+sc.ProjectID+"/alerts/events?rule_id="+lagRuleID, nil, dev(email), http.StatusOK)
	if len(lagEvents["data"].([]any)) != 1 {
		t.Fatalf("lag alert events = %v", lagEvents)
	}
	cleanupDirtyWindow := e.db.Exec(`DELETE FROM dirty_windows WHERE project_id = ? AND subject_key = 'lag-test'`, sc.ProjectID)
	if cleanupDirtyWindow.Error != nil {
		t.Fatal(cleanupDirtyWindow.Error)
	}

	// 容量指标
	capRes := e.mustJSON(http.MethodGet, "/api/v1/projects/"+sc.ProjectID+"/capacity", nil, dev(email), http.StatusOK)
	capData := capRes["data"].(map[string]any)
	for _, key := range []string{"event_count", "events_30d", "estimated_event_bytes", "database_bytes", "index_bytes", "wal_bytes", "queue_depth", "connections", "cost"} {
		if _, ok := capData[key]; !ok {
			t.Fatalf("capacity missing %s: %v", key, capData)
		}
	}

	// 恢复闸门：pending 时 /readyz 503，清除后 200
	if err := privacy.SetRecoveryPending(e.db, true); err != nil {
		t.Fatal(err)
	}
	status, ready, _ := e.request(http.MethodGet, "/readyz", nil, nil)
	if status != http.StatusServiceUnavailable || ready["recovery"] != "pending" {
		t.Fatalf("readyz pending gate = %d %v", status, ready)
	}
	if err := privacy.SetRecoveryPending(e.db, false); err != nil {
		t.Fatal(err)
	}
	status, ready, _ = e.request(http.MethodGet, "/readyz", nil, nil)
	if status != http.StatusOK || ready["status"] != "ready" {
		t.Fatalf("readyz after gate = %d %v", status, ready)
	}

	// 删除清单导出与恢复重放：模拟旧备份重新出现已删除主体数据
	anon := uuid.New()
	token := "delete-token-" + uuid.NewString()
	enrollInstall(e, sc.Key, anon, token)
	seed := syntheticEvent("app_startup_completed", "performance", anon, uuid.New(), 0, now.Add(-30*time.Second), map[string]any{"duration_ms": 100})
	e.ingestEvents(sc.Key, now, seed)
	delRes := e.mustJSON(http.MethodPost, "/v1/privacy/delete", map[string]any{
		"anonymous_id": anon.String(), "delete_token": token,
	}, map[string]string{"X-Pulse-Key": sc.Key, "Content-Type": "application/json"}, http.StatusAccepted)
	receipt := delRes["receipt"].(string)
	for i := 0; i < 6; i++ {
		if _, err := privacy.ProcessDeletions(e.db); err != nil {
			t.Fatal(err)
		}
	}
	_ = receipt
	manifest, err := privacy.ExportDeletionManifest(e.db)
	if err != nil {
		t.Fatal(err)
	}
	rawManifest, err := privacy.ManifestJSON(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if len(rawManifest) == 0 {
		t.Fatal("empty manifest")
	}
	entries, err := privacy.ParseManifest(rawManifest)
	if err != nil || len(entries) == 0 {
		t.Fatalf("parse manifest = %d err=%v", len(entries), err)
	}
	// 模拟备份恢复后的旧事件与活跃安装
	resurrect := seed
	resurrect["event_id"] = uuid.NewString()
	if err := e.db.Exec(`INSERT INTO events
		(occurred_at, project_id, application_id, environment_id, source, event_id, event_name, event_version, event_type,
		 received_at, anonymous_id, properties, context, digest)
		VALUES (?, ?, ?, ?, 'client', ?, 'app_startup_completed', 1, 'performance', ?, ?, '{}'::jsonb, '{}'::jsonb, 'resurrected')`,
		now.Add(-20*time.Second), sc.ProjectID, sc.AppID, sc.EnvID, uuid.New(), now, anon).Error; err != nil {
		t.Fatal(err)
	}
	e.db.Model(&storage.Installation{}).Where("project_id = ? AND anonymous_id = ?", sc.ProjectID, anon).Update("status", "active")
	if _, err := privacy.ReplayDeletionManifest(e.db, entries); err != nil {
		t.Fatal(err)
	}
	var revived int64
	e.db.Raw(`SELECT COUNT(*) FROM events WHERE project_id = ? AND anonymous_id = ?`, sc.ProjectID, anon).Scan(&revived)
	if revived != 0 {
		t.Fatalf("resurrected events after replay = %d", revived)
	}
	if remaining, err := privacy.VerifyNoResurrectedSubjects(e.db); err != nil || remaining != 0 {
		t.Fatalf("verify resurrected = %d err=%v", remaining, err)
	}
	// 清单重放幂等
	if _, err := privacy.ReplayDeletionManifest(e.db, entries); err != nil {
		t.Fatal(err)
	}
	// 确认 JSON 清单结构
	var doc map[string]any
	if err := json.Unmarshal(rawManifest, &doc); err != nil || doc["version"].(float64) != 1 {
		t.Fatalf("manifest JSON invalid: %v", doc)
	}
}
