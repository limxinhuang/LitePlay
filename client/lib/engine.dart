import 'dart:async';
import 'package:flutter/foundation.dart' show defaultTargetPlatform;
import 'package:material_ui/material_ui.dart';
import 'package:media_kit/media_kit.dart';
import 'package:media_kit_video/media_kit_video.dart';

typedef TrackOption = ({String id, String label, bool selected});

abstract class PlaybackEngine extends ChangeNotifier {
  int get bufferedMs => 0;
  Future<void> prepareNetwork() async {}
  List<TrackOption> tracks(bool audio) => const [];
  Future<void> selectTrack(bool audio, String id) async {}
  int get position;
  int get duration;
  bool get playing;
  bool get completed;
  bool get buffering;
  bool get broken;
  double get volume;
  Widget surface();
  Future<void> open(Uri uri, int start, Map<String, String> headers);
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
  bool _network = false;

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
      events.track,
      events.tracks,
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
  List<TrackOption> tracks(bool audio) {
    final state = _player.state;
    final selected = audio ? state.track.audio.id : state.track.subtitle.id;
    final entries = audio ? state.tracks.audio : state.tracks.subtitle;
    return entries.where((t) => t.id != 'auto' && (!audio || t.id != 'no')).map(
      (t) {
        final description = [
          t.language,
          t.title,
          t.codec,
        ].whereType<String>().where((s) => s.isNotEmpty).join(' · ');
        return (
          id: t.id,
          label: t.id == 'no' ? '关闭字幕' : '${t.id}   $description',
          selected: t.id == selected,
        );
      },
    ).toList();
  }

  @override
  Future<void> selectTrack(bool audio, String id) async {
    if (audio) {
      await _player.setAudioTrack(
        _player.state.tracks.audio.firstWhere((t) => t.id == id),
      );
    } else {
      await _player.setSubtitleTrack(
        _player.state.tracks.subtitle.firstWhere((t) => t.id == id),
      );
    }
  }

  @override
  int get position => _player.state.position.inMilliseconds;
  @override
  int get bufferedMs =>
      (_player.state.buffer.inMilliseconds - position).clamp(0, duration);
  @override
  Future<void> prepareNetwork() async {
    _network = true;
    final native = _player.platform;
    if (native is! NativePlayer) return;
    // The loopback proxy handles network recovery. Give it time to resume
    // the same byte range instead of forcing the demuxer to open a new URL.
    const options = {
      'network-timeout': '60',
      'cache': 'yes',
      'cache-on-disk': 'no',
      'cache-pause': 'yes',
      'cache-pause-initial': 'yes',
      'cache-pause-wait': '4',
      'cache-secs': '45',
      'demuxer-readahead-secs': '45',
      'demuxer-max-bytes': '50331648',
      'demuxer-max-back-bytes': '8388608',
    };
    for (final option in options.entries) {
      if (_closed) return;
      await native.setProperty(option.key, option.value);
    }
  }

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
  Widget surface() => videoSurface(_controller);

  // 由 Video 按播放状态管理亮屏，暂停和销毁时自动释放。
  static Video videoSurface(VideoController controller) => Video(
    controller: controller,
    controls: NoVideoControls,
    wakelock: defaultTargetPlatform == TargetPlatform.android,
  );
  @override
  Future<void> open(Uri uri, int start, Map<String, String> headers) async {
    final controller = _controller;
    await _player.open(
      Media(
        uri.toString(),
        start: Duration(milliseconds: start),
        httpHeaders: headers,
      ),
    );
    await controller.waitUntilFirstFrameRendered.timeout(
      Duration(seconds: _network ? 75 : 20),
    );
  }

  @override
  Future<void> toggle() => _player.playOrPause();
  @override
  Future<void> seek(int ms) async {
    if (!_closed) {
      await _player.seek(Duration(milliseconds: ms.clamp(0, duration)));
    }
  }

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
