// LitePlay 视频搬移管理器 widget 测试：内存 fake 宿主客户端。
// 覆盖：连接状态栏、绑定导入与兑换、搬移确认文案与三出口、
// 不可搬移禁用、清理三计数与清理对话框、宽窄布局、版本不匹配。
// 真实命名管道往返见 pipe_integration_test.dart（需 LITEPLAY_MOVE_BIN）。

import 'dart:async';
import 'dart:io';

import 'package:material_ui/material_ui.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:liteplay_move_ui/app_state.dart';
import 'package:liteplay_move_ui/home_page.dart';
import 'package:liteplay_move_ui/service_dialog.dart';
import 'package:liteplay_move_ui/file_picker.dart';
import 'package:liteplay_move_ui/host_api.dart';

class FakeHost implements MoveHostClient {
  String version = hostProtocolVersion;
  String mode = 'user';
  bool imported = false;
  bool enrolled = false;
  bool canMove = true;
  bool writable = true;
  bool closed = false;

  int previewCalls = 0;
  Completer<void>? previewGate;
  List<String> previewWarnings = [];
  int confirmCalls = 0;
  String? lastConfirmMode;
  int retryCalls = 0;
  int keepCalls = 0;
  int pauseCalls = 0;
  int cancelCalls = 0;
  String enrolledAlias = '';

  List<TaskInfo> taskList = [];
  final List<HostEvent> ring = [];
  int lastSeq = 0;

  String cleanupState = 'partial';
  int cleanupDeleted = 1;
  int cleanupRetained = 1;
  int cleanupUnknown = 0;
  String? recorded;
  bool paginate = false;

  Map<String, dynamic> bindingJson({bool? enrolledOverride}) => {
        'binding': {
          'alias': '家庭媒体盘',
          'fingerprint': 'fp-1234567890abcdef',
          'relayHost': 'relay.local:7099',
          'expires': 1893456000000,
        },
        'enrolled': enrolledOverride ?? enrolled,
        'deviceAlias': enrolledAlias,
      };

  Map<String, dynamic> capsJson() => {
        'volumeAlias': '家庭媒体盘',
        'volumeId': 'vol-1234567890',
        'mountEpoch': 'epoch-1',
        'rootDirId': 'root-1',
        'freeBytes': 512 * 1024 * 1024 * 1024,
        'writable': writable,
        'canCopy': writable,
        'canMove': canMove,
        'maxMbps': 800,
      };

  void emit(Map<String, dynamic> ev) {
    lastSeq++;
    ring.add(HostEvent.fromJson({...ev, 'seq': lastSeq}));
  }

  @override
  Future<HelloInfo> hello() async => HelloInfo.fromJson({
        'hostVersion': version,
        'mode': mode,
        'engineBuild': 'test',
        'bound': imported,
        'enrolled': enrolled,
        'alias': '家庭媒体盘',
        'fingerprint': 'fp-1234567890abcdef',
        'runningJobs': 0,
        'queueLength': 0,
        'nextSeq': lastSeq,
        'serviceIdent': '',
      });

  @override
  Future<BindingInfo> importBinding(String base64Raw) async {
    imported = true;
    return BindingInfo.fromJson(bindingJson());
  }

  @override
  Future<BindingInfo> enroll(String alias) async {
    enrolled = true;
    enrolledAlias = alias;
    return BindingInfo.fromJson(bindingJson());
  }

  @override
  Future<(BindingInfo, Capabilities?)> status() async {
    if (!imported) throw HostException('ENGINE_ERROR', '尚未导入绑定');
    return (BindingInfo.fromJson(bindingJson()), Capabilities.fromJson(capsJson()));
  }

  @override
  Future<DirPage> dirs({String dirId = '', String cursor = ''}) async => DirPage.fromJson({
        'dirId': dirId.isEmpty ? 'dir-1' : dirId,
        'parentId': dirId.isEmpty ? '' : 'dir-1',
        'breadcrumb': [
          {'dirId': 'root-1', 'name': '媒体盘'},
          {'dirId': 'dir-1', 'name': '电影'},
        ],
        'entries': [
          {'dirId': 'dir-2', 'name': '剧集'},
        ],
        'nextCursor': paginate && cursor.isEmpty ? 'next' : '',
      });

  @override
  Future<PreviewInfo> preview(List<String> paths, String dirId, String mode) async {
    previewCalls++;
    await previewGate?.future;
    return PreviewInfo.fromJson({
      'previewId': 'pv-$previewCalls',
      'digest': 'digest-$previewCalls',
      'mode': mode,
      'dirId': dirId,
      'confirm': 'confirm-token',
      'files': [
        for (final p in paths)
          {'name': p.split(RegExp(r'[\\/]')).last, 'size': 1024},
      ],
      'totalBytes': 1024 * paths.length,
      'expires': 1893456000000,
      'canMove': canMove,
      'warnings': previewWarnings,
    });
  }

  @override
  Future<TaskInfo> confirm(PreviewInfo pv) async {
    confirmCalls++;
    lastConfirmMode = pv.mode;
    final t = TaskInfo.fromJson({
      'batchId': 'batch-0001',
      'mode': pv.mode,
      'created': 1700000000000,
      'fileCount': pv.files.length,
      'totalBytes': pv.totalBytes,
      'state': 'queued',
      'error': '',
    });
    taskList = [t];
    return t;
  }

  @override
  Future<List<TaskInfo>> tasks() async => taskList;

  @override
  Future<BatchStatus> task(String batchId) async => BatchStatus.fromJson({
        'batchId': batchId,
        'state': 'running',
        'revision': 3,
        'mode': 'move',
        'published': 0,
        'files': <Map<String, dynamic>>[],
        'error': '',
      });

  @override
  Future<void> pause(String batchId, int revision) async {
    pauseCalls++;
  }

  @override
  Future<TaskInfo> resume(String batchId) async => taskList.first;

  @override
  Future<void> cancel(String batchId, int revision) async {
    cancelCalls++;
  }

  @override
  Future<CleanupReport> cleanupStatus(String batchId) async => CleanupReport.fromJson({
        'batchId': batchId,
        'state': cleanupState,
        'deleted': cleanupDeleted,
        'retained': cleanupRetained,
        'unknown': cleanupUnknown,
        'items': [
          {'fileId': 'f1', 'name': 'a.mp4', 'result': 'deleted', 'detail': ''},
          {'fileId': 'f2', 'name': 'b.mkv', 'result': cleanupUnknown > 0 ? 'unknown' : 'kept', 'detail': '文件被占用'},
        ],
      });

  @override
  Future<TaskInfo> cleanupRetry(String batchId) async {
    retryCalls++;
    return TaskInfo.fromJson({
      'batchId': batchId,
      'mode': 'move',
      'created': 1700000000000,
      'fileCount': 2,
      'totalBytes': 2048,
      'state': 'queued',
      'error': '',
    });
  }

  @override
  Future<void> cleanupCancel(String batchId) async {}

  @override
  Future<CleanupReport> cleanupKeep(String batchId) async {
    keepCalls++;
    cleanupState = 'done';
    return cleanupStatus(batchId);
  }

  @override
  Future<CleanupReport> cleanupConfirm(String batchId, String fileId, String result) async {
    recorded = '$fileId/$result';
    cleanupUnknown = 0;
    return cleanupStatus(batchId);
  }

  @override
  Future<(List<HostEvent>, int)> events(int since) async =>
      (ring.where((e) => e.seq > since).toList(), lastSeq);

  @override
  Future<void> forget() async {
    imported = false;
    enrolled = false;
  }

  @override
  void close() {
    closed = true;
  }
}

///  enrolled 的 fake：已导入并兑换，直接进主界面。
FakeHost enrolledFake({bool canMove = true}) {
  final f = FakeHost();
  f.imported = true;
  f.enrolled = true;
  f.canMove = canMove;
  return f;
}

Future<AppState> pumpHome(WidgetTester tester, FakeHost fake, {double width = 900, bool integrated = false}) async {
  tester.view.physicalSize = Size(width, 900);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.resetPhysicalSize);
  addTearDown(tester.view.resetDevicePixelRatio);
  final state = AppState(() async => fake);
  await tester.pumpWidget(MaterialApp(
    theme: moveTheme(),
    home: HomePage(state: state, integrated: integrated),
  ));
  await tester.pump();
  await tester.pump();
  return state;
}

Future<void> teardownHome(WidgetTester tester, AppState state) async {
  state.disconnect();
  await tester.pump();
}

class CodeHost extends FakeHost implements PairingClient {
  String phase='idle';
  bool review = false;
  @override
  Map<String,dynamic> bindingJson({bool? enrolledOverride}) => {
    ...super.bindingJson(enrolledOverride:enrolledOverride),
    'needsReview':review,
  };

  @override
  Future<Map<String,dynamic>> pair(String action,{String confirm=''}) async {
    if(action=='start')phase='waiting';
    if(action=='cancel')phase='idle';
    if(action=='confirm'){
      expect(confirm,'fp-1234567890abcdef');
      review=false;
      phase='idle';
    }
    return {'state':phase,'code':'00123456','fingerprint':'fp-1234567890abcdef'};
  }
}

void main() {
  test('容量按 Windows 单位显示，文件和剩余空间不多进一档', () {
    expect(humanBytes(0), '0 B');
    expect(humanBytes(1023), '1023 B');
    for (final (i, label) in ['KB', 'MB', 'GB', 'TB', 'PB', 'EB'].indexed) {
      expect(humanBytes(1 << (10 * (i + 1))), '1.0 $label');
    }
    expect(humanBytes((6.3 * (1 << 30)).round()), '6.3 GB');
    expect(humanBytes((1.7 * (1 << 40)).round()), '1.7 TB');
  });

  testWidgets('检查大文件时有提示且禁止提交，检查完成不自动上传', (tester) async {
    final fake = enrolledFake()..previewGate = Completer<void>();
    final state = await pumpHome(tester, fake);
    state.addSelected([r'C:\videos\a.mp4']);
    await state.openDirs();
    await tester.pump();
    await tester.tap(find.byKey(const Key('preview-button')));
    await tester.pump();
    expect(find.text('检查中…'), findsOneWidget);
    expect(find.textContaining('尚未上传'), findsOneWidget);
    expect(tester.widget<FilledButton>(find.byKey(const Key('submit-button'))).onPressed, isNull);
    fake.previewGate!.complete();
    await tester.pumpAndSettle();
    expect(find.text('共 1.0 KB'), findsOneWidget);
    expect(find.text('重新检查'), findsOneWidget);
    expect(fake.confirmCalls, 0);
    await teardownHome(tester, state);
  });

  testWidgets('空间不足时显示原因并阻止提交，重新检查通过后可传输', (tester) async {
    final fake = enrolledFake()..previewWarnings = ['目标剩余空间不足'];
    final state = await pumpHome(tester, fake);
    state.addSelected([r'C:\videos\a.mp4']);
    await state.openDirs();
    await state.makePreview();
    await tester.pump();
    final submit = find.byKey(const Key('submit-button'));
    expect(find.textContaining('目标剩余空间不足'), findsOneWidget);
    expect(tester.widget<FilledButton>(submit).onPressed, isNull);
    fake.previewWarnings = [];
    await state.makePreview();
    await tester.pump();
    expect(tester.widget<FilledButton>(submit).onPressed, isNotNull);
    expect(fake.confirmCalls, 0);
    await teardownHome(tester, state);
  });

  testWidgets('单文件版直接配对，隐藏宿主管理和断开入口', (tester) async {
    final state = await pumpHome(tester, CodeHost(), integrated: true);
    expect(find.byKey(const Key('start-pair')), findsOneWidget);
    expect(find.byKey(const Key('disconnect')), findsNothing);
    expect(find.byTooltip('Windows 后台服务'), findsNothing);
    await tester.tap(find.byTooltip('后台运行说明'));
    await tester.pumpAndSettle();
    expect(find.textContaining('托盘'), findsOneWidget);
    await tester.tap(find.text('知道了'));
    await tester.pumpAndSettle();
    await teardownHome(tester, state);
  });
  testWidgets('配对码保留前导零，批准后核对指纹才显示目录', (tester) async {
    final host=CodeHost();
    final state=await pumpHome(tester,host,width:520);
    await tester.tap(find.byKey(const Key('start-pair')));
    await tester.pump();
    expect(find.text('0012  3456'),findsOneWidget);
    expect(find.byKey(const Key('submit-bar')),findsNothing);
    host.phase='approved';
    host.enrolled=host.imported=host.review=true;
    await tester.pump(const Duration(seconds:1));
    await tester.pump();
    expect(find.byKey(const Key('confirm-computer')),findsOneWidget);
    expect(state.page,isNull);
    await tester.tap(find.byKey(const Key('confirm-computer')));
    await tester.pump();
    await tester.pump();
    expect(state.page,isNotNull);
    expect(find.byKey(const Key('submit-bar')),findsOneWidget);
    await teardownHome(tester,state);
  });

  test('绑定选择器仅显示 lpmove，视频选择器保留常用扩展名', () {
    expect(fileFilter(binding: true).split('\u0000'), ['搬移绑定文件', '*.lpmove', '', '']);
    expect(fileFilter(binding: false), contains('*.mp4'));
  });
  testWidgets('连接后显示状态栏与绑定面板', (tester) async {
    final fake = FakeHost();
    final state = await pumpHome(tester, fake);
    expect(state.connected, true);
    expect(find.text('使用绑定文件'), findsOneWidget);
    expect(find.byKey(const Key('submit-bar')), findsNothing);
    // 未选择绑定文件时导入按钮禁用。
    final importBtn = tester.widget<FilledButton>(find.byKey(const Key('import-binding')));
    expect(importBtn.onPressed, isNull);
    await teardownHome(tester, state);
  });

  testWidgets('导入绑定并兑换后进入主界面', (tester) async {
    final fake = FakeHost();
    final state = await pumpHome(tester, fake);
    final tmp = Directory.systemTemp.createTempSync('lp-ui-binding-');
    final f = File('${tmp.path}${Platform.pathSeparator}test.lpmove')..writeAsBytesSync([1, 2, 3]);
    try {
      // 真实文件 I/O 需要 runAsync。
      await tester.runAsync(() => state.importBindingFile(f.path));
      await tester.pump();
      expect(fake.imported, true);
      expect(find.text('范围别名：家庭媒体盘'), findsOneWidget);
      expect(find.byKey(const Key('alias-input')), findsOneWidget);
      await tester.tap(find.byKey(const Key('enroll-button')));
      await tester.pump();
      await tester.pump();
      expect(fake.enrolled, true);
      expect(fake.enrolledAlias, '公司电脑');
      expect(find.byKey(const Key('submit-bar')), findsOneWidget);
      expect(find.text('这台电脑'), findsOneWidget);
      expect(find.text('家里的硬盘'), findsOneWidget);
    } finally {
      tmp.deleteSync(recursive: true);
    }
    await teardownHome(tester, state);
  });

  testWidgets('搬移确认对话框文案与三个出口', (tester) async {
    final fake = enrolledFake();
    final state = await pumpHome(tester, fake);
    state.addSelected([r'C:\videos\a.mp4', r'C:\videos\b.mkv']);
    await state.openDirs();
    state.setMode('move');
    await state.makePreview();
    await tester.pump();
    expect(find.text('搬移 2 个视频'), findsOneWidget);

    // 打开确认页：设计原文案必须完整出现。
    await tester.tap(find.byKey(const Key('submit-button')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('move-confirm-dialog')), findsOneWidget);
    expect(
        find.textContaining('整批在硬盘上校验通过后，会删除 Windows 上这 2 个原文件。删除可能无法从回收站恢复。'),
        findsOneWidget);
    expect(find.byKey(const Key('confirm-back')), findsOneWidget);
    expect(find.byKey(const Key('confirm-copy')), findsOneWidget);
    expect(find.byKey(const Key('confirm-move')), findsOneWidget);

    // 返回修改：不提交，预览保留。
    await tester.tap(find.byKey(const Key('confirm-back')));
    await tester.pumpAndSettle();
    expect(fake.confirmCalls, 0);
    expect(state.preview, isNotNull);

    // 改为仅复制：重新预览为 copy，不提交。
    await tester.tap(find.byKey(const Key('submit-button')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('confirm-copy')));
    await tester.pumpAndSettle();
    expect(state.mode, 'copy');
    expect(fake.previewCalls, 2);
    expect(fake.confirmCalls, 0);
    expect(find.text('复制 2 个视频'), findsOneWidget);

    // 确认搬移：提交一次，登记批次。
    state.setMode('move');
    await state.makePreview();
    await tester.pump();
    await tester.tap(find.byKey(const Key('submit-button')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('confirm-move')));
    await tester.pumpAndSettle();
    expect(fake.confirmCalls, 1);
    expect(fake.lastConfirmMode, 'move');
    expect(state.tasks.length, 1);
    expect(find.textContaining('已登记，开始传输'), findsOneWidget);
    await teardownHome(tester, state);
  });

  testWidgets('目标不可搬移时禁用搬移模式', (tester) async {
    final fake = enrolledFake(canMove: false);
    final state = await pumpHome(tester, fake);
    expect(find.text('不可搬移'), findsOneWidget);
    expect(find.text('只读'), findsNothing); // writable 仍为 true
    await tester.tap(find.text('搬移'));
    await tester.pump();
    expect(state.mode, 'copy');
    // 未选文件时预览禁用。
    final previewBtn = tester.widget<FilledButton>(find.byKey(const Key('preview-button')));
    expect(previewBtn.onPressed, isNull);
    await teardownHome(tester, state);
  });

  testWidgets('服务变更先确认，取消不触发系统操作', (tester) async {
    final calls = <ServiceAction>[];
    await tester.pumpWidget(MaterialApp(home: ServiceDialog(execute: (action) async {
      calls.add(action);
      return '完成';
    })));
    await tester.tap(find.text('安装并设为开机启动'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('取消'));
    await tester.pumpAndSettle();
    expect(calls, isEmpty);
    await tester.tap(find.text('安装并设为开机启动'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('确认执行'));
    await tester.pumpAndSettle();
    expect(calls.single.args, ['service-install', '-yes', '-auto']);
  });

  testWidgets('切换目标后旧清单不可提交，分页仍在原授权目录', (tester) async {
    final fake = enrolledFake()..paginate = true;
    final state = await pumpHome(tester, fake);
    await state.openDirs();
    await state.loadMoreDirs();
    expect(state.page!.nextCursor, isEmpty);
    expect(state.page!.entries, hasLength(2));
    state.addSelected(['video.mp4']);
    await state.makePreview();
    expect(state.preview, isNotNull);
    await state.openDirs(dirId: 'dir-2');
    expect(state.preview, isNull);
    expect(await state.confirmPreview(), isNull);
    expect(fake.confirmCalls, 0);
    await teardownHome(tester, state);
  });

  testWidgets('未知项可退出核对或单独记为保留，不触发删除重试', (tester) async {
    final fake = enrolledFake()..cleanupUnknown = 1;
    fake.taskList = [TaskInfo.fromJson({
      'batchId': 'batch-0001', 'mode': 'move', 'state': 'done',
      'totalBytes': 2048, 'fileCount': 2,
    })];
    final state = await pumpHome(tester, fake);
    await tester.tap(find.byKey(const Key('cleanup-batch-0001')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('cleanup-retry')), findsNothing);
    for (final exit in [true, false]) {
      await tester.tap(find.byKey(const Key('reconcile-f2')));
      await tester.pumpAndSettle();
      await tester.tap(exit ? find.text('暂不确定') : find.byKey(const Key('record-kept')));
      await tester.pumpAndSettle();
      expect(fake.recorded, exit ? isNull : equals('f2/kept'));
    }
    expect(fake.retryCalls, 0);
    await teardownHome(tester, state);
  });

  testWidgets('清理三计数与清理详情对话框（未完成可重试/保留）', (tester) async {
    final fake = enrolledFake();
    fake.taskList = [
      TaskInfo.fromJson({
        'batchId': 'batch-0001',
        'mode': 'move',
        'created': 1700000000000,
        'fileCount': 2,
        'totalBytes': 2048,
        'state': 'done',
        'error': '',
      }),
    ];
    final state = await pumpHome(tester, fake);
    fake.emit({
      'kind': 'cleanup',
      'batchId': 'batch-0001',
      'state': 'partial',
      'deleted': 1,
      'retained': 1,
      'unknown': 0,
    });
    await tester.pump(const Duration(milliseconds: 600));
    await tester.pump();
    expect(find.byKey(const Key('cleanup-counts-batch-0001')), findsOneWidget);
    expect(find.textContaining('硬盘已收齐 · Windows 已清理 1 保留 1 未知 0'), findsOneWidget);

    await tester.tap(find.byKey(const Key('cleanup-batch-0001')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('cleanup-dialog')), findsOneWidget);
    expect(find.byKey(const Key('cleanup-summary')), findsOneWidget);
    expect(find.text('已清理 1 · 保留 1 · 未知 0'), findsOneWidget);
    expect(find.textContaining('文件被占用'), findsOneWidget);
    expect(find.byKey(const Key('cleanup-keep')), findsOneWidget);
    expect(find.byKey(const Key('cleanup-retry')), findsOneWidget);

    await tester.tap(find.byKey(const Key('cleanup-retry')));
    await tester.pumpAndSettle();
    expect(fake.retryCalls, 1);
    expect(find.byKey(const Key('cleanup-dialog')), findsNothing);
    await teardownHome(tester, state);
  });

  testWidgets('清理已完成的批次不再显示重试与保留', (tester) async {
    final fake = enrolledFake();
    fake.cleanupState = 'done';
    fake.cleanupDeleted = 2;
    fake.cleanupRetained = 0;
    fake.taskList = [
      TaskInfo.fromJson({
        'batchId': 'batch-0001',
        'mode': 'move',
        'created': 1700000000000,
        'fileCount': 2,
        'totalBytes': 2048,
        'state': 'done',
        'error': '',
      }),
    ];
    final state = await pumpHome(tester, fake);
    await tester.tap(find.byKey(const Key('cleanup-batch-0001')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('cleanup-keep')), findsNothing);
    expect(find.byKey(const Key('cleanup-retry')), findsNothing);
    expect(find.text('已清理 2 · 保留 0 · 未知 0'), findsOneWidget);
    await tester.tap(find.text('关闭'));
    await tester.pumpAndSettle();
    await teardownHome(tester, state);
  });

  testWidgets('永久保留后不能重试清理', (tester) async {
    final fake = enrolledFake();
    fake.cleanupState = 'kept';
    fake.cleanupDeleted = 0;
    fake.cleanupRetained = 2;
    fake.taskList = [
      TaskInfo.fromJson({
        'batchId': 'batch-0001',
        'mode': 'move',
        'created': 1700000000000,
        'fileCount': 2,
        'totalBytes': 2048,
        'state': 'done',
        'error': '',
      }),
    ];
    final state = await pumpHome(tester, fake);
    await tester.tap(find.byKey(const Key('cleanup-batch-0001')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('cleanup-keep')), findsNothing);
    expect(find.byKey(const Key('cleanup-retry')), findsNothing);
    expect(find.text('已清理 0 · 保留 2 · 未知 0'), findsOneWidget);
    await tester.tap(find.text('关闭'));
    await tester.pumpAndSettle();
    await teardownHome(tester, state);
  });

  testWidgets('窄窗口用标签页切换', (tester) async {
    final fake = enrolledFake();
    final state = await pumpHome(tester, fake, width: 500);
    expect(find.byType(TabBar), findsOneWidget);
    // Tab 标签与面板标题同名，只匹配 TabBar 内的标签。
    expect(find.descendant(of: find.byType(TabBar), matching: find.text('这台电脑')), findsOneWidget);
    expect(find.descendant(of: find.byType(TabBar), matching: find.text('家里的硬盘')), findsOneWidget);
    expect(find.byType(VerticalDivider), findsNothing);
    await teardownHome(tester, state);
  });

  testWidgets('宽窗口左右分栏', (tester) async {
    final fake = enrolledFake();
    final state = await pumpHome(tester, fake, width: 900);
    expect(find.byType(TabBar), findsNothing);
    expect(find.byType(VerticalDivider), findsOneWidget);
    expect(find.text('这台电脑'), findsOneWidget);
    expect(find.text('家里的硬盘'), findsOneWidget);
    await teardownHome(tester, state);
  });

  testWidgets('协议版本不匹配时拒绝连接并提示', (tester) async {
    final fake = FakeHost();
    fake.version = '99';
    final state = await pumpHome(tester, fake);
    expect(state.connected, false);
    expect(state.connection, 'error');
    expect(find.byKey(const Key('error-banner')), findsOneWidget);
    expect(find.textContaining('宿主协议版本不兼容'), findsOneWidget);
    expect(find.byKey(const Key('connect-button')), findsOneWidget);
    await teardownHome(tester, state);
  });
}
