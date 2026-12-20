package privacy

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"pulse/apps/server/internal/storage"
)

// ManifestEntry 是独立删除清单条目：用于备份恢复后重放删除，不含回执明文凭证。
type ManifestEntry struct {
	ProjectID     uuid.UUID  `json:"project_id"`
	ApplicationID uuid.UUID  `json:"application_id"`
	EnvironmentID uuid.UUID  `json:"environment_id"`
	AnonymousID   *uuid.UUID `json:"anonymous_id,omitempty"`
	SubjectRef    *string    `json:"subject_ref,omitempty"`
	ReceiptHash   string     `json:"receipt_hash"`
	Status        string     `json:"status"`
	RequestedAt   time.Time  `json:"requested_at"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
}

// ExportDeletionManifest 导出已完成或进行中的主体删除清单，供与数据库备份分开保存与恢复重放。
func ExportDeletionManifest(db *gorm.DB) ([]ManifestEntry, error) {
	var rows []storage.DeletionRequest
	if err := db.Where("status IN ?", []string{"verified", "blocked", "purging", "recomputing", "completed"}).
		Order("requested_at ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]ManifestEntry, 0, len(rows))
	for _, r := range rows {
		out = append(out, ManifestEntry{
			ProjectID: r.ProjectID, ApplicationID: r.ApplicationID, EnvironmentID: r.EnvironmentID,
			AnonymousID: r.AnonymousID, SubjectRef: r.SubjectRef, ReceiptHash: r.ReceiptHash,
			Status: r.Status, RequestedAt: r.RequestedAt, CompletedAt: r.CompletedAt,
		})
	}
	return out, nil
}

// ReplayDeletionManifest 在恢复的数据库上重放独立删除清单：恢复删除拦截记录并清理热库数据，
// 防止备份时间点早于删除完成时主体数据复活。
func ReplayDeletionManifest(db *gorm.DB, entries []ManifestEntry) (int, error) {
	if len(entries) == 0 {
		return 0, nil
	}
	count := 0
	err := db.Transaction(func(tx *gorm.DB) error {
		for i := range entries {
			e := &entries[i]
			if e.ProjectID == uuid.Nil || e.ApplicationID == uuid.Nil || e.EnvironmentID == uuid.Nil {
				return errors.New("manifest entry missing scope")
			}
			if e.AnonymousID == nil && (e.SubjectRef == nil || *e.SubjectRef == "") {
				return errors.New("manifest entry missing subject")
			}
			receiptHash := e.ReceiptHash
			if receiptHash == "" {
				receiptHash = "manifest:" + uuid.NewString()
			}
			now := time.Now().UTC()
			status := "completed"
			if e.Status != "" {
				status = e.Status
			}
			completedAt := e.CompletedAt
			if completedAt == nil && status == "completed" {
				completedAt = &now
			}
			var existing storage.DeletionRequest
			err := tx.Where("receipt_hash = ?", receiptHash).First(&existing).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				row := storage.DeletionRequest{
					ID: uuid.New(), ProjectID: e.ProjectID, ApplicationID: e.ApplicationID,
					EnvironmentID: e.EnvironmentID, AnonymousID: e.AnonymousID, SubjectRef: e.SubjectRef,
					Status: "completed", ReceiptHash: receiptHash, RequestedAt: e.RequestedAt,
					VerifiedAt: &now, CompletedAt: completedAt, UpdatedAt: now,
				}
				if e.RequestedAt.IsZero() {
					row.RequestedAt = now
				}
				if status != "completed" {
					row.Status = "completed"
				}
				if err := tx.Create(&row).Error; err != nil {
					return err
				}
			} else if err != nil {
				return err
			} else {
				_ = tx.Model(&storage.DeletionRequest{}).Where("id = ?", existing.ID).
					Updates(map[string]any{"status": "completed", "completed_at": completedAt, "updated_at": now}).Error
			}
			if e.AnonymousID != nil {
				scope := tx.Where("project_id = ? AND application_id = ? AND environment_id = ?",
					e.ProjectID, e.ApplicationID, e.EnvironmentID)
				if err := scope.Session(&gorm.Session{}).Where("anonymous_id = ?", *e.AnonymousID).Delete(&storage.Event{}).Error; err != nil {
					return err
				}
				if err := tx.Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?",
					e.ProjectID, e.ApplicationID, e.EnvironmentID, *e.AnonymousID).
					Delete(&storage.SessionRecord{}).Error; err != nil {
					return err
				}
				if err := tx.Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?",
					e.ProjectID, e.ApplicationID, e.EnvironmentID, *e.AnonymousID).
					Delete(&storage.DailyActive{}).Error; err != nil {
					return err
				}
				if err := tx.Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?",
					e.ProjectID, e.ApplicationID, e.EnvironmentID, *e.AnonymousID).
					Delete(&storage.PersonIdentity{}).Error; err != nil {
					return err
				}
				if err := tx.Model(&storage.Installation{}).
					Where("project_id = ? AND application_id = ? AND environment_id = ? AND anonymous_id = ?",
						e.ProjectID, e.ApplicationID, e.EnvironmentID, *e.AnonymousID).
					Update("status", "deleted").Error; err != nil {
					return err
				}
			}
			if e.SubjectRef != nil && *e.SubjectRef != "" {
				if err := tx.Where("project_id = ? AND environment_id = ? AND subject_ref = ?",
					e.ProjectID, e.EnvironmentID, *e.SubjectRef).Delete(&storage.Event{}).Error; err != nil {
					return err
				}
				if err := tx.Exec(`DELETE FROM person_identities pi USING persons p
					WHERE pi.person_id = p.id AND p.project_id = ? AND p.environment_id = ? AND p.subject_ref = ?`,
					e.ProjectID, e.EnvironmentID, *e.SubjectRef).Error; err != nil {
					return err
				}
				if err := tx.Where("project_id = ? AND environment_id = ? AND subject_ref = ?",
					e.ProjectID, e.EnvironmentID, *e.SubjectRef).Delete(&storage.Person{}).Error; err != nil {
					return err
				}
			}
			count++
		}
		return nil
	})
	return count, err
}

// VerifyNoResurrectedSubjects 校验恢复库中不存在仍与删除清单匹配的事件/活跃数据。
func VerifyNoResurrectedSubjects(db *gorm.DB) (int64, error) {
	var total int64
	var rows []storage.DeletionRequest
	if err := db.Where("status IN ?", []string{"completed", "recomputing", "purging", "blocked", "verified"}).Find(&rows).Error; err != nil {
		return 0, err
	}
	for _, r := range rows {
		var n int64
		q := db.Model(&storage.Event{}).Where("project_id = ? AND application_id = ? AND environment_id = ?",
			r.ProjectID, r.ApplicationID, r.EnvironmentID)
		if r.AnonymousID != nil {
			q = q.Where("anonymous_id = ?", *r.AnonymousID)
		} else if r.SubjectRef != nil {
			q = q.Where("subject_ref = ?", *r.SubjectRef)
		} else {
			continue
		}
		if err := q.Count(&n).Error; err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

// SetRecoveryPending 设置恢复闸门：待删除重放验证前禁止服务报告就绪。
func SetRecoveryPending(db *gorm.DB, pending bool) error {
	payload, _ := json.Marshal(map[string]bool{"required": pending})
	return db.Exec(`INSERT INTO system_state (key, value, updated_at)
		VALUES ('recovery_required', ?::jsonb, now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, string(payload)).Error
}

// RecoveryPending 查询恢复闸门；表或记录不存在视为未阻塞。
func RecoveryPending(db *gorm.DB) bool {
	var raw string
	err := db.Raw(`SELECT value::text FROM system_state WHERE key = 'recovery_required'`).Scan(&raw).Error
	if err != nil || raw == "" {
		return false
	}
	var doc struct {
		Required bool `json:"required"`
	}
	if json.Unmarshal([]byte(raw), &doc) != nil {
		return false
	}
	return doc.Required
}

// ManifestJSON 序列化清单，禁止包含明文回执凭证。
func ManifestJSON(entries []ManifestEntry) ([]byte, error) {
	if entries == nil {
		entries = []ManifestEntry{}
	}
	b, err := json.MarshalIndent(map[string]any{
		"version": 1, "exported_at": time.Now().UTC().Format(time.RFC3339), "entries": entries,
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// ParseManifest 解析删除清单文件并校验版本。
func ParseManifest(raw []byte) ([]ManifestEntry, error) {
	var doc struct {
		Version int             `json:"version"`
		Entries []ManifestEntry `json:"entries"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	if doc.Version != 1 {
		return nil, fmt.Errorf("unsupported manifest version %d", doc.Version)
	}
	return doc.Entries, nil
}
