// Real loopback sockets and synthetic bytes only. No credentials, files or WAN.
import 'dart:async';
import 'dart:io';
import 'dart:math';
import 'dart:typed_data';
import 'package:liteplay/remote_buffer.dart';

void check(bool ok, String message) {
  if (!ok) throw StateError(message);
}

const size = 12 * 1024 * 1024 + 53;
const tag = '"fixture"';
Uint8List payload(int pos, int n) {
  final bytes = Uint8List(n);
  for (var i = 0; i < n; i++) {
    bytes[i] = ((pos + i) * 13 + 7) % 251;
  }
  return bytes;
}

Future<void> scenario(
  String name,
  Future<void> Function(
    RemoteBuffer buffer,
    List<int> starts,
    Set<int> ports,
    Future<Uint8List> Function(String?, int, int, {int code, bool head}) get,
    Completer<void> started,
  )
  run,
) async {
  final origin = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
  final proxy = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
  final ports = <int>{}, starts = <int>[];
  final started = Completer<void>();
  final browser = HttpClient()..connectionTimeout = const Duration(seconds: 3);
  final buffer = RemoteBuffer(
    target: Uri.parse('http://127.0.0.1:${origin.port}/test'),
    authorization: 'synthetic',
    size: size,
    type: 'video/mp4',
    session: 'abcdefghijklmnopqrstuv',
    tag: tag,
    client: () => HttpClient()..maxConnectionsPerHost = 1,
    stall: Duration(milliseconds: name == 'stall' ? 350 : 2500),
  );
  origin.listen((r) async {
    final out = r.response;
    final requested = r.headers.value('range')!.substring(6).split('-');
    final pos = int.parse(requested[0]), end = int.parse(requested[1]) + 1;
    starts.add(pos);
    final number = starts.length;
    final newConnection = ports.add(r.connectionInfo!.remotePort);
    if (!started.isCompleted) started.complete();
    check(
      r.headers.value('if-match') == tag &&
          r.headers.value('authorization') == 'synthetic',
      'identity',
    );
    check(
      r.headers.value('x-liteplay-read') == 'abcdefghijklmnopqrstuv.$number',
      'order',
    );
    check(end - pos <= 2 * 1024 * 1024 && end <= size, 'range limit');
    try {
      if (name == 'stride') {
        await Future<void>.delayed(
          Duration(milliseconds: newConnection ? 150 : 30),
        );
      }
      if (name == 'denied' ||
          name == 'busy' ||
          name == 'unavailable' ||
          (name == 'recover' && number == 1)) {
        out.statusCode = name == 'denied'
            ? 401
            : name == 'busy'
            ? 429
            : 503;
        out.contentLength = 0;
        return;
      }
      if ((name == 'seek' || name == 'stall' || name == 'close') &&
          number == 1) {
        await Future<void>.delayed(const Duration(milliseconds: 650));
      }
      if (name == 'cached-seek' && pos == 8388608) {
        await Future<void>.delayed(const Duration(milliseconds: 300));
      }
      if (name == 'parallel' || name == 'tracks' || name == 'reopen') {
        await Future<void>.delayed(const Duration(milliseconds: 70));
      }
      out.statusCode = 206;
      out.headers.set('content-range', 'bytes $pos-${end - 1}/$size');
      out.headers.set('etag', name == 'changed' ? '"other"' : tag);
      out.contentLength = end - pos;
      if ((name == 'partial' || name == 'midstall') && number == 1) {
        final socket = await out.detachSocket();
        socket.add(payload(pos, 16384));
        await socket.flush();
        if (name == 'midstall') {
          await Future<void>.delayed(const Duration(seconds: 3));
        }
        socket.destroy();
        return;
      }
      for (var i = pos; i < end; i += 32768) {
        out.add(payload(i, min(32768, end - i)));
        if (name == 'grace' && number == 1 && i == pos) {
          await out.flush();
          await Future<void>.delayed(const Duration(milliseconds: 1400));
        } else if (name == 'stride') {
          await out.flush();
          await Future<void>.delayed(const Duration(milliseconds: 20));
        } else if (name == 'slow') {
          await out.flush();
          await Future<void>.delayed(const Duration(milliseconds: 50));
        }
      }
    } on IOException {
      // Expected when a seek cancels a pending range.
    } finally {
      try {
        await out.close();
      } catch (_) {}
    }
  });
  proxy.listen((r) async {
    try {
      await buffer.serve(r);
    } on IOException {
      // The old consumer disconnects when seeking.
    } finally {
      try {
        await r.response.close();
      } catch (_) {}
    }
  });
  Future<Uint8List> get(
    String? range,
    int first,
    int n, {
    int code = 206,
    bool head = false,
  }) async {
    final req = await browser.openUrl(
      head ? 'HEAD' : 'GET',
      Uri.parse('http://127.0.0.1:${proxy.port}/local'),
    );
    if (range != null) req.headers.set('range', range);
    final response = await req.close();
    check(
      response.statusCode == code,
      '$name status ${response.statusCode} wanted $code',
    );
    if (code == 206) {
      check(
        response.headers.value('content-range') ==
            'bytes $first-${first + n - 1}/$size',
        'content range',
      );
    }
    if (code < 400) check(response.contentLength == n, 'length header');
    if (name == 'reopen' && range!.endsWith('-')) {
      // Open-ended HTTP range; the demuxer consumes just the first
      // bytes, closes the socket, then returns to a different offset.
      final part = await response.first;
      check(part.isNotEmpty, 'empty reopened range');
      for (var i = 0; i < part.length; i++) {
        check(part[i] == ((i + first) * 13 + 7) % 251, 'reopened bytes');
      }
      return Uint8List.fromList(part);
    }
    final data = BytesBuilder(copy: false);
    await for (final part in response) {
      data.add(part);
    }
    final body = data.takeBytes();
    check(body.length == (head ? 0 : n), '$name length ${body.length}');
    for (var i = 0; i < body.length; i++) {
      if (body[i] != ((i + first) * 13 + 7) % 251) {
        throw StateError('wrong offset');
      }
    }
    return body;
  }

  try {
    await run(
      buffer,
      starts,
      ports,
      get,
      started,
    ).timeout(const Duration(seconds: 15));
    stdout.writeln(
      'PASS $name, upstream requests ${starts.length}, connections ${ports.length}',
    );
  } finally {
    buffer.close();
    browser.close(force: true);
    await proxy.close(force: true);
    await origin.close(force: true);
  }
}

Future<void> main() async {
  await scenario('reopen', (b, s, p, get, _) async {
    for (final pos in [0, 6 * 1024 * 1024]) {
      await get('bytes=$pos-${pos + 262143}', pos, 262144);
    }
    for (var i = 0; i < 80; i++) {
      final pos = i.isEven ? 0 : 6 * 1024 * 1024;
      await get('bytes=$pos-', pos, size - pos);
      await Future<void>.delayed(const Duration(milliseconds: 6));
    }
    await Future<void>.delayed(const Duration(milliseconds: 200));
    stdout.writeln(
      'alternating cached ranges ${b.stats}, connections ${p.length}',
    );
    check(
      b.stats.cancels == 0 && p.length == 1 && s.length <= 6,
      'cached probes must not fight for the transport',
    );
    check(b.cachedBytes <= 8 * 1024 * 1024, 'bounded reopen memory');
  });
  await scenario('tracks', (b, s, p, get, _) async {
    await Future.wait([
      get('bytes=0-1048575', 0, 1048576),
      get('bytes=6291456-7340031', 6291456, 1048576),
    ]);
    check(b.stats.cancels == 0 && p.length == 1, 'independent readers');
  });
  await scenario('stride', (b, s, p, get, _) async {
    // Leave the old transfer in flight. After a far seek, the demuxer
    // samples a series of small ranges ahead of the current download.
    await get('bytes=0-1023', 0, 1024);
    b.noteSeek();
    final timer = Stopwatch()..start();
    for (var i = 0; i < 16; i++) {
      final pos = 4 * 1024 * 1024 + i * 192 * 1024;
      await get('bytes=$pos-${pos + 4095}', pos, 4096);
    }
    stdout.writeln(
      'post-seek probes ${timer.elapsedMilliseconds} ms, ${s.length} requests, ${p.length} connections including startup',
    );
    check(p.length <= 2, 'repeated reconnects after seek');
    // Return to a long contiguous read after probing. The first part is
    // already cached and the next segment should grow immediately.
    final pos = 4 * 1024 * 1024 + 15 * 192 * 1024;
    final before = s.length;
    await get('bytes=$pos-${pos + 1048575}', pos, 1048576);
    check(s.length <= before + 1 && p.length <= 2, 'post-seek streaming');
    check(
      b.stats.cancels == 1 && b.stats.hits >= 1 && b.stats.requests == s.length,
      'post-seek counters',
    );
    check(b.cachedBytes <= 8 * 1024 * 1024, 'bounded post-seek memory');
  });
  await scenario('cache', (b, s, p, get, _) async {
    await get(null, 0, size, code: 200, head: true);
    await get('bytes=1-2,4-9', 0, 0, code: 416);
    await get('bytes=99999999-', 0, 0, code: 416);
    check(s.isEmpty, 'local validation');
    await get('bytes=0-63', 0, 64);
    await get('bytes=100-199', 100, 100);
    await get('bytes=0-1048575', 0, 1048576);
    await get('bytes=800000-900000', 800000, 100001);
    check(s.length == 2 && p.length == 1, 'connection reuse');
    await get('bytes=-33', size - 33, 33);
    await get('bytes=${size - 20}-', size - 20, 20);
    check(s.length == 3, 'tail cache');
  });
  await scenario('grace', (b, s, p, get, _) async {
    await get('bytes=0-1023', 0, 1024);
    await get('bytes=196608-197631', 196608, 1024);
    check(
      s.length == 1 && b.stats.cancels == 0,
      'a slow nearby read must not break the transport',
    );
  });
  await scenario('cached-seek', (b, s, p, get, _) async {
    await get('bytes=0-524287', 0, 524288);
    final old = get('bytes=8388608-', 8388608, size - 8388608).then<void>(
      (_) => throw StateError('stale stream reclaimed a cached seek'),
      onError: (Object _) {},
    );
    while (!s.contains(8388608)) {
      await Future<void>.delayed(const Duration(milliseconds: 5));
    }
    b.noteSeek();
    await get('bytes=0-524287', 0, 524288);
    await old;
    check(s.last == 8388608 && b.stats.hits == 1, 'cached seek priority');
  });
  await scenario('full', (b, s, p, get, _) async {
    await get(null, 0, size, code: 200);
    check(
      b.cachedBytes <= 8 * 1024 * 1024 && s.length == 7 && p.length == 1,
      'bounded full playback',
    );
  });
  await scenario('parallel', (b, s, p, get, _) async {
    await Future.wait([
      get('bytes=0-8191', 0, 8192),
      get('bytes=100-4999', 100, 4900),
    ]);
    check(s.length == 1, 'overlapping reads');
  });
  for (final kind in ['partial', 'midstall']) {
    await scenario(kind, (b, s, p, get, _) async {
      await get('bytes=0-199999', 0, 200000);
      check(s.length == 2 && s.last == 16384, 'resume at missing byte');
    });
  }
  for (final name in ['stall', 'recover']) {
    await scenario(name, (b, s, p, get, _) async {
      await get('bytes=32-4095', 32, 4064);
      check(s.length == 2 && s.last == 32 && b.retry == 0, 'recovery');
    });
  }
  await scenario('slow', (b, s, p, get, _) async {
    await get('bytes=0-10', 0, 11);
    check(b.mbps > 0, 'speed');
    await get('bytes=0-262143', 0, 262144);
    check(s.length == 1, 'slow read ahead');
  });
  await scenario('seek', (b, s, p, get, started) async {
    final old = get('bytes=0-', 0, size).then<void>(
      (_) => throw StateError('obsolete request completed'),
      onError: (Object _) {},
    );
    await started.future;
    b.noteSeek();
    await get('bytes=-1024', size - 1024, 1024);
    await old;
    await Future<void>.delayed(const Duration(milliseconds: 700));
    check(s.length == 2 && b.failure == null, 'cancel stale seek');
  });
  for (final item in {
    'denied': 401,
    'busy': 429,
    'changed': 502,
    'unavailable': 502,
  }.entries) {
    await scenario(item.key, (b, s, p, get, _) async {
      await get('bytes=0-99', 0, 0, code: item.value);
      check(
        s.length == (item.key == 'unavailable' ? 4 : 1) &&
            b.failure == item.value,
        'bounded retry',
      );
    });
  }
  await scenario('close', (b, s, p, get, started) async {
    final old = get('bytes=0-', 0, size).then<void>(
      (_) => throw StateError('obsolete request completed'),
      onError: (Object _) {},
    );
    await started.future;
    b.close();
    await old;
    check(s.length == 1 && b.cachedBytes == 0, 'cleanup');
  });
}
