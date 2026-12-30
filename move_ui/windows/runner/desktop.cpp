// Flutter runs on the app's UI thread. Go owns the transfer engine and the
// process lifetime. Closing this window keeps the tray and the engine alive.
#include <windows.h>
#include <shellapi.h>
#include <flutter/dart_project.h>

#include "flutter_window.h"
#include "resource.h"

namespace {
constexpr UINT kTray = WM_APP + 301;
constexpr UINT kShow = WM_APP + 302;
constexpr UINT kOpen = 1001;
constexpr UINT kExit = 1002;

class MoveDesktopWindow final : public FlutterWindow {
 public:
  explicit MoveDesktopWindow(const flutter::DartProject& project) : FlutterWindow(project) {}
  ~MoveDesktopWindow() override { RemoveTray(); }

 protected:
  bool OnCreate() override {
    if (!FlutterWindow::OnCreate()) return false;
    AddTray(GetHandle());
    return true;
  }
  void OnDestroy() override {
    RemoveTray();
    FlutterWindow::OnDestroy();
  }
  LRESULT MessageHandler(HWND hwnd, UINT message, WPARAM wp, LPARAM lp) noexcept override {
    if (message == taskbar_created_ && taskbar_created_) {
      tray_ = false;
      AddTray(hwnd);
      if (!tray_) Restore(hwnd);
      return 0;
    }
    switch (message) {
      case kShow:
        Restore(hwnd);
        return 0;
      case WM_CLOSE:
        if (tray_) {
          NotifyTray();
          ShowWindow(hwnd, SW_HIDE);
          if (!notified_) {
            icon_.uFlags = NIF_INFO;
            wcscpy_s(icon_.szInfoTitle, L"LitePlay");
            wcscpy_s(icon_.szInfo, L"播放已暂停，配对和传输会继续。点击托盘图标重新打开，右键可退出。");
            icon_.dwInfoFlags = NIIF_INFO | NIIF_NOSOUND;
            notified_ = Shell_NotifyIconW(NIM_MODIFY, &icon_) != FALSE;
          }
        } else {
          Quit(hwnd);
        }
        return 0;
      case kTray:
        if (lp == WM_LBUTTONUP || lp == WM_LBUTTONDBLCLK || lp == NIN_BALLOONUSERCLICK) {
          Restore(hwnd);
        } else if (lp == WM_RBUTTONUP || lp == WM_CONTEXTMENU) {
          POINT pt{};
          GetCursorPos(&pt);
          HMENU menu = CreatePopupMenu();
          AppendMenuW(menu, MF_STRING, kOpen, L"打开 LitePlay");
          AppendMenuW(menu, MF_SEPARATOR, 0, nullptr);
          AppendMenuW(menu, MF_STRING, kExit, L"退出应用");
          SetForegroundWindow(hwnd);
          const UINT chosen = TrackPopupMenu(menu, TPM_RIGHTBUTTON | TPM_RETURNCMD,
                                            pt.x, pt.y, 0, hwnd, nullptr);
          DestroyMenu(menu);
          PostMessageW(hwnd, WM_NULL, 0, 0);
          if (chosen == kOpen) Restore(hwnd);
          if (chosen == kExit) Quit(hwnd);
        }
        return 0;
      case WM_COMMAND:
        if (LOWORD(wp)==kExit && lp==0) {
          Quit(hwnd);
          return 0;
        }
        break;
    }
    return FlutterWindow::MessageHandler(hwnd, message, wp, lp);
  }

 private:
  void Restore(HWND hwnd) {
    ShowWindow(hwnd, IsIconic(hwnd) ? SW_RESTORE : SW_SHOW);
    SetForegroundWindow(hwnd);
  }
  void Quit(HWND hwnd) {
    Restore(hwnd);
    if (MessageBoxW(hwnd, L"退出后配对码将失效，进行中的传输会停止。下次打开可查看任务。确定退出？",
                    L"退出 LitePlay", MB_YESNO | MB_ICONQUESTION | MB_DEFBUTTON2) == IDYES) {
      DestroyWindow(hwnd);
    }
  }
  void AddTray(HWND hwnd) {
    icon_ = {};
    icon_.cbSize = sizeof(icon_);
    icon_.hWnd = hwnd;
    icon_.uID = 1;
    icon_.uFlags = NIF_ICON | NIF_MESSAGE | NIF_TIP;
    icon_.uCallbackMessage = kTray;
    icon_.hIcon = LoadIconW(GetModuleHandleW(nullptr), MAKEINTRESOURCEW(IDI_APP_ICON));
    wcscpy_s(icon_.szTip, L"LitePlay · 单击打开，右键退出");
    tray_ = Shell_NotifyIconW(NIM_ADD, &icon_) != FALSE;
  }
  void RemoveTray() {
    if (tray_) Shell_NotifyIconW(NIM_DELETE, &icon_);
    tray_ = false;
  }
  const UINT taskbar_created_ = RegisterWindowMessageW(L"TaskbarCreated");
  NOTIFYICONDATAW icon_{};
  bool tray_ = false;
  bool notified_ = false;
};
}  // namespace

extern "C" __declspec(dllexport) int WINAPI RunMove(const wchar_t* assets, DeviceCallback device) {
  device_callback = device;
  if (FAILED(CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED))) return 1;
  int result = 1;
  {
    flutter::DartProject project(assets);
    project.set_dart_entrypoint_arguments({"--integrated"});
    MoveDesktopWindow window(project);
    if (window.Create(L"LitePlay", {30, 30}, {1100, 695})) {
      window.SetQuitOnClose(true);
      MSG msg{};
      while (GetMessageW(&msg, nullptr, 0, 0) > 0) {
        TranslateMessage(&msg);
        DispatchMessageW(&msg);
      }
      result = 0;
    }
  }
  CoUninitialize();
  return result;
}
