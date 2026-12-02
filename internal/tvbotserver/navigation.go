package server

import (
	"html"
	"strings"
)

// TVBotPageTab maps public page routes to the corresponding trading view.
func TVBotPageTab(path string) string {
	switch strings.TrimSuffix(path, "/") {
	case "/serviceStatus":
		return "service-status"
	case "/orders":
		return "orders"
	case "/positions":
		return "positions"
	case "/analysis":
		return "analysis"
	case "/historyOrders":
		return "historyOrders"
	case "/stopLossAnalysis":
		return "stopLossAnalysis"
	case "/symbols":
		return "symbols"
	case "/oderConfig":
		return "config"
	case "/apiKeys":
		return "apiKeys"
	case "/orderSettings":
		return "orderSettings"
	case "/template":
		return "template"
	case "/tradeMonitor":
		return "tradeMonitor"
	case "/upgradePage":
		return "upgrade"
	}
	return ""
}

func TVBotTabPath(tab string) string {
	switch tab {
	case "orders":
		return "/orders"
	case "positions":
		return "/positions"
	case "analysis":
		return "/analysis"
	case "historyOrders":
		return "/historyOrders"
	case "stopLossAnalysis":
		return "/stopLossAnalysis"
	case "symbols":
		return "/symbols"
	case "config":
		return "/oderConfig"
	case "apiKeys":
		return "/apiKeys"
	case "orderSettings":
		return "/orderSettings"
	case "template":
		return "/template"
	case "tradeMonitor":
		return "/tradeMonitor"
	case "service-status":
		return "/serviceStatus"
	case "upgrade":
		return "/upgradePage"
	}
	return ""
}

// RenderTopMenuLinks renders the main links for the shared top navigation.
// System-information links are intentionally rendered by RenderSystemMenu as
// one compact dropdown so the primary navigation stays focused on operating
// views.
func RenderTopMenuLinks(items []TopMenuItem, link func(string) string, active func(TopMenuItem) bool) string {
	var out strings.Builder
	for _, item := range items {
		if isSystemMenuItem(item) || isRetiredTVBotViewItem(item) || !validTopMenuItem(item) {
			continue
		}
		if item.Key == "alerts" {
			out.WriteString(RenderAlertsMenu(item, link, active))
			continue
		}
		renderTopMenuLink(&out, item, link, active(item))
	}
	return out.String()
}

// RenderAlertsMenu keeps the alert sections under one stable top-level item.
// The submenu routes are app-owned so per-user menu customization can continue
// to reorder or rename the existing top-level alert item without a schema change.
func RenderAlertsMenu(item TopMenuItem, link func(string) string, active func(TopMenuItem) bool) string {
	children := []TopMenuItem{
		{Key: "alerts-overview", Title: "概览", Href: "/alerts"},
		{Key: "alerts-history", Title: "历史记录", Href: "/alerts/history"},
		{Key: "alerts-backtest", Title: "回测", Href: "/alerts/backtest"},
		{Key: "alerts-strategy", Title: "策略设置", Href: "/alerts/strategy"},
		{Key: "alerts-notifications", Title: "通知与自动下单", Href: "/alerts/notifications"},
	}
	var out strings.Builder
	out.WriteString(`<div class="nav-alerts-menu" data-alerts-menu="true"><button type="button" class="nav-alerts-trigger header-action" aria-haspopup="true" aria-expanded="false" aria-controls="nav-alerts-panel"`)
	if active(item) {
		out.WriteString(` aria-current="page"`)
	}
	out.WriteString(`>` + html.EscapeString(item.Title) + `<span class="nav-system-caret" aria-hidden="true">⌄</span></button><div id="nav-alerts-panel" class="nav-alerts-panel" aria-label="报警子菜单" hidden>`)
	for _, child := range children {
		out.WriteString(`<a href="` + html.EscapeString(link(child.Href)) + `"`)
		if active(child) {
			out.WriteString(` aria-current="page"`)
		}
		out.WriteString(`>` + html.EscapeString(child.Title) + `</a>`)
	}
	out.WriteString(`</div></div>`)
	return out.String()
}

// RenderSystemMenu renders the compact system dropdown shared by the market
// and trading pages. The system-info route is shown as 交易所信息 because that
// page contains the exchange connection and account information.
func RenderSystemMenu(items []TopMenuItem, link func(string) string, active func(TopMenuItem) bool) string {
	systemItems := make([]TopMenuItem, 0, 4)
	for _, item := range items {
		if isSystemMenuItem(item) && !isRetiredTVBotViewItem(item) && validTopMenuItem(item) {
			systemItems = append(systemItems, item)
		}
	}
	if len(systemItems) == 0 {
		return ""
	}
	preferredOrder := []string{"system", "menu", "trade-monitor", "service-status", "system-info", "upgrade"}
	ordered := make([]TopMenuItem, 0, len(systemItems))
	used := make(map[string]bool, len(systemItems))
	for _, key := range preferredOrder {
		for _, item := range systemItems {
			if used[item.Key] || item.Key != key {
				continue
			}
			ordered = append(ordered, item)
			used[item.Key] = true
		}
	}
	for _, item := range systemItems {
		if !used[item.Key] {
			ordered = append(ordered, item)
		}
	}
	systemItems = ordered
	var out strings.Builder
	activeGroup := false
	for _, item := range systemItems {
		if active(item) {
			activeGroup = true
			break
		}
	}
	out.WriteString(`<div class="nav-system-menu" data-system-menu="true">`)
	out.WriteString(`<button type="button" class="nav-system-trigger header-action" aria-haspopup="menu" aria-expanded="false"`)
	if activeGroup {
		out.WriteString(` aria-current="page"`)
	}
	out.WriteString(`>系统信息<span class="nav-system-caret" aria-hidden="true">⌄</span></button>`)
	out.WriteString(`<div class="nav-system-panel" role="menu" hidden>`)
	for _, item := range systemItems {
		label := item.Title
		if item.Key == "system-info" || item.Href == "/system" {
			label = "交易所信息"
		}
		out.WriteString(`<a role="menuitem"`)
		if tab := topMenuTab(item); tab != "" {
			out.WriteString(` data-tab="` + html.EscapeString(tab) + `"`)
		}
		out.WriteString(` href="` + html.EscapeString(link(item.Href)) + `"`)
		if active(item) {
			out.WriteString(` aria-current="page"`)
		}
		out.WriteString(`>` + html.EscapeString(label) + `</a>`)
	}
	out.WriteString(`</div></div>`)
	return out.String()
}

// RenderUnifiedNav renders the complete authenticated navigation used by all
// dashboard and TVBot pages. Keeping the controls here prevents individual
// page templates from drifting apart.
func RenderUnifiedNav(items []TopMenuItem, link func(string) string, active func(TopMenuItem) bool, username, logoutPath string) string {
	return renderUnifiedNav("", items, link, active, username, logoutPath)
}

func renderUnifiedNav(classSuffix string, items []TopMenuItem, link func(string) string, active func(TopMenuItem) bool, username, logoutPath string) string {
	var out strings.Builder
	tvbotLayout := classSuffix == " tvbot-nav"
	out.WriteString(`<nav class="app-nav` + classSuffix + `" aria-label="主菜单" data-unified-menu="true">`)
	if tvbotLayout {
		out.WriteString(`<div class="tvbot-menu-row"><div class="app-links tvbot-top-menu">`)
	} else {
		out.WriteString(`<div class="app-links">`)
	}
	out.WriteString(RenderTopMenuLinks(items, link, active))
	if tvbotLayout {
		out.WriteString(`</div></div><div class="header-controls">`)
	} else {
		out.WriteString(`</div>`)
	}
	out.WriteString(RenderSystemMenu(items, link, active))
	out.WriteString(`<button id="nav-theme" data-theme-toggle="true" type="button">浅色主题</button><button id="nav-logs" data-log-popup="true" type="button">程序日志</button>`)
	if username = strings.TrimSpace(username); username != "" {
		out.WriteString(`<span class="nav-user" aria-label="当前登录用户">` + html.EscapeString(username) + `</span>`)
	}
	out.WriteString(`<form method="post" action="` + html.EscapeString(logoutPath) + `"><button type="submit">退出</button></form>`)
	if tvbotLayout {
		out.WriteString(`</div>`)
	}
	out.WriteString(`</nav>`)
	return out.String()
}

func isSystemMenuItem(item TopMenuItem) bool {
	switch item.Key {
	case "system-info", "menu", "system", "trade-monitor", "service-status", "upgrade":
		return true
	}
	switch item.Href {
	case "/system", "/menu", "/admin", "/tvbot?tab=tradeMonitor", "/tvbot?tab=upgrade":
		return true
	default:
		return false
	}
}

func validTopMenuItem(item TopMenuItem) bool {
	return strings.TrimSpace(item.Href) != "" && strings.HasPrefix(item.Href, "/")
}

func isRetiredTVBotViewItem(item TopMenuItem) bool {
	return strings.HasPrefix(strings.TrimSpace(item.Href), "/tvbot/view/")
}

func renderTopMenuLink(out *strings.Builder, item TopMenuItem, link func(string) string, active bool) {
	out.WriteString(`<a`)
	if tab := topMenuTab(item); tab != "" {
		out.WriteString(` data-tab="` + html.EscapeString(tab) + `"`)
	}
	out.WriteString(` href="` + html.EscapeString(link(item.Href)) + `"`)
	if active {
		out.WriteString(` aria-current="page"`)
	}
	out.WriteString(`>` + html.EscapeString(item.Title) + `</a>`)
}
