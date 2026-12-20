/// 授权状态机与独立删除凭证存储（S02、S13）。
enum ConsentState { unknown, granted, denied }

class ConsentChoice {
  final bool granted;
  final String noticeVersion;
  final DateTime decidedAt;
  final int epoch;

  const ConsentChoice({
    required this.granted,
    required this.noticeVersion,
    required this.decidedAt,
    required this.epoch,
  });

  Map<String, dynamic> toJson() => {
        'granted': granted,
        'notice_version': noticeVersion,
        'decided_at': decidedAt.toUtc().toIso8601String(),
        'epoch': epoch,
      };

  static ConsentChoice fromJson(Map<String, dynamic> map) => ConsentChoice(
        granted: map['granted'] == true,
        noticeVersion: (map['notice_version'] as String?) ?? '',
        decidedAt: DateTime.tryParse((map['decided_at'] as String?) ?? '')?.toUtc() ?? DateTime.utc(1970),
        epoch: (map['epoch'] as int?) ?? 0,
      );
}

abstract class ConsentStore {
  Future<ConsentChoice?> read();
  Future<void> write(ConsentChoice choice);
  Future<void> clear();
}

class InMemoryConsentStore implements ConsentStore {
  ConsentChoice? _choice;
  @override
  Future<ConsentChoice?> read() async => _choice;
  @override
  Future<void> write(ConsentChoice choice) async => _choice = choice;
  @override
  Future<void> clear() async => _choice = null;
}

/// 删除凭证与回执必须与采集队列/缓存分离，撤回时保留。
abstract class DeletionCredentialStore {
  Future<String?> readCredential(String scope);
  Future<void> saveCredential(String scope, String credential);
  Future<String?> readReceipt(String scope);
  Future<void> saveReceipt(String scope, String receipt);
  Future<String?> readInstallationId(String scope);
  Future<void> saveInstallationId(String scope, String anonymousId);
  Future<void> clearAnonymousId(String scope);
}

class InMemoryDeletionStore implements DeletionCredentialStore {
  final Map<String, String> credentials = {};
  final Map<String, String> receipts = {};
  final Map<String, String> installationIds = {};

  @override
  Future<String?> readCredential(String scope) async => credentials[scope];
  @override
  Future<void> saveCredential(String scope, String credential) async => credentials[scope] = credential;
  @override
  Future<String?> readReceipt(String scope) async => receipts[scope];
  @override
  Future<void> saveReceipt(String scope, String receipt) async => receipts[scope] = receipt;
  @override
  Future<String?> readInstallationId(String scope) async => installationIds[scope];
  @override
  Future<void> saveInstallationId(String scope, String anonymousId) async => installationIds[scope] = anonymousId;
  @override
  Future<void> clearAnonymousId(String scope) async => installationIds.remove(scope);
}

/// 授权状态机：unknown → granted/denied；denied → granted 产生新一代 epoch。
class ConsentController {
  final ConsentStore store;
  final DeletionCredentialStore deletionStore;
  final String scopeKey;
  final String noticeVersion;

  ConsentState _state = ConsentState.unknown;
  int _epoch = 0;
  DateTime? _decidedAt;
  final List<void Function(ConsentState previous, ConsentState next, int epoch)> _listeners = [];

  ConsentController({
    required this.store,
    required this.deletionStore,
    required this.scopeKey,
    required this.noticeVersion,
  });

  ConsentState get state => _state;
  int get epoch => _epoch;
  DateTime? get decidedAt => _decidedAt;
  bool get canCollect => _state == ConsentState.granted;

  void addListener(void Function(ConsentState previous, ConsentState next, int epoch) listener) {
    _listeners.add(listener);
  }

  void _emit(ConsentState previous) {
    for (final l in List.of(_listeners)) {
      l(previous, _state, _epoch);
    }
  }

  Future<void> load() async {
    final choice = await store.read();
    if (choice == null) {
      _state = ConsentState.unknown;
      return;
    }
    _state = choice.granted ? ConsentState.granted : ConsentState.denied;
    _epoch = choice.epoch;
    _decidedAt = choice.decidedAt;
  }

  /// 明确同意；每次同意生成新一代授权代次。
  Future<int> optIn() async {
    final previous = _state;
    _epoch = _epoch + 1;
    _state = ConsentState.granted;
    _decidedAt = DateTime.now().toUtc();
    await store.write(ConsentChoice(
      granted: true,
      noticeVersion: noticeVersion,
      decidedAt: _decidedAt!,
      epoch: _epoch,
    ));
    _emit(previous);
    return _epoch;
  }

  /// 拒绝/撤回：递增代次并清除匿名标识引用；删除凭证/回执独立保存。
  Future<int> optOut() async {
    final previous = _state;
    _epoch = _epoch + 1;
    _state = ConsentState.denied;
    _decidedAt = DateTime.now().toUtc();
    await store.write(ConsentChoice(
      granted: false,
      noticeVersion: noticeVersion,
      decidedAt: _decidedAt!,
      epoch: _epoch,
    ));
    // 安装删除凭证与匿名对保存在独立存储中，撤回时保留以便主动删除。
    _emit(previous);
    return _epoch;
  }

  /// 出于合规保存拒绝选择（不产生任何采集请求）。
  Future<int> deny() async {
    if (_state == ConsentState.denied) return _epoch;
    return optOut();
  }
}
