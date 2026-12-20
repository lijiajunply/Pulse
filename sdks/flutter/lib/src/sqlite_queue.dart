import 'dart:async';
import 'dart:convert';

import 'package:path/path.dart' as p;
import 'package:sqflite/sqflite.dart';

import 'queue.dart';

/// SQLite 持久化队列：单写入事务、30 秒租约、scope/epoch 隔离、2000 条上限。
class SqliteQueueStore implements QueueStore {
  final String? databasePath;
  final DatabaseFactory? factoryOverride;
  Database? _db;
  String _scope = '';
  int _consentEpoch = 0;
  static const int schemaVersion = 1;

  SqliteQueueStore({this.databasePath, this.factoryOverride});

  Future<Database> get _database async {
    final db = _db;
    if (db == null) {
      throw StateError('SqliteQueueStore.open must be called first');
    }
    return db;
  }

  @override
  Future<void> open({required String scope, required int consentEpoch}) async {
    _scope = scope;
    _consentEpoch = consentEpoch;
    final factory = factoryOverride ?? databaseFactory;
    final file = databasePath ?? p.join(await factory.getDatabasesPath(), 'pulse_queue.sqlite');
    _db = await factory.openDatabase(
      file,
      options: OpenDatabaseOptions(
        version: schemaVersion,
        onCreate: (db, version) async {
          await db.execute('''
            CREATE TABLE queue_events (
              local_id INTEGER PRIMARY KEY AUTOINCREMENT,
              scope TEXT NOT NULL,
              consent_epoch INTEGER NOT NULL,
              event_id TEXT NOT NULL,
              occurred_at TEXT NOT NULL,
              context_snapshot TEXT NOT NULL,
              payload TEXT NOT NULL,
              attempts INTEGER NOT NULL DEFAULT 0,
              next_retry_at TEXT,
              lease_until TEXT,
              priority INTEGER NOT NULL DEFAULT 1,
              expires_at TEXT NOT NULL
            )
          ''');
          await db.execute(
              'CREATE INDEX queue_events_ready_idx ON queue_events(scope, consent_epoch, lease_until, next_retry_at, priority, occurred_at)');
          await db.execute('''
            CREATE TABLE queue_metrics (
              name TEXT PRIMARY KEY,
              value INTEGER NOT NULL
            )
          ''');
        },
        onUpgrade: (db, oldVersion, newVersion) async {
          // 迁移钩子：后续版本增量升级队列 schema，保留未确认事件。
          if (oldVersion < 1) {
            await db.execute('CREATE TABLE IF NOT EXISTS queue_metrics (name TEXT PRIMARY KEY, value INTEGER NOT NULL)');
          }
        },
      ),
    );
    // 再授权/换环境不恢复旧 epoch 事件。
    await _database.then((db) async {
      await db.delete(
        'queue_events',
        where: 'scope != ? OR consent_epoch != ?',
        whereArgs: [_scope, _consentEpoch],
      );
    });
  }

  Future<void> _bump(DatabaseExecutor db, String name, int by) async {
    if (by == 0) return;
    await db.rawInsert(
      'INSERT INTO queue_metrics(name, value) VALUES(?, ?) '
      'ON CONFLICT(name) DO UPDATE SET value = value + excluded.value',
      [name, by],
    );
  }

  Map<String, dynamic> _toRow(QueuedEvent event) => {
        ...event.toRow(),
        'occurred_at': event.occurredAt.toUtc().toIso8601String(),
        'expires_at': event.expiresAt.toUtc().toIso8601String(),
      };

  QueuedEvent _fromRow(Map<String, dynamic> row) => QueuedEvent(
        localId: row['local_id'] as int,
        scope: row['scope'] as String,
        consentEpoch: row['consent_epoch'] as int,
        eventId: row['event_id'] as String,
        occurredAt: DateTime.parse(row['occurred_at'] as String).toUtc(),
        contextSnapshot: (jsonDecode(row['context_snapshot'] as String) as Map).cast<String, dynamic>(),
        payload: (jsonDecode(row['payload'] as String) as Map).cast<String, dynamic>(),
        attempts: row['attempts'] as int,
        nextRetryAt: row['next_retry_at'] == null ? null : DateTime.parse(row['next_retry_at'] as String).toUtc(),
        leaseUntil: row['lease_until'] == null ? null : DateTime.parse(row['lease_until'] as String).toUtc(),
        priority: row['priority'] as int,
        expiresAt: DateTime.parse(row['expires_at'] as String).toUtc(),
      );

  @override
  Future<void> enqueue(QueuedEvent event, {int maxSize = 2000}) async {
    final db = await _database;
    final nowIso = DateTime.now().toUtc().toIso8601String();
    await db.transaction((txn) async {
      var count = Sqflite.firstIntValue(await txn.rawQuery(
            'SELECT COUNT(*) FROM queue_events WHERE scope = ? AND consent_epoch = ?',
            [_scope, _consentEpoch],
          )) ??
          0;
      if (count >= maxSize) {
        final expired = await txn.delete(
          'queue_events',
          where: 'scope = ? AND consent_epoch = ? AND expires_at <= ?',
          whereArgs: [_scope, _consentEpoch, nowIso],
        );
        await _bump(txn, 'expired_dropped', expired);
        count -= expired;
      }
      while (count >= maxSize) {
        final low = await txn.query(
          'queue_events',
          columns: ['local_id'],
          where: 'scope = ? AND consent_epoch = ? AND priority <= 0',
          whereArgs: [_scope, _consentEpoch],
          orderBy: 'occurred_at ASC',
          limit: 1,
        );
        if (low.isNotEmpty) {
          await txn.delete('queue_events', where: 'local_id = ?', whereArgs: [low.first['local_id']]);
          await _bump(txn, 'low_dropped', 1);
          count--;
          continue;
        }
        final normal = await txn.query(
          'queue_events',
          columns: ['local_id'],
          where: 'scope = ? AND consent_epoch = ?',
          whereArgs: [_scope, _consentEpoch],
          orderBy: 'occurred_at ASC',
          limit: 1,
        );
        if (normal.isNotEmpty) {
          await txn.delete('queue_events', where: 'local_id = ?', whereArgs: [normal.first['local_id']]);
          await _bump(txn, 'normal_dropped', 1);
          count--;
        } else {
          break;
        }
      }
      final row = _toRow(event);
      row.remove('local_id');
      row['scope'] = _scope;
      row['consent_epoch'] = _consentEpoch;
      await txn.insert('queue_events', row);
    });
  }

  @override
  Future<List<QueuedEvent>> leaseBatch({
    required int max,
    required Duration lease,
    required DateTime now,
  }) async {
    final db = await _database;
    final nowUtc = now.toUtc();
    final nowIso = nowUtc.toIso8601String();
    final leaseIso = nowUtc.add(lease).toIso8601String();
    return db.transaction((txn) async {
      final rows = await txn.query(
        'queue_events',
        where: 'scope = ? AND consent_epoch = ? AND expires_at > ? '
            'AND (next_retry_at IS NULL OR next_retry_at <= ?) '
            'AND (lease_until IS NULL OR lease_until <= ?)',
        whereArgs: [_scope, _consentEpoch, nowIso, nowIso, nowIso],
        orderBy: 'priority DESC, occurred_at ASC',
        limit: max,
      );
      final leased = <QueuedEvent>[];
      for (final row in rows) {
        final event = _fromRow(row);
        final updated = event.copyWith(attempts: event.attempts + 1, leaseUntil: nowUtc.add(lease));
        await txn.update(
          'queue_events',
          {'attempts': updated.attempts, 'lease_until': leaseIso},
          where: 'local_id = ?',
          whereArgs: [event.localId],
        );
        leased.add(updated);
      }
      return leased;
    });
  }

  @override
  Future<void> markDone(int localId) async {
    final db = await _database;
    await db.delete('queue_events', where: 'local_id = ?', whereArgs: [localId]);
  }

  @override
  Future<void> release(int localId, {DateTime? nextRetryAt, bool clearLease = true}) async {
    final db = await _database;
    await db.update(
      'queue_events',
      {
        'next_retry_at': nextRetryAt?.toUtc().toIso8601String(),
        if (clearLease) 'lease_until': null,
      },
      where: 'local_id = ?',
      whereArgs: [localId],
    );
  }

  @override
  Future<void> clear() async {
    final db = await _database;
    await db.delete('queue_events', where: 'scope = ? AND consent_epoch = ?', whereArgs: [_scope, _consentEpoch]);
  }

  @override
  Future<int> count() async {
    final db = await _database;
    return Sqflite.firstIntValue(await db.rawQuery(
          'SELECT COUNT(*) FROM queue_events WHERE scope = ? AND consent_epoch = ?',
          [_scope, _consentEpoch],
        )) ??
        0;
  }

  @override
  Future<QueueDiagnostics> diagnostics() async {
    final db = await _database;
    final rows = await db.query('queue_metrics');
    final metrics = <String, int>{
      for (final r in rows) r['name'] as String: r['value'] as int,
    };
    final rejected = <String, int>{};
    metrics.forEach((key, value) {
      if (key.startsWith('reject:')) rejected[key.substring(7)] = value;
    });
    return QueueDiagnostics(
      pending: await count(),
      expiredDropped: metrics['expired_dropped'] ?? 0,
      lowPriorityDropped: metrics['low_dropped'] ?? 0,
      normalDropped: metrics['normal_dropped'] ?? 0,
      rejectedByReason: rejected,
    );
  }

  @override
  Future<void> recordRejected(String reason, {int count = 1}) async {
    final db = await _database;
    await _bump(db, 'reject:$reason', count);
  }

  @override
  Future<void> close() async {
    await _db?.close();
    _db = null;
  }
}
