import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';
import 'package:http/http.dart' as http;
import 'package:http/io_client.dart';
import 'remote_buffer.dart';

// Both endpoints must present the Pi certificate learned on the trusted LAN.
class RelayRoute {
  final Uri local, away;
  final SecurityContext _trust = SecurityContext(withTrustedRoots: false);
  late final HttpClient _transport;
  late final IOClient _api;
  final Map<String, dynamic> profile;
  bool outside = false;
  // A progress request can change the API route while the current video
  // stays on its original endpoint. Report the route of that stream.
  bool? get playbackOutside =>
      _target == null ? null : _target!.host == away.host;
  RemoteBuffer? _buffer;
  double get mbps => _buffer?.mbps ?? 0;
  RemoteStats? get stats => _buffer?.stats;
  void noteSeek() => _buffer?.noteSeek();
  int get retry => _buffer?.retry ?? 0;
  int? get failure => _buffer?.failure;
  ({Uri uri, int size, String type, String? tag})? _head;
  int _generation = 0;
  final _lastFallback = Stopwatch();
  HttpServer? _proxy;
  String _path = '';
  Uri? _target;
  String _authorization = '';
  static int _remotePort(Map<String, dynamic> profile) {
    final port = profile['Port'] ?? 7099;
    if (port is! int || !const {7099, 18083, 18093}.contains(port)) {
      throw const FormatException('不支持的中转端口');
    }
    return port;
  }

  RelayRoute(Uri home, this.profile)
    : local = home.replace(scheme: 'https', port: 7099),
      away = Uri(
        scheme: 'https',
        host: profile['IP'] as String,
        port: _remotePort(profile),
      ) {
    if (InternetAddress.tryParse(away.host)?.type != InternetAddressType.IPv4) {
      throw const FormatException();
    }
    final der = base64Decode(profile['Certificate'] as String);
    final pem =
        '-----BEGIN CERTIFICATE-----\n${base64Encode(der)}\n-----END CERTIFICATE-----\n';
    _trust.setTrustedCertificatesBytes(ascii.encode(pem));
    _transport = HttpClient(context: _trust)
      ..connectionTimeout = const Duration(seconds: 6)
      ..idleTimeout = const Duration(seconds: 50)
      ..autoUncompress = false;
    _api = IOClient(_transport);
  }

  Uri _url(Uri uri) => uri.replace(
    scheme: 'https',
    host: outside ? away.host : local.host,
    port: outside ? away.port : local.port,
  );

  Future<http.Response> request(
    String method,
    Uri url,
    Map<String, String> headers,
    String? body,
  ) async {
    Future<http.Response> send() async {
      final endpoint = _url(url);
      final req = http.Request(method, endpoint)..followRedirects = false;
      req.headers.addAll(headers);
      if (body != null) {
        req.headers['Content-Type'] = 'application/json';
        req.body = body;
      }
      final result = await _api
          .send(req)
          .then(http.Response.fromStream)
          .timeout(const Duration(seconds: 12));
      if (method == 'HEAD' && result.statusCode == 200) {
        final size = int.tryParse(result.headers['content-length'] ?? '') ?? 0;
        if (size > 0) {
          _head = (
            uri: endpoint,
            size: size,
            type: result.headers['content-type'] ?? 'application/octet-stream',
            tag: result.headers['etag'],
          );
        }
      }
      return result;
    }

    if (method == 'PUT') return send();
    if (url.path == '/folders' && _lastFallback.elapsed.inSeconds >= 60) {
      outside = false;
    }
    final attemptedOutside = outside;
    try {
      return await send().timeout(
        Duration(milliseconds: attemptedOutside ? 12000 : 2200),
      );
    } on Exception {
      if (attemptedOutside) {
        // A transient cellular drop should not switch a remote movie to LAN.
        await Future<void>.delayed(const Duration(milliseconds: 300));
        try {
          return await send();
        } on Exception {
          outside = false;
        }
      } else {
        outside = true;
        _lastFallback
          ..reset()
          ..start();
      }
      return send();
    }
  }

  // The native engine has a separate TLS store. It receives only a random
  // loopback URL for the current video and never receives a bearer token.
  Future<Uri> playback(Uri uri, String authorization) async {
    closePlayback();
    final generation = _generation;
    final target = _url(uri);
    if (_head?.uri != target) {
      await request('HEAD', uri, {'Authorization': authorization}, null);
    }
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    if (generation != _generation) {
      await server.close(force: true);
      throw const HttpException('playback closed');
    }
    _proxy = server;
    final random = Random.secure();
    _path =
        '/${base64Url.encode(List<int>.generate(32, (_) => random.nextInt(256)))}';
    _target = _url(uri);
    _authorization = authorization;
    final meta = _head;
    _head = null;
    // Both TLS endpoints serve the same immutable byte ranges. Buffering
    // a LAN stream must not change its target or involve the relay.
    if (meta != null && meta.uri == _target) {
      _buffer = RemoteBuffer(
        target: _target!,
        authorization: authorization,
        size: meta.size,
        type: meta.type,
        tag: meta.tag,
        session: _path.substring(1, 23),
        client: () => HttpClient(context: _trust)
          ..connectionTimeout = const Duration(seconds: 6)
          ..idleTimeout = const Duration(seconds: 50)
          ..maxConnectionsPerHost = 1
          ..autoUncompress = false,
      );
    }
    server.listen((r) => _forward(r, server), onError: (_) {});
    return Uri(
      scheme: 'http',
      host: '127.0.0.1',
      port: server.port,
      path: _path,
    );
  }

  Future<void> _forward(HttpRequest r, HttpServer owner) async {
    final response = r.response;
    try {
      if (owner != _proxy ||
          r.uri.path != _path ||
          r.uri.hasQuery ||
          (r.method != 'GET' && r.method != 'HEAD') ||
          r.headers.value('origin') != null ||
          r.headers.value('host') != '127.0.0.1:${owner.port}') {
        response.statusCode = 403;
        return;
      }
      final buffer = _buffer;
      if (buffer != null) {
        await buffer.serve(r);
        return;
      }
      final target = _target!;
      final auth = _authorization;
      final req = await _transport.openUrl(r.method, target);
      req.followRedirects = false;
      req.headers.set('authorization', auth);
      final range = r.headers.value('range');
      if (range != null) req.headers.set('range', range);
      final remote = await req.close().timeout(const Duration(seconds: 15));
      response.statusCode = remote.statusCode;
      for (final name in [
        'content-type',
        'content-length',
        'accept-ranges',
        'content-range',
      ]) {
        final value = remote.headers.value(name);
        if (value != null) response.headers.set(name, value);
      }
      response.headers.set('cache-control', 'no-store');
      await response.addStream(remote.timeout(const Duration(seconds: 40)));
    } catch (_) {
      try {
        response.statusCode = 502;
      } catch (_) {}
    } finally {
      try {
        await response.close();
      } catch (_) {}
    }
  }

  void closePlayback() {
    _generation++;
    _buffer?.close();
    _buffer = null;
    _proxy?.close(force: true);
    _proxy = null;
    _authorization = '';
    _target = null;
  }

  void close() {
    closePlayback();
    _api.close();
  }
}
