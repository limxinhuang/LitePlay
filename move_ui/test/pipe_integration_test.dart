// 真实命名管道集成测试：Dart 客户端 ↔ Go liteplay-move serve。
// 运行前构建宿主二进制并设置环境变量 LITEPLAY_MOVE_BIN 指向它；
// 未提供时跳过（不伪造结果）。全链路只用临时目录，不触碰真实媒体。
//
//   go build -o <tmp>/liteplay-move.exe ./cmd/liteplay-move
//   LITEPLAY_MOVE_BIN=<tmp>/liteplay-move.exe flutter test --no-pub

@TestOn('windows')
library;

import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:liteplay_move_ui/host_api.dart';
import 'package:liteplay_move_ui/pipe_client.dart';

void main() {
  test('discoverPipe：从 host.json 发现管道名，损坏内容忽略', () {
    final tmp = Directory.systemTemp.createTempSync('lp-ui-discover-');
    try {
      expect(discoverPipe([tmp.path]), isNull);
      File('${tmp.path}${Platform.pathSeparator}host.json')
          .writeAsStringSync(jsonEncode({'pipe': r'\\.\pipe\liteplay-move-test'}));
      expect(discoverPipe([tmp.path]), r'\\.\pipe\liteplay-move-test');
      File('${tmp.path}${Platform.pathSeparator}host.json').writeAsStringSync('{bad json');
      expect(discoverPipe([tmp.path]), isNull);
      // 非管道前缀不接受。
      File('${tmp.path}${Platform.pathSeparator}host.json')
          .writeAsStringSync(jsonEncode({'pipe': 'not-a-pipe'}));
      expect(discoverPipe([tmp.path]), isNull);
    } finally {
      tmp.deleteSync(recursive: true);
    }
  });

  final bin = Platform.environment['LITEPLAY_MOVE_BIN'] ?? '';
  final available = bin.isNotEmpty && File(bin).existsSync();

  test('真实管道往返：hello / tasks / events / 未绑定 status 报错', () async {
    if (!available) {
      markTestSkipped('未提供 LITEPLAY_MOVE_BIN（先 go build ./cmd/liteplay-move）');
      return;
    }
    final tmp = Directory.systemTemp.createTempSync('lp-ui-pipe-');
    Process? proc;
    PipeMoveHostClient? client;
    try {
      proc = await Process.start(bin, ['-data', tmp.path, 'serve']);
      final hostFile = File('${tmp.path}${Platform.pathSeparator}host.json');
      var waited = 0;
      while (!hostFile.existsSync() && waited < 15000) {
        await Future<void>.delayed(const Duration(milliseconds: 50));
        waited += 50;
      }
      expect(hostFile.existsSync(), isTrue, reason: '宿主应在 15 秒内写出 host.json');
      final info = jsonDecode(hostFile.readAsStringSync()) as Map<String, dynamic>;
      final pipe = info['pipe'] as String;
      expect(pipe, startsWith(r'\\.\pipe\'));
      expect(info['mode'], 'user');

      final stale = Directory('${tmp.path}/stale')..createSync();
      File('${stale.path}/host.json').writeAsStringSync(jsonEncode({'pipe': r'\\.\pipe\liteplay-move-00000000'}));
      client = await PipeMoveHostClient.connect(dataDirs: [stale.path, tmp.path]);
      final h = await client.hello();
      expect(h.hostVersion, hostProtocolVersion);
      expect(h.mode, 'user');
      expect(h.bound, isFalse);

      final ts = await client.tasks();
      expect(ts, isEmpty);

      final (evs, next) = await client.events(0);
      expect(evs, isEmpty);
      expect(next, 0);

      // 未导入绑定时 status 应报 ENGINE_ERROR，而不是崩溃或假数据。
      await expectLater(
        client.status(),
        throwsA(isA<HostException>().having((e) => e.code, 'code', 'ENGINE_ERROR')),
      );

      // 关闭后请求应被拒绝。
      client.close();
      await expectLater(client.hello(), throwsA(isA<HostException>()));
      client = null;
    } finally {
      client?.close();
      proc?.kill();
      await proc?.exitCode;
      // Windows 上进程退出后句柄释放可能略有延迟，重试删除临时目录。
      for (var i = 0; i < 10; i++) {
        try {
          if (tmp.existsSync()) tmp.deleteSync(recursive: true);
          break;
        } catch (_) {
          await Future<void>.delayed(const Duration(milliseconds: 100));
        }
      }
    }
  }, timeout: const Timeout(Duration(seconds: 90)));
}