package com.relayhub.android.ui.screens

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Search
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.relayhub.android.data.model.ModelGroup
import com.relayhub.android.data.model.ModelPlazaData
import com.relayhub.android.ui.components.*
import com.relayhub.android.ui.theme.SemanticOk

private val SORT_OPTIONS = listOf(
    "min_input" to "最低输入价",
    "min_output" to "最低输出价",
    "sites" to "站点数最多",
    "name" to "按名称"
)

/**
 * 极速模型广场：数据一次加载后在内存瞬时检索/排序/分页，彻底消除打字卡顿。
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ModelsScreen(
    plaza: ModelPlazaData?,
    loading: Boolean
) {
    var query by remember { mutableStateOf("") }
    var selectedTag by remember { mutableStateOf("") }
    var sort by remember { mutableStateOf("min_input") }
    var pricedOnly by remember { mutableStateOf(true) }
    var visibleLimit by remember { mutableIntStateOf(60) }
    var selectedGroup by remember { mutableStateOf<ModelGroup?>(null) }

    val filteredGroups = remember(plaza, query, selectedTag, sort, pricedOnly) {
        val raw = plaza?.groups.orEmpty()
        val q = query.trim().lowercase()
        val matched = raw.filter { g ->
            val matchPriced = !pricedOnly || g.minInput > 0.0 || g.minOutput > 0.0 ||
                g.offers.any { it.perCallCny > 0.0 }
            val matchTag = selectedTag.isEmpty() || g.tag == selectedTag || g.tags.contains(selectedTag)
            val matchQuery = q.isEmpty() ||
                g.baseName.lowercase().contains(q) ||
                g.displayName.lowercase().contains(q)
            matchPriced && matchTag && matchQuery
        }
        when (sort) {
            "min_output" -> matched.sortedWith(compareBy<ModelGroup> { if (it.minOutput > 0) it.minOutput else Double.MAX_VALUE }.thenBy { it.baseName })
            "sites" -> matched.sortedWith(compareByDescending<ModelGroup> { it.siteCount }.thenBy { it.baseName })
            "name" -> matched.sortedBy { it.baseName.lowercase() }
            else -> matched.sortedWith(compareBy<ModelGroup> { if (it.minInput > 0) it.minInput else Double.MAX_VALUE }.thenBy { it.baseName })
        }
    }

    val displayedGroups = remember(filteredGroups, visibleLimit) {
        filteredGroups.take(visibleLimit)
    }

    Column(modifier = Modifier.fillMaxSize()) {
        Column(modifier = Modifier.padding(horizontal = 16.dp, vertical = 10.dp)) {
            OutlinedTextField(
                value = query,
                onValueChange = {
                    query = it
                    visibleLimit = 60
                },
                placeholder = { Text("瞬时检索模型（如 claude / gpt / gemini）") },
                leadingIcon = { Icon(Icons.Outlined.Search, contentDescription = null) },
                singleLine = true,
                modifier = Modifier.fillMaxWidth()
            )
            Spacer(Modifier.height(8.dp))

            LazyRow(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically
            ) {
                items(SORT_OPTIONS, key = { it.first }) { (key, label) ->
                    FilterChip(
                        selected = sort == key,
                        onClick = { sort = key; visibleLimit = 60 },
                        label = { Text(label, fontSize = 12.sp) }
                    )
                }
                item(key = "priced_only") {
                    FilterChip(
                        selected = pricedOnly,
                        onClick = { pricedOnly = !pricedOnly; visibleLimit = 60 },
                        label = { Text("仅看有报价", fontSize = 12.sp) }
                    )
                }
            }

            val tags = plaza?.tags.orEmpty()
            if (tags.isNotEmpty()) {
                Spacer(Modifier.height(6.dp))
                LazyRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    item(key = "all_tags") {
                        FilterChip(
                            selected = selectedTag.isEmpty(),
                            onClick = { selectedTag = ""; visibleLimit = 60 },
                            label = { Text("全部标签", fontSize = 11.sp) }
                        )
                    }
                    items(tags, key = { it }) { t ->
                        FilterChip(
                            selected = selectedTag == t,
                            onClick = { selectedTag = if (selectedTag == t) "" else t; visibleLimit = 60 },
                            label = { Text(t, fontSize = 11.sp) }
                        )
                    }
                }
            }

            if (plaza != null) {
                Spacer(Modifier.height(4.dp))
                Text(
                    text = "匹配 ${filteredGroups.size} / ${plaza.totalModels} 个模型 · ${plaza.totalOffers} 条报价 · ${plaza.siteCount} 个站点",
                    fontSize = 11.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
            }
        }

        if (loading && plaza == null) {
            Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                CircularProgressIndicator()
            }
        } else if (displayedGroups.isEmpty()) {
            Box(modifier = Modifier.padding(16.dp)) {
                EmptyStateCard(
                    title = "暂无匹配模型",
                    subtitle = "同步站点后会自动抓取各站点模型价格，点击卡片可查看跨站点比价明细"
                )
            }
        } else {
            LazyColumn(
                modifier = Modifier.fillMaxSize(),
                contentPadding = PaddingValues(horizontal = 16.dp, vertical = 6.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                items(
                    items = displayedGroups,
                    key = { it.baseName },
                    contentType = { "model_card" }
                ) { group ->
                    SectionCard(
                        modifier = Modifier.clickable { selectedGroup = group }
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Column(modifier = Modifier.weight(1f)) {
                                Text(
                                    text = group.displayName.ifBlank { group.baseName },
                                    fontWeight = FontWeight.SemiBold,
                                    fontSize = 14.sp,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis
                                )
                                if (group.tags.isNotEmpty() || group.tag.isNotBlank()) {
                                    Spacer(Modifier.height(4.dp))
                                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                        val displayTags = group.tags.ifEmpty { listOf(group.tag) }
                                        displayTags.take(3).forEach { tg ->
                                            StatusPill(tg, MaterialTheme.colorScheme.primary)
                                        }
                                    }
                                }
                            }
                            StatusPill("${group.siteCount} 站", SemanticOk)
                        }
                        Spacer(Modifier.height(8.dp))
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween
                        ) {
                            Text(
                                text = "最低输入 ${formatPrice(group.minInput)} / 1M",
                                fontSize = 12.sp,
                                fontFamily = FontFamily.Monospace,
                                color = SemanticOk
                            )
                            Text(
                                text = "最低输出 ${formatPrice(group.minOutput)} / 1M",
                                fontSize = 12.sp,
                                fontFamily = FontFamily.Monospace,
                                color = MaterialTheme.colorScheme.primary
                            )
                        }
                    }
                }

                if (filteredGroups.size > displayedGroups.size) {
                    item(key = "load_more") {
                        OutlinedButton(
                            onClick = { visibleLimit += 80 },
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(vertical = 6.dp)
                        ) {
                            Text("加载更多（剩余 ${filteredGroups.size - displayedGroups.size} 个）")
                        }
                    }
                }
            }
        }
    }

    selectedGroup?.let { group ->
        ModalBottomSheet(onDismissRequest = { selectedGroup = null }) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp)
                    .padding(bottom = 28.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                Text(
                    text = group.displayName.ifBlank { group.baseName },
                    style = MaterialTheme.typography.titleMedium,
                    fontWeight = FontWeight.Bold
                )
                Text(
                    text = "跨站点报价对比（已按各站点汇率折算为人民币）",
                    fontSize = 12.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
                LazyColumn(
                    modifier = Modifier.heightIn(max = 420.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp)
                ) {
                    items(group.offers, key = { "${it.siteId}_${it.quotaType}" }) { offer ->
                        SectionCard {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                SiteAvatar(
                                    name = offer.siteName.ifBlank { offer.siteDomain },
                                    avatarPath = offer.siteAvatar,
                                    size = 32.dp,
                                    siteId = offer.siteId
                                )
                                Spacer(Modifier.width(10.dp))
                                Column(modifier = Modifier.weight(1f)) {
                                    Text(
                                        text = offer.siteName.ifBlank { offer.siteDomain },
                                        fontWeight = FontWeight.SemiBold,
                                        fontSize = 13.sp
                                    )
                                    Text(
                                        text = "汇率 ${offer.currencyRate} · 分组倍率 ${offer.groupRatio}",
                                        fontSize = 11.sp,
                                        color = MaterialTheme.colorScheme.onSurfaceVariant
                                    )
                                }
                                Column(horizontalAlignment = Alignment.End) {
                                    if (offer.quotaType == 1 || offer.perCallCny > 0) {
                                        Text(
                                            text = "${formatPrice(offer.perCallCny)} / 次",
                                            fontFamily = FontFamily.Monospace,
                                            fontWeight = FontWeight.SemiBold,
                                            color = SemanticOk,
                                            fontSize = 12.sp
                                        )
                                    } else {
                                        Text(
                                            text = "入 ${formatPrice(offer.inputCny)} / 出 ${formatPrice(offer.outputCny)}",
                                            fontFamily = FontFamily.Monospace,
                                            fontWeight = FontWeight.SemiBold,
                                            color = SemanticOk,
                                            fontSize = 12.sp
                                        )
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}
