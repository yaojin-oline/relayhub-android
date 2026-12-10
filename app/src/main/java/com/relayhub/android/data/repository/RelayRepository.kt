package com.relayhub.android.data.repository

import com.relayhub.android.data.local.EngineMode
import com.relayhub.android.data.model.*
import com.relayhub.android.data.remote.ApiClient
import com.relayhub.android.service.CoreEngineManager
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.encodeToString

/**
 * 统一数据仓库：
 * - EMBEDDED 模式：直接通过 JNI 调用进程内 Go 核心（< 1ms 内存直返，零 HTTP/Socket 开销）
 * - REMOTE 模式：走 OkHttp/Retrofit 连接远程 RelayHub 实例
 */
class RelayRepository {

    private val json get() = ApiClient.json

    private inline fun <reified T> decode(raw: String): T = json.decodeFromString(raw)

    private suspend fun <T> runDirectOrRemote(
        direct: () -> T,
        remote: suspend () -> ApiEnvelope<T>
    ): Result<T> = withContext(Dispatchers.IO) {
        try {
            if (CoreEngineManager.currentMode() == EngineMode.EMBEDDED) {
                Result.success(direct())
            } else {
                val env = remote()
                if (env.ok && env.data != null) {
                    Result.success(env.data)
                } else {
                    Result.failure(IllegalStateException(env.error?.ifBlank { "请求失败" } ?: "请求失败"))
                }
            }
        } catch (e: Throwable) {
            Result.failure(e)
        }
    }

    suspend fun meta(): Result<MetaData> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().meta()) },
        remote = { ApiClient.api().meta() }
    )

    suspend fun dashboard(days: Int = 14, top: Int = 10): Result<DashboardData> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().dashboard(days.toLong(), top.toLong())) },
        remote = { ApiClient.api().dashboard(days, top) }
    )

    suspend fun listSites(): Result<List<SiteView>> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().listSites()) },
        remote = { ApiClient.api().listSites() }
    )

    suspend fun addSite(input: SiteInput): Result<AddSiteResponse> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().addSite(json.encodeToString(input))) },
        remote = { ApiClient.api().addSite(input) }
    )

    suspend fun bulkAddSites(sites: List<SiteInput>, concurrency: Int = 4): Result<BulkAddSitesResponse> =
        runDirectOrRemote(
            direct = {
                val payload = json.encodeToString(BulkAddSitesRequest(sites, concurrency))
                decode(CoreEngineManager.requireEngine().bulkAddSites(payload))
            },
            remote = { ApiClient.api().bulkAddSites(BulkAddSitesRequest(sites, concurrency)) }
        )

    suspend fun updateSite(id: Long, input: SiteInput): Result<SiteView> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().updateSite(id, json.encodeToString(input))) },
        remote = { ApiClient.api().updateSite(id, input) }
    )

    suspend fun deleteSite(id: Long): Result<Map<String, Long>> = runDirectOrRemote(
        direct = {
            CoreEngineManager.requireEngine().deleteSite(id)
            mapOf("deleted" to id)
        },
        remote = { ApiClient.api().deleteSite(id) }
    )

    suspend fun loginSite(id: Long): Result<SiteView> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().loginSite(id)) },
        remote = { ApiClient.api().loginSite(id) }
    )

    suspend fun syncSite(id: Long): Result<SyncResult> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().syncSite(id)) },
        remote = { ApiClient.api().syncSite(id) }
    )

    suspend fun checkinSite(id: Long): Result<CheckinResult> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().checkinSite(id)) },
        remote = { ApiClient.api().checkinSite(id) }
    )

    suspend fun syncModels(id: Long): Result<Map<String, Int>> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().syncModels(id)) },
        remote = { ApiClient.api().syncModels(id) }
    )

    suspend fun syncAll(): Result<List<SyncResult>> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().syncAll()) },
        remote = { ApiClient.api().syncAll() }
    )

    suspend fun checkinAll(): Result<List<CheckinAllItem>> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().checkinAll()) },
        remote = { ApiClient.api().checkinAll() }
    )

    suspend fun passwordChange(siteIds: List<Long>, dryRun: Boolean): Result<List<PasswordChangeResult>> =
        runDirectOrRemote(
            direct = {
                val req = json.encodeToString(PasswordChangeRequest(siteIds, dryRun))
                decode(CoreEngineManager.requireEngine().passwordChange(req))
            },
            remote = { ApiClient.api().passwordChange(PasswordChangeRequest(siteIds, dryRun)) }
        )

    suspend fun models(
        query: String = "",
        tag: String = "",
        siteId: Long = 0,
        sort: String = "min_input",
        priced: Boolean = true
    ): Result<ModelPlazaData> = runDirectOrRemote(
        direct = {
            decode(CoreEngineManager.requireEngine().models(query, tag, siteId, sort, priced))
        },
        remote = {
            ApiClient.api().models(
                query = query,
                tag = tag,
                siteId = siteId,
                sort = sort,
                priced = if (priced) 1 else 0
            )
        }
    )

    suspend fun logs(
        siteId: Long = 0,
        model: String = "",
        from: String = "",
        to: String = "",
        page: Int = 1,
        size: Int = 30
    ): Result<LogsPage> = runDirectOrRemote(
        direct = {
            decode(
                CoreEngineManager.requireEngine().logs(
                    siteId, model, from, to, page.toLong(), size.toLong()
                )
            )
        },
        remote = { ApiClient.api().logs(siteId, model, from, to, page, size) }
    )

    suspend fun logModels(): Result<List<String>> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().logModels()) },
        remote = { ApiClient.api().logModels() }
    )

    suspend fun analysis(): Result<AnalysisData> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().analysis()) },
        remote = { ApiClient.api().analysis() }
    )

    suspend fun getSettings(): Result<AppSettings> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().getSettings()) },
        remote = { ApiClient.api().getSettings() }
    )

    suspend fun saveSettings(settings: AppSettings): Result<AppSettings> = runDirectOrRemote(
        direct = {
            decode(CoreEngineManager.requireEngine().saveSettings(json.encodeToString(settings)))
        },
        remote = { ApiClient.api().saveSettings(settings) }
    )

    suspend fun refreshProxy(): Result<ProxyRefreshResult> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().refreshProxy()) },
        remote = { ApiClient.api().refreshProxy() }
    )

    suspend fun getRules(): Result<RulesPayload> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().getRules()) },
        remote = { ApiClient.api().getRules() }
    )

    suspend fun saveRules(jsonText: String): Result<Map<String, Boolean>> = runDirectOrRemote(
        direct = {
            CoreEngineManager.requireEngine().saveRules(jsonText)
            mapOf("saved" to true)
        },
        remote = { ApiClient.api().saveRules(RulesPayload(jsonText)) }
    )

    suspend fun syncRuns(limit: Int = 30): Result<List<SyncRun>> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().syncRuns(limit.toLong())) },
        remote = { ApiClient.api().syncRuns(limit) }
    )

    suspend fun notifyBindings(): Result<List<NotifyBinding>> = runDirectOrRemote(
        direct = { decode(CoreEngineManager.requireEngine().notifyBindings()) },
        remote = { ApiClient.api().notifyBindings() }
    )

    suspend fun exportJsonString(): Result<String> = runDirectOrRemote(
        direct = { CoreEngineManager.requireEngine().exportData() },
        remote = {
            val env = ApiClient.api().exportData()
            if (env.ok && env.data != null) {
                ApiEnvelope(ok = true, data = json.encodeToString(env.data))
            } else {
                ApiEnvelope(ok = false, error = env.error)
            }
        }
    )
}
