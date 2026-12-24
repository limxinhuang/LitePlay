import 'dart:convert';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';
import 'api.dart';
import 'library.dart';

class PairingPage extends StatefulWidget {
  const PairingPage({super.key});
  @override
  State<PairingPage> createState() => _PairingState();
}

class _PairingState extends State<PairingPage> {
  static const vault = MethodChannel('liteplay/device');
  final address = TextEditingController();
  final name = TextEditingController(text: 'Android');
  final code = TextEditingController();
  LibraryApi? api;
  String? error;
  bool busy = true;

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
    try {
      final value = await vault.invokeMethod<String>('read');
      if (value != null && mounted) {
        final stored = jsonDecode(value);
        address.text = stored['ip'];
        api = LibraryApi.lan(address.text, token: stored['token']);
      }
    } catch (_) {
      error = '无法读取本机凭据，请重新配对。';
    }
    if (mounted) {
      setState(() => busy = false);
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
      final token = await candidate.pair(name.text, code.text);
      await vault.invokeMethod<void>(
        'write',
        jsonEncode({'ip': ip, 'token': token}),
      );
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
      return LibraryPage(api: api!, onForget: forget);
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
                  const Row(
                    children: [
                      Icon(
                        Icons.play_circle_fill_rounded,
                        color: mint,
                        size: 34,
                      ),
                      SizedBox(width: 10),
                      Text('LitePlay', style: heading),
                    ],
                  ),
                  const SizedBox(height: 28),
                  const Text(
                    '连接家庭媒体库',
                    style: TextStyle(fontSize: 26, fontWeight: FontWeight.w600),
                  ),
                  const SizedBox(height: 10),
                  const Text(
                    '请使用可信家庭 Wi-Fi。服务端启动局域网模式后，在终端输入 pair 获取两分钟有效的配对码。连接使用明文 HTTP。',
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
                      border: OutlineInputBorder(),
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
                      border: OutlineInputBorder(),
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
                      border: OutlineInputBorder(),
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
