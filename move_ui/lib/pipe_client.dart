/// Windows 命名管道客户端：连接本机搬移宿主（契约 2.3）。
/// 管道名由数据目录派生；发现信息读 host.json（公开信息，不含秘密）。
/// 阻塞 I/O 放在 Isolate.run，不阻塞界面线程。凭据不进日志与命令行。
library;

import 'dart:async';
import 'dart:convert';
import 'dart:ffi';
import 'dart:io';
import 'dart:isolate';
import 'dart:typed_data';

import 'package:ffi/ffi.dart';

import 'host_api.dart';

final _k32 = DynamicLibrary.open('kernel32.dll');

final _createFileW = _k32.lookupFunction<
    IntPtr Function(Pointer<Utf16>, Uint32, Uint32, Pointer<Void>, Uint32, Uint32, IntPtr),
    int Function(Pointer<Utf16>, int, int, Pointer<Void>, int, int, int)>('CreateFileW');
final _readFile = _k32.lookupFunction<
    Int32 Function(IntPtr, Pointer<Uint8>, Uint32, Pointer<Uint32>, Pointer<Void>),
    int Function(int, Pointer<Uint8>, int, Pointer<Uint32>, Pointer<Void>)>('ReadFile');
final _writeFile = _k32.lookupFunction<
    Int32 Function(IntPtr, Pointer<Uint8>, Uint32, Pointer<Uint32>, Pointer<Void>),
    int Function(int, Pointer<Uint8>, int, Pointer<Uint32>, Pointer<Void>)>('WriteFile');
final _closeHandle = _k32.lookupFunction<Int32 Function(IntPtr), int Function(int)>('CloseHandle');
final _getLastError = _k32.lookupFunction<Uint32 Function(), int Function()>('GetLastError', isLeaf: true);

const _genericRead = 0x80000000;
const _genericWrite = 0x40000000;
const _openExisting = 3;
const _maxFrame = 1 << 20;
const _invalidHandle = -1;

/// 默认数据目录：当前用户模式 LocalAppData，服务模式 ProgramData。
List<String> defaultDataDirs() {
  final dirs = <String>[];
  final local = Platform.environment['LOCALAPPDATA'];
  if (local != null && local.isNotEmpty) {
    dirs.add('$local\\LitePlay\\move');
  }
  final programData = Platform.environment['ProgramData'];
  if (programData != null && programData.isNotEmpty) {
    dirs.add('$programData\\LitePlay\\move');
  }
  return dirs;
}

/// 从 host.json 发现管道名。找不到返回 null。
String? discoverPipe(List<String> dataDirs) {
  for (final dir in dataDirs) {
    final f = File('$dir\\host.json');
    if (!f.existsSync()) continue;
    try {
      final j = jsonDecode(f.readAsStringSync()) as Map<String, dynamic>;
      final pipe = j['pipe'] as String?;
      if (pipe != null && pipe.startsWith(r'\\.\pipe\')) return pipe;
    } catch (_) {
      continue;
    }
  }
  return null;
}

/// 一次管道往返（阻塞，在 Isolate 内执行）。句柄为进程级整数。
Uint8List _roundTrip(int handle, Uint8List frame) {
  final out = calloc<Uint8>(frame.length);
  final written = calloc<Uint32>();
  try {
    out.asTypedList(frame.length).setAll(0, frame);
    if (_writeFile(handle, out, frame.length, written, nullptr) == 0) {
      throw HostException('PIPE', '发送失败（错误 ${_getLastError()}），请确认宿主在运行');
    }
  } finally {
    calloc.free(out);
    calloc.free(written);
  }
  final buf = calloc<Uint8>(_maxFrame + 4);
  final got = calloc<Uint32>();
  try {
    if (_readFile(handle, buf, _maxFrame + 4, got, nullptr) == 0) {
      throw HostException('PIPE', '接收失败（错误 ${_getLastError()}），连接可能已断开');
    }
    final n = got.value;
    if (n < 4) throw HostException('PIPE', '应答过短');
    final len = ByteData.sublistView(buf.asTypedList(n), 0, 4).getUint32(0);
    if (len == 0 || len > _maxFrame || len + 4 != n) {
      throw HostException('PIPE', '应答长度不合法');
    }
    return Uint8List.fromList(buf.asTypedList(n).sublist(4));
  } finally {
    calloc.free(buf);
    calloc.free(got);
  }
}

Uint8List _frame(Map<String, dynamic> req) {
  final body = utf8.encode(jsonEncode(req));
  if (body.length > _maxFrame) throw HostException('BAD_REQUEST', '请求超出大小限制');
  final out = Uint8List(4 + body.length);
  ByteData.sublistView(out).setUint32(0, body.length);
  out.setAll(4, body);
  return out;
}

// Isolate.run 的闭包不能经上下文链捕获 this（含 Future 等不可发送对象）。
// 用静态方法只捕获句柄与帧这两个可发送值。
Future<Uint8List> _roundTripAsync(int handle, Uint8List frame) =>
    Isolate.run(() => _roundTrip(handle, frame));

Future<void> _closeAsync(int handle) => Isolate.run(() => _closeHandle(handle));

class PipeMoveHostClient implements MoveHostClient, PairingClient {
  @override
  Future<Map<String,dynamic>> pair(String action, {String confirm = ''}) async {
    final result = await _request('pair-$action', {if (confirm.isNotEmpty) 'confirm':confirm});
    return result['pair'] as Map<String,dynamic>? ?? {};
  }
  PipeMoveHostClient._(this._handle, this.pipeName);
  final int _handle;
  final String pipeName;
  Future<void> _lock = Future.value();
  int _reqSeq = 0;
  bool _closed = false;

  /// 连接宿主。dataDirs 为空用默认目录；pipeName 可显式指定（测试）。
  static Future<PipeMoveHostClient> connect({List<String>? dataDirs, String? pipeName}) async {
    final names = pipeName != null
        ? [pipeName]
        : (dataDirs ?? defaultDataDirs())
            .map((dir) => discoverPipe([dir]))
            .whereType<String>()
            .toSet();
    for (final name in names) {
      if (!RegExp(r'^\\\\\.\\pipe\\liteplay-move-[0-9a-f]{8}$').hasMatch(name)) continue;
      final (handle, error) = await Isolate.run(() {
        final p = name.toNativeUtf16();
        try {
          // 先解析 FFI 函数。首次加载符号会覆盖线程的 Win32 错误码。
          final lastError = _getLastError;
          lastError();
          final h = _createFileW(p, _genericRead | _genericWrite, 0, nullptr, _openExisting, 0, 0);
          return (h, lastError());
        } finally {
          calloc.free(p);
        }
      });
      if (handle != _invalidHandle && handle != 0) {
        return PipeMoveHostClient._(handle, name);
      }
      // 普通后台退出后可能留下旧 host.json。只在管道不存在时尝试服务模式。
      if (error != 2 && error != 3) {
        throw HostException('CONNECT', '管道忙或拒绝访问（系统错误 $error），请确认运行模式和当前账户。');
      }
    }
    throw HostException('CONNECT', '没有找到正在运行的后台。请打开 Start-Move.cmd 或启动已安装的服务。');
  }

  Future<Map<String, dynamic>> _request(String op, [Map<String, dynamic> fields = const {}]) {
    final req = <String, dynamic>{
      'protocol': hostProtocolVersion,
      'requestId': 'ui-${DateTime.now().microsecondsSinceEpoch}-${_reqSeq++}',
      'op': op,
      ...fields,
    };
    final frame = _frame(req);
    final handle = _handle;
    // 串行化请求；阻塞 I/O 在 Isolate 内，不阻塞界面。
    final task = _lock.then((_) async {
      if (_closed) throw HostException('PIPE', '连接已关闭');
      final raw = await _roundTripAsync(handle, frame);
      final resp = jsonDecode(utf8.decode(raw)) as Map<String, dynamic>;
      final code = resp['code'] as String? ?? '';
      if (code != 'OK') {
        throw HostException(code, resp['message'] as String? ?? '操作被拒绝',
            engineCode: resp['engineCode'] as String?);
      }
      return resp;
    });
    _lock = task.then((_) {}, onError: (_) {});
    return task;
  }

  @override
  Future<HelloInfo> hello() async => HelloInfo.fromJson((await _request('hello'))['hello'] as Map<String, dynamic>);

  @override
  Future<BindingInfo> importBinding(String base64Raw) async =>
      BindingInfo.fromJson((await _request('import', {'binding': base64Raw}))['binding'] as Map<String, dynamic>);

  @override
  Future<BindingInfo> enroll(String alias) async =>
      BindingInfo.fromJson((await _request('enroll', {'alias': alias}))['binding'] as Map<String, dynamic>);

  @override
  Future<(BindingInfo, Capabilities?)> status() async {
    final r = await _request('status');
    final b = BindingInfo.fromJson(r['binding'] as Map<String, dynamic>);
    final c = r['capabilities'] == null ? null : Capabilities.fromJson(r['capabilities'] as Map<String, dynamic>);
    return (b, c);
  }

  @override
  Future<DirPage> dirs({String dirId = '', String cursor = ''}) async =>
      DirPage.fromJson((await _request('dirs', {'dirId': dirId, 'cursor': cursor}))['page'] as Map<String, dynamic>);

  @override
  Future<PreviewInfo> preview(List<String> paths, String dirId, String mode) async =>
      PreviewInfo.fromJson((await _request('preview', {'paths': paths, 'dirId': dirId, 'mode': mode}))['preview']
          as Map<String, dynamic>);

  @override
  Future<TaskInfo> confirm(PreviewInfo pv) async => TaskInfo.fromJson((await _request('confirm', {
        'previewId': pv.previewId,
        'digest': pv.digest,
        'mode': pv.mode,
        'confirm': pv.confirm,
      }))['task'] as Map<String, dynamic>);

  @override
  Future<List<TaskInfo>> tasks() async => ((await _request('tasks'))['tasks'] as List? ?? [])
      .map((e) => TaskInfo.fromJson(e as Map<String, dynamic>))
      .toList();

  @override
  Future<BatchStatus> task(String batchId) async =>
      BatchStatus.fromJson((await _request('task', {'batchId': batchId}))['status'] as Map<String, dynamic>);

  @override
  Future<void> pause(String batchId, int revision) =>
      _request('pause', {'batchId': batchId, 'revision': revision});

  @override
  Future<TaskInfo> resume(String batchId) async =>
      TaskInfo.fromJson((await _request('resume', {'batchId': batchId}))['task'] as Map<String, dynamic>);

  @override
  Future<void> cancel(String batchId, int revision) =>
      _request('cancel', {'batchId': batchId, 'revision': revision});

  @override
  Future<CleanupReport> cleanupStatus(String batchId) async =>
      CleanupReport.fromJson((await _request('cleanup-status', {'batchId': batchId}))['cleanup'] as Map<String, dynamic>);

  @override
  Future<TaskInfo> cleanupRetry(String batchId) async =>
      TaskInfo.fromJson((await _request('cleanup-retry', {'batchId': batchId}))['task'] as Map<String, dynamic>);

  @override
  Future<void> cleanupCancel(String batchId) => _request('cleanup-cancel', {'batchId': batchId});

  @override
  Future<CleanupReport> cleanupKeep(String batchId) async =>
      CleanupReport.fromJson((await _request('cleanup-keep', {'batchId': batchId}))['cleanup'] as Map<String, dynamic>);

  @override
  Future<CleanupReport> cleanupConfirm(String batchId, String fileId, String result) async =>
      CleanupReport.fromJson((await _request(
          'cleanup-confirm', {'batchId': batchId, 'fileId': fileId, 'result': result}))['cleanup'] as Map<String, dynamic>);

  @override
  Future<(List<HostEvent>, int)> events(int since) async {
    final r = await _request('events', {'since': since});
    final evs = ((r['events'] as List?) ?? [])
        .map((e) => HostEvent.fromJson(e as Map<String, dynamic>))
        .toList();
    return (evs, r['nextSeq'] as int? ?? since);
  }

  @override
  Future<void> forget() => _request('forget');

  @override
  void close() {
    if (_closed) return;
    _closed = true;
    final handle = _handle;
    _closeAsync(handle);
  }
}