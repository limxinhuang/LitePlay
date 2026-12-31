import 'dart:async';
import 'dart:io';
import 'package:material_ui/material_ui.dart';
import 'package:flutter/services.dart';
import 'api.dart';
import 'session.dart';
import 'watch.dart';
import 'design.dart';

const heading = TextStyle(
  fontSize: 20,
  fontWeight: FontWeight.w700,
  color: textInk,
);
const small = TextStyle(fontSize: 13, color: muted);
const margin = EdgeInsets.symmetric(horizontal: 32);

String sizeLabel(int bytes) {
  if (bytes >= 1 << 30) {
    return '${(bytes / (1 << 30)).toStringAsFixed(2)} GB';
  }
  if (bytes >= 1 << 20) {
    return '${(bytes / (1 << 20)).toStringAsFixed(1)} MB';
  }
  return '${(bytes / 1024).ceil()} KB';
}

enum _Area { toolbar, cards, files, retry }

class LibraryPage extends StatefulWidget {
  const LibraryPage({
    super.key,
    required this.api,
    this.onForget,
    this.onSync,
    this.android = false,
    this.embedded = false,
    this.television = false,
  });
  final bool android, television, embedded;
  final LibraryApi api;
  final VoidCallback? onForget;
  final Future<void> Function()? onSync;
  @override
  State<LibraryPage> createState() => _LibraryState();
}

class _LibraryState extends State<LibraryPage> {
  final path = <Entry>[];
  final scroll = ScrollController();
  final offsets = <double>[];
  List<Entry> items = [];
  List<Recent> recent = [];
  bool rewind = true, busy = true, opening = false;
  String? error;
  int loadNumber = 0;
  Timer? retry;
  final remoteFocus = FocusNode(debugLabel: '媒体库遥控器');
  final cards = ScrollController();
  final settings = GlobalKey<PopupMenuButtonState<int>>();
  late bool remoteMode = widget.television;
  _Area area = _Area.toolbar;
  int tool = 0, card = 0, index = 0;
  static const double sectionHeight = 64, cardHeight = 164, rowHeight = 66;
  static const double cardWidth = 300, gap = 16;

  void selectContent({String? restore, bool resume = false}) {
    card = resume ? recent.indexWhere((r) => r.entry.id == restore) : 0;
    index = items.indexWhere((e) => e.id == restore);
    area = recent.isNotEmpty && index < 0 || (resume && card >= 0)
        ? _Area.cards
        : items.isNotEmpty
        ? _Area.files
        : _Area.toolbar;
    if (index < 0) index = 0;
    if (card < 0) card = 0;
    tool = 0;
  }

  void revealSelection() {
    if (!mounted ||
        !remoteMode ||
        busy ||
        error != null ||
        !scroll.hasClients) {
      return;
    }
    void reveal(ScrollController c, double start, double size) {
      final view = c.position;
      final end = start + size;
      if (start < c.offset || end > c.offset + view.viewportDimension) {
        final target = start < c.offset ? start : end - view.viewportDimension;
        c.jumpTo(target.clamp(0.0, view.maxScrollExtent));
      }
    }

    if (area == _Area.cards) {
      scroll.jumpTo(0);
      if (cards.hasClients) {
        reveal(cards, 32 + card * (cardWidth + gap) - 8, cardWidth + 16);
      }
    } else if (area == _Area.files) {
      final header =
          sectionHeight + (recent.isEmpty ? 0 : sectionHeight + cardHeight);
      reveal(scroll, header + index * rowHeight, rowHeight);
    }
  }

  KeyEventResult remoteKey(FocusNode node, KeyEvent event) {
    final k = event.logicalKey;
    final left = k == LogicalKeyboardKey.arrowLeft;
    final right = k == LogicalKeyboardKey.arrowRight;
    final up = k == LogicalKeyboardKey.arrowUp;
    final down = k == LogicalKeyboardKey.arrowDown;
    final ok =
        k == LogicalKeyboardKey.select ||
        k == LogicalKeyboardKey.enter ||
        k == LogicalKeyboardKey.numpadEnter ||
        k == LogicalKeyboardKey.gameButtonA;
    if (!left && !right && !up && !down && !ok) return KeyEventResult.ignored;
    if (event is KeyUpEvent ||
        busy ||
        opening ||
        (event is KeyRepeatEvent &&
            (ok || (area == _Area.files && (left || right))))) {
      return KeyEventResult.handled;
    }
    if (!remoteMode) {
      setState(() => remoteMode = true);
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted && ModalRoute.isCurrentOf(context) == true) {
          remoteFocus.requestFocus();
        }
      });
    }
    if (ok || (area == _Area.files && right)) {
      switch (area) {
        case _Area.toolbar:
          if (tool == 0) {
            load();
          } else {
            settings.currentState?.showButtonMenu();
          }
        case _Area.retry:
          load();
        case _Area.cards:
          play(recent[card].entry);
        case _Area.files:
          final entry = items[index];
          entry.folder ? enter(entry) : play(entry);
      }
    } else if (left &&
        area != _Area.cards &&
        (area != _Area.toolbar || tool == 0)) {
      back(path.length - 1);
    } else {
      setState(() {
        switch (area) {
          case _Area.toolbar:
            if (left || right) tool = right ? 1 : 0;
            if (down) {
              if (error != null) {
                area = _Area.retry;
              } else if (recent.isNotEmpty) {
                area = _Area.cards;
              } else if (items.isNotEmpty) {
                area = _Area.files;
              }
            }
          case _Area.retry:
            if (up) area = _Area.toolbar;
          case _Area.cards:
            if (left && card > 0) card--;
            if (right && card + 1 < recent.length) card++;
            if (down && items.isNotEmpty) area = _Area.files;
            if (up) area = _Area.toolbar;
          case _Area.files:
            if (down && index + 1 < items.length) index++;
            if (up) {
              if (index > 0) {
                index--;
              } else {
                area = recent.isEmpty ? _Area.toolbar : _Area.cards;
              }
            }
        }
      });
      revealSelection();
      WidgetsBinding.instance.addPostFrameCallback((_) => revealSelection());
    }
    return KeyEventResult.handled;
  }

  Widget highlight(bool selected, Widget child) {
    if (!widget.android) return child;
    final active = remoteMode && selected;
    return Semantics(
      selected: active ? true : null,
      child: DecoratedBox(
        key: active ? const ValueKey('remote-selection') : null,
        position: DecorationPosition.foreground,
        decoration: BoxDecoration(
          borderRadius: BorderRadius.circular(14),
          border: active ? Border.all(color: accentBlue, width: 3) : null,
        ),
        child: child,
      ),
    );
  }

  bool get nativePreferences => Platform.isAndroid || Platform.isMacOS;
  File? get preference {
    final base = Platform.environment['LOCALAPPDATA'];
    return base == null ? null : File('$base/LitePlay/client/rewind');
  }

  @override
  void initState() {
    super.initState();
    if (nativePreferences) {
      platformRewind();
    }
    try {
      rewind = preference?.readAsStringSync() != 'off';
    } on FileSystemException {
      /* 使用默认设置 */
    }
    load();
  }

  Future<void> platformRewind([bool? value]) async {
    try {
      final enabled = await const MethodChannel(
        'liteplay/device',
      ).invokeMethod<bool>('rewind', value);
      if (mounted && enabled != null) {
        setState(() => rewind = enabled);
      }
    } on MissingPluginException {
      // 无原生宿主的组件测试。
    } on PlatformException {
      /* 设置仅在本次运行生效。 */
    }
  }

  @override
  void dispose() {
    retry?.cancel();
    cards.dispose();
    remoteFocus.dispose();
    scroll.dispose();
    super.dispose();
  }

  Future<void> syncRemote() async {
    final accepted = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: const Text('同步远程播放'),
        content: const Text(
          '请仅在可信的家庭 Wi-Fi 下同步树莓派证书。同步后优先连接家里，在外自动使用中转，中转播放会消耗公网流量。',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(c, false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(c, true),
            child: const Text('已连接家庭 Wi-Fi'),
          ),
        ],
      ),
    );
    if (accepted != true || !mounted) return;
    try {
      await widget.onSync!();
      if (!mounted) return;
      ScaffoldMessenger.of(
        context,
      ).showSnackBar(const SnackBar(content: Text('已同步远程设置')));
      await load();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text(e is ApiFailure ? e.message : '同步失败，请检查网络与设备存储。'),
          ),
        );
      }
    }
  }

  Future<void> load({
    double? offset,
    bool automatic = false,
    String? restore,
    bool resume = false,
  }) async {
    retry?.cancel();
    final ticket = ++loadNumber;
    final target = offset ?? (scroll.hasClients ? scroll.offset : 0);
    setState(() {
      busy = true;
      if (!automatic) error = null;
    });
    try {
      final result = await widget.api.folders(path.lastOrNull?.id);
      final resumes = path.isEmpty ? await widget.api.recent() : <Recent>[];
      if (!mounted || ticket != loadNumber) {
        return;
      }
      setState(() {
        items = result;
        recent = resumes;
        selectContent(restore: restore, resume: resume);
        error = null;
        busy = false;
      });
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted && ticket == loadNumber && scroll.hasClients) {
          scroll.jumpTo(target.clamp(0.0, scroll.position.maxScrollExtent));
          if (widget.android && ModalRoute.isCurrentOf(context) == true) {
            remoteFocus.requestFocus();
          }
          revealSelection();
        }
      });
    } catch (e) {
      if (mounted && ticket == loadNumber) {
        setState(() {
          if (!automatic) area = _Area.retry;
          error = e is ApiFailure ? e.message : '无法读取媒体目录。';
          if (e is MediaOffline) {
            error = '媒体盘未连接，接回后将自动刷新。';
            retry = Timer(
              const Duration(seconds: 5),
              () => load(
                offset: target,
                automatic: true,
                restore: restore,
                resume: resume,
              ),
            );
          }
          busy = false;
        });
      }
    }
  }

  void enter(Entry entry) {
    offsets.add(scroll.offset);
    path.add(entry);
    load(offset: 0);
  }

  void back(int depth) {
    if (depth < 0 || depth >= path.length) {
      return;
    }
    final offset = offsets[depth];
    final restore = path[depth].id;
    offsets.length = depth;
    path.length = depth;
    load(offset: offset, restore: restore);
  }

  Future<void> play(Entry entry) async {
    if (opening) {
      return;
    }
    opening = true;
    final message = await Navigator.push<String>(
      context,
      MaterialPageRoute(
        builder: (_) => WatchPage(
          api: widget.api,
          entry: entry,
          rewind: rewind,
          useRemoteKeys: widget.android,
          mobile: widget.android && !remoteMode,
        ),
      ),
    );
    opening = false;
    if (!mounted) {
      return;
    }
    if (message != null) {
      ScaffoldMessenger.of(
        context,
      ).showSnackBar(SnackBar(content: Text(message)));
    }
    load(restore: entry.id, resume: area == _Area.cards);
  }

  void toggleRewind() async {
    setState(() => rewind = !rewind);
    if (nativePreferences) {
      await platformRewind(rewind);
      return;
    }
    try {
      final file = preference;
      if (file == null) {
        return;
      }
      await file.parent.create(recursive: true);
      await file.writeAsString(rewind ? 'on' : 'off');
    } on FileSystemException {
      if (mounted) {
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(const SnackBar(content: Text('设置仅在本次运行中生效')));
      }
    }
  }

  Widget topBar() => Container(
    padding: const EdgeInsets.symmetric(horizontal: 24, vertical: 13),
    decoration: const BoxDecoration(
      color: panel,
      border: Border(bottom: BorderSide(color: Color(0xffe1e8f8))),
    ),
    child: Row(
      children: [
        if (widget.embedded)
          const Expanded(child: Text('媒体库', style: heading))
        else ...[
          const PlayMark(),
          const SizedBox(width: 9),
          const Expanded(
            child: FittedBox(
              fit: BoxFit.scaleDown,
              alignment: Alignment.centerLeft,
              child: Text(
                'LitePlay',
                style: TextStyle(
                  fontSize: 22,
                  fontWeight: FontWeight.w700,
                  letterSpacing: -.7,
                ),
              ),
            ),
          ),
        ],
        if (MediaQuery.sizeOf(context).width > 540) ...[
          Icon(
            Icons.circle,
            size: 8,
            color: busy
                ? muted
                : error == null
                ? const Color(0xff009880)
                : const Color(0xffbb5e05),
          ),
          const SizedBox(width: 8),
          Text(
            busy
                ? '正在连接'
                : error == null
                ? (widget.api.outside
                      ? '中转播放'
                      : widget.api.remote
                      ? '家庭服务在线'
                      : '本机服务在线')
                : '服务或媒体盘不可用',
            style: small,
          ),
          const SizedBox(width: 20),
        ],
        highlight(
          area == _Area.toolbar && tool == 0,
          IconButton(
            tooltip: '刷新',
            onPressed: busy ? null : load,
            icon: const Icon(Icons.refresh_rounded),
          ),
        ),
        highlight(
          area == _Area.toolbar && tool == 1,
          PopupMenuButton<int>(
            key: settings,
            tooltip: '播放设置',
            icon: const Icon(Icons.tune_rounded),
            onSelected: (choice) {
              if (choice == 1) {
                toggleRewind();
              } else if (choice == 3) {
                syncRemote();
              } else {
                widget.onForget?.call();
              }
            },
            itemBuilder: (_) => [
              CheckedPopupMenuItem(
                value: 1,
                checked: rewind,
                child: const Text('续播时回退 3 秒'),
              ),
              if (widget.onSync != null)
                PopupMenuItem(
                  value: 3,
                  child: Text(
                    widget.api.configured
                        ? (widget.api.outside ? '中转播放 · 同步设置' : '家庭直连 · 同步设置')
                        : '同步远程播放',
                  ),
                ),
              if (widget.onForget != null)
                PopupMenuItem(
                  value: 2,
                  child: Text(widget.api.remote ? '忘记此服务器并重新配对' : '连接其他家庭服务器'),
                ),
            ],
          ),
        ),
      ],
    ),
  );

  Widget breadcrumbs() => Row(
    children: [
      IconButton(
        tooltip: '返回上一级',
        onPressed: () => back(path.length - 1),
        icon: const Icon(Icons.arrow_back_rounded),
      ),
      const SizedBox(width: 6),
      Expanded(
        child: SingleChildScrollView(
          scrollDirection: Axis.horizontal,
          reverse: true,
          child: Row(
            children: [
              TextButton(onPressed: () => back(0), child: const Text('媒体库')),
              for (int i = 0; i < path.length; i++) ...[
                const Icon(Icons.chevron_right, size: 18, color: muted),
                TextButton(
                  onPressed: i == path.length - 1 ? null : () => back(i + 1),
                  child: Text(
                    path[i].name,
                    style: i == path.length - 1 ? heading : null,
                  ),
                ),
              ],
            ],
          ),
        ),
      ),
    ],
  );

  bool recycling = false;
  Future<void> trash(Entry entry) async {
    if (recycling || opening || busy || entry.folder) return;
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: const Text('移入回收站？'),
        content: SingleChildScrollView(
          child: Text(
            '「${entry.name}」将从树莓派媒体库移除，所有设备都会受影响。\n\n7 天内可在管理中心的「媒体库 → 回收站」恢复。到期后自动永久删除。',
          ),
        ),
        actions: [
          TextButton(
            autofocus: true,
            onPressed: () => Navigator.pop(c, false),
            child: const Text('取消'),
          ),
          TextButton(
            onPressed: () => Navigator.pop(c, true),
            child: const Text('移入回收站', style: TextStyle(color: Colors.red)),
          ),
        ],
      ),
    );
    if (confirmed != true || !mounted || recycling) return;
    setState(() => recycling = true);
    String message;
    try {
      await widget.api.trash(entry);
      message = '已移入回收站，7 天内可恢复。';
    } catch (e) {
      message = e is ApiFailure ? e.message : '未能确认结果，请刷新媒体库或检查回收站。';
    } finally {
      if (mounted) setState(() => recycling = false);
    }
    if (!mounted) return;
    ScaffoldMessenger.of(
      context,
    ).showSnackBar(SnackBar(content: Text(message)));
    await load();
  }

  Widget row(Entry entry) {
    final icon = entry.folder ? Icons.folder_rounded : Icons.movie_outlined;
    return Material(
      color: panel,
      borderRadius: BorderRadius.circular(16),
      child: InkWell(
        autofocus:
            !widget.android &&
            widget.api.remote &&
            recent.isEmpty &&
            entry == items.first,
        focusColor: focusBlue,
        borderRadius: BorderRadius.circular(12),
        onTap: () => entry.folder ? enter(entry) : play(entry),
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 7),

          child: Row(
            children: [
              Container(
                width: 40,
                height: 40,
                decoration: BoxDecoration(
                  color: entry.folder
                      ? const Color(0xffe9eeff)
                      : const Color(0xffdcf8f4),
                  borderRadius: BorderRadius.circular(13),
                ),
                child: Icon(
                  icon,
                  color: entry.folder ? accentBlue : const Color(0xff007d76),
                  size: 23,
                ),
              ),
              const SizedBox(width: 16),
              Expanded(
                child: Tooltip(
                  message: entry.name,
                  child: Text(
                    entry.name,
                    overflow: TextOverflow.ellipsis,
                    style: const TextStyle(fontSize: 15),
                  ),
                ),
              ),
              if (!entry.folder && MediaQuery.sizeOf(context).width > 480) ...[
                Text(sizeLabel(entry.size), style: small),
                const SizedBox(width: 24),
              ],
              Icon(
                entry.folder ? Icons.chevron_right : Icons.play_arrow_rounded,
                color: entry.folder ? muted : accentBlue,
              ),
              if (!entry.folder && widget.api.canTrash && !remoteMode)
                IconButton(
                  tooltip: '删除视频',
                  onPressed: recycling ? null : () => trash(entry),
                  color: muted,
                  icon: const Icon(Icons.delete_outline_rounded, size: 21),
                ),
            ],
          ),
        ),
      ),
    );
  }

  Widget browser() => CustomScrollView(
    controller: scroll,
    slivers: [
      if (recent.isNotEmpty) ...[
        const SliverToBoxAdapter(
          child: SizedBox(
            height: sectionHeight,
            child: Padding(
              padding: EdgeInsets.symmetric(horizontal: 32),
              child: Align(
                alignment: Alignment.centerLeft,
                child: Text('继续观看', style: heading),
              ),
            ),
          ),
        ),
        SliverToBoxAdapter(
          child: SizedBox(
            height: cardHeight,
            child: ListView.separated(
              controller: cards,
              padding: margin,
              scrollDirection: Axis.horizontal,
              itemCount: recent.length,
              separatorBuilder: (_, _) => const SizedBox(width: gap),
              itemBuilder: (_, i) => highlight(
                area == _Area.cards && card == i,
                ResumeCard(
                  autofocus: !widget.android && widget.api.remote && i == 0,
                  data: recent[i],
                  onTap: () => play(recent[i].entry),
                ),
              ),
            ),
          ),
        ),
      ],
      SliverToBoxAdapter(
        child: SizedBox(
          height: sectionHeight,
          child: Padding(
            padding: margin,
            child: Row(
              children: [
                const Text('文件夹与视频', style: heading),
                const SizedBox(width: 12),
                Text('${items.length} 项', style: small),
              ],
            ),
          ),
        ),
      ),
      if (items.isEmpty)
        const SliverToBoxAdapter(
          child: Padding(
            padding: EdgeInsets.all(34),
            child: Center(child: Text('这个目录里还没有视频或子文件夹', style: small)),
          ),
        ),
      SliverPadding(
        padding: const EdgeInsets.fromLTRB(24, 0, 24, 32),
        sliver: SliverFixedExtentList.builder(
          itemExtent: rowHeight,
          itemCount: items.length,
          itemBuilder: (_, i) => Padding(
            padding: const EdgeInsets.only(bottom: 6),
            child: highlight(area == _Area.files && index == i, row(items[i])),
          ),
        ),
      ),
    ],
  );

  @override
  Widget build(BuildContext context) => PopScope(
    canPop: path.isEmpty,
    onPopInvokedWithResult: (popped, _) {
      if (!popped) {
        back(path.length - 1);
      }
    },
    child: CallbackShortcuts(
      bindings: {
        const SingleActivator(LogicalKeyboardKey.backspace): () =>
            back(path.length - 1),
        const SingleActivator(LogicalKeyboardKey.f5): load,
        if (Platform.isMacOS) ...{
          const SingleActivator(LogicalKeyboardKey.keyR, meta: true): load,
          const SingleActivator(LogicalKeyboardKey.arrowLeft, meta: true): () =>
              back(path.length - 1),
        },
      },
      child: Focus(
        autofocus: true,
        focusNode: remoteFocus,
        descendantsAreFocusable: !remoteMode,
        onKeyEvent: widget.android ? remoteKey : null,
        child: Scaffold(
          body: SafeArea(
            child: Column(
              children: [
                topBar(),
                if (path.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(20, 14, 20, 0),
                    child: breadcrumbs(),
                  ),
                Expanded(
                  child: busy && error == null
                      ? const Center(child: CircularProgressIndicator())
                      : error != null
                      ? Center(
                          child: SingleChildScrollView(
                            padding: margin,
                            child: Column(
                              mainAxisSize: MainAxisSize.min,
                              children: [
                                const Icon(
                                  Icons.cloud_off_rounded,
                                  color: muted,
                                  size: 46,
                                ),
                                const SizedBox(height: 16),
                                Text(error!, textAlign: TextAlign.center),
                                const SizedBox(height: 16),
                                highlight(
                                  area == _Area.retry,
                                  FilledButton.icon(
                                    onPressed: busy ? null : load,
                                    icon: const Icon(Icons.refresh),
                                    label: const Text('重新连接'),
                                  ),
                                ),
                              ],
                            ),
                          ),
                        )
                      : browser(),
                ),
              ],
            ),
          ),
        ),
      ),
    ),
  );
}

class ResumeCard extends StatelessWidget {
  const ResumeCard({
    super.key,
    required this.data,
    required this.onTap,
    this.autofocus = false,
  });
  final bool autofocus;
  final Recent data;
  final VoidCallback onTap;
  @override
  Widget build(BuildContext context) {
    final p = data.progress;
    final fraction = p.position / p.duration;
    return SizedBox(
      width: _LibraryState.cardWidth,
      child: Material(
        clipBehavior: Clip.antiAlias,
        borderRadius: BorderRadius.circular(18),
        child: Ink(
          decoration: const BoxDecoration(gradient: sky),
          child: InkWell(
            autofocus: autofocus,
            focusColor: focusBlue,
            onTap: onTap,
            child: CustomPaint(
              painter: const Orbit(),
              child: Padding(
                padding: const EdgeInsets.fromLTRB(20, 14, 20, 22),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Row(
                      children: [
                        const PlayMark(size: 35),
                        const Spacer(),
                        Text(
                          '${(100 * fraction).floor()}%',
                          style: const TextStyle(
                            color: accentBlue,
                            fontWeight: FontWeight.bold,
                          ),
                        ),
                      ],
                    ),
                    const Spacer(),
                    Tooltip(
                      message: data.entry.name,
                      child: Text(
                        data.entry.name,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                          fontWeight: FontWeight.w600,
                          fontSize: 17,
                        ),
                      ),
                    ),
                    const SizedBox(height: 6),
                    Text(
                      '${clock(p.position)}   /   ${clock(p.duration)}',
                      style: const TextStyle(color: muted, fontSize: 13),
                    ),
                    const SizedBox(height: 12),
                    LinearProgressIndicator(
                      value: fraction,
                      color: accentBlue,
                      backgroundColor: const Color(0xffc8d7f8),
                      borderRadius: BorderRadius.circular(4),
                    ),
                  ],
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}
