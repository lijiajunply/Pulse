package aggregation

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"pulse/apps/server/internal/storage"
)

// ProcessDirtyWindows 领取并重算脏窗口。租约 30 秒，generation 防止旧任务清除新事件标记。
func ProcessDirtyWindows(db *gorm.DB, now time.Time, limit int) (int, error) {
	if limit <= 0 {
		limit = 20
	}
	var windows []storage.DirtyWindow
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw(`SELECT id, project_id, application_id, environment_id, stat_date, task_type, subject_key,
			generation, status, lease_until, last_error_code, created_at, updated_at
			FROM dirty_windows
			WHERE status = 'pending' OR (status = 'leased' AND lease_until < ?)
			ORDER BY stat_date ASC, id ASC
			LIMIT ? FOR UPDATE SKIP LOCKED`, now, limit).Scan(&windows).Error; err != nil {
			return err
		}
		for i := range windows {
			lease := now.Add(30 * time.Second)
			if err := tx.Model(&storage.DirtyWindow{}).Where("id = ?", windows[i].ID).
				Updates(map[string]any{"status": "leased", "lease_until": lease, "updated_at": now}).Error; err != nil {
				return err
			}
			windows[i].LeaseUntil = &lease
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	processed := 0
	for i := range windows {
		w := windows[i]
		if err := recomputeWindow(db, &w, now); err != nil {
			code := "aggregate_failed"
			_ = db.Model(&storage.DirtyWindow{}).Where("id = ?", w.ID).Updates(map[string]any{
				"status": "pending", "lease_until": nil, "last_error_code": code, "updated_at": now,
			}).Error
			continue
		}
		res := db.Model(&storage.DirtyWindow{}).Where("id = ? AND generation = ?", w.ID, w.Generation).
			Updates(map[string]any{"status": "done", "lease_until": nil, "updated_at": time.Now().UTC()})
		if res.Error != nil {
			return processed, res.Error
		}
		if res.RowsAffected == 0 {
			// 计算期间有新事件到达：保留脏标记供下一轮重算。
			_ = db.Model(&storage.DirtyWindow{}).Where("id = ?", w.ID).
				Updates(map[string]any{"status": "pending", "lease_until": nil, "updated_at": time.Now().UTC()}).Error
		}
		processed++
	}
	return processed, nil
}

func recomputeWindow(db *gorm.DB, w *storage.DirtyWindow, now time.Time) error {
	var proj storage.Project
	if err := db.Where("id = ?", w.ProjectID).First(&proj).Error; err != nil {
		return err
	}
	loc, err := time.LoadLocation(proj.Timezone)
	if err != nil {
		loc = time.UTC
	}
	day := w.StatDate
	if day.IsZero() {
		return errors.New("missing stat date")
	}
	dayStartLocal := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
	dayStart := dayStartLocal.UTC()
	dayEnd := dayStartLocal.AddDate(0, 0, 1).UTC()
	dateStr := dayStartLocal.Format("2006-01-02")
	pid, appID, envID := w.ProjectID, w.ApplicationID, w.EnvironmentID

	return db.Transaction(func(tx *gorm.DB) error {
		for _, table := range []string{"daily_active", "daily_events", "daily_features", "daily_performance"} {
			if err := tx.Exec(fmt.Sprintf(`DELETE FROM %s WHERE project_id = ? AND application_id = ? AND environment_id = ? AND stat_date = ?::date`, table),
				pid, appID, envID, dateStr).Error; err != nil {
				return err
			}
		}
		if err := tx.Exec(`INSERT INTO daily_active
			(project_id, application_id, environment_id, stat_date, anonymous_id, platform, app_version, updated_at)
			SELECT DISTINCT ON (anonymous_id) ?, ?, ?, ?::date, anonymous_id, COALESCE(platform,''), COALESCE(app_version,''), ?
			FROM events
			WHERE project_id = ? AND application_id = ? AND environment_id = ?
			  AND occurred_at >= ? AND occurred_at < ?
			  AND source = 'client' AND anonymous_id IS NOT NULL
			  AND event_type <> 'performance'
			  AND COALESCE(properties->>'trigger','') <> 'background'
			ORDER BY anonymous_id, occurred_at DESC, internal_id DESC`,
			pid, appID, envID, dateStr, now, pid, appID, envID, dayStart, dayEnd).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO daily_events
			(project_id, application_id, environment_id, stat_date, event_name, dimension, count, success_count, failed_count,
			 unique_installs, sample_size, definition_version, updated_at)
			SELECT ?, ?, ?, ?::date, event_name, 'all', COUNT(*),
				COUNT(*) FILTER (WHERE result = 'success'),
				COUNT(*) FILTER (WHERE result = 'failed'),
				COUNT(DISTINCT COALESCE(anonymous_id::text, subject_ref)),
				COUNT(*) FILTER (WHERE duration_ms IS NOT NULL),
				COALESCE(MAX(event_version), 1), ?
			FROM events
			WHERE project_id = ? AND application_id = ? AND environment_id = ?
			  AND occurred_at >= ? AND occurred_at < ?
			GROUP BY event_name`,
			pid, appID, envID, dateStr, now, pid, appID, envID, dayStart, dayEnd).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO daily_features
			(project_id, application_id, environment_id, stat_date, feature, event_name, installations, sample_size, updated_at)
			SELECT ?, ?, ?, ?::date, event_name, event_name,
				COUNT(DISTINCT COALESCE(anonymous_id::text, subject_ref)), COUNT(*), ?
			FROM events
			WHERE project_id = ? AND application_id = ? AND environment_id = ?
			  AND occurred_at >= ? AND occurred_at < ?
			GROUP BY event_name`,
			pid, appID, envID, dateStr, now, pid, appID, envID, dayStart, dayEnd).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO daily_performance
			(project_id, application_id, environment_id, stat_date, event_name, platform, app_version, duration_ms, result, sample_size)
			SELECT ?, ?, ?, ?::date, event_name, COALESCE(platform,''), COALESCE(app_version,''), duration_ms, COALESCE(result,''), COUNT(*)
			FROM events
			WHERE project_id = ? AND application_id = ? AND environment_id = ?
			  AND occurred_at >= ? AND occurred_at < ?
			  AND duration_ms IS NOT NULL
			GROUP BY event_name, platform, app_version, duration_ms, result`,
			pid, appID, envID, dateStr, pid, appID, envID, dayStart, dayEnd).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO aggregation_watermarks
			(project_id, application_id, environment_id, task_type, last_stat_date, last_run_at, definition_version)
			VALUES (?, ?, ?, 'aggregate_daily', ?::date, ?, 1)
			ON CONFLICT (project_id, application_id, environment_id, task_type)
			DO UPDATE SET last_stat_date = GREATEST(aggregation_watermarks.last_stat_date, EXCLUDED.last_stat_date),
				last_run_at = EXCLUDED.last_run_at, definition_version = EXCLUDED.definition_version`,
			pid, appID, envID, dateStr, now).Error; err != nil {
			return err
		}
		return nil
	})
}

// RunRetention 按分层保留策略清理过期数据，返回各表删除计数。
func RunRetention(db *gorm.DB, now time.Time) (map[string]int64, error) {
	out := map[string]int64{}
	cutoffs := []struct {
		name  string
		query string
		arg   time.Time
	}{
		{"events", `DELETE FROM events WHERE occurred_at < ?`, now.AddDate(0, 0, -90)},
		{"event_dedup", `DELETE FROM event_dedup WHERE expires_at < ?`, now},
		{"sessions", `DELETE FROM sessions WHERE last_activity_at < ?`, now.AddDate(0, 0, -180)},
		{"daily_active", `DELETE FROM daily_active WHERE stat_date < ?::date`, now.AddDate(0, 0, -180)},
		{"quality_daily", `DELETE FROM quality_daily WHERE stat_date < ?::date`, now.AddDate(0, 0, -30)},
		{"audit_logs", `DELETE FROM audit_logs WHERE created_at < ?`, now.AddDate(-1, 0, 0)},
		{"ingest_batches", `DELETE FROM ingest_batches WHERE received_at < ?`, now.AddDate(0, 0, -90)},
		{"dirty_windows_done", `DELETE FROM dirty_windows WHERE status = 'done' AND updated_at < ?`, now.AddDate(0, 0, -7)},
		{"exports", `DELETE FROM exports WHERE status IN ('expired','revoked','failed') AND updated_at < ?`, now.AddDate(0, 0, -7)},
	}
	for _, c := range cutoffs {
		res := db.Exec(c.query, c.arg)
		if res.Error != nil {
			return out, res.Error
		}
		out[c.name] = res.RowsAffected
	}
	return out, nil
}
