// MarketOurs Flutter 合成接入片段（曝光与发布终态示例）。
import 'package:pulse_flutter/pulse_flutter.dart';

Future<void> trackPostExposed(PulseClient client, {required String exposureId}) async {
  await client.track('post_exposed', properties: {
    'feed_type': 'home',
    'position_bucket': '1_3',
    'exposure_id': exposureId,
  });
}

Future<void> trackPublishStarted(
  PulseClient client, {
  required String attemptId,
  required String operationId,
  required String editId,
  required bool hasImages,
}) async {
  await client.track('post_publish_started', properties: {
    'attempt_id': attemptId,
    'operation_id': operationId,
    'has_images': hasImages,
    'edit_id': editId,
  });
}

Future<void> trackPublishCompleted(
  PulseClient client, {
  required String attemptId,
  required String operationId,
  required String editId,
  required bool success,
  required int durationMs,
}) async {
  await client.track('post_publish_completed', properties: {
    'attempt_id': attemptId,
    'operation_id': operationId,
    'edit_id': editId,
    'result': success ? 'success' : 'failed',
    'duration_ms': durationMs > 600000 ? 600000 : durationMs,
    if (!success) 'failure_reason': 'timeout',
  });
}
