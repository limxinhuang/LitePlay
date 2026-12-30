/// LitePlay 视频搬移管理器主界面（设计 5.3）。
/// 浅色主题沿用 LitePlay 色板；文字状态与图标同时表达成功/等待/风险；
/// 宽屏左右分栏，窄窗口顺序切换。网络与哈希在宿主侧，不阻塞界面。
library;

import 'package:material_ui/material_ui.dart';

import 'app_state.dart';
import 'file_picker.dart';
import 'host_api.dart';
import 'service_dialog.dart';

const background = Color(0xfff3f7ff);
const panel = Colors.white;
const accentBlue = Color(0xff304cdb);
const textInk = Color(0xff14274c);
const muted = Color(0xff536686);
const riskRed = Color(0xffb3261e);
const okGreen = Color(0xff1b7f3b);

ThemeData moveTheme() => ThemeData(
      useMaterial3: true,
      scaffoldBackgroundColor: background,
      colorScheme: ColorScheme.fromSeed(seedColor: accentBlue, brightness: Brightness.light),
      fontFamily: 'Segoe UI',
    );

class HomePage extends StatefulWidget {
  const HomePage({super.key, required this.state,this.integrated=false});
  final bool integrated;
  final AppState state;

  @override
  State<HomePage> createState() => _HomePageState();
}

class _HomePageState extends State<HomePage> {
  AppState get s => widget.state;

  @override
  void initState() {
    super.initState();
    s.addListener(_onState);
    s.connect();
  }

  void _onState() {
    if (mounted) setState(() {});
  }

  @override
  void dispose() {
    s.removeListener(_onState);
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: Text(widget.integrated ? '视频搬移' : 'LitePlay 视频搬移'),
        backgroundColor: panel,
        foregroundColor: textInk,
        actions: [
          if(widget.integrated)
            IconButton(tooltip:'后台运行说明', icon:const Icon(Icons.info_outline),
              onPressed:()=>showDialog<void>(context:context,builder:(context)=>AlertDialog(
                title:const Text('后台运行'),
                content:const Text('关掉窗口后，配对和传输会继续。双击应用或点击任务栏托盘里的 LitePlay 图标即可返回。右键图标可以退出应用。注销或关机后需重新打开。'),
                actions:[TextButton(onPressed:()=>Navigator.pop(context),child:const Text('知道了'))],
              )))
          else IconButton(
            tooltip: 'Windows 后台服务',
            icon: const Icon(Icons.settings_outlined),
            onPressed: () => showDialog<void>(context: context, builder: (_) => const ServiceDialog()),
          ),
          if (s.connected && (s.binding!=null || (s.hello?.bound==true && s.error.isNotEmpty)))
            IconButton(
              tooltip: '更换绑定',
              icon: const Icon(Icons.swap_horiz),
              onPressed: s.busy ? null : () async {
                final ok = await showDialog<bool>(context: context, builder: (ctx) => AlertDialog(
                  title: const Text('更换搬移绑定？'),
                  content: const Text('将移除本机搬移凭据，保留媒体和历史任务。请先核对未完成的批次，并在管理中心撤销旧电脑授权。移除后可以重新配对。'),
                  actions: [
                    TextButton(onPressed: () => Navigator.pop(ctx), child: const Text('取消')),
                    FilledButton(onPressed: () => Navigator.pop(ctx, true), child: const Text('移除本机绑定')),
                  ],
                ));
                if (ok == true && mounted) await s.forget();
              },
            ),
          if (s.connected && !widget.integrated)
            TextButton.icon(
              key: const Key('disconnect'),
              onPressed: s.disconnect,
              icon: const Icon(Icons.link_off),
              label: const Text('断开'),
            ),
        ],
      ),
      body: Column(
        children: [
          if(s.enrolled) _ConnectionBar(state: s),
          if (s.error.isNotEmpty)
            Container(
              key: const Key('error-banner'),
              width: double.infinity,
              color: const Color(0xfffdecea),
              padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
              child: Text(s.error, style: const TextStyle(color: riskRed)),
            ),
          Expanded(
            child: !s.connected
                ? _ConnectPrompt(state: s,integrated:widget.integrated)
                : (!s.enrolled
                    ? _BindingPanel(state: s)
                    : LayoutBuilder(builder: (context, c) {
                        final wide = c.maxWidth >= 720;
                        final left = _ThisPC(state: s);
                        final right = _HomeDisk(state: s);
                        if (wide) {
                          return Row(children: [
                            Expanded(child: left),
                            const VerticalDivider(width: 1),
                            Expanded(child: right),
                          ]);
                        }
                        return DefaultTabController(
                          length: 2,
                          child: Column(children: [
                            const TabBar(tabs: [Tab(text: '这台电脑'), Tab(text: '家里的硬盘')]),
                            Expanded(child: TabBarView(children: [left, right])),
                          ]),
                        );
                      })),
          ),
          if (s.enrolled) _SubmitBar(state: s),
          if (s.enrolled && s.tasks.isNotEmpty)
            SizedBox(height: 220, child: _TaskList(state: s)),
        ],
      ),
    );
  }
}

class _ConnectPrompt extends StatelessWidget {
  const _ConnectPrompt({required this.state,required this.integrated});
  final bool integrated;
  final AppState state;

  @override
  Widget build(BuildContext context) {
    return Center(
      child: Column(mainAxisSize: MainAxisSize.min, children: [
        const Icon(Icons.dns_outlined, size: 48, color: muted),
        const SizedBox(height: 12),
        Text(state.connection == 'connecting' ? '正在启动…' : '还没有连接到本机后台',
            style: const TextStyle(fontSize: 16, color: textInk)),
        const SizedBox(height: 8),
        Text(integrated?'连接失败时，请从托盘退出后重新打开应用。':'请先启动配套后台。', style: const TextStyle(color: muted)),
        const SizedBox(height: 16),
        FilledButton(
          key: const Key('connect-button'),
          onPressed: state.connection == 'connecting' ? null : state.connect,
          child: const Text('重新连接'),
        ),
      ]),
    );
  }
}

class _ConnectionBar extends StatelessWidget {
  const _ConnectionBar({required this.state});
  final AppState state;

  @override
  Widget build(BuildContext context) {
    final h = state.hello;
    final b = state.binding;
    final c = state.caps;
    final online = state.caps != null;
    return Container(
      key: const Key('connection-bar'),
      color: panel,
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 10),
      child: Wrap(spacing: 16, runSpacing: 6, crossAxisAlignment: WrapCrossAlignment.center, children: [
        Row(mainAxisSize: MainAxisSize.min, children: [
          Icon(online ? Icons.cloud_done : Icons.cloud_off, color: online ? okGreen : muted, size: 20),
          const SizedBox(width: 6),
          Text(b?.alias.isNotEmpty == true ? b!.alias : '未绑定',
              style: const TextStyle(fontWeight: FontWeight.w600, color: textInk)),
          const SizedBox(width: 6),
          Text(online ? '家庭硬盘在线' : '等待连接', style: TextStyle(color: online ? okGreen : muted)),
        ]),

        if (c != null) ...[

          Text('剩余：${humanBytes(c.freeBytes)}', style: const TextStyle(color: muted)),
          Text('上限：${c.maxMbps} Mbps', style: const TextStyle(color: muted)),
          Row(mainAxisSize: MainAxisSize.min, children: [
            Icon(c.writable ? Icons.edit : Icons.lock, size: 16, color: c.writable ? okGreen : riskRed),
            const SizedBox(width: 4),
            Text(c.writable ? '可写' : '只读', style: TextStyle(color: c.writable ? okGreen : riskRed)),
          ]),
        ],
        if (h != null && h.runningJobs + h.queueLength > 0)
          Text('进行中：${h.runningJobs} 排队：${h.queueLength}', style: const TextStyle(color: muted)),
      ]),
    );
  }
}

class _BindingPanel extends StatefulWidget {
  const _BindingPanel({required this.state});
  final AppState state;

  @override
  State<_BindingPanel> createState() => _BindingPanelState();
}

class _BindingPanelState extends State<_BindingPanel> {
  final _alias = TextEditingController(text: '公司电脑');
  bool useFile=false;
  String _bindingPath = '';

  @override
  void dispose() {
    _alias.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final s = widget.state;
    final b = s.binding;
    final status=s.pairing['state'];
    final waiting=status=='waiting';
    final connecting=status=='connecting';
    final code=s.pairing['code'] as String? ?? '';
    final review=b?.needsReview==true;
    final showFile=useFile||!s.pairAvailable||b!=null;
    if(b==null && s.hello?.bound==true && s.error.isNotEmpty){
      return Center(child:FilledButton(onPressed:s.busy?null:s.refreshStatus,child:const Text('重新连接家庭硬盘')));
    }
    return Center(
      child: SingleChildScrollView(
        padding:const EdgeInsets.all(18),
        child: Container(
          constraints: const BoxConstraints(maxWidth: 510),
          decoration:BoxDecoration(color:panel,borderRadius:BorderRadius.circular(24),border:Border.all(color:const Color(0xffdce6fa))),
          padding: const EdgeInsets.all(28),
          child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, mainAxisSize: MainAxisSize.min, children: [
            const Icon(Icons.devices,size:48,color:accentBlue),
            const SizedBox(height:16),
            Text(review?'确认家庭硬盘':showFile?'使用绑定文件':waiting?'在家里输入配对码':'连接家庭硬盘',
              textAlign:TextAlign.center,style:const TextStyle(fontSize:24,fontWeight:FontWeight.w700,color:textInk)),
            const SizedBox(height:16),
            if(review) ...[
              const Text('请对照管理中心「视频搬移」显示的家庭指纹。确认一致后，这台电脑才能查看目录和传输视频。',style:TextStyle(color:muted)),
              const SizedBox(height:16),
              Text(b!.fingerprint, textAlign:TextAlign.center,style:const TextStyle(color:accentBlue,fontWeight:FontWeight.w700,fontSize:19)),
              const SizedBox(height:20),
              FilledButton(key:const Key('confirm-computer'),onPressed:s.busy?null:()=>s.pair('confirm'),child:const Text('指纹一致，确认连接')),
              TextButton(onPressed:s.busy?null:s.forget,child:const Text('不一致，移除此配对')),
            ] else if (!showFile) ...[
              if(waiting && code.length==8)...[
                Container(
                  padding:const EdgeInsets.symmetric(vertical:16),
                  decoration:BoxDecoration(color:background,borderRadius:BorderRadius.circular(16)),
                  child:Text('${code.substring(0,4)}  ${code.substring(4)}',key:const Key('computer-code'),textAlign:TextAlign.center,
                    style:const TextStyle(color:accentBlue,fontSize:34,fontWeight:FontWeight.w700,letterSpacing:2))),
                const SizedBox(height:18),
                const Text('在家打开管理中心 → 视频搬移，输入上面的数字，点击「允许连接」。请保持这台电脑联网，配对码最多有效 12 小时。',style:TextStyle(color:textInk,height:1.6)),
                const SizedBox(height:10),
                Text('家庭指纹  ${s.pairing['fingerprint']}',textAlign:TextAlign.center,style:const TextStyle(color:muted)),
              ] else ...[
                Text(connecting?'正在连接家庭服务器…':status=='failed'?'连接已断开或未能配对。请确认树莓派已升级至 2004，文件共享已开启，中转在线。':'将这台电脑上的视频送到家里的硬盘。首次连接需要在家庭管理中心批准一次，无需填写地址或密码。',style:const TextStyle(color:muted,height:1.6)),
                const SizedBox(height:20),
                FilledButton(key:const Key('start-pair'),onPressed:s.busy||connecting?null:()=>s.pair('start'),child:Text(status=='failed'?'重新获取配对码':'显示配对码')),
              ],
              if (waiting||connecting)
                TextButton(onPressed:s.busy?null:()=>s.pair('cancel'),child:const Text('取消配对'))
              else
                TextButton(onPressed:()=>setState(()=>useFile=true),child:const Text('使用绑定文件')),
            ] else ...[
            const Text('在管理中心生成一次性绑定文件，10 分钟内导入并完成连接。',style:TextStyle(color:muted)),
            const SizedBox(height:12),
            if (b==null && s.pairAvailable)TextButton(onPressed:()=>setState(()=>useFile=false),child:const Text('返回配对码')),
            if (b == null) ...[
              Row(children: [
                Expanded(
                  child: Text(_bindingPath.isEmpty ? '尚未选择绑定文件' : _bindingPath.split(RegExp(r'[\\/]')).last,
                      overflow: TextOverflow.ellipsis),
                ),
                FilledButton.tonal(
                  key: const Key('pick-binding'),
                  onPressed: () {
                    final paths = pickBindingFile();
                    if (paths.isNotEmpty) setState(() => _bindingPath = paths.first);
                  },
                  child: const Text('选择文件'),
                ),
              ]),
              const SizedBox(height: 8),
              FilledButton(
                key: const Key('import-binding'),
                onPressed: _bindingPath.isEmpty || s.busy ? null : () => s.importBindingFile(_bindingPath),
                child: const Text('导入绑定'),
              ),
            ] else ...[
              Text('范围别名：${b.alias}', style: const TextStyle(color: textInk)),
              Text('短指纹：${b.fingerprint}', style: const TextStyle(color: muted)),
              Text('端点：${b.relayHost}', style: const TextStyle(color: muted)),
              const SizedBox(height: 8),
              const Text('请对照管理中心显示的指纹，确认一致后兑换。', style: TextStyle(color: muted, fontSize: 13)),
              const SizedBox(height: 8),
              TextField(
                key: const Key('alias-input'),
                controller: _alias,
                decoration: const InputDecoration(labelText: '设备别名（1 至 32 字符）', border: OutlineInputBorder()),
              ),
              const SizedBox(height: 12),
              FilledButton(
                key: const Key('enroll-button'),
                onPressed: s.busy ? null : () => s.enroll(_alias.text.trim()),
                child: const Text('兑换设备凭据'),
              ),
            ],
            ],
          ]),
        ),
      ),
    );
  }
}

class _ThisPC extends StatelessWidget {
  const _ThisPC({required this.state});
  final AppState state;

  @override
  Widget build(BuildContext context) {
    return Material(
      color: panel,
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(children: [
          const Text('这台电脑', style: TextStyle(fontWeight: FontWeight.w600, color: textInk)),
          const Spacer(),
          FilledButton.tonalIcon(
            key: const Key('add-files'),
            onPressed: () {
              final paths = pickVideoFiles();
              if (paths.isNotEmpty) state.addSelected(paths);
            },
            icon: const Icon(Icons.add),
            label: const Text('添加视频'),
          ),
        ]),
        const SizedBox(height: 4),
        Text(
          state.checkingFiles
              ? '正在读取文件并计算校验值，大文件需要一些时间。尚未上传。'
              : state.preview == null
                  ? '选好目标目录后，先检查文件和硬盘空间。检查时不会上传或删除文件。'
                  : state.preview!.warnings.isNotEmpty
                      ? state.preview!.warnings.join(' ')
                      : '文件检查完成。请核对目标目录和传输方式，再开始传输。',
          style: TextStyle(color: state.preview?.warnings.isNotEmpty == true ? riskRed : muted, fontSize: 12),
        ),
        const Divider(),
        Expanded(
          child: state.selected.isEmpty
              ? const Center(child: Text('点击「添加视频」选择本机文件', style: TextStyle(color: muted)))
              : ListView.builder(
                  key: const Key('selected-list'),
                  itemCount: state.selected.length,
                  itemBuilder: (context, i) {
                    final p = state.selected[i];
                    final name = p.split(RegExp(r'[\\/]')).last;
                    return ListTile(
                      dense: true,
                      leading: const Icon(Icons.movie_outlined, color: accentBlue),
                      title: Text(name, overflow: TextOverflow.ellipsis),
                      subtitle: Text(p, overflow: TextOverflow.ellipsis, style: const TextStyle(fontSize: 11)),
                      trailing: IconButton(
                        key: Key('remove-$i'),
                        icon: const Icon(Icons.close, size: 18),
                        onPressed: () => state.removeSelected(p),
                      ),
                    );
                  }),
        ),
        ]),
      ),
    );
  }
}

class _HomeDisk extends StatelessWidget {
  const _HomeDisk({required this.state});
  final AppState state;

  @override
  Widget build(BuildContext context) {
    final page = state.page;
    return Material(
      color: panel,
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(children: [
          const Text('家里的硬盘', style: TextStyle(fontWeight: FontWeight.w600, color: textInk)),
          const Spacer(),
          IconButton(
            key: const Key('dir-up'),
            tooltip: '上一级',
            icon: const Icon(Icons.arrow_upward, size: 20),
            onPressed: page == null || page.parentId.isEmpty ? null : () => state.openDirs(dirId: page.parentId),
          ),
          IconButton(
            key: const Key('dir-refresh'),
            tooltip: '刷新',
            icon: const Icon(Icons.refresh, size: 20),
            onPressed: state.refreshDirs,
          ),
        ]),
        if (state.binding?.enrolled != true)
          const Padding(
            padding: EdgeInsets.symmetric(vertical: 8),
            child: Text('尚未兑换设备凭据。导入绑定文件后兑换，即可浏览授权目录。',
                style: TextStyle(color: muted)),
          )
        else if (page == null)
          Center(
            child: FilledButton(
              key: const Key('load-dirs'),
              onPressed: () => state.openDirs(),
              child: const Text('浏览授权目录'),
            ),
          )
        else ...[
          Wrap(key: const Key('breadcrumb'), spacing: 4, crossAxisAlignment: WrapCrossAlignment.center, children: [
            for (var i = 0; i < page.breadcrumb.length; i++) ...[
              if (i > 0) const Icon(Icons.chevron_right, size: 16, color: muted),
              TextButton(
                onPressed: state.busy || i == page.breadcrumb.length - 1
                    ? null : () => state.openDirs(dirId: page.breadcrumb[i].dirId),
                child: Text(page.breadcrumb[i].name, style: const TextStyle(color: textInk)),
              ),
            ],
          ]),
          const SizedBox(height: 4),
          Text('当前打开的文件夹就是传输目标', style: const TextStyle(color: muted, fontSize: 11)),
          const Divider(),
          Expanded(
            child: page.entries.isEmpty
                ? const Center(child: Text('（无子目录，可直接作为目标）', style: TextStyle(color: muted)))
                : ListView.builder(
                    key: const Key('dir-list'),
                    itemCount: page.entries.length + (page.nextCursor.isEmpty ? 0 : 1),
                    itemBuilder: (context, i) {
                      if (i == page.entries.length) {
                        return TextButton.icon(
                          onPressed: state.busy ? null : state.loadMoreDirs,
                          icon: const Icon(Icons.expand_more),
                          label: const Text('加载更多目录'),
                        );
                      }
                      final en = page.entries[i];
                      return ListTile(
                        dense: true,
                        leading: const Icon(Icons.folder_outlined, color: accentBlue),
                        title: Text(en.name, overflow: TextOverflow.ellipsis),
                        onTap: () => state.openDirs(dirId: en.dirId),
                      );
                    }),
          ),
        ],
        ]),
      ),
    );
  }
}

class _SubmitBar extends StatelessWidget {
  const _SubmitBar({required this.state});
  final AppState state;

  @override
  Widget build(BuildContext context) {
    final pv = state.preview;
    final moveAllowed = state.canMove;
    return Container(
      key: const Key('submit-bar'),
      color: panel,
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 10),
      child: Wrap(spacing: 12, runSpacing: 8, crossAxisAlignment: WrapCrossAlignment.center, children: [
        SegmentedButton<String>(
          key: const Key('mode-toggle'),
          segments: const [
            ButtonSegment(value: 'copy', label: Text('仅复制'), icon: Icon(Icons.copy)),
            ButtonSegment(value: 'move', label: Text('搬移'), icon: Icon(Icons.drive_file_move)),
          ],
          selected: {state.mode},
          onSelectionChanged: (v) {
            if (v.first == 'move' && !moveAllowed) return;
            state.setMode(v.first);
          },
        ),
        if (!moveAllowed)
          const Tooltip(
            message: '目标保护不可用，当前仅支持复制',
            child: Row(mainAxisSize: MainAxisSize.min, children: [
              Icon(Icons.info_outline, size: 16, color: muted),
              SizedBox(width: 4),
              Text('不可搬移', style: TextStyle(color: muted, fontSize: 12)),
            ]),
          ),
        Text('已选 ${state.selected.length} 个', style: const TextStyle(color: textInk)),
        if (pv != null) Text('共 ${humanBytes(pv.totalBytes)}', style: const TextStyle(color: muted)),
        FilledButton.tonal(
          key: const Key('preview-button'),
          onPressed: state.busy || state.selected.isEmpty || state.page == null ? null : state.makePreview,
          child: state.checkingFiles
              ? const Row(mainAxisSize: MainAxisSize.min, children: [
                  SizedBox.square(dimension: 14, child: CircularProgressIndicator(strokeWidth: 2)),
                  SizedBox(width: 8),
                  Text('检查中…'),
                ])
              : Text(pv == null ? '检查文件' : '重新检查'),
        ),
        FilledButton(
          key: const Key('submit-button'),
          onPressed: pv == null || state.busy || pv.warnings.isNotEmpty
              ? null
              : () async {
                  if (pv.mode == 'move') {
                    final choice = await showMoveConfirmDialog(context, pv, state);
                    if (choice == 'copy') {
                      state.setMode('copy');
                      await state.makePreview();
                      return;
                    }
                    if (choice != 'move') return;
                  }
                  final task = await state.confirmPreview();
                  if (task != null && context.mounted) {
                    ScaffoldMessenger.of(context).showSnackBar(
                        SnackBar(content: Text('批次 ${shortId(task.batchId)} 已登记，开始传输。')));
                  }
                },
          child: Text(pv == null
              ? (state.mode == 'move' ? '开始搬移' : '开始复制')
              : pv.mode == 'move'
                  ? '搬移 ${pv.files.length} 个视频'
                  : '复制 ${pv.files.length} 个视频'),
        ),
      ]),
    );
  }
}

/// 搬移确认页（设计 5.3 文案）。返回 'move'/'copy'/null。
Future<String?> showMoveConfirmDialog(BuildContext context, PreviewInfo pv, AppState state) {
  final path = state.page?.breadcrumb.map((e) => e.name).join(' / ') ?? '授权目录';
  return showDialog<String>(
    context: context,
    builder: (context) => AlertDialog(
      key: const Key('move-confirm-dialog'),
      title: const Row(children: [
        Icon(Icons.warning_amber, color: riskRed),
        SizedBox(width: 8),
        Text('确认搬移'),
      ]),
      content: SingleChildScrollView(
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, mainAxisSize: MainAxisSize.min, children: [
          Text('将 ${pv.files.length} 个视频搬到 $path。'
              '整批在硬盘上校验通过后，会删除 Windows 上这 ${pv.files.length} 个原文件。'
              '删除可能无法从回收站恢复。'),
          const SizedBox(height: 12),
          for (final f in pv.files)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 2),
              child: Text('· ${f.name}（${humanBytes(f.size)}）', style: const TextStyle(fontSize: 13)),
            ),
          if (pv.warnings.isNotEmpty) ...[
            const SizedBox(height: 8),
            for (final w in pv.warnings) Text(w, style: const TextStyle(color: riskRed, fontSize: 13)),
          ],
        ]),
      ),
      actions: [
        TextButton(
          key: const Key('confirm-back'),
          onPressed: () => Navigator.pop(context),
          child: const Text('返回修改'),
        ),
        TextButton(
          key: const Key('confirm-copy'),
          onPressed: () => Navigator.pop(context, 'copy'),
          child: const Text('改为仅复制'),
        ),
        FilledButton(
          key: const Key('confirm-move'),
          style: FilledButton.styleFrom(backgroundColor: riskRed),
          onPressed: () => Navigator.pop(context, 'move'),
          child: const Text('确认搬移'),
        ),
      ],
    ),
  );
}

class _TaskList extends StatelessWidget {
  const _TaskList({required this.state});
  final AppState state;

  @override
  Widget build(BuildContext context) {
    return Container(
      color: panel,
      padding: const EdgeInsets.symmetric(horizontal: 12),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        const Padding(
          padding: EdgeInsets.symmetric(vertical: 6),
          child: Text('任务', style: TextStyle(fontWeight: FontWeight.w600, color: textInk)),
        ),
        Expanded(
          child: ListView.builder(
            key: const Key('task-list'),
            itemCount: state.tasks.length,
            itemBuilder: (context, i) {
              final t = state.tasks[i];
              final p = state.progress[t.batchId];
              return _TaskTile(state: state, task: t, progress: p);
            },
          ),
        ),
      ]),
    );
  }
}

class _TaskTile extends StatelessWidget {
  const _TaskTile({required this.state, required this.task, this.progress});
  final AppState state;
  final TaskInfo task;
  final BatchProgress? progress;

  @override
  Widget build(BuildContext context) {
    final p = progress;
    final (icon, color, label) = switch (task.state) {
      'running' => (Icons.sync, accentBlue, '传输中'),
      'queued' => (Icons.schedule, muted, '排队'),
      'done' => (Icons.check_circle, okGreen, '完成'),
      'failed' => (Icons.error, riskRed, '失败'),
      'cancelled' => (Icons.cancel, muted, '已取消'),
      _ => (Icons.pause_circle, muted, '空闲'),
    };
    return Card(
      margin: const EdgeInsets.symmetric(vertical: 4),
      child: Padding(
        padding: const EdgeInsets.all(10),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Row(children: [
            Icon(icon, color: color, size: 18),
            const SizedBox(width: 6),
            Text('${task.mode == 'move' ? '搬移' : '复制'} ${shortId(task.batchId)}',
                style: const TextStyle(fontWeight: FontWeight.w600)),
            const SizedBox(width: 8),
            Text(label, style: TextStyle(color: color, fontSize: 12)),
            const Spacer(),
            Text('${task.fileCount} 个 · ${humanBytes(task.totalBytes)}',
                style: const TextStyle(color: muted, fontSize: 12)),
          ]),
          if (p != null && p.total > 0 && task.state == 'running') ...[
            const SizedBox(height: 6),
            LinearProgressIndicator(value: p.total == 0 ? null : p.done / p.total),
            Text('${p.file}  ${humanBytes(p.done)} / ${humanBytes(p.total)}',
                style: const TextStyle(color: muted, fontSize: 11)),
          ],
          if (p != null && (p.deleted + p.retained + p.unknown) > 0)
            Padding(
              padding: const EdgeInsets.only(top: 4),
              child: Text('硬盘已收齐 · Windows 已清理 ${p.deleted} 保留 ${p.retained} 未知 ${p.unknown}',
                  key: Key('cleanup-counts-${task.batchId}'),
                  style: const TextStyle(fontSize: 12, color: textInk)),
            ),
          if (task.error.isNotEmpty)
            Text(task.error, style: const TextStyle(color: riskRed, fontSize: 12)),
          const SizedBox(height: 4),
          Wrap(spacing: 8, children: [
            if (task.state == 'running' || task.state == 'queued')
              TextButton(
                key: Key('pause-${task.batchId}'),
                onPressed: () => state.pauseTask(task),
                child: const Text('暂停'),
              ),
            if (task.state == 'paused' || task.state == 'failed' || task.state == 'idle')
              TextButton(
                key: Key('resume-${task.batchId}'),
                onPressed: () => state.resumeTask(task),
                child: const Text('继续'),
              ),
            if (task.state != 'done' && task.state != 'cancelled')
              TextButton(
                key: Key('cancel-${task.batchId}'),
                onPressed: () => state.cancelTask(task),
                child: const Text('取消'),
              ),
            if (task.mode == 'move')
              TextButton(
                key: Key('cleanup-${task.batchId}'),
                onPressed: () => _showCleanup(context),
                child: const Text('清理详情'),
              ),
          ]),
        ]),
      ),
    );
  }

  Future<void> _reconcile(BuildContext context, CleanupItem item) async {
    final result = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('核对原件状态'),
        scrollable: true,
        content: Text('文件「${item.name}」的清理结果未知。请先核对 Windows 原件和硬盘上的副本。仅凭原路径为空无法确认删除。此处只记录核对结果，不会删除文件。'),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx), child: const Text('暂不确定')),
          TextButton(key: const Key('record-kept'), onPressed: () => Navigator.pop(ctx, 'kept'), child: const Text('确认已保留')),
          TextButton(key: const Key('record-deleted'), onPressed: () => Navigator.pop(ctx, 'deleted'), child: const Text('确认已删除')),
        ],
      ),
    );
    if (result == null || !context.mounted) return;
    final updated = await state.cleanupConfirm(task.batchId, item.fileId, result);
    if (context.mounted) Navigator.pop(context);
    if (updated != null && context.mounted) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('核对结果已记录，尚有 ${updated.unknown} 项待核对。')));
    }
  }

  Future<void> _showCleanup(BuildContext context) async {
    final rep = await state.cleanupStatus(task.batchId);
    if (rep == null || !context.mounted) return;
    final terminal=rep.state=='done'||rep.state=='kept';
    final running=rep.state=='preflight'||rep.state=='cleaning';
    await showDialog<void>(
      context: context,
      builder: (context) => AlertDialog(
        key: const Key('cleanup-dialog'),
        title: Text('清理 ${shortId(rep.batchId)}'),
        scrollable: true,
        content: SizedBox(
          width: 420,
          child: Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.start, children: [
            Text('本批共 ${rep.items.length} 份文件。清理只影响已确认的 Windows 原件。'),
            Text('已清理 ${rep.deleted} · 保留 ${rep.retained} · 未知 ${rep.unknown}',
                key: const Key('cleanup-summary')),
            const SizedBox(height: 8),
            for (final it in rep.items) ...[
              Text('${it.name}：${it.result}${it.detail.isEmpty ? '' : '（${it.detail}）'}',
                  style: const TextStyle(fontSize: 13)),
              if (it.result == 'unknown' && !running)
                OutlinedButton(
                  key: Key('reconcile-${it.fileId}'),
                  onPressed: () => _reconcile(context, it),
                  child: const Text('核对原件状态'),
                ),
            ],
            if (rep.state=='kept') const Text('已选择永久保留，不会再自动清理。'),
            if (rep.unknown>0) const Text('存在结果不明的文件，核对后方可重试。'),
            if (running) const Text('正在核验或清理。停止后将保留未处理的原件。'),
            if (!terminal && !running && rep.unknown==0) ...[
              const SizedBox(height: 8),
              const Text('重试将重新核验，满足条件后删除剩余 Windows 原件。也可选择永久保留。',
                  style: TextStyle(fontSize: 13)),
            ],
          ]),
        ),
        actions: [
          if (running)
            TextButton(
              key: const Key('cleanup-stop'),
              onPressed: () async {
                await state.cleanupCancel(rep.batchId);
                if (context.mounted) Navigator.pop(context);
              },
              child: const Text('停止清理'),
            ),
          if (!terminal)
            TextButton(
              key: const Key('cleanup-keep'),
              onPressed: () async {
                await state.cleanupKeep(rep.batchId);
                if (context.mounted) Navigator.pop(context);
              },
              child: const Text('永久保留'),
            ),
          if (!terminal && !running && rep.unknown==0)
            FilledButton.tonal(
              key: const Key('cleanup-retry'),
              onPressed: () async {
                await state.cleanupRetry(rep.batchId);
                if (context.mounted) Navigator.pop(context);
              },
              child: const Text('重试清理'),
            ),
          TextButton(
            onPressed: () => Navigator.pop(context),
            child: const Text('关闭'),
          ),
        ],
      ),
    );
  }
}
