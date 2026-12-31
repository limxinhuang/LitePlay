import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:http/http.dart' as http;
import 'relay.dart';
import 'remote_buffer.dart';

typedef Json = Map<String, dynamic>;

class Entry {
  final String id;
  final String name;
  final bool folder;
  final int size;
  const Entry(this.id, this.name, {this.folder = false, this.size = 0});
  factory Entry.fromJson(Json data) => Entry(
    data['id'],
    data['name'],
    folder: data['kind'] == 'folder',
    size: data['size_bytes'] ?? 0,
  );
}

class Progress {
  final int position, duration, revision;
  final bool completed;
  const Progress(
    this.position,
    this.duration,
    this.revision, {
    this.completed = false,
  });
  factory Progress.fromJson(Json data) => Progress(
    data['position_ms'],
    data['duration_ms'],
    data['revision'],
    completed: data['completed'] ?? false,
  );
  int resumeAt({required bool rewind}) =>
      completed ? 0 : (position - (rewind ? 3000 : 0)).clamp(0, duration);
}

typedef Recent = ({Entry entry, Progress progress});

class ApiFailure implements Exception {
  final String message;
  const ApiFailure(this.message);
}

class MediaOffline extends ApiFailure {
  const MediaOffline() : super('媒体盘未连接，请检查硬盘后重试。');
}

class Conflict implements Exception {
  final Progress current;
  const Conflict(this.current);
}

class Unauthorized extends ApiFailure {
  const Unauthorized() : super('设备未配对或授权已撤销，请重新配对。');
}

Uri lanServer(String input) {
  final ip = input.trim();
  final octets = ip.split('.');
  if (octets.length == 4 &&
      octets.every(
        (s) =>
            RegExp(r'^(0|[1-9][0-9]{0,2})$').hasMatch(s) && int.parse(s) <= 255,
      )) {
    final a = int.parse(octets[0]), b = int.parse(octets[1]);
    if (a == 10 || (a == 172 && b >= 16 && b <= 31) || (a == 192 && b == 168)) {
      return Uri(scheme: 'http', host: ip, port: 8080, path: '/');
    }
  }
  throw const ApiFailure('请输入家庭局域网 IPv4 地址，例如 192.168.1.8。');
}

class LibraryApi {
  LibraryApi({http.Client? client})
    : _http = client ?? http.Client(),
      _base = Uri.parse('http://127.0.0.1:8080/');
  LibraryApi.lan(
    String address, {
    String? token,
    http.Client? client,
    Json? profile,
  }) : _base = lanServer(address),
       _token = token,
       _http = client ?? http.Client() {
    if (profile != null) _route = RelayRoute(_base, profile);
  }
  RelayRoute? _route;
  bool get outside => _route?.outside ?? false;
  bool? get playbackOutside => _route?.playbackOutside;
  double get downloadMbps => _route?.mbps ?? 0;
  RemoteStats? get remoteStats => _route?.stats;
  int get playbackRetry => _route?.retry ?? 0;
  int? get playbackFailure => _route?.failure;
  bool get configured => _route != null;
  Json get saved => {
    'ip': _base.host,
    'token': _token,
    if (configured) 'relay': _route!.profile,
  };
  Future<void> syncRoute() async {
    final data = await _call(_base.resolve('remote-info'), setup: true);
    final info = data['relay'];
    if (info is! Json) throw const ApiFailure('请先在树莓派管理页开启远程播放。');
    final next = RelayRoute(_base, info);
    _route?.close();
    _route = next;
  }

  String? _variant;
  String? _video;
  int _height = 0;
  bool usingCopy = false;
  bool canTrash = false;
  bool get hasCopy => _variant != null;
  String get copyLabel => _height > 0 ? '${_height}p 流畅' : '流畅';

  Future<Uri> playback(String id, {String quality = 'auto'}) async {
    var uri = stream(id);
    usingCopy = false;
    if (id == _video &&
        hasCopy &&
        (quality == 'copy' || (quality == 'auto' && outside))) {
      final copy = uri.replace(queryParameters: {'variant': _variant!});
      try {
        await _call(copy, head: true);
        if (quality == 'copy' || outside) {
          uri = copy;
          usingCopy = true;
        }
      } on ApiFailure {
        // The cache can be cleaned between the two HEAD requests.
        _variant = null;
        await _call(uri, head: true);
      }
    }
    if (_route == null) return uri;
    return _route!.playback(uri, headers['Authorization']!);
  }

  void endPlayback() => _route?.closePlayback();
  void noteSeek() => _route?.noteSeek();
  final http.Client _http;
  final Uri _base;
  String? _token;
  bool get remote => _base.host != '127.0.0.1';
  Map<String, String> get headers =>
      _token == null ? {} : {'Authorization': 'Bearer $_token'};
  Future<String> pair(String name, String code) async {
    if (!remote ||
        !RegExp(r'^[0-9]{6}$').hasMatch(code) ||
        name.trim().isEmpty) {
      throw const ApiFailure('请填写设备名称和六位配对码。');
    }
    final data = await _call(
      _base.resolve('pair'),
      pairing: true,
      body: {'name': name.trim(), 'code': code},
    );
    final token = data['token'];
    if (token is! String || !RegExp(r'^[a-zA-Z0-9_-]{43}$').hasMatch(token)) {
      throw const ApiFailure('配对凭据无效，请检查服务端。');
    }
    _token = token;
    if (data['relay'] is Json) {
      _route = RelayRoute(_base, data['relay'] as Json);
    }
    return token;
  }

  Uri stream(String id) => _base.replace(pathSegments: ['stream', id]);

  Future<Json> _call(
    Uri url, {
    Json? body,
    bool head = false,
    bool pairing = false,
    bool setup = false,
  }) async {
    try {
      final request = http.Request(
        pairing
            ? 'POST'
            : head
            ? 'HEAD'
            : body == null
            ? 'GET'
            : 'PUT',
        url,
      )..followRedirects = false;
      if (!pairing) {
        request.headers.addAll(headers);
      }
      if (body != null) {
        request.headers['Content-Type'] = 'application/json';
        request.body = jsonEncode(body);
      }
      final response = _route != null && !setup && !pairing
          ? await _route!.request(
              request.method,
              url,
              headers,
              body == null ? null : request.body,
            )
          : await _http
                .send(request)
                .then(http.Response.fromStream)
                .timeout(const Duration(seconds: 4));
      switch (response.statusCode) {
        case 200:
        case 201:
          if (url.path == '/folders') {
            canTrash = response.headers['x-liteplay-trash'] == '7';
          }
          if (head && !url.hasQuery) {
            final token = response.headers['x-liteplay-variant'] ?? '';
            _variant = RegExp(r'^[a-f0-9]{32}$').hasMatch(token) ? token : null;
            _height =
                int.tryParse(response.headers['x-liteplay-height'] ?? '') ?? 0;
            _video = url.pathSegments.last;
          }
          return head
              ? <String, dynamic>{}
              : jsonDecode(utf8.decode(response.bodyBytes)) as Json;
        case 409:
          throw Conflict(
            Progress.fromJson(
              jsonDecode(utf8.decode(response.bodyBytes))['current'],
            ),
          );
        case 401:
          if (pairing) {
            throw const ApiFailure('配对码错误、已使用或已过期。');
          }
          throw const Unauthorized();
        case 429:
          if (!pairing) throw const ApiFailure('远程播放有人在用，或本月流量已达到上限。');
          throw const ApiFailure('尝试次数过多，请在服务端输入 pair 生成新码。');
        case 404:
          throw const ApiFailure('文件或目录已变化，请返回并刷新。');
        case 403:
          if (url.path.startsWith('/trash/')) {
            throw const ApiFailure('请在管理中心的「设备」页允许这台设备删除视频。');
          }
          throw const ApiFailure('没有访问权限，请检查目录权限。');
        case 423:
          throw const ApiFailure('未移入回收站。请刷新列表，检查共享范围和硬盘写入权限。');
        case 503:
          throw const MediaOffline();
        default:
          throw const ApiFailure('服务暂时不可用，请稍后重试。');
      }
    } on TimeoutException {
      throw const ApiFailure('连接超时，请检查网络和服务端。');
    } on http.ClientException {
      throw ApiFailure(
        remote ? '无法连接，请检查 Wi-Fi、地址和服务端。' : '无法连接本机服务，请先启动 LitePlay 服务端。',
      );
    } on HandshakeException {
      throw const ApiFailure('远程身份验证失败，请回家后同步远程设置。');
    } on SocketException {
      throw const ApiFailure('服务已断开。');
    } on FormatException {
      throw const ApiFailure('服务返回的数据格式不正确。');
    }
  }

  Future<List<Entry>> folders([String? id]) async {
    final uri = _base
        .resolve('folders')
        .replace(queryParameters: id == null ? null : {'id': id});
    final data = await _call(uri);
    return (data['items'] as List).map((e) => Entry.fromJson(e)).toList();
  }

  Future<void> trash(Entry entry) async {
    if (!canTrash ||
        entry.folder ||
        !RegExp(r'^[0-9a-f]{32}$').hasMatch(entry.id)) {
      throw const ApiFailure('只能删除已授权的视频。');
    }
    await _call(
      _base.replace(pathSegments: ['trash', entry.id]),
      body: {'video': entry.id},
    );
  }

  Future<List<Recent>> recent() async {
    final data = await _call(_base.resolve('continue'));
    return (data['items'] as List)
        .map((e) => (entry: Entry.fromJson(e), progress: Progress.fromJson(e)))
        .toList();
  }

  Future<Progress> prepare(String id) async {
    await _call(stream(id), head: true);
    return Progress.fromJson(
      await _call(_base.replace(pathSegments: ['progress', id])),
    );
  }

  Future<Progress> save(
    String id,
    int position,
    int duration,
    int revision,
  ) async {
    return Progress.fromJson(
      await _call(
        _base.replace(pathSegments: ['progress', id]),
        body: {
          'position_ms': position,
          'duration_ms': duration,
          'expected_revision': revision,
        },
      ),
    );
  }

  void close() {
    _route?.close();
    _http.close();
  }
}
