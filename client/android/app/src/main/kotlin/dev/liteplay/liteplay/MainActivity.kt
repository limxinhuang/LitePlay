package dev.liteplay.liteplay

import io.flutter.embedding.android.FlutterActivity
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import android.content.pm.ActivityInfo
import android.content.pm.PackageManager
import android.content.res.Configuration
import android.provider.Settings
import android.media.AudioManager
import android.os.Build
import kotlin.math.roundToInt
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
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

    private var fullscreen = false
    private var previousOrientation = ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED
    private var previousBrightness: Float? = null

    private fun updateBars() {
        val bars = WindowCompat.getInsetsController(window, window.decorView)
        if (fullscreen) {
            bars.systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
            bars.hide(WindowInsetsCompat.Type.systemBars())
        } else {
            bars.systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_DEFAULT
            bars.show(WindowInsetsCompat.Type.systemBars())
        }
    }

    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        if (hasFocus && fullscreen) updateBars()
    }

    private fun showFullscreen(enabled: Boolean) {
        if (fullscreen == enabled) return
        if (enabled) previousOrientation = requestedOrientation
        fullscreen = enabled
        requestedOrientation = if (enabled) ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
            else previousOrientation
        updateBars()
    }

    private val audio by lazy { getSystemService(AUDIO_SERVICE) as AudioManager }
    private var volumeOrigin: Int? = null

    // 同一通道按顺序处理。空参数开始一次新手势，后续偏移全部相对按下时的档位。
    private fun mediaVolume(delta: Double?): Double {
        if (delta == null) volumeOrigin = null
        val stream = AudioManager.STREAM_MUSIC
        val min = if (Build.VERSION.SDK_INT >= 28) audio.getStreamMinVolume(stream) else 0
        val max = audio.getStreamMaxVolume(stream)
        check(!audio.isVolumeFixed && max > min)
        val current = audio.getStreamVolume(stream)
        if (delta == null) {
            volumeOrigin = current
        } else {
            val start = checkNotNull(volumeOrigin)
            val target = (start + delta * (max - min)).roundToInt().coerceIn(min, max)
            if (target != current) audio.setStreamVolume(stream, target, 0)
        }
        // 尊重系统音量限制，界面以系统回读值为准。
        val actual = if (delta == null) current else audio.getStreamVolume(stream)
        return ((actual - min).toDouble() / (max - min)).coerceIn(0.0, 1.0)
    }

    private fun brightness(): Double {
        val value = window.attributes.screenBrightness
        if (value >= 0) return value.toDouble()
        return (Settings.System.getInt(contentResolver, Settings.System.SCREEN_BRIGHTNESS, 128)
            / 255.0).coerceIn(0.0, 1.0)
    }

    // 只覆盖当前 Activity，离开播放器时还原原值（包括跟随系统的 -1）。
    private fun setBrightness(level: Double?) {
        val params = window.attributes
        if (level == null) {
            params.screenBrightness = previousBrightness ?: return
            previousBrightness = null
        } else {
            if (previousBrightness == null) previousBrightness = params.screenBrightness
            params.screenBrightness = level.coerceIn(0.05, 1.0).toFloat()
        }
        window.attributes = params
    }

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
                        "television" -> result.success(
                            (resources.configuration.uiMode and Configuration.UI_MODE_TYPE_MASK) ==
                                Configuration.UI_MODE_TYPE_TELEVISION ||
                                packageManager.hasSystemFeature(PackageManager.FEATURE_LEANBACK) ||
                                !packageManager.hasSystemFeature(PackageManager.FEATURE_TOUCHSCREEN)
                        )
                        "fullscreen" -> {
                            showFullscreen(call.arguments as Boolean)
                            result.success(null)
                        }
                        "mediaVolume" -> result.success(mediaVolume(call.arguments as Double?))
                        "brightness" -> result.success(brightness())
                        "setBrightness" -> {
                            setBrightness(call.arguments as Double?)
                            result.success(null)
                        }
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
                    result.error("device", "无法完成设备操作", null)
                }
            }
    }
}
