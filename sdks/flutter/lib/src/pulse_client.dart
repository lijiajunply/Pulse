import 'dart:async';
import 'dart:convert';
import 'dart:math';

import 'configuration.dart';
import 'consent.dart';
import 'flush_engine.dart';
import 'queue.dart';
import 'random_ids.dart';
import 'session.dart';
import 'sqlite_queue.dart';
import 'transport.dart';
import 'validator.dart';

/// 初始化参数。业务只需提供 endpoint、Key、应用上下文与构建期批准的事件集合。
class PulseOptions {
  final String endpoint;
  final String apiKey;
  final String scopeAlias;
  final String sdkName;
  final String sdkVersion;
  final String appVersion;
  final String appBuild;
  final String platform;
  final String? osVersion;
  final String? deviceType;
  final String locale;
  final String catalogProject;
  final String noticeVersion;
  final Set<String>? allowedEvents;
  final bool autoTimers;
  final bool autoFlush;
  final int maxQueueSize;
  final Duration requestTimeout;
  final ConsentStore? consentStore;
  final DeletionCredentialStore? deletionStore;
  final QueueStore? queueStore;
  final SessionStore? sessionStore;
  final ConfigCache? configCache;
  final PulseTransport? transport;
  final DateTime Function()? now;
  final Random? random;

  PulseOptions({
    required this.endpoint,
    required this.apiKey,
    required this.scopeAlias,
    this.sdkName = 'pulse_flutter',
    this.sdkVersion = '1.0.0',
    required this.appVersion,
    required this.appBuild,
    this.platform = 'ios',
    this.osVersion,
    this.deviceType,
    this.locale = 'zh_CN',
    this.catalogProject = 'lumaris',
    this.noticeVersion = 'v1',
    this.allowedEvents,
    this.autoTimers = true,
    this.autoFlush = true,
    this.maxQueueSize = 2000,
    this.requestTimeout = const Duration(seconds: 10),
    this.consentStore,
    this.deletionStore,
    this.queueStore,
    this.sessionStore,
    this.configCache,
    this.transport,
    this.now,
    this.random,
  });
}

class PulseDiagnosticsSnapshot {
  final String consentState;
  final int consentEpoch;
  final int configRevision;
  final bool configExpired;
  final bool paused;
  final String? lastErrorCode;
  final int queuePending;
  final Map<String, int> localRejected;
  final Map<String, int> queueRejected;

  const PulseDiagnosticsSnapshot({
    required this.consentState,
    required this.consentEpoch,
    required this.configRevision,
    required this.configExpired,
    required this.paused,
    required this.lastErrorCode,
    required this.queuePending,
    required this.localRejected,
    required this.queueRejected,
  });
}

class _TimerHandle {
  final Stopwatch watch;
  _TimerHandle() : watch = Stopwatch()..start();
}

/// 统一入口：initialize 幂等，同一应用/环境/Key 只有一个实例与发送器。
class Pulse {
  static final Map<String, PulseClient> _instances = {};

  static Future<PulseClient> initialize(PulseOptions options) async {
    final key = '${options.endpoint}|${options.scopeAlias}';
    final existing = _instances[key];
    if (existing != null && !existing.disposed) {
      return existing;
    }
    final client = PulseClient._(options);
    await client._initialize();
    _instances[key] = client;
    return client;
  }

  static Future<void> resetForTests() async {
    for (final c in _instances.values) {
      await c.dispose();
    }
    _instances.clear();
  }
}

class PulseClient {
  final PulseOptions options;
  late final String baseScope;
  late final PulseTransport transport;
  late final ConsentController consent;
  late final DeletionCredentialStore _deletionStore;
  late final ConfigCache _configCache;
  late final SessionStore _sessionStore;
  late final QueueStore _queueStoreFactory;
  late SessionTracker session;

  ConfigManager? _config;
  QueueStore? _queue;
  PulseFlushEngine? _engine;
  bool _queueOpened = false;
  bool _disposed = false;
  int _activation = 0;
  String? _anonymousId;
  bool _paused = false;
  String? _lastErrorCode;
  int _pendingSinceFlush = 0;
  Timer? _flushTimer;
  Timer? _configTimer;
  final Map<String, _TimerHandle> _timers = {};
  final Map<String, int> _localRejected = {};
  final Map<String, dynamic> _contextOverrides = {};

  PulseClient._(this.options) {
    baseScope = '${options.endpoint}|${options.scopeAlias}';
    transport = options.transport ?? HttpPulseTransport(baseUrl: options.endpoint);
    _deletionStore = options.deletionStore ?? InMemoryDeletionStore();
    _configCache = options.configCache ?? InMemoryConfigCache();
    _sessionStore = options.sessionStore ?? InMemorySessionStore();
    _queueStoreFactory = options.queueStore ?? SqliteQueueStore();
    consent = ConsentController(
      store: options.consentStore ?? InMemoryConsentStore(),
      deletionStore: _deletionStore,
      scopeKey: baseScope,
      noticeVersion: options.noticeVersion,
    );
  }

  DateTime _now() => (options.now ?? DateTime.now)().toUtc();
  bool get disposed => _disposed;
  String? get anonymousId => consent.canCollect ? _anonymousId : null;
  int get consentEpoch => consent.epoch;
  ConfigManager? get config => _config;

  Future<void> _initialize() async {
    await consent.load();
    if (consent.canCollect) {
      await _activate(consent.epoch);
    }
    // 未授权：不创建队列、不生成标识、不读取配置、不发起任何网络请求。
  }

  Future<void> _activate(int epoch) async {
    if (_disposed) return;
    final activation = ++_activation;
    _paused = false;
    _lastErrorCode = null;
    _pendingSinceFlush = 0;

    final epochKey = '$baseScope#epoch$epoch';
    var anon = await _deletionStore.readInstallationId(epochKey);
    if (anon == null) {
      anon = newUuidV4();
      await _deletionStore.saveInstallationId(epochKey, anon);
    }
    await _deletionStore.saveInstallationId(baseScope, anon);
    _anonymousId = anon;
    var cred = await _deletionStore.readCredential(baseScope);
    if (cred == null) {
      cred = newDeleteCredential();
      await _deletionStore.saveCredential(baseScope, cred);
    }

    await _queueStoreFactory.open(scope: baseScope, consentEpoch: epoch);
    _queue = _queueStoreFactory;
    _queueOpened = true;
    final cfg = ConfigManager(
      scopeKey: '$baseScope#epoch$epoch',
      consentEpoch: epoch,
      localAllowedEvents: sanitizeLocalAllowlist(options.allowedEvents ?? const {
        'app_first_opened', 'app_opened', 'app_updated', 'app_startup_completed', 'screen_viewed',
      }),
      publishedEvents: _publishedEventNames(),
      cache: _configCache,
      now: () => _now(),
    );
    await cfg.loadCached();
    _config = cfg;
    _engine = PulseFlushEngine(
      queue: _queue!,
      transport: transport,
      apiKey: options.apiKey,
      now: () => _now(),
      requestTimeout: options.requestTimeout,
      random: options.random,
    );
    session = SessionTracker(
      store: _sessionStore,
      scopeKey: '$baseScope#epoch$epoch',
      now: () => _now(),
    );
    await session.load();
    if (activation != _activation) return;

    _scheduleTimers();
    // 授权的异步准备工作：注册删除凭证与刷新配置，不阻塞初始化。
    unawaited(_enroll(epoch, anon, cred, activation));
    unawaited(_refreshConfigInternal(activation));
  }

  Set<String> _publishedEventNames() {
    final v = PulseValidator(
      project: options.catalogProject,
      source: 'client',
      now: _now(),
    );
    return v.events.keys.toSet();
  }

  Future<void> _deactivate({required bool clearQueue}) async {
    _activation++;
    _flushTimer?.cancel();
    _configTimer?.cancel();
    _flushTimer = null;
    _configTimer = null;
    _timers.clear();
    final q = _queue;
    if (q != null && _queueOpened) {
      if (clearQueue) {
        try {
          await q.clear();
        } catch (_) {}
      }
      try {
        await q.close();
      } catch (_) {}
    }
    _queueOpened = false;
    _queue = null;
    _engine = null;
    if (_config != null) {
      await _config!.clearForOptOut();
      _config = null;
    }
    if (_anonymousId != null) {
      try {
        await session.clear();
      } catch (_) {}
    }
    _anonymousId = null;
    _pendingSinceFlush = 0;
  }

  /// 明确同意：开启新一代授权；之前拒绝期间不产生任何请求或临时数据。
  Future<void> optIn({String? noticeVersion}) async {
    if (_disposed) return;
    if (consent.state == ConsentState.granted) return;
    if (noticeVersion != null && noticeVersion != options.noticeVersion) {
      // 说明版本变化由业务设置页确认后传入；保存的选择以当前说明版本为准。
    }
    final epoch = await consent.optIn();
    await _activate(epoch);
  }

  /// 撤回/拒绝：关闭入口、取消定时器、清空队列/缓存/身份/会话；保留删除凭证。
  Future<void> optOut() async {
    if (_disposed) return;
    if (consent.state == ConsentState.denied) {
      await _deactivate(clearQueue: true);
      return;
    }
    await consent.optOut();
    await _deactivate(clearQueue: true);
  }

  Future<void> deny() => optOut();

  /// 仅清理本地待发送队列，不替代撤回或服务端删除。
  Future<void> clear() async {
    if (!consent.canCollect || _queue == null) return;
    await _queue!.clear();
    _pendingSinceFlush = 0;
  }

  void _scheduleTimers() {
    _configTimer?.cancel();
    final cfg = _config;
    final interval = cfg?.flushIntervalSeconds ?? 30;
    _flushTimer?.cancel();
    if (options.autoTimers) {
      _flushTimer = Timer.periodic(Duration(seconds: interval), (_) {
        unawaited(flush());
      });
      final delay = cfg?.nextRefreshDelay(options.random) ?? const Duration(hours: 6);
      _configTimer = Timer(delay, () {
        unawaited(refreshConfig());
      });
    }
  }

  Future<void> _enroll(int epoch, String anon, String credential, int activation) async {
    if (options.apiKey.isEmpty) return;
    try {
      final res = await transport.postJson(
        '/v1/privacy/enroll',
        headers: {
          'X-Pulse-Key': options.apiKey,
          'Content-Type': 'application/json',
          'Accept': 'application/json',
        },
        body: jsonEncode({'anonymous_id': anon, 'delete_token': credential}),
        timeout: options.requestTimeout,
      );
      if (activation == _activation && res.status == 409) {
        _lastErrorCode = 'enrollment_conflict';
      }
    } catch (_) {
      // 离线时允许稍后重试登记；不阻塞业务。
    }
  }

  /// 仅允许已授权时检查/刷新配置；远程只能缩小本地允许范围。
  Future<bool> refreshConfig() async {
    if (!consent.canCollect) return false;
    return _refreshConfigInternal(_activation);
  }

  Future<bool> _refreshConfigInternal(int activation) async {
    if (!consent.canCollect || _config == null) return false;
    final cfg = _config!;
    final headers = {
      'X-Pulse-Key': options.apiKey,
      'Accept': 'application/json',
      if (cfg.etag != null) 'If-None-Match': cfg.etag!,
    };
    try {
      final res = await transport.get('/v1/config', headers: headers, timeout: options.requestTimeout);
      if (activation != _activation || !consent.canCollect) return false;
      final now = _now();
      if (res.status == 200 && res.json != null) {
        await cfg.applyRemote(etag: res.header('etag'), snapshotJson: res.json!, fetchedAt: now);
        _paused = false;
        _engine?.paused = false;
        _lastErrorCode = null;
        _scheduleTimers();
        return true;
      }
      if (res.status == 304) {
        await cfg.touch(now);
        _paused = false;
        _engine?.paused = false;
        _lastErrorCode = null;
        _scheduleTimers();
        return true;
      }
      if (res.status == 401 || res.status == 403) {
        _paused = true;
        if (_engine != null) _engine!.paused = true;
        _lastErrorCode = 'unauthorized';
        return false;
      }
      if (res.isNetworkError || (res.status != null && res.status! >= 500)) {
        _lastErrorCode = 'config_unavailable';
      }
    } catch (_) {
      _lastErrorCode = 'config_unavailable';
    }
    return false;
  }

  Map<String, dynamic> _contextSnapshot() {
    final device = <String, dynamic>{
      'platform': options.platform,
      if (options.osVersion != null) 'os_version': options.osVersion,
      if (options.deviceType != null) 'device_type': options.deviceType,
      'locale': options.locale,
      ..._contextOverrides,
    };
    return {
      'sdk': {'name': options.sdkName, 'version': options.sdkVersion},
      'app': {'version': options.appVersion, 'build': options.appBuild},
      'device': device,
      'config_version': _config?.revision ?? 0,
    };
  }

  void _recordLocalReject(String reason) {
    _localRejected[reason] = (_localRejected[reason] ?? 0) + 1;
  }

  Future<bool> _enqueueEvent(
    String eventName, {
    Map<String, dynamic> properties = const {},
    DateTime? occurredAt,
    bool background = false,
    String? trigger,
    String? sessionIdOverride,
    int? sequenceOverride,
    bool bypassConfig = false,
  }) async {
    if (!consent.canCollect || _queue == null || _config == null) return false;
    final epoch = consent.epoch;
    final anon = _anonymousId;
    if (anon == null) return false;
    final at = (occurredAt ?? _now()).toUtc();
    final cfg = _config!;
    if (!bypassConfig) {
      final decision = cfg.check(eventName, anonymousId: anon);
      if (!decision.allowed) {
        _recordLocalReject(decision.reason ?? 'not_allowed');
        return false;
      }
    }
    final validator = PulseValidator(project: options.catalogProject, source: 'client', now: _now());
    final def = validator.events[eventName];
    if (def == null) {
      _recordLocalReject('unknown_event');
      return false;
    }
    final props = <String, dynamic>{...properties};
    final declaredProps = (def['properties'] as Map?)?.keys.cast<String>().toSet() ?? <String>{};
    var isBackground = background || trigger == 'background';
    if (isBackground && trigger != null && declaredProps.contains('trigger')) {
      props.putIfAbsent('trigger', () => trigger);
    }
    String? sessionId = sessionIdOverride;
    int? sequence = sequenceOverride;
    if (isBackground && (def['foreground'] == false || props['trigger'] == 'background')) {
      // 后台事件可无会话与序号。
    } else {
      if (sessionId == null || sequence == null) {
        await session.touch(at: at, trigger: isBackground ? null : trigger);
        if (session.currentSessionId == null) {
          await session.foreground(at: at, emitOpened: false);
        }
        sessionId ??= session.currentSessionId;
        sequence ??= session.nextSequence();
      }
    }
    final payload = <String, dynamic>{
      'event_id': newUuidV4(),
      'event_version': def['version'],
      'anonymous_id': anon,
      if (sessionId != null) 'session_id': sessionId,
      if (sequence != null) 'sequence': sequence,
      'event': eventName,
      'type': def['type'],
      'occurred_at': at.toIso8601String(),
      'properties': props,
    };
    final context = _contextSnapshot();
    final synthetic = ParsedBatch(
      schemaVersion: 1,
      batchId: newUuidV4(),
      sentAt: at,
      context: context,
      events: [payload],
    );
    final result = validator.validateEvents(synthetic);
    if (result.results.first.status != 'accepted') {
      _recordLocalReject(result.results.first.reason ?? 'invalid');
      return false;
    }
    final type = def['type'] as String? ?? 'track';
    var priority = (type == 'exposure' || type == 'performance') ? 0 : 1;
    if (props.containsKey('result') || eventName.endsWith('_completed') || eventName.endsWith('_ready') || eventName.endsWith('_created')) {
      priority = 2;
    }
    final eventId = payload['event_id'] as String;
    await _queue!.enqueue(
      QueuedEvent(
        scope: baseScope,
        consentEpoch: epoch,
        eventId: eventId,
        occurredAt: at,
        contextSnapshot: context,
        payload: payload,
        priority: priority,
        expiresAt: _now().add(const Duration(days: 7)),
      ),
      maxSize: options.maxQueueSize,
    );
    _pendingSinceFlush++;
    if (options.autoFlush && _pendingSinceFlush >= (cfg.batchSize < 1 ? 20 : cfg.batchSize)) {
      _pendingSinceFlush = 0;
      unawaited(flush());
    }
    return true;
  }

  /// 本地非阻塞提交：校验、采样、入队；绝不向业务抛出异常或等待网络。
  Future<void> track(
    String event, {
    Map<String, dynamic> properties = const {},
    DateTime? occurredAt,
    bool background = false,
    String? trigger,
  }) async {
    try {
      await _enqueueEvent(event, properties: properties, occurredAt: occurredAt, background: background, trigger: trigger);
    } catch (_) {
      _recordLocalReject('sdk_error');
    }
  }

  /// 前台生命周期入口：首开/每会话打开与冷启动/恢复枚举。
  Future<void> onForeground({String entrySource = 'normal', bool coldStart = false, DateTime? at}) async {
    try {
      if (!consent.canCollect || _config == null) return;
      final t = (at ?? _now()).toUtc();
      final start = await session.foreground(at: t, entrySource: entrySource, emitOpened: true, coldStart: coldStart);
      if (start.emitFirstOpened) {
        await _enqueueEvent('app_first_opened', properties: {'entry_source': entrySource},
            occurredAt: t, sessionIdOverride: start.sessionId, sequenceOverride: start.sequence, bypassConfig: true);
        final seq = session.nextSequence();
        await _enqueueEvent('app_opened', properties: {'entry_source': entrySource, 'launch_type': start.launchType},
            occurredAt: t, sessionIdOverride: start.sessionId, sequenceOverride: seq, bypassConfig: true);
      } else if (start.emitOpened) {
        await _enqueueEvent('app_opened', properties: {'entry_source': entrySource, 'launch_type': start.launchType},
            occurredAt: t, sessionIdOverride: start.sessionId, sequenceOverride: start.sequence, bypassConfig: true);
      }
    } catch (_) {
      _recordLocalReject('sdk_error');
    }
  }

  Future<void> onBackground() async {
    if (!consent.canCollect) return;
    await session.background(at: _now());
    unawaited(flush());
  }

  /// 页面可见：复用可见路由映射，未知路由跳过，返回/分支不双计。
  Future<void> page(String rawScreen, {String entrySource = 'normal', DateTime? at, ScreenNameMapper? mapper}) async {
    try {
      if (!consent.canCollect || _config == null) return;
      final map = mapper ?? ScreenNameMapper();
      final mapped = map.mapRoute(rawScreen);
      if (mapped == null) return;
      final t = (at ?? _now()).toUtc();
      await session.touch(at: t);
      if (session.currentSessionId == null) {
        await session.foreground(at: t, emitOpened: false);
      }
      final previous = session.snapshot.lastScreen;
      if (previous == mapped) return;
      final seq = session.nextSequence();
      session.snapshot.lastScreen = mapped;
      await session.store.write('$baseScope#epoch${consent.epoch}', session.snapshot.toJson());
      final props = <String, dynamic>{
        'screen_name': mapped,
        'entry_source': entrySource,
        if (previous != null) 'previous_screen': previous,
      };
      await _enqueueEvent('screen_viewed', properties: props, occurredAt: t,
          sessionIdOverride: session.currentSessionId, sequenceOverride: seq);
    } catch (_) {
      _recordLocalReject('sdk_error');
    }
  }

  String startTimer() {
    final id = newUuidV4();
    _timers[id] = _TimerHandle();
    return id;
  }

  /// 结束计时并返回封顶到 0–600000 ms 的单调时钟耗时。
  int endTimer(String id, {int maxMs = 600000}) {
    final handle = _timers.remove(id);
    if (handle == null) return 0;
    handle.watch.stop();
    final ms = handle.watch.elapsedMilliseconds;
    if (ms < 0) return 0;
    if (ms > maxMs) return maxMs;
    return ms;
  }

  String newAttemptId() => newUuidV4();

  /// 仅复制允许属性到后续上下文，不修改已入队事件的发生时上下文。
  void setContext(Map<String, dynamic> values) {
    const allowed = {'os_version', 'device_type', 'locale', 'platform'};
    for (final entry in values.entries) {
      if (allowed.contains(entry.key)) {
        _contextOverrides[entry.key] = entry.value;
      }
    }
  }

  /// P1 用户属性：默认不向服务端发送任何值。
  void setUserProperties(Map<String, dynamic> properties) {
    // 1.0 仅保留接口；需要先由项目发布属性定义与启用身份模式。
  }

  /// 客户端自报账号不可信：P0 不改变身份；identity_mode=verified 需服务端关联 API。
  Future<bool> identify(String userId) async => false;

  /// 切换本地身份与会话，保留已排队事件原身份；与撤回/删除分离。
  Future<void> reset() async {
    if (!consent.canCollect || _disposed) return;
    final epoch = consent.epoch;
    final anon = newUuidV4();
    _anonymousId = anon;
    await _deletionStore.saveInstallationId('$baseScope#epoch$epoch', anon);
    await _deletionStore.saveInstallationId(baseScope, anon);
    await session.clear();
    _lastErrorCode = null;
  }

  /// 等待有界发送；失败不向业务抛出未处理异常。
  Future<FlushSummary> flush() async {
    if (!consent.canCollect || _engine == null || _config == null) {
      return const FlushSummary(errorCode: 'not_granted');
    }
    final epoch = consent.epoch;
    final activation = _activation;
    try {
      final summary = await _engine!.flush(
        maxBatchSize: (_config!.batchSize).clamp(1, 100),
        consentEpoch: epoch,
        isEpochCurrent: () => activation == _activation && consent.canCollect && consent.epoch == epoch,
      );
      _pendingSinceFlush = 0;
      if (summary.paused) {
        _paused = true;
        _lastErrorCode = summary.errorCode;
      } else if (summary.errorCode != null && summary.errorCode != 'epoch_changed' && summary.errorCode != 'rate_limited') {
        _lastErrorCode = summary.errorCode;
      }
      return summary;
    } catch (_) {
      _lastErrorCode = 'flush_error';
      return const FlushSummary(errorCode: 'flush_error');
    }
  }

  /// 主动删除入口：撤回后仍可使用独立保存的凭证与安装证明发起。
  Future<String?> requestDeletion({String? anonymousIdOverride, String? credentialOverride}) async {
    final credential = credentialOverride ?? await _deletionStore.readCredential(baseScope);
    final anon = anonymousIdOverride ?? await _deletionStore.readInstallationId(baseScope);
    if (credential == null || anon == null) return null;
    try {
      final res = await transport.postJson(
        '/v1/privacy/delete',
        headers: {
          'X-Pulse-Key': options.apiKey,
          'Content-Type': 'application/json',
          'Accept': 'application/json',
        },
        body: jsonEncode({'anonymous_id': anon, 'delete_token': credential}),
        timeout: options.requestTimeout,
      );
      if ((res.status == 202 || res.status == 200) && res.json?['receipt'] is String) {
        final receipt = res.json!['receipt'] as String;
        await _deletionStore.saveReceipt(baseScope, receipt);
        return receipt;
      }
    } catch (_) {}
    return null;
  }

  Future<Map<String, dynamic>?> deletionStatus({String? receipt}) async {
    final token = receipt ?? await _deletionStore.readReceipt(baseScope);
    if (token == null) return null;
    try {
      final res = await transport.get(
        '/v1/privacy/status',
        headers: {'X-Pulse-Receipt': token, 'Accept': 'application/json'},
        timeout: options.requestTimeout,
      );
      if (res.status == 200) return res.json;
    } catch (_) {}
    return null;
  }

  Future<PulseDiagnosticsSnapshot> diagnostics() async {
    QueueDiagnostics qd = const QueueDiagnostics();
    if (_queue != null && _queueOpened) {
      try {
        qd = await _queue!.diagnostics();
      } catch (_) {}
    }
    return PulseDiagnosticsSnapshot(
      consentState: consent.state.name,
      consentEpoch: consent.epoch,
      configRevision: _config?.revision ?? 0,
      configExpired: _config?.expired ?? false,
      paused: _paused || (_engine?.paused ?? false),
      lastErrorCode: _lastErrorCode,
      queuePending: qd.pending,
      localRejected: Map.unmodifiable(_localRejected),
      queueRejected: qd.rejectedByReason,
    );
  }

  Future<void> dispose() async {
    if (_disposed) return;
    _disposed = true;
    await _deactivate(clearQueue: false);
    if (transport is HttpPulseTransport) {
      (transport as HttpPulseTransport).close();
    }
    if (options.queueStore == null && _queueStoreFactory is SqliteQueueStore) {
      await _queueStoreFactory.close();
    }
  }
}
