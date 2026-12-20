import 'dart:convert';
import 'dart:math';

import 'catalog.g.dart' as generated;

class EventConfig {
  final bool enabled;
  final double sampleRate;
  const EventConfig({required this.enabled, required this.sampleRate});
}

class ConfigSnapshot {
  final int revision;
  final bool enabled;
  final int ttlSeconds;
  final int flushIntervalSeconds;
  final int batchSize;
  final Map<String, EventConfig> events;

  const ConfigSnapshot({
    required this.revision,
    required this.enabled,
    required this.ttlSeconds,
    required this.flushIntervalSeconds,
    required this.batchSize,
    required this.events,
  });

  static ConfigSnapshot builtinMinimal() => const ConfigSnapshot(
        revision: 0,
        enabled: true,
        ttlSeconds: 21600,
        flushIntervalSeconds: 30,
        batchSize: 20,
        events: {
          'app_first_opened': EventConfig(enabled: true, sampleRate: 1),
          'app_opened': EventConfig(enabled: true, sampleRate: 1),
          'app_updated': EventConfig(enabled: true, sampleRate: 1),
          'app_startup_completed': EventConfig(enabled: true, sampleRate: 1),
          'screen_viewed': EventConfig(enabled: true, sampleRate: 1),
        },
      );

  static ConfigSnapshot fromJson(Map<String, dynamic> map) {
    final events = <String, EventConfig>{};
    final rawEvents = map['events'];
    if (rawEvents is Map) {
      rawEvents.forEach((key, value) {
        if (value is Map) {
          events[key as String] = EventConfig(
            enabled: value['enabled'] == true,
            sampleRate: (value['sample_rate'] as num?)?.toDouble() ?? 0,
          );
        }
      });
    }
    return ConfigSnapshot(
      revision: (map['revision'] as num?)?.toInt() ?? 0,
      enabled: map['enabled'] == true,
      ttlSeconds: (map['ttl_seconds'] as num?)?.toInt() ?? 21600,
      flushIntervalSeconds: (map['flush_interval_seconds'] as num?)?.toInt() ?? 30,
      batchSize: (map['batch_size'] as num?)?.toInt() ?? 20,
      events: events,
    );
  }

  Map<String, dynamic> toJson() => {
        'revision': revision,
        'enabled': enabled,
        'ttl_seconds': ttlSeconds,
        'flush_interval_seconds': flushIntervalSeconds,
        'batch_size': batchSize,
        'events': {
          for (final e in events.entries) e.key: {'enabled': e.value.enabled, 'sample_rate': e.value.sampleRate}
        },
      };
}

/// 配置缓存按 endpoint + 环境别名 + 授权代次隔离。
abstract class ConfigCache {
  Future<Map<String, dynamic>?> read(String scopeKey);
  Future<void> write(String scopeKey, Map<String, dynamic> value);
  Future<void> remove(String scopeKey);
}

class InMemoryConfigCache implements ConfigCache {
  final Map<String, Map<String, dynamic>> _values = {};
  @override
  Future<Map<String, dynamic>?> read(String scopeKey) async => _values[scopeKey];
  @override
  Future<void> write(String scopeKey, Map<String, dynamic> value) async => _values[scopeKey] = value;
  @override
  Future<void> remove(String scopeKey) async => _values.remove(scopeKey);
}

/// 固定分桶采样：与事件名无关，曝光与匹配点击落入相同桶。
class StableSampler {
  static int bucket(String scopeKey, String anonymousId, int samplingVersion) {
    final input = '$scopeKey|$samplingVersion|$anonymousId';
    var hash = 0x811c9dc5;
    for (final code in input.codeUnits) {
      hash ^= code;
      hash = (hash * 0x01000193) & 0xffffffff;
    }
    return hash % 10000;
  }

  static bool sampled({required String scopeKey, required String anonymousId, required double rate, int samplingVersion = 1}) {
    if (rate >= 1) return true;
    if (rate <= 0) return false;
    return bucket(scopeKey, anonymousId, samplingVersion) < (rate * 10000).round();
  }
}

class ConfigDecision {
  final bool allowed;
  final String? reason;
  final int version;
  const ConfigDecision(this.allowed, this.reason, this.version);
}

/// 配置管理器：本地允许列表 ∩ 远程启用 ∩ 已发布定义 ∩ 当前授权，远程只能收窄。
class ConfigManager {
  final String scopeKey;
  final int consentEpoch;
  final Set<String> localAllowedEvents;
  final Set<String> publishedEvents;
  final ConfigCache cache;
  final DateTime Function() now;

  ConfigSnapshot? _snapshot;
  DateTime? _fetchedAt;
  DateTime? _expiresAt;
  String? _etag;
  String? lastRawBody;
  bool paused = false;

  ConfigManager({
    required this.scopeKey,
    required this.consentEpoch,
    required this.localAllowedEvents,
    required this.publishedEvents,
    required this.cache,
    DateTime Function()? now,
  }) : now = now ?? DateTime.now;

  ConfigSnapshot? get snapshot => _snapshot;
  int get revision => _snapshot?.revision ?? 0;
  int get flushIntervalSeconds => _snapshot?.flushIntervalSeconds ?? 30;
  int get batchSize => _snapshot?.batchSize ?? 20;
  String? get etag => _etag;
  bool get hasValidConfig => _snapshot != null && _expiresAt != null && now().toUtc().isBefore(_expiresAt!);
  bool get expired => _snapshot != null && _expiresAt != null && !now().toUtc().isBefore(_expiresAt!);

  Future<void> loadCached() async {
    final raw = await cache.read(scopeKey);
    if (raw == null) return;
    final snapshot = ConfigSnapshot.fromJson(raw);
    final expiresAt = DateTime.tryParse((raw['expires_at'] as String?) ?? '')?.toUtc() ?? now().toUtc();
    if (_snapshot == null || snapshot.revision >= _snapshot!.revision) {
      _snapshot = snapshot;
      _etag = raw['etag'] as String?;
      _expiresAt = expiresAt;
      _fetchedAt = DateTime.tryParse((raw['fetched_at'] as String?) ?? '')?.toUtc();
    }
  }

  Future<void> applyRemote({required String? etag, required Map<String, dynamic> snapshotJson, required DateTime fetchedAt}) async {
    final remote = ConfigSnapshot.fromJson(snapshotJson);
    final current = _snapshot;
    if (current != null && remote.revision < current.revision) {
      // 拒绝旧 revision 覆盖新配置。
      return;
    }
    _snapshot = remote;
    _etag = etag;
    _fetchedAt = fetchedAt.toUtc();
    _expiresAt = fetchedAt.toUtc().add(Duration(seconds: remote.ttlSeconds));
    lastRawBody = jsonEncode(snapshotJson);
    await cache.write(scopeKey, {
      ...snapshotJson,
      'etag': etag,
      'fetched_at': _fetchedAt!.toIso8601String(),
      'expires_at': _expiresAt!.toIso8601String(),
    });
  }

  Future<void> invalidateEtag() async => _etag = null;

  /// 304 Not Modified：沿用快照并按当前时间重新计算 TTL。
  Future<void> touch(DateTime fetchedAt) async {
    if (_snapshot == null) return;
    _fetchedAt = fetchedAt.toUtc();
    _expiresAt = fetchedAt.toUtc().add(Duration(seconds: _snapshot!.ttlSeconds));
    final raw = await cache.read(scopeKey);
    await cache.write(scopeKey, {
      ..._snapshot!.toJson(),
      'etag': _etag,
      'fetched_at': _fetchedAt!.toIso8601String(),
      'expires_at': _expiresAt!.toIso8601String(),
      if (raw != null && raw['etag'] != null) 'etag': raw['etag'],
    });
  }

  /// 当前是否允许新增采集；配置过期后暂停新增直到成功续期。
  bool canCollectNew() {
    if (_snapshot == null) return true; // 首次使用构建批准的最小集合
    if (!_snapshot!.enabled) return false;
    if (expired) return false;
    return !paused;
  }

  ConfigDecision check(String eventName, {required String anonymousId}) {
    if (!canCollectNew()) return ConfigDecision(false, expired ? 'config_expired' : 'disabled', revision);
    if (!localAllowedEvents.contains(eventName)) return ConfigDecision(false, 'not_allowed_locally', revision);
    if (!publishedEvents.contains(eventName)) return ConfigDecision(false, 'not_published', revision);
    final snapshot = _snapshot ?? ConfigSnapshot.builtinMinimal();
    final remote = snapshot.events[eventName];
    if (remote == null) return ConfigDecision(false, 'disabled_remote', snapshot.revision);
    if (!remote.enabled) return ConfigDecision(false, 'disabled_remote', snapshot.revision);
    if (!StableSampler.sampled(scopeKey: scopeKey, anonymousId: anonymousId, rate: remote.sampleRate)) {
      return ConfigDecision(false, 'sampled_out', snapshot.revision);
    }
    return ConfigDecision(true, null, snapshot.revision);
  }

  /// 6 小时 + ±10% 抖动刷新间隔。
  Duration nextRefreshDelay([Random? random]) {
    final rng = random ?? Random.secure();
    final jitter = 0.9 + rng.nextDouble() * 0.2;
    return Duration(milliseconds: ((_snapshot?.ttlSeconds ?? 21600) * 1000 * jitter).round());
  }

  /// 仅允许配置检查：配置过期时仍可请求续期。
  Future<void> clearForOptOut() async {
    _snapshot = null;
    _etag = null;
    _expiresAt = null;
    await cache.remove(scopeKey);
  }
}

/// 从生成目录读取已登记事件名，供运行期约束使用。
Set<String> catalogEventNames() {
  final cat = jsonDecode(generated.catalogJson) as Map<String, dynamic>;
  final names = <String>{};
  names.addAll((cat['shared_events'] as Map).keys.cast<String>());
  final events = ((cat['projects'] as Map)['lumaris'] as Map)['events'] as Map;
  names.addAll(events.keys.cast<String>());
  return names;
}

/// 构建期已批准事件集合校验（与目录事件名求交）。
Set<String> sanitizeLocalAllowlist(Iterable<String> allowed) {
  final catalog = catalogEventNames();
  return allowed.where(catalog.contains).toSet();
}
