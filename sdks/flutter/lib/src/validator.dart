// Pulse v1 事件契约校验器（纯 Dart，无 Flutter 依赖）。
import 'dart:convert';

import 'catalog.g.dart' as generated;

class EnvelopeError implements Exception {
  final int status;
  final String code;
  final String? field;
  final String message;

  EnvelopeError(this.status, this.code, this.message, {this.field});

  Map<String, dynamic> toJson() => {
        'status': status,
        'code': code,
        if (field != null) 'field': field,
        'message': message,
      };

  @override
  String toString() => 'EnvelopeError($status, $code, $field, $message)';
}

class EventResult {
  final int index;
  String? eventId;
  String status;
  String? reason;
  String? field;

  EventResult({required this.index, this.eventId, this.status = 'rejected', this.reason, this.field});

  Map<String, dynamic> toJson() => {
        'index': index,
        if (eventId != null) 'event_id': eventId,
        'status': status,
        if (reason != null && reason!.isNotEmpty) 'reason': reason,
        if (field != null && field!.isNotEmpty) 'field': field,
      };
}

class BatchResult {
  final String batchId;
  int accepted = 0;
  int duplicated = 0;
  int rejected = 0;
  final List<EventResult> results;

  BatchResult({required this.batchId, required this.results});

  Map<String, dynamic> toJson() => {
        'batch_id': batchId,
        'accepted': accepted,
        'duplicated': duplicated,
        'rejected': rejected,
        'results': results.map((e) => e.toJson()).toList(),
      };
}

class ParsedBatch {
  final int schemaVersion;
  final String batchId;
  final DateTime sentAt;
  final Map<String, dynamic> context;
  final List<Map<String, dynamic>> events;

  ParsedBatch({
    required this.schemaVersion,
    required this.batchId,
    required this.sentAt,
    required this.context,
    required this.events,
  });
}

final _eventNameRe = RegExp(r'^[a-z][a-z0-9_]{0,63}$');
final _uuidRe = RegExp(r'^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$');
final _subjectRefRe = RegExp(r'^[A-Za-z0-9][A-Za-z0-9_.:-]{7,127}$');
final _utcTimeRe = RegExp(r'^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z$');

const _sensitive = <String>{
  'email', 'phone', 'student_id', 'password', 'token', 'credential', 'secret', 'content',
  'post_content', 'search_term', 'url', 'webview_url', 'full_ip', 'ip', 'device_name',
  'user_agent', 'school', 'dormitory', 'address', 'latitude', 'longitude', 'grade', 'score',
  'salary', 'payment_data', 'qr_code', 'teacher_name', 'teacher_rating', 'feedback_text',
  'raw_error',
};

bool _isUUID(Object? v) => v is String && _uuidRe.hasMatch(v);
bool _isPosInt(Object? v) => v is int && v > 0;
bool _isNonNegInt(Object? v) => v is int && v >= 0;

DateTime? _parseUtc(Object? raw) {
  if (raw is! String || !_utcTimeRe.hasMatch(raw)) return null;
  return DateTime.tryParse(raw)?.toUtc();
}

class PulseValidator {
  final String project;
  final String source;
  final DateTime now;
  final Map<String, dynamic> catalog;
  final Map<String, dynamic> limits;
  final Map<String, Map<String, dynamic>> events = {};
  final Map<String, Set<String>> enums = {};
  final Set<String> disabled;
  final Set<String> deletedSubjects;
  final Set<String> sdkNames;
  final Set<String> platforms;
  final Set<String> deviceTypes;
  final Set<String> locales;

  PulseValidator({
    required this.project,
    required this.source,
    required this.now,
    List<String> disabled = const [],
    List<String> deletedSubjects = const [],
    Map<String, dynamic>? catalog,
  })  : catalog = catalog ?? (jsonDecode(generated.catalogJson) as Map<String, dynamic>),
        limits = {},
        disabled = disabled.toSet(),
        deletedSubjects = deletedSubjects.toSet(),
        sdkNames = {},
        platforms = {},
        deviceTypes = {},
        locales = {} {
    final cat = this.catalog;
    limits.addAll((cat['limits'] as Map).cast<String, dynamic>());
    sdkNames.addAll((cat['sdk_names'] as List).cast<String>());
    platforms.addAll((cat['platforms'] as List).cast<String>());
    deviceTypes.addAll((cat['device_types'] as List).cast<String>());
    locales.addAll((cat['locales'] as List).cast<String>());
    final enumMap = (cat['enums'] as Map).cast<String, dynamic>();
    enumMap.forEach((k, v) => enums[k] = (v as List).cast<String>().toSet());
    final projects = (cat['projects'] as Map).cast<String, dynamic>();
    if (!projects.containsKey(project)) {
      throw ArgumentError('unknown project template: $project');
    }
    void addEvents(Map<String, dynamic> map) {
      map.forEach((name, def) {
        events[name] = (def as Map).cast<String, dynamic>();
      });
    }
    addEvents(((cat['shared_events'] as Map).cast<String, dynamic>()));
    addEvents(((projects[project] as Map)['events'] as Map).cast<String, dynamic>());
  }

  bool _withinWindow(DateTime t) {
    final past = now.subtract(Duration(days: limits['max_past_days'] as int));
    final future = now.add(Duration(seconds: limits['max_future_seconds'] as int));
    return !t.isBefore(past) && !t.isAfter(future);
  }

  ({ParsedBatch? batch, EnvelopeError? error}) parseEnvelope(String body) {
    final bytes = utf8.encode(body);
    if (bytes.length > (limits['max_body_bytes'] as int)) {
      return (batch: null, error: EnvelopeError(422, 'batch_too_large', 'request body exceeds limit'));
    }
    dynamic decoded;
    try {
      decoded = jsonDecode(body);
    } catch (_) {
      return (batch: null, error: EnvelopeError(400, 'invalid_json', 'malformed JSON batch'));
    }
    if (decoded is! Map<String, dynamic>) {
      return (batch: null, error: EnvelopeError(400, 'invalid_json', 'batch must be a JSON object'));
    }
    final top = decoded;
    for (final key in top.keys) {
      if (!const {'schema_version', 'batch_id', 'sent_at', 'context', 'events'}.contains(key)) {
        return (batch: null, error: EnvelopeError(422, 'forbidden_field', 'unknown or forbidden field', field: key));
      }
    }
    final schemaVersion = top['schema_version'];
    if (!_isPosInt(schemaVersion)) {
      return (batch: null, error: EnvelopeError(422, 'invalid_schema_version', 'schema_version must be a positive integer', field: 'schema_version'));
    }
    if (schemaVersion != catalog['schema_version']) {
      return (batch: null, error: EnvelopeError(422, 'unsupported_version', 'unsupported schema_version', field: 'schema_version'));
    }
    if (!_isUUID(top['batch_id'])) {
      return (batch: null, error: EnvelopeError(422, 'invalid_field', 'batch_id must be a UUID', field: 'batch_id'));
    }
    final sentAt = _parseUtc(top['sent_at']);
    if (sentAt == null) {
      return (batch: null, error: EnvelopeError(422, 'invalid_time', 'sent_at must be RFC 3339 UTC timestamp', field: 'sent_at'));
    }
    if (!_withinWindow(sentAt)) {
      return (batch: null, error: EnvelopeError(422, 'invalid_time', 'sent_at outside accepted window', field: 'sent_at'));
    }
    if (!top.containsKey('context')) {
      return (batch: null, error: EnvelopeError(422, 'invalid_field', 'context is required', field: 'context'));
    }
    final ctxRes = _parseContext(top['context']);
    if (ctxRes.error != null) return (batch: null, error: ctxRes.error);
    final eventsRaw = top['events'];
    if (eventsRaw is! List) {
      return (batch: null, error: EnvelopeError(422, 'invalid_field', 'events must be an array', field: 'events'));
    }
    if (eventsRaw.isEmpty) {
      return (batch: null, error: EnvelopeError(422, 'empty_batch', 'events must not be empty', field: 'events'));
    }
    if (eventsRaw.length > (limits['max_events_per_batch'] as int)) {
      return (batch: null, error: EnvelopeError(422, 'batch_too_many_events', 'too many events in batch', field: 'events'));
    }
    final evList = <Map<String, dynamic>>[];
    for (final raw in eventsRaw) {
      if (raw is Map<String, dynamic>) {
        evList.add(raw);
      } else {
        evList.add(const <String, dynamic>{});
      }
    }
    return (
      batch: ParsedBatch(
        schemaVersion: schemaVersion as int,
        batchId: top['batch_id'] as String,
        sentAt: sentAt,
        context: ctxRes.context!,
        events: evList,
      ),
      error: null,
    );
  }

  ({Map<String, dynamic>? context, EnvelopeError? error}) _parseContext(dynamic ctx) {
    if (ctx is! Map<String, dynamic>) {
      return (context: null, error: EnvelopeError(422, 'invalid_field', 'context must be an object', field: 'context'));
    }
    for (final key in ctx.keys) {
      if (!const {'sdk', 'app', 'device', 'config_version'}.contains(key)) {
        return (context: null, error: EnvelopeError(422, 'forbidden_field', 'unknown or forbidden field', field: 'context.$key'));
      }
    }
    final sdk = ctx['sdk'];
    if (sdk is! Map<String, dynamic>) {
      return (context: null, error: EnvelopeError(422, 'invalid_field', 'field must be an object', field: 'context.sdk'));
    }
    for (final k in sdk.keys) {
      if (!const {'name', 'version'}.contains(k)) {
        return (context: null, error: EnvelopeError(422, 'forbidden_field', 'unknown or forbidden field', field: 'context.sdk.$k'));
      }
    }
    if (sdk['name'] is! String || sdk['version'] is! String) {
      return (context: null, error: EnvelopeError(422, 'invalid_field', 'sdk fields must be strings', field: 'context.sdk'));
    }
    if (!sdkNames.contains(sdk['name'])) {
      return (context: null, error: EnvelopeError(422, 'invalid_field', 'sdk name is not registered', field: 'context.sdk.name'));
    }
    final sdkVersion = sdk['version'] as String;
    if (sdkVersion.isEmpty || sdkVersion.runes.length > 32) {
      return (context: null, error: EnvelopeError(422, 'invalid_field', 'sdk version invalid', field: 'context.sdk.version'));
    }
    final app = ctx['app'];
    if (app is! Map<String, dynamic>) {
      return (context: null, error: EnvelopeError(422, 'invalid_field', 'field must be an object', field: 'context.app'));
    }
    for (final k in app.keys) {
      if (!const {'version', 'build'}.contains(k)) {
        return (context: null, error: EnvelopeError(422, 'forbidden_field', 'unknown or forbidden field', field: 'context.app.$k'));
      }
    }
    if (app['version'] is! String || app['build'] is! String) {
      return (context: null, error: EnvelopeError(422, 'invalid_field', 'app fields must be strings', field: 'context.app'));
    }
    final appVersion = app['version'] as String;
    final appBuild = app['build'] as String;
    if (appVersion.isEmpty || appVersion.runes.length > 32) {
      return (context: null, error: EnvelopeError(422, 'invalid_field', 'app version invalid', field: 'context.app.version'));
    }
    if (appBuild.isEmpty || appBuild.runes.length > 32) {
      return (context: null, error: EnvelopeError(422, 'invalid_field', 'app build invalid', field: 'context.app.build'));
    }
    Map<String, dynamic>? device;
    if (ctx.containsKey('device')) {
      if (source == 'server') {
        return (context: null, error: EnvelopeError(422, 'forbidden_field', 'server source must omit device', field: 'context.device'));
      }
      final dev = ctx['device'];
      if (dev is! Map<String, dynamic>) {
        return (context: null, error: EnvelopeError(422, 'invalid_field', 'field must be an object', field: 'context.device'));
      }
      for (final k in dev.keys) {
        if (!const {'platform', 'os_version', 'device_type', 'locale'}.contains(k)) {
          return (context: null, error: EnvelopeError(422, 'forbidden_field', 'unknown or forbidden field', field: 'context.device.$k'));
        }
      }
      if (dev['platform'] is! String) {
        return (context: null, error: EnvelopeError(422, 'invalid_field', 'platform required', field: 'context.device.platform'));
      }
      if (!platforms.contains(dev['platform'])) {
        return (context: null, error: EnvelopeError(422, 'invalid_enum', 'unknown platform', field: 'context.device.platform'));
      }
      if (dev.containsKey('os_version')) {
        if (dev['os_version'] is! String) {
          return (context: null, error: EnvelopeError(422, 'invalid_field', 'must be string', field: 'context.device.os_version'));
        }
        if ((dev['os_version'] as String).runes.length > 32) {
          return (context: null, error: EnvelopeError(422, 'invalid_field', 'os_version too long', field: 'context.device.os_version'));
        }
      }
      if (dev.containsKey('device_type')) {
        if (dev['device_type'] is! String) {
          return (context: null, error: EnvelopeError(422, 'invalid_field', 'must be string', field: 'context.device.device_type'));
        }
        if (!deviceTypes.contains(dev['device_type'])) {
          return (context: null, error: EnvelopeError(422, 'invalid_enum', 'unknown device_type', field: 'context.device.device_type'));
        }
      }
      if (dev.containsKey('locale')) {
        if (dev['locale'] is! String) {
          return (context: null, error: EnvelopeError(422, 'invalid_field', 'must be string', field: 'context.device.locale'));
        }
        if (!locales.contains(dev['locale'])) {
          return (context: null, error: EnvelopeError(422, 'invalid_enum', 'unsupported locale', field: 'context.device.locale'));
        }
      }
      device = dev;
    } else if (source == 'client') {
      return (context: null, error: EnvelopeError(422, 'invalid_field', 'device is required for client source', field: 'context.device'));
    }
    int? configVersion;
    if (ctx.containsKey('config_version')) {
      if (source == 'server') {
        return (context: null, error: EnvelopeError(422, 'forbidden_field', 'server source must omit config_version', field: 'context.config_version'));
      }
      if (!_isNonNegInt(ctx['config_version'])) {
        return (context: null, error: EnvelopeError(422, 'invalid_field', 'config_version must be a non-negative integer', field: 'context.config_version'));
      }
      configVersion = ctx['config_version'] as int;
    } else if (source == 'client') {
      return (context: null, error: EnvelopeError(422, 'invalid_field', 'config_version is required for client source', field: 'context.config_version'));
    }
    return (
      context: {
        'sdk': {'name': sdk['name'], 'version': sdkVersion},
        'app': {'version': appVersion, 'build': appBuild},
        if (device != null) 'device': device,
        if (configVersion != null) 'config_version': configVersion,
      },
      error: null
    );
  }

  BatchResult validateEvents(ParsedBatch batch) {
    final results = <EventResult>[];
    final seen = <String, String>{};
    final out = BatchResult(batchId: batch.batchId, results: results);
    for (var i = 0; i < batch.events.length; i++) {
      final res = _validateOne(i, batch.events[i]);
      final digest = jsonEncode(batch.events[i]);
      if (res.status == 'accepted') {
        final prev = seen[res.eventId];
        if (prev != null) {
          if (prev == digest) {
            res.status = 'duplicated';
            res.reason = null;
            res.field = null;
          } else {
            res.status = 'rejected';
            res.reason = 'id_conflict';
            res.field = null;
          }
        } else {
          seen[res.eventId!] = digest;
        }
      }
      switch (res.status) {
        case 'accepted':
          out.accepted++;
          break;
        case 'duplicated':
          out.duplicated++;
          break;
        default:
          out.rejected++;
      }
      results.add(res);
    }
    return out;
  }

  EventResult _validateOne(int index, Map<String, dynamic> obj) {
    final out = EventResult(index: index);
    final rawLen = utf8.encode(jsonEncode(obj)).length;
    if (rawLen > (limits['max_event_bytes'] as int)) {
      out.reason = 'event_too_large';
      return out;
    }
    final eventId = obj['event_id'];
    if (_isUUID(eventId)) out.eventId = eventId as String;
    final allowed = <String>{'event_id', 'event_version', 'event', 'type', 'occurred_at', 'properties'};
    if (source == 'client') {
      allowed.addAll(['anonymous_id', 'session_id', 'sequence']);
    } else {
      allowed.add('subject_ref');
    }
    for (final key in obj.keys) {
      if (!allowed.contains(key)) {
        out.reason = 'forbidden_field';
        out.field = key;
        return out;
      }
    }
    if (out.eventId == null) {
      out.reason = 'invalid_event_id';
      return out;
    }
    final occurredAt = _parseUtc(obj['occurred_at']);
    if (occurredAt == null || !_withinWindow(occurredAt)) {
      out.reason = 'invalid_time';
      out.field = 'occurred_at';
      return out;
    }
    final eventName = obj['event'];
    if (eventName is! String || !_eventNameRe.hasMatch(eventName)) {
      out.reason = 'unknown_event';
      out.field = 'event';
      return out;
    }
    final def = events[eventName];
    if (def == null) {
      out.reason = 'unknown_event';
      out.field = 'event';
      return out;
    }
    final eventVersion = obj['event_version'];
    if (!_isPosInt(eventVersion) || eventVersion != def['version']) {
      out.reason = 'unsupported_version';
      out.field = 'event_version';
      return out;
    }
    if (disabled.contains(eventName)) {
      out.reason = 'disabled';
      return out;
    }
    if (obj['type'] != def['type']) {
      out.reason = 'invalid_type';
      out.field = 'type';
      return out;
    }
    final sources = (def['sources'] as List).cast<String>();
    if (!sources.contains(source) || (source == 'server' && def['subject_ref_required'] != true)) {
      out.reason = 'invalid_source';
      out.field = 'event';
      return out;
    }
    final propRes = _validateProperties(obj['properties'], def);
    if (propRes.reason != null) {
      out.reason = propRes.reason;
      out.field = propRes.field;
      return out;
    }
    final props = propRes.props!;
    if (source == 'server') {
      final subjectRef = obj['subject_ref'];
      if (subjectRef is! String || !_subjectRefRe.hasMatch(subjectRef)) {
        out.reason = 'invalid_field';
        out.field = 'subject_ref';
        return out;
      }
      if (deletedSubjects.contains(subjectRef)) {
        out.reason = 'deleted_subject';
        return out;
      }
    } else {
      if (!_isUUID(obj['anonymous_id'])) {
        out.reason = 'invalid_field';
        out.field = 'anonymous_id';
        return out;
      }
      if (deletedSubjects.contains(obj['anonymous_id'])) {
        out.reason = 'deleted_subject';
        return out;
      }
      final trigger = props['trigger'];
      final background = trigger == 'background' || def['foreground'] == false;
      if (obj.containsKey('session_id')) {
        if (!_isUUID(obj['session_id'])) {
          out.reason = 'invalid_field';
          out.field = 'session_id';
          return out;
        }
      } else if (!background) {
        out.reason = 'invalid_field';
        out.field = 'session_id';
        return out;
      }
      if (obj.containsKey('sequence')) {
        if (!_isNonNegInt(obj['sequence'])) {
          out.reason = 'invalid_field';
          out.field = 'sequence';
          return out;
        }
      } else if (!background) {
        out.reason = 'invalid_field';
        out.field = 'sequence';
        return out;
      }
    }
    out.status = 'accepted';
    return out;
  }

  ({Map<String, dynamic>? props, String? reason, String? field}) _validateProperties(dynamic rawProps, Map<String, dynamic> def) {
    final props = <String, dynamic>{};
    final declared = (def['properties'] as Map).cast<String, dynamic>();
    if (rawProps != null) {
      if (rawProps is! Map<String, dynamic>) {
        return (props: null, reason: 'invalid_type', field: 'properties');
      }
      if (rawProps.length > (limits['max_properties'] as int)) {
        return (props: null, reason: 'too_many_properties', field: 'properties');
      }
      for (final entry in rawProps.entries) {
        if (_sensitive.contains(entry.key.toLowerCase()) || !declared.containsKey(entry.key)) {
          return (props: null, reason: 'forbidden_field', field: entry.key);
        }
        final pdef = (declared[entry.key] as Map).cast<String, dynamic>();
        final err = _validatePropertyValue(entry.value, pdef);
        if (err != null) return (props: null, reason: err, field: entry.key);
        props[entry.key] = entry.value;
      }
    }
    for (final req in ((def['required'] as List?) ?? const []).cast<String>()) {
      if (!props.containsKey(req)) {
        return (props: null, reason: 'missing_property', field: req);
      }
    }
    for (final rawRule in ((def['required_when'] as List?) ?? const [])) {
      final rule = (rawRule as Map).cast<String, dynamic>();
      final when = (rule['when'] as Map).cast<String, dynamic>();
      final prop = when['property'] as String;
      if (props.containsKey(prop) && props[prop] == when['equals']) {
        for (final req in (rule['required'] as List).cast<String>()) {
          if (!props.containsKey(req)) {
            return (props: null, reason: 'missing_property', field: req);
          }
        }
      }
    }
    return (props: props, reason: null, field: null);
  }

  String? _validatePropertyValue(dynamic value, Map<String, dynamic> def) {
    var pdef = def;
    if (def['type'] == 'ref') {
      pdef = {'type': 'enum', 'enum_ref': def['ref']};
    }
    switch (pdef['type']) {
      case 'boolean':
        return value is bool ? null : 'invalid_type';
      case 'integer':
        if (value is! int) return 'invalid_type';
        final min = pdef['min'];
        final max = pdef['max'];
        if ((min != null && value < min) || (max != null && value > max)) return 'invalid_range';
        return null;
      case 'number':
        if (value is! num || value.isNaN || value.isInfinite) return 'invalid_type';
        final min = pdef['min'];
        final max = pdef['max'];
        if ((min != null && value < min) || (max != null && value > max)) return 'invalid_range';
        return null;
      case 'string':
        if (value is! String || value.isEmpty) return 'invalid_type';
        final maxLen = pdef['max_length'];
        if (maxLen != null && value.runes.length > (maxLen as int)) return 'invalid_range';
        return null;
      case 'uuid':
        return _isUUID(value) ? null : 'invalid_type';
      case 'enum':
        if (value is! String) return 'invalid_type';
        final values = enums[pdef['enum_ref']] ?? const <String>{};
        return values.contains(value) ? null : 'invalid_enum';
      default:
        return 'invalid_type';
    }
  }
}
