package alerts

import (
	"database/sql"
	"errors"
	"time"

	"gorm.io/gorm"

	"pulse/apps/server/internal/storage"
)

// EvaluateAlerts 按 5 分钟窗口评估告警规则：连续 bad 窗口达阈值触发，冷却 30 分钟内不重复，
// 连续两个健康窗口恢复；低样本窗口不触发也不计入恢复。返回本次产生的告警事件数。
func EvaluateAlerts(db *gorm.DB, now time.Time) (int, error) {
	var rules []storage.AlertRule
	if err := db.Where("enabled = ?", true).Find(&rules).Error; err != nil {
		return 0, err
	}
	now = now.UTC()
	windowEnd := now.Truncate(windowDuration)
	windowStart := windowEnd.Add(-windowDuration)
	created := 0
	for i := range rules {
		rule := &rules[i]
		var state storage.AlertState
		err := db.Where("rule_id = ?", rule.ID).First(&state).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return created, err
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			state = storage.AlertState{RuleID: rule.ID, Status: "unknown"}
		}
		if state.LastWindowStart != nil && state.LastWindowStart.Equal(windowStart) {
			continue
		}
		observed, sample, bad, neutral, err := measureRule(db, rule, now, windowStart, windowEnd)
		if err != nil {
			return created, err
		}
		state.LastWindowStart = &windowStart
		state.LastEvaluatedAt = &now
		state.LastObserved = &observed
		state.LastSample = &sample
		if !neutral {
			if bad {
				state.ConsecutiveBad++
				state.ConsecutiveGood = 0
				if state.ConsecutiveBad >= max(rule.Windows, 1) {
					cooldown := time.Duration(rule.CooldownMinutes) * time.Minute
					inCooldown := state.LastAlertAt != nil && now.Sub(*state.LastAlertAt) < cooldown
					if inCooldown {
						state.Status = "cooldown"
					} else {
						ev := storage.AlertEvent{
							RuleID: rule.ID, ProjectID: rule.ProjectID, EventType: "triggered",
							Metric: rule.RuleType, Observed: observed, Threshold: rule.Threshold,
							Sample: sample, WindowStart: windowStart, WindowEnd: windowEnd, CreatedAt: now,
						}
						if err := db.Create(&ev).Error; err != nil {
							return created, err
						}
						created++
						state.LastAlertAt = &now
						state.Status = "firing"
					}
				} else if state.Status != "firing" && state.Status != "cooldown" {
					state.Status = "ok"
				}
			} else {
				state.ConsecutiveGood++
				state.ConsecutiveBad = 0
				if (state.Status == "firing" || state.Status == "cooldown") && state.ConsecutiveGood >= recoveryWindows {
					ev := storage.AlertEvent{
						RuleID: rule.ID, ProjectID: rule.ProjectID, EventType: "recovered",
						Metric: rule.RuleType, Observed: observed, Threshold: rule.Threshold,
						Sample: sample, WindowStart: windowStart, WindowEnd: windowEnd, CreatedAt: now,
					}
					if err := db.Create(&ev).Error; err != nil {
						return created, err
					}
					created++
					state.Status = "recovered"
					state.LastAlertAt = nil
				} else if state.Status == "unknown" || state.Status == "ok" {
					state.Status = "ok"
				}
			}
		}
		state.UpdatedAt = now
		if err := db.Save(&state).Error; err != nil {
			return created, err
		}
	}
	return created, nil
}

func measureRule(db *gorm.DB, rule *storage.AlertRule, now, windowStart, windowEnd time.Time) (float64, int64, bool, bool, error) {
	switch rule.RuleType {
	case "rejection_rate":
		var row struct {
			Input    int64
			Rejected int64
		}
		q := db.Table("ingest_batches").Select("COALESCE(SUM(input_count),0) AS input, COALESCE(SUM(rejected),0) AS rejected").
			Where("project_id = ? AND received_at >= ? AND received_at < ?", rule.ProjectID, windowStart, windowEnd)
		if rule.EnvironmentID != nil {
			q = q.Where("environment_id = ?", *rule.EnvironmentID)
		}
		if err := q.Scan(&row).Error; err != nil {
			return 0, 0, false, false, err
		}
		sample := row.Input
		if sample < minSample {
			return 0, sample, false, true, nil
		}
		rate := float64(row.Rejected) / float64(sample)
		return rate, sample, rate > rule.Threshold, false, nil
	case "aggregation_lag":
		observed, sample, err := aggregationLagMinutes(db, rule, now)
		if err != nil {
			return 0, 0, false, false, err
		}
		return observed, sample, observed > rule.Threshold, false, nil
	case "storage_usage":
		capacity := int64(100 * 1024 * 1024 * 1024)
		if raw := getenv("STORAGE_CAPACITY_BYTES"); raw != "" {
			if parsed, err := parseInt64(raw); err == nil && parsed > 0 {
				capacity = parsed
			}
		}
		var dbSize int64
		if err := db.Raw("SELECT pg_database_size(current_database())").Scan(&dbSize).Error; err != nil {
			return 0, 0, false, false, err
		}
		percent := float64(dbSize) / float64(capacity) * 100
		return percent, 1, percent >= rule.Threshold, false, nil
	}
	return 0, 0, false, false, nil
}

func aggregationLagMinutes(db *gorm.DB, rule *storage.AlertRule, now time.Time) (float64, int64, error) {
	var latestEvent sql.NullTime
	q := db.Table("events").Select("MAX(received_at)").Where("project_id = ?", rule.ProjectID)
	if rule.EnvironmentID != nil {
		q = q.Where("environment_id = ?", *rule.EnvironmentID)
	}
	if err := q.Row().Scan(&latestEvent); err != nil {
		return 0, 0, err
	}
	var aggRun sql.NullTime
	q2 := db.Table("aggregation_watermarks").Select("MAX(last_run_at)").Where("project_id = ?", rule.ProjectID)
	if rule.EnvironmentID != nil {
		q2 = q2.Where("environment_id = ?", *rule.EnvironmentID)
	}
	if err := q2.Row().Scan(&aggRun); err != nil {
		return 0, 0, err
	}
	var pendingLag sql.NullFloat64
	q3 := db.Table("dirty_windows").
		Select("EXTRACT(EPOCH FROM (? - MIN(created_at))) / 60", now).
		Where("project_id = ? AND status IN ('pending','leased')", rule.ProjectID)
	if rule.EnvironmentID != nil {
		q3 = q3.Where("environment_id = ?", *rule.EnvironmentID)
	}
	if err := q3.Row().Scan(&pendingLag); err != nil {
		return 0, 0, err
	}
	lag := 0.0
	if pendingLag.Valid && pendingLag.Float64 > lag {
		lag = pendingLag.Float64
	}
	if latestEvent.Valid && (!aggRun.Valid || latestEvent.Time.After(aggRun.Time)) {
		base := latestEvent.Time
		if aggRun.Valid {
			base = aggRun.Time
		}
		diff := now.Sub(base).Minutes()
		if diff > lag {
			lag = diff
		}
	}
	if lag < 0 {
		lag = 0
	}
	return lag, 1, nil
}
