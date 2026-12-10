package com.relayhub.android.ui.viewmodel

import android.app.Application
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import com.relayhub.android.data.local.AppPreferences
import com.relayhub.android.data.local.EngineMode
import com.relayhub.android.data.model.*
import com.relayhub.android.data.repository.RelayRepository
import com.relayhub.android.service.CoreEngineManager
import com.relayhub.android.service.CoreEngineService
import com.relayhub.android.service.EngineStatus
import com.relayhub.android.ui.navigation.BottomTab
import com.relayhub.android.ui.navigation.SettingsTab
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

data class MainUiState(
    val currentTab: BottomTab = BottomTab.DASHBOARD,
    val settingsTab: SettingsTab = SettingsTab.NETWORK,
    val darkTheme: Boolean = true,
    val engineMode: EngineMode = EngineMode.EMBEDDED,
    val remoteUrl: String = "http://192.168.1.100:8787",
    val remoteBasicAuth: String = "",
    val engineStatus: EngineStatus = EngineStatus(),
    val loading: Boolean = false,
    val busyAction: String? = null,
    val toastMessage: String? = null,
    // Dashboard
    val dashboard: DashboardData? = null,
    // Sites
    val sites: List<SiteView> = emptyList(),
    // Models
    val modelPlaza: ModelPlazaData? = null,
    val modelQuery: String = "",
    val modelTag: String = "",
    val modelSiteId: Long = 0,
    val modelSort: String = "min_input",
    val modelPricedOnly: Boolean = true,
    // Logs
    val logsPage: LogsPage? = null,
    val logModels: List<String> = emptyList(),
    val logSiteId: Long = 0,
    val logModel: String = "",
    val logFrom: String = "",
    val logTo: String = "",
    // Analysis
    val analysis: AnalysisData? = null,
    // Settings
    val settings: AppSettings = AppSettings(),
    val settingsDraft: AppSettings = AppSettings(),
    val rulesText: String = "{}",
    val rulesDraft: String = "{}",
    val meta: MetaData? = null,
    val syncRuns: List<SyncRun> = emptyList(),
    val notifyBindings: List<NotifyBinding> = emptyList(),
    val exportedJson: String? = null,
    // Password change preview/result
    val passwordResults: List<PasswordChangeResult>? = null
) {
    val isSettingsDirty: Boolean get() = settings != settingsDraft
    val isRulesDirty: Boolean get() = rulesText != rulesDraft
}

class MainViewModel(application: Application) : AndroidViewModel(application) {
    private val prefs = AppPreferences(application)
    private val repo = RelayRepository()

    private val _uiState = MutableStateFlow(
        MainUiState(
            darkTheme = prefs.darkTheme,
            engineMode = prefs.engineMode,
            remoteUrl = prefs.remoteUrl,
            remoteBasicAuth = prefs.remoteBasicAuth
        )
    )
    val uiState: StateFlow<MainUiState> = _uiState.asStateFlow()

    init {
        viewModelScope.launch {
            CoreEngineManager.status.collect { status ->
                _uiState.update { it.copy(engineStatus = status) }
            }
        }
        startEngineAndLoad()
    }

    fun startEngineAndLoad() {
        viewModelScope.launch {
            if (prefs.engineMode == EngineMode.EMBEDDED) {
                CoreEngineService.start(getApplication())
            }
            val status = CoreEngineManager.ensureStarted(getApplication(), prefs)
            _uiState.update { it.copy(engineStatus = status) }
            if (status.ready) {
                refreshCurrentTab()
                loadSitesSilent()
            }
        }
    }

    fun selectTab(tab: BottomTab) {
        _uiState.update { it.copy(currentTab = tab) }
        refreshTab(tab)
    }

    fun selectSettingsTab(tab: SettingsTab) {
        _uiState.update { it.copy(settingsTab = tab) }
        if (tab == SettingsTab.RUNS) {
            loadSyncRuns()
        } else if (tab == SettingsTab.DATA) {
            loadMeta()
        }
    }

    fun toggleTheme() {
        val next = !_uiState.value.darkTheme
        prefs.darkTheme = next
        _uiState.update { it.copy(darkTheme = next) }
    }

    fun clearToast() {
        _uiState.update { it.copy(toastMessage = null) }
    }

    fun clearExportedJson() {
        _uiState.update { it.copy(exportedJson = null) }
    }

    fun clearPasswordResults() {
        _uiState.update { it.copy(passwordResults = null) }
    }

    fun updateConnectionConfig(mode: EngineMode, remoteUrl: String, basicAuth: String) {
        prefs.engineMode = mode
        prefs.remoteUrl = remoteUrl
        prefs.remoteBasicAuth = basicAuth
        _uiState.update {
            it.copy(
                engineMode = mode,
                remoteUrl = remoteUrl.trim(),
                remoteBasicAuth = basicAuth.trim()
            )
        }
        startEngineAndLoad()
        showToast(if (mode == EngineMode.EMBEDDED) "已切换为本地内嵌核心模式" else "正在连接远程服务...")
    }

    fun refreshCurrentTab() {
        refreshTab(_uiState.value.currentTab)
    }

    private fun refreshTab(tab: BottomTab) {
        when (tab) {
            BottomTab.DASHBOARD -> loadDashboard()
            BottomTab.SITES -> loadSites()
            BottomTab.MODELS -> loadModels()
            BottomTab.LOGS -> loadLogs(page = 1)
            BottomTab.ANALYSIS -> loadAnalysis()
            BottomTab.SETTINGS -> loadSettingsBundle()
        }
    }

    private fun showToast(msg: String) {
        _uiState.update { it.copy(toastMessage = msg) }
    }

    private fun loadSitesSilent() {
        viewModelScope.launch {
            repo.listSites().onSuccess { list ->
                _uiState.update { it.copy(sites = list) }
            }
        }
    }

    fun loadDashboard() {
        viewModelScope.launch {
            _uiState.update { it.copy(loading = true) }
            repo.dashboard(days = 14, top = 10)
                .onSuccess { data ->
                    _uiState.update { it.copy(dashboard = data, loading = false) }
                }
                .onFailure { err ->
                    _uiState.update { it.copy(loading = false) }
                    showToast("加载仪表盘失败：${err.message}")
                }
        }
    }

    fun loadSites() {
        viewModelScope.launch {
            _uiState.update { it.copy(loading = true) }
            repo.listSites()
                .onSuccess { list ->
                    _uiState.update { it.copy(sites = list, loading = false) }
                }
                .onFailure { err ->
                    _uiState.update { it.copy(loading = false) }
                    showToast("加载站点失败：${err.message}")
                }
        }
    }

    fun addSite(input: SiteInput, onDone: () -> Unit = {}) {
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = "正在登录并初始化站点...") }
            repo.addSite(input)
                .onSuccess { res ->
                    val warn = res.warning.takeIf { it.isNotBlank() }?.let { "（提示：$it）" } ?: ""
                    showToast("站点添加成功$warn")
                    loadSites()
                    loadDashboard()
                    onDone()
                }
                .onFailure { err ->
                    showToast("添加失败：${err.message}")
                }
            _uiState.update { it.copy(busyAction = null) }
        }
    }

    fun bulkAddSites(rawText: String, onDone: () -> Unit = {}) {
        val inputs = parseBulkSites(rawText)
        if (inputs.isEmpty()) {
            showToast("未解析到有效站点，格式：地址,账号,密码[,汇率,备注]")
            return
        }
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = "正在批量导入 ${inputs.size} 个站点...") }
            repo.bulkAddSites(inputs)
                .onSuccess { res ->
                    showToast("导入完成：成功 ${res.created}，失败 ${res.failed}")
                    loadSites()
                    loadDashboard()
                    onDone()
                }
                .onFailure { err ->
                    showToast("批量导入失败：${err.message}")
                }
            _uiState.update { it.copy(busyAction = null) }
        }
    }

    fun updateSite(id: Long, input: SiteInput, onDone: () -> Unit = {}) {
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = "正在更新站点...") }
            repo.updateSite(id, input)
                .onSuccess {
                    showToast("站点已更新")
                    loadSites()
                    onDone()
                }
                .onFailure { err ->
                    showToast("更新失败：${err.message}")
                }
            _uiState.update { it.copy(busyAction = null) }
        }
    }

    fun deleteSite(id: Long) {
        viewModelScope.launch {
            repo.deleteSite(id)
                .onSuccess {
                    showToast("站点已删除")
                    loadSites()
                    loadDashboard()
                }
                .onFailure { err ->
                    showToast("删除失败：${err.message}")
                }
        }
    }

    fun syncSite(id: Long) {
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = "正在同步站点...") }
            repo.syncSite(id)
                .onSuccess { res ->
                    showToast(if (res.ok) "同步完成，新增日志 ${res.logsInserted} 条" else "同步失败：${res.message}")
                    loadSites()
                }
                .onFailure { err -> showToast("同步失败：${err.message}") }
            _uiState.update { it.copy(busyAction = null) }
        }
    }

    fun loginSite(id: Long) {
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = "正在重新登录站点...") }
            repo.loginSite(id)
                .onSuccess {
                    showToast("重新登录成功")
                    loadSites()
                }
                .onFailure { err -> showToast("登录失败：${err.message}") }
            _uiState.update { it.copy(busyAction = null) }
        }
    }

    fun checkinSite(id: Long) {
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = "正在执行签到...") }
            repo.checkinSite(id)
                .onSuccess { res ->
                    showToast(if (res.success) "签到成功：${res.message.ifBlank { "已完成" }}" else "签到失败：${res.message}")
                    loadSites()
                    loadDashboard()
                }
                .onFailure { err -> showToast("签到失败：${err.message}") }
            _uiState.update { it.copy(busyAction = null) }
        }
    }

    fun syncSiteModels(id: Long) {
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = "正在刷新模型价格...") }
            repo.syncModels(id)
                .onSuccess { map ->
                    showToast("已刷新 ${map["models"] ?: 0} 个模型报价")
                }
                .onFailure { err -> showToast("刷新模型失败：${err.message}") }
            _uiState.update { it.copy(busyAction = null) }
        }
    }

    fun syncAllSites() {
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = "正在同步全部站点...") }
            repo.syncAll()
                .onSuccess { list ->
                    val okCount = list.count { it.ok }
                    showToast("全量同步完成：成功 $okCount / ${list.size}")
                    refreshCurrentTab()
                    loadSitesSilent()
                }
                .onFailure { err -> showToast("同步全部失败：${err.message}") }
            _uiState.update { it.copy(busyAction = null) }
        }
    }

    fun checkinAllSites() {
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = "正在一键签到...") }
            repo.checkinAll()
                .onSuccess { list ->
                    if (list.isEmpty()) {
                        showToast("当前没有待签到的站点")
                    } else {
                        val ok = list.count { it.ok }
                        showToast("一键签到完成：成功 $ok / ${list.size}")
                    }
                    loadSites()
                    loadDashboard()
                }
                .onFailure { err -> showToast("一键签到失败：${err.message}") }
            _uiState.update { it.copy(busyAction = null) }
        }
    }

    fun runPasswordChange(siteIds: List<Long>, dryRun: Boolean) {
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = if (dryRun) "正在生成改密预览..." else "正在执行批量改密...") }
            repo.passwordChange(siteIds, dryRun)
                .onSuccess { results ->
                    _uiState.update { it.copy(passwordResults = results) }
                    if (!dryRun) loadSites()
                }
                .onFailure { err -> showToast("批量改密失败：${err.message}") }
            _uiState.update { it.copy(busyAction = null) }
        }
    }

    // Models
    fun updateModelFilters(
        query: String = _uiState.value.modelQuery,
        tag: String = _uiState.value.modelTag,
        siteId: Long = _uiState.value.modelSiteId,
        sort: String = _uiState.value.modelSort,
        pricedOnly: Boolean = _uiState.value.modelPricedOnly
    ) {
        _uiState.update {
            it.copy(
                modelQuery = query,
                modelTag = tag,
                modelSiteId = siteId,
                modelSort = sort,
                modelPricedOnly = pricedOnly
            )
        }
        loadModels()
    }

    fun loadModels() {
        val st = _uiState.value
        viewModelScope.launch {
            _uiState.update { it.copy(loading = true) }
            repo.models(
                query = st.modelQuery,
                tag = st.modelTag,
                siteId = st.modelSiteId,
                sort = st.modelSort,
                priced = st.modelPricedOnly
            ).onSuccess { data ->
                _uiState.update { it.copy(modelPlaza = data, loading = false) }
            }.onFailure { err ->
                _uiState.update { it.copy(loading = false) }
                showToast("加载模型广场失败：${err.message}")
            }
        }
    }

    // Logs
    fun updateLogFilters(
        siteId: Long = _uiState.value.logSiteId,
        model: String = _uiState.value.logModel,
        from: String = _uiState.value.logFrom,
        to: String = _uiState.value.logTo
    ) {
        _uiState.update {
            it.copy(logSiteId = siteId, logModel = model, logFrom = from, logTo = to)
        }
        loadLogs(page = 1)
    }

    fun loadLogs(page: Int = 1) {
        val st = _uiState.value
        viewModelScope.launch {
            _uiState.update { it.copy(loading = true) }
            repo.logModels().onSuccess { models ->
                _uiState.update { it.copy(logModels = models) }
            }
            repo.logs(
                siteId = st.logSiteId,
                model = st.logModel,
                from = st.logFrom,
                to = st.logTo,
                page = page,
                size = 30
            ).onSuccess { data ->
                _uiState.update { it.copy(logsPage = data, loading = false) }
            }.onFailure { err ->
                _uiState.update { it.copy(loading = false) }
                showToast("加载调用记录失败：${err.message}")
            }
        }
    }

    // Analysis
    fun loadAnalysis() {
        viewModelScope.launch {
            _uiState.update { it.copy(loading = true) }
            repo.analysis()
                .onSuccess { data ->
                    _uiState.update { it.copy(analysis = data, loading = false) }
                }
                .onFailure { err ->
                    _uiState.update { it.copy(loading = false) }
                    showToast("加载用量画像失败：${err.message}")
                }
        }
    }

    // Settings
    fun loadSettingsBundle() {
        viewModelScope.launch {
            _uiState.update { it.copy(loading = true) }
            repo.getSettings().onSuccess { s ->
                _uiState.update { it.copy(settings = s, settingsDraft = s) }
            }
            repo.getRules().onSuccess { r ->
                _uiState.update { it.copy(rulesText = r.json, rulesDraft = r.json) }
            }
            repo.meta().onSuccess { m ->
                _uiState.update { it.copy(meta = m) }
            }
            repo.syncRuns(30).onSuccess { runs ->
                _uiState.update { it.copy(syncRuns = runs) }
            }
            repo.notifyBindings().onSuccess { bindings ->
                _uiState.update { it.copy(notifyBindings = bindings) }
            }
            _uiState.update { it.copy(loading = false) }
        }
    }

    private fun loadSyncRuns() {
        viewModelScope.launch {
            repo.syncRuns(30).onSuccess { runs ->
                _uiState.update { it.copy(syncRuns = runs) }
            }
        }
    }

    private fun loadMeta() {
        viewModelScope.launch {
            repo.meta().onSuccess { m ->
                _uiState.update { it.copy(meta = m) }
            }
        }
    }

    fun editSettings(transform: (AppSettings) -> AppSettings) {
        _uiState.update { it.copy(settingsDraft = transform(it.settingsDraft)) }
    }

    fun saveSettings() {
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = "正在保存设置...") }
            repo.saveSettings(_uiState.value.settingsDraft)
                .onSuccess { saved ->
                    _uiState.update { it.copy(settings = saved, settingsDraft = saved) }
                    showToast("设置已保存")
                }
                .onFailure { err -> showToast("保存失败：${err.message}") }
            _uiState.update { it.copy(busyAction = null) }
        }
    }

    fun refreshProxyPool() {
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = "正在刷新代理订阅池...") }
            repo.refreshProxy()
                .onSuccess { res ->
                    if (res.error.isNotBlank()) {
                        showToast("刷新失败：${res.error}")
                    } else {
                        showToast("代理池已刷新：可用 ${res.usable} 个节点")
                        loadSettingsBundle()
                    }
                }
                .onFailure { err -> showToast("刷新代理池失败：${err.message}") }
            _uiState.update { it.copy(busyAction = null) }
        }
    }

    fun editRulesDraft(text: String) {
        _uiState.update { it.copy(rulesDraft = text) }
    }

    fun saveRules() {
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = "正在校验并保存域名规则...") }
            repo.saveRules(_uiState.value.rulesDraft)
                .onSuccess {
                    _uiState.update { it.copy(rulesText = it.rulesDraft) }
                    showToast("域名规则已保存并热加载")
                }
                .onFailure { err -> showToast("保存规则失败：${err.message}") }
            _uiState.update { it.copy(busyAction = null) }
        }
    }

    fun exportBackupJson() {
        viewModelScope.launch {
            _uiState.update { it.copy(busyAction = "正在导出 JSON 备份...") }
            repo.exportJsonString()
                .onSuccess { jsonStr ->
                    _uiState.update { it.copy(exportedJson = jsonStr) }
                }
                .onFailure { err -> showToast("导出失败：${err.message}") }
            _uiState.update { it.copy(busyAction = null) }
        }
    }

    private fun parseBulkSites(raw: String): List<SiteInput> {
        return raw.lineSequence()
            .map { it.trim() }
            .filter { it.isNotEmpty() && !it.startsWith("#") }
            .mapNotNull { line ->
                val parts = line.split(",", "\t", "|").map { it.trim() }
                if (parts.size < 3) return@mapNotNull null
                SiteInput(
                    baseUrl = parts[0],
                    account = parts[1],
                    password = parts[2],
                    currencyRate = parts.getOrNull(3)?.toDoubleOrNull() ?: 1.0,
                    remark = parts.getOrNull(4).orEmpty()
                )
            }
            .toList()
    }
}
