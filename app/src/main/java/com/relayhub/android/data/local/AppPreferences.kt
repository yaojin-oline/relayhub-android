package com.relayhub.android.data.local

import android.content.Context
import android.content.SharedPreferences

enum class EngineMode {
    EMBEDDED,
    REMOTE
}

class AppPreferences(context: Context) {
    private val prefs: SharedPreferences =
        context.getSharedPreferences("relayhub_android_prefs", Context.MODE_PRIVATE)

    var engineMode: EngineMode
        get() = when (prefs.getString("engine_mode", EngineMode.EMBEDDED.name)) {
            EngineMode.REMOTE.name -> EngineMode.REMOTE
            else -> EngineMode.EMBEDDED
        }
        set(value) = prefs.edit().putString("engine_mode", value.name).apply()

    var remoteUrl: String
        get() = prefs.getString("remote_url", "http://192.168.1.100:8787") ?: "http://192.168.1.100:8787"
        set(value) = prefs.edit().putString("remote_url", value.trim()).apply()

    var remoteBasicAuth: String
        get() = prefs.getString("remote_basic_auth", "") ?: ""
        set(value) = prefs.edit().putString("remote_basic_auth", value.trim()).apply()

    var darkTheme: Boolean
        get() = prefs.getBoolean("dark_theme", true)
        set(value) = prefs.edit().putBoolean("dark_theme", value).apply()
}
