// Copied alongside cmd/liteplay-move/main.go by build-portable.ps1.
package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"liteplay/server/internal/movehost"
	"liteplay/server/internal/movesource"
)

//go:embed runtime.zip
var payload []byte

func init() { desktopMain = launch }

func wide(s string) *uint16 { return windows.StringToUTF16Ptr(s) }
func alert(msg string) {
	windows.MessageBox(0, wide(msg), wide("LitePlay"), windows.MB_ICONERROR)
}

func launch() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dir := defaultDataDir()
	if !filepath.IsAbs(dir) {
		alert("未找到本机应用数据目录。")
		return
	}
	mutex, err := windows.CreateMutex(nil, false, wide(`Local\LitePlayMoveDesktop-`+filepath.Base(movehost.PipeName(dir))))
	if mutex != 0 {
		defer windows.CloseHandle(mutex)
	}
	if err == windows.ERROR_ALREADY_EXISTS {
		u := windows.NewLazySystemDLL("user32.dll")
		find := u.NewProc("FindWindowW")
		cls := wide("LitePlayMoveDesktop")
		for i := 0; i < 80; i++ {
			hwnd, _, _ := find.Call(uintptr(unsafe.Pointer(cls)), 0)
			if hwnd != 0 {
				u.NewProc("PostMessageW").Call(hwnd, 0x8000+302, 0, 0)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		alert("应用正在启动或退出，请稍后再试。")
		return
	}
	if err != nil {
		alert("无法检查应用状态。")
		return
	}
	if windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32) != nil {
		alert("无法初始化系统组件。")
		return
	}
	base, err := prepareView(filepath.Join(filepath.Dir(dir), "move-runtime"))
	if err != nil {
		alert("无法准备界面缓存，请检查可用空间和当前用户的写入权限。")
		return
	}
	dll, err := windows.LoadLibraryEx(filepath.Join(base, "move_view.dll"), 0, windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		alert("界面组件未能加载，请重新下载完整应用。")
		return
	}
	entry, err := windows.GetProcAddress(dll, "RunMove")
	if err != nil {
		alert("界面版本不匹配。")
		return
	}
	sid, err := movehost.CurrentSID()
	if err != nil {
		alert("无法识别当前 Windows 用户。")
		return
	}
	engine, err := movesource.New(dir)
	if err != nil {
		alert("无法打开传输记录。")
		return
	}
	runner, err := prepareRunner(engine, dir, "user", sid, "")
	if err != nil {
		alert("无法打开传输后台。若旧版还在运行，请等任务完成后关闭旧版后台窗口，再打开本应用。")
		return
	}
	runner.Start()
	defer runner.Stop()
	assets := wide(filepath.Join(base, "data"))
	player := &playerDevice{path: filepath.Join(filepath.Dir(dir), "playback.dpapi"), host: runner.Host}
	defer player.stop()
	result, _, _ := syscall.SyscallN(entry, uintptr(unsafe.Pointer(assets)), windows.NewCallback(player.call))
	runtime.KeepAlive(assets)
	if result != 0 {
		alert("无法创建应用窗口。")
	}
}

// Only unpack the UI, never an executable host or a user credential. Reuse
// content-addressed assets after checking them against the embedded archive.
func prepareView(root string) (string, error) {
	z, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		return "", err
	}
	dst := filepath.Join(root, fmt.Sprintf("%x", sha256.Sum256(payload))[:24])
	if err = os.MkdirAll(dst, 0700); err != nil {
		return "", err
	}
	d, err := os.OpenRoot(dst)
	if err != nil {
		return "", err
	}
	defer d.Close()
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name, err := filepath.Localize(f.Name)
		if err != nil || !f.Mode().IsRegular() || f.UncompressedSize64 > 128<<20 {
			return "", os.ErrInvalid
		}
		if err = d.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return "", err
		}
		r, err := f.Open()
		if err != nil {
			return "", err
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			return "", err
		}
		if st, err := d.Lstat(name); err == nil {
			if !st.Mode().IsRegular() {
				return "", os.ErrInvalid
			}
			if st.Size() == int64(len(data)) {
				if old, err := d.ReadFile(name); err == nil && bytes.Equal(old, data) {
					continue
				}
			}
		} else if !os.IsNotExist(err) {
			return "", err
		}
		temp := fmt.Sprintf("%s.%d.new", name, time.Now().UnixNano())
		out, err := d.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return "", err
		}
		_, err = out.Write(data)
		cerr := out.Close()
		if err == nil {
			err = cerr
		}
		if err == nil {
			err = d.Rename(temp, name)
		}
		if err != nil {
			d.Remove(temp)
			return "", err
		}
	}
	return dst, nil
}
