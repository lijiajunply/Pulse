import 'dart:convert';
import 'dart:math';

import 'package:flutter_test/flutter_test.dart';
import 'package:pulse_flutter/pulse_flutter.dart';

class ScriptedTransport implements PulseTransport {
  final List<String> calls = [];
  Future<TransportResponse> Function(String path, Map<String, String> headers, String? body)? onPost;
  Future<TransportResponse> Function(String path, Map<String, String> headers)? onGet;

  @override
  Future<TransportResponse> postJson(String path,
      {required Map<String, String> headers, required String body, Duration timeout = const Duration(seconds: 10)}) async {
    calls.add('POST $path');
    if (onPost != null) return onPost!(path, headers, body);
    return const TransportResponse(error: 'offline');
  }

  @override
  Future<TransportResponse> get(String path,
      {required Map<String, String> headers, Duration timeout = const Duration(seconds: 10)}) async {
    calls.add('GET $path');
    if (onGet != null) return onGet!(path, headers);
    return const TransportResponse(error: 'offline');
  }
}

PulseOptions opts({
  required ScriptedTransport transport,
  required InMemoryConsentStore consentStore,
  required InMemoryDeletionStore deletionStore,
  required QueueStore queueStore,
  required InMemoryConfigCache configCache,
  required InMemorySessionStore sessionStore,
  required String scope,
  DateTime Function()? now,
  Map<String, dynamic>? transportHeaders,
}) {
  return PulseOptions(
    endpoint: 'https://pulse.invalid',
    apiKey: 'pk_client_test.secret',
    scopeAlias: '$scope-${DateTime.now().microsecondsSinceEpoch}',
    appVersion: '1.5.0',
    appBuild: '128',
    platform: 'ios',
    consentStore: consentStore,
    deletionStore: deletionStore,
    queueStore: queueStore,
    sessionStore: sessionStore,
    configCache: configCache,
    transport: transport,
    now: now,
    autoTimers: false,
    random: Random(1),
  );
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  tearDown(() async {
    await Pulse.resetForTests();
  });

  test('未授权时不建队列、不生成身份、不发起网络请求', () async {
    final transport = ScriptedTransport();
    final queue = InMemoryQueueStore();
    final deletion = InMemoryDeletionStore();
    final consent = InMemoryConsentStore();
    final client = await Pulse.initialize(opts(
      transport: transport, consentStore: consent, deletionStore: deletion,
      queueStore: queue, configCache: InMemoryConfigCache(), sessionStore: InMemorySessionStore(), scope: 'denied',
    ));
    await client.track('app_startup_completed', properties: {'duration_ms': 100});
    await client.page('home');
    await client.onForeground();
    await Future<void>.delayed(const Duration(milliseconds: 10));
    expect(transport.calls, isEmpty);
    expect(await queue.count(), 0);
    expect(client.anonymousId, isNull);
    expect(deletion.credentials, isEmpty);
    expect(await deletion.readInstallationId(client.baseScope + '#epoch0'), isNull);
    await client.deny();
    await Future<void>.delayed(const Duration(milliseconds: 10));
    expect(transport.calls, isEmpty);
    expect(client.consent.state, ConsentState.denied);
  });

  test('同意后生成范围标识；撤回清空队列与配置但保留删除凭证；再同意生成新代次身份', () async {
    final transport = ScriptedTransport();
    final queue = InMemoryQueueStore();
    final deletion = InMemoryDeletionStore();
    final consent = InMemoryConsentStore();
    final client = await Pulse.initialize(opts(
      transport: transport, consentStore: consent, deletionStore: deletion,
      queueStore: queue, configCache: InMemoryConfigCache(), sessionStore: InMemorySessionStore(), scope: 'lifecycle',
    ));
    await client.optIn();
    final firstAnon = client.anonymousId!;
    final credential = await deletion.readCredential(client.baseScope);
    expect(credential, isNotNull);
    await client.track('app_startup_completed', properties: {'duration_ms': 123});
    expect(await queue.count(), 1);
    expect(client.consent.state, ConsentState.granted);

    await client.optOut();
    expect(await queue.count(), 0);
    expect(client.anonymousId, isNull);
    expect(client.consent.state, ConsentState.denied);
    expect(await deletion.readCredential(client.baseScope), credential);
    // 撤回后不再入队也不发送
    final callsBefore = transport.calls.length;
    await client.track('app_startup_completed', properties: {'duration_ms': 234});
    await client.flush();
    expect(await queue.count(), 0);
    expect(transport.calls.length, callsBefore);
    // 再同意生成新身份，且不恢复旧事件
    await client.optIn();
    final secondAnon = client.anonymousId!;
    expect(secondAnon, isNot(firstAnon));
    expect(await queue.count(), 0);
  });

  test('flush 引擎处理 200 逐条回执、畸形回执重试、400 丢弃、429 等待与 401 暂停', () async {
    final queue = InMemoryQueueStore();
    await queue.open(scope: 's', consentEpoch: 1);
    var now = DateTime.utc(2026, 12, 20, 10);
    await queue.enqueue(QueuedEvent(
      scope: 's', consentEpoch: 1, eventId: 'e1', occurredAt: now,
      contextSnapshot: const {'config_version': 1},
      payload: const {'event_id': 'e1'}, expiresAt: now.add(const Duration(days: 7)),
    ));
    final transport = ScriptedTransport();
    final engine = PulseFlushEngine(
      queue: queue, transport: transport, apiKey: 'k', now: () => now,
      random: Random(1), idGenerator: () => '00000000-0000-4000-8000-000000000001',
    );
    // 畸形回执：保留并设置重试时间
    transport.onPost = (_, __, ___) async => const TransportResponse(status: 200, json: {'results': []});
    var summary = await engine.flush(maxBatchSize: 20, consentEpoch: 1, isEpochCurrent: () => true);
    expect(summary.retried, 1);
    expect(await queue.count(), 1);

    // 退避期内不会立即重发；推进时钟后 400 坏包不无限重放
    now = now.add(const Duration(seconds: 10));
    transport.onPost = (_, __, ___) async => const TransportResponse(status: 400, json: {'code': 'invalid_json'});
    summary = await engine.flush(maxBatchSize: 20, consentEpoch: 1, isEpochCurrent: () => true);
    expect(summary.rejected, 1);
    expect(await queue.count(), 0);
    final diag = await queue.diagnostics();
    expect(diag.rejectedByReason['http_400'], 1);

    // 429 Retry-After：保留事件并等待
    await queue.enqueue(QueuedEvent(
      scope: 's', consentEpoch: 1, eventId: 'e2', occurredAt: now,
      contextSnapshot: const {'config_version': 1},
      payload: const {'event_id': 'e2'}, expiresAt: now.add(const Duration(days: 7)),
    ));
    transport.onPost = (_, __, ___) async =>
        const TransportResponse(status: 429, headers: {'retry-after': '120'});
    summary = await engine.flush(maxBatchSize: 20, consentEpoch: 1, isEpochCurrent: () => true);
    expect(summary.errorCode, 'rate_limited');
    expect(summary.retryAfter, const Duration(seconds: 120));
    expect(await queue.count(), 1);

    // 411 之外：413 拆批，每半成功
    final queue2 = InMemoryQueueStore();
    await queue2.open(scope: 's2', consentEpoch: 1);
    for (var i = 0; i < 4; i++) {
      await queue2.enqueue(QueuedEvent(
        scope: 's2', consentEpoch: 1, eventId: 'e$i', occurredAt: now.add(Duration(seconds: i)),
        contextSnapshot: const {'config_version': 1},
        payload: {'event_id': 'e$i'}, expiresAt: now.add(const Duration(days: 7)),
      ));
    }
    final t2 = ScriptedTransport();
    final engine2 = PulseFlushEngine(
      queue: queue2, transport: t2, apiKey: 'k', now: () => now,
      random: Random(1), idGenerator: () => '00000000-0000-4000-8000-000000000002',
    );
    var sentBatches = 0;
    t2.onPost = (_, __, body) async {
      final events = (jsonDecode(body!) as Map)['events'] as List;
      if (events.length > 1) return const TransportResponse(status: 413);
      sentBatches++;
      return TransportResponse(status: 200, json: {
        'results': [
          {'index': 0, 'status': 'accepted'}
        ]
      });
    };
    summary = await engine2.flush(maxBatchSize: 20, consentEpoch: 1, isEpochCurrent: () => true);
    expect(sentBatches, 4);
    expect(summary.accepted, 4);
    expect(await queue2.count(), 0);

    // 401 暂停环境，不丢事件
    final queue3 = InMemoryQueueStore();
    await queue3.open(scope: 's3', consentEpoch: 1);
    await queue3.enqueue(QueuedEvent(
      scope: 's3', consentEpoch: 1, eventId: 'e', occurredAt: now,
      contextSnapshot: const {}, payload: const {'event_id': 'e'}, expiresAt: now.add(const Duration(days: 7)),
    ));
    final t3 = ScriptedTransport();
    t3.onPost = (_, __, ___) async => const TransportResponse(status: 401);
    final engine3 = PulseFlushEngine(queue: queue3, transport: t3, apiKey: 'k', now: () => now);
    summary = await engine3.flush(maxBatchSize: 20, consentEpoch: 1, isEpochCurrent: () => true);
    expect(summary.paused, isTrue);
    expect(await queue3.count(), 1);
  });

  test('队列上限按过期→低优先级→普通淘汰；租约 30 秒防止并发重复发送', () async {
    final queue = InMemoryQueueStore();
    await queue.open(scope: 'cap', consentEpoch: 1);
    final now = DateTime.now().toUtc();
    // 过期事件先被清掉
    await queue.enqueue(QueuedEvent(scope: 'cap', consentEpoch: 1, eventId: 'expired', occurredAt: now,
        contextSnapshot: const {}, payload: const {}, expiresAt: now.subtract(const Duration(days: 1))));
    await queue.enqueue(QueuedEvent(scope: 'cap', consentEpoch: 1, eventId: 'old-low', occurredAt: now,
        contextSnapshot: const {}, payload: const {}, priority: 0, expiresAt: now.add(const Duration(days: 7))));
    await queue.enqueue(QueuedEvent(scope: 'cap', consentEpoch: 1, eventId: 'normal', occurredAt: now,
        contextSnapshot: const {}, payload: const {}, priority: 1, expiresAt: now.add(const Duration(days: 7))));
    await queue.enqueue(QueuedEvent(scope: 'cap', consentEpoch: 1, eventId: 'important', occurredAt: now,
        contextSnapshot: const {}, payload: const {}, priority: 2, expiresAt: now.add(const Duration(days: 7))));
    // maxSize 2：先清过期，淘汰 low，再淘汰 normal，保留 important
    await queue.enqueue(QueuedEvent(scope: 'cap', consentEpoch: 1, eventId: 'last', occurredAt: now,
        contextSnapshot: const {}, payload: const {}, priority: 2, expiresAt: now.add(const Duration(days: 7))), maxSize: 2);
    expect(await queue.count(), 2);
    final diag = await queue.diagnostics();
    expect(diag.expiredDropped, 1);
    expect(diag.lowPriorityDropped, 1);
    expect(diag.normalDropped, 1);

    final leased = await queue.leaseBatch(max: 1, lease: const Duration(seconds: 30), now: now);
    expect(leased, hasLength(1));
    expect(leased.first.attempts, 1);
    expect(leased.first.leaseUntil, now.add(const Duration(seconds: 30)));
    final second = await queue.leaseBatch(max: 1, lease: const Duration(seconds: 30), now: now.add(const Duration(seconds: 5)));
    expect(second, hasLength(1));
    expect(second.first.localId, isNot(leased.first.localId));
    final none = await queue.leaseBatch(max: 5, lease: const Duration(seconds: 30), now: now.add(const Duration(seconds: 5)));
    expect(none, isEmpty);
    final afterLease = await queue.leaseBatch(max: 5, lease: const Duration(seconds: 30), now: now.add(const Duration(seconds: 36)));
    expect(afterLease, hasLength(2));
  });

  test('会话 30 分钟边界、短暂后台继续、打开事件与页面去重', () async {
    final store = InMemorySessionStore();
    var clock = DateTime.utc(2026, 12, 20, 10);
    final tracker = SessionTracker(store: store, scopeKey: 'sessions', now: () => clock);
    await tracker.load();
    final first = await tracker.foreground(at: clock, entrySource: 'home');
    expect(first.isNewSession, isTrue);
    expect(first.emitFirstOpened, isTrue);
    expect(first.launchType, 'cold');
    final session1 = first.sessionId;

    clock = clock.add(const Duration(minutes: 29));
    final second = await tracker.foreground(at: clock, entrySource: 'home');
    expect(second.isNewSession, isFalse);
    expect(second.sessionId, session1);
    expect(second.emitFirstOpened, isFalse);

    await tracker.background(at: clock.add(const Duration(minutes: 1)));
    clock = clock.add(const Duration(minutes: 2));
    final third = await tracker.foreground(at: clock, entrySource: 'home');
    expect(third.isNewSession, isFalse);
    expect(third.sessionId, session1);

    // 30 分钟无前台活动后新会话
    clock = clock.add(const Duration(minutes: 30));
    final fourth = await tracker.foreground(at: clock, entrySource: 'notification');
    expect(fourth.isNewSession, isTrue);
    expect(fourth.sessionId, isNot(session1));
    expect(fourth.launchType, 'resume');
    expect(fourth.emitFirstOpened, isFalse);

    // 页面固定映射与切换去重
    final mapper = ScreenNameMapper();
    expect(mapper.mapRoute('/home'), 'home');
    expect(mapper.mapRoute('/teacher/123'), isNull);
    expect(mapper.mapRoute('/score?tab=1'), 'score');
    final screen = await tracker.screenVisible('home', at: clock);
    expect(screen?.screenName, 'home');
    expect(await tracker.screenVisible('home', at: clock), isNull);
    final secondScreen = await tracker.screenVisible('score', at: clock);
    expect(secondScreen?.previousScreen, 'home');
  });

  test('配置只在本地允许范围内生效、拒绝旧 revision、过期暂停新增、采样分桶稳定', () async {
    var clock = DateTime.utc(2026, 12, 20, 10);
    final cache = InMemoryConfigCache();
    final cfg = ConfigManager(
      scopeKey: 'scope#epoch1',
      consentEpoch: 1,
      localAllowedEvents: {'app_opened', 'app_startup_completed'},
      publishedEvents: {'app_opened', 'app_startup_completed', 'post_exposed'},
      cache: cache,
      now: () => clock,
    );
    final remote = {
      'revision': 5,
      'enabled': true,
      'ttl_seconds': 3600,
      'flush_interval_seconds': 30,
      'batch_size': 20,
      'events': {
        'app_opened': {'enabled': true, 'sample_rate': 1},
        'app_startup_completed': {'enabled': true, 'sample_rate': 1},
        'post_exposed': {'enabled': true, 'sample_rate': 1},
      },
    };
    await cfg.applyRemote(etag: '"r5"', snapshotJson: remote, fetchedAt: clock);
    expect(cfg.revision, 5);
    // 远程不能扩张本地允许列表
    expect(cfg.check('post_exposed', anonymousId: 'a').allowed, isFalse);
    expect(cfg.check('app_opened', anonymousId: 'a').allowed, isTrue);
    // 旧 revision 被拒绝
    await cfg.applyRemote(etag: '"r4"', snapshotJson: {...remote, 'revision': 4}, fetchedAt: clock);
    expect(cfg.revision, 5);
    // 过期后暂停新增
    clock = clock.add(const Duration(hours: 2));
    expect(cfg.expired, isTrue);
    expect(cfg.canCollectNew(), isFalse);
    expect(cfg.check('app_opened', anonymousId: 'a').reason, 'config_expired');
    // 304 续期
    await cfg.touch(clock);
    expect(cfg.canCollectNew(), isTrue);
    // 固定分桶与事件名无关（曝光与点击一致）
    final b1 = StableSampler.bucket('scope', 'anon', 1);
    final b2 = StableSampler.bucket('scope', 'anon', 1);
    expect(b1, b2);
    expect(StableSampler.sampled(scopeKey: 's', anonymousId: 'a', rate: 0), isFalse);
    expect(StableSampler.sampled(scopeKey: 's', anonymousId: 'a', rate: 1), isTrue);
  });

  test('活动计时使用单调时钟并封顶 600000ms', () async {
    final transport = ScriptedTransport();
    final client = await Pulse.initialize(opts(
      transport: transport, consentStore: InMemoryConsentStore(), deletionStore: InMemoryDeletionStore(),
      queueStore: InMemoryQueueStore(), configCache: InMemoryConfigCache(), sessionStore: InMemorySessionStore(), scope: 'timer',
    ));
    await client.optIn();
    final timer = client.startTimer();
    await Future<void>.delayed(const Duration(milliseconds: 5));
    final elapsed = client.endTimer(timer);
    expect(elapsed, greaterThanOrEqualTo(0));
    expect(elapsed, lessThan(600000));
    expect(client.endTimer('missing'), 0);
    final timer2 = client.startTimer();
    expect(client.endTimer(timer2, maxMs: 0), 0);
  });

  test('审计与 ID 生成', () {
    final a = newUuidV4();
    final b = newUuidV4();
    expect(a, isNot(b));
    expect(RegExp(r'^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$').hasMatch(a), isTrue);
    expect(newDeleteCredential().length, 64);
  });
  test('客户端端到端：同意后拉取配置、入队、flush 发送与撤回', () async {
    final transport = ScriptedTransport();
    final queue = InMemoryQueueStore();
    final config = {
      'revision': 3,
      'enabled': true,
      'ttl_seconds': 21600,
      'flush_interval_seconds': 30,
      'batch_size': 20,
      'events': {
        'app_startup_completed': {'enabled': true, 'sample_rate': 1},
        'screen_viewed': {'enabled': true, 'sample_rate': 1},
      },
    };
    final batchBodies = <Map<String, dynamic>>[];
    transport.onGet = (path, headers) async {
      if (path == '/v1/config') {
        return TransportResponse(status: 200, json: config, headers: {'etag': '"r3-abc"'});
      }
      if (path == '/v1/privacy/status') {
        return const TransportResponse(status: 200, json: {'stage': 'completed'});
      }
      return const TransportResponse(error: 'offline');
    };
    transport.onPost = (path, headers, body) async {
      if (path == '/v1/privacy/enroll') return const TransportResponse(status: 201, json: {'data': {}});
      if (path == '/v1/batch') {
        final decoded = jsonDecode(body!) as Map<String, dynamic>;
        batchBodies.add(decoded);
        final events = decoded['events'] as List;
        return TransportResponse(status: 200, json: {
          'batch_id': decoded['batch_id'],
          'results': [
            for (var i = 0; i < events.length; i++) {'index': i, 'status': 'accepted'}
          ],
        });
      }
      return const TransportResponse(error: 'offline');
    };
    final client = await Pulse.initialize(opts(
      transport: transport, consentStore: InMemoryConsentStore(), deletionStore: InMemoryDeletionStore(),
      queueStore: queue, configCache: InMemoryConfigCache(), sessionStore: InMemorySessionStore(), scope: 'e2e',
    ));
    await client.optIn();
    await Future<void>.delayed(const Duration(milliseconds: 5));
    expect(client.config?.revision, 3);
    await client.track('app_startup_completed', properties: {'duration_ms': 42});
    await client.page('home', entrySource: 'normal');
    expect(await queue.count(), 2);
    final summary = await client.flush();
    expect(summary.accepted, 2);
    expect(await queue.count(), 0);
    expect(batchBodies, hasLength(1));
    final events = batchBodies.first['events'] as List;
    expect((batchBodies.first['context'] as Map)['config_version'], 3);
    expect((events[0] as Map)['event'], 'app_startup_completed');
    expect(((events[0] as Map)['properties'] as Map)['duration_ms'], 42);
    // 页面视图字段
    final screen = events.cast<Map>().firstWhere((e) => e['event'] == 'screen_viewed');
    expect((screen['properties'] as Map)['screen_name'], 'home');
    // 未知路由跳过
    await client.page('/unknown/dynamic/path');
    expect(await queue.count(), 0);
    expect((await client.diagnostics()).configRevision, 3);
    await client.optOut();
  });

}
