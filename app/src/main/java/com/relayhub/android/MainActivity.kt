package com.relayhub.android

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.*
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.DarkMode
import androidx.compose.material.icons.outlined.LightMode
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material.icons.outlined.Sync
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.content.ContextCompat
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.relayhub.android.ui.components.EngineStatusBanner
import com.relayhub.android.ui.components.RelayBottomBar
import com.relayhub.android.ui.navigation.BottomTab
import com.relayhub.android.ui.navigation.SettingsTab
import com.relayhub.android.ui.screens.*
import com.relayhub.android.ui.theme.RelayHubTheme
import com.relayhub.android.ui.viewmodel.MainViewModel

class MainActivity : ComponentActivity() {

    private val notificationPermissionLauncher = registerForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { /* Foreground service notification permission result */ }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            if (ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS)
                != PackageManager.PERMISSION_GRANTED
            ) {
                notificationPermissionLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
            }
        }
        setContent {
            val vm: MainViewModel = viewModel()
            RelayHubRoot(vm)
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun RelayHubRoot(vm: MainViewModel) {
    val state by vm.uiState.collectAsStateWithLifecycle()
    val snackbarHostState = remember { SnackbarHostState() }
    val context = LocalContext.current
    var triggerAddSiteDialog by remember { mutableStateOf(false) }

    LaunchedEffect(state.toastMessage) {
        val msg = state.toastMessage ?: return@LaunchedEffect
        snackbarHostState.showSnackbar(msg, duration = SnackbarDuration.Short)
        vm.clearToast()
    }

    LaunchedEffect(state.exportedJson) {
        val json = state.exportedJson ?: return@LaunchedEffect
        val sendIntent = Intent(Intent.ACTION_SEND).apply {
            type = "application/json"
            putExtra(Intent.EXTRA_SUBJECT, "RelayHub 脱敏备份 JSON")
            putExtra(Intent.EXTRA_TEXT, json)
        }
        context.startActivity(Intent.createChooser(sendIntent, "导出 RelayHub JSON 备份"))
        vm.clearExportedJson()
    }

    RelayHubTheme(darkTheme = state.darkTheme) {
        Scaffold(
            topBar = {
                TopAppBar(
                    navigationIcon = {
                        Image(
                            painter = painterResource(id = R.drawable.ic_relayhub_logo),
                            contentDescription = "联枢 Logo",
                            modifier = Modifier
                                .padding(start = 12.dp, end = 4.dp)
                                .size(28.dp)
                        )
                    },
                    title = {
                        Column {
                            Text(
                                text = state.currentTab.label,
                                fontWeight = FontWeight.Bold,
                                fontSize = 18.sp,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis
                            )
                            Text(
                                text = if (state.currentTab == BottomTab.SETTINGS) {
                                    "${state.settingsTab.label} · ${state.settingsTab.desc}"
                                } else {
                                    state.currentTab.subtitle
                                },
                                fontSize = 11.sp,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis
                            )
                        }
                    },
                    actions = {
                        IconButton(onClick = { vm.refreshCurrentTab() }) {
                            Icon(Icons.Outlined.Refresh, contentDescription = "刷新")
                        }
                        IconButton(onClick = { vm.syncAllSites() }) {
                            Icon(Icons.Outlined.Sync, contentDescription = "同步全部")
                        }
                        IconButton(onClick = { vm.toggleTheme() }) {
                            Icon(
                                imageVector = if (state.darkTheme) Icons.Outlined.LightMode else Icons.Outlined.DarkMode,
                                contentDescription = "切换主题"
                            )
                        }
                    },
                    colors = TopAppBarDefaults.topAppBarColors(
                        containerColor = MaterialTheme.colorScheme.surface
                    )
                )
            },
            bottomBar = {
                RelayBottomBar(
                    currentTab = state.currentTab,
                    siteCount = state.sites.size,
                    onSelect = { vm.selectTab(it) }
                )
            },
            snackbarHost = { SnackbarHost(snackbarHostState) }
        ) { innerPadding ->
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .padding(innerPadding)
            ) {
                Column(modifier = Modifier.fillMaxSize()) {
                    EngineStatusBanner(
                        status = state.engineStatus,
                        onRetry = { vm.startEngineAndLoad() },
                        onOpenSettings = {
                            vm.selectTab(BottomTab.SETTINGS)
                            vm.selectSettingsTab(SettingsTab.NETWORK)
                        }
                    )

                    Box(modifier = Modifier.weight(1f)) {
                        when (state.currentTab) {
                            BottomTab.DASHBOARD -> DashboardScreen(
                                dashboard = state.dashboard,
                                loading = state.loading,
                                onSyncAll = { vm.syncAllSites() },
                                onCheckinAll = { vm.checkinAllSites() },
                                onOpenAddSite = {
                                    triggerAddSiteDialog = true
                                    vm.selectTab(BottomTab.SITES)
                                }
                            )

                            BottomTab.SITES -> SitesScreen(
                                sites = state.sites,
                                loading = state.loading,
                                passwordChangeEnabled = state.settings.passwordChangeEnabled,
                                passwordResults = state.passwordResults,
                                onAddSite = { input, done -> vm.addSite(input, done) },
                                onBulkAdd = { raw, done -> vm.bulkAddSites(raw, done) },
                                onUpdateSite = { id, input, done -> vm.updateSite(id, input, done) },
                                onDeleteSite = { id -> vm.deleteSite(id) },
                                onSyncSite = { id -> vm.syncSite(id) },
                                onLoginSite = { id -> vm.loginSite(id) },
                                onCheckinSite = { id -> vm.checkinSite(id) },
                                onSyncModels = { id -> vm.syncSiteModels(id) },
                                onCheckinAll = { vm.checkinAllSites() },
                                onPasswordChange = { ids, dry -> vm.runPasswordChange(ids, dry) },
                                onClearPasswordResults = { vm.clearPasswordResults() },
                                externalShowAddDialog = triggerAddSiteDialog,
                                onDismissExternalAddDialog = { triggerAddSiteDialog = false }
                            )

                            BottomTab.MODELS -> ModelsScreen(
                                plaza = state.modelPlaza,
                                query = state.modelQuery,
                                selectedTag = state.modelTag,
                                sort = state.modelSort,
                                pricedOnly = state.modelPricedOnly,
                                loading = state.loading,
                                onUpdateFilters = { q, tag, sort, priced ->
                                    vm.updateModelFilters(
                                        query = q,
                                        tag = tag,
                                        sort = sort,
                                        pricedOnly = priced
                                    )
                                }
                            )

                            BottomTab.LOGS -> LogsScreen(
                                logsPage = state.logsPage,
                                sites = state.sites,
                                logModels = state.logModels,
                                selectedSiteId = state.logSiteId,
                                selectedModel = state.logModel,
                                loading = state.loading,
                                onFilterChange = { siteId, model ->
                                    vm.updateLogFilters(siteId = siteId, model = model)
                                },
                                onPageChange = { page -> vm.loadLogs(page) }
                            )

                            BottomTab.ANALYSIS -> AnalysisScreen(
                                analysis = state.analysis,
                                loading = state.loading
                            )

                            BottomTab.SETTINGS -> SettingsScreen(
                                activeTab = state.settingsTab,
                                engineMode = state.engineMode,
                                remoteUrl = state.remoteUrl,
                                remoteBasicAuth = state.remoteBasicAuth,
                                engineStatus = state.engineStatus,
                                settingsDraft = state.settingsDraft,
                                isSettingsDirty = state.isSettingsDirty,
                                rulesDraft = state.rulesDraft,
                                isRulesDirty = state.isRulesDirty,
                                meta = state.meta,
                                syncRuns = state.syncRuns,
                                notifyBindings = state.notifyBindings,
                                onSelectTab = { vm.selectSettingsTab(it) },
                                onUpdateConnection = { mode, url, auth ->
                                    vm.updateConnectionConfig(mode, url, auth)
                                },
                                onEditSettings = { vm.editSettings(it) },
                                onSaveSettings = { vm.saveSettings() },
                                onRefreshProxy = { vm.refreshProxyPool() },
                                onEditRules = { vm.editRulesDraft(it) },
                                onSaveRules = { vm.saveRules() },
                                onExportJson = { vm.exportBackupJson() }
                            )
                        }
                    }
                }

                // Busy progress pill
                state.busyAction?.let { label ->
                    Surface(
                        modifier = Modifier
                            .align(Alignment.BottomCenter)
                            .padding(bottom = 16.dp),
                        shape = MaterialTheme.shapes.large,
                        tonalElevation = 6.dp,
                        shadowElevation = 6.dp
                    ) {
                        Row(
                            modifier = Modifier.padding(horizontal = 16.dp, vertical = 10.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(10.dp)
                        ) {
                            CircularProgressIndicator(modifier = Modifier.size(18.dp), strokeWidth = 2.dp)
                            Text(text = label, fontSize = 13.sp)
                        }
                    }
                }
            }
        }
    }
}
