import 'dart:async';
import 'dart:ui' show AppExitResponse;
import 'package:material_ui/material_ui.dart';
import 'package:flutter/services.dart';
import 'api.dart';
import 'engine.dart';
import 'session.dart';

class WatchPage extends StatefulWidget {
  const WatchPage({
    super.key,
    required this.api,
    required this.entry,
    required this.rewind,
    this.createEngine = KitEngine.new,
  });
  final LibraryApi api;
  final Entry entry;
  final bool rewind;
  final PlaybackEngine Function() createEngine;
  @override
  State<WatchPage> createState() => _WatchState();
}

class _WatchState extends State<WatchPage> {
  final audioMenu = GlobalKey<PopupMenuButtonState<String>>();
  final subtitleMenu = GlobalKey<PopupMenuButtonState<String>>();
  late final AppLifecycleListener lifecycle;
  Timer? ticker;
  PlaybackSession? session;
  PlaybackEngine? engine;
  bool ready = false, closing = false, wasPlaying = false, wasComplete = false;
  double? dragging;
  String? error;
  int start = 0;

  @override
  void initState() {
    super.initState();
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
      await player.open(widget.api.stream(id), start, widget.api.headers);
      if (!mounted || closing) {
        return;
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
    if (p.broken && !ready) {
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
    lifecycle.dispose();
    session?.dispose();
    engine?.removeListener(changed);
    engine?.dispose();
    super.dispose();
  }

  void seek(int target) async {
    if (!ready || closing) {
      return;
    }
    start = 0;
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
      color: const Color(0xff10141b),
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

    return PopScope<String>(
      canPop: false,
      onPopInvokedWithResult: (popped, _) {
        if (!popped) {
          leave();
        }
      },
      child: CallbackShortcuts(
        bindings: {
          const SingleActivator(LogicalKeyboardKey.escape): leave,
          const SingleActivator(LogicalKeyboardKey.space): toggle,
          const SingleActivator(LogicalKeyboardKey.select): toggle,
          const SingleActivator(LogicalKeyboardKey.enter): toggle,
          const SingleActivator(LogicalKeyboardKey.mediaPlayPause): toggle,
          const SingleActivator(LogicalKeyboardKey.arrowLeft): () =>
              seek((p?.position ?? 0) - 10000),
          const SingleActivator(LogicalKeyboardKey.arrowRight): () =>
              seek((p?.position ?? 0) + 10000),
          const SingleActivator(LogicalKeyboardKey.arrowUp): () {
            if (widget.api.remote) {
              audioMenu.currentState?.showButtonMenu();
            } else {
              p?.setVolume(p.volume + 5);
            }
          },
          const SingleActivator(LogicalKeyboardKey.arrowDown): () {
            if (widget.api.remote) {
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
            appBar: AppBar(
              backgroundColor: const Color(0xff10141b),
              actions: [
                if (p != null && ready) ...[
                  trackMenu(p, true),
                  trackMenu(p, false),
                ],
              ],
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
            body: Column(
              children: [
                if (notice != null)
                  Container(
                    width: double.infinity,
                    color: const Color(0xff573917),
                    padding: const EdgeInsets.all(12),
                    child: Text(notice),
                  ),
                Expanded(
                  child: GestureDetector(
                    behavior: HitTestBehavior.opaque,
                    onTap: ready ? p?.toggle : null,
                    child: Stack(
                      fit: StackFit.expand,
                      children: [
                        if (p != null) p.surface(),
                        if (error != null)
                          ColoredBox(
                            color: Colors.black,
                            child: Center(child: Text(error!)),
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
                    ),
                  ),
                ),
                if (p != null && error == null) controls(p),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
