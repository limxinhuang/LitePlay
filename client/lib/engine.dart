import 'dart:async';
import 'package:material_ui/material_ui.dart';
import 'package:media_kit/media_kit.dart';
import 'package:media_kit_video/media_kit_video.dart';

abstract class PlaybackEngine extends ChangeNotifier {
  int get position;
  int get duration;
  bool get playing;
  bool get completed;
  bool get buffering;
  bool get broken;
  double get volume;
  Widget surface();
  Future<void> open(Uri uri, int start);
  Future<void> toggle();
  Future<void> seek(int ms);
  Future<void> setVolume(double value);
}

class KitEngine extends PlaybackEngine {
  final Player _player;
  late final _controller = VideoController(_player);
  final _subscriptions = <StreamSubscription<dynamic>>[];
  bool _closed = false;
  bool _broken = false;

  KitEngine({Player? player})
    : _player =
          player ??
          Player(configuration: const PlayerConfiguration(title: 'LitePlay')) {
    final events = _player.stream;
    for (final stream in <Stream<dynamic>>[
      events.position,
      events.duration,
      events.buffering,
      events.playing,
      events.completed,
      events.volume,
    ]) {
      _subscriptions.add(
        stream.listen((_) {
          if (!_closed) {
            notifyListeners();
          }
        }),
      );
    }
    _subscriptions.add(
      events.error.listen((_) {
        if (!_closed && duration == 0) {
          _broken = true;
          notifyListeners();
        }
      }),
    );
  }
  @override
  int get position => _player.state.position.inMilliseconds;
  @override
  int get duration => _player.state.duration.inMilliseconds;
  @override
  bool get playing => _player.state.playing;
  @override
  bool get completed => _player.state.completed;
  @override
  bool get buffering => _player.state.buffering;
  @override
  bool get broken => _broken;
  @override
  double get volume => _player.state.volume;
  @override
  Widget surface() => Video(
    controller: _controller,
    controls: NoVideoControls,
    wakelock: false,
  );
  @override
  Future<void> open(Uri uri, int start) async {
    final controller = _controller;
    await _player.open(
      Media(uri.toString(), start: Duration(milliseconds: start)),
    );
    await controller.waitUntilFirstFrameRendered.timeout(
      const Duration(seconds: 20),
    );
  }

  @override
  Future<void> toggle() => _player.playOrPause();
  @override
  Future<void> seek(int ms) =>
      _player.seek(Duration(milliseconds: ms.clamp(0, duration)));
  @override
  Future<void> setVolume(double value) =>
      _player.setVolume(value.clamp(0, 100));
  @override
  void dispose() {
    _closed = true;
    for (final sub in _subscriptions) {
      unawaited(sub.cancel());
    }
    unawaited(_player.dispose());
    super.dispose();
  }
}
