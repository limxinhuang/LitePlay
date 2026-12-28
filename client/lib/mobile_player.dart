import 'dart:async';
import 'dart:math' as math;
import 'package:flutter/gestures.dart' show DragStartBehavior;
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import 'engine.dart';
import 'design.dart';
import 'remote_buffer.dart';
import 'session.dart';

class RemoteMeter extends StatelessWidget {
  const RemoteMeter({
    super.key,
    required this.mbps,
    required this.bufferedMs,
    required this.retry,
    required this.outside,
    this.stats,
  });
  final double mbps;
  final int bufferedMs, retry;
  final RemoteStats? stats;
  final bool outside;
  @override
  Widget build(BuildContext context) {
    final reconnect = retry > 0;
    return Container(
      width: double.infinity,
      padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 6),
      color: const Color(0xffedf4ff),
      child: FittedBox(
        fit: BoxFit.scaleDown,
        alignment: Alignment.centerLeft,
        child: DefaultTextStyle(
          style: const TextStyle(
            fontSize: 13,
            color: textInk,
            fontWeight: FontWeight.w500,
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: [
              Row(
                children: [
                  Icon(
                    reconnect
                        ? Icons.sync_rounded
                        : outside
                        ? Icons.cloud_download_outlined
                        : Icons.lan_outlined,
                    size: 17,
                    color: reconnect ? const Color(0xffa54d00) : accentBlue,
                  ),
                  const SizedBox(width: 6),
                  Text(outside ? '远程' : '家庭直连'),
                  if (reconnect) ...[
                    const SizedBox(width: 8),
                    Text('重连 $retry/3'),
                  ],
                  const SizedBox(width: 14),
                  Text('${mbps.toStringAsFixed(2)} Mbps'),
                  const SizedBox(width: 14),
                  const Icon(Icons.timelapse_rounded, size: 15, color: muted),
                  const SizedBox(width: 4),
                  Text('缓冲 ${(bufferedMs / 1000).toStringAsFixed(1)} 秒'),
                ],
              ),
              if (stats case final s?) ...[
                const SizedBox(height: 3),
                Text(
                  '请求 ${s.requests} · 取消 ${s.cancels} · 命中 ${s.hits}/${s.reads} · 重试 ${s.retries}',
                  style: const TextStyle(color: muted, fontSize: 12),
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }
}

/// 保持同一个视频表面，横屏和显隐控件都不会重新打开流。
class MobilePlayer extends StatefulWidget {
  const MobilePlayer({
    super.key,
    required this.player,
    required this.ready,
    required this.title,
    required this.video,
    required this.actions,
    required this.seek,
    required this.leave,
    this.notice,
    this.meter,
  });

  final PlaybackEngine? player;
  final bool ready;
  final String title;
  final Widget video;
  final List<Widget> actions;
  final Widget? notice;
  final Widget? meter;
  final ValueChanged<int> seek;
  final VoidCallback leave;

  @override
  State<MobilePlayer> createState() => MobilePlayerState();
}

class MobilePlayerState extends State<MobilePlayer> {
  static const device = MethodChannel('liteplay/device');
  static const accent = accentBlue;
  bool fullscreen = false, visible = true;
  bool left = false, adjusted = false;
  double brightness = .5, base = 0;
  Offset origin = Offset.zero;
  int? target;
  double? level;
  int volumeRequest = 0;
  String? warning;
  Timer? hide, clear;

  @override
  void initState() {
    super.initState();
    readBrightness();
    scheduleHide();
  }

  Future<void> readBrightness() async {
    try {
      final value = await device.invokeMethod<double>('brightness');
      if (value != null && !adjusted) brightness = value;
    } on PlatformException {
      // 无法读取系统默认值时，从中间值起调。
    }
  }

  Future<void> apply(String method, Object? value) async {
    try {
      await device.invokeMethod<void>(method, value);
    } on PlatformException {
      if (!mounted) return;
      if (method == 'fullscreen' && value == true) {
        setState(() => fullscreen = false);
      }
      showWarning(method == 'fullscreen' ? '无法切换全屏' : '无法调整亮度');
    }
  }

  void showWarning(String message) {
    clear?.cancel();
    setState(() => warning = message);
    clear = Timer(
      const Duration(seconds: 2),
      () => setState(() => warning = null),
    );
  }

  void changeScreen() {
    setState(() {
      fullscreen = !fullscreen;
      visible = true;
    });
    apply('fullscreen', fullscreen);
    scheduleHide();
  }

  void back() {
    if (fullscreen) {
      changeScreen();
    } else {
      widget.leave();
    }
  }

  void scheduleHide() {
    hide?.cancel();
    if (!visible || !widget.ready || widget.player?.playing != true) return;
    hide = Timer(const Duration(seconds: 3), () {
      if (ModalRoute.isCurrentOf(context) == true) {
        setState(() => visible = false);
      } else {
        scheduleHide();
      }
    });
  }

  @override
  void didUpdateWidget(MobilePlayer oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (!widget.ready || widget.player?.playing != true) {
      hide?.cancel();
      hide = null;
    } else if (visible && hide == null) {
      scheduleHide();
    }
  }

  @override
  void dispose() {
    hide?.cancel();
    clear?.cancel();
    if (adjusted) unawaited(apply('setBrightness', null));
    if (fullscreen) unawaited(apply('fullscreen', false));
    super.dispose();
  }

  void toggle() {
    if (widget.ready) {
      widget.player!.toggle();
      setState(() => visible = true);
      scheduleHide();
    }
  }

  void beginSeek(DragStartDetails d) {
    hide?.cancel();
    origin = d.localPosition;
    base = widget.player!.position.toDouble();
  }

  void preview(DragUpdateDetails d, double width) {
    final duration = widget.player!.duration;
    if (duration <= 0) return;
    final span = math.min(duration, 120000);
    final delta = (d.localPosition.dx - origin.dx) / width * span;
    setState(() => target = (base + delta).round().clamp(0, duration));
  }

  void endDrag({bool commit = false}) {
    final next = target;
    volumeRequest++;
    setState(() {
      target = null;
      level = null;
    });
    if (commit && next != null) widget.seek(next);
    scheduleHide();
  }

  void beginLevel(DragStartDetails d, double width) {
    hide?.cancel();
    origin = d.localPosition;
    left = origin.dx < width / 2;
    if (left) {
      base = brightness;
    } else {
      unawaited(mediaVolume(null));
    }
  }

  Future<void> mediaVolume(double? delta) async {
    final request = ++volumeRequest;
    try {
      final actual = await device.invokeMethod<double>('mediaVolume', delta);
      if (!mounted || request != volumeRequest || actual == null) return;
      setState(() => level = actual);
    } on PlatformException {
      if (mounted && request == volumeRequest) {
        showWarning('无法调节系统媒体音量，请使用机身音量键');
      }
    }
  }

  void adjust(DragUpdateDetails d, double height) {
    final delta = (origin.dy - d.localPosition.dy) / (height * .7);
    if (!left) {
      unawaited(mediaVolume(delta));
      return;
    }
    adjusted = true;
    brightness = (base + delta).clamp(.05, 1.0);
    setState(() => level = brightness);
    apply('setBrightness', brightness);
  }

  Widget feedback() {
    final next = target;
    final icon = next != null
        ? (next >= base
              ? Icons.fast_forward_rounded
              : Icons.fast_rewind_rounded)
        : left
        ? Icons.brightness_6_outlined
        : Icons.volume_up_rounded;
    final text =
        warning ??
        (next != null
            ? '${clock(next)}  /  ${clock(widget.player!.duration)}'
            : '${left ? "亮度" : "媒体音量"}  ${(level! * 100).round()}%');
    return IgnorePointer(
      child: Center(
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 14),
          decoration: BoxDecoration(
            color: overlay,
            borderRadius: BorderRadius.circular(16),
          ),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(
                warning != null ? Icons.info_outline : icon,
                color: accent,
                size: 30,
              ),
              const SizedBox(height: 6),
              Text(text, style: const TextStyle(color: textInk, fontSize: 16)),
              if (level != null) ...[
                const SizedBox(height: 10),
                SizedBox(
                  width: 112,
                  child: LinearProgressIndicator(value: level, color: accent),
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }

  Widget bottom(PlaybackEngine p) {
    final current = target ?? (p.completed ? p.duration : p.position);
    return ColoredBox(
      color: overlay,
      child: SafeArea(
        top: false,
        minimum: const EdgeInsets.symmetric(horizontal: 8),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Slider(
              value: current.clamp(0, p.duration).toDouble(),
              max: p.duration.toDouble(),
              onChangeStart: (_) {
                hide?.cancel();
                base = p.position.toDouble();
              },
              onChanged: p.duration > 0
                  ? (x) => setState(() => target = x.round())
                  : null,
              onChangeEnd: (_) => endDrag(commit: true),
            ),
            Row(
              children: [
                IconButton(
                  tooltip: p.playing ? '暂停' : '播放',
                  onPressed: toggle,
                  icon: Icon(
                    p.playing ? Icons.pause_rounded : Icons.play_arrow_rounded,
                    size: 30,
                  ),
                ),
                Expanded(
                  child: FittedBox(
                    fit: BoxFit.scaleDown,
                    alignment: Alignment.centerLeft,
                    child: Text(
                      '${clock(current)}  /  ${clock(p.duration)}',
                      style: const TextStyle(color: textInk),
                    ),
                  ),
                ),
                IconButton(
                  tooltip: fullscreen ? '退出全屏' : '全屏',
                  onPressed: changeScreen,
                  icon: Icon(
                    fullscreen ? Icons.fullscreen_exit : Icons.fullscreen,
                    size: 30,
                  ),
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final p = widget.player;
    return LayoutBuilder(
      builder: (context, size) => Stack(
        fit: StackFit.expand,
        children: [
          Listener(
            // 系统中断已识别的拖动时，Flutter 仍可能回调 onDragEnd。
            onPointerCancel: (_) => endDrag(),
            child: GestureDetector(
              key: const ValueKey('phone-video'),
              behavior: HitTestBehavior.opaque,
              dragStartBehavior: DragStartBehavior.down,
              onTap: widget.ready
                  ? () {
                      setState(() => visible = !visible);
                      scheduleHide();
                    }
                  : null,
              onDoubleTap: widget.ready ? toggle : null,
              onHorizontalDragStart: widget.ready ? beginSeek : null,
              onHorizontalDragUpdate: widget.ready
                  ? (d) => preview(d, size.maxWidth)
                  : null,
              onHorizontalDragEnd: widget.ready
                  ? (_) => endDrag(commit: true)
                  : null,
              onHorizontalDragCancel: () {
                if (target != null) endDrag();
              },
              onVerticalDragStart: widget.ready
                  ? (d) => beginLevel(d, size.maxWidth)
                  : null,
              onVerticalDragUpdate: widget.ready
                  ? (d) => adjust(d, size.maxHeight)
                  : null,
              onVerticalDragEnd: widget.ready ? (_) => endDrag() : null,
              onVerticalDragCancel: () {
                if (level != null) endDrag();
              },
              child: widget.video,
            ),
          ),
          Align(
            alignment: Alignment.topCenter,
            child: ColoredBox(
              color: overlay,
              child: SafeArea(
                bottom: false,
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    if (visible || !widget.ready)
                      Row(
                        children: [
                          IconButton(
                            tooltip: '返回',
                            onPressed: back,
                            icon: const Icon(Icons.arrow_back_rounded),
                          ),
                          Expanded(
                            child: Text(
                              widget.title,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                            ),
                          ),
                          ...widget.actions,
                        ],
                      ),
                    if ((visible || !widget.ready || p?.buffering == true) &&
                        widget.meter != null)
                      widget.meter!,
                    ?widget.notice,
                  ],
                ),
              ),
            ),
          ),
          if (visible && widget.ready && p != null)
            Align(alignment: Alignment.bottomCenter, child: bottom(p)),
          if (level != null || target != null || warning != null) feedback(),
        ],
      ),
    );
  }
}
