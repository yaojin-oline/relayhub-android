package com.relayhub.android.ui.screens

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.*
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.relayhub.android.data.model.AnalysisData
import com.relayhub.android.ui.components.*
import com.relayhub.android.ui.theme.SemanticDanger
import com.relayhub.android.ui.theme.SemanticOk
import com.relayhub.android.ui.theme.SemanticWarn

@Composable
fun AnalysisScreen(
    analysis: AnalysisData?,
    loading: Boolean
) {
    if (analysis == null && loading) {
        Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            CircularProgressIndicator()
        }
        return
    }

    if (analysis == null) {
        Box(modifier = Modifier.padding(16.dp)) {
            EmptyStateCard(
                title = "暂无用量画像数据",
                subtitle = "持续同步调用日志后，系统会自动建立工作日与周末消耗基准并识别异常波动"
            )
        }
        return
    }

    val profile = analysis.profile

    LazyColumn(
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        item {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                KpiCard(
                    label = "工作日日均画像",
                    value = formatCny(analysis.weekdayAvg),
                    sub = "基准 ${formatCny(analysis.weekdayBaseline)}",
                    accent = MaterialTheme.colorScheme.primary,
                    modifier = Modifier.weight(1f)
                )
                KpiCard(
                    label = "周末日均画像",
                    value = formatCny(analysis.weekendAvg),
                    sub = "基准 ${formatCny(analysis.weekendBaseline)}",
                    accent = SemanticOk,
                    modifier = Modifier.weight(1f)
                )
            }
        }

        item {
            val devPct = (analysis.deviation * 100.0)
            val devColor = when {
                analysis.deviation >= profile.threshold -> SemanticDanger
                analysis.deviation >= profile.warningThreshold -> SemanticWarn
                else -> SemanticOk
            }
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                KpiCard(
                    label = "近 7 天偏差率",
                    value = String.format("%.1f%%", devPct),
                    sub = "实际 ${formatCny(profile.recent7Actual)} / 预期 ${formatCny(profile.recent7Expected)}",
                    accent = devColor,
                    modifier = Modifier.weight(1f)
                )
                KpiCard(
                    label = "样本分布",
                    value = "${profile.acceptedDays} / ${profile.rejectedDays}",
                    sub = "计入 ${profile.acceptedDays} 天 · 预警 ${profile.warningDays} · 异常 ${profile.rejectedDays}",
                    accent = MaterialTheme.colorScheme.onSurface,
                    modifier = Modifier.weight(1f)
                )
            }
        }

        if (profile.trendDetected) {
            item {
                val up = profile.trendDirection == "up"
                SectionCard(
                    title = if (up) "检测到持续上升趋势" else "检测到持续下降趋势",
                    subtitle = "连续波动已触发趋势观察窗口"
                ) {
                    StatusPill(
                        text = if (up) "连续上升 ${profile.consecutiveTrendUp} 天" else "连续下降 ${profile.consecutiveTrendDn} 天",
                        color = if (up) SemanticWarn else SemanticOk
                    )
                }
            }
        }

        // Daily chart
        item {
            SectionCard(
                title = "每日实际消耗 vs 预期基准",
                subtitle = "基准窗口：${profile.baselineStart.ifBlank { "建立中" }} ~ ${profile.baselineEnd.ifBlank { "—" }}"
            ) {
                DailyProfileChart(daily = analysis.daily)
            }
        }

        // Daily table cards
        if (analysis.daily.isNotEmpty()) {
            item {
                Text(
                    text = "近期每日明细",
                    style = MaterialTheme.typography.titleSmall,
                    fontWeight = FontWeight.SemiBold
                )
            }
            items(analysis.daily.reversed().take(30), key = { it.day }) { d ->
                val (badgeText, badgeColor) = when {
                    d.noData -> "无数据" to MaterialTheme.colorScheme.onSurfaceVariant
                    d.baseline -> "基准日" to MaterialTheme.colorScheme.primary
                    !d.accepted -> "异常剔除" to SemanticDanger
                    d.ratio >= profile.warningThreshold -> "偏高预警" to SemanticWarn
                    else -> "正常计入" to SemanticOk
                }
                SectionCard {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically
                    ) {
                        Column {
                            Text(
                                text = "${d.day} ${if (d.weekend) "· 周末" else "· 工作日"}",
                                fontWeight = FontWeight.SemiBold,
                                fontSize = 13.sp
                            )
                            Text(
                                text = "预期 ${formatCny(d.expected)} · 倍率 ${String.format("%.2fx", d.ratio)}",
                                fontSize = 11.sp,
                                color = MaterialTheme.colorScheme.onSurfaceVariant
                            )
                        }
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp)
                        ) {
                            Text(
                                text = formatCny(d.cost),
                                fontFamily = FontFamily.Monospace,
                                fontWeight = FontWeight.SemiBold
                            )
                            StatusPill(badgeText, badgeColor)
                        }
                    }
                }
            }
        }
    }
}
