import 'dart:convert';

import 'catalog.g.dart' as generated;
import 'random_ids.dart';

const Duration sessionIdleTimeout = Duration(minutes: 30);

class SessionSnapshot {
  String? sessionId;
  DateTime? lastActivityAt;
  int sequence;
  String? lastScreen;
  String? entrySource;
  bool firstOpenedSent;

  SessionSnapshot({
    this.sessionId,
    this.lastActivityAt,
    this.sequence = 0,
    this.lastScreen,
    this.entrySource,
    this.firstOpenedSent = false,
  });

  Map<String, dynamic> toJson() => {
        'session_id': sessionId,
        'last_activity_at': lastActivityAt?.toUtc().toIso8601String(),
        'sequence': sequence,
        'last_screen': lastScreen,
        'entry_source': entrySource,
        'first_opened_sent': firstOpenedSent,
      };

  static SessionSnapshot fromJson(Map<String, dynamic> map) => SessionSnapshot(
        sessionId: map['session_id'] as String?,
        lastActivityAt: DateTime.tryParse((map['last_activity_at'] as String?) ?? '')?.toUtc(),
        sequence: (map['sequence'] as int?) ?? 0,
        lastScreen: map['last_screen'] as String?,
        entrySource: map['entry_source'] as String?,
        firstOpenedSent: map['first_opened_sent'] == true,
      );
}

abstract class SessionStore {
  Future<Map<String, dynamic>?> read(String scopeKey);
  Future<void> write(String scopeKey, Map<String, dynamic> value);
  Future<void> remove(String scopeKey);
}

class InMemorySessionStore implements SessionStore {
  final Map<String, Map<String, dynamic>> values = {};
  @override
  Future<Map<String, dynamic>?> read(String scopeKey) async => values[scopeKey];
  @override
  Future<void> write(String scopeKey, Map<String, dynamic> value) async => values[scopeKey] = value;
  @override
  Future<void> remove(String scopeKey) async => values.remove(scopeKey);
}

class SessionStart {
  final bool isNewSession;
  final String sessionId;
  final int sequence;
  final bool emitFirstOpened;
  final bool emitOpened;
  final String launchType;

  const SessionStart({
    required this.isNewSession,
    required this.sessionId,
    required this.sequence,
    required this.emitFirstOpened,
    required this.emitOpened,
    required this.launchType,
  });
}

class ScreenEvent {
  final String screenName;
  final String? previousScreen;
  final String? entrySource;
  const ScreenEvent(this.screenName, this.previousScreen, this.entrySource);
}

/// 固定页面映射：未知路由跳过，禁止上传动态路径或 WebView 地址。
class ScreenNameMapper {
  final Set<String> knownPages;
  final Map<String, String> overrides;

  ScreenNameMapper({Set<String>? knownPages, Map<String, String> overrides = const {}})
      : knownPages = knownPages ?? generated.pageNames.toSet(),
        overrides = Map.unmodifiable(overrides);

  String? mapRoute(String rawRoute) {
    var route = rawRoute.trim();
    if (route.isEmpty) return null;
    final q = route.indexOf('?');
    if (q >= 0) route = route.substring(0, q);
    final hash = route.indexOf('#');
    if (hash >= 0) route = route.substring(0, hash);
    if (overrides.containsKey(route)) return overrides[route];
    var stripped = route;
    while (stripped.startsWith('/')) {
      stripped = stripped.substring(1);
    }
    if (stripped.contains('/')) return null; // 分支/动态路径不直接上传，由适配器映射后调用 page。
    return knownPages.contains(stripped) ? stripped : null;
  }
}

/// 会话与可见页面语义：30 分钟无前台活动后新会话；短暂后台继续；自动/后台不建会话。
class SessionTracker {
  final SessionStore store;
  final String scopeKey;
  final DateTime Function() now;
  final String Function() idGenerator;
  SessionSnapshot _snapshot = SessionSnapshot();

  SessionTracker({
    required this.store,
    required this.scopeKey,
    DateTime Function()? now,
    String Function()? idGenerator,
  })  : now = now ?? DateTime.now,
        idGenerator = idGenerator ?? newUuidV4;

  SessionSnapshot get snapshot => _snapshot;
  String? get currentSessionId => _snapshot.sessionId;

  Future<void> load() async {
    final raw = await store.read(scopeKey);
    if (raw != null) {
      _snapshot = SessionSnapshot.fromJson(raw);
    }
  }

  Future<void> _save() async {
    await store.write(scopeKey, _snapshot.toJson());
  }

  Future<void> clear({bool keepFirstOpened = false}) async {
    final first = keepFirstOpened ? _snapshot.firstOpenedSent : false;
    _snapshot = SessionSnapshot()..firstOpenedSent = first;
    await _save();
  }

  Future<void> resetInstallation() async {
    _snapshot = SessionSnapshot();
    await _save();
  }

  bool _isExpired(DateTime t) {
    final last = _snapshot.lastActivityAt;
    if (_snapshot.sessionId == null || last == null) return true;
    return t.toUtc().difference(last) >= sessionIdleTimeout;
  }

  /// 记录一次前台活动（可带生命周期打开语义）。
  Future<SessionStart> foreground({
    DateTime? at,
    String entrySource = 'normal',
    bool emitOpened = true,
    bool coldStart = false,
  }) async {
    final t = (at ?? now()).toUtc();
    if (_isExpired(t)) {
      final emitFirst = !_snapshot.firstOpenedSent;
      _snapshot.sessionId = idGenerator();
      _snapshot.sequence = 0;
      _snapshot.lastScreen = null;
      _snapshot.entrySource = entrySource;
      _snapshot.lastActivityAt = t;
      if (emitFirst) _snapshot.firstOpenedSent = true;
      final launchType = emitFirst ? 'cold' : (coldStart ? 'cold' : 'resume');
      await _save();
      return SessionStart(
        isNewSession: true,
        sessionId: _snapshot.sessionId!,
        sequence: _snapshot.sequence++,
        emitFirstOpened: emitFirst,
        emitOpened: emitOpened,
        launchType: launchType,
      );
    }
    _snapshot.lastActivityAt = t;
    await _save();
    return SessionStart(
      isNewSession: false,
      sessionId: _snapshot.sessionId!,
      sequence: _snapshot.sequence++,
      emitFirstOpened: false,
      emitOpened: false,
      launchType: coldStart ? 'resume' : 'resume',
    );
  }

  /// 无会话时建立新会话但不产生打开事件（供普通事件归属）。
  Future<bool> touch({DateTime? at, String? trigger}) async {
    if (trigger == 'background') return false;
    final t = (at ?? now()).toUtc();
    if (_isExpired(t)) {
      _snapshot.sessionId = idGenerator();
      _snapshot.sequence = 0;
      _snapshot.lastScreen = null;
      _snapshot.lastActivityAt = t;
      await _save();
      return true;
    }
    _snapshot.lastActivityAt = t;
    await _save();
    return false;
  }

  /// 页面可见：实际变化才发送；返回可发送的 screen_viewed 字段。
  Future<ScreenEvent?> screenVisible(
    String rawScreen, {
    DateTime? at,
    String entrySource = 'normal',
    bool emitOpened = false,
  }) async {
    await foreground(at: at, entrySource: entrySource, emitOpened: emitOpened);
    final mapped = rawScreen;
    if (_snapshot.lastScreen == mapped) return null;
    final previous = _snapshot.lastScreen;
    _snapshot.lastScreen = mapped;
    await _save();
    // 复用刚分配的会话序号：调用方从 session 状态取号。
    return ScreenEvent(mapped, previous, entrySource);
  }

  int nextSequence() {
    final s = _snapshot.sequence++;
    return s;
  }

  Future<SessionStart> background({DateTime? at}) async {
    // 后台不结束会话：仅保留最后前台活动时间，等待下一次前台活动判断是否超时。
    final t = (at ?? now()).toUtc();
    _snapshot.lastActivityAt ??= t;
    await _save();
    return SessionStart(
      isNewSession: false,
      sessionId: _snapshot.sessionId ?? '',
      sequence: _snapshot.sequence,
      emitFirstOpened: false,
      emitOpened: false,
      launchType: 'resume',
    );
  }

  Map<String, dynamic> debugState() => jsonDecode(jsonEncode(_snapshot.toJson())) as Map<String, dynamic>;
}
