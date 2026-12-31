import 'dart:async';

import 'dart:ui' show AppExitResponse;
import 'package:material_ui/material_ui.dart';
import 'package:flutter/services.dart';
import 'package:flutter/foundation.dart' show defaultTargetPlatform;
import 'api.dart';
import 'engine.dart';
import 'design.dart';
import 'mobile_player.dart';
import 'session.dart';

class WatchPage extends StatefulWidget {
  const WatchPage({
    super.key,
    required this.api,
    required this.entry,
    required this.rewind,
    this.createEngine = KitEngine.new,
    this.useRemoteKeys = false,
    this.mobile = false,
  });
  final LibraryApi api;
  final Entry entry;
  final bool rewind;
  final bool useRemoteKeys, mobile;
  final PlaybackEngine Function() createEngine;
  @override
  State<WatchPage> createState() => _WatchState();
}

class _WatchState extends State<WatchPage> {
  final mobilePlayer = GlobalKey<MobilePlayerState>();
  final audioMenu = GlobalKey<PopupMenuButtonState<String>>();
  final subtitleMenu = GlobalKey<PopupMenuButtonState<String>>();
  late final AppLifecycleListener lifecycle;
  Timer? ticker, stats;
  PlaybackSession? session;
  PlaybackEngine? engine;
  bool ready = false, closing = false, wasPlaying = false, wasComplete = false;
  double? dragging;
  String? error;
  int start = 0;
  static const tray = MethodChannel('liteplay/tray');
  bool pauseOnStart = false;
  String quality = 'auto';

  Future<void> changeQuality(String value) async {
    final player = engine;
    if (player == null || !ready || closing || value == quality) return;
    final api = widget.api;
    final useCopy = value == 'copy' || (value == 'auto' && api.outside);
    setState(() => quality = value);
    if (useCopy == api.usingCopy) return;
    final wasPaused = !player.playing;
    final position = player.position;
    setState(() => ready = false);
    try {
      if (!wasPaused) await player.toggle();
      if (!mounted || closing) return;
      final url = await api.playback(widget.entry.id, quality: value);
      if (!mounted || closing) return;
      start = position;
      await player.open(url, position, api.configured ? {} : api.headers);
      if (!mounted || closing) return;
      if (wasPaused && player.playing) await player.toggle();
      if (!mounted || closing) return;
      setState(() {
        ready = true;
        wasPlaying = player.playing;
        if (!api.hasCopy) quality = 'auto';
      });
    } catch (_) {
      if (mounted && !closing) setState(() => error = '切换清晰度失败，请返回后重新播放。');
    }
  }

  Widget qualityMenu() {
    final api = widget.api;
    final current = api.usingCopy ? api.copyLabel : '原画';
    return PopupMenuButton<String>(
      tooltip: '清晰度 · $current',
      onSelected: changeQuality,
      itemBuilder: (_) => [
        CheckedPopupMenuItem(
          value: 'auto',
          checked: quality == 'auto',
          child: Text(quality == 'auto' ? '自动 · $current' : '自动'),
        ),
        CheckedPopupMenuItem(
          value: 'original',
          checked: quality == 'original',
          child: const Text('原画'),
        ),
        CheckedPopupMenuItem(
          value: 'copy',
          checked: quality == 'copy',
          child: Text(api.copyLabel),
        ),
      ],
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 12),
        child: Text(
          api.usingCopy ? api.copyLabel.split(' ').first : '原画',
          style: TextStyle(
            fontSize: 13,
            fontWeight: FontWeight.bold,
            color: widget.mobile ? Colors.white : null,
          ),
        ),
      ),
    );
  }

  @override
  void initState() {
    super.initState();
    if (defaultTargetPlatform == TargetPlatform.windows) {
      // A hidden Win32 window does not reliably generate an app lifecycle event.
      tray.setMethodCallHandler((call) async {
        if (call.method != 'hide' || closing) return;
        final player = engine;
        if (!ready) {
          pauseOnStart = true;
          return;
        }
        if (player != null && player.playing) await player.toggle();
        await flush();
      });
    }
    lifecycle = AppLifecycleListener(
      onInactive: flush,
      onHide: flush,
      onPause: flush,
      onExitRequested: () async {
        await flush();
        return AppExitResponse.exit;
      },
    );
    begin();
  }

  Future<void> begin() async {
    try {
      final id = widget.entry.id;
      final initial = await widget.api.prepare(id);
      if (!mounted || closing) {
        return;
      }
      start = initial.resumeAt(rewind: widget.rewind);
      session = PlaybackSession(
        initial,
        (p, d, r) => widget.api.save(id, p, d, r),
      )..addListener(refresh);
      final player = engine = widget.createEngine();
      player.addListener(changed);
      refresh();
      final uri = await widget.api.playback(id);
      if (!mounted || closing) {
        widget.api.endPlayback();
        return;
      }
      if (widget.api.playbackOutside != null) {
        stats = Timer.periodic(const Duration(seconds: 1), (timer) {
          if (widget.api.playbackFailure != null) {
            timer.cancel();
            if (player.playing && !closing) unawaited(player.toggle());
          }
          refresh();
        });
        await player.prepareNetwork();
        if (!mounted || closing) return;
      }
      await player.open(
        uri,
        start,
        widget.api.configured ? {} : widget.api.headers,
      );
      if (!mounted || closing) {
        return;
      }
      if (pauseOnStart && player.playing) {
        await player.toggle();
        if (!mounted || closing) return;
      }
      ready = true;
      error = null;
      changed();
      ticker = Timer.periodic(const Duration(seconds: 5), (_) {
        if (player.playing) {
          flush();
        }
      });
    } catch (e) {
      if (!mounted || closing) {
        return;
      }
      error = e is ApiFailure ? e.message : '无法显示视频，请检查片源、编码或网络连接。';
      if (engine?.playing == true) {
        unawaited(engine!.toggle());
      }
      refresh();
    }
  }

  void refresh() {
    if (mounted && !closing) {
      setState(() {});
    }
  }

  void changed() {
    if (!mounted || closing) {
      return;
    }
    final p = engine!;
    if (p.broken && !ready && widget.api.playbackOutside == null) {
      error = '无法打开视频，请检查片源或网络连接。';
    }
    if (ready) {
      if ((wasPlaying && !p.playing) || (!wasComplete && p.completed)) {
        flush();
      }
      wasPlaying = p.playing;
      wasComplete = p.completed;
    }
    refresh();
  }

  Future<void> flush() async {
    final p = engine;
    if (!ready || p == null || p.duration <= 0 || error != null) {
      return;
    }
    if (widget.api.playbackFailure != null && p.completed) return;
    final position = p.completed ? p.duration : p.position;
    if (position == 0 && start > 0) {
      return;
    }
    await session!.report(position, p.duration);
  }

  Future<void> leave() async {
    if (closing) {
      return;
    }
    closing = true;
    ticker?.cancel();
    stats?.cancel();
    if (ready && engine!.playing) {
      await engine!.toggle();
    }
    await flush();
    if (mounted) {
      Navigator.pop(
        context,
        session?.failed == true ? '进度未能保存，请检查服务连接。' : null,
      );
    }
  }

  @override
  void dispose() {
    closing = true;
    ticker?.cancel();
    stats?.cancel();
    if (defaultTargetPlatform == TargetPlatform.windows) {
      tray.setMethodCallHandler(null);
    }
    lifecycle.dispose();
    session?.dispose();
    engine?.removeListener(changed);
    engine?.dispose();
    widget.api.endPlayback();
    super.dispose();
  }

  void seek(int target) async {
    if (!ready || closing) {
      return;
    }
    start = 0;
    widget.api.noteSeek();
    await engine!.seek(target);
  }

  Widget trackMenu(PlaybackEngine player, bool audio) {
    final options = player.tracks(audio);
    return PopupMenuButton<String>(
      key: audio ? audioMenu : subtitleMenu,
      tooltip: audio ? '选择音轨' : '选择字幕',
      icon: Icon(audio ? Icons.audiotrack_outlined : Icons.subtitles_outlined),
      onSelected: (id) async {
        try {
          await player.selectTrack(audio, id);
        } catch (_) {
          if (mounted) {
            ScaffoldMessenger.of(
              context,
            ).showSnackBar(const SnackBar(content: Text('无法切换，请检查片源支持的轨道。')));
          }
        }
      },
      itemBuilder: (_) => [
        if (options.isEmpty)
          PopupMenuItem(
            enabled: false,
            child: Text(audio ? '没有可选音轨' : '没有可选字幕'),
          ),
        for (final track in options)
          CheckedPopupMenuItem(
            value: track.id,
            checked: track.selected,
            child: Text(track.label),
          ),
      ],
    );
  }

  Widget controls(PlaybackEngine p) {
    final current =
        dragging?.round() ?? (p.completed ? p.duration : p.position);
    final compact = MediaQuery.sizeOf(context).width < 600;
    return Container(
      color: panel,
      padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
      child: Row(
        children: [
          IconButton(
            tooltip: p.playing ? '暂停 (空格)' : '播放 (空格)',
            onPressed: ready ? p.toggle : null,
            icon: Icon(
              p.playing ? Icons.pause_rounded : Icons.play_arrow_rounded,
              size: 32,
            ),
          ),
          if (!compact) ...[
            IconButton(
              tooltip: '后退 10 秒',
              onPressed: () => seek(p.position - 10000),
              icon: const Icon(Icons.replay_10),
            ),
            IconButton(
              tooltip: '前进 10 秒',
              onPressed: () => seek(p.position + 10000),
              icon: const Icon(Icons.forward_10),
            ),
          ],
          Text(clock(current)),
          Expanded(
            child: Slider(
              value: current.clamp(0, p.duration).toDouble(),
              max: p.duration.toDouble(),
              onChanged: ready ? (x) => setState(() => dragging = x) : null,
              onChangeEnd: (x) {
                setState(() => dragging = null);
                seek(x.round());
              },
            ),
          ),
          Text(clock(p.duration)),
          if (!compact) ...[
            const SizedBox(width: 18),
            IconButton(
              tooltip: '静音',
              onPressed: () => p.setVolume(p.volume == 0 ? 80 : 0),
              icon: Icon(
                p.volume == 0
                    ? Icons.volume_off_outlined
                    : Icons.volume_up_outlined,
              ),
            ),
            SizedBox(
              width: 110,
              child: Slider(
                value: p.volume.clamp(0, 100),
                max: 100,
                onChanged: p.setVolume,
              ),
            ),
          ],
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final p = engine;
    final failure = widget.api.playbackFailure;
    final problem = failure == null
        ? error
        : switch (failure) {
            401 || 403 => '设备授权已失效，请返回媒体库重新配对。',
            404 || 412 || 416 => '影片已变化，请返回媒体库刷新。',
            429 => '远程播放繁忙或月度流量已用完。',
            _ => '网络中断，自动重试未恢复。请返回媒体库重新打开影片。',
          };
    final outside = widget.api.playbackOutside;
    final meter = outside != null && problem == null
        ? RemoteMeter(
            outside: outside,
            mbps: widget.api.downloadMbps,
            stats: widget.api.remoteStats,
            bufferedMs: p?.bufferedMs ?? 0,
            retry: widget.api.playbackRetry,
          )
        : null;
    final conflict = session?.conflict;
    final notice = conflict != null
        ? '其他会话已更新至 ${clock(conflict.position)}，本次播放已停止上报。返回后重新打开可读取最新进度。'
        : session?.revoked == true
        ? '设备授权已失效，请返回媒体库，在播放设置中重新配对。'
        : session?.failed == true
        ? '进度保存失败，服务恢复后将重试。'
        : null;
    void toggle() {
      if (ready && !closing) {
        p?.toggle();
      }
    }

    void back() {
      if (mobilePlayer.currentState != null) {
        mobilePlayer.currentState!.back();
      } else {
        leave();
      }
    }

    final video = Stack(
      fit: StackFit.expand,
      children: [
        if (p != null) p.surface(),
        if (problem != null)
          ColoredBox(
            color: background,
            child: Center(
              child: Padding(
                padding: const EdgeInsets.all(24),
                child: Text(problem),
              ),
            ),
          )
        else if (!ready || p?.buffering == true)
          const Center(child: CircularProgressIndicator())
        else if (p?.playing == false)
          const Center(
            child: Icon(
              Icons.play_circle_fill_rounded,
              color: Colors.white70,
              size: 68,
            ),
          ),
      ],
    );
    final banner = notice == null
        ? null
        : Container(
            width: double.infinity,
            color: const Color(0xffffefcb),
            padding: const EdgeInsets.all(12),
            child: Text(notice),
          );
    final actions = [
      if (ready && widget.api.hasCopy) qualityMenu(),
      if (p != null && ready) ...[trackMenu(p, true), trackMenu(p, false)],
    ];

    return PopScope<String>(
      canPop: false,
      onPopInvokedWithResult: (popped, _) {
        if (!popped) {
          back();
        }
      },
      child: CallbackShortcuts(
        bindings: {
          const SingleActivator(LogicalKeyboardKey.escape): back,
          const SingleActivator(LogicalKeyboardKey.space): toggle,
          const SingleActivator(LogicalKeyboardKey.select): toggle,
          const SingleActivator(LogicalKeyboardKey.enter): toggle,
          const SingleActivator(LogicalKeyboardKey.numpadEnter): toggle,
          const SingleActivator(LogicalKeyboardKey.gameButtonA): toggle,
          const SingleActivator(LogicalKeyboardKey.mediaPlayPause): toggle,
          const SingleActivator(LogicalKeyboardKey.arrowLeft): () =>
              seek((p?.position ?? 0) - 10000),
          const SingleActivator(LogicalKeyboardKey.arrowRight): () =>
              seek((p?.position ?? 0) + 10000),
          const SingleActivator(LogicalKeyboardKey.arrowUp): () {
            if (widget.useRemoteKeys) {
              audioMenu.currentState?.showButtonMenu();
            } else {
              p?.setVolume(p.volume + 5);
            }
          },
          const SingleActivator(LogicalKeyboardKey.arrowDown): () {
            if (widget.useRemoteKeys) {
              subtitleMenu.currentState?.showButtonMenu();
            } else {
              p?.setVolume(p.volume - 5);
            }
          },
        },
        child: Focus(
          autofocus: true,
          child: Scaffold(
            backgroundColor: Colors.black,
            appBar: widget.mobile
                ? null
                : AppBar(
                    backgroundColor: panel,
                    actions: actions,
                    leading: IconButton(
                      tooltip: '保存并返回 (Esc)',
                      icon: const Icon(Icons.arrow_back_rounded),
                      onPressed: leave,
                    ),
                    title: Text(
                      widget.entry.name,
                      style: const TextStyle(fontSize: 16),
                    ),
                  ),
            body: widget.mobile
                ? MobilePlayer(
                    key: mobilePlayer,
                    player: p,
                    ready: ready && !closing && problem == null,
                    meter: meter,
                    title: widget.entry.name,
                    video: video,
                    actions: actions,
                    notice: banner,
                    seek: seek,
                    leave: leave,
                  )
                : Column(
                    children: [
                      ?banner,
                      ?meter,
                      Expanded(
                        child: GestureDetector(
                          behavior: HitTestBehavior.opaque,
                          onTap: ready ? p?.toggle : null,
                          child: video,
                        ),
                      ),
                      if (p != null && problem == null) controls(p),
                    ],
                  ),
          ),
        ),
      ),
    );
  }
}
