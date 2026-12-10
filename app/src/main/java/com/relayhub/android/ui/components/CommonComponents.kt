package com.relayhub.android.ui.components

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import coil.compose.AsyncImage
import coil.request.ImageRequest
import com.relayhub.android.data.local.EngineMode
import com.relayhub.android.data.remote.ApiClient
import com.relayhub.android.service.CoreEngineManager
import com.relayhub.android.service.EngineStatus
import com.relayhub.android.ui.theme.SemanticDanger
import com.relayhub.android.ui.theme.SemanticOk
import com.relayhub.android.ui.theme.SemanticWarn
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

fun formatCny(value: Double, decimals: Int = 2): String {
    val safe = if (value.isNaN() || value.isInfinite()) 0.0 else value
    return "¥" + String.format(Locale.US, "%.${decimals}f", safe)
}

fun formatPrice(value: Double): String {
    if (value <= 0.0) return "—"
    return when {
        value < 0.01 -> "¥" + String.format(Locale.US, "%.4f", value)
        value < 1.0 -> "¥" + String.format(Locale.US, "%.3f", value)
        else -> "¥" + String.format(Locale.US, "%.2f", value)
    }
}

fun formatTokens(tokens: Long): String {
    return when {
        tokens >= 1_000_000 -> String.format(Locale.US, "%.2fM", tokens / 1_000_000.0)
        tokens >= 1_000 -> String.format(Locale.US, "%.1fK", tokens / 1_000.0)
        else -> tokens.toString()
    }
}

fun formatUnixTime(ts: Long): String {
    if (ts <= 0) return "—"
    val ms = if (ts > 1_000_000_000_000L) ts else ts * 1000L
    val sdf = SimpleDateFormat("MM-dd HH:mm", Locale.getDefault())
    return sdf.format(Date(ms))
}

fun formatIsoShort(iso: String): String {
    if (iso.isBlank()) return "—"
    return iso.replace("T", " ").take(16)
}

private val CardShape = RoundedCornerShape(14.dp)
private val PillShape = RoundedCornerShape(999.dp)

@Composable
fun SectionCard(
    modifier: Modifier = Modifier,
    title: String? = null,
    subtitle: String? = null,
    trailing: (@Composable () -> Unit)? = null,
    content: @Composable ColumnScope.() -> Unit
) {
    Surface(
        modifier = modifier.fillMaxWidth(),
        shape = CardShape,
        color = MaterialTheme.colorScheme.surface,
        border = BorderStroke(0.75.dp, MaterialTheme.colorScheme.outline)
    ) {
        Column(modifier = Modifier.padding(14.dp)) {
            if (title != null || trailing != null) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Column(modifier = Modifier.weight(1f)) {
                        if (title != null) {
                            Text(
                                text = title,
                                style = MaterialTheme.typography.titleSmall,
                                fontWeight = FontWeight.SemiBold,
                                color = MaterialTheme.colorScheme.onSurface
                            )
                        }
                        if (!subtitle.isNullOrBlank()) {
                            Text(
                                text = subtitle,
                                style = MaterialTheme.typography.bodySmall,
                                color = MaterialTheme.colorScheme.onSurfaceVariant
                            )
                        }
                    }
                    trailing?.invoke()
                }
                Spacer(modifier = Modifier.height(10.dp))
            }
            content()
        }
    }
}

@Composable
fun KpiCard(
    label: String,
    value: String,
    sub: String,
    accent: Color = MaterialTheme.colorScheme.primary,
    modifier: Modifier = Modifier
) {
    Surface(
        modifier = modifier,
        shape = CardShape,
        color = MaterialTheme.colorScheme.surface,
        border = BorderStroke(0.75.dp, MaterialTheme.colorScheme.outline)
    ) {
        Column(modifier = Modifier.padding(12.dp)) {
            Text(
                text = label,
                fontSize = 11.sp,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis
            )
            Spacer(modifier = Modifier.height(4.dp))
            Text(
                text = value,
                fontSize = 19.sp,
                fontWeight = FontWeight.Bold,
                fontFamily = FontFamily.Monospace,
                color = accent,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis
            )
            Spacer(modifier = Modifier.height(2.dp))
            Text(
                text = sub,
                fontSize = 11.sp,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis
            )
        }
    }
}

@Composable
fun StatusPill(
    text: String,
    color: Color
) {
    Surface(
        shape = PillShape,
        color = color.copy(alpha = 0.14f),
        border = BorderStroke(0.5.dp, color.copy(alpha = 0.35f))
    ) {
        Text(
            text = text,
            color = color,
            fontSize = 11.sp,
            fontWeight = FontWeight.Medium,
            maxLines = 1,
            modifier = Modifier.padding(horizontal = 8.dp, vertical = 2.dp)
        )
    }
}

/**
 * 高性能站点头像：本地直连模式下直接从 JNI 内存 LRU 缓存加载字节，零 HTTP 请求。
 */
@Composable
fun SiteAvatar(
    name: String,
    avatarPath: String,
    size: Dp = 36.dp,
    siteId: Long = 0L
) {
    val context = LocalContext.current
    val initial = remember(name) { name.trim().firstOrNull()?.uppercaseChar()?.toString() ?: "R" }
    val inferredSiteId = remember(siteId, avatarPath) {
        if (siteId > 0L) siteId
        else Regex("/api/avatar/(\\d+)").find(avatarPath)?.groupValues?.getOrNull(1)?.toLongOrNull() ?: 0L
    }

    var jniBytes by remember(inferredSiteId) { mutableStateOf<ByteArray?>(null) }
    LaunchedEffect(inferredSiteId) {
        if (inferredSiteId > 0L && CoreEngineManager.currentMode() == EngineMode.EMBEDDED) {
            jniBytes = withContext(Dispatchers.IO) {
                CoreEngineManager.getAvatarBytesCached(inferredSiteId)
            }
        }
    }

    val modelData: Any? = remember(jniBytes, avatarPath) {
        when {
            jniBytes != null -> jniBytes
            CoreEngineManager.currentMode() == EngineMode.REMOTE && avatarPath.isNotBlank() ->
                ApiClient.resolveAvatarUrl(avatarPath)
            avatarPath.startsWith("http://") || avatarPath.startsWith("https://") -> avatarPath
            else -> null
        }
    }

    Box(
        modifier = Modifier
            .size(size)
            .clip(CircleShape)
            .background(MaterialTheme.colorScheme.primaryContainer.copy(alpha = 0.55f)),
        contentAlignment = Alignment.Center
    ) {
        Text(
            text = initial,
            color = MaterialTheme.colorScheme.primary,
            fontWeight = FontWeight.Bold,
            fontSize = (size.value * 0.42f).sp
        )
        if (modelData != null) {
            val request = remember(modelData, size) {
                ImageRequest.Builder(context)
                    .data(modelData)
                    .size(96)
                    .crossfade(false)
                    .build()
            }
            AsyncImage(
                model = request,
                contentDescription = name,
                contentScale = ContentScale.Crop,
                modifier = Modifier.fillMaxSize()
            )
        }
    }
}

@Composable
fun EngineStatusBanner(
    status: EngineStatus,
    onRetry: () -> Unit,
    onOpenSettings: () -> Unit
) {
    if (status.ready) return
    val tone = SemanticDanger
    Surface(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 16.dp, vertical = 6.dp),
        shape = RoundedCornerShape(12.dp),
        color = tone.copy(alpha = 0.12f),
        border = BorderStroke(0.75.dp, tone.copy(alpha = 0.4f))
    ) {
        Row(
            modifier = Modifier.padding(12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = "核心引擎未就绪",
                    fontWeight = FontWeight.SemiBold,
                    fontSize = 13.sp,
                    color = tone
                )
                Text(
                    text = status.message,
                    fontSize = 11.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
            }
            Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                TextButton(onClick = onOpenSettings) {
                    Text("配置", fontSize = 12.sp)
                }
                FilledTonalButton(onClick = onRetry, contentPadding = PaddingValues(horizontal = 10.dp)) {
                    Text("重连", fontSize = 12.sp)
                }
            }
        }
    }
}

@Composable
fun EmptyStateCard(
    title: String,
    subtitle: String,
    actionLabel: String? = null,
    onAction: (() -> Unit)? = null
) {
    SectionCard {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(vertical = 20.dp),
            horizontalAlignment = Alignment.CenterHorizontally
        ) {
            Text(
                text = title,
                style = MaterialTheme.typography.titleSmall,
                color = MaterialTheme.colorScheme.onSurface
            )
            Spacer(modifier = Modifier.height(6.dp))
            Text(
                text = subtitle,
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
            if (actionLabel != null && onAction != null) {
                Spacer(modifier = Modifier.height(12.dp))
                Button(onClick = onAction) {
                    Text(actionLabel)
                }
            }
        }
    }
}

fun siteStatusColor(status: String): Color = when (status.lowercase()) {
    "ok", "active", "healthy" -> SemanticOk
    "error", "failed" -> SemanticDanger
    else -> SemanticWarn
}
