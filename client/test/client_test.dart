import 'dart:async';
import 'dart:convert';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:liteplay/api.dart';
import 'package:liteplay/engine.dart';
import 'package:liteplay/main.dart';
import 'package:liteplay/session.dart';
import 'package:liteplay/watch.dart';
import 'package:material_ui/material_ui.dart';

http.Response json(Object data, [int code = 200]) =>
    http.Response.bytes(utf8.encode(jsonEncode(data)), code);

void main() {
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
    position = ms;
    notifyListeners();
  }

  @override
  Future<void> setVolume(double value) async {
    volume = value;
  }
}
