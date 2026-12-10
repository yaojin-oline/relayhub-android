package com.relayhub.android.data.remote

import com.relayhub.android.data.model.*
import retrofit2.http.*

interface RelayHubApi {

    @GET("api/health")
    suspend fun health(): ApiEnvelope<HealthData>

    @GET("api/meta")
    suspend fun meta(): ApiEnvelope<MetaData>

    @GET("api/sites")
    suspend fun listSites(): ApiEnvelope<List<SiteView>>

    @POST("api/sites")
    suspend fun addSite(@Body input: SiteInput): ApiEnvelope<AddSiteResponse>

    @POST("api/sites/bulk")
    suspend fun bulkAddSites(@Body request: BulkAddSitesRequest): ApiEnvelope<BulkAddSitesResponse>

    @PUT("api/sites/{id}")
    suspend fun updateSite(
        @Path("id") id: Long,
        @Body input: SiteInput
    ): ApiEnvelope<SiteView>

    @DELETE("api/sites/{id}")
    suspend fun deleteSite(@Path("id") id: Long): ApiEnvelope<Map<String, Long>>

    @POST("api/sites/{id}/login")
    suspend fun loginSite(
        @Path("id") id: Long,
        @Body empty: Map<String, String> = emptyMap()
    ): ApiEnvelope<SiteView>

    @POST("api/sites/{id}/sync")
    suspend fun syncSite(
        @Path("id") id: Long,
        @Body empty: Map<String, String> = emptyMap()
    ): ApiEnvelope<SyncResult>

    @POST("api/sites/{id}/checkin")
    suspend fun checkinSite(
        @Path("id") id: Long,
        @Body empty: Map<String, String> = emptyMap()
    ): ApiEnvelope<CheckinResult>

    @POST("api/sites/{id}/models")
    suspend fun syncModels(
        @Path("id") id: Long,
        @Body empty: Map<String, String> = emptyMap()
    ): ApiEnvelope<Map<String, Int>>

    @POST("api/sites/sync-all")
    suspend fun syncAll(
        @Body empty: Map<String, String> = emptyMap()
    ): ApiEnvelope<List<SyncResult>>

    @POST("api/sites/checkin-all")
    suspend fun checkinAll(
        @Body empty: Map<String, String> = emptyMap()
    ): ApiEnvelope<List<CheckinAllItem>>

    @POST("api/sites/password-change")
    suspend fun passwordChange(
        @Body request: PasswordChangeRequest
    ): ApiEnvelope<List<PasswordChangeResult>>

    @GET("api/dashboard")
    suspend fun dashboard(
        @Query("days") days: Int = 14,
        @Query("top") top: Int = 10
    ): ApiEnvelope<DashboardData>

    @GET("api/models")
    suspend fun models(
        @Query("q") query: String = "",
        @Query("tag") tag: String = "",
        @Query("site_id") siteId: Long = 0,
        @Query("sort") sort: String = "min_input",
        @Query("priced") priced: Int = 1
    ): ApiEnvelope<ModelPlazaData>

    @GET("api/logs")
    suspend fun logs(
        @Query("site_id") siteId: Long = 0,
        @Query("model") model: String = "",
        @Query("from") from: String = "",
        @Query("to") to: String = "",
        @Query("page") page: Int = 1,
        @Query("size") size: Int = 30
    ): ApiEnvelope<LogsPage>

    @GET("api/logs/models")
    suspend fun logModels(): ApiEnvelope<List<String>>

    @GET("api/analysis")
    suspend fun analysis(): ApiEnvelope<AnalysisData>

    @GET("api/settings")
    suspend fun getSettings(): ApiEnvelope<AppSettings>

    @PUT("api/settings")
    suspend fun saveSettings(@Body settings: AppSettings): ApiEnvelope<AppSettings>

    @POST("api/proxy/refresh")
    suspend fun refreshProxy(
        @Body empty: Map<String, String> = emptyMap()
    ): ApiEnvelope<ProxyRefreshResult>

    @GET("api/rules")
    suspend fun getRules(): ApiEnvelope<RulesPayload>

    @PUT("api/rules")
    suspend fun saveRules(@Body payload: RulesPayload): ApiEnvelope<Map<String, Boolean>>

    @GET("api/sync-runs")
    suspend fun syncRuns(@Query("limit") limit: Int = 30): ApiEnvelope<List<SyncRun>>

    @GET("api/export")
    suspend fun exportData(): ApiEnvelope<ExportPayload>

    @GET("api/notifications/bindings")
    suspend fun notifyBindings(): ApiEnvelope<List<NotifyBinding>>
}
