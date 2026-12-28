import Cocoa
import FlutterMacOS
import Security

class MainFlutterWindow: NSWindow {
  override func awakeFromNib() {
    let flutterViewController = FlutterViewController()
    let windowFrame = self.frame
    self.contentViewController = flutterViewController
    self.setFrame(windowFrame, display: true)

    RegisterGeneratedPlugins(registry: flutterViewController)
    contentMinSize = NSSize(width: 760, height: 480)
    let device = FlutterMethodChannel(
      name: "liteplay/device", binaryMessenger: flutterViewController.engine.binaryMessenger)
    device.setMethodCallHandler(DeviceSettings.handle)

    super.awakeFromNib()
  }
}

// 只在钥匙串保存局域网服务器地址和凭据。UserDefaults 仅保存播放选项。
private enum DeviceSettings {
  static func handle(_ call: FlutterMethodCall, result: @escaping FlutterResult) {
    let query: [String: Any] = [
      kSecClass as String: kSecClassGenericPassword,
      kSecAttrService as String: "dev.liteplay.liteplay.device",
      kSecAttrAccount as String: "paired-server"
    ]
    let failure = FlutterError(code: "credential_error", message: "无法访问钥匙串", details: nil)
    switch call.method {
    case "read":
      var search = query
      search[kSecReturnData as String] = true
      search[kSecMatchLimit as String] = kSecMatchLimitOne
      var value: CFTypeRef?
      let status = SecItemCopyMatching(search as CFDictionary, &value)
      if status == errSecItemNotFound {
        result(nil)
      } else if status == errSecSuccess, let data = value as? Data,
                let text = String(data: data, encoding: .utf8) {
        result(text)
      } else {
        result(failure)
      }
    case "write":
      guard let text = call.arguments as? String else { result(failure); return }
      let update = [kSecValueData as String: Data(text.utf8)]
      var status = SecItemUpdate(query as CFDictionary, update as CFDictionary)
      if status == errSecItemNotFound {
        var item = query
        item[kSecValueData as String] = Data(text.utf8)
        status = SecItemAdd(item as CFDictionary, nil)
      }
      result(status == errSecSuccess ? nil : failure)
    case "forget":
      let status = SecItemDelete(query as CFDictionary)
      result(status == errSecSuccess || status == errSecItemNotFound ? nil : failure)
    case "rewind":
      let prefs = UserDefaults.standard
      if let enabled = call.arguments as? Bool { prefs.set(enabled, forKey: "rewind") }
      result(prefs.object(forKey: "rewind") as? Bool ?? true)
    default:
      result(FlutterMethodNotImplemented)
    }
  }
}
