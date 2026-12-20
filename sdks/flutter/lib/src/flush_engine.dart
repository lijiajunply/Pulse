import 'dart:async';
import 'dart:convert';
import 'dart:math';

import 'queue.dart';
import 'random_ids.dart';
import 'transport.dart';

class FlushSummary {
  final int accepted;
  final int duplicated;
  final int rejected;
  final int retried;
  final int dropped;
  final bool paused;
  final String? errorCode;
  final Duration? retryAfter;

  const FlushSummary({
    this.accepted = 0,
    this.duplicated = 0,
    this.rejected = 0,
    this.retried = 0,
    this.dropped = 0,
    this.paused = false,
    this.errorCode,
    this.retryAfter,
  });
}

class _Group {
  final Map<String, dynamic> context;
  final List<QueuedEvent> events;
  _Group(this.context, this.events);
}

/// 可靠发送引擎：逐条处理 200 回执、退避抖动、413 拆批、429 等待与 401 暂停。
class PulseFlushEngine {
  final QueueStore queue;
  final PulseTransport transport;
  final String apiKey;
  final String Function() clockNowIso;
  final DateTime Function() now;
  final Random random;
  final Duration requestTimeout;
  final String Function() idGenerator;

  bool paused = false;
  DateTime? _cooldownUntil;
  Future<FlushSummary>? _inflight;

  PulseFlushEngine({
    required this.queue,
    required this.transport,
    required this.apiKey,
    required this.now,
    Random? random,
    this.requestTimeout = const Duration(seconds: 10),
    String Function()? idGenerator,
    String Function()? clockNowIso,
  })  : random = random ?? Random.secure(),
        idGenerator = idGenerator ?? newUuidV4,
        clockNowIso = clockNowIso ?? (() => DateTime.now().toUtc().toIso8601String());

  int get batchLimit => 20;

  Future<FlushSummary> flush({
    required int maxBatchSize,
    required int consentEpoch,
    required bool Function() isEpochCurrent,
  }) {
    final existing = _inflight;
    if (existing != null) return existing;
    final future = _flushLoop(maxBatchSize, consentEpoch, isEpochCurrent);
    _inflight = future;
    return future.whenComplete(() => _inflight = null);
  }

  Future<FlushSummary> _flushLoop(int maxBatchSize, int consentEpoch, bool Function() isEpochCurrent) async {
    var accepted = 0, duplicated = 0, rejected = 0, retried = 0, dropped = 0;
    String? errorCode;
    Duration? retryAfter;
    final cooldown = _cooldownUntil;
    if (paused) {
      return const FlushSummary(paused: true, errorCode: 'paused');
    }
    if (cooldown != null && now().toUtc().isBefore(cooldown)) {
      return FlushSummary(paused: false, errorCode: 'cooldown', retryAfter: cooldown.difference(now().toUtc()));
    }
    final current = now().toUtc();
    while (true) {
      if (!isEpochCurrent()) {
        return FlushSummary(
          accepted: accepted, duplicated: duplicated, rejected: rejected,
          retried: retried, dropped: dropped, errorCode: 'epoch_changed',
        );
      }
      final leased = await queue.leaseBatch(
        max: maxBatchSize < 1 ? 20 : maxBatchSize,
        lease: const Duration(seconds: 30),
        now: current,
      );
      if (leased.isEmpty) break;
      final groups = _groupByContext(leased);
      var stopLoop = false;
      for (final group in groups) {
        if (!isEpochCurrent()) {
          return FlushSummary(
            accepted: accepted, duplicated: duplicated, rejected: rejected,
            retried: retried, dropped: dropped, errorCode: 'epoch_changed',
          );
        }
        final result = await _sendGroup(group, consentEpoch, isEpochCurrent);
        accepted += result.accepted;
        duplicated += result.duplicated;
        rejected += result.rejected;
        retried += result.retried;
        dropped += result.dropped;
        if (result.paused || result.errorCode == 'rate_limited' || !isEpochCurrent()) {
          errorCode = result.errorCode;
          retryAfter = result.retryAfter;
          stopLoop = true;
          break;
        }
      }
      if (stopLoop) break;
      if (leased.length < maxBatchSize) break;
    }
    return FlushSummary(
      accepted: accepted,
      duplicated: duplicated,
      rejected: rejected,
      retried: retried,
      dropped: dropped,
      paused: paused,
      errorCode: errorCode,
      retryAfter: retryAfter,
    );
  }

  List<_Group> _groupByContext(List<QueuedEvent> events) {
    final groups = <String, _Group>{};
    for (final e in events) {
      final key = jsonEncode(e.contextSnapshot);
      groups.putIfAbsent(key, () => _Group(e.contextSnapshot, [])).events.add(e);
    }
    return groups.values.toList();
  }

  Future<FlushSummary> _sendGroup(_Group group, int consentEpoch, bool Function() isEpochCurrent) async {
    if (group.events.length > 100) {
      // 协议上限 100 条；多余事件由调用方 leaseBatch 大小控制，此处防御性拆批。
      final first = _Group(group.context, group.events.sublist(0, 100));
      final rest = _Group(group.context, group.events.sublist(100));
      final a = await _sendGroup(first, consentEpoch, isEpochCurrent);
      final b = await _sendGroup(rest, consentEpoch, isEpochCurrent);
      return _merge(a, b);
    }
    final envelope = {
      'schema_version': 1,
      'batch_id': idGenerator(),
      'sent_at': now().toUtc().toIso8601String(),
      'context': group.context,
      'events': group.events.map((e) => e.payload).toList(),
    };
    final resp = await transport.postJson(
      '/v1/batch',
      headers: {
        'X-Pulse-Key': apiKey,
        'Content-Type': 'application/json',
        'Accept': 'application/json',
      },
      body: jsonEncode(envelope),
      timeout: requestTimeout,
    );
    // 撤回后不处理旧代次回执。
    if (!isEpochCurrent()) {
      return const FlushSummary(errorCode: 'epoch_changed');
    }
    final status = resp.status;
    if (resp.isNetworkError || status == 408 || (status != null && status >= 500)) {
      await _retryAll(group.events, errorCode: 'transport');
      return FlushSummary(retried: group.events.length, errorCode: 'transport');
    }
    if (status == 401 || status == 403) {
      paused = true;
      await _releaseAll(group.events);
      return const FlushSummary(paused: true, errorCode: 'unauthorized');
    }
    if (status == 429) {
      final delay = _parseRetryAfter(resp.header('retry-after')) ?? _backoff(group.events.first.attempts);
      _cooldownUntil = now().toUtc().add(delay);
      for (final e in group.events) {
        await queue.release(e.localId!, nextRetryAt: now().toUtc().add(delay));
      }
      return FlushSummary(retried: group.events.length, errorCode: 'rate_limited', retryAfter: delay);
    }
    if (status == 413) {
      if (group.events.length == 1) {
        await queue.markDone(group.events.first.localId!);
        await queue.recordRejected('payload_too_large');
        return const FlushSummary(rejected: 1, dropped: 1);
      }
      final half = group.events.length ~/ 2;
      final a = await _sendGroup(_Group(group.context, group.events.sublist(0, half)), consentEpoch, isEpochCurrent);
      final b = await _sendGroup(_Group(group.context, group.events.sublist(half)), consentEpoch, isEpochCurrent);
      return _merge(a, b);
    }
    if (status == 400 || status == 415 || status == 422) {
      // 信封或格式不可用：停止同一错误包无限重放，记录受控原因后丢弃。
      for (final e in group.events) {
        await queue.markDone(e.localId!);
        await queue.recordRejected('http_$status');
      }
      return FlushSummary(rejected: group.events.length, dropped: group.events.length, errorCode: 'bad_request');
    }
    if (status != 200) {
      await _retryAll(group.events, errorCode: 'unexpected_status');
      return FlushSummary(retried: group.events.length, errorCode: 'unexpected_status');
    }

    final results = resp.json?['results'];
    if (results is! List) {
      await _retryAll(group.events, errorCode: 'malformed_response');
      return FlushSummary(retried: group.events.length, errorCode: 'malformed_response');
    }
    final seen = <int>{};
    var accepted = 0, duplicated = 0, rejected = 0, retriedCount = 0;
    for (final raw in results) {
      if (raw is! Map) continue;
      final idx = raw['index'];
      if (idx is! int || idx < 0 || idx >= group.events.length || !seen.add(idx)) continue;
      final event = group.events[idx];
      final st = raw['status'];
      if (st == 'accepted') {
        await queue.markDone(event.localId!);
        accepted++;
      } else if (st == 'duplicated') {
        await queue.markDone(event.localId!);
        duplicated++;
      } else if (st == 'rejected') {
        final reason = raw['reason'] is String ? raw['reason'] as String : 'rejected';
        await queue.markDone(event.localId!);
        await queue.recordRejected(reason);
        rejected++;
      } else {
        await queue.release(event.localId!, nextRetryAt: now().toUtc().add(_backoff(event.attempts)));
        retriedCount++;
      }
    }
    for (var i = 0; i < group.events.length; i++) {
      if (!seen.contains(i)) {
        final event = group.events[i];
        await queue.release(event.localId!, nextRetryAt: now().toUtc().add(_backoff(event.attempts)));
        retriedCount++;
      }
    }
    return FlushSummary(accepted: accepted, duplicated: duplicated, rejected: rejected, retried: retriedCount);
  }

  Future<void> _retryAll(List<QueuedEvent> events, {required String errorCode}) async {
    for (final e in events) {
      await queue.release(e.localId!, nextRetryAt: now().toUtc().add(_backoff(e.attempts)));
    }
  }

  Future<void> _releaseAll(List<QueuedEvent> events) async {
    for (final e in events) {
      await queue.release(e.localId!);
    }
  }

  /// 指数退避：首轮约 2 秒，上限 15 分钟，带随机抖动。
  Duration _backoff(int attempts) {
    final exponent = max(0, attempts - 1);
    final baseMs = min(15 * 60 * 1000, 2000 * pow(2, exponent).toInt());
    final jitter = 0.5 + random.nextDouble();
    return Duration(milliseconds: (baseMs * jitter).round());
  }

  Duration? _parseRetryAfter(String? raw) {
    if (raw == null || raw.trim().isEmpty) return null;
    final seconds = int.tryParse(raw.trim());
    if (seconds != null) return Duration(seconds: max(1, seconds));
    try {
      final date = DateTime.parse(raw);
      final diff = date.toUtc().difference(now().toUtc());
      return diff.isNegative ? Duration.zero : diff;
    } catch (_) {
      return null;
    }
  }

  FlushSummary _merge(FlushSummary a, FlushSummary b) => FlushSummary(
        accepted: a.accepted + b.accepted,
        duplicated: a.duplicated + b.duplicated,
        rejected: a.rejected + b.rejected,
        retried: a.retried + b.retried,
        dropped: a.dropped + b.dropped,
        paused: a.paused || b.paused,
        errorCode: a.errorCode ?? b.errorCode,
        retryAfter: a.retryAfter ?? b.retryAfter,
      );
}
