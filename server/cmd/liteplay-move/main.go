// Command liteplay-move 是 M20 Windows 发送端的当前用户模式 CLI。
// 阶段 C 提供绑定导入、一次性兑换、能力查询、只读目录浏览与仅复制上传
// （分块续传、暂停恢复、整批回执）；不含任何源删除能力（阶段 D 交付）。
// 输出不包含令牌、一次性秘密或本机绝对路径。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"liteplay/server/internal/moveproto"
	"liteplay/server/internal/movesource"
)

func defaultDataDir() string {
	if runtime.GOOS == "windows" {
		if base := os.Getenv("LOCALAPPDATA"); base != "" {
			return filepath.Join(base, "LitePlay", "move")
		}
	}
	if base := os.Getenv("XDG_DATA_HOME"); base != "" {
		return filepath.Join(base, "liteplay-move")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "share", "liteplay-move")
}

func usage() {
	fmt.Fprint(os.Stderr, `用法: liteplay-move [-data 目录] <命令>
命令:
  import <文件.lpmove>   导入一次性绑定文件（10 分钟内有效）
  enroll -alias 名称     兑换设备凭据（1 至 32 个字符）
  status                 查看绑定与目标卷能力
  dirs [-dir 引用] [-cursor 游标]  只读浏览授权目录
  copy -dir 引用 [-mbps N] 文件...  仅复制上传（不删除源文件）
  resume -batch 编号     从服务端权威进度续传已保存任务
  task -batch 编号       查询批次权威状态
  pause -batch 编号      暂停批次
  cancel -batch 编号     取消批次（保留已发布目标与源文件）
  forget                 清除本机绑定与凭据
`)
}

func main() {
	dataDir := defaultDataDir()
	// -data 必须出现在命令之前（见用法）。
	var rest []string
	args := os.Args[1:]
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-data" || a == "--data" {
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "-data 需要目录参数")
				os.Exit(2)
			}
			i++
			dataDir = args[i]
			continue
		}
		if strings.HasPrefix(a, "-data=") || strings.HasPrefix(a, "--data=") {
			dataDir = strings.SplitN(a, "=", 2)[1]
			continue
		}
		rest = append(rest, args[i:]...)
		break
	}
	if len(rest) == 0 {
		usage()
		os.Exit(2)
	}
	cmd := rest[0]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	var alias, dirID, cursor, batch string
	var mbps, chunk int
	fs.StringVar(&alias, "alias", "", "设备别名")
	fs.StringVar(&dirID, "dir", "", "目录引用")
	fs.StringVar(&cursor, "cursor", "", "分页游标")
	fs.StringVar(&batch, "batch", "", "批次编号")
	fs.IntVar(&mbps, "mbps", 0, "限速上限（Mbps，0 用服务端公布值）")
	fs.IntVar(&chunk, "chunk", 0, "分块字节数（0 用默认）")
	if err := fs.Parse(rest[1:]); err != nil {
		os.Exit(2)
	}
	if runtime.GOOS != "windows" {
		fmt.Fprintln(os.Stderr, "警告：非 Windows 平台，凭据不受 DPAPI 保护，仅供开发测试。")
	}
	if dataDir == "" {
		fmt.Fprintln(os.Stderr, "无法确定状态目录，请用 -data 指定")
		os.Exit(1)
	}
	e, err := movesource.New(dataDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "初始化失败：", err)
		os.Exit(1)
	}
	if err := run(e, cmd, fs.Args(), alias, dirID, cursor, batch, mbps, chunk); err != nil {
		fmt.Fprintln(os.Stderr, "错误：", err)
		os.Exit(1)
	}
}

func run(e *movesource.Engine, cmd string, pos []string, alias, dirID, cursor, batch string, mbps, chunk int) error {
	switch cmd {
	case "import":
		if len(pos) != 1 {
			return errors.New("请指定绑定文件路径")
		}
		raw, err := os.ReadFile(pos[0])
		if err != nil {
			return errors.New("无法读取绑定文件")
		}
		if len(raw) > moveproto.MaxBindingBytes {
			return errors.New("绑定文件超出大小限制")
		}
		st, err := e.ImportBinding(raw)
		if err != nil {
			return err
		}
		printBinding(st)
		fmt.Println("导入成功。请在有效期内执行 enroll 完成兑换。")
		return nil
	case "enroll":
		st, err := e.Enroll(alias)
		if err != nil {
			return err
		}
		fmt.Printf("兑换成功：设备 %s（%s），已登记。\n", st.DeviceAlias, shortID(st.DeviceID))
		return nil
	case "status":
		st, err := e.LoadBinding()
		if err != nil {
			return err
		}
		printBinding(st)
		if !st.Enrolled {
			fmt.Println("尚未兑换。")
			return nil
		}
		caps, err := e.Capabilities()
		if err != nil {
			return err
		}
		fmt.Printf("目标卷：%s（%s）\n", caps.VolumeAlias, shortID(caps.VolumeID))
		fmt.Printf("挂载代次：%s  剩余空间：%s\n", shortID(caps.MountEpoch), humanBytes(caps.FreeBytes))
		fmt.Printf("可写：%v  仅复制：%v  可搬移：%v\n", caps.Writable, caps.CanCopy, caps.CanMove)
		if !caps.CanMove {
			fmt.Println("搬移（含源删除）尚未开放，当前支持浏览与仅复制。")
		}
		return nil
	case "dirs":
		page, err := e.Dirs(dirID, cursor)
		if err != nil {
			return err
		}
		fmt.Print("路径：")
		for i, c := range page.Breadcrumb {
			if i > 0 {
				fmt.Print(" / ")
			}
			fmt.Print(c.Name)
		}
		fmt.Println()
		if len(page.Entries) == 0 {
			fmt.Println("（无子目录）")
		}
		for _, en := range page.Entries {
			fmt.Printf("  %s  [%s]\n", en.Name, en.DirID)
		}
		if page.NextCursor != "" {
			fmt.Println("下一页游标：", page.NextCursor)
		}
		return nil
	case "forget":
		if err := e.Forget(); err != nil {
			return err
		}
		fmt.Println("已清除本机绑定与凭据。")
		return nil
	case "copy":
		if dirID == "" || len(pos) == 0 {
			return errors.New("请指定 -dir 目标目录引用与至少一个源文件")
		}
		task, err := e.Prepare(pos, dirID)
		if err != nil {
			return err
		}
		if err := e.SaveTask(task); err != nil {
			return err
		}
		if err := e.Submit(task); err != nil {
			return err
		}
		// 批次编号需完整显示：resume/task/pause/cancel 都按它定位任务。
		fmt.Printf("批次 %s 已登记，%d 个文件，开始仅复制上传。\n", task.BatchID, len(task.Files))
		return runCopy(e, task, mbps, chunk)
	case "resume":
		if batch == "" {
			return errors.New("请指定 -batch 批次编号")
		}
		task, err := e.LoadTask(batch)
		if err != nil {
			return err
		}
		st, err := e.BatchStatus(batch)
		if err != nil {
			return err
		}
		if st.State == moveproto.StatePaused {
			if err := e.Resume(batch, st.Revision); err != nil {
				return err
			}
		}
		return runCopy(e, task, mbps, chunk)
	case "task":
		if batch == "" {
			return errors.New("请指定 -batch 批次编号")
		}
		st, err := e.BatchStatus(batch)
		if err != nil {
			return err
		}
		fmt.Printf("批次 %s  状态 %s  版本 %d  已发布 %d/%d\n",
			shortID(st.BatchID), st.State, st.Revision, st.Published, len(st.Files))
		for _, f := range st.Files {
			fmt.Printf("  %s  %s  %d/%d 字节\n", f.Name, f.State, f.DurableOffset, f.Size)
		}
		if st.Error != "" {
			fmt.Println("说明：", st.Error)
		}
		return nil
	case "pause", "cancel":
		if batch == "" {
			return errors.New("请指定 -batch 批次编号")
		}
		st, err := e.BatchStatus(batch)
		if err != nil {
			return err
		}
		if cmd == "pause" {
			err = e.Pause(batch, st.Revision)
		} else {
			err = e.Cancel(batch, st.Revision)
		}
		if err != nil {
			return err
		}
		fmt.Println("已提交", cmd, "。")
		return nil
	default:
		usage()
		return fmt.Errorf("未知命令 %q", cmd)
	}
}

func runCopy(e *movesource.Engine, task *movesource.Task, mbps, chunk int) error {
	opts := movesource.RunOptions{MaxMbps: mbps, ChunkBytes: chunk,
		Progress: func(name string, done, total int64) {
			fmt.Printf("  %s  %d/%d 字节\n", name, done, total)
		}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	go func() {
		<-sig
		cancel()
	}()
	rec, err := e.Run(ctx, task, opts)
	if err != nil {
		return err
	}
	fmt.Printf("整批提交完成：回执 %s，%d 个文件已发布并回读核验。源文件全部保留。\n",
		shortID(rec.ReceiptID), len(rec.Files))
	return nil
}

func printBinding(st *movesource.BindingState) {
	b := st.Binding
	fmt.Printf("实例：%s  端点：%s:%d\n", shortID(b.Instance), b.RelayHost, b.RelayPort)
	fmt.Printf("范围别名：%s  指纹：%s\n", b.Alias, b.Fingerprint)
	fmt.Printf("过期时间：%s\n", time.UnixMilli(b.Expires).Format("2006-01-02 15:04:05"))
	if st.Enrolled {
		fmt.Printf("已兑换：设备 %s（%s）\n", st.DeviceAlias, shortID(st.DeviceID))
	} else {
		fmt.Println("未兑换。")
	}
}

// shortID 只显示标识前 8 位，避免整段标识进入终端历史。
func shortID(id string) string {
	if len(id) > 8 {
		return id[:8] + "…"
	}
	return id
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
