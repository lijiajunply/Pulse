package registry

import (
	"encoding/json"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"pulse/apps/server/internal/storage"
)

// LoadProjectDefinitions 读取项目事件定义（含历史版本与停用/退役状态）供校验器使用。
func LoadProjectDefinitions(db *gorm.DB, projectID uuid.UUID) (map[string]map[int]EventDefinition, map[string]bool, error) {
	var rows []storage.EventDefinition
	if err := db.Where("project_id = ? AND status IN ('published','disabled','retired')", projectID).Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	versions := make(map[string]map[int]EventDefinition)
	disabled := make(map[string]bool)
	for _, row := range rows {
		var props map[string]PropertyDef
		if err := json.Unmarshal(row.Properties, &props); err != nil {
			return nil, nil, err
		}
		var rules []RequiredRule
		_ = json.Unmarshal(row.RequiredWhen, &rules)
		def := EventDefinition{
			Version: row.EventVersion, Type: row.EventType, Description: row.Description,
			Sources: []string(row.Sources), Foreground: row.Foreground, Required: []string(row.RequiredProperties),
			Properties: props, RequiredWhen: rules, SubjectRefRequired: row.SubjectRefRequired,
		}
		if versions[row.EventName] == nil {
			versions[row.EventName] = make(map[int]EventDefinition)
		}
		versions[row.EventName][row.EventVersion] = def
		if row.Status != "published" {
			disabled[row.EventName+"@"+itoa(row.EventVersion)] = true
		}
	}
	return versions, disabled, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
