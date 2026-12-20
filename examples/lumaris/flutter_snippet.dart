// 光序 Flutter 最小接入示例（合成代码，需在业务仓库按实际版本与文件位置复核）。
import 'package:pulse_flutter/pulse_flutter.dart';

Future<PulseClient> initPulse() async {
  final client = await Pulse.initialize(PulseOptions(
    endpoint: 'https://pulse.example.invalid',
    apiKey: String.fromEnvironment('PULSE_CLIENT_KEY'),
    scopeAlias: 'lumaris/production/ios',
    appVersion: '1.5.0',
    appBuild: '128',
    platform: 'ios',
    osVersion: '26',
    deviceType: 'phone',
    locale: 'zh_CN',
    allowedEvents: const {
      'app_first_opened', 'app_opened', 'app_updated', 'app_startup_completed',
      'screen_viewed', 'schedule_ready', 'schedule_refresh_started',
      'schedule_refresh_completed', 'course_import_completed',
    },
  ));
  return client;
}

Future<void> onConsentGranted(PulseClient client) async {
  await client.optIn();
  await client.onForeground(entrySource: 'normal');
}

Future<void> onScheduleRefreshSuccess(PulseClient client, String attemptId, int durationMs) async {
  await client.track('schedule_refresh_completed', properties: {
    'attempt_id': attemptId,
    'result': 'success',
    'duration_ms': durationMs > 600000 ? 600000 : durationMs,
    'trigger': 'manual',
    'data_source': 'education_api',
  });
}

Future<void> onWithdraw(PulseClient client) async {
  // 撤回关闭入口、取消发送、清空队列/身份/配置；删除凭证独立保留。
  await client.optOut();
}

Future<String?> onUserRequestsDeletion(PulseClient client) async {
  // 撤回后仍可单独发起删除。
  return client.requestDeletion();
}
