import 'dart:math';

final Random _secureRandom = Random.secure();

/// 生成随机 UUID v4；用于匿名 ID、会话 ID、尝试 ID 与曝光 ID。
String newUuidV4() {
  final bytes = List<int>.generate(16, (_) => _secureRandom.nextInt(256));
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  String hex(int start, int end) =>
      bytes.sublist(start, end).map((b) => b.toRadixString(16).padLeft(2, '0')).join();
  return '${hex(0, 4)}-${hex(4, 6)}-${hex(6, 8)}-${hex(8, 10)}-${hex(10, 16)}';
}

/// 生成随机删除凭证（256-bit 十六进制）。
String newDeleteCredential() {
  final bytes = List<int>.generate(32, (_) => _secureRandom.nextInt(256));
  return bytes.map((b) => b.toRadixString(16).padLeft(2, '0')).join();
}

String randomHex(int bytes) =>
    List<int>.generate(bytes, (_) => _secureRandom.nextInt(256))
        .map((b) => b.toRadixString(16).padLeft(2, '0'))
        .join();
