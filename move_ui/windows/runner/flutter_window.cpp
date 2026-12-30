#include "flutter_window.h"

#include <optional>
#ifdef LITEPLAY_INTEGRATED
#include <flutter/method_channel.h>
#include <flutter/standard_method_codec.h>
#include <vector>
#endif

#include "flutter/generated_plugin_registrant.h"

FlutterWindow::FlutterWindow(const flutter::DartProject& project)
    : project_(project) {}

FlutterWindow::~FlutterWindow() {}

bool FlutterWindow::OnCreate() {
  if (!Win32Window::OnCreate()) {
    return false;
  }

  RECT frame = GetClientArea();

  // The size here must match the window dimensions to avoid unnecessary surface
  // creation / destruction in the startup path.
  flutter_controller_ = std::make_unique<flutter::FlutterViewController>(
      frame.right - frame.left, frame.bottom - frame.top, project_);
  // Ensure that basic setup of the controller was successful.
  if (!flutter_controller_->engine() || !flutter_controller_->view()) {
    return false;
  }
  RegisterPlugins(flutter_controller_->engine());
#ifdef LITEPLAY_INTEGRATED
  using Value = flutter::EncodableValue;
  flutter::MethodChannel<Value> device(flutter_controller_->engine()->messenger(),
      "liteplay/desktop", &flutter::StandardMethodCodec::GetInstance());
  device.SetMethodCallHandler([](const auto& call, auto result) {
    auto arg = call.arguments() ? std::get_if<std::string>(call.arguments()) : nullptr;
    std::vector<char> buffer(32768);
    const auto length = device_callback(call.method_name().c_str(), arg ? arg->c_str() : "",
                                        buffer.data(), buffer.size());
    if (!length) {
      result->Error("device", "Unable to complete device operation");
      return;
    }
    result->Success(Value(std::string(buffer.data(), length - 1)));
  });
#endif
  SetChildContent(flutter_controller_->view()->GetNativeWindow());

  flutter_controller_->engine()->SetNextFrameCallback([&]() {
    this->Show();
  });

  // Flutter can complete the first frame before the "show window" callback is
  // registered. The following call ensures a frame is pending to ensure the
  // window is shown. It is a no-op if the first frame hasn't completed yet.
  flutter_controller_->ForceRedraw();

  return true;
}

#ifdef LITEPLAY_INTEGRATED
void FlutterWindow::NotifyTray() {
  if (!flutter_controller_) return;
  flutter::MethodChannel<flutter::EncodableValue> tray(
      flutter_controller_->engine()->messenger(), "liteplay/tray",
      &flutter::StandardMethodCodec::GetInstance());
  tray.InvokeMethod("hide", nullptr);
}
#endif

void FlutterWindow::OnDestroy() {
  if (flutter_controller_) {
    flutter_controller_ = nullptr;
  }

  Win32Window::OnDestroy();
}

LRESULT
FlutterWindow::MessageHandler(HWND hwnd, UINT const message,
                              WPARAM const wparam,
                              LPARAM const lparam) noexcept {
  // Give Flutter, including plugins, an opportunity to handle window messages.
  if (flutter_controller_) {
    std::optional<LRESULT> result =
        flutter_controller_->HandleTopLevelWindowProc(hwnd, message, wparam,
                                                      lparam);
    if (result) {
      return *result;
    }
  }

  switch (message) {
    case WM_FONTCHANGE:
      flutter_controller_->engine()->ReloadSystemFonts();
      break;
  }

  return Win32Window::MessageHandler(hwnd, message, wparam, lparam);
}
