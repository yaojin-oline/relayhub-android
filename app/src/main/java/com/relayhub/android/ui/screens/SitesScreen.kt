package com.relayhub.android.ui.screens

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.relayhub.android.data.model.PasswordChangeResult
import com.relayhub.android.data.model.SiteInput
import com.relayhub.android.data.model.SiteView
import com.relayhub.android.ui.components.*
import com.relayhub.android.ui.theme.SemanticDanger
import com.relayhub.android.ui.theme.SemanticOk
import com.relayhub.android.ui.theme.SemanticWarn

@Composable
fun SitesScreen(
    sites: List<SiteView>,
    loading: Boolean,
    passwordChangeEnabled: Boolean,
    passwordResults: List<PasswordChangeResult>?,
    onAddSite: (SiteInput, () -> Unit) -> Unit,
    onBulkAdd: (String, () -> Unit) -> Unit,
    onUpdateSite: (Long, SiteInput, () -> Unit) -> Unit,
    onDeleteSite: (Long) -> Unit,
    onSyncSite: (Long) -> Unit,
    onLoginSite: (Long) -> Unit,
    onCheckinSite: (Long) -> Unit,
    onSyncModels: (Long) -> Unit,
    onCheckinAll: () -> Unit,
    onPasswordChange: (List<Long>, Boolean) -> Unit,
    onClearPasswordResults: () -> Unit,
    externalShowAddDialog: Boolean,
    onDismissExternalAddDialog: () -> Unit
) {
    var search by remember { mutableStateOf("") }
    var filter by remember { mutableStateOf("all") }
    var showAddDialog by remember { mutableStateOf(false) }
    var editingSite by remember { mutableStateOf<SiteView?>(null) }
    var deletingSite by remember { mutableStateOf<SiteView?>(null) }
    var showBulkDialog by remember { mutableStateOf(false) }
    var showBatchPwdDialog by remember { mutableStateOf(false) }

    LaunchedEffect(externalShowAddDialog) {
        if (externalShowAddDialog) {
            showAddDialog = true
            onDismissExternalAddDialog()
        }
    }

    val filtered = remember(sites, search, filter) {
        sites.filter { s ->
            val matchQuery = search.isBlank() ||
                s.name.contains(search, ignoreCase = true) ||
                s.domain.contains(search, ignoreCase = true) ||
                s.account.contains(search, ignoreCase = true) ||
                s.remark.contains(search, ignoreCase = true)
            val matchFilter = when (filter) {
                "ok" -> s.status != "error"
                "error" -> s.status == "error"
                "checkin" -> s.checkinEnabled && !s.checkedInToday
                else -> true
            }
            matchQuery && matchFilter
        }
    }

    Column(modifier = Modifier.fillMaxSize()) {
        // Search + Actions header
        Column(modifier = Modifier.padding(horizontal = 16.dp, vertical = 10.dp)) {
            OutlinedTextField(
                value = search,
                onValueChange = { search = it },
                placeholder = { Text("搜索站点名、域名、账号或备注") },
                leadingIcon = { Icon(Icons.Outlined.Search, contentDescription = null) },
                singleLine = true,
                modifier = Modifier.fillMaxWidth()
            )
            Spacer(Modifier.height(8.dp))
            LazyRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                item {
                    FilterChip(
                        selected = filter == "all",
                        onClick = { filter = "all" },
                        label = { Text("全部 (${sites.size})") }
                    )
                }
                item {
                    FilterChip(
                        selected = filter == "ok",
                        onClick = { filter = "ok" },
                        label = { Text("正常 (${sites.count { it.status != "error" }})") }
                    )
                }
                item {
                    FilterChip(
                        selected = filter == "error",
                        onClick = { filter = "error" },
                        label = { Text("异常 (${sites.count { it.status == "error" }})") }
                    )
                }
                item {
                    FilterChip(
                        selected = filter == "checkin",
                        onClick = { filter = "checkin" },
                        label = { Text("待签到 (${sites.count { it.checkinEnabled && !it.checkedInToday }})") }
                    )
                }
            }
            Spacer(Modifier.height(8.dp))
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                Button(
                    onClick = { showAddDialog = true },
                    modifier = Modifier.weight(1f),
                    contentPadding = PaddingValues(horizontal = 8.dp)
                ) {
                    Text("+ 添加", fontSize = 12.sp)
                }
                FilledTonalButton(
                    onClick = { showBulkDialog = true },
                    modifier = Modifier.weight(1f),
                    contentPadding = PaddingValues(horizontal = 8.dp)
                ) {
                    Text("批量导入", fontSize = 12.sp)
                }
                OutlinedButton(
                    onClick = onCheckinAll,
                    modifier = Modifier.weight(1f),
                    contentPadding = PaddingValues(horizontal = 8.dp)
                ) {
                    Text("一键全签", fontSize = 12.sp)
                }
                if (passwordChangeEnabled) {
                    OutlinedButton(
                        onClick = { showBatchPwdDialog = true },
                        modifier = Modifier.weight(1f),
                        contentPadding = PaddingValues(horizontal = 8.dp)
                    ) {
                        Text("批量改密", fontSize = 12.sp)
                    }
                }
            }
        }

        if (loading && sites.isEmpty()) {
            Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                CircularProgressIndicator()
            }
        } else if (filtered.isEmpty()) {
            Box(modifier = Modifier.padding(16.dp)) {
                EmptyStateCard(
                    title = "没有匹配的站点",
                    subtitle = "点击上方「+ 添加」录入单个站点，或使用「批量导入」",
                    actionLabel = "添加中转站",
                    onAction = { showAddDialog = true }
                )
            }
        } else {
            LazyColumn(
                modifier = Modifier.fillMaxSize(),
                contentPadding = PaddingValues(horizontal = 16.dp, vertical = 6.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                items(filtered, key = { it.id }) { site ->
                    SiteCardItem(
                        site = site,
                        onSync = { onSyncSite(site.id) },
                        onCheckin = { onCheckinSite(site.id) },
                        onLogin = { onLoginSite(site.id) },
                        onSyncModels = { onSyncModels(site.id) },
                        onEdit = { editingSite = site },
                        onDelete = { deletingSite = site }
                    )
                }
            }
        }
    }

    if (showAddDialog || editingSite != null) {
        SiteEditorDialog(
            initial = editingSite,
            onDismiss = {
                showAddDialog = false
                editingSite = null
            },
            onSubmit = { input ->
                val target = editingSite
                if (target == null) {
                    onAddSite(input) { showAddDialog = false }
                } else {
                    onUpdateSite(target.id, input) { editingSite = null }
                }
            }
        )
    }

    if (showBulkDialog) {
        BulkImportDialog(
            onDismiss = { showBulkDialog = false },
            onSubmit = { text -> onBulkAdd(text) { showBulkDialog = false } }
        )
    }

    if (showBatchPwdDialog) {
        BatchPasswordDialog(
            sites = sites,
            results = passwordResults,
            onDismiss = {
                showBatchPwdDialog = false
                onClearPasswordResults()
            },
            onExecute = onPasswordChange
        )
    }

    deletingSite?.let { site ->
        AlertDialog(
            onDismissRequest = { deletingSite = null },
            title = { Text("删除站点") },
            text = { Text("确定删除「${site.name.ifBlank { site.domain }}」及其本地快照与日志？该操作不可撤销。") },
            confirmButton = {
                Button(
                    colors = ButtonDefaults.buttonColors(containerColor = SemanticDanger),
                    onClick = {
                        onDeleteSite(site.id)
                        deletingSite = null
                    }
                ) { Text("删除") }
            },
            dismissButton = {
                TextButton(onClick = { deletingSite = null }) { Text("取消") }
            }
        )
    }
}

@Composable
private fun SiteCardItem(
    site: SiteView,
    onSync: () -> Unit,
    onCheckin: () -> Unit,
    onLogin: () -> Unit,
    onSyncModels: () -> Unit,
    onEdit: () -> Unit,
    onDelete: () -> Unit
) {
    var menuOpen by remember { mutableStateOf(false) }

    SectionCard {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically
        ) {
            SiteAvatar(name = site.name.ifBlank { site.domain }, avatarPath = site.avatar, size = 38.dp)
            Spacer(Modifier.width(10.dp))
            Column(modifier = Modifier.weight(1f)) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text(
                        text = site.name.ifBlank { site.domain },
                        fontWeight = FontWeight.SemiBold,
                        fontSize = 15.sp,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false)
                    )
                    StatusPill(
                        text = site.detectedType.ifBlank { site.adapter.ifBlank { "auto" } },
                        color = MaterialTheme.colorScheme.primary
                    )
                }
                Text(
                    text = "${site.domain} · ${site.account}",
                    fontSize = 12.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis
                )
            }
            Box {
                IconButton(onClick = { menuOpen = true }) {
                    Icon(Icons.Outlined.MoreVert, contentDescription = "更多操作")
                }
                DropdownMenu(expanded = menuOpen, onDismissRequest = { menuOpen = false }) {
                    DropdownMenuItem(text = { Text("重新登录") }, onClick = { menuOpen = false; onLogin() })
                    DropdownMenuItem(text = { Text("刷新模型价格") }, onClick = { menuOpen = false; onSyncModels() })
                    DropdownMenuItem(text = { Text("编辑站点") }, onClick = { menuOpen = false; onEdit() })
                    DropdownMenuItem(
                        text = { Text("删除站点", color = SemanticDanger) },
                        onClick = { menuOpen = false; onDelete() }
                    )
                }
            }
        }

        Spacer(Modifier.height(10.dp))
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            MetricMini("余额", formatCny(site.balanceCny), SemanticOk)
            MetricMini("今日", formatCny(site.todayUsedCny), MaterialTheme.colorScheme.primary)
            MetricMini("近7天", formatCny(site.weekUsedCny), MaterialTheme.colorScheme.onSurface)
            MetricMini("历史", formatCny(site.totalUsedCny), MaterialTheme.colorScheme.onSurfaceVariant)
        }

        if (site.lastError.isNotBlank()) {
            Spacer(Modifier.height(8.dp))
            Text(
                text = "异常：${site.lastError}",
                fontSize = 11.sp,
                color = SemanticDanger,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis
            )
        }

        Spacer(Modifier.height(10.dp))
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically
        ) {
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                StatusPill(
                    text = if (site.status == "error") "异常" else "正常",
                    color = siteStatusColor(site.status)
                )
                if (site.checkinEnabled) {
                    StatusPill(
                        text = if (site.checkedInToday) "今日已签" else "待签到",
                        color = if (site.checkedInToday) SemanticOk else SemanticWarn
                    )
                }
            }
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                if (site.checkinEnabled && !site.checkedInToday) {
                    FilledTonalButton(
                        onClick = onCheckin,
                        contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
                        modifier = Modifier.height(32.dp)
                    ) {
                        Text("签到", fontSize = 12.sp)
                    }
                }
                OutlinedButton(
                    onClick = onSync,
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
                    modifier = Modifier.height(32.dp)
                ) {
                    Text("同步", fontSize = 12.sp)
                }
            }
        }
    }
}

@Composable
private fun MetricMini(label: String, value: String, color: androidx.compose.ui.graphics.Color) {
    Column {
        Text(label, fontSize = 10.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Text(value, fontSize = 13.sp, fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace, color = color)
    }
}

@Composable
private fun SiteEditorDialog(
    initial: SiteView?,
    onDismiss: () -> Unit,
    onSubmit: (SiteInput) -> Unit
) {
    var baseUrl by remember { mutableStateOf(initial?.baseUrl ?: "") }
    var account by remember { mutableStateOf(initial?.account ?: "") }
    var password by remember { mutableStateOf("") }
    var rate by remember { mutableStateOf((initial?.currencyRate ?: 1.0).toString()) }
    var remark by remember { mutableStateOf(initial?.remark ?: "") }
    var adapter by remember { mutableStateOf(initial?.adapter ?: "") }
    var cookies by remember { mutableStateOf("") }
    var accessToken by remember { mutableStateOf("") }
    var useProxy by remember { mutableStateOf(initial?.useProxy ?: false) }
    var showAdvanced by remember { mutableStateOf(false) }

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(if (initial == null) "添加中转站" else "编辑中转站") },
        text = {
            Column(
                modifier = Modifier.verticalScroll(rememberScrollState()),
                verticalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                OutlinedTextField(
                    value = baseUrl,
                    onValueChange = { baseUrl = it },
                    label = { Text("站点地址") },
                    placeholder = { Text("https://relay.example.com") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                OutlinedTextField(
                    value = account,
                    onValueChange = { account = it },
                    label = { Text("账号 / 邮箱") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                OutlinedTextField(
                    value = password,
                    onValueChange = { password = it },
                    label = { Text(if (initial == null) "密码" else "新密码（留空不改）") },
                    visualTransformation = PasswordVisualTransformation(),
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    OutlinedTextField(
                        value = rate,
                        onValueChange = { rate = it },
                        label = { Text("货币汇率 (￥)") },
                        singleLine = true,
                        modifier = Modifier.weight(1f)
                    )
                    OutlinedTextField(
                        value = remark,
                        onValueChange = { remark = it },
                        label = { Text("备注") },
                        singleLine = true,
                        modifier = Modifier.weight(1f)
                    )
                }
                TextButton(onClick = { showAdvanced = !showAdvanced }) {
                    Text(if (showAdvanced) "收起高级选项" else "展开高级选项（Cookie / Token / 代理）")
                }
                if (showAdvanced) {
                    OutlinedTextField(
                        value = adapter,
                        onValueChange = { adapter = it },
                        label = { Text("适配器类型（留空自动 / newapi / sub2api）") },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth()
                    )
                    OutlinedTextField(
                        value = cookies,
                        onValueChange = { cookies = it },
                        label = { Text("手动 Cookie（可选）") },
                        maxLines = 3,
                        modifier = Modifier.fillMaxWidth()
                    )
                    OutlinedTextField(
                        value = accessToken,
                        onValueChange = { accessToken = it },
                        label = { Text("Access Token（可选）") },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth()
                    )
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically
                    ) {
                        Text("该站点启用代理池", fontSize = 13.sp)
                        Switch(checked = useProxy, onCheckedChange = { useProxy = it })
                    }
                }
            }
        },
        confirmButton = {
            Button(
                enabled = baseUrl.isNotBlank() && account.isNotBlank(),
                onClick = {
                    onSubmit(
                        SiteInput(
                            baseUrl = baseUrl.trim(),
                            account = account.trim(),
                            password = password,
                            remark = remark.trim(),
                            currencyRate = rate.toDoubleOrNull() ?: 1.0,
                            adapter = adapter.trim(),
                            cookies = cookies.trim(),
                            accessToken = accessToken.trim(),
                            useProxy = useProxy
                        )
                    )
                }
            ) { Text("保存") }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) { Text("取消") }
        }
    )
}

@Composable
private fun BulkImportDialog(
    onDismiss: () -> Unit,
    onSubmit: (String) -> Unit
) {
    var text by remember { mutableStateOf("") }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("批量导入中转站") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(
                    text = "每行一条记录，逗号或制表符分隔：地址,账号,密码,汇率(可选),备注(可选)",
                    fontSize = 12.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
                OutlinedTextField(
                    value = text,
                    onValueChange = { text = it },
                    placeholder = { Text("https://a.example.com,user@mail.com,pass123,7.2,主力站") },
                    minLines = 5,
                    maxLines = 10,
                    modifier = Modifier.fillMaxWidth()
                )
            }
        },
        confirmButton = {
            Button(enabled = text.isNotBlank(), onClick = { onSubmit(text) }) {
                Text("开始导入")
            }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) { Text("取消") }
        }
    )
}

@Composable
private fun BatchPasswordDialog(
    sites: List<SiteView>,
    results: List<PasswordChangeResult>?,
    onDismiss: () -> Unit,
    onExecute: (List<Long>, Boolean) -> Unit
) {
    val selected = remember { mutableStateMapOf<Long, Boolean>() }
    val selectedIds = selected.filterValues { it }.keys.toList()

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("批量强密码轮换") },
        text = {
            Column(
                modifier = Modifier
                    .heightIn(max = 380.dp)
                    .verticalScroll(rememberScrollState()),
                verticalArrangement = Arrangement.spacedBy(6.dp)
            ) {
                Text(
                    text = "生成 20 位强密码并写回站点。建议先点击「仅预览」核对目标站点。",
                    fontSize = 12.sp,
                    color = SemanticWarn
                )
                sites.forEach { s ->
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically
                    ) {
                        Checkbox(
                            checked = selected[s.id] == true,
                            onCheckedChange = { selected[s.id] = it }
                        )
                        Text(
                            text = "${s.name.ifBlank { s.domain }} (${s.account})",
                            fontSize = 13.sp,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis
                        )
                    }
                }
                if (!results.isNullOrEmpty()) {
                    HorizontalDivider()
                    Text("执行结果：", fontWeight = FontWeight.SemiBold, fontSize = 13.sp)
                    results.forEach { r ->
                        Text(
                            text = "${r.siteName}: ${if (r.ok) "成功" else "失败"} · ${r.message}",
                            fontSize = 12.sp,
                            color = if (r.ok) SemanticOk else SemanticDanger
                        )
                    }
                }
            }
        },
        confirmButton = {
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                OutlinedButton(
                    enabled = selectedIds.isNotEmpty(),
                    onClick = { onExecute(selectedIds, true) }
                ) { Text("仅预览") }
                Button(
                    enabled = selectedIds.isNotEmpty(),
                    colors = ButtonDefaults.buttonColors(containerColor = SemanticDanger),
                    onClick = { onExecute(selectedIds, false) }
                ) { Text("确认改密") }
            }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) { Text("关闭") }
        }
    )
}
