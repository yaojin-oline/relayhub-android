package com.relayhub.android.data.repository

import com.relayhub.android.data.model.*
import com.relayhub.android.data.remote.ApiClient
import kotlinx.serialization.encodeToString

class RelayRepository {

    private suspend fun <T> unwrap(call: suspend () -> ApiEnvelope<T>): Result<T> {
        return try {
            val env = call()
            if (env.ok && env.data != null) {
                Result.success(env.data)
            } else {
                Result.failure(IllegalStateException(env.error?.ifBlank { "请求失败" } ?: "请求失败"))
            }
        } catch (e: Exception) {
            Result.failure(e)
        }
    }

    suspend fun health(): Result<HealthData> = unwrap { ApiClient.api().health() }

    suspend fun meta(): Result<MetaData> = unwrap { ApiClient.api().meta() }

    suspend fun dashboard(days: Int = 14, top: Int = 10): Result<DashboardData> =
        unwrap { ApiClient.api().dashboard(days, top) }

    suspend fun listSites(): Result<List<SiteView>> = unwrap { ApiClient.api().listSites() }

    suspend fun addSite(input: SiteInput): Result<AddSiteResponse> =
        unwrap { ApiClient.api().addSite(input) }

    suspend fun bulkAddSites(sites: List<SiteInput>, concurrency: Int = 4): Result<BulkAddSitesResponse> =
        unwrap { ApiClient.api().bulkAddSites(BulkAddSitesRequest(sites, concurrency)) }

    suspend fun updateSite(id: Long, input: SiteInput): Result<SiteView> =
        unwrap { ApiClient.api().updateSite(id, input) }

    suspend fun deleteSite(id: Long): Result<Map<String, Long>> =
        unwrap { ApiClient.api().deleteSite(id) }

    suspend fun loginSite(id: Long): Result<SiteView> = unwrap { ApiClient.api().loginSite(id) }

    suspend fun syncSite(id: Long): Result<SyncResult> = unwrap { ApiClient.api().syncSite(id) }

    suspend fun checkinSite(id: Long): Result<CheckinResult> =
        unwrap { ApiClient.api().checkinSite(id) }

    suspend fun syncModels(id: Long): Result<Map<String, Int>> =
        unwrap { ApiClient.api().syncModels(id) }

    suspend fun syncAll(): Result<List<SyncResult>> = unwrap { ApiClient.api().syncAll() }

    suspend fun checkinAll(): Result<List<CheckinAllItem>> = unwrap { ApiClient.api().checkinAll() }

    suspend fun passwordChange(siteIds: List<Long>, dryRun: Boolean): Result<List<PasswordChangeResult>> =
        unwrap { ApiClient.api().passwordChange(PasswordChangeRequest(siteIds, dryRun)) }

    suspend fun models(
        query: String = "",
        tag: String = "",
        siteId: Long = 0,
        sort: String = "min_input",
        priced: Boolean = true
    ): Result<ModelPlazaData> = unwrap {
        ApiClient.api().models(
            query = query,
            tag = tag,
            siteId = siteId,
            sort = sort,
            priced = if (priced) 1 else 0
        )
    }

    suspend fun logs(
        siteId: Long = 0,
        model: String = "",
        from: String = "",
        to: String = "",
        page: Int = 1,
        size: Int = 30
    ): Result<LogsPage> = unwrap { ApiClient.api().logs(siteId, model, from, to, page, size) }

    suspend fun logModels(): Result<List<String>> = unwrap { ApiClient.api().logModels() }

    suspend fun analysis(): Result<AnalysisData> = unwrap { ApiClient.api().analysis() }

    suspend fun getSettings(): Result<AppSettings> = unwrap { ApiClient.api().getSettings() }

    suspend fun saveSettings(settings: AppSettings): Result<AppSettings> =
        unwrap { ApiClient.api().saveSettings(settings) }

    suspend fun refreshProxy(): Result<ProxyRefreshResult> =
        unwrap { ApiClient.api().refreshProxy() }

    suspend fun getRules(): Result<RulesPayload> = unwrap { ApiClient.api().getRules() }

    suspend fun saveRules(jsonText: String): Result<Map<String, Boolean>> =
        unwrap { ApiClient.api().saveRules(RulesPayload(jsonText)) }

    suspend fun syncRuns(limit: Int = 30): Result<List<SyncRun>> =
        unwrap { ApiClient.api().syncRuns(limit) }

    suspend fun notifyBindings(): Result<List<NotifyBinding>> =
        unwrap { ApiClient.api().notifyBindings() }

    suspend fun exportJsonString(): Result<String> {
        return unwrap { ApiClient.api().exportData() }.map { payload ->
            ApiClient.json.encodeToString(payload)
        }
    }
}
