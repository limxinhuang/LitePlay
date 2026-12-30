import 'dart:convert';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:liteplay_desktop/main.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  const channel = MethodChannel('liteplay/desktop');
  final mock =
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
  late List<String> calls;
  late String status;
  late String mode;
  setUp(() {
    calls = [];
    status = '{}';
    mode = 'player';
    mock.setMockMethodCallHandler(channel, (message) async {
      calls.add(message.method);
      if (message.method == 'mode') return mode;
      if (message.method == 'status') return status;
      if (message.method == 'confirm') {
        return jsonEncode({'ip': '192.168.1.41', 'token': 'a' * 43});
      }
      if (message.method == 'start' || message.method == 'start-computer') {
        status = jsonEncode({'state': 'waiting', 'code': '01234567'});
      }
      if (message.method == 'forget') status = '{}';
      return '';
    });
  });
  tearDown(() => mock.setMockMethodCallHandler(channel, null));
  Future<void> show(WidgetTester tester) async {
    await tester.pumpWidget(const Desktop(transfer: Text('transfer test')));
    await tester.pumpAndSettle();
  }

  testWidgets('Switch tabs without losing playback pairing form', (
    tester,
  ) async {
    await show(tester);
    await tester.enterText(find.byType(TextField).first, '192.168.1.41');
    await tester.tap(find.text('视频搬移'));
    await tester.pumpAndSettle();
    expect(find.text('transfer test'), findsOneWidget);
    await tester.tap(find.text('媒体库'));
    await tester.pumpAndSettle();
    expect(find.text('192.168.1.41'), findsOneWidget);
    await tester.tap(find.text('配对并进入'));
    await tester.pumpAndSettle();
    expect(find.textContaining('请输入管理中心显示'), findsOneWidget);
    expect(calls, isNot(contains('write')));
  });
  testWidgets('Remote approval keeps listening while on transfer tab', (
    tester,
  ) async {
    await show(tester);
    await tester.tap(find.text('电脑在外地'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('显示播放码'));
    await tester.pumpAndSettle();
    expect(find.text('01234567'), findsOneWidget);
    await tester.tap(find.text('视频搬移'));
    await tester.pumpAndSettle();
    status = jsonEncode({'state': 'review', 'fingerprint': '1234-ABCD'});
    await tester.pump(const Duration(seconds: 3));
    await tester.tap(find.text('媒体库'));
    await tester.pumpAndSettle();
    expect(find.text('1234-ABCD'), findsOneWidget);
    expect(calls, isNot(contains('confirm')));
    await tester.tap(find.text('不一致，取消连接'));
    await tester.pumpAndSettle();
    expect(calls, contains('forget'));
  });
  testWidgets('Restart restores only a pending fingerprint', (tester) async {
    status = jsonEncode({'state': 'review', 'fingerprint': 'ABCD-1234'});
    await show(tester);
    expect(find.text('ABCD-1234'), findsOneWidget);
    expect(calls, ['read', 'mode', 'status']);
  });
  testWidgets('新电脑只显示一份配对码，核对一次家庭指纹', (tester) async {
    mode = 'desktop';
    await show(tester);
    expect(find.text('一次配对，看片和传文件'), findsOneWidget);
    expect(find.byType(TextField), findsNothing);
    expect(find.text('视频搬移'), findsNothing);
    await tester.tap(find.text('显示配对码'));
    await tester.pumpAndSettle();
    expect(find.text('01234567'), findsOneWidget);
    expect(calls.where((m) => m.startsWith('start')), ['start-computer']);
    status = jsonEncode({'state': 'review', 'fingerprint': 'ABCD-1234'});
    await tester.pump(const Duration(seconds: 3));
    await tester.pumpAndSettle();
    expect(find.text('确认连接，开始使用'), findsOneWidget);
    expect(calls, isNot(contains('confirm')));
    await tester.tap(find.text('不一致，取消连接'));
    await tester.pumpAndSettle();
    expect(find.text('显示配对码'), findsOneWidget);
  });
  testWidgets('一次确认进入媒体库并可切换到搬移页', (tester) async {
    mode = 'desktop';
    status = jsonEncode({'state': 'review', 'fingerprint': 'ABCD-1234'});
    await show(tester);
    await tester.tap(find.text('确认连接，开始使用'));
    await tester.pumpAndSettle();
    expect(calls.where((m) => m == 'confirm'), hasLength(1));
    expect(find.text('显示配对码'), findsNothing);
    await tester.tap(find.text('视频搬移'));
    await tester.pumpAndSettle();
    expect(find.text('transfer test'), findsOneWidget);
  });
  testWidgets('重启时恢复联合配对待确认状态，不再索取配对码', (tester) async {
    mode = 'desktop';
    status = jsonEncode({'state': 'review', 'fingerprint': 'ABCD-1234'});
    await show(tester);
    expect(find.text('确认连接，开始使用'), findsOneWidget);
    expect(find.text('显示配对码'), findsNothing);
    expect(find.text('视频搬移'), findsNothing);
  });
}
