import 'dart:io';
import 'package:material_ui/material_ui.dart';
import 'package:flutter/services.dart';
import 'api.dart';
import 'session.dart';
import 'watch.dart';

const background = Color(0xff0e1117),
    panel = Color(0xff191e26),
    mint = Color(0xff70e6c4),
    muted = Color(0xff9da9b9);
const heading = TextStyle(fontSize: 21, fontWeight: FontWeight.w600);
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

class LibraryPage extends StatefulWidget {
  const LibraryPage({super.key, required this.api, this.onForget});
  final LibraryApi api;
  final VoidCallback? onForget;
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
  File? get preference {
    final base = Platform.environment['LOCALAPPDATA'];
    return base == null ? null : File('$base/LitePlay/client/rewind');
  }

  @override
  void initState() {
    super.initState();
    if (Platform.isAndroid) {
      androidRewind();
    }
    try {
      rewind = preference?.readAsStringSync() != 'off';
    } on FileSystemException {
      /* 使用默认设置 */
    }
    load();
  }

  Future<void> androidRewind([bool? value]) async {
    try {
      final enabled = await const MethodChannel(
        'liteplay/device',
      ).invokeMethod<bool>('rewind', value);
      if (mounted && enabled != null) {
        setState(() => rewind = enabled);
      }
    } on PlatformException {
      /* 设置仅在本次运行生效。 */
    }
  }

  @override
  void dispose() {
    scroll.dispose();
    super.dispose();
  }

  Future<void> load({double? offset}) async {
    final ticket = ++loadNumber;
    final target = offset ?? (scroll.hasClients ? scroll.offset : 0);
    setState(() {
      busy = true;
      error = null;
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
        busy = false;
      });
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted && ticket == loadNumber && scroll.hasClients) {
          scroll.jumpTo(target.clamp(0.0, scroll.position.maxScrollExtent));
        }
      });
    } catch (e) {
      if (mounted && ticket == loadNumber) {
        setState(() {
          error = e is ApiFailure ? e.message : '无法读取媒体目录。';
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
    offsets.length = depth;
    path.length = depth;
    load(offset: offset);
  }

  Future<void> play(Entry entry) async {
    if (opening) {
      return;
    }
    opening = true;
    final message = await Navigator.push<String>(
      context,
      MaterialPageRoute(
        builder: (_) =>
            WatchPage(api: widget.api, entry: entry, rewind: rewind),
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
    load();
  }

  void toggleRewind() async {
    setState(() => rewind = !rewind);
    if (Platform.isAndroid) {
      await androidRewind(rewind);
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
      border: Border(bottom: BorderSide(color: Colors.white10)),
    ),
    child: Row(
      children: [
        const Icon(Icons.play_circle_fill_rounded, color: mint, size: 32),
        const SizedBox(width: 9),
        const Text(
          'LitePlay',
          style: TextStyle(
            fontSize: 22,
            fontWeight: FontWeight.w700,
            letterSpacing: -.7,
          ),
        ),
        const Spacer(),
        if (MediaQuery.sizeOf(context).width > 540) ...[
          Icon(
            Icons.circle,
            size: 8,
            color: busy
                ? muted
                : error == null
                ? mint
                : Colors.orangeAccent,
          ),
          const SizedBox(width: 8),
          Text(
            busy
                ? '正在连接'
                : error == null
                ? (widget.api.remote ? '家庭服务在线' : '本机服务在线')
                : '服务或媒体盘不可用',
            style: small,
          ),
          const SizedBox(width: 20),
        ],
        IconButton(
          tooltip: '刷新',
          onPressed: busy ? null : load,
          icon: const Icon(Icons.refresh_rounded),
        ),
        PopupMenuButton<int>(
          tooltip: '播放设置',
          icon: const Icon(Icons.tune_rounded),
          onSelected: (choice) =>
              choice == 1 ? toggleRewind() : widget.onForget?.call(),
          itemBuilder: (_) => [
            CheckedPopupMenuItem(
              value: 1,
              checked: rewind,
              child: const Text('续播时回退 3 秒'),
            ),
            if (widget.onForget != null)
              const PopupMenuItem(value: 2, child: Text('忘记此服务器并重新配对')),
          ],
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

  Widget row(Entry entry) {
    final icon = entry.folder ? Icons.folder_rounded : Icons.movie_outlined;
    return Material(
      color: Colors.transparent,
      child: InkWell(
        autofocus: widget.api.remote && recent.isEmpty && entry == items.first,
        focusColor: const Color(0xff24594e),
        borderRadius: BorderRadius.circular(12),
        onTap: () => entry.folder ? enter(entry) : play(entry),
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 14),
          decoration: const BoxDecoration(
            border: Border(bottom: BorderSide(color: Colors.white10)),
          ),
          child: Row(
            children: [
              Icon(
                icon,
                color: entry.folder ? const Color(0xfff3c775) : muted,
                size: 25,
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
                color: entry.folder ? muted : mint,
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
          child: Padding(
            padding: EdgeInsets.fromLTRB(32, 24, 32, 14),
            child: Text('继续观看', style: heading),
          ),
        ),
        SliverToBoxAdapter(
          child: SizedBox(
            height: 164,
            child: ListView.separated(
              padding: margin,
              scrollDirection: Axis.horizontal,
              itemCount: recent.length,
              separatorBuilder: (_, _) => const SizedBox(width: 16),
              itemBuilder: (_, i) => ResumeCard(
                autofocus: widget.api.remote && i == 0,
                data: recent[i],
                onTap: () => play(recent[i].entry),
              ),
            ),
          ),
        ),
      ],
      SliverToBoxAdapter(
        child: Padding(
          padding: const EdgeInsets.fromLTRB(32, 26, 32, 10),
          child: Row(
            children: [
              const Text('文件夹与视频', style: heading),
              const SizedBox(width: 12),
              Text('${items.length} 项', style: small),
            ],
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
        sliver: SliverList.builder(
          itemCount: items.length,
          itemBuilder: (_, i) => row(items[i]),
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
      },
      child: Focus(
        autofocus: true,
        child: Scaffold(
          body: Column(
            children: [
              topBar(),
              if (path.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 14, 20, 0),
                  child: breadcrumbs(),
                ),
              Expanded(
                child: busy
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
                              FilledButton.icon(
                                onPressed: load,
                                icon: const Icon(Icons.refresh),
                                label: const Text('重新连接'),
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
      width: 300,
      child: Material(
        clipBehavior: Clip.antiAlias,
        borderRadius: BorderRadius.circular(18),
        child: Ink(
          decoration: const BoxDecoration(
            gradient: LinearGradient(
              colors: [Color(0xff214447), Color(0xff192733)],
              begin: Alignment.topLeft,
              end: Alignment.bottomRight,
            ),
          ),
          child: InkWell(
            autofocus: autofocus,
            focusColor: const Color(0xff337566),
            onTap: onTap,
            child: Padding(
              padding: const EdgeInsets.fromLTRB(20, 14, 20, 22),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Row(
                    children: [
                      const Icon(
                        Icons.play_circle_fill_rounded,
                        size: 35,
                        color: mint,
                      ),
                      const Spacer(),
                      Text(
                        '${(100 * fraction).floor()}%',
                        style: const TextStyle(
                          color: mint,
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
                    style: const TextStyle(color: Colors.white70, fontSize: 13),
                  ),
                  const SizedBox(height: 12),
                  LinearProgressIndicator(
                    value: fraction,
                    color: mint,
                    backgroundColor: Colors.white12,
                    borderRadius: BorderRadius.circular(4),
                  ),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}
