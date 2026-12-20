package storage

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

var (
	ErrKeyInvalid = errors.New("invalid key")
	ErrKeyRevoked = errors.New("revoked key")
	ErrKeyExpired = errors.New("expired key")
	ErrKeyScope   = errors.New("project disabled")
)

// LookupAPIKey 根据 X-Pulse-Key 解析不可变范围并校验状态、来源类别与项目状态。
// 明文 Key 不入库，仅存 SHA-256 摘要；比较使用常量时间。
func LookupAPIKey(db *gorm.DB, presented string, allowedKind string) (*APIKey, error) {
	presented = strings.TrimSpace(presented)
	parts := strings.SplitN(presented, ".", 2)
	if len(parts) != 2 || len(parts[1]) < 16 {
		return nil, ErrKeyInvalid
	}
	prefixParts := strings.Split(parts[0], "_")
	if len(prefixParts) != 3 || prefixParts[0] != "pk" {
		return nil, ErrKeyInvalid
	}
	kind := prefixParts[1]
	prefix := prefixParts[2]
	if kind != "client" && kind != "server" {
		return nil, ErrKeyInvalid
	}
	if allowedKind != "" && kind != allowedKind {
		return nil, ErrKeyInvalid
	}
	var key APIKey
	if err := db.Where("prefix = ? AND kind = ?", prefix, kind).First(&key).Error; err != nil {
		return nil, ErrKeyInvalid
	}
	sum := sha256.Sum256([]byte(presented))
	expected, err := hex.DecodeString(key.KeyHash)
	if err != nil || subtle.ConstantTimeCompare(sum[:], expected) != 1 {
		return nil, ErrKeyInvalid
	}
	if key.RevokedAt != nil {
		return nil, ErrKeyRevoked
	}
	if key.ExpiresAt != nil && key.ExpiresAt.Before(time.Now().UTC()) {
		return nil, ErrKeyExpired
	}
	var project Project
	if err := db.Where("id = ?", key.ProjectID).First(&project).Error; err != nil {
		return nil, ErrKeyScope
	}
	if project.Status != "active" {
		return nil, ErrKeyScope
	}
	return &key, nil
}
