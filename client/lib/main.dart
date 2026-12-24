import 'dart:io';
import 'package:material_ui/material_ui.dart';
import 'package:media_kit/media_kit.dart';
import 'api.dart';
import 'library.dart';
import 'pairing.dart';

void main() {
  WidgetsFlutterBinding.ensureInitialized();
  MediaKit.ensureInitialized();
  runApp(LitePlay(api: Platform.isAndroid ? null : LibraryApi()));
}

class LitePlay extends StatelessWidget {
  const LitePlay({super.key, required this.api});
  final LibraryApi? api;
  @override
  Widget build(BuildContext context) => MaterialApp(
    debugShowCheckedModeBanner: false,
    title: 'LitePlay',
    theme: ThemeData(
      brightness: Brightness.dark,
      colorScheme: ColorScheme.fromSeed(
        seedColor: mint,
        brightness: Brightness.dark,
        primary: mint,
        surface: panel,
      ),
      scaffoldBackgroundColor: background,
      fontFamily: Platform.isWindows ? 'Microsoft YaHei UI' : null,
      splashFactory: InkSparkle.splashFactory,
      tooltipTheme: const TooltipThemeData(
        waitDuration: Duration(milliseconds: 400),
      ),
    ),
    home: api == null ? const PairingPage() : LibraryPage(api: api!),
  );
}
