import 'dart:async';
import 'dart:convert';

class QueuedEvent {
  final int? localId;
  final String scope;
  final int consentEpoch;
  final String eventId;
  final DateTime occurredAt;
  final Map<String, dynamic> contextSnapshot;
  final Map<String, dynamic> payload;
  final int attempts;
  final DateTime? nextRetryAt;
  final DateTime? leaseUntil;
  final int priority;
  final DateTime expiresAt;

  const QueuedEvent({
    this.localId,
    required this.scope,
    required this.consentEpoch,
    required this.eventId,
    required this.occurredAt,
    required this.contextSnapshot,
    required this.payload,
    this.attempts = 0,
    this.nextRetryAt,
    this.leaseUntil,
    this.priority = 1,
    required this.expiresAt,
  });

  QueuedEvent copyWith({
    int? localId,
    int? attempts,
    DateTime? nextRetryAt,
    DateTime? leaseUntil,
    bool clearLease = false,
    bool clearRetry = false,
  }) {
    return QueuedEvent(
      localId: localId ?? this.localId,
      scope: scope,
      consentEpoch: consentEpoch,
      eventId: eventId,
      occurredAt: occurredAt,
      contextSnapshot: contextSnapshot,
      payload: payload,
      attempts: attempts ?? this.attempts,
      nextRetryAt: clearRetry ? null : (nextRetryAt ?? this.nextRetryAt),
      leaseUntil: clearLease ? null : (leaseUntil ?? this.leaseUntil),
      priority: priority,
      expiresAt: expiresAt,
    );
  }

  Map<String, dynamic> toRow() => {
        'scope': scope,
        'consent_epoch': consentEpoch,
        'event_id': eventId,
        'occurred_at': occurredAt.toUtc().toIso8601String(),
        'context_snapshot': jsonEncode(contextSnapshot),
        'payload': jsonEncode(payload),
        'attempts': attempts,
        'next_retry_at': nextRetryAt?.toUtc().toIso8601String(),
        'lease_until': leaseUntil?.toUtc().toIso8601String(),
        'priority': priority,
        'expires_at': expiresAt.toUtc().toIso8601String(),
      };
}

class QueueDiagnostics {
  final int pending;
  final int expiredDropped;
  final int lowPriorityDropped;
  final int normalDropped;
  final Map<String, int> rejectedByReason;

  const QueueDiagnostics({
    this.pending = 0,
    this.expiredDropped = 0,
    this.lowPriorityDropped = 0,
    this.normalDropped = 0,
    this.rejectedByReason = const {},
  });
}

/// 持久化队列契约：实现可替换为 SQLite 或测试用内存实现。
abstract class QueueStore {
  Future<void> open({required String scope, required int consentEpoch});
  Future<void> enqueue(QueuedEvent event, {int maxSize = 2000});
  Future<List<QueuedEvent>> leaseBatch({
    required int max,
    required Duration lease,
    required DateTime now,
  });
  Future<void> markDone(int localId);
  Future<void> release(int localId, {DateTime? nextRetryAt, bool clearLease = true});
  Future<void> clear();
  Future<int> count();
  Future<QueueDiagnostics> diagnostics();
  Future<void> recordRejected(String reason, {int count = 1});
  Future<void> close();
}

class InMemoryQueueStore implements QueueStore {
  String scope = '';
  int consentEpoch = 0;
  int _nextId = 1;
  final List<QueuedEvent> _events = [];
  int expiredDropped = 0;
  int lowPriorityDropped = 0;
  int normalDropped = 0;
  final Map<String, int> rejected = {};

  @override
  Future<void> open({required String scope, required int consentEpoch}) async {
    this.scope = scope;
    this.consentEpoch = consentEpoch;
  }

  @override
  Future<void> enqueue(QueuedEvent event, {int maxSize = 2000}) async {
    final now = DateTime.now().toUtc();
    // 满队列先清过期，再按低优先级（曝光/性能）→普通事件淘汰。
    if (_events.length >= maxSize) {
      final before = _events.length;
      _events.removeWhere((e) {
        final drop = !e.expiresAt.isAfter(now);
        if (drop) expiredDropped++;
        return drop;
      });
      while (_events.length >= maxSize) {
        final low = _events.where((e) => e.priority <= 0).toList()
          ..sort((a, b) => a.occurredAt.compareTo(b.occurredAt));
        if (low.isNotEmpty) {
          _events.remove(low.first);
          lowPriorityDropped++;
          continue;
        }
        final normal = _events.where((e) => e.priority < 2).toList()
          ..sort((a, b) => a.occurredAt.compareTo(b.occurredAt));
        if (normal.isNotEmpty) {
          _events.remove(normal.first);
          normalDropped++;
        } else {
          _events.sort((a, b) => a.occurredAt.compareTo(b.occurredAt));
          if (_events.isNotEmpty) {
            _events.removeAt(0);
            normalDropped++;
          }
        }
        if (_events.length == before) break;
      }
    }
    _events.add(event.copyWith(localId: _nextId++));
  }

  @override
  Future<List<QueuedEvent>> leaseBatch({
    required int max,
    required Duration lease,
    required DateTime now,
  }) async {
    final nowUtc = now.toUtc();
    final pending = _events.where((e) {
      if (!e.expiresAt.isAfter(nowUtc)) return false;
      if (e.nextRetryAt != null && e.nextRetryAt!.isAfter(nowUtc)) return false;
      if (e.leaseUntil != null && e.leaseUntil!.isAfter(nowUtc)) return false;
      return true;
    }).toList()
      ..sort((a, b) {
        final p = b.priority.compareTo(a.priority);
        if (p != 0) return p;
        return a.occurredAt.compareTo(b.occurredAt);
      });
    final selected = pending.take(max).toList();
    final leased = <QueuedEvent>[];
    for (final e in selected) {
      final idx = _events.indexWhere((x) => x.localId == e.localId);
      if (idx < 0) continue;
      final updated = _events[idx].copyWith(
        attempts: _events[idx].attempts + 1,
        leaseUntil: nowUtc.add(lease),
      );
      _events[idx] = updated;
      leased.add(updated);
    }
    return leased;
  }

  @override
  Future<void> markDone(int localId) async {
    _events.removeWhere((e) => e.localId == localId);
  }

  @override
  Future<void> release(int localId, {DateTime? nextRetryAt, bool clearLease = true}) async {
    final idx = _events.indexWhere((e) => e.localId == localId);
    if (idx < 0) return;
    _events[idx] = _events[idx].copyWith(
      nextRetryAt: nextRetryAt,
      clearLease: clearLease,
      clearRetry: nextRetryAt == null,
    );
  }

  @override
  Future<void> clear() async => _events.clear();

  @override
  Future<int> count() async => _events.length;

  @override
  Future<QueueDiagnostics> diagnostics() async => QueueDiagnostics(
        pending: _events.length,
        expiredDropped: expiredDropped,
        lowPriorityDropped: lowPriorityDropped,
        normalDropped: normalDropped,
        rejectedByReason: Map.unmodifiable(rejected),
      );

  @override
  Future<void> recordRejected(String reason, {int count = 1}) async {
    rejected[reason] = (rejected[reason] ?? 0) + count;
  }

  @override
  Future<void> close() async {}
}
