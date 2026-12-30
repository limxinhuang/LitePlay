import 'dart:async';
import 'dart:convert';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';
import 'package:media_kit/media_kit.dart';
import 'package:liteplay/api.dart';
import 'package:liteplay/design.dart';
import 'package:liteplay/library.dart';
import 'package:liteplay_move_ui/app_state.dart';
import 'package:liteplay_move_ui/home_page.dart' show HomePage;
import 'package:liteplay_move_ui/pipe_client.dart';

void main() {
  WidgetsFlutterBinding.ensureInitialized();
  MediaKit.ensureInitialized();
  runApp(const Desktop());
}

class Desktop extends StatefulWidget {
  const Desktop({super.key, this.transfer});
  final Widget? transfer;
  @override
  State<Desktop> createState() => _DesktopState();
}

class _DesktopState extends State<Desktop> {
  final host = AppState(() => PipeMoveHostClient.connect());
  int tab = 0;
  bool pairing = true;

  void setPairing(bool value) {
    if (!mounted || pairing == value) return;
    setState(() {
      pairing = value;
      tab = 0;
    });
  }

  @override
  void dispose() {
    host.dispose();
    super.dispose();
  }

  Widget item(int i, IconData icon, String text) {
    final selected = i == tab;
    return TextButton.icon(
      style: TextButton.styleFrom(
        backgroundColor: selected ? const Color(0xffeaf0ff) : null,
        foregroundColor: selected ? accentBlue : muted,
        padding: const EdgeInsets.symmetric(horizontal: 18, vertical: 15),
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(13)),
      ),
      onPressed: () {
        FocusManager.instance.primaryFocus?.unfocus();
        setState(() => tab = i);
      },
      icon: Icon(icon, size: 20),
      label: Text(text, style: const TextStyle(fontWeight: FontWeight.w700)),
    );
  }

  @override
  Widget build(BuildContext context) => MaterialApp(
    debugShowCheckedModeBanner: false,
    title: 'LitePlay',
    theme: ThemeData(
      useMaterial3: true,
      fontFamily: 'Microsoft YaHei UI',
      colorScheme: ColorScheme.fromSeed(
        seedColor: accentBlue,
        primary: accentBlue,
        surface: panel,
        onSurface: textInk,
      ),
      scaffoldBackgroundColor: background,
      inputDecorationTheme: InputDecorationTheme(
        filled: true,
        fillColor: background,
        border: OutlineInputBorder(
          borderRadius: BorderRadius.circular(14),
          borderSide: BorderSide.none,
        ),
      ),
    ),
    home: Scaffold(
      body: Column(
        children: [
          Container(
            color: panel,
            padding: const EdgeInsets.symmetric(horizontal: 24, vertical: 12),
            child: LayoutBuilder(
              builder: (context, c) => Row(
                children: [
                  if (c.maxWidth > 390) ...[
                    const PlayMark(size: 37),
                    const SizedBox(width: 10),
                    const Text(
                      'LitePlay',
                      style: TextStyle(
                        color: textInk,
                        fontWeight: FontWeight.w900,
                        fontSize: 22,
                        letterSpacing: -1,
                      ),
                    ),
                  ],
                  const Spacer(),
                  if (pairing)
                    const Text(
                      '连接这台电脑',
                      style: TextStyle(
                        color: muted,
                        fontWeight: FontWeight.w600,
                      ),
                    )
                  else ...[
                    item(0, Icons.video_library_outlined, '媒体库'),
                    const SizedBox(width: 8),
                    item(1, Icons.drive_file_move_outline, '视频搬移'),
                  ],
                  const Spacer(),
                  if (c.maxWidth > 560)
                    const SizedBox(
                      width: 130,
                      child: Align(
                        alignment: Alignment.centerRight,
                        child: Tooltip(
                          message: '关闭窗口会保留后台传输。右键托盘图标可退出。',
                          child: Icon(
                            Icons.info_outline,
                            size: 19,
                            color: muted,
                          ),
                        ),
                      ),
                    ),
                ],
              ),
            ),
          ),
          const Divider(height: 1, color: Color(0xffe2e8f5)),
          Expanded(
            child: IndexedStack(
              index: tab,
              children: [
                ExcludeFocus(
                  excluding: tab != 0,
                  child: Playback(onPairing: setPairing),
                ),
                if (!pairing)
                  ExcludeFocus(
                    excluding: tab != 1,
                    child:
                        widget.transfer ??
                        HomePage(state: host, integrated: true),
                  ),
              ],
            ),
          ),
        ],
      ),
    ),
  );
}

class Playback extends StatefulWidget {
  const Playback({super.key, required this.onPairing});
  final ValueChanged<bool> onPairing;
  @override
  State<Playback> createState() => _PlaybackState();
}

class _PlaybackState extends State<Playback> {
  static const channel = MethodChannel('liteplay/desktop');
  final address = TextEditingController(), code = TextEditingController();
  LibraryApi? api;
  Timer? poll;
  bool busy = true, remote = false, unified = false;
  String error = '';
  Json pair = {};

  Future<String> call(String method, [String? value]) async =>
      await channel.invokeMethod<String>(method, value) ?? '';

  void restore(String raw) {
    final data = jsonDecode(raw) as Json;
    if (data['token'] is! String || (data['token'] as String).length != 43) {
      throw const FormatException();
    }
    api = LibraryApi.lan(
      data['ip'],
      token: data['token'],
      profile: data['relay'],
    );
    address.text = data['ip'];
    widget.onPairing(false);
  }

  @override
  void initState() {
    super.initState();
    run(() async {
      final saved = await call('read');
      if (!mounted) return;
      if (saved.isNotEmpty) {
        restore(saved);
      } else {
        unified = await call('mode') == 'desktop';
        remote = unified;
        if (!mounted) return;
        widget.onPairing(unified);
        await status();
      }
    });
  }

  @override
  void dispose() {
    poll?.cancel();
    api?.close();
    code.dispose();
    address.dispose();
    super.dispose();
  }

  Future<void> run(Future<void> Function() task) async {
    if (!mounted) return;
    setState(() {
      busy = true;
      error = '';
    });
    try {
      await task();
    } on ApiFailure catch (e) {
      error = e.message;
    } catch (_) {
      error = '无法读取或保存播放授权，请检查本机存储和中转设置。';
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  Future<void> status() async {
    final info = jsonDecode(await call('status')) as Json;
    if (!mounted) return;
    final state = info['state'];
    if (state == null) return;
    remote = true;
    pair = info;
    if (state == 'waiting' || state == 'connecting') {
      poll = Timer(const Duration(seconds: 2), () {
        if (mounted && !busy) run(status);
      });
    }
  }

  Future<void> pairLan() => run(() async {
    if (!RegExp(r'^[0-9]{6}$').hasMatch(code.text)) {
      throw const ApiFailure('请输入管理中心显示的六位配对码。');
    }
    final next = LibraryApi.lan(address.text);
    try {
      await next.pair('Windows 播放器', code.text);
      await call('write', jsonEncode(next.saved));
      if (!mounted) return;
      code.clear();
      api = next;
      widget.onPairing(false);
    } finally {
      if (api != next) next.close();
    }
  });

  Future<void> reset() async {
    poll?.cancel();
    await call('forget');
    api?.close();
    api = null;
    pair = {};
    unified = await call('mode') == 'desktop';
    remote = unified;
    if (mounted) widget.onPairing(unified);
  }

  Future<void> forget() async {
    if (api?.remote == false) {
      setState(() {
        api?.close();
        api = null;
      });
      return;
    }
    final yes = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('忘记播放设备？'),
        content: const Text('只清除这台电脑的播放授权。搬移绑定保持不变，管理员可在「设备」里撤销旧授权。'),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('忘记'),
          ),
        ],
      ),
    );
    if (yes == true) await run(reset);
  }

  Widget primary(String label, VoidCallback action) => SizedBox(
    height: 48,
    child: FilledButton(
      onPressed: busy ? null : action,
      style: FilledButton.styleFrom(
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(14)),
      ),
      child: Text(
        label,
        style: const TextStyle(fontWeight: FontWeight.w700, fontSize: 16),
      ),
    ),
  );

  List<Widget> away() {
    final state = pair['state'];
    if (state == 'review') {
      return [
        const Text('请核对家庭指纹', style: heading),
        const SizedBox(height: 12),
        const Text('与管理中心批准时的指纹一致，才能确认连接。', style: small),
        const SizedBox(height: 18),
        Text(
          pair['fingerprint'],
          style: const TextStyle(
            fontSize: 22,
            color: accentBlue,
            fontWeight: FontWeight.bold,
          ),
        ),
        const SizedBox(height: 22),
        primary(
          unified ? '确认连接，开始使用' : '一致，进入媒体库',
          () => run(() async {
            final raw = await call('confirm', pair['fingerprint']);
            if (mounted) {
              restore(raw);
              pair = {};
            }
          }),
        ),
      ];
    }
    if (state == 'waiting' || state == 'connecting') {
      return [
        const Text('在家里批准这台电脑', style: heading),
        const SizedBox(height: 12),
        Text(
          unified
              ? '打开家庭管理中心 → 视频搬移，输入下方配对码，点击「允许播放和传文件」。如果已有电脑，请先点「添加电脑」。'
              : '打开管理中心 → 设备 → 仅添加播放器，输入下方播放码。保持电脑联网，关闭窗口后仍可等待。',
          style: small,
        ),
        const SizedBox(height: 16),
        Text(
          pair['code'] ?? '正在连接…',
          textAlign: TextAlign.center,
          style: TextStyle(
            fontSize: state == 'waiting' ? 34 : 20,
            letterSpacing: 4,
            fontWeight: FontWeight.w800,
            color: accentBlue,
          ),
        ),
        const SizedBox(height: 10),
        const Text(
          '最长有效 12 小时，断网后请重新获取。',
          textAlign: TextAlign.center,
          style: small,
        ),
      ];
    }
    return [
      Text(unified ? '一次配对，看片和传文件' : '远程连接家庭媒体库', style: heading),
      const SizedBox(height: 12),
      Text(
        unified
            ? '在家或异地都能连接。请先将树莓派升级至 2010 或更新版本，开启远程播放和视频搬移接收。连接后优先在局域网播放。'
            : '适合一直放在公司的电脑。请先将树莓派升级至 2006 或更高版本，并开启远程播放。',
        style: small,
      ),
      if (state == 'failed')
        const Padding(
          padding: EdgeInsets.only(top: 12),
          child: Text(
            '连接未建立或已过期。请检查中转和树莓派版本。',
            style: TextStyle(color: Colors.red),
          ),
        ),
      const SizedBox(height: 24),
      primary(
        unified
            ? (state == 'failed' ? '重新获取配对码' : '显示配对码')
            : (state == 'failed' ? '重新获取播放码' : '显示播放码'),
        () => run(() async {
          await call(unified ? 'start-computer' : 'start');
          await status();
        }),
      ),
    ];
  }

  @override
  Widget build(BuildContext context) {
    final current = api;
    if (current != null) {
      return LibraryPage(
        api: current,
        embedded: true,
        onForget: forget,
        onSync: current.remote
            ? () async {
                await current.syncRoute();
                await call('write', jsonEncode(current.saved));
              }
            : null,
      );
    }
    final waiting = const [
      'connecting',
      'waiting',
      'review',
    ].contains(pair['state']);
    return Center(
      child: SingleChildScrollView(
        padding: const EdgeInsets.all(24),
        child: Container(
          width: 484,
          clipBehavior: Clip.antiAlias,
          decoration: BoxDecoration(
            color: panel,
            borderRadius: BorderRadius.circular(26),
            border: Border.all(color: const Color(0xffdbe5ff)),
            boxShadow: const [
              BoxShadow(
                blurRadius: 42,
                color: Color(0x110f48bd),
                offset: Offset(0, 12),
              ),
            ],
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Container(
                decoration: const BoxDecoration(gradient: sky),
                clipBehavior: Clip.hardEdge,
                child: const CustomPaint(
                  painter: Orbit(),
                  child: Padding(
                    padding: EdgeInsets.symmetric(horizontal: 30, vertical: 23),
                    child: Row(
                      children: [
                        PlayMark(size: 44),
                        SizedBox(width: 14),
                        Text(
                          '连接媒体库',
                          style: TextStyle(
                            fontSize: 23,
                            fontWeight: FontWeight.w800,
                            color: textInk,
                          ),
                        ),
                      ],
                    ),
                  ),
                ),
              ),
              Padding(
                padding: const EdgeInsets.fromLTRB(30, 24, 30, 20),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    if (!waiting && !unified) ...[
                      SegmentedButton<bool>(
                        showSelectedIcon: false,
                        segments: const [
                          ButtonSegment(
                            value: false,
                            label: Text('电脑在家'),
                            icon: Icon(Icons.wifi),
                          ),
                          ButtonSegment(
                            value: true,
                            label: Text('电脑在外地'),
                            icon: Icon(Icons.cloud_outlined),
                          ),
                        ],
                        selected: {remote},
                        onSelectionChanged: busy
                            ? null
                            : (v) => setState(() {
                                remote = v.first;
                                error = '';
                              }),
                      ),
                      const SizedBox(height: 22),
                    ],
                    if (remote)
                      ...away()
                    else ...[
                      const Text(
                        '请在可信家庭网络配对。打开管理中心 → 设备 → 添加设备，输入下方信息。若已开启远程播放，外出时将自动使用中转。',
                        style: small,
                      ),
                      const SizedBox(height: 16),
                      TextField(
                        controller: address,
                        enabled: !busy,
                        textInputAction: TextInputAction.next,
                        decoration: const InputDecoration(
                          prefixIcon: Icon(Icons.dns_outlined),
                          labelText: '树莓派局域网 IP',
                          hintText: '192.168.1.8',
                        ),
                      ),
                      const SizedBox(height: 12),
                      TextField(
                        controller: code,
                        enabled: !busy,
                        obscureText: true,
                        onSubmitted: (_) => pairLan(),
                        inputFormatters: [
                          FilteringTextInputFormatter.digitsOnly,
                          LengthLimitingTextInputFormatter(6),
                        ],
                        decoration: const InputDecoration(
                          prefixIcon: Icon(Icons.pin_outlined),
                          labelText: '六位配对码',
                        ),
                      ),
                      const SizedBox(height: 18),
                      primary('配对并进入', pairLan),
                    ],
                    if (!waiting && unified)
                      TextButton(
                        onPressed: busy
                            ? null
                            : () => setState(() {
                                remote = !remote;
                                error = '';
                              }),
                        child: Text(remote ? '仅在局域网看片（不授权传文件）' : '返回播放和传文件配对'),
                      ),
                    if (error.isNotEmpty)
                      Padding(
                        padding: const EdgeInsets.only(top: 12),
                        child: Text(
                          error,
                          style: const TextStyle(color: Colors.red),
                        ),
                      ),
                    if (waiting)
                      TextButton(
                        onPressed: busy ? null : () => run(reset),
                        child: Text(
                          pair['state'] == 'review' ? '不一致，取消连接' : '取消等待',
                        ),
                      )
                    else if (!remote)
                      TextButton(
                        onPressed: busy
                            ? null
                            : () => setState(() {
                                api = LibraryApi();
                                error = '';
                                widget.onPairing(false);
                              }),
                        child: const Text('连接此电脑上的本机服务'),
                      ),
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
