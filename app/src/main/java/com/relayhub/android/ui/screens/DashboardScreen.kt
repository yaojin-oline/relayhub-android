package com.relayhub.android.ui.screens

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.CheckCircle
import androidx.compose.material.icons.outlined.Sync
import androidx.compose.material3.*
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.relayhub.android.data.model.DashboardData
import com.relayhub.android.ui.components.*
import com.relayhub.android.ui.theme.SemanticDanger
import com.relayhub.android.ui.theme.SemanticOk
import com.relayhub.android.ui.theme.SemanticWarn

@Composable
fun DashboardScreen(
    dashboard: DashboardData?,
    loading: Boolean,
    onSyncAll: () -> Unit,
    onCheckinAll: () -> Unit,
    onOpenAddSite: () -> Unit
) {
    if (dashboard == null && loading) {
        Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            CircularProgressIndicator()
        }
        return
    }

    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        // Quick Action Row
        item {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                Button(
                    onClick = onOpenAddSite,
                    modifier = Modifier.weight(1f),
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 10.dp)
                ) {
                    Icon(Icons.Outlined.Add, contentDescription = null, modifier = Modifier.size(16.dp))
                    Spacer(Modifier.width(4.dp))
                    Text("添加站点", fontSize = 13.sp, maxLines = 1)
                }
                FilledTonalButton(
                    onClick = onSyncAll,
                    modifier = Modifier.weight(1f),
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 10.dp)
                ) {
                    Icon(Icons.Outlined.Sync, contentDescription = null, modifier = Modifier.size(16.dp))
                    Spacer(Modifier.width(4.dp))
                    Text("同步全部", fontSize = 13.sp, maxLines = 1)
                }
                OutlinedButton(
                    onClick = onCheckinAll,
                    modifier = Modifier.weight(1f),
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 10.dp)
                ) {
                    Icon(Icons.Outlined.CheckCircle, contentDescription = null, modifier = Modifier.size(16.dp))
                    Spacer(Modifier.width(4.dp))
                    Text("一键签到", fontSize = 13.sp, maxLines = 1)
                }
            }
        }

        if (dashboard == null) {
            item {
                EmptyStateCard(
                    title = "暂无仪表盘数据",
                    subtitle = "添加第一个 AI API 中转站后即可自动同步余额、消耗与模型报价",
                    actionLabel = "添加中转站",
                    onAction = onOpenAddSite
                )
            }
            return@LazyColumn
        }

        // 2x2 KPI Grid
        item {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                KpiCard(
                    label = "今日消耗",
                    value = formatCny(dashboard.todayCost),
                    sub = "近 7 天 ${formatCny(dashboard.weekCost)}",
                    accent = MaterialTheme.colorScheme.primary,
                    modifier = Modifier.weight(1f)
                )
                KpiCard(
                    label = "账户总余额",
                    value = formatCny(dashboard.totalBalance),
                    sub = "累计已用 ${formatCny(dashboard.totalUsed)}",
                    accent = SemanticOk,
                    modifier = Modifier.weight(1f)
                )
            }
        }

        item {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                KpiCard(
                    label = "站点健康度",
                    value = "${dashboard.healthySites} / ${dashboard.siteCount}",
                    sub = if (dashboard.errorSites > 0) "${dashboard.errorSites} 个异常" else "全部正常",
                    accent = if (dashboard.errorSites > 0) SemanticDanger else SemanticOk,
                    modifier = Modifier.weight(1f)
                )
                KpiCard(
                    label = "今日签到",
                    value = "${dashboard.checkin.done} / ${dashboard.checkin.available}",
                    sub = if (dashboard.checkin.available > dashboard.checkin.done) "有站点待签到" else "已全部完成",
                    accent = if (dashboard.checkin.available > dashboard.checkin.done) SemanticWarn else SemanticOk,
                    modifier = Modifier.weight(1f)
                )
            }
        }

        // 14-day Trend Chart (Pure Compose Canvas)
        item {
            SectionCard(
                title = "近 14 天消耗趋势",
                subtitle = "更新于 ${formatIsoShort(dashboard.updatedAt)}"
            ) {
                MultiSeriesTrendChart(
                    days = dashboard.days,
                    series = dashboard.series
                )
            }
        }

        // Top Models
        if (dashboard.topModels.isNotEmpty()) {
            item {
                val maxCost = dashboard.topModels.maxOf { it.cost }.coerceAtLeast(0.01)
                SectionCard(
                    title = "模型消耗 TOP ${dashboard.topModels.size}",
                    subtitle = "按人民币折算费用排序"
                ) {
                    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        dashboard.topModels.forEachIndexed { idx, m ->
                            Column {
                                Row(
                                    modifier = Modifier.fillMaxWidth(),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                    verticalAlignment = Alignment.CenterVertically
                                ) {
                                    Text(
                                        text = "${idx + 1}. ${m.model}",
                                        fontSize = 13.sp,
                                        fontWeight = FontWeight.Medium,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                        modifier = Modifier.weight(1f)
                                    )
                                    Spacer(Modifier.width(8.dp))
                                    Text(
                                        text = "${formatCny(m.cost)} · ${m.requests}次",
                                        fontSize = 12.sp,
                                        fontFamily = FontFamily.Monospace,
                                        color = MaterialTheme.colorScheme.onSurfaceVariant
                                    )
                                }
                                Spacer(Modifier.height(4.dp))
                                LinearProgressIndicator(
                                    progress = { (m.cost / maxCost).toFloat().coerceIn(0f, 1f) },
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .height(6.dp),
                                )
                            }
                        }
                    }
                }
            }
        }

        // Top Sites
        if (dashboard.topSites.isNotEmpty()) {
            item {
                SectionCard(
                    title = "站点消耗 TOP ${dashboard.topSites.size}",
                    subtitle = "含当前剩余余额"
                ) {
                    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        dashboard.topSites.forEach { site ->
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                SiteAvatar(name = site.name, avatarPath = site.avatar, size = 34.dp)
                                Spacer(Modifier.width(10.dp))
                                Column(modifier = Modifier.weight(1f)) {
                                    Text(
                                        text = site.name.ifBlank { site.domain },
                                        fontWeight = FontWeight.SemiBold,
                                        fontSize = 13.sp,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis
                                    )
                                    Text(
                                        text = "余额 ${formatCny(site.balance)} · ${site.requests} 次请求",
                                        fontSize = 11.sp,
                                        color = MaterialTheme.colorScheme.onSurfaceVariant
                                    )
                                }
                                Text(
                                    text = formatCny(site.cost),
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.SemiBold,
                                    color = MaterialTheme.colorScheme.primary
                                )
                            }
                        }
                    }
                }
            }
        }
    }
}
