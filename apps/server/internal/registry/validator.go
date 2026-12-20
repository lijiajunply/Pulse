package registry

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// SourceKind 是采集 Key 绑定的来源类别。
type SourceKind string

const (
	SourceClient SourceKind = "client"
	SourceServer SourceKind = "server"
)

// Reason 是逐条拒绝或请求级失败的受控错误码。
const (
	ReasonInvalidJSON       = "invalid_json"
	ReasonInvalidSchema     = "invalid_schema_version"
	ReasonUnsupported       = "unsupported_version"
	ReasonInvalidField      = "invalid_field"
	ReasonUnknownEvent      = "unknown_event"
	ReasonMissingProperty   = "missing_property"
	ReasonInvalidType       = "invalid_type"
	ReasonInvalidEnum       = "invalid_enum"
	ReasonInvalidRange      = "invalid_range"
	ReasonForbiddenField    = "forbidden_field"
	ReasonInvalidTime       = "invalid_time"
	ReasonDisabled          = "disabled"
	ReasonDeletedSubject    = "deleted_subject"
	ReasonIDConflict        = "id_conflict"
	ReasonInvalidEventID    = "invalid_event_id"
	ReasonTooManyProperties = "too_many_properties"
	ReasonInvalidSource     = "invalid_source"
	ReasonBatchTooLarge     = "batch_too_large"
	ReasonBatchTooMany      = "batch_too_many_events"
	ReasonEmptyBatch        = "empty_batch"
	ReasonEventTooLarge     = "event_too_large"
)

var (
	eventNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	uuidPattern      = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	subjectRefPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{7,127}$`)
)

// Flattened Context 字段用于校验与摘要。
type EventContext struct {
	SDK           SDKContext    `json:"sdk"`
	App           AppContext    `json:"app"`
	Device        *DeviceContext `json:"device,omitempty"`
	ConfigVersion *int          `json:"config_version,omitempty"`
}

type SDKContext struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type AppContext struct {
	Version string `json:"version"`
	Build   string `json:"build"`
}

type DeviceContext struct {
	Platform   string `json:"platform"`
	OSVersion  string `json:"os_version,omitempty"`
	DeviceType string `json:"device_type,omitempty"`
	Locale     string `json:"locale,omitempty"`
}

// ParsedEvent 是已通过信封校验、逐条校验未完成的原始事件。
type ParsedEvent struct {
	Index int
	Raw   json.RawMessage
}

// ParsedBatch 是信封校验通过的批次。
type ParsedBatch struct {
	SchemaVersion int
	BatchID       string
	SentAt        time.Time
	Context       EventContext
	RawContext    json.RawMessage
	Events        []ParsedEvent
}

// EnvelopeError 表示整批无法解析或信封不合法。
type EnvelopeError struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

func (e *EnvelopeError) Error() string { return e.Code + ": " + e.Message }

// EventResult 是每个输入位置对应的逐条回执。
type EventResult struct {
	Index   int    `json:"index"`
	EventID string `json:"event_id,omitempty"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Field   string `json:"field,omitempty"`
}

// BatchResult 是整个批次的逐条回执。
type BatchResult struct {
	BatchID    string        `json:"batch_id"`
	Accepted   int           `json:"accepted"`
	Duplicated int           `json:"duplicated"`
	Rejected   int           `json:"rejected"`
	Results    []EventResult `json:"results"`
}

// State 注入校验时可能变化的外部状态（已登记主体、定义启停）。
type State struct {
	DisabledEvents  map[string]bool
	DisabledAll     bool
	DeletedSubjects map[string]bool
}

// Validator 在固定目录、项目、来源与时刻下执行确定性校验。
type Validator struct {
	Catalog  *Catalog
	Project  string
	Source   SourceKind
	Now      time.Time
	Events   map[string]EventDefinition
	Versions map[string]map[int]EventDefinition
	State    State
}

func NewValidator(project string, source SourceKind, now time.Time) (*Validator, error) {
	c, err := LoadCatalog()
	if err != nil {
		return nil, err
	}
	events, err := c.EventsForProject(project)
	if err != nil {
		return nil, err
	}
	v := &Validator{Catalog: c, Project: project, Source: source, Now: now.UTC(), Events: events}
	v.Versions = make(map[string]map[int]EventDefinition, len(events))
	for name, def := range events {
		v.Versions[name] = map[int]EventDefinition{def.Version: def}
	}
	return v, nil
}

// SetVersions 使用项目已发布定义覆盖目录定义，支持同一事件多个兼容版本。
func (v *Validator) SetVersions(versions map[string]map[int]EventDefinition, disabled map[string]bool) {
	if len(versions) > 0 {
		v.Versions = versions
		v.Events = make(map[string]EventDefinition, len(versions))
		for name, byVer := range versions {
			for _, def := range byVer {
				v.Events[name] = def
				break
			}
		}
	}
	if disabled != nil {
		v.State.DisabledEvents = disabled
	}
}

func (v *Validator) limits() Limits {
	l := v.Catalog.Limits
	if l.MaxEventsPerBatch == 0 {
		l = Limits{MaxEventsPerBatch: 100, MaxEventBytes: 8192, MaxBodyBytes: 524288, MaxProperties: 30, MaxPastDays: 7, MaxFutureSeconds: 300, MaxDurationMS: 600000}
	}
	return l
}

// ParseEnvelope 校验并解析批次信封。解码使用 json.Number 以避免浮点吞精度。
func (v *Validator) ParseEnvelope(body []byte) (*ParsedBatch, *EnvelopeError) {
	lim := v.limits()
	if len(body) > lim.MaxBodyBytes {
		return nil, &EnvelopeError{Status: 422, Code: ReasonBatchTooLarge, Message: "request body exceeds limit"}
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var top map[string]json.RawMessage
	if err := dec.Decode(&top); err != nil {
		return nil, &EnvelopeError{Status: 400, Code: ReasonInvalidJSON, Message: "malformed JSON batch"}
	}
	if top == nil {
		return nil, &EnvelopeError{Status: 400, Code: ReasonInvalidJSON, Message: "batch must be a JSON object"}
	}
	var extra []byte
	if err := dec.Decode(&extra); err == nil {
		return nil, &EnvelopeError{Status: 400, Code: ReasonInvalidJSON, Message: "trailing data after batch"}
	}

	allowedTop := map[string]bool{"schema_version": true, "batch_id": true, "sent_at": true, "context": true, "events": true}
	if err := rejectUnknownFields(top, allowedTop, ""); err != nil {
		return nil, err
	}

	schemaVersion, err := decodePositiveInt(top["schema_version"])
	if err != nil {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidSchema, Field: "schema_version", Message: "schema_version must be a positive integer"}
	}
	if schemaVersion != v.Catalog.SchemaVersion {
		return nil, &EnvelopeError{Status: 422, Code: ReasonUnsupported, Field: "schema_version", Message: "unsupported schema_version"}
	}

	var batchID string
	if raw, ok := top["batch_id"]; !ok || json.Unmarshal(raw, &batchID) != nil || !isUUID(batchID) {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: "batch_id", Message: "batch_id must be a UUID"}
	}

	var sentAtRaw string
	if raw, ok := top["sent_at"]; !ok || json.Unmarshal(raw, &sentAtRaw) != nil {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidTime, Field: "sent_at", Message: "sent_at must be RFC 3339 UTC timestamp"}
	}
	sentAt, err := parseRFC3339(sentAtRaw)
	if err != nil {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidTime, Field: "sent_at", Message: "sent_at must be RFC 3339 UTC timestamp"}
	}
	if !v.withinWindow(sentAt) {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidTime, Field: "sent_at", Message: "sent_at outside accepted window"}
	}

	rawContext, ok := top["context"]
	if !ok {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: "context", Message: "context is required"}
	}
	ctx, envErr := v.parseContext(rawContext)
	if envErr != nil {
		return nil, envErr
	}

	rawEvents, ok := top["events"]
	if !ok {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: "events", Message: "events is required"}
	}
	var eventRaws []json.RawMessage
	if err := json.Unmarshal(rawEvents, &eventRaws); err != nil {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: "events", Message: "events must be an array"}
	}
	if len(eventRaws) == 0 {
		return nil, &EnvelopeError{Status: 422, Code: ReasonEmptyBatch, Field: "events", Message: "events must not be empty"}
	}
	if len(eventRaws) > lim.MaxEventsPerBatch {
		return nil, &EnvelopeError{Status: 422, Code: ReasonBatchTooMany, Field: "events", Message: "too many events in batch"}
	}
	events := make([]ParsedEvent, 0, len(eventRaws))
	for i, raw := range eventRaws {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			// 保存为原始字节，交由逐条校验返回索引与原因。
		} else if len(trimmed) > lim.MaxEventBytes {
			// 仍按位置返回 event_too_large；不在信封层拒绝整批。
		}
		events = append(events, ParsedEvent{Index: i, Raw: raw})
	}

	return &ParsedBatch{
		SchemaVersion: schemaVersion,
		BatchID:       batchID,
		SentAt:        sentAt,
		Context:       *ctx,
		RawContext:    rawContext,
		Events:        events,
	}, nil
}

func (v *Validator) parseContext(raw json.RawMessage) (*EventContext, *EnvelopeError) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: "context", Message: "context must be an object"}
	}
	allowed := map[string]bool{"sdk": true, "app": true, "device": true, "config_version": true}
	if err := rejectUnknownFields(obj, allowed, "context"); err != nil {
		return nil, err
	}

	ctx := &EventContext{}
	// sdk
	sdkObj, envErr := decodeObject(obj["sdk"], "context.sdk")
	if envErr != nil {
		return nil, envErr
	}
	if err := rejectUnknownFields(sdkObj, map[string]bool{"name": true, "version": true}, "context.sdk"); err != nil {
		return nil, err
	}
	if err := decodeStringField(sdkObj["name"], &ctx.SDK.Name, "context.sdk.name"); err != nil {
		return nil, err
	}
	if err := decodeStringField(sdkObj["version"], &ctx.SDK.Version, "context.sdk.version"); err != nil {
		return nil, err
	}
	if !contains(v.Catalog.SDKNames, ctx.SDK.Name) {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: "context.sdk.name", Message: "sdk name is not registered"}
	}
	if ctx.SDK.Version == "" || utf8.RuneCountInString(ctx.SDK.Version) > 32 {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: "context.sdk.version", Message: "sdk version invalid"}
	}

	// app
	appObj, envErr := decodeObject(obj["app"], "context.app")
	if envErr != nil {
		return nil, envErr
	}
	if err := rejectUnknownFields(appObj, map[string]bool{"version": true, "build": true}, "context.app"); err != nil {
		return nil, err
	}
	if err := decodeStringField(appObj["version"], &ctx.App.Version, "context.app.version"); err != nil {
		return nil, err
	}
	if err := decodeStringField(appObj["build"], &ctx.App.Build, "context.app.build"); err != nil {
		return nil, err
	}
	if ctx.App.Version == "" || utf8.RuneCountInString(ctx.App.Version) > 32 {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: "context.app.version", Message: "app version invalid"}
	}
	if ctx.App.Build == "" || utf8.RuneCountInString(ctx.App.Build) > 32 {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: "context.app.build", Message: "app build invalid"}
	}

	// device：客户端必填，服务端省略。
	if rawDevice, hasDevice := obj["device"]; hasDevice {
		if v.Source == SourceServer {
			return nil, &EnvelopeError{Status: 422, Code: ReasonForbiddenField, Field: "context.device", Message: "server source must omit device"}
		}
		devObj, envErr := decodeObject(rawDevice, "context.device")
		if envErr != nil {
			return nil, envErr
		}
		if err := rejectUnknownFields(devObj, map[string]bool{"platform": true, "os_version": true, "device_type": true, "locale": true}, "context.device"); err != nil {
			return nil, err
		}
		dev := &DeviceContext{}
		if err := decodeStringField(devObj["platform"], &dev.Platform, "context.device.platform"); err != nil {
			return nil, err
		}
		if !contains(v.Catalog.Platforms, dev.Platform) {
			return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidEnum, Field: "context.device.platform", Message: "unknown platform"}
		}
		if raw, ok := devObj["os_version"]; ok {
			if err := decodeStringField(raw, &dev.OSVersion, "context.device.os_version"); err != nil {
				return nil, err
			}
			if utf8.RuneCountInString(dev.OSVersion) > 32 {
				return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: "context.device.os_version", Message: "os_version too long"}
			}
		}
		if raw, ok := devObj["device_type"]; ok {
			if err := decodeStringField(raw, &dev.DeviceType, "context.device.device_type"); err != nil {
				return nil, err
			}
			if !contains(v.Catalog.DeviceTypes, dev.DeviceType) {
				return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidEnum, Field: "context.device.device_type", Message: "unknown device_type"}
			}
		}
		if raw, ok := devObj["locale"]; ok {
			if err := decodeStringField(raw, &dev.Locale, "context.device.locale"); err != nil {
				return nil, err
			}
			if !contains(v.Catalog.Locales, dev.Locale) {
				return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidEnum, Field: "context.device.locale", Message: "unsupported locale"}
			}
		}
		ctx.Device = dev
	} else if v.Source == SourceClient {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: "context.device", Message: "device is required for client source"}
	}

	// config_version：客户端必填，服务端不允许伪造。
	if rawCV, hasCV := obj["config_version"]; hasCV {
		if v.Source == SourceServer {
			return nil, &EnvelopeError{Status: 422, Code: ReasonForbiddenField, Field: "context.config_version", Message: "server source must omit config_version"}
		}
		n, err := decodeNonNegativeInt(rawCV)
		if err != nil {
			return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: "context.config_version", Message: "config_version must be a non-negative integer"}
		}
		ctx.ConfigVersion = &n
	} else if v.Source == SourceClient {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: "context.config_version", Message: "config_version is required for client source"}
	}

	return ctx, nil
}

func (v *Validator) withinWindow(t time.Time) bool {
	lim := v.limits()
	past := v.Now.Add(-time.Duration(lim.MaxPastDays) * 24 * time.Hour)
	future := v.Now.Add(time.Duration(lim.MaxFutureSeconds) * time.Second)
	return !t.Before(past) && !t.After(future)
}

// ValidateEvents 对已解析批次逐条校验并计算批内去重。已存在的外部去重由调用方合并处理。
func (v *Validator) ValidateEvents(batch *ParsedBatch) BatchResult {
	lim := v.limits()
	res := BatchResult{BatchID: batch.BatchID, Results: make([]EventResult, 0, len(batch.Events))}
	seen := make(map[string]string, len(batch.Events))
	ctxKey := batchContextKey(batch.Context)
	for _, pe := range batch.Events {
		result, digest := v.validateOne(pe, lim, ctxKey)
		if result.Status == "accepted" {
			if prev, ok := seen[result.EventID]; ok {
				if prev == digest {
					result.Status = "duplicated"
				} else {
					result.Status = "rejected"
					result.Reason = ReasonIDConflict
				}
			} else {
				seen[result.EventID] = digest
			}
		}
		switch result.Status {
		case "accepted":
			res.Accepted++
		case "duplicated":
			res.Duplicated++
		default:
			res.Rejected++
		}
		res.Results = append(res.Results, result)
	}
	return res
}

func (v *Validator) validateOne(pe ParsedEvent, lim Limits, ctxKey string) (EventResult, string) {
	out := EventResult{Index: pe.Index, Status: "rejected"}
	raw := bytes.TrimSpace(pe.Raw)
	if len(raw) == 0 || raw[0] != '{' {
		out.Reason = ReasonInvalidJSON
		return out, ""
	}
	if len(raw) > lim.MaxEventBytes {
		out.Reason = ReasonEventTooLarge
		return out, ""
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]json.RawMessage
	if err := dec.Decode(&obj); err != nil || obj == nil {
		out.Reason = ReasonInvalidJSON
		return out, ""
	}

	// event_id 优先解析，便于回执携带。
	var eventID string
	if rawID, ok := obj["event_id"]; ok {
		if json.Unmarshal(rawID, &eventID) == nil && isUUID(eventID) {
			out.EventID = eventID
		}
	}

	// 禁止和未知信封级事件字段。
	allowed := map[string]bool{
		"event_id": true, "event_version": true, "event": true, "type": true, "occurred_at": true, "properties": true,
	}
	if v.Source == SourceClient {
		allowed["anonymous_id"] = true
		allowed["session_id"] = true
		allowed["sequence"] = true
	} else {
		allowed["subject_ref"] = true
	}
	for key := range obj {
		if allowed[key] {
			continue
		}
		out.Reason = ReasonForbiddenField
		out.Field = key
		return out, ""
	}
	if eventID == "" {
		out.Reason = ReasonInvalidEventID
		return out, ""
	}

	// occurred_at
	var occurredRaw string
	if rawT, ok := obj["occurred_at"]; !ok || json.Unmarshal(rawT, &occurredRaw) != nil {
		out.Reason = ReasonInvalidTime
		out.Field = "occurred_at"
		return out, ""
	}
	occurredAt, err := parseRFC3339(occurredRaw)
	if err != nil || !v.withinWindow(occurredAt) {
		out.Reason = ReasonInvalidTime
		out.Field = "occurred_at"
		return out, ""
	}

	// event name / definition
	var eventName string
	if rawName, ok := obj["event"]; !ok || json.Unmarshal(rawName, &eventName) != nil || !eventNamePattern.MatchString(eventName) {
		out.Reason = ReasonUnknownEvent
		out.Field = "event"
		return out, ""
	}
	byVersion, ok := v.Versions[eventName]
	if !ok {
		out.Reason = ReasonUnknownEvent
		out.Field = "event"
		return out, ""
	}
	eventVersion, err := decodePositiveInt(obj["event_version"])
	if err != nil {
		out.Reason = ReasonUnsupported
		out.Field = "event_version"
		return out, ""
	}
	def, ok := byVersion[eventVersion]
	if !ok {
		out.Reason = ReasonUnsupported
		out.Field = "event_version"
		return out, ""
	}
	if v.State.DisabledAll {
		out.Reason = ReasonDisabled
		return out, ""
	}
	if v.State.DisabledEvents != nil {
		verKey := fmt.Sprintf("%s@%d", eventName, eventVersion)
		if v.State.DisabledEvents[eventName] || v.State.DisabledEvents[verKey] {
			out.Reason = ReasonDisabled
			return out, ""
		}
	}

	// type
	var eventType string
	if rawType, ok := obj["type"]; !ok || json.Unmarshal(rawType, &eventType) != nil || eventType != def.Type {
		out.Reason = ReasonInvalidType
		out.Field = "type"
		return out, ""
	}

	// source constraint
	if !contains(def.Sources, string(v.Source)) || (v.Source == SourceServer && !def.SubjectRefRequired) {
		out.Reason = ReasonInvalidSource
		out.Field = "event"
		return out, ""
	}

	// properties：先做基础结构，再按需用于后台事件判断。
	props, propErr := v.validateProperties(obj["properties"], def, lim)
	if propErr.reason != "" {
		out.Reason = propErr.reason
		out.Field = propErr.field
		return out, ""
	}

	// identity
	var subjectRef string
	if v.Source == SourceServer {
		if err := decodeStringField(obj["subject_ref"], &subjectRef, "subject_ref"); err != nil {
			out.Reason = ReasonInvalidField
			out.Field = "subject_ref"
			return out, ""
		}
		if !subjectRefPattern.MatchString(subjectRef) {
			out.Reason = ReasonInvalidField
			out.Field = "subject_ref"
			return out, ""
		}
		if v.State.DeletedSubjects != nil && v.State.DeletedSubjects[subjectRef] {
			out.Reason = ReasonDeletedSubject
			return out, ""
		}
	} else {
		var anonID, sessionID string
		if raw, ok := obj["anonymous_id"]; !ok || json.Unmarshal(raw, &anonID) != nil || !isUUID(anonID) {
			out.Reason = ReasonInvalidField
			out.Field = "anonymous_id"
			return out, ""
		}
		if v.State.DeletedSubjects != nil && v.State.DeletedSubjects[anonID] {
			out.Reason = ReasonDeletedSubject
			return out, ""
		}
		trigger, _ := props["trigger"].(string)
		background := trigger == "background" || !def.Foreground
		if raw, hasSession := obj["session_id"]; hasSession {
			if json.Unmarshal(raw, &sessionID) != nil || !isUUID(sessionID) {
				out.Reason = ReasonInvalidField
				out.Field = "session_id"
				return out, ""
			}
		} else if !background {
			out.Reason = ReasonInvalidField
			out.Field = "session_id"
			return out, ""
		}
		if raw, hasSeq := obj["sequence"]; hasSeq {
			if _, err := decodeNonNegativeInt(raw); err != nil {
				out.Reason = ReasonInvalidField
				out.Field = "sequence"
				return out, ""
			}
		} else if !background {
			out.Reason = ReasonInvalidField
			out.Field = "sequence"
			return out, ""
		}
	}

	out.Status = "accepted"
	return out, eventDigest(obj, ctxKey)
}

type propError struct {
	reason string
	field  string
}

func (v *Validator) validateProperties(raw json.RawMessage, def EventDefinition, lim Limits) (map[string]any, propError) {
	props := map[string]any{}
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
			return nil, propError{reason: ReasonInvalidType, field: "properties"}
		}
		if len(obj) > lim.MaxProperties {
			return nil, propError{reason: ReasonTooManyProperties, field: "properties"}
		}
		for key, valRaw := range obj {
			if isSensitiveField(key) {
				return nil, propError{reason: ReasonForbiddenField, field: key}
			}
			pdef, declared := def.Properties[key]
			if !declared {
				return nil, propError{reason: ReasonForbiddenField, field: key}
			}
			val, reason := v.validatePropertyValue(valRaw, pdef)
			if reason != "" {
				return nil, propError{reason: reason, field: key}
			}
			props[key] = val
		}
	}
	for _, req := range def.Required {
		if _, ok := props[req]; !ok {
			return nil, propError{reason: ReasonMissingProperty, field: req}
		}
	}
	for _, rule := range def.RequiredWhen {
		actual, ok := props[rule.When.Property]
		if !ok {
			continue
		}
		if !valuesEqual(actual, rule.When.Equals) {
			continue
		}
		for _, req := range rule.Required {
			if _, ok := props[req]; !ok {
				return nil, propError{reason: ReasonMissingProperty, field: req}
			}
		}
	}
	return props, propError{}
}

func (v *Validator) validatePropertyValue(raw json.RawMessage, def PropertyDef) (any, string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, ReasonInvalidType
	}
	pdef := def
	if def.Type == "ref" {
		// 仅支持目录内已声明枚举引用。
		pdef = PropertyDef{Type: "enum", EnumRef: def.Ref}
	}
	switch pdef.Type {
	case "boolean":
		var b bool
		if err := json.Unmarshal(raw, &b); err != nil {
			return nil, ReasonInvalidType
		}
		return b, ""
	case "integer":
		n, err := strconv.ParseInt(string(trimmed), 10, 64)
		if err != nil {
			return nil, ReasonInvalidType
		}
		if (pdef.Min != nil && n < *pdef.Min) || (pdef.Max != nil && n > *pdef.Max) {
			return nil, ReasonInvalidRange
		}
		return n, ""
	case "number":
		var f float64
		if err := json.Unmarshal(raw, &f); err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, ReasonInvalidType
		}
		if (pdef.Min != nil && f < float64(*pdef.Min)) || (pdef.Max != nil && f > float64(*pdef.Max)) {
			return nil, ReasonInvalidRange
		}
		return f, ""
	case "string":
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, ReasonInvalidType
		}
		if s == "" {
			return nil, ReasonInvalidType
		}
		if pdef.MaxLength > 0 && utf8.RuneCountInString(s) > pdef.MaxLength {
			return nil, ReasonInvalidRange
		}
		return s, ""
	case "uuid":
		var s string
		if err := json.Unmarshal(raw, &s); err != nil || !isUUID(s) {
			return nil, ReasonInvalidType
		}
		return s, ""
	case "enum":
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, ReasonInvalidType
		}
		values := v.Catalog.EnumValues(pdef.EnumRef)
		if _, ok := values[s]; !ok {
			return nil, ReasonInvalidEnum
		}
		return s, ""
	default:
		return nil, ReasonInvalidType
	}
}

func valuesEqual(actual any, expected any) bool {
	switch e := expected.(type) {
	case string:
		s, ok := actual.(string)
		return ok && s == e
	case bool:
		b, ok := actual.(bool)
		return ok && b == e
	case float64:
		switch a := actual.(type) {
		case int64:
			return float64(a) == e
		case float64:
			return a == e
		}
	}
	return fmt.Sprint(actual) == fmt.Sprint(expected)
}

var sensitiveFields = map[string]bool{
	"email": true, "phone": true, "student_id": true, "password": true, "token": true,
	"credential": true, "secret": true, "content": true, "post_content": true, "search_term": true,
	"url": true, "webview_url": true, "full_ip": true, "ip": true, "device_name": true, "user_agent": true,
	"school": true, "dormitory": true, "address": true, "latitude": true, "longitude": true,
	"grade": true, "score": true, "salary": true, "payment_data": true, "qr_code": true,
	"teacher_name": true, "teacher_rating": true, "feedback_text": true, "raw_error": true,
}

func isSensitiveField(name string) bool {
	return sensitiveFields[strings.ToLower(name)]
}

func rejectUnknownFields(obj map[string]json.RawMessage, allowed map[string]bool, prefix string) *EnvelopeError {
	for key := range obj {
		if !allowed[key] {
			field := key
			if prefix != "" {
				field = prefix + "." + key
			}
			return &EnvelopeError{Status: 422, Code: ReasonForbiddenField, Field: field, Message: "unknown or forbidden field"}
		}
	}
	return nil
}

func decodeObject(raw json.RawMessage, field string) (map[string]json.RawMessage, *EnvelopeError) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: field, Message: "field is required"}
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: field, Message: "field must be an object"}
	}
	return obj, nil
}

func decodeStringField(raw json.RawMessage, dst *string, field string) *EnvelopeError {
	if len(bytes.TrimSpace(raw)) == 0 {
		return &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: field, Message: "field is required"}
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return &EnvelopeError{Status: 422, Code: ReasonInvalidField, Field: field, Message: "field must be a string"}
	}
	return nil
}

func decodePositiveInt(raw json.RawMessage) (int, error) {
	n, err := decodeInt(raw)
	if err != nil || n <= 0 || n > math.MaxInt32 {
		return 0, fmt.Errorf("not positive int")
	}
	return int(n), nil
}

func decodeNonNegativeInt(raw json.RawMessage) (int, error) {
	n, err := decodeInt(raw)
	if err != nil || n < 0 || n > math.MaxInt32 {
		return 0, fmt.Errorf("not non-negative int")
	}
	return int(n), nil
}

func decodeInt(raw json.RawMessage) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] == '"' || bytes.ContainsAny(trimmed, ".eE") {
		return 0, fmt.Errorf("not integer")
	}
	return strconv.ParseInt(string(trimmed), 10, 64)
}

func parseRFC3339(raw string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, err
	}
	_, offset := t.Zone()
	if offset != 0 {
		return time.Time{}, fmt.Errorf("time must be UTC")
	}
	return t.UTC(), nil
}

func isUUID(s string) bool {
	if !uuidPattern.MatchString(s) {
		return false
	}
	_, err := uuid.Parse(s)
	return err == nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func batchContextKey(ctx EventContext) string {
	b, _ := json.Marshal(ctx)
	return string(b)
}

// eventDigest 计算内容摘要：包含发生时上下文与业务字段，不含 batch_id/sent_at/传输顺序。
func eventDigest(obj map[string]json.RawMessage, contextKey string) string {
	keys := []string{
		"event_id", "event_version", "event", "type", "occurred_at", "anonymous_id", "subject_ref",
		"session_id", "sequence", "properties",
	}
	var buf bytes.Buffer
	buf.WriteString(contextKey)
	for _, k := range keys {
		if raw, ok := obj[k]; ok {
			canonical := canonicalJSON(raw)
			buf.WriteString("|")
			buf.WriteString(k)
			buf.WriteString("=")
			buf.WriteString(canonical)
		}
	}
	sum := sha256.Sum256(buf.Bytes())
	return hex.EncodeToString(sum[:])
}

// canonicalJSON 对 JSON 值做键排序后的确定性序列化。
func canonicalJSON(raw json.RawMessage) string {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return string(bytes.TrimSpace(raw))
	}
	out, err := json.Marshal(v)
	if err != nil {
		return string(bytes.TrimSpace(raw))
	}
	return string(out)
}

// EventSummary 返回通过校验事件的字段视图，供写入层使用。
type EventSummary struct {
	EventID     string
	Event       string
	EventVersion int
	Type        string
	OccurredAt  time.Time
	AnonymousID string
	SubjectRef  string
	SessionID   string
	Sequence    *int
	Properties  map[string]any
	Digest      string
}

// Summarize 从已通过校验的原始事件提取写入字段。调用前必须已验证成功。
func (v *Validator) Summarize(pe ParsedEvent) (*EventSummary, error) {
	dec := json.NewDecoder(bytes.NewReader(pe.Raw))
	dec.UseNumber()
	var obj map[string]json.RawMessage
	if err := dec.Decode(&obj); err != nil {
		return nil, fmt.Errorf("decode event: %w", err)
	}
	var s EventSummary
	if err := json.Unmarshal(obj["event_id"], &s.EventID); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(obj["event"], &s.Event); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(obj["type"], &s.Type); err != nil {
		return nil, err
	}
	version, err := decodePositiveInt(obj["event_version"])
	if err != nil {
		return nil, err
	}
	s.EventVersion = version
	var occurred string
	if err := json.Unmarshal(obj["occurred_at"], &occurred); err != nil {
		return nil, err
	}
	t, err := parseRFC3339(occurred)
	if err != nil {
		return nil, err
	}
	s.OccurredAt = t
	if raw, ok := obj["anonymous_id"]; ok {
		_ = json.Unmarshal(raw, &s.AnonymousID)
	}
	if raw, ok := obj["subject_ref"]; ok {
		_ = json.Unmarshal(raw, &s.SubjectRef)
	}
	if raw, ok := obj["session_id"]; ok {
		_ = json.Unmarshal(raw, &s.SessionID)
	}
	if raw, ok := obj["sequence"]; ok {
		if n, err := decodeNonNegativeInt(raw); err == nil {
			s.Sequence = &n
		}
	}
	if raw, ok := obj["properties"]; ok {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&s.Properties); err != nil {
			return nil, err
		}
	}
	if s.Properties == nil {
		s.Properties = map[string]any{}
	}
	return &s, nil
}

// DigestWithContext 让写入层拿到与 ValidateEvents 相同的摘要。
func (v *Validator) DigestWithContext(batch *ParsedBatch, pe ParsedEvent) (string, error) {
	var obj map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(pe.Raw))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil {
		return "", err
	}
	return eventDigest(obj, batchContextKey(batch.Context)), nil
}

// EventIDOf 提取事件 UUID；失败返回空字符串。
func EventIDOf(pe ParsedEvent) string {
	var obj struct {
		EventID string `json:"event_id"`
	}
	if json.Unmarshal(pe.Raw, &obj) != nil || !isUUID(obj.EventID) {
		return ""
	}
	return obj.EventID
}
