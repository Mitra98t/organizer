package io.github.mitra98t.organizer

// What the app's Rust side (src/mobile.rs) needs from Android and Tauri does not give:
//   - the webview's cookie of the device (approved devices): wry cannot set cookies on Android, CookieManager can;
//   - the device's secret, kept encrypted with a key of the Android Keystore (it never leaves the secure hardware,
//     where there is one), in the app's private preferences: lost with the app's data, like the cookie, but not
//     readable by a backup or another app;
//   - the system installer for an update's APK (REQUEST_INSTALL_PACKAGES, through the FileProvider).
// Called from Rust only (PluginHandle::run_mobile_plugin): the server's page cannot reach these commands.

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import android.webkit.CookieManager
import androidx.core.content.FileProvider
import app.tauri.annotation.Command
import app.tauri.annotation.InvokeArg
import app.tauri.annotation.TauriPlugin
import app.tauri.plugin.Invoke
import app.tauri.plugin.JSObject
import app.tauri.plugin.Plugin
import java.io.File
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

@InvokeArg
class CookieArgs {
  lateinit var url: String
  lateinit var name: String
  var line: String? = null // the whole Set-Cookie line, to set it
}

@InvokeArg
class SecretArgs {
  lateinit var key: String
  var value: String? = null
}

@InvokeArg
class ApkArgs {
  lateinit var path: String
}

@TauriPlugin
class OrganizerPlugin(private val activity: Activity) : Plugin(activity) {
  private val prefs by lazy { activity.getSharedPreferences(PREFS, Context.MODE_PRIVATE) }

  // ---------- the webview's cookies ----------

  @Command
  fun getCookie(invoke: Invoke) {
    val args = invoke.parseArgs(CookieArgs::class.java)
    // "a=1; dev=SECRET": every cookie the webview would send to the URL, HttpOnly ones too.
    val value = CookieManager.getInstance().getCookie(args.url)
      ?.split(";")
      ?.map { it.trim() }
      ?.firstOrNull { it.startsWith(args.name + "=") }
      ?.substringAfter("=")
      ?.takeIf { it.isNotEmpty() }
    invoke.resolve(JSObject().apply { if (value != null) put("value", value) })
  }

  @Command
  fun setCookie(invoke: Invoke) {
    val args = invoke.parseArgs(CookieArgs::class.java)
    val line = args.line ?: return invoke.reject("no cookie")
    // On the UI thread: CookieManager answers through its looper.
    activity.runOnUiThread {
      val cookies = CookieManager.getInstance()
      cookies.setCookie(args.url, line) { ok ->
        // Written to disk now: the app may be closed before the webview would do it.
        cookies.flush()
        if (ok) invoke.resolve() else invoke.reject("the cookie was refused")
      }
    }
  }

  // ---------- secrets, encrypted with a key of the Android Keystore ----------

  private fun key(): SecretKey {
    val store = KeyStore.getInstance(KEYSTORE).apply { load(null) }
    (store.getEntry(KEY_ALIAS, null) as? KeyStore.SecretKeyEntry)?.let { return it.secretKey }
    val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, KEYSTORE)
    gen.init(
      KeyGenParameterSpec.Builder(KEY_ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
        .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
        .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
        .setKeySize(256)
        .build()
    )
    return gen.generateKey()
  }

  @Command
  fun secretGet(invoke: Invoke) {
    val args = invoke.parseArgs(SecretArgs::class.java)
    val stored = prefs.getString(args.key, null) ?: return invoke.resolve(JSObject())
    try {
      val bytes = Base64.decode(stored, Base64.NO_WRAP)
      val cipher = Cipher.getInstance(TRANSFORMATION)
      cipher.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, bytes, 0, IV_SIZE))
      val plain = cipher.doFinal(bytes, IV_SIZE, bytes.size - IV_SIZE)
      invoke.resolve(JSObject().put("value", String(plain, Charsets.UTF_8)))
    } catch (e: Exception) {
      // The key is gone (the lock screen was removed on some phones, a restore on another phone): the secret
      // cannot come back. The app starts as a new device.
      prefs.edit().remove(args.key).apply()
      invoke.resolve(JSObject())
    }
  }

  @Command
  fun secretSet(invoke: Invoke) {
    val args = invoke.parseArgs(SecretArgs::class.java)
    val value = args.value ?: return invoke.reject("no value")
    try {
      val cipher = Cipher.getInstance(TRANSFORMATION)
      cipher.init(Cipher.ENCRYPT_MODE, key())
      val iv = cipher.iv
      val sealed = iv + cipher.doFinal(value.toByteArray(Charsets.UTF_8))
      prefs.edit().putString(args.key, Base64.encodeToString(sealed, Base64.NO_WRAP)).apply()
      invoke.resolve()
    } catch (e: Exception) {
      invoke.reject(e.message ?: e.toString())
    }
  }

  @Command
  fun secretDelete(invoke: Invoke) {
    val args = invoke.parseArgs(SecretArgs::class.java)
    prefs.edit().remove(args.key).apply()
    invoke.resolve()
  }

  // ---------- updates ----------

  // Where Rust downloads the update: the app's cache folder, which the FileProvider shares (res/xml/file_paths.xml).
  @Command
  fun cacheDir(invoke: Invoke) {
    invoke.resolve(JSObject().put("path", activity.cacheDir.absolutePath))
  }

  // Opens the system installer on the APK. Android asks the person to confirm; the first time it asks to allow
  // Organizer to install apps (Settings opens on that switch, then Update again).
  @Command
  fun installApk(invoke: Invoke) {
    val args = invoke.parseArgs(ApkArgs::class.java)
    val file = File(args.path).canonicalFile
    if (!file.path.startsWith(activity.cacheDir.canonicalPath + File.separator) || !file.isFile) {
      return invoke.reject("not an update of the app")
    }
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O && !activity.packageManager.canRequestPackageInstalls()) {
      activity.startActivity(
        Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:" + activity.packageName))
      )
      return invoke.resolve(JSObject().put("opened", "permission"))
    }
    val uri = FileProvider.getUriForFile(activity, activity.packageName + ".fileprovider", file)
    val intent = Intent(Intent.ACTION_VIEW)
      .setDataAndType(uri, "application/vnd.android.package-archive")
      .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
    activity.startActivity(intent)
    invoke.resolve(JSObject().put("opened", "installer"))
  }

  companion object {
    private const val PREFS = "organizer-device"
    private const val KEYSTORE = "AndroidKeyStore"
    private const val KEY_ALIAS = "organizer-device"
    private const val TRANSFORMATION = "AES/GCM/NoPadding"
    private const val IV_SIZE = 12
  }
}
