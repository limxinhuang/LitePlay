/// LitePlay M20 Windows 视频搬移管理器入口。
/// 独立于播放客户端构建（契约：Windows UI 分离构建目标）。
/// 凭据与绑定秘密只经鉴权管道传输，不进日志、命令行或界面文本。
library;

import 'package:material_ui/material_ui.dart';

import 'app_state.dart';
import 'home_page.dart';
import 'pipe_client.dart';

void main(List<String> args) {
  runApp(MoveApp(integrated: args.contains('--integrated')));
}

class MoveApp extends StatefulWidget {
  const MoveApp({super.key,this.integrated=false});
  final bool integrated;

  @override
  State<MoveApp> createState() => _MoveAppState();
}

class _MoveAppState extends State<MoveApp> {
  late final AppState _state = AppState(() => PipeMoveHostClient.connect());

  @override
  void dispose() {
    _state.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => MaterialApp(
        title: 'LitePlay 视频搬移',
        debugShowCheckedModeBanner: false,
        theme: moveTheme(),
        home: HomePage(state: _state,integrated:widget.integrated),
      );
}