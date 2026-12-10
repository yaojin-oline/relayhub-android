package com.relayhub.android.service

import android.content.Context
import android.util.LruCache
import com.relayhub.android.data.local.AppPreferences
import com.relayhub.android.data.local.EngineMode
import com.relayhub.android.data.remote.ApiClient
import com.relayhub.core.mobile.Engine
import com.relayhub.core.mobile.Mobile
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.withContext
import java.io.File
import java.net.HttpURLConnection
import java.net.URL

data class EngineStatus(
    val mode: EngineMode = EngineMode.EMBEDDED,
    val ready: Boolean = false,
    val message: String = "正在初始化本地核心..."
)

/**
 * 进程内直连 Go 后端管理器（通过 gomobile JNI 直接调用内存函数）。
 * 零 HTTP 服务、零端口监听、零子进程拉起、零前台服务常驻通知。
 */
object CoreEngineManager {
    private val _status = MutableStateFlow(EngineStatus())
    val status: StateFlow<EngineStatus> = _status.asStateFlow()

    @Volatile
    private var engine: Engine? = null

    @Volatile
    private var activeMode: EngineMode = EngineMode.EMBEDDED

    private val avatarCache = LruCache<Long, ByteArray>(128)

    fun currentMode(): EngineMode = activeMode

    fun requireEngine(): Engine {
        return engine ?: throw IllegalStateException("本地 Go 核心尚未初始化")
    }

    fun getAvatarBytesCached(siteId: Long): ByteArray? {
        if (siteId <= 0L || activeMode != EngineMode.EMBEDDED) return null
        avatarCache.get(siteId)?.let { return it }
        val eng = engine ?: return null
        return try {
            val bytes = eng.getAvatarBytes(siteId)
            if (bytes != null && bytes.isNotEmpty()) {
                avatarCache.put(siteId, bytes)
                bytes
            } else {
                null
            }
        } catch (_: Exception) {
            null
        }
    }

    suspend fun ensureStarted(context: Context, prefs: AppPreferences): EngineStatus =
        withContext(Dispatchers.IO) {
            activeMode = prefs.engineMode
            if (prefs.engineMode == EngineMode.REMOTE) {
                closeEmbedded()
                val url = prefs.remoteUrl
                ApiClient.configure(url, prefs.remoteBasicAuth)
                val ok = probeRemoteHealth(url)
                val next = EngineStatus(
                    mode = EngineMode.REMOTE,
                    ready = ok,
                    message = if (ok) "已连接远程 RelayHub 服务" else "无法连接远程服务：$url"
                )
                _status.value = next
                return@withContext next
            }

            // Embedded in-process JNI mode (zero HTTP server!)
            if (engine != null) {
                val ready = EngineStatus(
                    mode = EngineMode.EMBEDDED,
                    ready = true,
                    message = "进程内 Go 核心直连运行中（零端口 / JNI 直调）"
                )
                _status.value = ready
                return@withContext ready
            }

            try {
                val dataDir = File(context.filesDir, "relayhub_data").apply { mkdirs() }
                val instance = Mobile.newEngine(dataDir.absolutePath)
                engine = instance
                val ready = EngineStatus(
                    mode = EngineMode.EMBEDDED,
                    ready = true,
                    message = "进程内 Go 核心直连运行中（零端口 / JNI 直调）"
                )
                _status.value = ready
                ready
            } catch (e: Throwable) {
                val err = EngineStatus(
                    mode = EngineMode.EMBEDDED,
                    ready = false,
                    message = "初始化本地 Go 核心失败：${e.message}"
                )
                _status.value = err
                err
            }
        }

    fun closeEmbedded() {
        try {
            engine?.close()
        } catch (_: Exception) {
        } finally {
            engine = null
            avatarCache.evictAll()
        }
    }

    private fun probeRemoteHealth(baseUrl: String): Boolean {
        return try {
            val url = URL("${baseUrl.trimEnd('/')}/api/health")
            val conn = (url.openConnection() as HttpURLConnection).apply {
                connectTimeout = 2000
                readTimeout = 2000
                requestMethod = "GET"
            }
            val code = conn.responseCode
            conn.disconnect()
            code in 200..299
        } catch (_: Exception) {
            false
        }
    }
}
