package com.relayhub.android.ui.navigation

import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.*
import androidx.compose.material.icons.rounded.*
import androidx.compose.ui.graphics.vector.ImageVector

/**
 * 原 Web 端左侧边栏 6 个一级菜单，全部迁移至 Android 原生底部导航栏。
 */
enum class BottomTab(
    val route: String,
    val label: String,
    val shortLabel: String,
    val subtitle: String,
    val selectedIcon: ImageVector,
    val unselectedIcon: ImageVector
) {
    DASHBOARD(
        route = "dashboard",
        label = "仪表盘",
        shortLabel = "仪表盘",
        subtitle = "聚合所有中转站的余额、消耗与趋势",
        selectedIcon = Icons.Rounded.Dashboard,
        unselectedIcon = Icons.Outlined.Dashboard
    ),
    SITES(
        route = "sites",
        label = "账号列表",
        shortLabel = "账号",
        subtitle = "管理中转站登录态、同步、签到与批量改密",
        selectedIcon = Icons.Rounded.Dns,
        unselectedIcon = Icons.Outlined.Dns
    ),
    MODELS(
        route = "models",
        label = "模型广场",
        shortLabel = "模型",
        subtitle = "跨站点聚合比价、标签筛选与延迟监控",
        selectedIcon = Icons.Rounded.ViewInAr,
        unselectedIcon = Icons.Outlined.ViewInAr
    ),
    LOGS(
        route = "logs",
        label = "调用记录",
        shortLabel = "记录",
        subtitle = "按站点、模型与日期检索本地消费日志",
        selectedIcon = Icons.Rounded.ReceiptLong,
        unselectedIcon = Icons.Outlined.ReceiptLong
    ),
    ANALYSIS(
        route = "analysis",
        label = "用量画像",
        shortLabel = "画像",
        subtitle = "工作日/周末基准建模与异常消耗检测",
        selectedIcon = Icons.Rounded.Insights,
        unselectedIcon = Icons.Outlined.Insights
    ),
    SETTINGS(
        route = "settings",
        label = "设置",
        shortLabel = "设置",
        subtitle = "核心引擎、网络验证、调度、规则与备份",
        selectedIcon = Icons.Rounded.Settings,
        unselectedIcon = Icons.Outlined.Settings
    )
}

/**
 * 原 Web 端侧边栏中「设置」展开的 6 个细则子项，迁移至「设置」页面顶部导航栏。
 */
enum class SettingsTab(
    val id: String,
    val label: String,
    val desc: String,
    val icon: ImageVector,
    val dirtyGroup: String? = null
) {
    NETWORK(
        id = "network",
        label = "网络与验证",
        desc = "核心连接、指纹、代理与人机验证",
        icon = Icons.Outlined.Shield,
        dirtyGroup = "settings"
    ),
    AUTO(
        id = "auto",
        label = "自动化与同步",
        desc = "调度、签到、日志分页与通知推送",
        icon = Icons.Outlined.Sync,
        dirtyGroup = "settings"
    ),
    MODEL(
        id = "model",
        label = "模型与画像",
        desc = "标签正则与消费基准阈值",
        icon = Icons.Outlined.Tune,
        dirtyGroup = "settings"
    ),
    RULES(
        id = "rules",
        label = "域名规则",
        desc = "按域名覆盖二改接口",
        icon = Icons.Outlined.Code,
        dirtyGroup = "rules"
    ),
    DATA(
        id = "data",
        label = "数据与备份",
        desc = "数据库统计与 JSON 导出",
        icon = Icons.Outlined.Download
    ),
    RUNS(
        id = "runs",
        label = "同步记录",
        desc = "最近 30 条后台任务日志",
        icon = Icons.Outlined.History
    )
}
