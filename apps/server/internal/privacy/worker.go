package privacy

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"pulse/apps/server/internal/storage"
)

// ProcessDeletions 推进删除状态机：requested/verified → blocked → purging → recomputing → completed。
// 先阻断写入，再清理热数据与可关联派生数据；最终保留防复活清单与审计。
func ProcessDeletions(db *gorm.DB) (int, error) {
	var pending []storage.DeletionRequest
	if err := db.Where("status IN ?", []string{"requested", "verified", "blocked", "purging", "recomputing"}).
		Order("requested_at ASC").Limit(100).Find(&pending).Error; err != nil {
		return 0, err
	}
	processed := 0
	for i := range pending {
		advanced := false
		for stage := 0; stage < 6; stage++ {
			if pending[i].Status == "completed" || pending[i].Status == "failed" {
				break
			}
			ok, err := processOneDeletion(db, &pending[i])
			if err != nil {
				code := "deletion_failed"
				now := time.Now().UTC()
				_ = db.Model(&storage.DeletionRequest{}).Where("id = ?", pending[i].ID).
					Updates(map[string]any{"last_error": code, "updated_at": now}).Error
				advanced = false
				break
			}
			if ok {
				advanced = true
			}
		}
		if advanced {
			processed++
		}
	}
	return processed, nil
}

func processOneDeletion(db *gorm.DB, req *storage.DeletionRequest) (bool, error) {
	// 1. 封锁写入：安装标记 pending_deletion，删除调用方在写入前检查删除表。
	if req.Status == "requested" || req.Status == "verified" {
		now := time.Now().UTC()
		err := db.Transaction(func(tx *gorm.DB) error {
			if req.AnonymousID != nil {
				if err := tx.Model(&storage.Installation{}).
					Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?",
						req.ProjectID, req.ApplicationID, req.EnvironmentID, *req.AnonymousID).
					Update("status", "pending_deletion").Error; err != nil {
					return err
				}
			}
			updates := map[string]any{"status": "blocked", "updated_at": now}
			if req.VerifiedAt == nil {
				updates["verified_at"] = now
			}
			return tx.Model(&storage.DeletionRequest{}).Where("id = ? AND status IN ?", req.ID, []string{"requested", "verified"}).Updates(updates).Error
		})
		if err != nil {
			return false, err
		}
		req.Status = "blocked"
	}

	// 2. 清理热库事件、会话、派生按主体表。
	if req.Status == "blocked" {
		now := time.Now().UTC()
		err := db.Transaction(func(tx *gorm.DB) error {
			scope := tx.Where("project_id = ? AND application_id = ? AND environment_id = ?", req.ProjectID, req.ApplicationID, req.EnvironmentID)
			if req.AnonymousID != nil {
				if err := scope.Session(&gorm.Session{}).Where("anonymous_id = ?", *req.AnonymousID).Delete(&storage.Event{}).Error; err != nil {
					return err
				}
				if err := scope.Session(&gorm.Session{}).Where("anonymous_id = ?", *req.AnonymousID).Delete(&storage.SessionRecord{}).Error; err != nil {
					return err
				}
				if err := scope.Session(&gorm.Session{}).Where("anonymous_id = ?", *req.AnonymousID).Delete(&storage.DailyActive{}).Error; err != nil {
					return err
				}
				if err := tx.Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?",
					req.ProjectID, req.ApplicationID, req.EnvironmentID, *req.AnonymousID).
					Delete(&storage.PersonIdentity{}).Error; err != nil {
					return err
				}
				if err := tx.Model(&storage.Installation{}).
					Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?",
						req.ProjectID, req.ApplicationID, req.EnvironmentID, *req.AnonymousID).
					Update("status", "deleted").Error; err != nil {
					return err
				}
			}
			if req.SubjectRef != nil {
				if err := scope.Session(&gorm.Session{}).Where("subject_ref = ?", *req.SubjectRef).Delete(&storage.Event{}).Error; err != nil {
					return err
				}
				if err := tx.Exec(`DELETE FROM person_identities pi USING persons p
					WHERE pi.person_id = p.id AND p.project_id = ? AND p.environment_id = ? AND p.subject_ref = ?`,
					req.ProjectID, req.EnvironmentID, *req.SubjectRef).Error; err != nil {
					return err
				}
				if err := tx.Where("project_id = ? AND environment_id = ? AND subject_ref = ?",
					req.ProjectID, req.EnvironmentID, *req.SubjectRef).Delete(&storage.Person{}).Error; err != nil {
					return err
				}
			}
			return tx.Model(&storage.DeletionRequest{}).Where("id = ? AND status = ?", req.ID, "blocked").
				Updates(map[string]any{"status": "purging", "updated_at": now}).Error
		})
		if err != nil {
			return false, err
		}
		req.Status = "purging"
	}

	// 3. 派生重算：标记受影响日期脏窗口并刷新基础聚合（此处清除按主体缓存并推进。
	if req.Status == "purging" {
		now := time.Now().UTC()
		err := db.Transaction(func(tx *gorm.DB) error {
			// 删除关联日活后由聚合任务重算；清理可能残留的每日功能/活跃派生计数。
			if req.AnonymousID != nil {
				if err := tx.Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?",
					req.ProjectID, req.ApplicationID, req.EnvironmentID, *req.AnonymousID).
					Delete(&storage.DailyActive{}).Error; err != nil {
					return err
				}
			}
			return tx.Model(&storage.DeletionRequest{}).Where("id = ? AND status = ?", req.ID, "purging").
				Updates(map[string]any{"status": "recomputing", "updated_at": now}).Error
		})
		if err != nil {
			return false, err
		}
		req.Status = "recomputing"
	}

	// 4. 完成：保留防复活清单（删除请求行）与安装已删除标记。
	if req.Status == "recomputing" {
		now := time.Now().UTC()
		res := db.Model(&storage.DeletionRequest{}).Where("id = ? AND status = ?", req.ID, "recomputing").
			Updates(map[string]any{"status": "completed", "completed_at": now, "updated_at": now})
		if res.Error != nil {
			return false, res.Error
		}
		if res.RowsAffected == 0 {
			return false, errors.New("state conflict")
		}
		req.Status = "completed"
		req.CompletedAt = &now
	}
	return true, nil
}

// ReplayDeletionBlocklist 在备份恢复后重新阻断已完成的删除主体，防止数据复活。
func ReplayDeletionBlocklist(db *gorm.DB) (int, error) {
	var rows []storage.DeletionRequest
	if err := db.Where("status IN ?", []string{"verified", "blocked", "purging", "recomputing", "completed"}).Find(&rows).Error; err != nil {
		return 0, err
	}
	count := 0
	for _, r := range rows {
		if r.AnonymousID != nil {
			// 清除恢复快照中可能重新出现的旧主体数据。
			scope := db.Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?",
				r.ProjectID, r.ApplicationID, r.EnvironmentID, *r.AnonymousID)
			if err := scope.Session(&gorm.Session{}).Delete(&storage.Event{}).Error; err != nil {
				return count, fmt.Errorf("replay purge events: %w", err)
			}
			if err := db.Model(&storage.Installation{}).
				Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?",
					r.ProjectID, r.ApplicationID, r.EnvironmentID, *r.AnonymousID).
				Update("status", "deleted").Error; err != nil {
				return count, err
			}
			count++
		}
	}
	return count, nil
}
