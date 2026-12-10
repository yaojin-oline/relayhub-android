package com.relayhub.android.data.model

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonElement

@Serializable
data class ApiEnvelope<T>(
    val ok: Boolean = false,
    val data: T? = null,
    val error: String? = null
)

@Serializable
data class HealthData(
    val status: String = "",
    val time: String = ""
)

@Serializable
data class MetaData(
    val version: String = "",
    @SerialName("data_dir") val dataDir: String = "",
    @SerialName("db_counts") val dbCounts: Map<String, Long> = emptyMap(),
    val settings: AppSettings? = null
)

@Serializable
data class Snapshot(
    val id: Long = 0,
    @SerialName("site_id") val siteId: Long = 0,
    val ts: String = "",
    val balance: Double = 0.0,
    @SerialName("balance_cny") val balanceCny: Double = 0.0,
    val quota: Double = 0.0,
    @SerialName("used_quota") val usedQuota: Double = 0.0,
    @SerialName("today_used") val todayUsed: Double = 0.0,
    @SerialName("today_used_cny") val todayUsedCny: Double = 0.0,
    @SerialName("week_used") val weekUsed: Double = 0.0,
    @SerialName("week_used_cny") val weekUsedCny: Double = 0.0,
    @SerialName("total_used") val totalUsed: Double = 0.0,
    @SerialName("total_used_cny") val totalUsedCny: Double = 0.0,
    @SerialName("request_count") val requestCount: Long = 0,
    @SerialName("checkin_enabled") val checkinEnabled: Boolean = false,
    @SerialName("checked_in_today") val checkedInToday: Boolean = false
)

@Serializable
data class SiteView(
    val id: Long = 0,
    val name: String = "",
    val remark: String = "",
    val avatar: String = "",
    @SerialName("base_url") val baseUrl: String = "",
    val domain: String = "",
    val adapter: String = "",
    val account: String = "",
    @SerialName("currency_rate") val currencyRate: Double = 1.0,
    @SerialName("quota_per_unit") val quotaPerUnit: Double = 0.0,
    @SerialName("token_type") val tokenType: String = "",
    @SerialName("use_proxy") val useProxy: Boolean = false,
    val status: String = "",
    @SerialName("last_error") val lastError: String = "",
    @SerialName("checkin_enabled") val checkinEnabled: Boolean = false,
    @SerialName("checked_in_today") val checkedInToday: Boolean = false,
    @SerialName("last_checkin_date") val lastCheckinDate: String = "",
    @SerialName("last_login_at") val lastLoginAt: String = "",
    @SerialName("last_sync_at") val lastSyncAt: String = "",
    @SerialName("last_log_ts") val lastLogTs: Long = 0,
    @SerialName("created_at") val createdAt: String = "",
    @SerialName("updated_at") val updatedAt: String = "",
    val latest: Snapshot? = null,
    @SerialName("balance_cny") val balanceCny: Double = 0.0,
    @SerialName("today_used_cny") val todayUsedCny: Double = 0.0,
    @SerialName("week_used_cny") val weekUsedCny: Double = 0.0,
    @SerialName("total_used_cny") val totalUsedCny: Double = 0.0,
    @SerialName("has_password") val hasPassword: Boolean = false,
    @SerialName("has_session") val hasSession: Boolean = false,
    @SerialName("detected_type") val detectedType: String = ""
)

@Serializable
data class SiteInput(
    @SerialName("base_url") val baseUrl: String,
    val account: String,
    val password: String = "",
    val remark: String = "",
    @SerialName("currency_rate") val currencyRate: Double = 1.0,
    val adapter: String = "",
    val cookies: String = "",
    @SerialName("access_token") val accessToken: String = "",
    @SerialName("quota_per_unit") val quotaPerUnit: Double = 0.0,
    @SerialName("use_proxy") val useProxy: Boolean? = null
)

@Serializable
data class AddSiteResponse(
    val site: SiteView? = null,
    val warning: String = ""
)

@Serializable
data class BulkAddSitesRequest(
    val sites: List<SiteInput>,
    val concurrency: Int = 4
)

@Serializable
data class BulkSiteResult(
    val index: Int = 0,
    @SerialName("base_url") val baseUrl: String = "",
    val account: String = "",
    val ok: Boolean = false,
    val error: String = "",
    val warning: String = "",
    val site: SiteView? = null
)

@Serializable
data class BulkAddSitesResponse(
    val results: List<BulkSiteResult> = emptyList(),
    val created: Int = 0,
    val failed: Int = 0,
    val warned: Int = 0
)

@Serializable
data class SyncResult(
    @SerialName("site_id") val siteId: Long = 0,
    val ok: Boolean = false,
    val message: String = "",
    @SerialName("logs_inserted") val logsInserted: Int = 0,
    @SerialName("logs_fetched") val logsFetched: Int = 0,
    @SerialName("models_updated") val modelsUpdated: Int = 0,
    val requests: Long = 0,
    @SerialName("duration_ms") val durationMs: Long = 0
)

@Serializable
data class CheckinResult(
    val success: Boolean = false,
    val message: String = "",
    val quota: Double = 0.0
)

@Serializable
data class CheckinAllItem(
    @SerialName("site_id") val siteId: Long = 0,
    @SerialName("site_name") val siteName: String = "",
    val ok: Boolean = false,
    val message: String = "",
    val quota: Double = 0.0
)

@Serializable
data class PasswordChangeRequest(
    @SerialName("site_ids") val siteIds: List<Long>,
    @SerialName("dry_run") val dryRun: Boolean = true
)

@Serializable
data class PasswordChangeResult(
    @SerialName("site_id") val siteId: Long = 0,
    @SerialName("site_name") val siteName: String = "",
    val ok: Boolean = false,
    val message: String = "",
    @SerialName("new_password") val newPassword: String = "",
    @SerialName("dry_run") val dryRun: Boolean = false
)

@Serializable
data class TrendSeries(
    @SerialName("site_id") val siteId: Long = 0,
    val name: String = "",
    val avatar: String = "",
    val data: List<Double> = emptyList()
)

@Serializable
data class ModelUsage(
    val model: String = "",
    val cost: Double = 0.0,
    val requests: Long = 0,
    val tokens: Long = 0
)

@Serializable
data class TopSiteView(
    @SerialName("site_id") val siteId: Long = 0,
    val name: String = "",
    val avatar: String = "",
    val domain: String = "",
    val cost: Double = 0.0,
    val requests: Long = 0,
    val balance: Double = 0.0
)

@Serializable
data class CheckinSummary(
    val available: Int = 0,
    val done: Int = 0
)

@Serializable
data class ProfileEvent(
    val day: String = "",
    val actual: Double = 0.0,
    val expected: Double = 0.0,
    val ratio: Double = 0.0,
    val weekend: Boolean = false,
    val accepted: Boolean = false,
    val level: String = "",
    val category: String = ""
)

@Serializable
data class ProfileState(
    val version: Int = 0,
    @SerialName("baseline_start") val baselineStart: String = "",
    @SerialName("baseline_end") val baselineEnd: String = "",
    @SerialName("baseline_weekday") val baselineWeekday: Double = 0.0,
    @SerialName("baseline_weekend") val baselineWeekend: Double = 0.0,
    @SerialName("baseline_std_dev") val baselineStdDev: Double = 0.0,
    @SerialName("baseline_volatile") val baselineVolatile: Boolean = false,
    @SerialName("weekday_avg") val weekdayAvg: Double = 0.0,
    @SerialName("weekend_avg") val weekendAvg: Double = 0.0,
    @SerialName("weekday_samples") val weekdaySamples: Int = 0,
    @SerialName("weekend_samples") val weekendSamples: Int = 0,
    @SerialName("warming_up") val warmingUp: Boolean = false,
    @SerialName("accepted_days") val acceptedDays: Int = 0,
    @SerialName("rejected_days") val rejectedDays: Int = 0,
    @SerialName("warning_days") val warningDays: Int = 0,
    @SerialName("updated_at") val updatedAt: String = "",
    val events: List<ProfileEvent> = emptyList(),
    @SerialName("recent_7_actual") val recent7Actual: Double = 0.0,
    @SerialName("recent_7_expected") val recent7Expected: Double = 0.0,
    val threshold: Double = 2.0,
    @SerialName("warning_threshold") val warningThreshold: Double = 1.3,
    @SerialName("trend_detected") val trendDetected: Boolean = false,
    @SerialName("trend_direction") val trendDirection: String = "",
    @SerialName("consecutive_trend_up") val consecutiveTrendUp: Int = 0,
    @SerialName("consecutive_trend_dn") val consecutiveTrendDn: Int = 0
)

@Serializable
data class DashboardData(
    @SerialName("today_cost") val todayCost: Double = 0.0,
    @SerialName("week_cost") val weekCost: Double = 0.0,
    @SerialName("total_balance") val totalBalance: Double = 0.0,
    @SerialName("total_used") val totalUsed: Double = 0.0,
    @SerialName("site_count") val siteCount: Int = 0,
    @SerialName("healthy_sites") val healthySites: Int = 0,
    @SerialName("error_sites") val errorSites: Int = 0,
    val days: List<String> = emptyList(),
    val series: List<TrendSeries> = emptyList(),
    @SerialName("top_models") val topModels: List<ModelUsage> = emptyList(),
    @SerialName("top_sites") val topSites: List<TopSiteView> = emptyList(),
    val profile: ProfileState = ProfileState(),
    val checkin: CheckinSummary = CheckinSummary(),
    @SerialName("updated_at") val updatedAt: String = ""
)

@Serializable
data class ModelOffer(
    @SerialName("site_id") val siteId: Long = 0,
    @SerialName("site_name") val siteName: String = "",
    @SerialName("site_avatar") val siteAvatar: String = "",
    @SerialName("site_domain") val siteDomain: String = "",
    @SerialName("input_cny") val inputCny: Double = 0.0,
    @SerialName("output_cny") val outputCny: Double = 0.0,
    @SerialName("per_call_cny") val perCallCny: Double = 0.0,
    @SerialName("input_raw") val inputRaw: Double = 0.0,
    @SerialName("output_raw") val outputRaw: Double = 0.0,
    @SerialName("per_call_raw") val perCallRaw: Double = 0.0,
    @SerialName("currency_rate") val currencyRate: Double = 1.0,
    @SerialName("quota_type") val quotaType: Int = 0,
    @SerialName("group_ratio") val groupRatio: Double = 1.0,
    @SerialName("requests_30d") val requests30d: Long = 0,
    @SerialName("avg_latency_ms") val avgLatencyMs: Long? = null,
    @SerialName("avg_tps") val avgTps: Double? = null,
    @SerialName("avg_latency_ms_24h") val avgLatencyMs24h: Long? = null,
    @SerialName("avg_tps_24h") val avgTps24h: Double? = null,
    @SerialName("updated_at") val updatedAt: String = ""
)

@Serializable
data class ModelGroup(
    @SerialName("base_name") val baseName: String = "",
    @SerialName("display_name") val displayName: String = "",
    val tag: String = "",
    val tags: List<String> = emptyList(),
    @SerialName("site_count") val siteCount: Int = 0,
    @SerialName("min_input") val minInput: Double = 0.0,
    @SerialName("min_output") val minOutput: Double = 0.0,
    val offers: List<ModelOffer> = emptyList()
)

@Serializable
data class ModelPlazaData(
    val groups: List<ModelGroup> = emptyList(),
    val tags: List<String> = emptyList(),
    @SerialName("total_models") val totalModels: Int = 0,
    @SerialName("total_offers") val totalOffers: Int = 0,
    @SerialName("site_count") val siteCount: Int = 0
)

@Serializable
data class LogEntry(
    val id: Long = 0,
    @SerialName("site_id") val siteId: Long = 0,
    @SerialName("site_name") val siteName: String = "",
    @SerialName("site_avatar") val siteAvatar: String = "",
    val ts: Long = 0,
    val day: String = "",
    val model: String = "",
    val cost: Double = 0.0,
    @SerialName("prompt_tokens") val promptTokens: Long = 0,
    @SerialName("completion_tokens") val completionTokens: Long = 0,
    @SerialName("token_name") val tokenName: String = "",
    @SerialName("request_id") val requestId: String = ""
)

@Serializable
data class LogsPage(
    val items: List<LogEntry> = emptyList(),
    val total: Long = 0,
    val page: Int = 1,
    val size: Int = 50
)

@Serializable
data class ProfileDay(
    val day: String = "",
    val cost: Double = 0.0,
    val expected: Double = 0.0,
    val ratio: Double = 0.0,
    val weekend: Boolean = false,
    val accepted: Boolean = false,
    val baseline: Boolean = false,
    @SerialName("no_data") val noData: Boolean = false
)

@Serializable
data class AnalysisData(
    val profile: ProfileState = ProfileState(),
    val daily: List<ProfileDay> = emptyList(),
    @SerialName("top_models") val topModels: List<ModelUsage> = emptyList(),
    @SerialName("site_share") val siteShare: List<TopSiteView> = emptyList(),
    @SerialName("weekday_avg") val weekdayAvg: Double = 0.0,
    @SerialName("weekend_avg") val weekendAvg: Double = 0.0,
    @SerialName("weekday_baseline") val weekdayBaseline: Double = 0.0,
    @SerialName("weekend_baseline") val weekendBaseline: Double = 0.0,
    val deviation: Double = 0.0
)

@Serializable
data class AppSettings(
    @SerialName("cf_impersonate") val cfImpersonate: String = "chrome_131",
    val proxy: String = "",
    @SerialName("proxy_subscription") val proxySubscription: String = "",
    @SerialName("proxy_nodes") val proxyNodes: String = "",
    @SerialName("proxy_sub_fetched_at") val proxySubFetchedAt: String = "",
    @SerialName("proxy_sub_error") val proxySubError: String = "",
    @SerialName("proxy_sub_node_count") val proxySubNodeCount: Int = 0,
    @SerialName("flaresolverr_url") val flareSolverrUrl: String = "",
    @SerialName("captcha_provider") val captchaProvider: String = "",
    @SerialName("captcha_base_url") val captchaBaseUrl: String = "",
    @SerialName("captcha_api_key") val captchaApiKey: String? = null,
    @SerialName("clear_captcha_api_key") val clearCaptchaApiKey: Boolean? = null,
    @SerialName("captcha_api_key_configured") val captchaApiKeyConfigured: Boolean = false,
    @SerialName("captcha_timeout") val captchaTimeout: Int = 120,
    @SerialName("request_timeout") val requestTimeout: Int = 30,
    @SerialName("verify_tls") val verifyTls: Boolean = true,
    @SerialName("sync_concurrency") val syncConcurrency: Int = 4,
    @SerialName("auto_checkin") val autoCheckin: Boolean = false,
    @SerialName("password_change_enabled") val passwordChangeEnabled: Boolean = false,
    @SerialName("model_tag_regex") val modelTagRegex: String = """^\s*\[([^\]]+)\]\s*(.+?)\s*$""",
    @SerialName("profile_threshold") val profileThreshold: Double = 2.0,
    @SerialName("profile_warning_threshold") val profileWarningThreshold: Double = 1.3,
    @SerialName("profile_min_samples") val profileMinSamples: Int = 3,
    @SerialName("profile_baseline_days") val profileBaselineDays: Int = 7,
    @SerialName("profile_trend_window_days") val profileTrendWindowDays: Int = 3,
    @SerialName("log_backfill_days") val logBackfillDays: Int = 30,
    @SerialName("log_page_size") val logPageSize: Int = 100,
    @SerialName("max_pages_per_sync") val maxPagesPerSync: Int = 5,
    @SerialName("sync_interval_minutes") val syncIntervalMinutes: Int = 5,
    @SerialName("model_square_interval_minutes") val modelSquareIntervalMinutes: Int = 5,
    @SerialName("model_sync_hour") val modelSyncHour: Int = 1,
    // Notification settings
    @SerialName("notify_enabled") val notifyEnabled: Boolean = false,
    @SerialName("smtp_enabled") val smtpEnabled: Boolean = false,
    @SerialName("smtp_host") val smtpHost: String = "",
    @SerialName("smtp_port") val smtpPort: Int = 587,
    @SerialName("smtp_username") val smtpUsername: String = "",
    @SerialName("smtp_password") val smtpPassword: String = "",
    @SerialName("smtp_from") val smtpFrom: String = "",
    @SerialName("smtp_tls_mode") val smtpTlsMode: String = "starttls",
    @SerialName("qq_bot_enabled") val qqBotEnabled: Boolean = false,
    @SerialName("qq_bot_appid") val qqBotAppId: String = "",
    @SerialName("qq_bot_secret") val qqBotSecret: String = "",
    @SerialName("notify_min_level") val notifyMinLevel: String = "warning",
    @SerialName("notify_dedupe_minutes") val notifyDedupeMinutes: Int = 1440,
    @SerialName("notify_daily_limit") val notifyDailyLimit: Int = 10,
    @SerialName("notify_retry_count") val notifyRetryCount: Int = 3
)

@Serializable
data class ProxyRefreshResult(
    val usable: Int = 0,
    val unsupported: Int = 0,
    val error: String = ""
)

@Serializable
data class RulesPayload(
    val json: String = "{}"
)

@Serializable
data class SyncRun(
    val id: Long = 0,
    @SerialName("site_id") val siteId: Long? = null,
    val kind: String = "",
    val status: String = "",
    val message: String = "",
    @SerialName("started_at") val startedAt: String = "",
    @SerialName("finished_at") val finishedAt: String = ""
)

@Serializable
data class NotifyBinding(
    @SerialName("user_id") val userId: Long = 0,
    val channel: String = "",
    val address: String = "",
    @SerialName("verified_at") val verifiedAt: Long? = null,
    @SerialName("created_at") val createdAt: Long = 0
)

@Serializable
data class ExportPayload(
    @SerialName("exported_at") val exportedAt: String = "",
    val sites: JsonElement? = null,
    val daily: JsonElement? = null,
    val models: JsonElement? = null,
    val settings: JsonElement? = null,
    val rules: String = ""
)
