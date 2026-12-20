import 'dart:async';
import 'dart:convert';

import 'package:http/http.dart' as http;

class TransportResponse {
  final int? status;
  final Map<String, dynamic>? json;
  final String? bodyText;
  final Map<String, String> headers;
  final Object? error;

  const TransportResponse({
    this.status,
    this.json,
    this.bodyText,
    this.headers = const {},
    this.error,
  });

  bool get isNetworkError => error != null || status == null;
  String? header(String name) => headers[name.toLowerCase()];
}

/// 网络传输抽象：测试可注入模拟实现，业务不依赖具体 HTTP 客户端。
abstract class PulseTransport {
  Future<TransportResponse> postJson(
    String path, {
    required Map<String, String> headers,
    required String body,
    Duration timeout = const Duration(seconds: 10),
  });

  Future<TransportResponse> get(
    String path, {
    required Map<String, String> headers,
    Duration timeout = const Duration(seconds: 10),
  });
}

class HttpPulseTransport implements PulseTransport {
  final String baseUrl;
  final http.Client _client;

  HttpPulseTransport({required String baseUrl, http.Client? client})
      : baseUrl = baseUrl.endsWith('/') ? baseUrl.substring(0, baseUrl.length - 1) : baseUrl,
        _client = client ?? http.Client();

  Map<String, String> _lowerHeaders(Map<String, String> headers) =>
      {for (final e in headers.entries) e.key.toLowerCase(): e.value};

  @override
  Future<TransportResponse> postJson(
    String path, {
    required Map<String, String> headers,
    required String body,
    Duration timeout = const Duration(seconds: 10),
  }) async {
    try {
      final resp = await _client
          .post(Uri.parse('$baseUrl$path'), headers: headers, body: body)
          .timeout(timeout);
      return _parse(resp);
    } on TimeoutException catch (e) {
      return TransportResponse(error: e);
    } catch (e) {
      return TransportResponse(error: e);
    }
  }

  @override
  Future<TransportResponse> get(
    String path, {
    required Map<String, String> headers,
    Duration timeout = const Duration(seconds: 10),
  }) async {
    try {
      final resp = await _client.get(Uri.parse('$baseUrl$path'), headers: headers).timeout(timeout);
      return _parse(resp);
    } on TimeoutException catch (e) {
      return TransportResponse(error: e);
    } catch (e) {
      return TransportResponse(error: e);
    }
  }

  TransportResponse _parse(http.Response resp) {
    Map<String, dynamic>? decoded;
    try {
      final dynamic value = jsonDecode(resp.body);
      if (value is Map<String, dynamic>) decoded = value;
    } catch (_) {
      decoded = null;
    }
    return TransportResponse(
      status: resp.statusCode,
      json: decoded,
      bodyText: resp.body,
      headers: _lowerHeaders(resp.headers),
    );
  }

  void close() => _client.close();
}
