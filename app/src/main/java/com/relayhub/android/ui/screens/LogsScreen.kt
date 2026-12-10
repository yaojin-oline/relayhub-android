package com.relayhub.android.ui.screens

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.relayhub.android.data.model.LogsPage
import com.relayhub.android.data.model.SiteView
import com.relayhub.android.ui.components.*

@Composable
fun LogsScreen(
    logsPage: LogsPage?,
    sites: List<SiteView>,
    logModels: List<String>,
    selectedSiteId: Long,
    selectedModel: String,
    loading: Boolean,
    onFilterChange: (siteId: Long, model: String) -> Unit,
    onPageChange: (Int) -> Unit
) {
    Column(modifier = Modifier.fillMaxSize()) {
        // Filter chips for sites & models
        Column(modifier = Modifier.padding(horizontal = 16.dp, vertical = 10.dp)) {
            if (sites.isNotEmpty()) {
                LazyRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    item {
                        FilterChip(
                            selected = selectedSiteId == 0L,
                            onClick = { onFilterChange(0L, selectedModel) },
                            label = { Text("全部站点", fontSize = 12.sp) }
                        )
                    }
                    items(sites, key = { it.id }) { s ->
                        FilterChip(
                            selected = selectedSiteId == s.id,
                            onClick = { onFilterChange(if (selectedSiteId == s.id) 0L else s.id, selectedModel) },
                            label = { Text(s.name.ifBlank { s.domain }, fontSize = 12.sp) }
                        )
                    }
                }
            }
            if (logModels.isNotEmpty()) {
                Spacer(Modifier.height(6.dp))
                LazyRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    item {
                        FilterChip(
                            selected = selectedModel.isEmpty(),
                            onClick = { onFilterChange(selectedSiteId, "") },
                            label = { Text("全部模型", fontSize = 11.sp) }
                        )
                    }
                    items(logModels.take(20)) { m ->
                        FilterChip(
                            selected = selectedModel == m,
                            onClick = { onFilterChange(selectedSiteId, if (selectedModel == m) "" else m) },
                            label = { Text(m, fontSize = 11.sp) }
                        )
                    }
                }
            }
            if (logsPage != null) {
                Spacer(Modifier.height(4.dp))
                Text(
                    text = "共 ${logsPage.total} 条调用记录 · 第 ${logsPage.page} 页",
                    fontSize = 11.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
            }
        }

        if (loading && logsPage == null) {
            Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                CircularProgressIndicator()
            }
        } else if (logsPage == null || logsPage.items.isEmpty()) {
            Box(modifier = Modifier.padding(16.dp)) {
                EmptyStateCard(
                    title = "暂无调用记录",
                    subtitle = "同步中转站后会自动增量拉取并落库本地消费日志"
                )
            }
        } else {
            val totalPages = ((logsPage.total + logsPage.size - 1) / logsPage.size).coerceAtLeast(1)
            LazyColumn(
                modifier = Modifier.weight(1f),
                contentPadding = PaddingValues(horizontal = 16.dp, vertical = 4.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                items(logsPage.items, key = { it.id }) { row ->
                    SectionCard {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            SiteAvatar(
                                name = row.siteName,
                                avatarPath = row.siteAvatar,
                                size = 30.dp
                            )
                            Spacer(Modifier.width(8.dp))
                            Column(modifier = Modifier.weight(1f)) {
                                Text(
                                    text = row.model,
                                    fontWeight = FontWeight.SemiBold,
                                    fontSize = 13.sp,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis
                                )
                                Text(
                                    text = "${row.siteName} · ${formatUnixTime(row.ts)}",
                                    fontSize = 11.sp,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant
                                )
                            }
                            Text(
                                text = formatCny(row.cost, decimals = 4),
                                fontFamily = FontFamily.Monospace,
                                fontWeight = FontWeight.SemiBold,
                                fontSize = 13.sp,
                                color = MaterialTheme.colorScheme.primary
                            )
                        }
                        Spacer(Modifier.height(6.dp))
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween
                        ) {
                            Text(
                                text = "输入 ${formatTokens(row.promptTokens)} · 输出 ${formatTokens(row.completionTokens)}",
                                fontSize = 11.sp,
                                fontFamily = FontFamily.Monospace,
                                color = MaterialTheme.colorScheme.onSurfaceVariant
                            )
                            if (row.tokenName.isNotBlank()) {
                                Text(
                                    text = "Key: ${row.tokenName}",
                                    fontSize = 11.sp,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis
                                )
                            }
                        }
                    }
                }
            }

            // Pagination footer
            Surface(tonalElevation = 1.dp) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 16.dp, vertical = 8.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    OutlinedButton(
                        enabled = logsPage.page > 1,
                        onClick = { onPageChange(logsPage.page - 1) }
                    ) { Text("上一页") }
                    Text(
                        text = "${logsPage.page} / $totalPages",
                        fontFamily = FontFamily.Monospace,
                        fontSize = 13.sp
                    )
                    OutlinedButton(
                        enabled = logsPage.page < totalPages,
                        onClick = { onPageChange(logsPage.page + 1) }
                    ) { Text("下一页") }
                }
            }
        }
    }
}
