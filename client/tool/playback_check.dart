import 'dart:async';
import 'dart:io';
import 'package:liteplay/api.dart';
import 'package:liteplay/engine.dart';
import 'package:liteplay/watch.dart';
import 'package:material_ui/material_ui.dart';
import 'package:media_kit/media_kit.dart';

// 仅供桌面验收脚本在隔离的样本服务上执行，不打包到正式入口。
Future<void> main(List<String> args) async {
  WidgetsFlutterBinding.ensureInitialized();
  final marker = Platform.isMacOS
      ? Platform.environment['LITEPLAY_TEST_MARKER']
      : (args.length == 1 ? args.single : null);
  if (marker == null || !RegExp(r'^[a-f0-9]{32}$').hasMatch(marker)) {
    exit(2);
  }
  final result = File('${Directory.systemTemp.path}/liteplay-$marker.txt');
  void log(String event) {
    if (Platform.isMacOS) {
      stdout.writeln('LitePlayCheck $event');
    } else {
      result.writeAsStringSync('$event\n', mode: FileMode.append, flush: true);
    }
  }

  log('start');
  final api = LibraryApi();
  final nav = GlobalKey<NavigatorState>();
  try {
    MediaKit.ensureInitialized();
    final entries = await api.folders();
    if (entries.length != 1 || entries.single.name != '$marker.mkv') {
      exit(3);
    }
    final video = entries.single;
    runApp(
      MaterialApp(
        navigatorKey: nav,
        home: const Scaffold(body: SizedBox()),
      ),
    );
    await WidgetsBinding.instance.endOfFrame;
    Future<void> until(bool Function() check) async {
      for (var i = 0; i < 220; i++) {
        if (check()) {
          return;
        }
        await Future<void>.delayed(const Duration(milliseconds: 100));
      }
      throw TimeoutException('playback');
    }

    Future<KitEngine> start({Player? player}) async {
      KitEngine? engine;
      unawaited(
        nav.currentState!.push(
          MaterialPageRoute<void>(
            builder: (_) => WatchPage(
              entry: video,
              api: api,
              rewind: true,
              createEngine: () => engine = KitEngine(player: player),
            ),
          ),
        ),
      );
      await until(
        () => engine != null && engine!.duration > 0 && engine!.position > 400,
      );
      return engine!;
    }

    final native = Player(
      configuration: const PlayerConfiguration(title: 'LitePlay'),
    );
    final first = await start(player: native);
    log('timeline active');
    final frame = await native.screenshot(format: null);
    final width = native.state.width;
    final height = native.state.height;
    if (frame == null ||
        width == null ||
        height == null ||
        frame.length < width * height * 4 ||
        frame.take(2048).toSet().length < 4) {
      throw StateError('decode');
    }
    log('decoded ${width}x$height frame in memory');
    await until(() => first.position > 5500);
    final periodic = await api.prepare(video.id);
    if (periodic.revision < 1 || periodic.position < 3000) {
      throw StateError('timer');
    }
    log('periodic save');
    await first.seek(14000);
    await until(() => first.position >= 13900);
    await first.toggle();
    await until(() => !first.playing);
    await Future<void>.delayed(const Duration(milliseconds: 800));
    final saved = await api.prepare(video.id);
    if (saved.position < 13900 ||
        saved.position > 18000 ||
        saved.revision <= periodic.revision) {
      throw StateError('pause');
    }
    log('seek + pause saved');
    nav.currentState!.pop();
    await Future<void>.delayed(const Duration(seconds: 1));
    final resumed = await start();
    final expected = saved.position - 3000;
    if (resumed.position < expected - 500 ||
        resumed.position > expected + 2000) {
      throw StateError('resume');
    }
    log('resume -3s');
    final other = await api.save(
      video.id,
      18500,
      saved.duration,
      saved.revision,
    );
    await Future<void>.delayed(const Duration(seconds: 6));
    await resumed.toggle();
    await Future<void>.delayed(const Duration(milliseconds: 600));
    final after = await api.prepare(video.id);
    if (after.revision != other.revision || after.position != 18500) {
      throw StateError('conflict');
    }
    log('conflict preserved');
    nav.currentState!.pop();
    await Future<void>.delayed(const Duration(seconds: 1));
    api.close();
    log('pass');
    if (Platform.isMacOS) {
      await stdout.flush();
    }
    exit(0);
  } catch (e) {
    log('failed ${e.runtimeType}');
    exit(1);
  }
}
