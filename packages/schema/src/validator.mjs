// Pulse v1 事件契约校验器（浏览器/Node 兼容 ESM），与 apps/server/internal/registry/validator.go 语义一致。
import { catalog, CATALOG_DIGEST, CATALOG_VERSION } from '../catalog.gen.mjs'

export { catalog, CATALOG_DIGEST, CATALOG_VERSION }

const REASON = {
  invalidJson: 'invalid_json',
  invalidSchema: 'invalid_schema_version',
  unsupported: 'unsupported_version',
  invalidField: 'invalid_field',
  unknownEvent: 'unknown_event',
  missingProperty: 'missing_property',
  invalidType: 'invalid_type',
  invalidEnum: 'invalid_enum',
  invalidRange: 'invalid_range',
  forbiddenField: 'forbidden_field',
  invalidTime: 'invalid_time',
  disabled: 'disabled',
  deletedSubject: 'deleted_subject',
  idConflict: 'id_conflict',
  invalidEventId: 'invalid_event_id',
  tooManyProperties: 'too_many_properties',
  invalidSource: 'invalid_source',
  batchTooLarge: 'batch_too_large',
  batchTooMany: 'batch_too_many_events',
  emptyBatch: 'empty_batch',
  eventTooLarge: 'event_too_large',
}

const EVENT_NAME_RE = /^[a-z][a-z0-9_]{0,63}$/
const UUID_RE = /^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/
const SUBJECT_REF_RE = /^[A-Za-z0-9][A-Za-z0-9_.:-]{7,127}$/

const SENSITIVE = new Set([
  'email', 'phone', 'student_id', 'password', 'token', 'credential', 'secret', 'content',
  'post_content', 'search_term', 'url', 'webview_url', 'full_ip', 'ip', 'device_name',
  'user_agent', 'school', 'dormitory', 'address', 'latitude', 'longitude', 'grade', 'score',
  'salary', 'payment_data', 'qr_code', 'teacher_name', 'teacher_rating', 'feedback_text',
  'raw_error',
])

const SYMBOL_TOKENS = new Set([
  'schema_version', 'batch_id', 'sent_at', 'context', 'events',
  'event_id', 'event_version', 'anonymous_id', 'session_id', 'sequence', 'event', 'type',
  'occurred_at', 'properties', 'subject_ref', 'sdk', 'app', 'device', 'name', 'version',
  'build', 'platform', 'os_version', 'device_type', 'locale', 'config_version',
])

function isPlainObject(v) {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}
function isUUID(v) {
  return typeof v === 'string' && UUID_RE.test(v)
}
function isPosInt(v) {
  return typeof v === 'number' && Number.isInteger(v) && v > 0
}
function isNonNegInt(v) {
  return typeof v === 'number' && Number.isInteger(v) && v >= 0
}
function contains(list, v) {
  return Array.isArray(list) && list.includes(v)
}
function parseRFC3339UTC(raw) {
  if (typeof raw !== 'string') return null
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z$/.test(raw)) return null
  const ms = Date.parse(raw)
  if (Number.isNaN(ms)) return null
  return ms
}

export class Validator {
  constructor({ project, source, now, disabled = [], deletedSubjects = [] }) {
    this.project = project
    this.source = source
    this.now = typeof now === 'string' ? Date.parse(now) : now.getTime()
    this.catalog = catalog
    this.limits = catalog.limits
    this.enums = new Map(
      Object.entries(catalog.enums).map(([k, vals]) => [k, new Set(vals)]),
    )
    const projectDoc = catalog.projects[project]
    if (!projectDoc) throw new Error(`unknown project template: ${project}`)
    this.events = new Map([
      ...Object.entries(catalog.shared_events),
      ...Object.entries(projectDoc.events),
    ])
    this.disabled = new Set(disabled)
    this.deletedSubjects = new Set(deletedSubjects)
  }

  withinWindow(ms) {
    const past = this.now - this.limits.max_past_days * 86400 * 1000
    const future = this.now + this.limits.max_future_seconds * 1000
    return ms >= past && ms <= future
  }

  parseEnvelope(body) {
    const text = typeof body === 'string' ? body : Buffer.from(body).toString('utf8')
    const bytes = Buffer.byteLength(text, 'utf8')
    if (bytes > this.limits.max_body_bytes) {
      return { error: { status: 422, code: REASON.batchTooLarge, message: 'request body exceeds limit' } }
    }
    let top
    try {
      top = JSON.parse(text)
    } catch {
      return { error: { status: 400, code: REASON.invalidJson, message: 'malformed JSON batch' } }
    }
    if (!isPlainObject(top)) {
      return { error: { status: 400, code: REASON.invalidJson, message: 'batch must be a JSON object' } }
    }
    for (const key of Object.keys(top)) {
      if (!['schema_version', 'batch_id', 'sent_at', 'context', 'events'].includes(key)) {
        return { error: { status: 422, code: REASON.forbiddenField, field: key, message: 'unknown or forbidden field' } }
      }
    }
    if (!isPosInt(top.schema_version)) {
      return { error: { status: 422, code: REASON.invalidSchema, field: 'schema_version', message: 'schema_version must be a positive integer' } }
    }
    if (top.schema_version !== this.catalog.schema_version) {
      return { error: { status: 422, code: REASON.unsupported, field: 'schema_version', message: 'unsupported schema_version' } }
    }
    if (!isUUID(top.batch_id)) {
      return { error: { status: 422, code: REASON.invalidField, field: 'batch_id', message: 'batch_id must be a UUID' } }
    }
    const sentAt = parseRFC3339UTC(top.sent_at)
    if (sentAt === null) {
      return { error: { status: 422, code: REASON.invalidTime, field: 'sent_at', message: 'sent_at must be RFC 3339 UTC timestamp' } }
    }
    if (!this.withinWindow(sentAt)) {
      return { error: { status: 422, code: REASON.invalidTime, field: 'sent_at', message: 'sent_at outside accepted window' } }
    }
    if (!Object.prototype.hasOwnProperty.call(top, 'context')) {
      return { error: { status: 422, code: REASON.invalidField, field: 'context', message: 'context is required' } }
    }
    const ctxRes = this.parseContext(top.context)
    if (ctxRes.error) return { error: ctxRes.error }
    if (!Array.isArray(top.events)) {
      return { error: { status: 422, code: REASON.invalidField, field: 'events', message: 'events must be an array' } }
    }
    if (top.events.length === 0) {
      return { error: { status: 422, code: REASON.emptyBatch, field: 'events', message: 'events must not be empty' } }
    }
    if (top.events.length > this.limits.max_events_per_batch) {
      return { error: { status: 422, code: REASON.batchTooMany, field: 'events', message: 'too many events in batch' } }
    }
    return {
      batch: {
        schemaVersion: top.schema_version,
        batchId: top.batch_id,
        sentAt,
        context: ctxRes.context,
        events: top.events.map((raw, index) => ({ index, raw })),
      },
    }
  }

  parseContext(ctx) {
    if (!isPlainObject(ctx)) {
      return { error: { status: 422, code: REASON.invalidField, field: 'context', message: 'context must be an object' } }
    }
    for (const key of Object.keys(ctx)) {
      if (!['sdk', 'app', 'device', 'config_version'].includes(key)) {
        return { error: { status: 422, code: REASON.forbiddenField, field: `context.${key}`, message: 'unknown or forbidden field' } }
      }
    }
    const sdk = ctx.sdk
    if (!isPlainObject(sdk)) return { error: { status: 422, code: REASON.invalidField, field: 'context.sdk', message: 'field must be an object' } }
    for (const k of Object.keys(sdk)) {
      if (!['name', 'version'].includes(k)) return { error: { status: 422, code: REASON.forbiddenField, field: `context.sdk.${k}`, message: 'unknown or forbidden field' } }
    }
    if (typeof sdk.name !== 'string' || typeof sdk.version !== 'string') {
      return { error: { status: 422, code: REASON.invalidField, field: 'context.sdk', message: 'sdk fields must be strings' } }
    }
    if (!contains(this.catalog.sdk_names, sdk.name)) {
      return { error: { status: 422, code: REASON.invalidField, field: 'context.sdk.name', message: 'sdk name is not registered' } }
    }
    if (sdk.version === '' || [...sdk.version].length > 32) {
      return { error: { status: 422, code: REASON.invalidField, field: 'context.sdk.version', message: 'sdk version invalid' } }
    }
    const app = ctx.app
    if (!isPlainObject(app)) return { error: { status: 422, code: REASON.invalidField, field: 'context.app', message: 'field must be an object' } }
    for (const k of Object.keys(app)) {
      if (!['version', 'build'].includes(k)) return { error: { status: 422, code: REASON.forbiddenField, field: `context.app.${k}`, message: 'unknown or forbidden field' } }
    }
    if (typeof app.version !== 'string' || typeof app.build !== 'string') {
      return { error: { status: 422, code: REASON.invalidField, field: 'context.app', message: 'app fields must be strings' } }
    }
    if (app.version === '' || [...app.version].length > 32) {
      return { error: { status: 422, code: REASON.invalidField, field: 'context.app.version', message: 'app version invalid' } }
    }
    if (app.build === '' || [...app.build].length > 32) {
      return { error: { status: 422, code: REASON.invalidField, field: 'context.app.build', message: 'app build invalid' } }
    }
    let device
    if (Object.prototype.hasOwnProperty.call(ctx, 'device')) {
      if (this.source === 'server') {
        return { error: { status: 422, code: REASON.forbiddenField, field: 'context.device', message: 'server source must omit device' } }
      }
      const dev = ctx.device
      if (!isPlainObject(dev)) return { error: { status: 422, code: REASON.invalidField, field: 'context.device', message: 'field must be an object' } }
      for (const k of Object.keys(dev)) {
        if (!['platform', 'os_version', 'device_type', 'locale'].includes(k)) return { error: { status: 422, code: REASON.forbiddenField, field: `context.device.${k}`, message: 'unknown or forbidden field' } }
      }
      if (typeof dev.platform !== 'string') {
        return { error: { status: 422, code: REASON.invalidField, field: 'context.device.platform', message: 'platform required' } }
      }
      if (!contains(this.catalog.platforms, dev.platform)) {
        return { error: { status: 422, code: REASON.invalidEnum, field: 'context.device.platform', message: 'unknown platform' } }
      }
      if (dev.os_version !== undefined) {
        if (typeof dev.os_version !== 'string') return { error: { status: 422, code: REASON.invalidField, field: 'context.device.os_version', message: 'must be string' } }
        if ([...dev.os_version].length > 32) return { error: { status: 422, code: REASON.invalidField, field: 'context.device.os_version', message: 'os_version too long' } }
      }
      if (dev.device_type !== undefined) {
        if (typeof dev.device_type !== 'string') return { error: { status: 422, code: REASON.invalidField, field: 'context.device.device_type', message: 'must be string' } }
        if (!contains(this.catalog.device_types, dev.device_type)) return { error: { status: 422, code: REASON.invalidEnum, field: 'context.device.device_type', message: 'unknown device_type' } }
      }
      if (dev.locale !== undefined) {
        if (typeof dev.locale !== 'string') return { error: { status: 422, code: REASON.invalidField, field: 'context.device.locale', message: 'must be string' } }
        if (!contains(this.catalog.locales, dev.locale)) return { error: { status: 422, code: REASON.invalidEnum, field: 'context.device.locale', message: 'unsupported locale' } }
      }
      device = { platform: dev.platform, os_version: dev.os_version, device_type: dev.device_type, locale: dev.locale }
    } else if (this.source === 'client') {
      return { error: { status: 422, code: REASON.invalidField, field: 'context.device', message: 'device is required for client source' } }
    }
    let configVersion
    if (Object.prototype.hasOwnProperty.call(ctx, 'config_version')) {
      if (this.source === 'server') {
        return { error: { status: 422, code: REASON.forbiddenField, field: 'context.config_version', message: 'server source must omit config_version' } }
      }
      if (!isNonNegInt(ctx.config_version)) {
        return { error: { status: 422, code: REASON.invalidField, field: 'context.config_version', message: 'config_version must be a non-negative integer' } }
      }
      configVersion = ctx.config_version
    } else if (this.source === 'client') {
      return { error: { status: 422, code: REASON.invalidField, field: 'context.config_version', message: 'config_version is required for client source' } }
    }
    return { context: { sdk: { name: sdk.name, version: sdk.version }, app: { version: app.version, build: app.build }, device, config_version: configVersion } }
  }

  validateEvents(batch) {
    const result = { batch_id: batch.batchId, accepted: 0, duplicated: 0, rejected: 0, results: [] }
    const seen = new Map()
    for (const pe of batch.events) {
      const out = this.validateOne(pe)
      if (out.status === 'accepted') {
        if (seen.has(out.event_id)) {
          if (seen.get(out.event_id) === out._digest) {
            out.status = 'duplicated'
          } else {
            out.status = 'rejected'
            out.reason = REASON.idConflict
          }
        } else {
          seen.set(out.event_id, out._digest)
        }
      }
      delete out._digest
      if (out.status === 'accepted') result.accepted += 1
      else if (out.status === 'duplicated') result.duplicated += 1
      else result.rejected += 1
      result.results.push(out)
    }
    return result
  }

  validateOne(pe) {
    const out = { index: pe.index, status: 'rejected' }
    const raw = pe.raw
    if (!isPlainObject(raw)) {
      out.reason = REASON.invalidJson
      return out
    }
    const rawJson = JSON.stringify(raw)
    if (Buffer.byteLength(rawJson, 'utf8') > this.limits.max_event_bytes) {
      out.reason = REASON.eventTooLarge
      return out
    }
    const obj = raw
    if (typeof obj.event_id === 'string' && isUUID(obj.event_id)) out.event_id = obj.event_id
    const allowed = new Set(['event_id', 'event_version', 'event', 'type', 'occurred_at', 'properties'])
    if (this.source === 'client') {
      allowed.add('anonymous_id'); allowed.add('session_id'); allowed.add('sequence')
    } else {
      allowed.add('subject_ref')
    }
    for (const key of Object.keys(obj)) {
      if (!allowed.has(key)) {
        out.reason = REASON.forbiddenField
        out.field = key
        return out
      }
    }
    if (!out.event_id) {
      out.reason = REASON.invalidEventId
      return out
    }
    const occurredAt = parseRFC3339UTC(obj.occurred_at)
    if (occurredAt === null || !this.withinWindow(occurredAt)) {
      out.reason = REASON.invalidTime
      out.field = 'occurred_at'
      return out
    }
    if (typeof obj.event !== 'string' || !EVENT_NAME_RE.test(obj.event)) {
      out.reason = REASON.unknownEvent
      out.field = 'event'
      return out
    }
    const def = this.events.get(obj.event)
    if (!def) {
      out.reason = REASON.unknownEvent
      out.field = 'event'
      return out
    }
    if (this.disabled.has(obj.event)) {
      out.reason = REASON.disabled
      return out
    }
    if (obj.type !== def.type) {
      out.reason = REASON.invalidType
      out.field = 'type'
      return out
    }
    if (!isPosInt(obj.event_version) || obj.event_version !== def.version) {
      out.reason = REASON.unsupported
      out.field = 'event_version'
      return out
    }
    if (!contains(def.sources, this.source) || (this.source === 'server' && !def.subject_ref_required)) {
      out.reason = REASON.invalidSource
      out.field = 'event'
      return out
    }
    const propRes = this.validateProperties(obj.properties, def)
    if (propRes.reason) {
      out.reason = propRes.reason
      out.field = propRes.field
      return out
    }
    if (this.source === 'server') {
      if (typeof obj.subject_ref !== 'string' || !SUBJECT_REF_RE.test(obj.subject_ref)) {
        out.reason = REASON.invalidField
        out.field = 'subject_ref'
        return out
      }
      if (this.deletedSubjects.has(obj.subject_ref)) {
        out.reason = REASON.deletedSubject
        return out
      }
    } else {
      if (!isUUID(obj.anonymous_id)) {
        out.reason = REASON.invalidField
        out.field = 'anonymous_id'
        return out
      }
      if (this.deletedSubjects.has(obj.anonymous_id)) {
        out.reason = REASON.deletedSubject
        return out
      }
      const trigger = propRes.props?.trigger
      const background = trigger === 'background' || !def.foreground
      if (Object.prototype.hasOwnProperty.call(obj, 'session_id')) {
        if (!isUUID(obj.session_id)) {
          out.reason = REASON.invalidField
          out.field = 'session_id'
          return out
        }
      } else if (!background) {
        out.reason = REASON.invalidField
        out.field = 'session_id'
        return out
      }
      if (Object.prototype.hasOwnProperty.call(obj, 'sequence')) {
        if (!isNonNegInt(obj.sequence)) {
          out.reason = REASON.invalidField
          out.field = 'sequence'
          return out
        }
      } else if (!background) {
        out.reason = REASON.invalidField
        out.field = 'sequence'
        return out
      }
    }
    out.status = 'accepted'
    out._digest = JSON.stringify(obj)
    return out
  }

  validateProperties(rawProps, def) {
    const props = {}
    if (rawProps !== undefined && rawProps !== null) {
      if (!isPlainObject(rawProps)) return { reason: REASON.invalidType, field: 'properties' }
      if (Object.keys(rawProps).length > this.limits.max_properties) {
        return { reason: REASON.tooManyProperties, field: 'properties' }
      }
      for (const [key, val] of Object.entries(rawProps)) {
        if (SENSITIVE.has(key.toLowerCase()) || !Object.prototype.hasOwnProperty.call(def.properties, key)) {
          return { reason: REASON.forbiddenField, field: key }
        }
        const propRes = this.validatePropertyValue(val, def.properties[key])
        if (propRes.reason) return { reason: propRes.reason, field: key }
        props[key] = val
      }
    }
    for (const req of def.required ?? []) {
      if (!(req in props)) return { reason: REASON.missingProperty, field: req }
    }
    for (const rule of def.required_when ?? []) {
      if (rule.when.property in props && props[rule.when.property] === rule.when.equals) {
        for (const req of rule.required ?? []) {
          if (!(req in props)) return { reason: REASON.missingProperty, field: req }
        }
      }
    }
    return { props }
  }

  validatePropertyValue(value, pdef) {
    let def = pdef
    if (def.type === 'ref') def = { type: 'enum', enum_ref: def.ref }
    switch (def.type) {
      case 'boolean':
        return typeof value === 'boolean' ? {} : { reason: REASON.invalidType }
      case 'integer':
        if (typeof value !== 'number' || !Number.isInteger(value)) return { reason: REASON.invalidType }
        if ((def.min !== undefined && value < def.min) || (def.max !== undefined && value > def.max)) return { reason: REASON.invalidRange }
        return {}
      case 'number':
        if (typeof value !== 'number' || !Number.isFinite(value)) return { reason: REASON.invalidType }
        if ((def.min !== undefined && value < def.min) || (def.max !== undefined && value > def.max)) return { reason: REASON.invalidRange }
        return {}
      case 'string':
        if (typeof value !== 'string' || value === '') return { reason: REASON.invalidType }
        if (def.max_length && [...value].length > def.max_length) return { reason: REASON.invalidRange }
        return {}
      case 'uuid':
        return typeof value === 'string' && isUUID(value) ? {} : { reason: REASON.invalidType }
      case 'enum':
        if (typeof value !== 'string') return { reason: REASON.invalidType }
        return this.enums.get(def.enum_ref)?.has(value) ? {} : { reason: REASON.invalidEnum }
      default:
        return { reason: REASON.invalidType }
    }
  }
}
