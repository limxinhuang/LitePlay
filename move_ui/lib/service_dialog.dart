import 'dart:convert';
import 'dart:io';

import 'package:material_ui/material_ui.dart';

enum ServiceAction {
  status('查询状态', ['service-status']),
  manual('安装为手动启动', ['service-install', '-yes']),
  automatic('安装并设为开机启动', ['service-install', '-yes', '-auto']),
  start('启动服务', ['service-start']),
  stop('停止服务', ['service-stop']),
  remove('卸载服务', ['service-uninstall', '-yes']);

  const ServiceAction(this.label, this.args);
  final String label;
  final List<String> args;
}

Future<String> runServiceAction(ServiceAction action) async {
  final dir = File(Platform.resolvedExecutable).parent;
  final binary = File('${dir.path}\\liteplay-move.exe');
  if (!Platform.isWindows || !binary.existsSync()) return '请完整解压 Windows 便携包。';
  if (action == ServiceAction.manual || action == ServiceAction.automatic) {
    final root = Platform.environment['ProgramFiles'];
    if (root == null || !binary.resolveSymbolicLinksSync().toLowerCase().startsWith('${root.toLowerCase()}\\')) {
      return '请先把整套程序放入受保护的 Program Files 子目录，再以同一账户的管理员权限打开管理器。';
    }
  }
  final result = await Process.run(binary.path, action.args, stdoutEncoding: utf8);
  if (result.exitCode != 0) return '操作未完成。请核对管理员权限、当前安装状态和后台是否已退出。';
  return (result.stdout as String).trim();
}

class ServiceDialog extends StatefulWidget {
  const ServiceDialog({super.key, this.execute = runServiceAction});
  final Future<String> Function(ServiceAction) execute;
  @override
  State<ServiceDialog> createState() => _ServiceDialogState();
}

class _ServiceDialogState extends State<ServiceDialog> {
  String message = '';
  bool running = false;
  Future<void> run(ServiceAction action) async {
    if (running) return;
    if (action != ServiceAction.status) {
      final ok = await showDialog<bool>(
        context: context,
        builder: (ctx) => AlertDialog(
          title: Text('确认${action.label}？'),
          content: const Text('这会更改本机 LitePlay Move 服务。请确认已获授权，已暂停传输、停止清理并退出普通后台。卸载保留数据和媒体。'),
          actions: [
            TextButton(onPressed: () => Navigator.pop(ctx), child: const Text('取消')),
            FilledButton(onPressed: () => Navigator.pop(ctx, true), child: const Text('确认执行')),
          ],
        ),
      );
      if (ok != true || !mounted) return;
    }
    setState(() {running = true; message = '执行中…';});
    try {
      message = await widget.execute(action);
    } catch (_) {
      message = '无法运行服务管理命令，请核对本机权限和程序文件。';
    } finally {
      if (mounted) setState(() => running = false);
    }
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: const Text('Windows 后台服务'),
    scrollable: true,
    content: SizedBox(width: 420, child: Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: [
        const Text('日常使用可直接打开单文件版 LitePlayMove.exe。需要开机常驻时，把整套程序放入 Program Files，以同一账户的管理员权限运行管理器。'),
        const SizedBox(height: 8),
        const Text('两种模式使用独立的凭据和任务。安装后需启动服务，改用普通权限直接打开管理器，重新绑定电脑。'),
        const SizedBox(height: 16),
        Wrap(spacing: 8, runSpacing: 8, children: [
          for (final action in ServiceAction.values)
            OutlinedButton(onPressed: running ? null : () => run(action), child: Text(action.label)),
        ]),
        if (message.isNotEmpty) Padding(padding: const EdgeInsets.only(top: 14), child: Text(message)),
      ],
    )),
    actions: [TextButton(onPressed: running ? null : () => Navigator.pop(context), child: const Text('关闭'))],
  );
}
