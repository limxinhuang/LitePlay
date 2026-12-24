import 'dart:async';
import 'package:flutter/foundation.dart';
import 'api.dart';

typedef SaveProgress =
    Future<Progress> Function(int position, int duration, int revision);
typedef Stamp = ({int position, int duration});

// 同一会话只有一个在途请求。暂停和退出只排队最新位置，不会覆盖其他会话。
class PlaybackSession extends ChangeNotifier {
  PlaybackSession(Progress initial, this._save) : _revision = initial.revision;
  final SaveProgress _save;
  int _revision;
  Stamp? _pending, _saved;
  Future<void>? _writing;
  Progress? conflict;
  bool failed = false;
  bool revoked = false;
  bool _disposed = false;

  Future<void> report(int position, int duration) {
    if (_disposed ||
        revoked ||
        conflict != null ||
        duration <= 0 ||
        position < 0) {
      return Future.value();
    }
    _pending = (position: position.clamp(0, duration), duration: duration);
    return _writing ??= _drain();
  }

  Future<void> _drain() async {
    // 保证即使保存的位置重复，_writing 也先完成赋值。
    await Future<void>.value();
    try {
      while (_pending != null && conflict == null && !_disposed) {
        final next = _pending!;
        _pending = null;
        if (next == _saved && !failed) {
          continue;
        }
        try {
          final record = await _save(next.position, next.duration, _revision);
          _revision = record.revision;
          _saved = next;
          if (failed) {
            failed = false;
            _changed();
          }
        } on Conflict catch (e) {
          failed = false;
          conflict = e.current;
          _pending = null;
          _changed();
        } on Unauthorized {
          failed = true;
          revoked = true;
          _pending = null;
          _changed();
        } on ApiFailure {
          failed = true;
          _changed();
        }
      }
    } finally {
      _writing = null;
    }
  }

  void _changed() {
    if (!_disposed) {
      notifyListeners();
    }
  }

  @override
  void dispose() {
    _disposed = true;
    super.dispose();
  }
}

String clock(int millis) {
  final t = Duration(milliseconds: millis);
  String pad(int x) => x.toString().padLeft(2, '0');
  final h = t.inHours > 0 ? '${t.inHours}:' : '';
  return '$h${pad(t.inMinutes % 60)}:${pad(t.inSeconds % 60)}';
}
