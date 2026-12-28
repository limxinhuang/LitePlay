import 'dart:convert';
import 'dart:io';
import 'package:liteplay/relay.dart';

Future<void> main() async {
  final input = jsonDecode(await stdin.transform(utf8.decoder).join());
  final auth = {'Authorization': 'Bearer ${input['token']}'};
  final direct = input['direct'] == true;
  final home = Uri.parse(
    direct ? 'http://127.0.0.2:8080/' : 'http://127.0.0.3:8080/',
  );
  final route = RelayRoute(home, input['relay']);
  final http = HttpClient();
  try {
    final list = await route.request(
      'GET',
      home.resolve('folders'),
      auth,
      null,
    );
    if (route.outside == direct || list.statusCode != 200) {
      throw StateError('routing');
    }
    final id = jsonDecode(utf8.decode(list.bodyBytes))['items'][0]['id'];
    final path = home.resolve('stream/$id');
    final head = await route.request('HEAD', path, auth, null);
    if (head.statusCode != 200) throw StateError('HEAD');
    final local = await route.playback(path, auth['Authorization']!);
    if (route.playbackOutside != !direct) throw StateError('stream route');
    final bad = await (await http.getUrl(local.resolve('/unrelated'))).close();
    if (bad.statusCode != 403) throw StateError('proxy path');
    await bad.drain<void>();
    if (direct) {
      for (var i = 0; i < 42; i++) {
        final pos = i.isEven ? 0 : 4 * 1024 * 1024;
        final req = await http.getUrl(local);
        req.headers.set(
          'range',
          i < 2 ? 'bytes=$pos-${pos + 262143}' : 'bytes=$pos-',
        );
        final res = await req.close();
        if (res.statusCode != 206) throw StateError('direct range');
        final bytes = i < 2
            ? await res.expand((b) => b).toList()
            : await res.first;
        if (bytes.isEmpty || (i < 2 && bytes.length != 262144)) {
          throw StateError('short LAN read');
        }
        for (var j = 0; j < bytes.length; j++) {
          if (bytes[j] != (pos + j) % 251) throw StateError('wrong LAN offset');
        }
      }
      await Future<void>.delayed(const Duration(milliseconds: 250));
      if (route.outside ||
          route.stats?.hits != 40 ||
          route.stats?.cancels != 0 ||
          route.failure != null) {
        throw StateError('LAN read-ahead or connection reuse failed');
      }
      route.closePlayback();
      if (route.stats != null || route.playbackOutside != null) {
        throw StateError('LAN cache not cleared');
      }
      return;
    }
    for (final start in [2, 0, 5]) {
      final req = await http.getUrl(local);
      req.headers.set('Range', 'bytes=$start-${start + 3}');
      final res = await req.close();
      final body = await res.transform(utf8.decoder).join();
      if (res.statusCode != 206 ||
          body != '0123456789'.substring(start, start + 4)) {
        throw StateError('range');
      }
    }
    if (route.mbps <= 0 || route.failure != null) {
      throw StateError('no buffered stream');
    }
    stdout.writeln('Dart TLS, network fallback and loopback stream OK');
  } finally {
    route.close();
    http.close(force: true);
  }
}
