import 'dart:async';
import 'dart:io';
import 'dart:math';
import 'dart:typed_data';

// One playback, one pinned HTTP connection pool. Offsets are absolute and
// ranges are half-open internally. Never persist data or the playback token.
class RemoteBuffer {
  RemoteBuffer({
    required this.target,
    required this.authorization,
    required this.size,
    required this.type,
    required this.client,
    required this.session,
    this.tag,
    this.stall = const Duration(seconds: 8),
  });

  final Uri target;
  final String authorization, type, session;
  final String? tag;
  final int size;
  final Duration stall;
  final HttpClient Function() client;
  static const _initial = 256 * 1024;
  static const _segment = 2 * 1024 * 1024;
  static const _budget = 8 * 1024 * 1024;
  static const _near = 384 * 1024;
  final _cache = <_Window>[];
  final _localStreams = <Socket>{};
  final _clock = Stopwatch()..start();
  final _rates = <int, int>{};
  HttpClient? _transport;
  _Window? _flight;
  bool _closed = false;
  int _serial = 0, _reader = 0, _superseded = 0;
  int _seekUntil = -1, _interleaved = 0;
  int _hits = 0, _cancels = 0, _retries = 0;
  RemoteStats get stats => (
    requests: _serial,
    cancels: _cancels,
    hits: _hits,
    reads: _reader,
    retries: _retries,
  );
  int retry = 0;
  int? failure;
  int get cachedBytes => _cache.fold(0, (n, w) => n + w.data.length);

  // The demuxer also jumps between offsets while playing normally.
  // Only a UI seek may preempt an in-flight range, and only once. If mpv
  // seeks within its own cache, leave the existing stream alone.
  void noteSeek() {
    if (!_closed) _seekUntil = _clock.elapsedMilliseconds + 1500;
  }

  // Five half-second buckets, with no cached/loopback bytes counted.
  double get mbps {
    final now = _clock.elapsedMilliseconds;
    final b = now ~/ 500;
    _rates.removeWhere((key, _) => key < b - 4);
    return _rates.values.fold<int>(0, (a, v) => a + v) *
        8 /
        (max(500, now - max(0, b - 4) * 500) * 1000);
  }

  void close() {
    if (_closed) return;
    _closed = true;
    _cancel();
    for (final socket in _localStreams) {
      socket.destroy();
    }
    _localStreams.clear();
    _cache.clear();
    _rates.clear();
    _clock.stop();
  }

  void _cancel() {
    final old = _flight;
    _flight = null;
    retry = 0;
    _transport?.close(force: true);
    _transport = null;
    old?.wake();
  }

  (int, int)? _range(String? value) {
    if (value == null) return (0, size);
    final match = RegExp(r'^bytes=(\d*)-(\d*)$').firstMatch(value);
    if (match == null) return null;
    final first = int.tryParse(match[1]!);
    final last = int.tryParse(match[2]!);
    if (match[1]!.isEmpty) {
      if (last == null || last == 0) return null;
      return (max(0, size - last), size);
    }
    if (first == null || first >= size) return null;
    if (match[2]!.isEmpty) return (first, size);
    if (last == null || last < first) return null;
    return (first, min(size - 1, last) + 1);
  }

  Future<void> serve(HttpRequest request) async {
    final out = request.response;
    final raw = request.headers.value('range');
    final range = _range(raw);
    out.headers.set('accept-ranges', 'bytes');
    out.headers.set('cache-control', 'no-store');
    if (range == null) {
      out.statusCode = 416;
      out.headers.set('content-range', 'bytes */$size');
      out.contentLength = 0;
      return;
    }
    final (start, end) = range;
    if (raw != null) {
      out.statusCode = 206;
      out.headers.set('content-range', 'bytes $start-${end - 1}/$size');
    }
    out.headers.set('content-type', type);
    out.contentLength = end - start;
    if (request.method == 'HEAD') return;
    final id = ++_reader;
    if (_clock.elapsedMilliseconds <= _seekUntil) {
      _seekUntil = -1;
      _superseded = id - 1;
      final active = _flight;
      if (active != null &&
          active.next < active.end &&
          (start < active.start || start >= active.end) &&
          !_cache.any((w) => start >= w.start && start < w.next)) {
        _cancels++;
        _cancel();
      }
    }
    var disconnected = false;
    Socket? local;
    void disconnect() => disconnected = true;
    final streaming = end - start > _initial;
    if (!streaming) {
      unawaited(
        out.done.then<void>(
          (_) => disconnect(),
          onError: (Object _) => disconnect(),
        ),
      );
    }
    var pos = start;
    var sent = false;
    var missed = false;
    try {
      while (!_closed && !disconnected && pos < end) {
        if (id <= _superseded) return;
        if (failure != null) {
          if (!sent) {
            out.statusCode = failure!;
            out.headers.removeAll('content-range');
            out.contentLength = 0;
          }
          return;
        }
        final hit = _cache.lastIndexWhere(
          (w) => pos >= w.start && pos < w.next,
        );
        if (hit >= 0) {
          if (!sent && !missed) _hits++;
          final w = _cache.removeAt(hit);
          _cache.add(w);
          // HttpServer pauses its request parser while writing a response.
          // Observe EOF directly on long loopback streams so an abandoned
          // open-ended probe cannot keep pulling data from the relay.
          if (streaming && local == null) {
            out.persistentConnection = false;
            local = await out.detachSocket();
            if (_closed || id <= _superseded) return;
            _localStreams.add(local);
            local.done.ignore();
            local.listen(
              (_) => disconnect(),
              onDone: disconnect,
              onError: (Object _) => disconnect(),
              cancelOnError: true,
            );
          }
          final probe = !sent && !missed && streaming;
          final until = min(min(pos + 65536, end), w.next);
          final IOSink sink = local ?? out;
          sink.add(
            Uint8List.sublistView(w.data, pos - w.start, until - w.start),
          );
          sent = true;
          pos = until;
          await sink.flush();
          if (probe) {
            await Future<void>.delayed(const Duration(milliseconds: 5));
          }
          continue;
        }
        missed = true;
        final active = _flight;
        if (active != null) {
          // Keep a single upstream download. Never truncate a valid local
          // response just because another track is reading elsewhere.
          if (pos < active.start || pos > active.end + _near) {
            _interleaved = 4;
          }
          await active.changed.future;
          continue;
        }
        var gap = _near + 1;
        for (final w in _cache) {
          if (w.next == w.end && pos >= w.end) gap = min(gap, pos - w.end);
        }
        // Repeated short probes across gaps should not pull megabytes of
        // skipped data. Resume full-size segments on contiguous reads.
        final sparse =
            gap >= 64 * 1024 && gap <= _near && end - pos <= 64 * 1024;
        final length = sparse
            ? max(end - pos, 32 * 1024)
            : gap <= _near && _interleaved == 0
            ? _segment
            : _initial;
        if (_interleaved > 0) _interleaved--;
        var limit = min(size, pos + length);
        for (final w in _cache) {
          if (w.start > pos && w.next > w.start) limit = min(limit, w.start);
        }
        final w = _Window(pos, limit);
        _cache.removeWhere((item) => item.next == item.start);
        while (cachedBytes + w.data.length > _budget) {
          _cache.removeAt(0);
        }
        _cache.add(w);
        _flight = w;
        unawaited(_download(w));
        await w.changed.future;
      }
    } finally {
      if (local != null) {
        _localStreams.remove(local);
        try {
          await local.close();
        } finally {
          local.destroy();
        }
      }
    }
  }

  Future<void> _download(_Window w) async {
    for (var attempt = 0; _flight == w; attempt++) {
      try {
        final http = _transport ??= client();
        final first = w.next;
        final req = await http.getUrl(target).timeout(stall);
        if (_flight != w) {
          req.abort();
          return;
        }
        req.followRedirects = false;
        req.headers.set('authorization', authorization);
        req.headers.set('range', 'bytes=$first-${w.end - 1}');
        req.headers.set('x-liteplay-read', '$session.${++_serial}');
        if (tag != null) req.headers.set('if-match', tag!);
        final res = await req.close().timeout(stall);
        if (_flight != w) return;
        if ([408, 500, 502, 503, 504].contains(res.statusCode)) {
          throw const HttpException('temporary response');
        }
        if (res.statusCode != 206 ||
            res.headers.value('content-range') !=
                'bytes $first-${w.end - 1}/$size' ||
            res.contentLength != w.end - first ||
            (tag != null && res.headers.value('etag') != tag)) {
          _fail(res.statusCode >= 400 ? res.statusCode : 502);
          return;
        }
        await for (final bytes in res.timeout(stall)) {
          if (_flight != w) return;
          if (bytes.length > w.end - w.next) {
            _fail(502);
            return;
          }
          w.data.setAll(w.next - w.start, bytes);
          w.next += bytes.length;
          final bucket = _clock.elapsedMilliseconds ~/ 500;
          _rates.removeWhere((key, _) => key < bucket - 4);
          _rates[bucket] = (_rates[bucket] ?? 0) + bytes.length;
          retry = 0;
          w.wake();
        }
        if (_flight != w) return;
        if (w.next < w.end) throw const HttpException('short range');
        _flight = null;
        w.wake();
        return;
      } catch (e) {
        if (_flight != w) return;
        _transport?.close(force: true);
        _transport = null;
        if (w.next == w.end) {
          _flight = null;
          w.wake();
          return;
        }
        if (attempt >= 3 ||
            e is TlsException ||
            !(e is SocketException ||
                e is HttpException ||
                e is TimeoutException)) {
          _fail(502);
          return;
        }
        retry = attempt + 1;
        _retries++;
        await Future<void>.delayed(Duration(milliseconds: 250 << attempt));
      }
    }
  }

  void _fail(int code) {
    failure = code;
    _cancel();
    _cache.clear();
  }
}

typedef RemoteStats = ({
  int requests,
  int cancels,
  int hits,
  int reads,
  int retries,
});

class _Window {
  _Window(this.start, this.end) : next = start, data = Uint8List(end - start);
  final int start, end;
  final Uint8List data;
  int next;
  Completer<void> changed = Completer<void>();
  void wake() {
    final old = changed;
    changed = Completer<void>();
    old.complete();
  }
}
