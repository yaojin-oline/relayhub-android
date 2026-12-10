package com.relayhub.android.service

import android.content.Context
import android.util.Log
import com.relayhub.android.data.local.AppPreferences
import com.relayhub.android.data.local.EngineMode
import com.relayhub.android.data.remote.ApiClient
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.withContext
import java.io.File
import java.net.HttpURLConnection
import java.net.URL

data class EngineStatus(
    val mode: EngineMode = EngineMode.EMBEDDED,
    val running: Boolean = false,
    val ready: Boolean = false,
    val endpoint: String = "http://127.0.0.1:8787",
    val message: String = "等待启动核心引擎"
)

object CoreEngineManager {
    private const val TAG = "RelayHubCore"

    private val _status = MutableStateFlow(EngineStatus())
    val status: StateFlow<EngineStatus> = _status.asStateFlow()

    @Volatile
    private var process: Process? = null

    suspend fun ensureStarted(context: Context, prefs: AppPreferences): EngineStatus =
        withContext(Dispatchers.IO) {
            if (prefs.engineMode == EngineMode.REMOTE) {
                stopEmbedded()
                val url = prefs.remoteUrl
                ApiClient.configure(url, prefs.remoteBasicAuth)
                val ok = probeHealth(url)
                val next = EngineStatus(
                    mode = EngineMode.REMOTE,
                    running = ok,
                    ready = ok,
                    endpoint = url,
                    message = if (ok) "已连接远程 RelayHub 服务" else "无法连接远程服务：$url"
                )
                _status.value = next
                return@withContext next
            }

            // Embedded local pure-Go core mode
            val nativeLib = File(context.applicationInfo.nativeLibraryDir, "librelayhub.so")
            val dataDir = File(context.filesDir, "relayhub_data").apply { mkdirs() }
            val portFile = File(context.filesDir, "relayhub_port.txt")

            if (process?.isAlive == true && portFile.exists()) {
                val url = portFile.readText().trim().ifEmpty { "http://127.0.0.1:8787" }
                ApiClient.configure(url)
                if (probeHealth(url)) {
                    val readyState = EngineStatus(
                        mode = EngineMode.EMBEDDED,
                        running = true,
                        ready = true,
                        endpoint = url,
                        message = "本地 Go 核心运行中 ($url)"
                    )
                    _status.value = readyState
                    return@withContext readyState
                }
            }

            if (!nativeLib.exists()) {
                val fallbackUrl = "http://127.0.0.1:8787"
                ApiClient.configure(fallbackUrl)
                val externalLocal = probeHealth(fallbackUrl)
                val msg = if (externalLocal) {
                    "已连接本机回环服务 ($fallbackUrl)"
                } else {
                    "未检测到内嵌 librelayhub.so，请先运行 go-core/scripts/build_android_core.sh 或在设置中切换为远程服务"
                }
                val next = EngineStatus(
                    mode = EngineMode.EMBEDDED,
                    running = externalLocal,
                    ready = externalLocal,
                    endpoint = fallbackUrl,
                    message = msg
                )
                _status.value = next
                return@withContext next
            }

            stopEmbedded()
            if (portFile.exists()) portFile.delete()

            _status.value = EngineStatus(
                mode = EngineMode.EMBEDDED,
                running = true,
                ready = false,
                endpoint = "http://127.0.0.1:8787",
                message = "正在启动本地 RelayHub Go 核心..."
            )

            try {
                val pb = ProcessBuilder(
                    nativeLib.absolutePath,
                    "--addr", "127.0.0.1:8787",
                    "--data-dir", dataDir.absolutePath,
                    "--port-file", portFile.absolutePath
                )
                pb.redirectErrorStream(true)
                val proc = pb.start()
                process = proc

                var boundUrl = "http://127.0.0.1:8787"
                var healthy = false
                repeat(40) {
                    if (!proc.isAlive) return@repeat
                    if (portFile.exists()) {
                        val candidate = portFile.readText().trim()
                        if (candidate.startsWith("http://")) {
                            boundUrl = candidate
                        }
                    }
                    if (probeHealth(boundUrl)) {
                        healthy = true
                        return@repeat
                    }
                    delay(200)
                }

                ApiClient.configure(boundUrl)
                val finalState = EngineStatus(
                    mode = EngineMode.EMBEDDED,
                    running = proc.isAlive,
                    ready = healthy,
                    endpoint = boundUrl,
                    message = if (healthy) "本地 Go 核心已就绪 ($boundUrl)" else "本地核心启动超时，请查看日志"
                )
                _status.value = finalState
                finalState
            } catch (e: Exception) {
                Log.e(TAG, "Failed to launch librelayhub.so", e)
                val errState = EngineStatus(
                    mode = EngineMode.EMBEDDED,
                    running = false,
                    ready = false,
                    endpoint = "http://127.0.0.1:8787",
                    message = "启动本地核心失败：${e.message}"
                )
                _status.value = errState
                errState
            }
        }

    fun stopEmbedded() {
        try {
            process?.destroy()
        } catch (_: Exception) {
        } finally {
            process = null
        }
    }

    private fun probeHealth(baseUrl: String): Boolean {
        return try {
            val url = URL("${baseUrl.trimEnd('/')}/api/health")
            val conn = (url.openConnection() as HttpURLConnection).apply {
                connectTimeout = 1500
                readTimeout = 1500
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
