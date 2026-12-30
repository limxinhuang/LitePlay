/// 管理器状态：连接、绑定、目录浏览、文件选择、预览确认、任务与事件。
/// 网络与哈希都在宿主侧；界面只发小型控制消息并轮询事件，不阻塞 UI。
library;

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';

import 'host_api.dart';

class BatchProgress {
  String file = '';
  int done = 0;
  int total = 0;
  String state = '';
  String message = '';
  int deleted = 0;
  int retained = 0;
  int unknown = 0;
}

class AppState extends ChangeNotifier {
  AppState(this._clientFactory);

  /// 注入客户端工厂：生产连管道，测试用内存实现。
  final Future<MoveHostClient> Function() _clientFactory;

  MoveHostClient? _client;
  Timer? _poll;

  String connection = 'disconnected'; // disconnected/connecting/connected/error
  String error = '';
  HelloInfo? hello;
  BindingInfo? binding;
  Capabilities? caps;
  DirPage? page;
  String mode = 'copy';
  List<String> selected = [];
  PreviewInfo? preview;
  List<TaskInfo> tasks = [];
  final Map<String, BatchProgress> progress = {};
  int _since = 0;
  bool busy = false;
  bool checkingFiles = false;

  bool get connected => connection == 'connected';
  bool get enrolled => binding?.enrolled == true && binding?.needsReview != true;
  Map<String,dynamic> pairing = {};
  bool checkingPair = false;
  bool get pairAvailable => _client is PairingClient;
  Future<void> pair(String action) => _guard(() async {
    final client = _client as PairingClient;
    pairing = await client.pair(action, confirm:action == 'confirm' ? binding!.fingerprint : '');
    if (action == 'confirm' || action == 'cancel') {
      await refreshStatus();
    }
  });

  Future<void> _pairStatus() async {
    final client = _client;
    if(client is! PairingClient || checkingPair || busy || binding != null)return;
    checkingPair=true;
    try {
      final next = await (client as PairingClient).pair('status');
      if(client!=_client||busy||binding!=null)return;
      if(next['state']!=pairing['state'] || next['code']!=pairing['code']) {
        pairing=next;
        if(next['state']=='approved'||next['state']=='failed')await refreshStatus();
        notifyListeners();
      }
    } catch (_) {
      if(client==_client) { pairing={'state':'failed'}; notifyListeners(); }
    } finally {checkingPair=false;}
  }
  bool get canMove => caps?.canMove ?? false;

  Future<void> connect() async {
    connection = 'connecting';
    error = '';
    notifyListeners();
    try {
      _client = await _clientFactory();
      hello = await _client!.hello();
      if (hello!.hostVersion != hostProtocolVersion) {
        throw HostException('VERSION', '宿主协议版本不兼容，请升级管理器或宿主');
      }
      connection = 'connected';
      await refreshStatus();
      if(binding==null && !hello!.bound)await _pairStatus();
      await refreshTasks();
      _since = hello!.nextSeq;
      _poll?.cancel();
      _poll = Timer.periodic(const Duration(milliseconds: 500), (_) => _pollEvents());
    } catch (e) {
      connection = 'error';
      error = e.toString();
    }
    notifyListeners();
  }

  void disconnect() {
    _poll?.cancel();
    _poll = null;
    _client?.close();
    _client = null;
    pairing={};
    connection = 'disconnected';
    hello = null;
    binding = null;
    caps = null;
    page = null;
    preview = null;
    tasks = [];
    progress.clear();
    notifyListeners();
  }

  Future<void> _guard(Future<void> Function() fn, {bool previewing = false}) async {
    if (_client == null || busy) return;
    busy = true;
    checkingFiles = previewing;
    error = '';
    notifyListeners();
    try {
      await fn();
    } catch (e) {
      error = e.toString();
    } finally {
      busy = false;
      checkingFiles = false;
      notifyListeners();
    }
  }

  Future<void> refreshStatus() async {
    if (_client == null) return;
    try {
      final (b, c) = await _client!.status();
      binding = b;
      caps = c;
      if (enrolled && page == null) {
        try {page = await _client!.dirs();}catch(e){error=e.toString();}
      }
    } catch (e) {
      // 未导入绑定时 status 报错是正常状态。
      binding = null;
      caps = null;
      if (e is HostException && e.code == 'ENGINE_ERROR' && hello?.bound!=true) {
        error = '';
      } else {
        error = e.toString();
      }
    }
    notifyListeners();
  }

  Future<void> importBindingFile(String path) => _guard(() async {
        final raw = await File(path).readAsBytes();
        binding = await _client!.importBinding(base64Encode(raw));
        await refreshStatus();
      });

  Future<void> enroll(String alias) => _guard(() async {
        binding = await _client!.enroll(alias);
        await refreshStatus();
      });

  Future<void> openDirs({String dirId = ''}) => _guard(() async {
        preview = null;
        page = await _client!.dirs(dirId: dirId);
      });

  Future<void> refreshDirs() => openDirs(dirId: page?.dirId ?? '');

  Future<void> loadMoreDirs() => _guard(() async {
        final old = page;
        if (old == null || old.nextCursor.isEmpty) return;
        final next = await _client!.dirs(dirId: old.dirId, cursor: old.nextCursor);
        if (page != old || next.dirId != old.dirId || next.nextCursor == old.nextCursor) {
          throw HostException('DIR_CHANGED', '目录已变化，请刷新后重试');
        }
        page = DirPage.append(old, next);
      });

  void setMode(String m) {
    mode = m;
    preview = null;
    notifyListeners();
  }

  void addSelected(List<String> paths) {
    for (final p in paths) {
      if (!selected.contains(p)) selected.add(p);
    }
    preview = null;
    notifyListeners();
  }

  void removeSelected(String path) {
    selected.remove(path);
    preview = null;
    notifyListeners();
  }

  Future<void> makePreview() => _guard(() async {
        if (selected.isEmpty || page == null) {
          throw HostException('BAD_REQUEST', '请先选择文件与目标目录');
        }
        preview = null;
        final paths = List<String>.of(selected);
        final target = page!.dirId;
        final chosen = mode;
        final draft = await _client!.preview(paths, target, chosen);
        if (page?.dirId != target || !listEquals(paths, selected) ||
            draft.dirId != target || draft.mode != chosen || mode != chosen) {
          throw HostException('STALE', '选择已变化，请重新检查文件');
        }
        preview = draft;
      }, previewing: true);

  Future<TaskInfo?> confirmPreview() async {
    TaskInfo? task;
    await _guard(() async {
      if (preview == null || preview!.dirId != page?.dirId || preview!.mode != mode ||
            (mode == 'move' && (!canMove || !preview!.canMove))) {
          preview = null;
          throw HostException('BAD_REQUEST', '请核对目标目录并重新检查文件');
        }
      task = await _client!.confirm(preview!);
      preview = null;
      selected = [];
      await refreshTasks();
    });
    return task;
  }

  Future<void> refreshTasks() async {
    if (_client == null) return;
    try {
      tasks = await _client!.tasks();
    } catch (e) {
      error = e.toString();
    }
    notifyListeners();
  }

  Future<void> pauseTask(TaskInfo t) => _guard(() async {
        final st = await _client!.task(t.batchId);
        await _client!.pause(t.batchId, st.revision);
        await refreshTasks();
      });

  Future<void> resumeTask(TaskInfo t) => _guard(() async {
        await _client!.resume(t.batchId);
        await refreshTasks();
      });

  Future<void> cancelTask(TaskInfo t) => _guard(() async {
        final st = await _client!.task(t.batchId);
        await _client!.cancel(t.batchId, st.revision);
        await refreshTasks();
      });

  Future<CleanupReport?> cleanupStatus(String batchId) async {
    try {
      return await _client?.cleanupStatus(batchId);
    } catch (e) {
      error = e.toString();
      notifyListeners();
      return null;
    }
  }

  Future<void> cleanupRetry(String batchId) => _guard(() async {
        await _client!.cleanupRetry(batchId);
        await refreshTasks();
      });

  Future<void> cleanupCancel(String batchId) => _guard(() async {
        await _client!.cleanupCancel(batchId);
        await refreshTasks();
      });

  Future<CleanupReport?> cleanupKeep(String batchId) async {
    CleanupReport? rep;
    await _guard(() async {
      rep = await _client!.cleanupKeep(batchId);
      await refreshTasks();
    });
    return rep;
  }

  Future<CleanupReport?> cleanupConfirm(String batchId, String fileId, String result) async {
    CleanupReport? rep;
    await _guard(() async {
      final updated = await _client!.cleanupConfirm(batchId, fileId, result);
      rep = updated;
      progress.putIfAbsent(batchId, () => BatchProgress())
        ..deleted = updated.deleted
        ..retained = updated.retained
        ..unknown = updated.unknown
        ..state = updated.state;
    });
    return rep;
  }

  Future<void> forget() => _guard(() async {
        await _client!.forget();
        pairing={};
        selected = [];
        mode = "copy";
        binding = null;
        caps = null;
        page = null;
        preview = null;
      });

  Future<void> _pollEvents() async {
    if (pairing['state']=='waiting'||pairing['state']=='connecting') {
      unawaited(_pairStatus());
    }
    if (_client == null || busy) return;
    try {
      final (evs, next) = await _client!.events(_since);
      _since = next;
      var changed = false;
      for (final ev in evs) {
        if (ev.kind == 'gap') {
          await refreshTasks();
          changed = true;
          continue;
        }
        if (ev.batchId.isEmpty) continue;
        final p = progress.putIfAbsent(ev.batchId, () => BatchProgress());
        switch (ev.kind) {
          case 'progress':
            p.file = ev.file;
            p.done = ev.done;
            p.total = ev.total;
            changed = true;
          case 'state':
            p.state = ev.state;
            p.message = ev.message;
            changed = true;
            if (ev.state == 'done' || ev.state == 'failed' || ev.state == 'cancelled') {
              await refreshTasks();
            }
          case 'cleanup':
            p.deleted = ev.deleted;
            p.retained = ev.retained;
            p.unknown = ev.unknown;
            p.state = ev.state;
            changed = true;
        }
      }
      if (changed) notifyListeners();
    } catch (_) {
      // 轮询失败静默重试；连接断开由后续操作暴露。
    }
  }

  @override
  void dispose() {
    _poll?.cancel();
    _client?.close();
    super.dispose();
  }
}

/// 与 Windows 文件属性一致，按 1024 进位，单位从字节开始。
String humanBytes(int n) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB', 'EB'];
  if (n < 1024) return '$n B';
  var v = n.toDouble();
  var exp = 0;
  while (v >= 1024 && exp < units.length - 1) {
    v /= 1024;
    exp++;
  }
  return '${v.toStringAsFixed(1)} ${units[exp]}';
}

/// 批次短编号（界面显示前 8 位；完整编号在任务详情）。
String shortId(String id) => id.length > 8 ? '${id.substring(0, 8)}…' : id;
