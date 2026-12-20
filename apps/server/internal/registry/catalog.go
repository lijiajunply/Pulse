package registry

import (
	"encoding/json"
	"fmt"
	"sync"
)

// Catalog 是 packages/schema/catalog.json 的运行时视图。
type Catalog struct {
	SchemaVersion    int                        `json:"schema_version"`
	CatalogVersion   string                     `json:"catalog_version"`
	SDKNames         []string                   `json:"sdk_names"`
	Platforms        []string                   `json:"platforms"`
	DeviceTypes      []string                   `json:"device_types"`
	Locales          []string                   `json:"locales"`
	EventTypes       []string                   `json:"event_types"`
	EventNamePattern string                     `json:"event_name_pattern"`
	Limits           Limits                     `json:"limits"`
	Enums            map[string][]string        `json:"enums"`
	SharedEvents     map[string]EventDefinition `json:"shared_events"`
	Projects         map[string]ProjectCatalog  `json:"projects"`
}

type Limits struct {
	MaxEventsPerBatch int `json:"max_events_per_batch"`
	MaxEventBytes     int `json:"max_event_bytes"`
	MaxBodyBytes      int `json:"max_body_bytes"`
	MaxProperties     int `json:"max_properties"`
	MaxPastDays       int `json:"max_past_days"`
	MaxFutureSeconds  int `json:"max_future_seconds"`
	MaxDurationMS     int `json:"max_duration_ms"`
}

type ProjectCatalog struct {
	Application string                     `json:"application"`
	Events      map[string]EventDefinition `json:"events"`
}

type EventDefinition struct {
	Version           int                    `json:"version"`
	Type              string                 `json:"type"`
	Description       string                 `json:"description"`
	Sources           []string               `json:"sources"`
	Foreground        bool                   `json:"foreground"`
	Required          []string               `json:"required"`
	Properties        map[string]PropertyDef `json:"properties"`
	RequiredWhen      []RequiredRule         `json:"required_when"`
	SubjectRefRequired bool                  `json:"subject_ref_required"`
}

type PropertyDef struct {
	Type      string `json:"type"`
	EnumRef   string `json:"enum_ref"`
	Ref       string `json:"ref"`
	Min       *int64 `json:"min"`
	Max       *int64 `json:"max"`
	MaxLength int    `json:"max_length"`
}

type RequiredRule struct {
	When     PropertyCondition `json:"when"`
	Required []string          `json:"required"`
}

type PropertyCondition struct {
	Property string `json:"property"`
	Equals   any    `json:"equals"`
}

var (
	catalogOnce sync.Once
	catalogVal  *Catalog
	catalogErr  error
)

// LoadCatalog 解析生成的内嵌 v1 目录。
func LoadCatalog() (*Catalog, error) {
	catalogOnce.Do(func() {
		var c Catalog
		if err := json.Unmarshal(CatalogJSON, &c); err != nil {
			catalogErr = fmt.Errorf("registry: decode catalog: %w", err)
			return
		}
		catalogVal = &c
	})
	return catalogVal, catalogErr
}

// EventsForProject 返回共享事件与指定项目模板事件的合并视图。
func (c *Catalog) EventsForProject(project string) (map[string]EventDefinition, error) {
	p, ok := c.Projects[project]
	if !ok {
		return nil, fmt.Errorf("registry: unknown project template %q", project)
	}
	out := make(map[string]EventDefinition, len(c.SharedEvents)+len(p.Events))
	for k, v := range c.SharedEvents {
		out[k] = v
	}
	for k, v := range p.Events {
		out[k] = v
	}
	return out, nil
}

// EnumValues 返回枚举值集合。
func (c *Catalog) EnumValues(name string) map[string]struct{} {
	vals := c.Enums[name]
	set := make(map[string]struct{}, len(vals))
	for _, v := range vals {
		set[v] = struct{}{}
	}
	return set
}
