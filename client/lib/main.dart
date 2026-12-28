import 'dart:io';
import 'package:material_ui/material_ui.dart';
import 'package:media_kit/media_kit.dart';
import 'api.dart';
import 'design.dart';
import 'library.dart';
import 'pairing.dart';

void main() {
  WidgetsFlutterBinding.ensureInitialized();
  MediaKit.ensureInitialized();
  runApp(
    LitePlay(api: Platform.isAndroid || Platform.isMacOS ? null : LibraryApi()),
  );
}

class LitePlay extends StatelessWidget {
  const LitePlay({super.key, required this.api});
  final LibraryApi? api;
  @override
  Widget build(BuildContext context) => MaterialApp(
    debugShowCheckedModeBanner: false,
    title: 'LitePlay',
    theme: ThemeData(
      brightness: Brightness.light,
      colorScheme: ColorScheme.fromSeed(
        seedColor: accentBlue,
        brightness: Brightness.light,
        primary: accentBlue,
        surface: panel,
        onSurface: textInk,
        onPrimary: Colors.white,
        secondary: const Color(0xff007e82),
      ),
      filledButtonTheme: FilledButtonThemeData(
        style: FilledButton.styleFrom(
          minimumSize: const Size(48, 52),
          shape: RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(16),
          ),
          textStyle: const TextStyle(fontSize: 16, fontWeight: FontWeight.w700),
        ),
      ),
      inputDecorationTheme: InputDecorationThemeData(
        filled: true,
        fillColor: panel,
        prefixIconColor: accentBlue,
        enabledBorder: OutlineInputBorder(
          borderRadius: BorderRadius.circular(16),
          borderSide: const BorderSide(color: Color(0xffcedcf2)),
        ),
        focusedBorder: OutlineInputBorder(
          borderRadius: BorderRadius.circular(16),
          borderSide: const BorderSide(color: accentBlue, width: 2),
        ),
      ),
      scaffoldBackgroundColor: background,
      fontFamily: Platform.isWindows ? 'Microsoft YaHei UI' : null,
      splashFactory: InkSparkle.splashFactory,
      tooltipTheme: const TooltipThemeData(
        waitDuration: Duration(milliseconds: 400),
      ),
    ),
    home: api == null
        ? PairingPage(allowLocal: Platform.isMacOS)
        : LibraryPage(api: api!),
  );
}
