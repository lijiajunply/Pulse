package storage

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// JSON 是 jsonb / JSON 列的通用扫描与序列化类型。
type JSON []byte

func (j JSON) Value() (driver.Value, error) {
	if len(j) == 0 {
		return "{}", nil
	}
	return string(j), nil
}

func (j *JSON) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*j = nil
	case []byte:
		*j = append((*j)[:0], v...)
	case string:
		*j = JSON(v)
	default:
		return fmt.Errorf("storage.JSON: unsupported scan type %T", src)
	}
	return nil
}

func (j JSON) MarshalJSON() ([]byte, error) {
	if len(j) == 0 {
		return []byte("null"), nil
	}
	return j, nil
}

func (j *JSON) UnmarshalJSON(b []byte) error {
	*j = append((*j)[:0], b...)
	return nil
}

// StringArray 映射 PostgreSQL text[] 列。
type StringArray []string

func (a StringArray) Value() (driver.Value, error) {
	b, err := json.Marshal([]string(a))
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

func (a *StringArray) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*a = nil
		return nil
	case []byte:
		return a.scanBytes(v)
	case string:
		return a.scanBytes([]byte(v))
	default:
		return fmt.Errorf("storage.StringArray: unsupported scan type %T", src)
	}
}

func (a *StringArray) scanBytes(b []byte) error {
	if len(b) == 0 {
		*a = nil
		return nil
	}
	// PostgreSQL text[] 文本格式：{"client","server"}
	if b[0] == '{' {
		s := string(b)
		if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
			return fmt.Errorf("storage.StringArray: malformed array")
		}
		inner := s[1 : len(s)-1]
		if inner == "" {
			*a = []string{}
			return nil
		}
		var out []string
		var cur []byte
		inQuote := false
		escaped := false
		for i := 0; i < len(inner); i++ {
			ch := inner[i]
			if escaped {
				cur = append(cur, ch)
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inQuote = !inQuote
				continue
			}
			if ch == ',' && !inQuote {
				out = append(out, string(cur))
				cur = cur[:0]
				continue
			}
			cur = append(cur, ch)
		}
		out = append(out, string(cur))
		*a = out
		return nil
	}
	var vals []string
	if err := json.Unmarshal(b, &vals); err != nil {
		return fmt.Errorf("storage.StringArray: %w", err)
	}
	*a = vals
	return nil
}


type Workspace struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	Name      string    `json:"name"`
	Slug      string    `json:"slug"`
	CreatedAt time.Time `json:"created_at"`
}

type Account struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
	CreatedAt   time.Time `json:"created_at"`
}

type WorkspaceMember struct {
	WorkspaceID uuid.UUID `gorm:"type:uuid;primaryKey" json:"workspace_id"`
	AccountID   uuid.UUID `gorm:"type:uuid;primaryKey" json:"account_id"`
	Role        string    `json:"role"`
	CreatedAt   time.Time `json:"created_at"`
}

type Project struct {
	ID              uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	WorkspaceID     uuid.UUID `gorm:"type:uuid;index" json:"workspace_id"`
	Name            string    `json:"name"`
	Slug            string    `json:"slug"`
	Template        string    `json:"template"`
	CatalogTemplate string    `json:"catalog_template"`
	Timezone        string    `json:"timezone"`
	IdentityMode    string    `json:"identity_mode"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type ProjectMember struct {
	ProjectID uuid.UUID `gorm:"type:uuid;primaryKey" json:"project_id"`
	AccountID uuid.UUID `gorm:"type:uuid;primaryKey" json:"account_id"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

type Application struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID uuid.UUID `gorm:"type:uuid;index" json:"project_id"`
	Name      string    `json:"name"`
	Slug      string    `json:"slug"`
	Platform  string    `json:"platform"`
	CreatedAt time.Time `json:"created_at"`
}

type Environment struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID uuid.UUID `gorm:"type:uuid;index" json:"project_id"`
	Name      string    `json:"name"`
	Slug      string    `json:"slug"`
	IsDefault bool      `json:"is_default"`
	CreatedAt time.Time `json:"created_at"`
}

type ApplicationEnvironment struct {
	ApplicationID uuid.UUID `gorm:"type:uuid;primaryKey" json:"application_id"`
	EnvironmentID uuid.UUID `gorm:"type:uuid;primaryKey" json:"environment_id"`
	ProjectID     uuid.UUID `gorm:"type:uuid" json:"project_id"`
	CreatedAt     time.Time `json:"created_at"`
}

func (ApplicationEnvironment) TableName() string { return "application_environments" }

type APIKey struct {
	ID            uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID     uuid.UUID  `gorm:"type:uuid;index" json:"project_id"`
	ApplicationID uuid.UUID  `gorm:"type:uuid" json:"application_id"`
	EnvironmentID uuid.UUID  `gorm:"type:uuid" json:"environment_id"`
	Kind          string     `json:"kind"`
	Prefix        string     `json:"prefix"`
	KeyHash       string     `json:"-"`
	Name          string     `json:"name"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
	CreatedBy     *uuid.UUID `gorm:"type:uuid" json:"created_by,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

type EventDefinition struct {
	ID                 uuid.UUID      `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID          uuid.UUID      `gorm:"type:uuid;index" json:"project_id"`
	EventName          string         `json:"event_name"`
	EventVersion       int            `json:"event_version"`
	EventType          string         `json:"event_type"`
	Description        string         `json:"description"`
	TriggerNote        string         `json:"trigger_note"`
	Sources            StringArray `gorm:"type:text[]" json:"sources"`
	RequiredProperties StringArray `gorm:"type:text[]" json:"required_properties"`
	Properties         JSON `gorm:"type:jsonb" json:"properties"`
	RequiredWhen       JSON `gorm:"type:jsonb" json:"required_when"`
	Foreground         bool           `json:"foreground"`
	SubjectRefRequired bool           `json:"subject_ref_required"`
	Status             string         `json:"status"`
	CreatedAt          time.Time      `json:"created_at"`
	PublishedAt        *time.Time     `json:"published_at,omitempty"`
}

type PropertyDefinition struct {
	ID           uuid.UUID      `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID    uuid.UUID      `gorm:"type:uuid" json:"project_id"`
	EventName    string         `json:"event_name"`
	EventVersion int            `json:"event_version"`
	Name         string         `json:"name"`
	Type         string         `json:"type"`
	EnumRef      *string        `json:"enum_ref,omitempty"`
	Required     bool           `json:"required"`
	Constraints  JSON `gorm:"type:jsonb" json:"constraints"`
	Description  string         `json:"description"`
}

type ConfigDraft struct {
	ProjectID     uuid.UUID      `gorm:"type:uuid;primaryKey" json:"project_id"`
	ApplicationID uuid.UUID      `gorm:"type:uuid;primaryKey" json:"application_id"`
	EnvironmentID uuid.UUID      `gorm:"type:uuid;primaryKey" json:"environment_id"`
	Revision      int            `json:"revision"`
	Snapshot      JSON `gorm:"type:jsonb" json:"snapshot"`
	UpdatedBy     *uuid.UUID     `gorm:"type:uuid" json:"updated_by,omitempty"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

type ConfigVersion struct {
	ID               uuid.UUID      `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID        uuid.UUID      `gorm:"type:uuid" json:"project_id"`
	ApplicationID    uuid.UUID      `gorm:"type:uuid" json:"application_id"`
	EnvironmentID    uuid.UUID      `gorm:"type:uuid" json:"environment_id"`
	Revision         int            `json:"revision"`
	ParentRevision   *int           `json:"parent_revision,omitempty"`
	Snapshot         JSON `gorm:"type:jsonb" json:"snapshot"`
	SchemaDigest     string         `json:"schema_digest"`
	EffectiveAt      time.Time      `json:"effective_at"`
	AuthorAccountID  *uuid.UUID     `gorm:"type:uuid" json:"author_account_id,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
}

type Installation struct {
	ID              uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID       uuid.UUID `gorm:"type:uuid" json:"project_id"`
	ApplicationID   uuid.UUID `gorm:"type:uuid" json:"application_id"`
	EnvironmentID   uuid.UUID `gorm:"type:uuid" json:"environment_id"`
	AnonymousID     uuid.UUID `gorm:"type:uuid" json:"anonymous_id"`
	DeleteTokenHash string    `json:"-"`
	Status          string    `json:"status"`
	FirstSeenAt     time.Time `json:"first_seen_at"`
	LastSeenAt      time.Time `json:"last_seen_at"`
	CreatedAt       time.Time `json:"created_at"`
}

type Event struct {
	InternalID   int64          `gorm:"column:internal_id;primaryKey" json:"internal_id"`
	OccurredAt   time.Time      `gorm:"primaryKey" json:"occurred_at"`
	ProjectID    uuid.UUID      `gorm:"type:uuid" json:"project_id"`
	ApplicationID uuid.UUID     `gorm:"type:uuid" json:"application_id"`
	EnvironmentID uuid.UUID     `gorm:"type:uuid" json:"environment_id"`
	Source       string         `json:"source"`
	EventID      uuid.UUID      `gorm:"type:uuid" json:"event_id"`
	EventName    string         `json:"event_name"`
	EventVersion int            `json:"event_version"`
	EventType    string         `json:"event_type"`
	ReceivedAt   time.Time      `json:"received_at"`
	AnonymousID  *uuid.UUID     `gorm:"type:uuid" json:"anonymous_id,omitempty"`
	SubjectRef   *string        `json:"subject_ref,omitempty"`
	SessionID    *uuid.UUID     `gorm:"type:uuid" json:"session_id,omitempty"`
	Sequence     *int64         `json:"sequence,omitempty"`
	AppVersion   string         `json:"app_version"`
	AppBuild     string         `json:"app_build"`
	Platform     string         `json:"platform"`
	SDKName      string         `json:"sdk_name"`
	SDKVersion   string         `json:"sdk_version"`
	ConfigVersion *int          `json:"config_version,omitempty"`
	Properties   JSON `gorm:"type:jsonb" json:"properties"`
	Context      JSON `gorm:"type:jsonb" json:"context"`
	Digest       string         `json:"digest"`
	Result       *string        `json:"result,omitempty"`
	DurationMS   *int           `json:"duration_ms,omitempty"`
}

func (Event) TableName() string { return "events" }

func (EventDedup) TableName() string { return "event_dedup" }

type EventDedup struct {
	ProjectID     uuid.UUID `gorm:"type:uuid;primaryKey" json:"project_id"`
	ApplicationID uuid.UUID `gorm:"type:uuid;primaryKey" json:"application_id"`
	EnvironmentID uuid.UUID `gorm:"type:uuid;primaryKey" json:"environment_id"`
	EventID       uuid.UUID `gorm:"type:uuid;primaryKey" json:"event_id"`
	Digest        string    `json:"digest"`
	ExpiresAt     time.Time `json:"expires_at"`
	CreatedAt     time.Time `json:"created_at"`
}

type SessionRecord struct {
	ID                    uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID             uuid.UUID  `gorm:"type:uuid" json:"project_id"`
	ApplicationID         uuid.UUID  `gorm:"type:uuid" json:"application_id"`
	EnvironmentID         uuid.UUID  `gorm:"type:uuid" json:"environment_id"`
	AnonymousID           uuid.UUID  `gorm:"type:uuid" json:"anonymous_id"`
	SessionID             uuid.UUID  `gorm:"type:uuid" json:"session_id"`
	StartedAt             time.Time  `json:"started_at"`
	LastActivityAt        time.Time  `json:"last_activity_at"`
	EndedAt               *time.Time `json:"ended_at,omitempty"`
	EntrySource           *string    `json:"entry_source,omitempty"`
	LastScreen            *string    `json:"last_screen,omitempty"`
	ForegroundDurationMS  int64      `json:"foreground_duration_ms"`
	Valid                 bool       `json:"valid"`
}

func (SessionRecord) TableName() string { return "sessions" }

type DirtyWindow struct {
	ID            int64      `gorm:"primaryKey" json:"id"`
	ProjectID     uuid.UUID  `gorm:"type:uuid" json:"project_id"`
	ApplicationID uuid.UUID  `gorm:"type:uuid" json:"application_id"`
	EnvironmentID uuid.UUID  `gorm:"type:uuid" json:"environment_id"`
	StatDate      time.Time  `gorm:"type:date" json:"stat_date"`
	TaskType      string     `json:"task_type"`
	SubjectKey    string     `json:"subject_key"`
	Generation    int64      `json:"generation"`
	Status        string     `json:"status"`
	LeaseUntil    *time.Time `json:"lease_until,omitempty"`
	LastErrorCode *string    `json:"last_error_code,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func (DailyActive) TableName() string { return "daily_active" }

type DailyActive struct {
	ProjectID     uuid.UUID `gorm:"type:uuid;primaryKey"`
	ApplicationID uuid.UUID `gorm:"type:uuid;primaryKey"`
	EnvironmentID uuid.UUID `gorm:"type:uuid;primaryKey"`
	StatDate      time.Time `gorm:"type:date;primaryKey"`
	AnonymousID   uuid.UUID `gorm:"type:uuid;primaryKey"`
	Platform      string
	AppVersion    string
	UpdatedAt     time.Time
}

type DailyEvent struct {
	ProjectID          uuid.UUID `gorm:"type:uuid;primaryKey"`
	ApplicationID      uuid.UUID `gorm:"type:uuid;primaryKey"`
	EnvironmentID      uuid.UUID `gorm:"type:uuid;primaryKey"`
	StatDate           time.Time `gorm:"type:date;primaryKey"`
	EventName          string    `gorm:"primaryKey"`
	Dimension          string    `gorm:"primaryKey"`
	Count              int64
	UniqueInstalls     int64
	SuccessCount       int64
	FailedCount        int64
	SampleSize         int64
	DefinitionVersion  int
	UpdatedAt          time.Time
}

type AggregationWatermark struct {
	ProjectID         uuid.UUID `gorm:"type:uuid;primaryKey"`
	ApplicationID     uuid.UUID `gorm:"type:uuid;primaryKey"`
	EnvironmentID     uuid.UUID `gorm:"type:uuid;primaryKey"`
	TaskType          string    `gorm:"primaryKey"`
	LastStatDate      time.Time `gorm:"type:date"`
	LastRunAt         time.Time
	DefinitionVersion int
}

func (QualityDaily) TableName() string { return "quality_daily" }

type QualityDaily struct {
	ProjectID     uuid.UUID `gorm:"type:uuid;primaryKey"`
	ApplicationID uuid.UUID `gorm:"type:uuid;primaryKey"`
	EnvironmentID uuid.UUID `gorm:"type:uuid;primaryKey"`
	StatDate      time.Time `gorm:"type:date;primaryKey"`
	Reason        string    `gorm:"primaryKey"`
	Field         string    `gorm:"primaryKey"`
	Count         int64
	UpdatedAt     time.Time
}

type AuditLog struct {
	ID             int64          `gorm:"primaryKey" json:"id"`
	WorkspaceID    *uuid.UUID     `gorm:"type:uuid" json:"workspace_id,omitempty"`
	ProjectID      *uuid.UUID     `gorm:"type:uuid" json:"project_id,omitempty"`
	ActorAccountID *uuid.UUID     `gorm:"type:uuid" json:"actor_account_id,omitempty"`
	Action         string         `json:"action"`
	TargetType     string         `json:"target_type"`
	TargetID       string         `json:"target_id"`
	EnvironmentID  *uuid.UUID     `gorm:"type:uuid" json:"environment_id,omitempty"`
	Result         string         `json:"result"`
	Metadata       JSON `gorm:"type:jsonb" json:"metadata"`
	CreatedAt      time.Time      `json:"created_at"`
}

type DeletionRequest struct {
	ID                uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID         uuid.UUID  `gorm:"type:uuid" json:"project_id"`
	ApplicationID     uuid.UUID  `gorm:"type:uuid" json:"application_id"`
	EnvironmentID     uuid.UUID  `gorm:"type:uuid" json:"environment_id"`
	AnonymousID       *uuid.UUID `gorm:"type:uuid" json:"anonymous_id,omitempty"`
	SubjectRef        *string    `json:"subject_ref,omitempty"`
	Status            string     `json:"status"`
	ReceiptHash       string     `json:"-"`
	DeleteTokenHash   *string    `json:"-"`
	DeleteTokenCipher *string    `json:"-"`
	RequestedAt       time.Time  `json:"requested_at"`
	VerifiedAt        *time.Time `json:"verified_at,omitempty"`
	CompletedAt       *time.Time `json:"completed_at,omitempty"`
	UpdatedAt         time.Time  `json:"updated_at"`
	LastError         *string    `json:"last_error,omitempty"`
}

type IngestBatch struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	ProjectID     uuid.UUID `gorm:"type:uuid"`
	ApplicationID uuid.UUID `gorm:"type:uuid"`
	EnvironmentID uuid.UUID `gorm:"type:uuid"`
	Source        string
	InputCount    int
	Accepted      int
	Duplicated    int
	Rejected      int
	ReceivedAt    time.Time
}

func (IngestBatch) TableName() string { return "ingest_batches" }

type IdentityLinkRequest struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID     uuid.UUID `gorm:"type:uuid" json:"project_id"`
	ApplicationID uuid.UUID `gorm:"type:uuid" json:"application_id"`
	EnvironmentID uuid.UUID `gorm:"type:uuid" json:"environment_id"`
	RequestID     uuid.UUID `gorm:"type:uuid" json:"request_id"`
	Kind          string    `json:"kind"`
	SubjectRef    string    `json:"subject_ref"`
	AnonymousID   uuid.UUID `gorm:"type:uuid" json:"anonymous_id"`
	EffectiveAt   time.Time `json:"effective_at"`
	CreatedAt     time.Time `json:"created_at"`
}

type Person struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID     uuid.UUID `gorm:"type:uuid" json:"project_id"`
	EnvironmentID uuid.UUID `gorm:"type:uuid" json:"environment_id"`
	SubjectRef    string    `json:"subject_ref"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type PersonIdentity struct {
	ID            uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	PersonID      uuid.UUID  `gorm:"type:uuid" json:"person_id"`
	ProjectID     uuid.UUID  `gorm:"type:uuid" json:"project_id"`
	ApplicationID uuid.UUID  `gorm:"type:uuid" json:"application_id"`
	EnvironmentID uuid.UUID  `gorm:"type:uuid" json:"environment_id"`
	AnonymousID   uuid.UUID  `gorm:"type:uuid" json:"anonymous_id"`
	ValidFrom     time.Time  `json:"valid_from"`
	ValidTo       *time.Time `json:"valid_to,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

type TrustedFact struct {
	ProjectID     uuid.UUID `gorm:"type:uuid;primaryKey"`
	ApplicationID uuid.UUID `gorm:"type:uuid;primaryKey"`
	EnvironmentID uuid.UUID `gorm:"type:uuid;primaryKey"`
	FactType      string    `gorm:"primaryKey"`
	OperationID   uuid.UUID `gorm:"type:uuid;primaryKey"`
	EventID       uuid.UUID `gorm:"type:uuid"`
	SubjectRef    string
	CreatedAt     time.Time
}

type ExportJob struct {
	ID                uuid.UUID `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID         uuid.UUID `gorm:"type:uuid" json:"project_id"`
	ApplicationID     *uuid.UUID `gorm:"type:uuid" json:"application_id,omitempty"`
	EnvironmentID     uuid.UUID `gorm:"type:uuid" json:"environment_id"`
	Kind              string    `json:"kind"`
	Query             JSON      `gorm:"type:jsonb" json:"query"`
	Status            string    `json:"status"`
	Filename          string    `json:"filename"`
	Payload           JSON      `gorm:"type:jsonb" json:"-"`
	RowCount          int64     `json:"row_count"`
	DownloadTokenHash string    `json:"-"`
	ExpiresAt         *time.Time `json:"expires_at,omitempty"`
	CreatedBy         *uuid.UUID `gorm:"type:uuid" json:"created_by,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
	ErrorCode         *string   `json:"error_code,omitempty"`
}

func (ExportJob) TableName() string { return "exports" }

type Insight struct {
	ID           uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID    uuid.UUID  `gorm:"type:uuid" json:"project_id"`
	Name         string     `json:"name"`
	Kind         string     `json:"kind"`
	Query        JSON       `gorm:"type:jsonb" json:"query"`
	Version      int        `json:"version"`
	QueryVersion int        `json:"query_version"`
	Shared       bool       `json:"shared"`
	CreatedBy    *uuid.UUID `gorm:"type:uuid" json:"created_by,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type Dashboard struct {
	ID        uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID uuid.UUID  `gorm:"type:uuid" json:"project_id"`
	Name      string     `json:"name"`
	Template  *string    `json:"template,omitempty"`
	Config    JSON       `gorm:"type:jsonb" json:"config"`
	CreatedBy *uuid.UUID `gorm:"type:uuid" json:"created_by,omitempty"`
	UpdatedBy *uuid.UUID `gorm:"type:uuid" json:"updated_by,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

type DashboardWidget struct {
	ID          uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	DashboardID uuid.UUID  `gorm:"type:uuid" json:"dashboard_id"`
	InsightID   *uuid.UUID `gorm:"type:uuid" json:"insight_id,omitempty"`
	Kind        string     `json:"kind"`
	Title       string     `json:"title"`
	Position    int        `json:"position"`
	Size        string     `json:"size"`
	Config      JSON       `gorm:"type:jsonb" json:"config"`
}

type Cohort struct {
	ID            uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID     uuid.UUID  `gorm:"type:uuid" json:"project_id"`
	EnvironmentID *uuid.UUID `gorm:"type:uuid" json:"environment_id,omitempty"`
	ApplicationID *uuid.UUID `gorm:"type:uuid" json:"application_id,omitempty"`
	Name          string     `json:"name"`
	Version       int        `json:"version"`
	Definition    JSON       `gorm:"type:jsonb" json:"definition"`
	CreatedBy     *uuid.UUID `gorm:"type:uuid" json:"created_by,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

type AlertRule struct {
	ID              uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	ProjectID       uuid.UUID  `gorm:"type:uuid" json:"project_id"`
	EnvironmentID   *uuid.UUID `gorm:"type:uuid" json:"environment_id,omitempty"`
	Name            string     `json:"name"`
	RuleType        string     `json:"rule_type"`
	Threshold       float64    `json:"threshold"`
	Windows         int        `json:"windows"`
	CooldownMinutes int        `json:"cooldown_minutes"`
	Enabled         bool       `json:"enabled"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type AlertState struct {
	RuleID          uuid.UUID  `gorm:"type:uuid;primaryKey" json:"rule_id"`
	ConsecutiveBad  int        `json:"consecutive_bad"`
	ConsecutiveGood int        `json:"consecutive_good"`
	Status          string     `json:"status"`
	LastAlertAt     *time.Time `json:"last_alert_at,omitempty"`
	LastWindowStart *time.Time `json:"last_window_start,omitempty"`
	LastEvaluatedAt *time.Time `json:"last_evaluated_at,omitempty"`
	LastObserved    *float64   `json:"last_observed,omitempty"`
	LastSample      *int64     `json:"last_sample,omitempty"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type AlertEvent struct {
	ID          int64     `gorm:"primaryKey" json:"id"`
	RuleID      uuid.UUID `gorm:"type:uuid" json:"rule_id"`
	ProjectID   uuid.UUID `gorm:"type:uuid" json:"project_id"`
	EventType   string    `json:"event_type"`
	Metric      string    `json:"metric"`
	Observed    float64   `json:"observed"`
	Threshold   float64   `json:"threshold"`
	Sample      int64     `json:"sample"`
	WindowStart time.Time `json:"window_start"`
	WindowEnd   time.Time `json:"window_end"`
	CreatedAt   time.Time `json:"created_at"`
}

type SystemState struct {
	Key       string    `gorm:"primaryKey" json:"key"`
	Value     JSON      `gorm:"type:jsonb" json:"value"`
	UpdatedAt time.Time `json:"updated_at"`
}
