package dev.liteplay.liteplay

import io.flutter.embedding.android.FlutterActivity
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodChannel
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

class MainActivity : FlutterActivity() {
    private val alias = "liteplay-device-v1"
    private val prefs by lazy { getSharedPreferences("liteplay", MODE_PRIVATE) }

    private fun key(): SecretKey {
        val store = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        (store.getKey(alias, null) as? SecretKey)?.let { return it }
        val generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
        generator.init(KeyGenParameterSpec.Builder(alias,
            KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setKeySize(256).build())
        return generator.generateKey()
    }

    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        MethodChannel(flutterEngine.dartExecutor.binaryMessenger, "liteplay/device")
            .setMethodCallHandler { call, result ->
                try {
                    when (call.method) {
                        "write" -> {
                            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
                            cipher.init(Cipher.ENCRYPT_MODE, key())
                            val encrypted = cipher.doFinal((call.arguments as String).toByteArray())
                            check(prefs.edit()
                                .putString("iv", Base64.encodeToString(cipher.iv, Base64.NO_WRAP))
                                .putString("value", Base64.encodeToString(encrypted, Base64.NO_WRAP)).commit())
                            result.success(null)
                        }
                        "read" -> {
                            val value = prefs.getString("value", null)
                            if (value == null) {
                                result.success(null)
                            } else {
                                val iv = Base64.decode(prefs.getString("iv", ""), Base64.NO_WRAP)
                                val cipher = Cipher.getInstance("AES/GCM/NoPadding")
                                cipher.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, iv))
                                result.success(String(cipher.doFinal(Base64.decode(value, Base64.NO_WRAP)), Charsets.UTF_8))
                            }
                        }
                        "forget" -> {
                            check(prefs.edit().remove("iv").remove("value").commit())
                            result.success(null)
                        }
                        "rewind" -> {
                            if (call.arguments != null) {
                                prefs.edit().putBoolean("rewind", call.arguments as Boolean).apply()
                            }
                            result.success(prefs.getBoolean("rewind", true))
                        }
                        else -> result.notImplemented()
                    }
                } catch (_: Exception) {
                    result.error("storage", "无法读写设备凭据", null)
                }
            }
    }
}
