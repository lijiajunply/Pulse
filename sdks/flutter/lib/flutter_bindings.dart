import 'package:flutter/widgets.dart';

import 'src/pulse_client.dart';

/// Flutter 生命周期桥接：短暂后台继续原会话，下次前台活动决定是否新会话。
class PulseLifecycleObserver with WidgetsBindingObserver {
  final PulseClient client;
  PulseLifecycleObserver(this.client);

  void attach() => WidgetsBinding.instance.addObserver(this);
  void detach() => WidgetsBinding.instance.removeObserver(this);

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    switch (state) {
      case AppLifecycleState.resumed:
        client.onForeground();
        break;
      case AppLifecycleState.paused:
      case AppLifecycleState.detached:
        client.onBackground();
        break;
      case AppLifecycleState.inactive:
      case AppLifecycleState.hidden:
        break;
    }
  }
}
