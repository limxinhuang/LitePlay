/// 本机宿主协议（契约 2.3）。与 server/internal/movehost 的 JSON 协议一致。
/// 凭据与绑定秘密只经鉴权管道传输，不进日志、命令行或界面文本。
library;

/// 协议版本：与宿主不一致时禁止提交。
const hostProtocolVersion = '1';

class HostException implements Exception {
  HostException(this.code, this.message, {this.engineCode});
  final String code;
  final String message;
  final String? engineCode;
  @override
  String toString() => message;
}

class HelloInfo {
  HelloInfo.fromJson(Map<String, dynamic> j)
      : hostVersion = j['hostVersion'] as String? ?? '',
        mode = j['mode'] as String? ?? 'user',
        engineBuild = j['engineBuild'] as String? ?? '',
        bound = j['bound'] as bool? ?? false,
        enrolled = j['enrolled'] as bool? ?? false,
        alias = j['alias'] as String? ?? '',
        fingerprint = j['fingerprint'] as String? ?? '',
        runningJobs = j['runningJobs'] as int? ?? 0,
        queueLength = j['queueLength'] as int? ?? 0,
        nextSeq = j['nextSeq'] as int? ?? 0,
        serviceIdent = j['serviceIdent'] as String? ?? '';
  final String hostVersion;
  final String mode;
  final String engineBuild;
  final bool bound;
  final bool enrolled;
  final String alias;
  final String fingerprint;
  final int runningJobs;
  final int queueLength;
  final int nextSeq;
  final String serviceIdent;
}

abstract interface class PairingClient {
  Future<Map<String,dynamic>> pair(String action, {String confirm = ''});
}

class BindingInfo {
  final bool needsReview;
  BindingInfo.fromJson(Map<String, dynamic> j)
      : alias = (j['binding'] as Map<String, dynamic>?)?['alias'] as String? ?? '',
        fingerprint =
            (j['binding'] as Map<String, dynamic>?)?['fingerprint'] as String? ?? '',
        relayHost =
            (j['binding'] as Map<String, dynamic>?)?['relayHost'] as String? ?? '',
        expires = (j['binding'] as Map<String, dynamic>?)?['expires'] as int? ?? 0,
        needsReview = j['needsReview'] == true,
        enrolled = j['enrolled'] as bool? ?? false,
        deviceAlias = j['deviceAlias'] as String? ?? '';
  final String alias;
  final String fingerprint;
  final String relayHost;
  final int expires;
  final bool enrolled;
  final String deviceAlias;
}

class Capabilities {
  Capabilities.fromJson(Map<String, dynamic> j)
      : volumeAlias = j['volumeAlias'] as String? ?? '',
        volumeId = j['volumeId'] as String? ?? '',
        mountEpoch = j['mountEpoch'] as String? ?? '',
        rootDirId = j['rootDirId'] as String? ?? '',
        freeBytes = j['freeBytes'] as int? ?? 0,
        writable = j['writable'] as bool? ?? false,
        canCopy = j['canCopy'] as bool? ?? false,
        canMove = j['canMove'] as bool? ?? false,
        maxMbps = j['maxMbps'] as int? ?? 0;
  final String volumeAlias;
  final String volumeId;
  final String mountEpoch;
  final String rootDirId;
  final int freeBytes;
  final bool writable;
  final bool canCopy;
  final bool canMove;
  final int maxMbps;
}

class DirEntry {
  DirEntry.fromJson(Map<String, dynamic> j)
      : dirId = j['dirId'] as String? ?? '',
        name = j['name'] as String? ?? '';
  final String dirId;
  final String name;
}

class DirPage {
  DirPage.append(DirPage previous, DirPage next)
      : dirId = previous.dirId,
        parentId = previous.parentId,
        breadcrumb = previous.breadcrumb,
        entries = [...previous.entries, ...next.entries],
        nextCursor = next.nextCursor;

  DirPage.fromJson(Map<String, dynamic> j)
      : dirId = j['dirId'] as String? ?? '',
        parentId = j['parentId'] as String? ?? '',
        breadcrumb = ((j['breadcrumb'] as List?) ?? [])
            .map((e) => DirEntry.fromJson(e as Map<String, dynamic>))
            .toList(),
        entries = ((j['entries'] as List?) ?? [])
            .map((e) => DirEntry.fromJson(e as Map<String, dynamic>))
            .toList(),
        nextCursor = j['nextCursor'] as String? ?? '';
  final String dirId;
  final String parentId;
  final List<DirEntry> breadcrumb;
  final List<DirEntry> entries;
  final String nextCursor;
}

class PreviewFile {
  PreviewFile.fromJson(Map<String, dynamic> j)
      : name = j['name'] as String? ?? '',
        size = j['size'] as int? ?? 0;
  final String name;
  final int size;
}

class PreviewInfo {
  PreviewInfo.fromJson(Map<String, dynamic> j)
      : previewId = j['previewId'] as String? ?? '',
        digest = j['digest'] as String? ?? '',
        mode = j['mode'] as String? ?? 'copy',
        dirId = j['dirId'] as String? ?? '',
        confirm = j['confirm'] as String? ?? '',
        files = ((j['files'] as List?) ?? [])
            .map((e) => PreviewFile.fromJson(e as Map<String, dynamic>))
            .toList(),
        totalBytes = j['totalBytes'] as int? ?? 0,
        expires = j['expires'] as int? ?? 0,
        canMove = j['canMove'] as bool? ?? false,
        warnings = ((j['warnings'] as List?) ?? []).cast<String>();
  final String previewId;
  final String digest;
  final String mode;
  final String dirId;
  final String confirm;
  final List<PreviewFile> files;
  final int totalBytes;
  final int expires;
  final bool canMove;
  final List<String> warnings;
}

class TaskInfo {
  TaskInfo.fromJson(Map<String, dynamic> j)
      : batchId = j['batchId'] as String? ?? '',
        mode = j['mode'] as String? ?? 'copy',
        created = j['created'] as int? ?? 0,
        fileCount = j['fileCount'] as int? ?? 0,
        totalBytes = j['totalBytes'] as int? ?? 0,
        state = j['state'] as String? ?? 'idle',
        error = j['error'] as String? ?? '';
  final String batchId;
  final String mode;
  final int created;
  final int fileCount;
  final int totalBytes;
  final String state;
  final String error;
}

class FileStatus {
  FileStatus.fromJson(Map<String, dynamic> j)
      : fileId = j['fileId'] as String? ?? '',
        name = j['name'] as String? ?? '',
        size = j['size'] as int? ?? 0,
        durableOffset = j['durableOffset'] as int? ?? 0,
        state = j['state'] as String? ?? '';
  final String fileId;
  final String name;
  final int size;
  final int durableOffset;
  final String state;
}

class BatchStatus {
  BatchStatus.fromJson(Map<String, dynamic> j)
      : batchId = j['batchId'] as String? ?? '',
        state = j['state'] as String? ?? '',
        revision = j['revision'] as int? ?? 0,
        mode = j['mode'] as String? ?? 'copy',
        published = j['published'] as int? ?? 0,
        files = ((j['files'] as List?) ?? [])
            .map((e) => FileStatus.fromJson(e as Map<String, dynamic>))
            .toList(),
        error = j['error'] as String? ?? '';
  final String batchId;
  final String state;
  final int revision;
  final String mode;
  final int published;
  final List<FileStatus> files;
  final String error;
}

class CleanupReport {
  CleanupReport.fromJson(Map<String, dynamic> j)
      : batchId = j['batchId'] as String? ?? '',
        state = j['state'] as String? ?? '',
        deleted = j['deleted'] as int? ?? 0,
        retained = j['retained'] as int? ?? 0,
        unknown = j['unknown'] as int? ?? 0,
        items = ((j['items'] as List?) ?? [])
            .map((e) => CleanupItem.fromJson(e as Map<String, dynamic>))
            .toList();
  final String batchId;
  final String state;
  final int deleted;
  final int retained;
  final int unknown;
  final List<CleanupItem> items;
}

class CleanupItem {
  CleanupItem.fromJson(Map<String, dynamic> j)
      : fileId = j['fileId'] as String? ?? '',
        name = j['name'] as String? ?? '',
        result = j['result'] as String? ?? '',
        detail = j['detail'] as String? ?? '';
  final String fileId;
  final String name;
  final String result;
  final String detail;
}

class HostEvent {
  HostEvent.fromJson(Map<String, dynamic> j)
      : seq = j['seq'] as int? ?? 0,
        kind = j['kind'] as String? ?? '',
        batchId = j['batchId'] as String? ?? '',
        file = j['file'] as String? ?? '',
        done = j['done'] as int? ?? 0,
        total = j['total'] as int? ?? 0,
        state = j['state'] as String? ?? '',
        message = j['message'] as String? ?? '',
        deleted = j['deleted'] as int? ?? 0,
        retained = j['retained'] as int? ?? 0,
        unknown = j['unknown'] as int? ?? 0;
  final int seq;
  final String kind;
  final String batchId;
  final String file;
  final int done;
  final int total;
  final String state;
  final String message;
  final int deleted;
  final int retained;
  final int unknown;
}

/// 抽象宿主客户端：widget 测试用内存实现，生产用命名管道实现。
abstract class MoveHostClient {
  Future<HelloInfo> hello();
  Future<BindingInfo> importBinding(String base64Raw);
  Future<BindingInfo> enroll(String alias);
  Future<(BindingInfo, Capabilities?)> status();
  Future<DirPage> dirs({String dirId = '', String cursor = ''});
  Future<PreviewInfo> preview(List<String> paths, String dirId, String mode);
  Future<TaskInfo> confirm(PreviewInfo pv);
  Future<List<TaskInfo>> tasks();
  Future<BatchStatus> task(String batchId);
  Future<void> pause(String batchId, int revision);
  Future<TaskInfo> resume(String batchId);
  Future<void> cancel(String batchId, int revision);
  Future<CleanupReport> cleanupStatus(String batchId);
  Future<TaskInfo> cleanupRetry(String batchId);
  Future<void> cleanupCancel(String batchId);
  Future<CleanupReport> cleanupKeep(String batchId);
  Future<CleanupReport> cleanupConfirm(String batchId, String fileId, String result);
  Future<(List<HostEvent>, int)> events(int since);
  Future<void> forget();
  void close();
}