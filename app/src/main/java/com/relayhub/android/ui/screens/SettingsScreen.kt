package com.relayhub.android.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.relayhub.android.data.local.EngineMode
import com.relayhub.android.data.model.AppSettings
import com.relayhub.android.data.model.MetaData
import com.relayhub.android.data.model.NotifyBinding
import com.relayhub.android.data.model.SyncRun
import com.relayhub.android.service.EngineStatus
import com.relayhub.android.ui.components.SectionCard
import com.relayhub.android.ui.components.StatusPill
import com.relayhub.android.ui.components.formatIsoShort
import com.relayhub.android.ui.navigation.SettingsTab
import com.relayhub.android.ui.theme.SemanticDanger
import com.relayhub.android.ui.theme.SemanticOk
import com.relayhub.android.ui.theme.SemanticWarn

/**
 * 设置页面：将原侧边栏「设置」下的 6 个细则子项迁移至页面顶部导航栏（ScrollableTabRow）。
 */
@Composable
fun SettingsScreen(
    activeTab: SettingsTab,
    engineMode: EngineMode,
    remoteUrl: String,
    remoteBasicAuth: String,
    engineStatus: EngineStatus,
    settingsDraft: AppSettings,
    isSettingsDirty: Boolean,
    rulesDraft: String,
    isRulesDirty: Boolean,
    meta: MetaData?,
    syncRuns: List<SyncRun>,
    notifyBindings: List<NotifyBinding>,
    onSelectTab: (SettingsTab) -> Unit,
    onUpdateConnection: (EngineMode, String, String) -> Unit,
    onEditSettings: ((AppSettings) -> AppSettings) -> Unit,
    onSaveSettings: () -> Unit,
    onRefreshProxy: () -> Unit,
    onEditRules: (String) -> Unit,
    onSaveRules: () -> Unit,
    onExportJson: () -> Unit
) {
    val selectedIndex = SettingsTab.entries.indexOf(activeTab).coerceAtLeast(0)

    Column(modifier = Modifier.fillMaxSize()) {
        // 设置细则顶部导航栏（ScrollableTabRow）
        ScrollableTabRow(
            selectedTabIndex = selectedIndex,
            edgePadding = 12.dp,
            containerColor = MaterialTheme.colorScheme.surface,
            contentColor = MaterialTheme.colorScheme.primary
        ) {
            SettingsTab.entries.forEach { tab ->
                val isDirty = (tab.dirtyGroup == "settings" && isSettingsDirty) ||
                    (tab.dirtyGroup == "rules" && isRulesDirty)
                Tab(
                    selected = tab == activeTab,
                    onClick = { onSelectTab(tab) },
                    text = {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(5.dp)
                        ) {
                            Icon(
                                imageVector = tab.icon,
                                contentDescription = null,
                                modifier = Modifier.size(16.dp)
                            )
                            Text(
                                text = tab.label,
                                fontSize = 13.sp,
                                fontWeight = if (tab == activeTab) FontWeight.SemiBold else FontWeight.Normal
                            )
                            if (isDirty) {
                                Box(
                                    modifier = Modifier
                                        .size(6.dp)
                                        .clip(CircleShape)
                                        .background(SemanticWarn)
                                )
                            }
                        }
                    }
                )
            }
        }

        // Unsaved changes bar
        val showSaveBar = (activeTab.dirtyGroup == "settings" && isSettingsDirty) ||
            (activeTab.dirtyGroup == "rules" && isRulesDirty)
        if (showSaveBar) {
            Surface(
                color = MaterialTheme.colorScheme.primaryContainer.copy(alpha = 0.45f),
                modifier = Modifier.fillMaxWidth()
            ) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 16.dp, vertical = 8.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Text(
                        text = "有未保存的更改",
                        fontSize = 13.sp,
                        fontWeight = FontWeight.Medium,
                        color = MaterialTheme.colorScheme.onPrimaryContainer
                    )
                    Button(
                        onClick = {
                            if (activeTab == SettingsTab.RULES) onSaveRules() else onSaveSettings()
                        },
                        contentPadding = PaddingValues(horizontal = 14.dp, vertical = 6.dp)
                    ) {
                        Text("保存配置", fontSize = 12.sp)
                    }
                }
            }
        }

        // Tab Body
        when (activeTab) {
            SettingsTab.NETWORK -> NetworkSettingsTab(
                engineMode = engineMode,
                remoteUrl = remoteUrl,
                remoteBasicAuth = remoteBasicAuth,
                engineStatus = engineStatus,
                draft = settingsDraft,
                onUpdateConnection = onUpdateConnection,
                onEdit = onEditSettings,
                onRefreshProxy = onRefreshProxy,
                onSave = onSaveSettings
            )

            SettingsTab.AUTO -> AutomationSettingsTab(
                draft = settingsDraft,
                bindings = notifyBindings,
                onEdit = onEditSettings,
                onSave = onSaveSettings
            )

            SettingsTab.MODEL -> ModelProfileSettingsTab(
                draft = settingsDraft,
                onEdit = onEditSettings,
                onSave = onSaveSettings
            )

            SettingsTab.RULES -> RulesSettingsTab(
                rulesDraft = rulesDraft,
                onEditRules = onEditRules,
                onSaveRules = onSaveRules
            )

            SettingsTab.DATA -> DataBackupSettingsTab(
                meta = meta,
                onExportJson = onExportJson
            )

            SettingsTab.RUNS -> SyncRunsSettingsTab(
                runs = syncRuns
            )
        }
    }
}

@Composable
private fun NetworkSettingsTab(
    engineMode: EngineMode,
    remoteUrl: String,
    remoteBasicAuth: String,
    engineStatus: EngineStatus,
    draft: AppSettings,
    onUpdateConnection: (EngineMode, String, String) -> Unit,
    onEdit: ((AppSettings) -> AppSettings) -> Unit,
    onRefreshProxy: () -> Unit,
    onSave: () -> Unit
) {
    var mode by remember(engineMode) { mutableStateOf(engineMode) }
    var urlInput by remember(remoteUrl) { mutableStateOf(remoteUrl) }
    var authInput by remember(remoteBasicAuth) { mutableStateOf(remoteBasicAuth) }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        SectionCard(
            title = "Android 核心运行模式",
            subtitle = engineStatus.message
        ) {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                FilterChip(
                    selected = mode == EngineMode.EMBEDDED,
                    onClick = { mode = EngineMode.EMBEDDED },
                    label = { Text("进程内 Go 直连（零端口）") }
                )
                FilterChip(
                    selected = mode == EngineMode.REMOTE,
                    onClick = { mode = EngineMode.REMOTE },
                    label = { Text("连接远程 RelayHub") }
                )
            }
            if (mode == EngineMode.REMOTE) {
                Spacer(Modifier.height(8.dp))
                OutlinedTextField(
                    value = urlInput,
                    onValueChange = { urlInput = it },
                    label = { Text("远程服务地址") },
                    placeholder = { Text("http://192.168.1.100:8787") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                Spacer(Modifier.height(6.dp))
                OutlinedTextField(
                    value = authInput,
                    onValueChange = { authInput = it },
                    label = { Text("Basic Auth（可选，格式 user:pass）") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
            }
            Spacer(Modifier.height(8.dp))
            FilledTonalButton(onClick = { onUpdateConnection(mode, urlInput, authInput) }) {
                Text("应用并重连核心")
            }
        }

        SectionCard(
            title = "网络、指纹与代理池",
            subtitle = "配置 uTLS 模拟指纹、固定代理或订阅代理池"
        ) {
            OutlinedTextField(
                value = draft.cfImpersonate,
                onValueChange = { v -> onEdit { it.copy(cfImpersonate = v) } },
                label = { Text("uTLS 浏览器指纹") },
                singleLine = true,
                modifier = Modifier.fillMaxWidth()
            )
            Spacer(Modifier.height(8.dp))
            OutlinedTextField(
                value = draft.proxy,
                onValueChange = { v -> onEdit { it.copy(proxy = v) } },
                label = { Text("固定代理（http / socks5）") },
                singleLine = true,
                modifier = Modifier.fillMaxWidth()
            )
            Spacer(Modifier.height(8.dp))
            OutlinedTextField(
                value = draft.proxySubscription,
                onValueChange = { v -> onEdit { it.copy(proxySubscription = v) } },
                label = { Text("代理订阅 URL") },
                singleLine = true,
                modifier = Modifier.fillMaxWidth()
            )
            Spacer(Modifier.height(8.dp))
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Text(
                    text = "当前可用节点：${draft.proxySubNodeCount}",
                    fontSize = 12.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
                OutlinedButton(onClick = onRefreshProxy) {
                    Text("刷新代理池", fontSize = 12.sp)
                }
            }
            Spacer(Modifier.height(8.dp))
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Text("校验 HTTPS TLS 证书", fontSize = 13.sp)
                Switch(
                    checked = draft.verifyTls,
                    onCheckedChange = { checked -> onEdit { it.copy(verifyTls = checked) } }
                )
            }
        }

        SectionCard(
            title = "Cloudflare 与人机验证后备",
            subtitle = "移动端无桌面浏览器时推荐配置 FlareSolverr 或第三方验证码服务"
        ) {
            OutlinedTextField(
                value = draft.flareSolverrUrl,
                onValueChange = { v -> onEdit { it.copy(flareSolverrUrl = v) } },
                label = { Text("FlareSolverr 地址") },
                placeholder = { Text("http://192.168.1.10:8191/v1") },
                singleLine = true,
                modifier = Modifier.fillMaxWidth()
            )
            Spacer(Modifier.height(8.dp))
            OutlinedTextField(
                value = draft.captchaProvider,
                onValueChange = { v -> onEdit { it.copy(captchaProvider = v) } },
                label = { Text("验证码服务（2captcha / capsolver）") },
                singleLine = true,
                modifier = Modifier.fillMaxWidth()
            )
            Spacer(Modifier.height(8.dp))
            OutlinedTextField(
                value = draft.captchaApiKey ?: "",
                onValueChange = { v -> onEdit { it.copy(captchaApiKey = v) } },
                label = { Text(if (draft.captchaApiKeyConfigured) "API Key（已配置，留空保持）" else "验证码 API Key") },
                singleLine = true,
                modifier = Modifier.fillMaxWidth()
            )
            Spacer(Modifier.height(10.dp))
            Button(onClick = onSave, modifier = Modifier.fillMaxWidth()) {
                Text("保存网络与验证设置")
            }
        }
    }
}

@Composable
private fun AutomationSettingsTab(
    draft: AppSettings,
    bindings: List<NotifyBinding>,
    onEdit: ((AppSettings) -> AppSettings) -> Unit,
    onSave: () -> Unit
) {
    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        SectionCard(title = "调度与同步策略") {
            IntSettingField("全量同步间隔（分钟）", draft.syncIntervalMinutes) { v ->
                onEdit { it.copy(syncIntervalMinutes = v) }
            }
            Spacer(Modifier.height(8.dp))
            IntSettingField("同步并发数（1-32）", draft.syncConcurrency) { v ->
                onEdit { it.copy(syncConcurrency = v) }
            }
            Spacer(Modifier.height(8.dp))
            IntSettingField("每日模型价格刷新小时（0-23）", draft.modelSyncHour) { v ->
                onEdit { it.copy(modelSyncHour = v) }
            }
            Spacer(Modifier.height(8.dp))
            IntSettingField("新站点日志回填天数", draft.logBackfillDays) { v ->
                onEdit { it.copy(logBackfillDays = v) }
            }
            Spacer(Modifier.height(8.dp))
            IntSettingField("单次同步最大翻页数", draft.maxPagesPerSync) { v ->
                onEdit { it.copy(maxPagesPerSync = v) }
            }
            Spacer(Modifier.height(8.dp))
            SwitchRow("自动每日签到", draft.autoCheckin) { c ->
                onEdit { it.copy(autoCheckin = c) }
            }
            SwitchRow("允许手动批量改密（默认关闭）", draft.passwordChangeEnabled) { c ->
                onEdit { it.copy(passwordChangeEnabled = c) }
            }
        }

        SectionCard(
            title = "异常消费通知推送",
            subtitle = "已绑定通道数：${bindings.size}"
        ) {
            SwitchRow("开启通知推送", draft.notifyEnabled) { c ->
                onEdit { it.copy(notifyEnabled = c) }
            }
            SwitchRow("启用 SMTP 邮件通知", draft.smtpEnabled) { c ->
                onEdit { it.copy(smtpEnabled = c) }
            }
            if (draft.smtpEnabled) {
                OutlinedTextField(
                    value = draft.smtpHost,
                    onValueChange = { v -> onEdit { it.copy(smtpHost = v) } },
                    label = { Text("SMTP 服务器") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                Spacer(Modifier.height(6.dp))
                OutlinedTextField(
                    value = draft.smtpFrom,
                    onValueChange = { v -> onEdit { it.copy(smtpFrom = v) } },
                    label = { Text("发件邮箱") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
            }
            Spacer(Modifier.height(10.dp))
            Button(onClick = onSave, modifier = Modifier.fillMaxWidth()) {
                Text("保存自动化与同步设置")
            }
        }
    }
}

@Composable
private fun ModelProfileSettingsTab(
    draft: AppSettings,
    onEdit: ((AppSettings) -> AppSettings) -> Unit,
    onSave: () -> Unit
) {
    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        SectionCard(
            title = "模型标签提取正则",
            subtitle = "第 1 捕获组为标签，第 2 捕获组为标准模型名"
        ) {
            OutlinedTextField(
                value = draft.modelTagRegex,
                onValueChange = { v -> onEdit { it.copy(modelTagRegex = v) } },
                label = { Text("正则表达式") },
                singleLine = true,
                modifier = Modifier.fillMaxWidth()
            )
        }

        SectionCard(title = "用量画像建模参数") {
            DoubleSettingField("异常日剔除阈值倍率（默认 2.0）", draft.profileThreshold) { v ->
                onEdit { it.copy(profileThreshold = v) }
            }
            Spacer(Modifier.height(8.dp))
            DoubleSettingField("预警倍率阈值（默认 1.3）", draft.profileWarningThreshold) { v ->
                onEdit { it.copy(profileWarningThreshold = v) }
            }
            Spacer(Modifier.height(8.dp))
            IntSettingField("基准建模天数（默认 7）", draft.profileBaselineDays) { v ->
                onEdit { it.copy(profileBaselineDays = v) }
            }
            Spacer(Modifier.height(8.dp))
            IntSettingField("最少有效样本天数（默认 3）", draft.profileMinSamples) { v ->
                onEdit { it.copy(profileMinSamples = v) }
            }
            Spacer(Modifier.height(10.dp))
            Button(onClick = onSave, modifier = Modifier.fillMaxWidth()) {
                Text("保存模型与画像设置")
            }
        }
    }
}

@Composable
private fun RulesSettingsTab(
    rulesDraft: String,
    onEditRules: (String) -> Unit,
    onSaveRules: () -> Unit
) {
    Column(
        modifier = Modifier
            .fillMaxSize()
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp)
    ) {
        Text(
            text = "编辑 domain_rules.json（按域名后缀覆盖二改站点路径与价格倍率，enabled 为 true 生效）",
            fontSize = 12.sp,
            color = MaterialTheme.colorScheme.onSurfaceVariant
        )
        OutlinedTextField(
            value = rulesDraft,
            onValueChange = onEditRules,
            textStyle = LocalTextStyle.current.copy(
                fontFamily = FontFamily.Monospace,
                fontSize = 12.sp
            ),
            modifier = Modifier
                .fillMaxWidth()
                .weight(1f)
        )
        Button(onClick = onSaveRules, modifier = Modifier.fillMaxWidth()) {
            Text("校验并保存域名规则")
        }
    }
}

@Composable
private fun DataBackupSettingsTab(
    meta: MetaData?,
    onExportJson: () -> Unit
) {
    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        SectionCard(
            title = "本地数据库概览",
            subtitle = "核心版本：${meta?.version ?: "—"} · 目录：${meta?.dataDir ?: "—"}"
        ) {
            val counts = meta?.dbCounts.orEmpty()
            if (counts.isEmpty()) {
                Text("暂无统计数据", fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
            } else {
                counts.entries.forEach { (k, v) ->
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(vertical = 4.dp),
                        horizontalArrangement = Arrangement.SpaceBetween
                    ) {
                        Text(k, fontSize = 13.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        Text(v.toString(), fontFamily = FontFamily.Monospace, fontWeight = FontWeight.SemiBold)
                    }
                }
            }
        }

        SectionCard(
            title = "导出脱敏备份 JSON",
            subtitle = "导出站点清单、历史消费统计、模型价格与域名规则（不包含密码与会话凭据）"
        ) {
            Button(onClick = onExportJson, modifier = Modifier.fillMaxWidth()) {
                Text("导出并分享 JSON 备份")
            }
        }
    }
}

@Composable
private fun SyncRunsSettingsTab(runs: List<SyncRun>) {
    if (runs.isEmpty()) {
        Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            Text("暂无同步任务记录", color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        return
    }
    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp)
    ) {
        items(runs, key = { it.id }) { run ->
            val ok = run.status.equals("ok", ignoreCase = true) || run.status.equals("success", ignoreCase = true)
            SectionCard {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Text(
                        text = "#${run.id} · ${run.kind}",
                        fontWeight = FontWeight.SemiBold,
                        fontSize = 13.sp
                    )
                    StatusPill(
                        text = run.status.ifBlank { "unknown" },
                        color = if (ok) SemanticOk else SemanticDanger
                    )
                }
                if (run.message.isNotBlank()) {
                    Spacer(Modifier.height(4.dp))
                    Text(run.message, fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                Spacer(Modifier.height(4.dp))
                Text(
                    text = "${formatIsoShort(run.startedAt)} → ${formatIsoShort(run.finishedAt)}",
                    fontSize = 11.sp,
                    fontFamily = FontFamily.Monospace,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
            }
        }
    }
}

@Composable
private fun SwitchRow(label: String, checked: Boolean, onCheckedChange: (Boolean) -> Unit) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 4.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically
    ) {
        Text(label, fontSize = 13.sp, modifier = Modifier.weight(1f))
        Switch(checked = checked, onCheckedChange = onCheckedChange)
    }
}

@Composable
private fun IntSettingField(label: String, value: Int, onChange: (Int) -> Unit) {
    var text by remember(value) { mutableStateOf(value.toString()) }
    OutlinedTextField(
        value = text,
        onValueChange = { raw ->
            text = raw
            raw.toIntOrNull()?.let(onChange)
        },
        label = { Text(label) },
        singleLine = true,
        modifier = Modifier.fillMaxWidth()
    )
}

@Composable
private fun DoubleSettingField(label: String, value: Double, onChange: (Double) -> Unit) {
    var text by remember(value) { mutableStateOf(value.toString()) }
    OutlinedTextField(
        value = text,
        onValueChange = { raw ->
            text = raw
            raw.toDoubleOrNull()?.let(onChange)
        },
        label = { Text(label) },
        singleLine = true,
        modifier = Modifier.fillMaxWidth()
    )
}
