import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:http/http.dart' as http;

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

class Conflict implements Exception {
  final Progress current;
  const Conflict(this.current);
}

class LibraryApi {
  LibraryApi({http.Client? client}) : _http = client ?? http.Client();
  final http.Client _http;
  static final _base = Uri.parse('http://127.0.0.1:8080/');
  Uri stream(String id) => _base.replace(pathSegments: ['stream', id]);

  Future<Json> _call(Uri url, {Json? body, bool head = false}) async {
    try {
      final request = http.Request(
        head
            ? 'HEAD'
            : body == null
            ? 'GET'
            : 'PUT',
        url,
      )..followRedirects = false;
      if (body != null) {
        request.headers['Content-Type'] = 'application/json';
        request.body = jsonEncode(body);
      }
      final response = await _http
          .send(request)
          .then(http.Response.fromStream)
          .timeout(const Duration(seconds: 4));
      switch (response.statusCode) {
        case 200:
          return head
              ? <String, dynamic>{}
              : jsonDecode(utf8.decode(response.bodyBytes)) as Json;
        case 409:
          throw Conflict(
            Progress.fromJson(
              jsonDecode(utf8.decode(response.bodyBytes))['current'],
            ),
          );
        case 404:
          throw const ApiFailure('文件或目录已变化，请返回并刷新。');
        case 403:
          throw const ApiFailure('没有访问权限，请检查目录权限。');
        case 503:
          throw const ApiFailure('媒体盘未连接，请检查硬盘后重试。');
        default:
          throw const ApiFailure('服务暂时不可用，请稍后重试。');
      }
    } on TimeoutException {
      throw const ApiFailure('连接超时，请检查本机服务。');
    } on http.ClientException {
      throw const ApiFailure('无法连接本机服务，请先启动 LitePlay 服务端。');
    } on SocketException {
      throw const ApiFailure('本机服务已断开。');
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

  void close() => _http.close();
}
