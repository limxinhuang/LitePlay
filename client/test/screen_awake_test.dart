import 'package:flutter/widgets.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:liteplay/engine.dart';
import 'package:media_kit/media_kit.dart';
import 'package:media_kit_video/media_kit_video.dart';
import 'package:wakelock_plus/wakelock_plus.dart';
import 'package:wakelock_plus_platform_interface/wakelock_plus_platform_interface.dart';

class _Screen extends WakelockPlusPlatformInterface {
  final changes = <bool>[];

  @override
  Future<void> toggle({required bool enable}) async => changes.add(enable);
}

// 使用真实 Video 和播放事件流。测试不需要视频解码器或实体屏幕。
class _Playback extends PlatformPlayer {
  _Playback() : super(configuration: const PlayerConfiguration());

  void setPlaying(bool value, {bool completed = false}) {
    state = state.copyWith(playing: value, completed: completed);
    playingController.add(value);
    completedController.add(completed);
  }

  void buffer(bool value) {
    state = state.copyWith(buffering: value);
    bufferingController.add(value);
  }

  @override
  Future<void> pause() async => setPlaying(false);
}

class _Controller extends Fake implements VideoController {
  _Controller(_Playback playback) : player = Player(platformPlayer: playback);

  @override
  final Player player;
  @override
  final notifier = ValueNotifier<PlatformVideoController?>(null);
}

void main() {
  testWidgets('Android 播放中保持亮屏，缓冲不中断，暂停、播完、后台和退出释放', (t) async {
    final original = wakelockPlusPlatformInstance;
    final screen = _Screen();
    wakelockPlusPlatformInstance = screen;
    addTearDown(() => wakelockPlusPlatformInstance = original);
    final playback = _Playback();
    final controller = _Controller(playback);
    addTearDown(controller.notifier.dispose);
    addTearDown(playback.dispose);
    t.binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);

    await t.pumpWidget(
      Directionality(
        textDirection: TextDirection.ltr,
        child: KitEngine.videoSurface(controller),
      ),
    );
    expect(screen.changes, isEmpty);
    playback.setPlaying(true);
    await t.pump();
    playback.buffer(true);
    await t.pump(const Duration(minutes: 3));
    playback.buffer(false);
    await t.pump();
    expect(screen.changes, [true]);

    await playback.pause();
    await t.pump();
    expect(screen.changes, [true, false]);
    playback.setPlaying(true);
    await t.pump();
    playback.setPlaying(false, completed: true);
    await t.pump();
    expect(screen.changes, [true, false, true, false]);

    playback.setPlaying(true);
    await t.pump();
    t.binding.handleAppLifecycleStateChanged(AppLifecycleState.paused);
    await t.pump();
    expect(screen.changes.last, isFalse);
    t.binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);
    await t.pump();
    expect(screen.changes.last, isFalse);

    playback.setPlaying(true);
    await t.pump();
    expect(screen.changes.last, isTrue);
    await t.pumpWidget(const SizedBox.shrink());
    await t.pump();
    expect(screen.changes, [
      true,
      false,
      true,
      false,
      true,
      false,
      true,
      false,
    ]);
  }, variant: TargetPlatformVariant.only(TargetPlatform.android));

  testWidgets('桌面端保持原来的屏幕策略', (t) async {
    final playback = _Playback();
    final controller = _Controller(playback);
    addTearDown(controller.notifier.dispose);
    addTearDown(playback.dispose);
    expect(KitEngine.videoSurface(controller).wakelock, isFalse);
  }, variant: TargetPlatformVariant.desktop());
}
