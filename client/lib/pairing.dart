import 'dart:convert';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';
import 'api.dart';
import 'design.dart';
import 'library.dart';

class PairingPage extends StatefulWidget {
  const PairingPage({super.key, this.allowLocal = false});
  final bool allowLocal;
  @override
  State<PairingPage> createState() => _PairingState();
}

class _PairingState extends State<PairingPage> {
  static const vault = MethodChannel('liteplay/device');
  final address = TextEditingController();
  late final name = TextEditingController(
    text: widget.allowLocal ? 'Mac' : 'Android',
  );
  final code = TextEditingController();
  LibraryApi? api;
  String? error;
  bool busy = true, restoring = true, television = false;

  @override
  void initState() {
    super.initState();
    restore();
  }

  @override
  void dispose() {
    address.dispose();
    name.dispose();
    code.dispose();
    api?.close();
    super.dispose();
  }

  Future<void> restore() async {
    if (!widget.allowLocal) {
      try {
        television = await vault.invokeMethod<bool>('television') ?? false;
      } on PlatformException {
        // 即使系统没有上报电视模式，也允许首个方向键启用遥控。
      } on MissingPluginException {
        // 兼容旧宿主。
      }
    }
    try {
      final value = await vault.invokeMethod<String>('read');
      if (value != null && mounted) {
        final stored = jsonDecode(value);
        address.text = stored['ip'];
        api = LibraryApi.lan(
          address.text,
          token: stored['token'],
          profile: stored['relay'],
        );
      } else if (mounted && widget.allowLocal) {
        api = LibraryApi();
      }
    } catch (_) {
      error = '无法读取本机凭据，请重新配对。';
    }
    if (mounted) {
      setState(() {
        busy = false;
        restoring = false;
      });
    }
  }

  Future<void> connect() async {
    if (busy) {
      return;
    }
    setState(() {
      busy = true;
      error = null;
    });
    LibraryApi? candidate;
    try {
      final ip = address.text.trim();
      candidate = LibraryApi.lan(ip);
      await candidate.pair(name.text, code.text);
      await vault.invokeMethod<void>('write', jsonEncode(candidate.saved));
      if (!mounted) {
        return;
      }
      api = candidate;
      candidate = null;
      code.clear();
    } on ApiFailure catch (e) {
      error = e.message;
    } catch (_) {
      error = '无法安全保存设备凭据，请检查本机存储并重新配对。';
    } finally {
      candidate?.close();
      if (mounted) {
        setState(() => busy = false);
      }
    }
  }

  Future<void> forget() async {
    if (api?.remote == false) {
      api?.close();
      setState(() => api = null);
      return;
    }
    final yes = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('忘记此服务器？'),
        content: const Text('将清除这台设备上的凭据。要彻底撤销授权，请在服务端执行 revoke 设备编号。'),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: const Text('忘记'),
          ),
        ],
      ),
    );
    if (yes != true || !mounted) {
      return;
    }
    try {
      await vault.invokeMethod<void>('forget');
      api?.close();
      if (mounted) {
        setState(() => api = null);
      }
    } on PlatformException {
      if (mounted) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(const SnackBar(content: Text('清除失败，请稍后重试。')));
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    if (api != null) {
      return LibraryPage(
        api: api!,
        onForget: forget,
        onSync: api!.remote
            ? () async {
                await api!.syncRoute();
                await vault.invokeMethod<void>('write', jsonEncode(api!.saved));
              }
            : null,
        android: !widget.allowLocal,
        television: television,
      );
    }
    if (restoring) {
      return const Scaffold(body: Center(child: CircularProgressIndicator()));
    }
    return Scaffold(
      body: SafeArea(
        child: Center(
          child: SingleChildScrollView(
            padding: const EdgeInsets.all(24),
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 440),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  Container(
                    clipBehavior: Clip.antiAlias,
                    decoration: BoxDecoration(
                      gradient: sky,
                      borderRadius: BorderRadius.circular(26),
                    ),
                    child: const CustomPaint(
                      painter: Orbit(),
                      child: Padding(
                        padding: EdgeInsets.symmetric(
                          horizontal: 20,
                          vertical: 26,
                        ),
                        child: Row(
                          children: [
                            PlayMark(size: 48),
                            SizedBox(width: 12),
                            Flexible(
                              child: FittedBox(
                                fit: BoxFit.scaleDown,
                                child: Text(
                                  'LitePlay',
                                  style: TextStyle(
                                    color: textInk,
                                    fontSize: 26,
                                    fontWeight: FontWeight.w800,
                                    letterSpacing: -1,
                                  ),
                                ),
                              ),
                            ),
                          ],
                        ),
                      ),
                    ),
                  ),
                  const SizedBox(height: 24),
                  if (widget.allowLocal) ...[
                    OutlinedButton.icon(
                      icon: const Icon(Icons.computer),
                      label: const Text('连接这台 Mac 上的服务'),
                      onPressed: busy
                          ? null
                          : () => setState(() {
                              error = null;
                              api = LibraryApi();
                            }),
                    ),
                    const SizedBox(height: 24),
                  ],
                  const Text(
                    '连接家庭媒体库',
                    style: TextStyle(fontSize: 26, fontWeight: FontWeight.w600),
                  ),
                  const SizedBox(height: 10),
                  const Text(
                    '在管理中心添加设备，获取两分钟内有效的配对码。使用明文 HTTP，请连接可信家庭 Wi-Fi。',
                    style: small,
                  ),
                  const SizedBox(height: 24),
                  TextField(
                    controller: address,
                    enabled: !busy,
                    autocorrect: false,
                    keyboardType: const TextInputType.numberWithOptions(
                      decimal: true,
                    ),
                    textInputAction: TextInputAction.next,
                    decoration: const InputDecoration(
                      labelText: '服务器 IPv4 地址',
                      hintText: '192.168.1.8',
                      prefixIcon: Icon(Icons.dns_outlined),
                    ),
                  ),
                  const SizedBox(height: 16),
                  TextField(
                    controller: name,
                    enabled: !busy,
                    maxLength: 32,
                    textInputAction: TextInputAction.next,
                    decoration: const InputDecoration(
                      labelText: '设备名称',
                      prefixIcon: Icon(Icons.devices_rounded),
                    ),
                  ),
                  TextField(
                    controller: code,
                    enabled: !busy,
                    keyboardType: TextInputType.number,
                    obscureText: true,
                    inputFormatters: [
                      FilteringTextInputFormatter.digitsOnly,
                      LengthLimitingTextInputFormatter(6),
                    ],
                    onSubmitted: (_) => connect(),
                    decoration: const InputDecoration(
                      labelText: '六位配对码',
                      prefixIcon: Icon(Icons.pin_outlined),
                    ),
                  ),
                  if (error != null)
                    Padding(
                      padding: const EdgeInsets.only(top: 16),
                      child: Text(
                        error!,
                        style: TextStyle(
                          color: Theme.of(context).colorScheme.error,
                        ),
                      ),
                    ),
                  const SizedBox(height: 22),
                  FilledButton(
                    onPressed: busy ? null : connect,
                    child: Padding(
                      padding: const EdgeInsets.all(12),
                      child: Text(busy ? '正在连接…' : '配对并进入'),
                    ),
                  ),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}
