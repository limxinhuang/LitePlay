import 'dart:async';
import 'dart:convert';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:liteplay/api.dart';
import 'package:liteplay/engine.dart';
import 'package:liteplay/main.dart';
import 'package:liteplay/mobile_player.dart';
import 'package:liteplay/library.dart';
import 'package:liteplay/pairing.dart';
import 'package:liteplay/session.dart';
import 'package:liteplay/watch.dart';
import 'package:material_ui/material_ui.dart';

http.Response json(Object data, [int code = 200]) =>
    http.Response.bytes(utf8.encode(jsonEncode(data)), code);

class OutsideTestApi extends LibraryApi {
  OutsideTestApi({required super.client});
  @override
  bool get outside => true;
}

void main() {
  testWidgets('只有授权设备显示删除，取消不提交，确认只传视频编号', (t) async {
    final video = 'a' * 32;
    var granted = false;
    final writes = <http.Request>[];
    final api = LibraryApi.lan(
      '192.168.1.20',
      token: 'x' * 43,
      client: MockClient((r) async {
        if (r.url.path == '/folders') {
          return http.Response.bytes(
            utf8.encode(
              jsonEncode({
                'items': [
                  if (writes.isEmpty)
                    {'id': video, 'name': 'demo.mp4', 'kind': 'video'},
                  {'id': 'b' * 32, 'name': 'folder', 'kind': 'folder'},
                ],
              }),
            ),
            200,
            headers: granted ? {'x-liteplay-trash': '7'} : {},
          );
        }
        if (r.method == 'PUT') {
          writes.add(r);
          return json({'expires': 1});
        }
        return json({'items': []});
      }),
    );
    addTearDown(api.close);
    await t.pumpWidget(MaterialApp(home: LibraryPage(api: api)));
    await t.pumpAndSettle();
    expect(find.byTooltip('删除视频'), findsNothing);
    granted = true;
    await t.pumpWidget(const SizedBox.shrink());
    await t.pumpWidget(MaterialApp(home: LibraryPage(api: api)));
    await t.pumpAndSettle();
    expect(find.byTooltip('删除视频'), findsOneWidget);
    for (final text in ['取消', '移入回收站']) {
      await t.tap(find.byTooltip('删除视频'));
      await t.pumpAndSettle();
      expect(find.textContaining('7 天内'), findsOneWidget);
      expect(writes, isEmpty);
      await t.tap(find.text(text));
      await t.pumpAndSettle();
    }
    expect(writes.single.url.path, '/trash/$video');
    expect(jsonDecode(writes.single.body), {'video': video});
    expect(find.text('demo.mp4'), findsNothing);
    await t.pumpWidget(const SizedBox.shrink());
  });
  test('自动走远程副本，清理后回到原画，进度沿用同一个视频', () async {
    var exists = true;
    final api = OutsideTestApi(
      client: MockClient((r) async {
        if (r.method == 'HEAD') {
          if (r.url.hasQuery && !exists) return http.Response('', 404);
          return http.Response(
            '',
            200,
            headers: exists
                ? {'x-liteplay-variant': 'a' * 32, 'x-liteplay-height': '1080'}
                : {},
          );
        }
        expect(r.url.path, '/progress/demo');
        return json({
          'position_ms': 15000,
          'duration_ms': 60000,
          'revision': 1,
        });
      }),
    );
    addTearDown(api.close);
    await api.prepare('demo');
    expect((await api.playback('demo')).queryParameters['variant'], 'a' * 32);
    expect((await api.playback('demo', quality: 'original')).hasQuery, false);
    exists = false;
    expect((await api.playback('demo')).hasQuery, false);
    expect(api.hasCopy, false);
  });

  testWidgets('局域网原画和手动 1080p 切换保留进度', (t) async {
    final engine = FakeEngine();
    final api = LibraryApi(
      client: MockClient((r) async {
        if (r.method == 'HEAD') {
          return http.Response(
            '',
            200,
            headers: {
              'x-liteplay-variant': 'b' * 32,
              'x-liteplay-height': '1080',
            },
          );
        }
        return json({'position_ms': 0, 'duration_ms': 60000, 'revision': 1});
      }),
    );
    addTearDown(api.close);
    await t.pumpWidget(
      MaterialApp(
        home: WatchPage(
          api: api,
          entry: const Entry('demo', 'movie'),
          rewind: false,
          createEngine: () => engine,
        ),
      ),
    );
    await t.pumpAndSettle();
    expect(api.usingCopy, false);
    engine.position = 14500;
    await t.tap(find.text('原画'));
    await t.pumpAndSettle();
    await t.tap(find.text('1080p 流畅'));
    await t.pumpAndSettle();
    expect(api.usingCopy, true);
    expect(engine.position, 14500);
    expect(find.text('1080p'), findsOneWidget);
    await t.pumpWidget(const SizedBox.shrink());
  });
  testWidgets('家庭直连与远程测速、缓冲时长和重试次数在窄屏可见', (t) async {
    t.view.physicalSize = const Size(320, 568);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    for (final n in [0, 2]) {
      await t.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: RemoteMeter(
              outside: n == 0,
              mbps: 2.346,
              bufferedMs: 12340,
              retry: n,
              stats: (
                requests: 123,
                cancels: 10,
                hits: 987,
                reads: 1234,
                retries: 12,
              ),
            ),
          ),
        ),
      );
      expect(find.text('2.35 Mbps'), findsOneWidget);
      expect(find.text('缓冲 12.3 秒'), findsOneWidget);
      expect(find.text('请求 123 · 取消 10 · 命中 987/1234 · 重试 12'), findsOneWidget);
      expect(find.text(n == 0 ? '远程' : '家庭直连'), findsOneWidget);
      expect(find.text('重连 2/3'), n == 0 ? findsNothing : findsOneWidget);
      expect(t.takeException(), isNull);
    }
  });
  testWidgets('系统深色模式下配对页仍为亮色，小屏可滚动至配对按钮', (t) async {
    t.platformDispatcher.platformBrightnessTestValue = Brightness.dark;
    addTearDown(t.platformDispatcher.clearPlatformBrightnessTestValue);
    t.view.physicalSize = const Size(320, 568);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    const device = MethodChannel('liteplay/device');
    final messenger =
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
    messenger.setMockMethodCallHandler(device, (_) async => null);
    addTearDown(() => messenger.setMockMethodCallHandler(device, null));
    await t.pumpWidget(const LitePlay(api: null));
    await t.pumpAndSettle();
    final context = t.element(find.text('连接家庭媒体库'));
    expect(Theme.of(context).brightness, Brightness.light);
    await t.ensureVisible(find.text('配对并进入'));
    await t.pumpAndSettle();
    expect(find.text('配对并进入').hitTestable(), findsOneWidget);
    expect(t.takeException(), isNull);
  });

  Finder selected(String text) => find.descendant(
    of: find.byKey(const ValueKey('remote-selection')),
    matching: find.text(text),
  );

  Future<void> key(WidgetTester t, LogicalKeyboardKey k) async {
    await t.sendKeyEvent(k);
    await t.pumpAndSettle();
  }

  const up = LogicalKeyboardKey.arrowUp,
      down = LogicalKeyboardKey.arrowDown,
      left = LogicalKeyboardKey.arrowLeft,
      right = LogicalKeyboardKey.arrowRight;

  testWidgets('电视异步加载后获得焦点，遥控器滚动长目录并找回上次位置', (t) async {
    final wait = Completer<void>();
    final api = LibraryApi.lan(
      '10.0.0.1',
      token: 'x' * 43,
      client: MockClient((r) async {
        await wait.future;
        if (r.url.path == '/continue') return json({'items': []});
        final folder = r.url.queryParameters['id'];
        return json({
          'items': folder == null
              ? [
                  for (var i = 0; i < 50; i++)
                    {'name': '目录 $i', 'id': '$i', 'kind': 'folder'},
                ]
              : [
                  {'name': '第 $folder 集', 'kind': 'video', 'id': 'film'},
                ],
        });
      }),
    );
    await t.pumpWidget(
      MaterialApp(home: LibraryPage(api: api, android: true, television: true)),
    );
    await t.pump();
    wait.complete();
    await t.pumpAndSettle();
    expect(selected('目录 0'), findsOneWidget);
    for (var i = 0; i < 19; i++) {
      await key(t, down);
    }
    expect(selected('目录 19').hitTestable(), findsOneWidget);
    await key(t, LogicalKeyboardKey.select);
    expect(selected('第 19 集'), findsOneWidget);
    await key(t, left);
    expect(selected('目录 19').hitTestable(), findsOneWidget);
    await key(t, up);
    await key(t, right);
    expect(selected('第 18 集'), findsOneWidget);
    await t.binding.handlePopRoute();
    await t.pumpAndSettle();
    expect(selected('目录 18').hitTestable(), findsOneWidget);
  });

  testWidgets('电视兼容未上报电视模式，横向继续观看与设置菜单不抢键', (t) async {
    final api = LibraryApi(
      client: MockClient((r) async {
        if (r.url.path == '/continue') {
          return json({
            'items': [
              for (var i = 0; i < 6; i++)
                {
                  'id': '$i',
                  'name': '续播 $i',
                  'position_ms': 100,
                  'duration_ms': 1000,
                  'revision': 1,
                },
            ],
          });
        }
        return json({
          'items': [
            {'id': 'd', 'name': '剧集', 'kind': 'folder'},
          ],
        });
      }),
    );
    await t.pumpWidget(MaterialApp(home: LibraryPage(api: api, android: true)));
    await t.pumpAndSettle();
    for (var i = 0; i < 5; i++) {
      await key(t, right);
    }
    expect(selected('续播 5').hitTestable(), findsOneWidget);
    await key(t, left);
    await key(t, down);
    expect(selected('剧集'), findsOneWidget);
    await key(t, up);
    expect(selected('续播 4').hitTestable(), findsOneWidget);
    await key(t, up);
    await key(t, right);
    await key(t, LogicalKeyboardKey.enter);
    expect(find.text('续播时回退 3 秒'), findsOneWidget);
    await t.binding.handlePopRoute();
    await t.pumpAndSettle();
    await key(t, down);
    expect(selected('续播 4'), findsOneWidget);
  });

  testWidgets('电视离线时可用遥控确认重连，空目录可退回', (t) async {
    var offline = true;
    final api = LibraryApi(
      client: MockClient((r) async {
        if (offline) return json({}, 503);
        if (r.url.path == '/continue' || r.url.queryParameters['id'] != null) {
          return json({'items': []});
        }
        return json({
          'items': [
            {'name': '空目录', 'id': 'd', 'kind': 'folder'},
          ],
        });
      }),
    );
    await t.pumpWidget(
      MaterialApp(home: LibraryPage(api: api, android: true, television: true)),
    );
    await t.pumpAndSettle();
    expect(selected('重新连接'), findsOneWidget);
    offline = false;
    await key(t, LogicalKeyboardKey.select);
    expect(selected('空目录'), findsOneWidget);
    await key(t, LogicalKeyboardKey.enter);
    expect(find.textContaining('还没有视频'), findsOneWidget);
    await key(t, left);
    expect(selected('空目录'), findsOneWidget);
  });
  final surface = find.byKey(const ValueKey('phone-video'));
  Future<FakeEngine> phone(
    WidgetTester t,
    List<MethodCall> calls, {
    FutureOr<double> Function(double?)? volume,
  }) async {
    await t.binding.setSurfaceSize(const Size(360, 720));
    addTearDown(() => t.binding.setSurfaceSize(null));
    const channel = MethodChannel('liteplay/device');
    final messenger = t.binding.defaultBinaryMessenger;
    messenger.setMockMethodCallHandler(channel, (call) async {
      calls.add(call);
      if (call.method == 'mediaVolume') {
        return volume!(call.arguments as double?);
      }
      return call.method == 'brightness' ? .4 : null;
    });
    addTearDown(() => messenger.setMockMethodCallHandler(channel, null));
    final player = FakeEngine();
    final api = LibraryApi(
      client: MockClient((req) async {
        if (req.method == 'HEAD') return http.Response('', 200);
        return json({
          'position_ms': 30000,
          'duration_ms': 60000,
          'revision': 1,
        });
      }),
    );
    await t.pumpWidget(
      MaterialApp(
        home: Builder(
          builder: (context) => TextButton(
            onPressed: () => Navigator.push(
              context,
              MaterialPageRoute<String>(
                builder: (_) => WatchPage(
                  api: api,
                  entry: const Entry('x', '用来验证手机播放器手势的长文件名.mkv'),
                  mobile: true,
                  rewind: false,
                  createEngine: () => player,
                ),
              ),
            ),
            child: const Text('媒体库'),
          ),
        ),
      ),
    );
    await t.tap(find.text('媒体库'));
    await t.pumpAndSettle();
    return player;
  }

  testWidgets('手机单击切换控件，双击暂停和恢复，三秒自动隐藏', (t) async {
    final player = await phone(t, []);
    await t.pump(const Duration(seconds: 4));
    expect(find.byTooltip('全屏'), findsNothing);
    await t.tap(surface);
    await t.pump(const Duration(milliseconds: 400));
    await t.pumpAndSettle();
    expect(find.byTooltip('全屏'), findsOneWidget);
    expect(player.playing, isTrue);
    for (final playing in [false, true]) {
      await t.tap(surface);
      await t.pump(const Duration(milliseconds: 90));
      await t.tap(surface);
      await t.pumpAndSettle();
      expect(player.playing, playing);
      await t.pump(const Duration(milliseconds: 400));
    }
    expect(player.seeks, isEmpty);
    await t.binding.handlePopRoute();
    await t.pumpAndSettle();
  });

  testWidgets('手机横滑预览，抬手只跳一次，取消不跳，首尾限位', (t) async {
    final player = await phone(t, []);
    final drag = await t.startGesture(const Offset(100, 360));
    await drag.moveBy(const Offset(90, 3));
    await t.pump();
    expect(player.seeks, isEmpty);
    expect(find.textContaining('00:45'), findsWidgets);
    await drag.up();
    await t.pumpAndSettle();
    expect(player.seeks, [45000]);
    final cancel = await t.startGesture(const Offset(100, 360));
    await cancel.moveBy(const Offset(75, 0));
    await cancel.cancel();
    await t.pumpAndSettle();
    expect(player.seeks, [45000]);
    await t.dragFrom(const Offset(300, 360), const Offset(-295, 0));
    await t.pumpAndSettle();
    await t.dragFrom(const Offset(20, 360), const Offset(400, 0));
    await t.pumpAndSettle();
    expect(player.seeks, [45000, 0, 60000]);
    expect(player.volume, 50);
    await t.binding.handlePopRoute();
    await t.pumpAndSettle();
  });

  testWidgets('手机左侧调窗口亮度并还原，不触发音量', (t) async {
    final calls = <MethodCall>[];
    final player = await phone(t, calls);
    final gesture = await t.startGesture(const Offset(80, 360));
    await gesture.moveBy(const Offset(1, -126));
    await t.pump();
    expect(find.textContaining('亮度'), findsOneWidget);
    expect(calls.last.method, 'setBrightness');
    expect(calls.last.arguments, closeTo(.65, .001));
    await gesture.up();
    expect(player.volume, 50);
    await t.dragFrom(const Offset(80, 200), const Offset(1, 400));
    await t.pumpAndSettle();
    expect(calls.last.arguments, .05);
    expect(calls.where((c) => c.method == 'mediaVolume'), isEmpty);
    expect(player.seeks, isEmpty);
    await t.binding.handlePopRoute();
    await t.pumpAndSettle();
    expect(calls.last.method, 'setBrightness');
    expect(calls.last.arguments, isNull);
  });

  testWidgets('手机右侧从系统 60% 上调到 80%，按机身键后从新档位起滑', (t) async {
    final calls = <MethodCall>[];
    var steps = 9, origin = 0;
    final player = await phone(
      t,
      calls,
      volume: (delta) {
        if (delta == null) {
          origin = steps;
        } else {
          steps = (origin + 15 * delta).round().clamp(0, 15);
        }
        return steps / 15;
      },
    );
    final drag = await t.startGesture(const Offset(280, 360));
    await drag.moveBy(const Offset(0, -100.8));
    await t.pumpAndSettle();
    expect(origin, 9);
    expect(steps, 12);
    expect(find.text('媒体音量  80%'), findsOneWidget);
    await drag.up();
    await t.pump();
    steps = 6;
    await t.dragFrom(const Offset(280, 360), const Offset(0, 100.8));
    await t.pumpAndSettle();
    expect(origin, 6);
    expect(steps, 3);
    expect(
      calls.where((c) => c.method == 'mediaVolume' && c.arguments == null),
      hasLength(2),
    );
    expect(player.volume, 50);
    expect(player.seeks, isEmpty);
    await t.binding.handlePopRoute();
    await t.pumpAndSettle();
    expect(steps, 3);
  });

  testWidgets('系统限音时显示实际档位，松手后迟到的音量回调不重开提示', (t) async {
    final lateReply = Completer<double>();
    bool delay = false;
    final player = await phone(
      t,
      [],
      volume: (delta) {
        if (delta == null) return .6;
        return delay ? lateReply.future : 10 / 15;
      },
    );
    final drag = await t.startGesture(const Offset(280, 500));
    await drag.moveBy(const Offset(0, -250));
    await t.pumpAndSettle();
    expect(find.text('媒体音量  67%'), findsOneWidget);
    delay = true;
    await drag.moveBy(const Offset(0, -40));
    await drag.up();
    lateReply.complete(.8);
    await t.pumpAndSettle();
    expect(find.textContaining('媒体音量'), findsNothing);
    expect(player.volume, 50);
    await t.binding.handlePopRoute();
    await t.pumpAndSettle();
  });

  testWidgets('系统拒绝音量操作时提示使用机身键，不私自改变播放器增益', (t) async {
    final player = await phone(
      t,
      [],
      volume: (_) => throw PlatformException(code: 'fixed'),
    );
    final drag = await t.startGesture(const Offset(280, 360));
    await drag.moveBy(const Offset(0, -80));
    await t.pumpAndSettle();
    expect(find.textContaining('请使用机身音量键'), findsOneWidget);
    expect(player.volume, 50);
    await drag.up();
    await t.binding.handlePopRoute();
    await t.pumpAndSettle();
  });

  testWidgets('手机全屏横竖切换不重开视频，第一次返回退出全屏，第二次离开', (t) async {
    final calls = <MethodCall>[];
    final player = await phone(t, calls);
    player.position = 41234;
    await t.tap(find.byTooltip('全屏'));
    await t.binding.setSurfaceSize(const Size(720, 360));
    await t.pumpAndSettle();
    expect(calls.last.method, 'fullscreen');
    expect(calls.last.arguments, true);
    expect(find.byTooltip('退出全屏'), findsOneWidget);
    await t.binding.handlePopRoute();
    await t.binding.setSurfaceSize(const Size(360, 720));
    await t.pumpAndSettle();
    expect(calls.last.arguments, false);
    expect(player.position, 41234);
    expect(player.playing, isTrue);
    expect(find.byTooltip('全屏'), findsOneWidget);
    await t.binding.handlePopRoute();
    await t.pumpAndSettle();
    expect(find.text('媒体库'), findsOneWidget);
  });

  testWidgets('Mac 默认连接本机，可进入配对界面并切回本机', (t) async {
    const channel = MethodChannel('liteplay/device');
    final messenger = t.binding.defaultBinaryMessenger;
    messenger.setMockMethodCallHandler(channel, (call) async => null);
    addTearDown(() => messenger.setMockMethodCallHandler(channel, null));
    await t.pumpWidget(const MaterialApp(home: PairingPage(allowLocal: true)));
    await t.pumpAndSettle();
    expect(t.widget<LibraryPage>(find.byType(LibraryPage)).api.remote, isFalse);
    await t.tap(find.byTooltip('播放设置'));
    await t.pumpAndSettle();
    await t.tap(find.text('连接其他家庭服务器'));
    await t.pumpAndSettle();
    expect(find.text('Mac'), findsOneWidget);
    await t.tap(find.text('连接这台 Mac 上的服务'));
    await t.pumpAndSettle();
    expect(t.widget<LibraryPage>(find.byType(LibraryPage)).api.remote, isFalse);
  });

  testWidgets('Mac 恢复钥匙串中的局域网凭据，忘记后允许本机连接', (t) async {
    const channel = MethodChannel('liteplay/device');
    final messenger = t.binding.defaultBinaryMessenger;
    bool forgot = false;
    messenger.setMockMethodCallHandler(channel, (call) async {
      if (call.method == 'read') {
        return jsonEncode({'ip': '192.168.2.5', 'token': 'x' * 43});
      }
      if (call.method == 'forget') forgot = true;
      return null;
    });
    addTearDown(() => messenger.setMockMethodCallHandler(channel, null));
    await t.pumpWidget(const MaterialApp(home: PairingPage(allowLocal: true)));
    await t.pumpAndSettle();
    final api = t.widget<LibraryPage>(find.byType(LibraryPage)).api;
    expect(api.remote, isTrue);
    expect(api.headers['Authorization'], 'Bearer ${'x' * 43}');
    await t.tap(find.byTooltip('播放设置'));
    await t.pumpAndSettle();
    await t.tap(find.text('忘记此服务器并重新配对'));
    await t.pumpAndSettle();
    await t.tap(find.text('忘记'));
    await t.pumpAndSettle();
    expect(forgot, isTrue);
    expect(find.text('连接这台 Mac 上的服务'), findsOneWidget);
  });

  testWidgets('媒体盘离线只重试当前目录，重连恢复并停止轮询', (t) async {
    var attempts = 0;
    final api = LibraryApi(
      client: MockClient((req) async {
        if (req.url.path == '/continue') return json({'items': []});
        if (req.url.queryParameters['id'] == null) {
          return json({
            'items': [
              {'name': '目录', 'kind': 'folder', 'id': 'dir'},
            ],
          });
        }
        expect(req.url.queryParameters['id'], 'dir');
        if (++attempts < 3) return json({}, 503);
        return json({
          'items': [
            {'name': '重新挂载.mkv', 'kind': 'video', 'id': 'ok'},
          ],
        });
      }),
    );
    await t.pumpWidget(LitePlay(api: api));
    await t.pumpAndSettle();
    await t.tap(find.text('目录'));
    await t.pumpAndSettle();
    expect(find.textContaining('自动刷新'), findsOneWidget);
    for (var i = 0; i < 2; i++) {
      await t.pump(const Duration(seconds: 5));
      await t.pumpAndSettle();
    }
    expect(find.text('重新挂载.mkv'), findsOneWidget);
    await t.pump(const Duration(seconds: 10));
    expect(attempts, 3);
  });
  test('只接受私网 IPv4 地址，配对完成后用请求头鉴权', () async {
    for (final input in [
      '8.8.8.8',
      '192.168.1.2@foo',
      '192.168.1.1:8080',
      '0.0.0.0',
      '127.0.0.1',
      '172.32.0.1',
      '10.0.1.300',
    ]) {
      expect(() => lanServer(input), throwsA(isA<ApiFailure>()));
    }
    final requests = <http.Request>[];
    final token = 'x' * 43;
    final api = LibraryApi.lan(
      '192.168.0.2',
      client: MockClient((req) async {
        requests.add(req);
        if (req.url.path == '/pair') {
          return json({'token': token}, 201);
        }
        if (req.method == 'HEAD') {
          return http.Response('', 200);
        }
        if (req.url.path.startsWith('/progress/')) {
          return json({'position_ms': 0, 'duration_ms': 0, 'revision': 0});
        }
        return json({'items': []});
      }),
    );
    await api.pair('客厅电视', '012345');
    await api.folders();
    await api.recent();
    await api.prepare('abc');
    await api.save('abc', 5000, 10000, 0);
    expect(requests.first.method, 'POST');
    expect(jsonDecode(requests.first.body)['code'], '012345');
    expect(requests.first.headers['authorization'], isNull);
    for (final r in requests.skip(1)) {
      expect(r.headers['authorization'], 'Bearer $token');
      expect(r.url.toString(), isNot(contains(token)));
      expect(r.followRedirects, isFalse);
    }
    expect(api.stream('abc').toString(), 'http://192.168.0.2:8080/stream/abc');
  });

  test('撤销后不再周期重试写入', () async {
    var writes = 0;
    final session = PlaybackSession(const Progress(0, 0, 0), (p, d, r) async {
      writes++;
      throw const Unauthorized();
    });
    await session.report(15, 100);
    await session.report(35, 100);
    expect(session.revoked, isTrue);
    expect(writes, 1);
  });

  testWidgets('遥控器确认、左右跳转、音轨和字幕菜单、系统返回键', (t) async {
    final engine = FakeEngine();
    final api = LibraryApi.lan(
      '10.0.0.1',
      token: 'x' * 43,
      client: MockClient((req) async {
        if (req.method == 'HEAD') {
          return http.Response('', 200);
        }
        return json({'position_ms': 0, 'duration_ms': 60000, 'revision': 0});
      }),
    );
    await t.pumpWidget(
      MaterialApp(
        home: Builder(
          builder: (context) => TextButton(
            onPressed: () => Navigator.push(
              context,
              MaterialPageRoute<String>(
                builder: (_) => WatchPage(
                  entry: const Entry('video', '家庭影院.mkv'),
                  useRemoteKeys: true,
                  api: api,
                  rewind: true,
                  createEngine: () => engine,
                ),
              ),
            ),
            child: const Text('媒体库'),
          ),
        ),
      ),
    );
    await t.tap(find.text('媒体库'));
    await t.pumpAndSettle();
    expect(engine.openHeaders, api.headers);
    await t.sendKeyEvent(LogicalKeyboardKey.select);
    expect(engine.playing, isFalse);
    await t.sendKeyEvent(LogicalKeyboardKey.arrowRight);
    expect(engine.position, 10000);
    await t.sendKeyEvent(LogicalKeyboardKey.arrowLeft);
    expect(engine.position, 0);
    for (final key in [
      LogicalKeyboardKey.arrowUp,
      LogicalKeyboardKey.arrowDown,
    ]) {
      await t.sendKeyEvent(key);
      await t.pumpAndSettle();
      final label = key == LogicalKeyboardKey.arrowUp ? '中文音轨' : '中文字幕';
      expect(find.text(label), findsOneWidget);
      await t.sendKeyEvent(LogicalKeyboardKey.arrowDown);
      await t.pumpAndSettle();
      await t.sendKeyEvent(LogicalKeyboardKey.select);
      await t.pumpAndSettle();
      expect(engine.choice, label);
    }
    await t.binding.handlePopRoute();
    await t.pumpAndSettle();
    expect(find.text('媒体库'), findsOneWidget);
  });
  test('23:15 回退三秒，可关闭，已完成从头开始', () {
    const record = Progress(1395000, 3150000, 1);
    expect(clock(record.resumeAt(rewind: true)), '23:12');
    expect(record.resumeAt(rewind: false), 1395000);
    expect(const Progress(1500, 3000, 1).resumeAt(rewind: true), 0);
    expect(
      const Progress(96, 100, 1, completed: true).resumeAt(rewind: true),
      0,
    );
  });

  test('串行提交并合并连续操作，允许主动回退', () async {
    final writes = <(int, int)>[];
    final gate = Completer<void>();
    final s = PlaybackSession(const Progress(0, 0, 0), (p, d, r) async {
      writes.add((p, r));
      await gate.future;
      return Progress(p, d, r + 1);
    });
    await s.report(100, 0);
    final saving = s.report(5000, 10000);
    await Future<void>.delayed(Duration.zero);
    s.report(8000, 10000);
    s.report(1500, 10000);
    gate.complete();
    await saving;
    await s.report(1500, 10000);
    expect(writes, [(5000, 0), (1500, 1)]);
  });

  test('网络失败不改版本，409 后暂停和退出均不能覆盖新会话', () async {
    var calls = 0;
    final api = LibraryApi(
      client: MockClient((req) async {
        calls++;
        expect(req.method, 'PUT');
        expect(req.url.toString(), 'http://127.0.0.1:8080/progress/test');
        expect(jsonDecode(req.body)['expected_revision'], 3);
        if (calls == 1) {
          throw http.ClientException('offline');
        }
        return json({
          'current': {'revision': 4, 'position_ms': 8000, 'duration_ms': 9000},
        }, 409);
      }),
    );
    final s = PlaybackSession(
      const Progress(0, 0, 3),
      (p, d, r) => api.save('test', p, d, r),
    );
    await s.report(2000, 9000);
    expect(s.failed, isTrue);
    await s.report(3000, 9000);
    await s.report(4500, 9000);
    expect(calls, 2);
    expect(s.conflict?.position, 8000);
  });

  testWidgets('中文目录、返回、继续观看、离线后重试', (t) async {
    bool offline = true;
    final api = LibraryApi(
      client: MockClient((req) async {
        if (offline) {
          return json({}, 503);
        }
        if (req.url.path == '/continue') {
          return json({
            'items': [
              {
                'id': 'a',
                'name': '上次播放.mkv',
                'position_ms': 1395000,
                'duration_ms': 3150000,
                'revision': 1,
              },
            ],
          });
        }
        return json({
          'items': req.url.queryParameters['id'] == 'dir'
              ? [
                  {
                    'id': 'a',
                    'name': '第 2 集.mkv',
                    'kind': 'video',
                    'size_bytes': 5242880,
                  },
                ]
              : [
                  {'id': 'dir', 'name': '剧集 一', 'kind': 'folder'},
                ],
        });
      }),
    );
    await t.pumpWidget(LitePlay(api: api));
    await t.pumpAndSettle();
    expect(find.textContaining('媒体盘未连接'), findsOneWidget);
    offline = false;
    await t.tap(find.text('重新连接'));
    await t.pumpAndSettle();
    expect(find.text('上次播放.mkv'), findsOneWidget);
    await t.tap(find.text('剧集 一'));
    await t.pumpAndSettle();
    expect(find.text('第 2 集.mkv'), findsOneWidget);
    await t.tap(find.byIcon(Icons.arrow_back_rounded));
    await t.pumpAndSettle();
    expect(find.text('继续观看'), findsOneWidget);
  });

  testWidgets('按 Esc 离开时等待进度写入，未到五秒也保存', (t) async {
    final engine = FakeEngine();
    final gate = Completer<void>();
    final positions = <int>[];
    final api = LibraryApi(
      client: MockClient((request) async {
        if (request.method == 'HEAD') {
          return http.Response('', 200);
        }
        if (request.method == 'PUT') {
          positions.add(jsonDecode(request.body)['position_ms']);
          await gate.future;
        }
        return json({
          'position_ms': positions.lastOrNull ?? 0,
          'duration_ms': 60000,
          'revision': positions.length,
        });
      }),
    );
    await t.pumpWidget(
      MaterialApp(
        home: Builder(
          builder: (context) => TextButton(
            onPressed: () => Navigator.push(
              context,
              MaterialPageRoute(
                builder: (_) => WatchPage(
                  entry: const Entry('video', '测试.mkv'),
                  api: api,
                  rewind: true,
                  createEngine: () => engine,
                ),
              ),
            ),
            child: const Text('媒体库'),
          ),
        ),
      ),
    );
    await t.tap(find.text('媒体库'));
    await t.pumpAndSettle();
    engine.position = 3200;
    await t.sendKeyEvent(LogicalKeyboardKey.escape);
    await t.pump();
    expect(positions, [3200]);
    expect(find.text('测试.mkv'), findsOneWidget);
    gate.complete();
    await t.pumpAndSettle();
    expect(find.text('媒体库'), findsOneWidget);
  });

  testWidgets('Windows 收到托盘隐藏消息时暂停并保存进度', (t) async {
    final engine = FakeEngine();
    final writes = <int>[];
    final api = LibraryApi(
      client: MockClient((req) async {
        if (req.method == 'HEAD') return http.Response('', 200);
        if (req.method == 'PUT') {
          writes.add(jsonDecode(req.body)['position_ms']);
        }
        return json({
          'position_ms': 0,
          'duration_ms': 60000,
          'revision': 1 + writes.length,
        });
      }),
    );
    addTearDown(api.close);
    await t.pumpWidget(
      MaterialApp(
        home: WatchPage(
          api: api,
          entry: const Entry('demo', 'demo.mkv'),
          rewind: false,
          createEngine: () => engine,
        ),
      ),
    );
    await t.pumpAndSettle();
    engine.position = 2300;
    for (var i = 0; i < 2; i++) {
      await t.binding.defaultBinaryMessenger.handlePlatformMessage(
        'liteplay/tray',
        const StandardMethodCodec().encodeMethodCall(const MethodCall('hide')),
        (_) {},
      );
      await t.pump();
      expect(engine.playing, isFalse);
    }
    expect(writes, [2300]);
    await t.pumpWidget(const SizedBox.shrink());
  }, variant: TargetPlatformVariant.only(TargetPlatform.windows));

  testWidgets('播放器每五秒和暂停保存，方向键快进，后台冲突提示', (t) async {
    final engine = FakeEngine();
    final writes = <int>[];
    final revisions = <int>[];
    final api = LibraryApi(
      client: MockClient((req) async {
        if (req.method == 'HEAD') {
          return http.Response('', 200);
        }
        if (req.method == 'PUT') {
          final body = jsonDecode(req.body);
          writes.add(body['position_ms']);
          revisions.add(body['expected_revision']);
        }
        final record = {
          'position_ms': 9000,
          'duration_ms': 60000,
          'revision': 1 + writes.length,
        };
        if (writes.length == 3) {
          return json({'current': record}, 409);
        }
        return json(record);
      }),
    );
    await t.pumpWidget(
      MaterialApp(
        home: Builder(
          builder: (context) => TextButton(
            onPressed: () => Navigator.push(
              context,
              MaterialPageRoute(
                builder: (_) => WatchPage(
                  api: api,
                  entry: const Entry('video', '测试.mkv'),
                  rewind: true,
                  createEngine: () => engine,
                ),
              ),
            ),
            child: const Text('打开'),
          ),
        ),
      ),
    );
    await t.tap(find.text('打开'));
    await t.pumpAndSettle();
    expect(engine.position, 6000);
    engine.position = 11000;
    await t.pump(const Duration(seconds: 5));
    expect(writes, [11000]);
    await t.sendKeyEvent(LogicalKeyboardKey.arrowRight);
    await t.sendKeyEvent(LogicalKeyboardKey.space);
    await t.pump();
    expect(writes, [11000, 21000]);
    engine.position = 23000;
    t.binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);
    t.binding.handleAppLifecycleStateChanged(AppLifecycleState.inactive);
    await t.pump();
    await t.pumpAndSettle();
    expect(writes, [11000, 21000, 23000]);
    t.binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);
    await t.pumpAndSettle();
    expect(revisions, [1, 2, 3]);
    expect(find.textContaining('停止上报'), findsOneWidget);
    engine.position = 25000;
    await t.sendKeyEvent(LogicalKeyboardKey.escape);
    await t.pumpAndSettle();
    expect(find.text('打开'), findsOneWidget);
    expect(writes, [11000, 21000, 23000]);
  });
}

class FakeEngine extends PlaybackEngine {
  Map<String, String>? openHeaders;
  String? choice;
  @override
  List<TrackOption> tracks(bool audio) => [
    (id: '1', label: audio ? '中文音轨' : '中文字幕', selected: false),
  ];
  @override
  Future<void> selectTrack(bool audio, String id) async {
    choice = tracks(audio).single.label;
  }

  @override
  int position = 0;
  final seeks = <int>[];
  @override
  int duration = 60000;
  @override
  bool playing = true;
  @override
  bool buffering = false;
  @override
  bool completed = false;
  @override
  bool broken = false;
  @override
  double volume = 50;
  @override
  Widget surface() => const SizedBox();
  @override
  Future<void> open(Uri uri, int start, Map<String, String> headers) async {
    openHeaders = headers;
    position = start;
  }

  @override
  Future<void> toggle() async {
    playing = !playing;
    notifyListeners();
  }

  @override
  Future<void> seek(int ms) async {
    seeks.add(ms);
    position = ms;
    notifyListeners();
  }

  @override
  Future<void> setVolume(double value) async {
    volume = value;
  }
}
