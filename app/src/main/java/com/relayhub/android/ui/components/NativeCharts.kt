package com.relayhub.android.ui.components

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.relayhub.android.data.model.ProfileDay
import com.relayhub.android.data.model.TrendSeries
import com.relayhub.android.ui.theme.ChartPalette
import com.relayhub.android.ui.theme.SemanticDanger
import com.relayhub.android.ui.theme.SemanticOk
import com.relayhub.android.ui.theme.SemanticWarn
import kotlin.math.max

/**
 * 原生 Jetpack Compose Canvas 多站点消耗趋势折线图（替代 Web ECharts，零 WebView）。
 */
@Composable
fun MultiSeriesTrendChart(
    days: List<String>,
    series: List<TrendSeries>,
    modifier: Modifier = Modifier
) {
    if (days.isEmpty() || series.isEmpty()) {
        Text(
            text = "暂无趋势数据",
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant
        )
        return
    }

    val gridColor = MaterialTheme.colorScheme.outlineVariant
    val maxVal = series.flatMap { it.data }.maxOrNull()?.coerceAtLeast(0.01) ?: 1.0

    Column(modifier = modifier.fillMaxWidth()) {
        Canvas(
            modifier = Modifier
                .fillMaxWidth()
                .height(175.dp)
                .padding(top = 8.dp, bottom = 4.dp)
        ) {
            val w = size.width
            val h = size.height
            val gridLines = 4
            for (i in 0..gridLines) {
                val y = h * i / gridLines
                drawLine(
                    color = gridColor,
                    start = Offset(0f, y),
                    end = Offset(w, y),
                    strokeWidth = 1f
                )
            }

            val count = days.size
            val stepX = if (count > 1) w / (count - 1) else w

            series.take(ChartPalette.size).forEachIndexed { idx, s ->
                val color = ChartPalette[idx % ChartPalette.size]
                val path = Path()
                s.data.take(count).forEachIndexed { i, v ->
                    val x = if (count > 1) i * stepX else w / 2f
                    val ratio = (v / maxVal).toFloat().coerceIn(0f, 1f)
                    val y = h - (ratio * (h - 12f)) - 6f
                    if (i == 0) path.moveTo(x, y) else path.lineTo(x, y)
                }
                drawPath(
                    path = path,
                    color = color,
                    style = Stroke(width = 4.5f, cap = StrokeCap.Round, join = StrokeJoin.Round)
                )
                s.data.take(count).forEachIndexed { i, v ->
                    val x = if (count > 1) i * stepX else w / 2f
                    val ratio = (v / maxVal).toFloat().coerceIn(0f, 1f)
                    val y = h - (ratio * (h - 12f)) - 6f
                    drawCircle(color = color, radius = 4.5f, center = Offset(x, y))
                }
            }
        }

        // X-axis first / middle / last labels
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            Text(
                text = days.first().takeLast(5),
                fontSize = 10.sp,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
            if (days.size > 2) {
                Text(
                    text = days[days.size / 2].takeLast(5),
                    fontSize = 10.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
            }
            Text(
                text = days.last().takeLast(5),
                fontSize = 10.sp,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
        }

        Spacer(modifier = Modifier.height(8.dp))
        // Legend
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(10.dp)
        ) {
            series.take(4).forEachIndexed { idx, s ->
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    modifier = Modifier.weight(1f, fill = false)
                ) {
                    Box(
                        modifier = Modifier
                            .size(8.dp)
                            .clip(CircleShape)
                            .background(ChartPalette[idx % ChartPalette.size])
                    )
                    Spacer(modifier = Modifier.width(4.dp))
                    Text(
                        text = s.name.ifBlank { "站点${s.siteId}" },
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

/**
 * 原生 Jetpack Compose Canvas 用量画像柱状图 + 预期基准虚线。
 */
@Composable
fun DailyProfileChart(
    daily: List<ProfileDay>,
    modifier: Modifier = Modifier
) {
    val visible = daily.takeLast(21)
    if (visible.isEmpty()) {
        Text(
            text = "暂无每日画像样本",
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant
        )
        return
    }

    val primary = MaterialTheme.colorScheme.primary
    val gridColor = MaterialTheme.colorScheme.outlineVariant
    val maxVal = visible.maxOf { max(it.cost, it.expected) }.coerceAtLeast(0.01)

    Column(modifier = modifier.fillMaxWidth()) {
        Canvas(
            modifier = Modifier
                .fillMaxWidth()
                .height(170.dp)
                .padding(vertical = 6.dp)
        ) {
            val w = size.width
            val h = size.height
            for (i in 0..3) {
                val y = h * i / 3f
                drawLine(gridColor, Offset(0f, y), Offset(w, y), strokeWidth = 1f)
            }

            val slotW = w / visible.size
            val barW = (slotW * 0.62f).coerceIn(6f, 24f)
            val expectedPath = Path()
            var hasExpected = false

            visible.forEachIndexed { idx, d ->
                val centerX = slotW * idx + slotW / 2f
                val barColor = when {
                    d.noData -> gridColor
                    d.baseline -> primary
                    !d.accepted -> SemanticDanger
                    d.ratio >= 1.3 -> SemanticWarn
                    else -> SemanticOk
                }
                val barH = ((d.cost / maxVal).toFloat().coerceIn(0f, 1f)) * (h - 10f)
                drawRoundRect(
                    color = barColor,
                    topLeft = Offset(centerX - barW / 2f, h - barH),
                    size = Size(barW, barH.coerceAtLeast(2f)),
                    cornerRadius = CornerRadius(4f, 4f)
                )

                if (d.expected > 0.0) {
                    val expY = h - ((d.expected / maxVal).toFloat().coerceIn(0f, 1f)) * (h - 10f)
                    if (!hasExpected) {
                        expectedPath.moveTo(centerX, expY)
                        hasExpected = true
                    } else {
                        expectedPath.lineTo(centerX, expY)
                    }
                }
            }

            if (hasExpected) {
                drawPath(
                    path = expectedPath,
                    color = Color(0xFFFBBF24),
                    style = Stroke(
                        width = 3.5f,
                        pathEffect = PathEffect.dashPathEffect(floatArrayOf(10f, 8f), 0f)
                    )
                )
            }
        }

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            Text(visible.first().day.takeLast(5), fontSize = 10.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
            Text("虚线 = 预期基准", fontSize = 10.sp, color = SemanticWarn)
            Text(visible.last().day.takeLast(5), fontSize = 10.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}
