package com.relayhub.android.data.remote

import kotlinx.serialization.json.Json
import okhttp3.Credentials
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import retrofit2.Retrofit
import retrofit2.converter.kotlinx.serialization.asConverterFactory
import java.util.concurrent.TimeUnit

object ApiClient {
    val json: Json = Json {
        ignoreUnknownKeys = true
        coerceInputValues = true
        isLenient = true
        encodeDefaults = true
    }

    @Volatile
    private var currentBaseUrl: String = "http://127.0.0.1:8787/"

    @Volatile
    private var currentBasicAuth: String = ""

    @Volatile
    private var cachedApi: RelayHubApi? = null

    fun baseUrl(): String = currentBaseUrl

    fun resolveAvatarUrl(raw: String): String {
        if (raw.isBlank()) return ""
        if (raw.startsWith("http://") || raw.startsWith("https://") || raw.startsWith("data:")) {
            return raw
        }
        val base = currentBaseUrl.trimEnd('/')
        val path = if (raw.startsWith("/")) raw else "/$raw"
        return "$base$path"
    }

    @Synchronized
    fun configure(baseUrl: String, basicAuth: String = "") {
        val normalized = normalizeBaseUrl(baseUrl)
        if (normalized == currentBaseUrl && basicAuth == currentBasicAuth && cachedApi != null) {
            return
        }
        currentBaseUrl = normalized
        currentBasicAuth = basicAuth
        cachedApi = buildApi(normalized, basicAuth)
    }

    @Synchronized
    fun api(): RelayHubApi {
        return cachedApi ?: buildApi(currentBaseUrl, currentBasicAuth).also { cachedApi = it }
    }

    private fun normalizeBaseUrl(raw: String): String {
        val trimmed = raw.trim().ifEmpty { "http://127.0.0.1:8787" }
        val withScheme = if (trimmed.startsWith("http://") || trimmed.startsWith("https://")) {
            trimmed
        } else {
            "http://$trimmed"
        }
        return if (withScheme.endsWith("/")) withScheme else "$withScheme/"
    }

    private fun buildApi(baseUrl: String, basicAuth: String): RelayHubApi {
        val clientBuilder = OkHttpClient.Builder()
            .connectTimeout(15, TimeUnit.SECONDS)
            .readTimeout(180, TimeUnit.SECONDS)
            .writeTimeout(60, TimeUnit.SECONDS)
            .addInterceptor { chain ->
                val reqBuilder = chain.request().newBuilder()
                    .header("Accept", "application/json")
                if (basicAuth.contains(":")) {
                    val idx = basicAuth.indexOf(':')
                    val user = basicAuth.substring(0, idx)
                    val pass = basicAuth.substring(idx + 1)
                    reqBuilder.header("Authorization", Credentials.basic(user, pass))
                }
                chain.proceed(reqBuilder.build())
            }

        val contentType = "application/json".toMediaType()
        return Retrofit.Builder()
            .baseUrl(baseUrl)
            .client(clientBuilder.build())
            .addConverterFactory(json.asConverterFactory(contentType))
            .build()
            .create(RelayHubApi::class.java)
    }
}
