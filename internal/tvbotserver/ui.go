package server

import (
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type BuildInfo struct {
	CommitTime   string
	CommitHash   string
	CommitBranch string
}

type TopMenuItem struct {
	Key   string
	Title string
	Href  string
}

func (b BuildInfo) FooterText() string {
	return "Code by Yuhao@jiansutech.com - " +
		formatBuildTime(b.CommitTime) + " - " +
		formatBuildHash(b.CommitHash) + " - " +
		buildInfoValue(b.CommitBranch)
}

var shanghaiTimeZone = time.FixedZone("UTC+8", 8*60*60)

func formatBuildTime(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "unknown"
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return value
	}
	return parsed.In(shanghaiTimeZone).Format("2006-01-02 15:04:05")
}

func formatBuildHash(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "unknown"
	}
	if len(value) <= 8 {
		return value
	}
	return value[len(value)-8:]
}

func buildInfoValue(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "unknown"
	}
	return value
}

func writeHTML(w http.ResponseWriter, status int, html string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(html))
}

func (s *Server) renderTVBotHTML(r *http.Request) string {
	menu := defaultTopMenu()
	if s.TopMenuProvider != nil {
		menu = s.TopMenuProvider(r)
	}
	username := ""
	if s.CurrentUser != nil {
		username, _ = s.CurrentUser(r)
	}
	return renderTVBotHTMLWithTenantMenuAndUser(s.BuildInfo, r, menu, s.TenantID, username)
}

func renderTVBotHTML(info BuildInfo, r *http.Request) string {
	return renderTVBotHTMLWithMenu(info, r, defaultTopMenu())
}

func defaultTopMenu() []TopMenuItem {
	return []TopMenuItem{
		{Key: "alerts", Title: "报警", Href: "/alerts"},
		{Key: "bubbles", Title: "气泡图", Href: "/bubbles"},
		{Key: "liquidations", Title: "清算历史", Href: "/liquidations"},
		{Key: "hedge-wall", Title: "对冲墙", Href: "/hedge-wall"},
		{Key: "market-info", Title: "市场信息", Href: "/market-info"},
		{Key: "options", Title: "期权", Href: "/options"},
		{Key: "gamma-stats", Title: "Gamma 统计", Href: "/gamma-stats"},
		{Key: "orders", Title: "信号", Href: "/orders"},
		{Key: "positions", Title: "持仓", Href: "/positions"},
		{Key: "analysis", Title: "订单分析", Href: "/analysis"},
		{Key: "history-orders", Title: "历史订单", Href: "/historyOrders"},
		{Key: "stop-loss-analysis", Title: "止盈止损分析", Href: "/stopLossAnalysis"},
		{Key: "symbols", Title: "币对配置", Href: "/symbols"},
		{Key: "config", Title: "订单配置", Href: "/oderConfig"},
		{Key: "api-keys", Title: "API Key", Href: "/apiKeys"},
		{Key: "order-settings", Title: "下单设置", Href: "/orderSettings"},
		{Key: "template", Title: "告警模板", Href: "/template"},
		{Key: "trade-monitor", Title: "成交监听", Href: "/tradeMonitor"},
		{Key: "upgrade", Title: "升级", Href: "/upgradePage"},
		{Key: "service-status", Title: "服务状态", Href: "/serviceStatus"},
		{Key: "system-info", Title: "系统信息", Href: "/system"},
		{Key: "menu", Title: "菜单管理", Href: "/menu"},
		{Key: "system", Title: "用户管理", Href: "/admin"},
	}
}

func renderTVBotHTMLWithMenu(info BuildInfo, r *http.Request, menu []TopMenuItem) string {
	return renderTVBotHTMLWithTenantMenu(info, r, menu, "")
}

func renderTVBotHTMLWithTenantMenu(info BuildInfo, r *http.Request, menu []TopMenuItem, tenantID string) string {
	return renderTVBotHTMLWithTenantMenuAndUser(info, r, menu, tenantID, "")
}

func renderTVBotHTMLWithTenantMenuAndUser(info BuildInfo, r *http.Request, menu []TopMenuItem, tenantID, username string) string {
	prefix := strings.TrimRight(strings.TrimSpace(r.Header.Get("X-Forwarded-Prefix")), "/")
	if prefix == "" {
		prefix = ""
	}
	link := func(path string) string { return prefix + path }
	assets := `<meta name="app-base" content="` + html.EscapeString(link("/")) + `"><script src="` + html.EscapeString(link("/assets/theme.js")) + `"></script><link rel="stylesheet" href="` + html.EscapeString(link("/assets/pages.css")) + `"><link rel="stylesheet" href="` + html.EscapeString(link("/assets/theme.css")) + `"><script src="` + html.EscapeString(link("/assets/shared.js")) + `" defer></script>`
	page := strings.Replace(tvbotHTML, "</head>", assets+"</head>", 1)
	currentTab := TVBotPageTab(r.URL.Path)
	if strings.TrimSuffix(r.URL.Path, "/") == "/system" {
		currentTab = "system"
	}
	active := func(item TopMenuItem) bool {
		tab := topMenuTab(item)
		return tab != "" && tab == currentTab
	}
	username = strings.TrimSpace(username)
	page = strings.Replace(page, "{{HOME_LINK}}", html.EscapeString(link("/alerts")), 1)
	page = strings.Replace(page, "{{DIRECTION_BACKTEST_LINK}}", html.EscapeString(link("/alerts/backtest#aggressive-direction")), 1)
	page = strings.Replace(page, "{{UNIFIED_NAV}}", RenderUnifiedNav(menu, link, active, username, link("/auth/logout")), 1)
	if tenantID = strings.TrimSpace(tenantID); tenantID != "" {
		// tenant IDs are generated from URL-safe base64 usernames, so they are
		// safe to embed in these localStorage key literals.
		suffix := ".tenant." + tenantID
		page = strings.Replace(page, `const globalExchangeStorageKey = "tvbot.selectedExchange";`, `const globalExchangeStorageKey = "tvbot.selectedExchange`+suffix+`";`, 1)
		page = strings.Replace(page, `const apiKeyPageStorageKey = "tvbot.apiKeyPage.v1";`, `const apiKeyPageStorageKey = "tvbot.apiKeyPage.v1`+suffix+`";`, 1)
		page = strings.Replace(page, `const analysisTradeColumnStorageKey = "tvbot.analysisTradeColumns.v3";`, `const analysisTradeColumnStorageKey = "tvbot.analysisTradeColumns.v3`+suffix+`";`, 1)
		page = strings.Replace(page, `const positionSnapshotStorageKey = "tvbot.positionSnapshot.v1";`, `const positionSnapshotStorageKey = "tvbot.positionSnapshot.v1`+suffix+`";`, 1)
	}
	return strings.Replace(page, "{{APP_FOOTER}}", html.EscapeString(info.FooterText()), 1)
}

func topMenuTab(item TopMenuItem) string {
	if item.Href == "/system" {
		return "system"
	}
	parsed, err := url.Parse(item.Href)
	if err == nil && TVBotPageTab(parsed.Path) != "" {
		return TVBotPageTab(parsed.Path)
	}
	if err == nil && parsed.Path == "/tvbot" {
		return parsed.Query().Get("tab")
	}
	return ""
}

func renderTVBotLoginHTML(message, next string, info BuildInfo) string {
	errorHTML := ""
	if strings.TrimSpace(message) != "" {
		errorHTML = `<p class="error">` + html.EscapeString(message) + `</p>`
	}
	page := strings.Replace(tvbotLoginHTML, "{{ERROR}}", errorHTML, 1)
	page = strings.Replace(page, "{{NEXT}}", html.EscapeString(sanitizeAdminNext(next)), 1)
	page = strings.Replace(page, "{{APP_FOOTER}}", html.EscapeString(info.FooterText()), 1)
	return page
}

const tvbotLoginHTML = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>TV Trading Bot 登录</title>
  <style>
    :root {
      color-scheme: light;
      --bg: #f4f7fb;
      --panel: #ffffff;
      --line: #d8dee9;
      --text: #172033;
      --muted: #647089;
      --blue: #1f6feb;
      --red: #c24135;
      --shadow: 0 18px 44px rgba(23, 32, 51, 0.12);
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      min-height: 100vh;
      display: grid;
      place-items: center;
      padding: 28px;
      font: 14px/1.45 system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
      color: var(--text);
      background:
        linear-gradient(135deg, rgba(31, 111, 235, 0.08), rgba(19, 138, 85, 0.08)),
        var(--bg);
    }
    main {
      width: min(420px, 100%);
    }
    .brand {
      display: flex;
      align-items: center;
      gap: 10px;
      margin-bottom: 16px;
      font-weight: 800;
      font-size: 18px;
    }
    .logo {
      width: 32px;
      height: 32px;
      border-radius: 6px;
      display: inline-flex;
      align-items: center;
      justify-content: center;
      color: white;
      background: #172033;
      font-weight: 800;
      letter-spacing: 0;
    }
    form {
      border: 1px solid var(--line);
      border-radius: 8px;
      background: var(--panel);
      box-shadow: var(--shadow);
      padding: 24px;
    }
    h1 {
      margin: 0 0 18px;
      font-size: 22px;
      line-height: 1.2;
      letter-spacing: 0;
    }
    label {
      display: grid;
      gap: 6px;
      margin: 14px 0;
      color: var(--muted);
      font-weight: 650;
    }
    input {
      width: 100%;
      border: 1px solid var(--line);
      border-radius: 6px;
      padding: 11px 12px;
      color: var(--text);
      background: #fff;
      font: inherit;
      outline: none;
    }
    input:focus {
      border-color: var(--blue);
      box-shadow: 0 0 0 3px rgba(31, 111, 235, 0.14);
    }
    button {
      width: 100%;
      border: 1px solid var(--blue);
      border-radius: 6px;
      padding: 11px 12px;
      margin-top: 8px;
      color: white;
      background: var(--blue);
      font: inherit;
      font-weight: 750;
      cursor: pointer;
      transition: transform .18s ease, box-shadow .2s ease, background-color .2s ease, border-color .2s ease, color .2s ease;
    }
    button:hover {
      transform: translateY(-1px);
      box-shadow: 0 5px 14px rgba(0, 0, 0, .14);
    }
    button:active {
      transform: scale(.98);
      box-shadow: 0 2px 6px rgba(0, 0, 0, .12);
      transition-duration: .08s;
    }
    button:focus-visible {
      outline: 2px solid var(--blue);
      outline-offset: 2px;
    }
    @media (prefers-reduced-motion: reduce) {
      button {
        transition-duration: .01ms;
      }
      button:hover,
      button:active {
        transform: none;
      }
    }
    .error {
      margin: 0 0 12px;
      padding: 10px 12px;
      border: 1px solid rgba(194, 65, 53, 0.35);
      border-radius: 6px;
      color: var(--red);
      background: rgba(194, 65, 53, 0.08);
    }
    footer {
      margin-top: 16px;
      color: var(--muted);
      text-align: center;
      font-size: 12px;
    }
  </style>
</head>
<body>
  <main>
    <div class="brand"><span class="logo">TV</span><span>Trading Bot</span></div>
    <form method="post" action="/tvbot/login" autocomplete="on">
      <h1>管理员登录</h1>
      {{ERROR}}
      <input type="hidden" name="next" value="{{NEXT}}">
      <label>用户名<input name="username" autocomplete="username" required autofocus></label>
      <label>密码<input name="password" type="password" autocomplete="current-password" required></label>
      <button type="submit">登录</button>
    </form>
    <footer>{{APP_FOOTER}}</footer>
  </main>
</body>
</html>`

const tvbotHTML = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>TV Trading Bot</title>
  <style>
    :root {
      color-scheme: light dark;
      --blue: var(--buy);
      --green: var(--buy);
      --red: var(--sell);
      --amber: var(--warning);
      --shadow: 0 8px 28px rgba(23, 32, 51, 0.08);
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      min-height: 100vh;
      display: flex;
      flex-direction: column;
      font: 14px/1.45 system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
      color: var(--text);
      background: var(--bg);
    }
    header {
      position: sticky;
      top: 0;
      z-index: 5;
      background: var(--nav-bg);
      border-bottom: 1px solid var(--line);
      box-shadow: var(--nav-shadow);
    }
    .bar {
      width: 100%;
      margin: 0 auto;
      padding: 10px 12px;
      display: flex;
      align-items: center;
      gap: 10px;
      overflow-x: auto;
      scrollbar-width: thin;
    }
    .brand {
      display: flex;
      align-items: center;
      gap: 10px;
      flex: 0 0 auto;
      min-width: 0;
      font-weight: 700;
      font-size: 17px;
      white-space: nowrap;
    }
    .mark {
      width: 28px;
      height: 28px;
      border-radius: 6px;
      background: var(--selected-bg);
      color: var(--buy);
      display: inline-grid;
      place-items: center;
      font-size: 12px;
      letter-spacing: 0;
    }
    .header-controls {
      display: flex;
      align-items: center;
      gap: 6px;
      flex: 1 0 auto;
      min-width: 0;
      white-space: nowrap;
    }
    .theme-toggle {
      flex: 0 0 auto;
      min-height: 34px;
      padding: 7px 9px;
      border: 1px solid var(--strong-line);
      border-radius: 6px;
      background: var(--control-bg);
      color: var(--text);
      font: inherit;
      font-size: 12px;
      cursor: pointer;
    }
    .global-exchange-switch {
      display: inline-flex;
      align-items: center;
      gap: 4px;
      border: 1px solid var(--line);
      border-radius: 8px;
      padding: 4px;
      background: var(--control-bg);
    }
    .global-exchange-switch button {
      border: 1px solid transparent;
      border-radius: 6px;
      background: transparent;
      color: var(--text);
      min-height: 28px;
      padding: 4px 9px;
      font: inherit;
      font-size: 13px;
      cursor: pointer;
    }
    .global-exchange-switch button[aria-selected="true"] {
      background: var(--blue);
      border-color: var(--blue);
      color: var(--bg);
    }
    .global-exchange-switch button:disabled {
      color: var(--muted);
      cursor: not-allowed;
      opacity: .48;
    }
    .global-exchange-switch button:disabled[aria-selected="true"] {
      background: transparent;
      border-color: transparent;
      color: var(--muted);
    }
    nav {
      display: flex;
      gap: 4px;
      flex: 1 1 auto;
      min-width: 0;
      overflow-x: auto;
      scrollbar-width: thin;
    }
    nav button, .btn {
      border: 1px solid var(--line);
      background: var(--control-bg);
      color: var(--text);
      border-radius: 6px;
      padding: 8px 11px;
      font: inherit;
      cursor: pointer;
      min-height: 36px;
      transition: transform .18s ease, box-shadow .2s ease, background-color .2s ease, border-color .2s ease, color .2s ease;
    }
    nav button:hover, .btn:hover {
      transform: translateY(-1px);
      box-shadow: 0 5px 14px rgba(23, 32, 51, 0.14);
    }
    nav button:active, .btn:active {
      transform: scale(.98);
      box-shadow: 0 2px 6px rgba(23, 32, 51, 0.12);
      transition-duration: .08s;
    }
    nav button:focus-visible, .btn:focus-visible {
      outline: 2px solid var(--blue);
      outline-offset: 2px;
    }
    nav button:disabled, .btn:disabled {
      opacity: .48;
      cursor: not-allowed;
      transform: none;
      box-shadow: none;
    }
    .btn[aria-busy="true"], .btn.is-saving {
      cursor: wait;
      opacity: .8;
    }
    .btn[aria-busy="true"]::before, .btn.is-saving::before {
      content: "";
      display: inline-block;
      width: 12px;
      height: 12px;
      margin-right: 7px;
      vertical-align: -2px;
      border: 2px solid currentColor;
      border-top-color: transparent;
      border-radius: 50%;
      animation: tvbot-button-spin .75s linear infinite;
    }
    @keyframes tvbot-button-spin { to { transform: rotate(360deg); } }
    @media (prefers-reduced-motion: reduce) {
      .btn[aria-busy="true"]::before, .btn.is-saving::before { animation: none; }
    }
    nav button {
      min-height: 34px;
      padding: 7px 10px;
      font-size: 13px;
    }
    nav button[aria-selected="true"], .btn.primary {
      background: var(--blue);
      color: var(--bg);
      border-color: var(--blue);
    }
    .btn.danger {
      color: var(--red);
      border-color: var(--short-line);
    }
    .btn.success {
      color: var(--bg);
      background: var(--green);
      border-color: var(--green);
    }
    #save-order-settings, #save-position-monitor {
      transition: background-color .2s ease, border-color .2s ease, box-shadow .2s ease, transform .2s ease;
    }
    #save-order-settings.is-saving, #save-position-monitor.is-saving {
      background: var(--warning);
      border-color: var(--warning);
      color: var(--bg);
      cursor: wait;
      opacity: 1;
      animation: order-settings-save-pulse 1.15s ease-in-out infinite;
    }
    #save-order-settings.is-saving::before, #save-position-monitor.is-saving::before {
      content: "";
      display: inline-block;
      width: 12px;
      height: 12px;
      margin-right: 8px;
      vertical-align: -1px;
      border: 2px solid currentColor;
      border-top-color: transparent;
      border-radius: 50%;
      animation: order-settings-save-spin .75s linear infinite;
    }
    #save-order-settings.is-saved, #save-position-monitor.is-saved {
      background: var(--blue);
      border-color: var(--blue);
      color: var(--bg);
      opacity: 1;
      animation: order-settings-save-complete .55s ease-out;
    }
    #save-order-settings.is-error, #save-position-monitor.is-error {
      background: var(--red);
      border-color: var(--red);
      color: var(--bg);
      opacity: 1;
    }
    @keyframes order-settings-save-pulse {
      0%, 100% { box-shadow: 0 0 0 0 color-mix(in srgb, var(--warning) 32%, transparent); }
      50% { box-shadow: 0 0 0 5px color-mix(in srgb, var(--warning) 0%, transparent); }
    }
    @keyframes order-settings-save-spin {
      to { transform: rotate(360deg); }
    }
    @keyframes order-settings-save-complete {
      0% { transform: scale(.97); box-shadow: 0 0 0 0 color-mix(in srgb, var(--blue) 36%, transparent); }
      100% { transform: scale(1); box-shadow: 0 0 0 8px color-mix(in srgb, var(--blue) 0%, transparent); }
    }
    @media (prefers-reduced-motion: reduce) {
      nav button, .btn {
        transition-duration: .01ms;
      }
      nav button:hover, .btn:hover,
      nav button:active, .btn:active {
        transform: none;
      }
      #save-order-settings.is-saving,
      #save-order-settings.is-saving::before,
      #save-order-settings.is-saved,
      #save-position-monitor.is-saving,
      #save-position-monitor.is-saving::before,
      #save-position-monitor.is-saved {
        animation: none;
      }
      .position-sync-indicator[data-status="syncing"] {
        animation: none;
        opacity: 1;
      }
    }
    main {
      width: 100%;
      flex: 1;
      margin: 0 auto;
      padding: 18px;
    }
    .tvbot-page-toolbar {
      display: flex;
      justify-content: flex-end;
      align-items: center;
      margin: 0 0 12px;
    }
    .status {
      display: grid;
      grid-template-columns: repeat(4, minmax(0, 1fr));
      gap: 12px;
      margin-bottom: 16px;
    }
    .status[hidden] {
      display: none;
    }
    [hidden] {
      display: none !important;
    }
    .metric, section {
      background: var(--panel);
      border: 1px solid var(--line);
      border-radius: 8px;
      box-shadow: var(--shadow);
    }
    .metric {
      padding: 13px 14px;
      min-height: 78px;
    }
    .metric .label {
      color: var(--muted);
      font-size: 12px;
    }
    .metric .value {
      margin-top: 7px;
      font-size: 20px;
      font-weight: 700;
      overflow-wrap: anywhere;
    }
    section {
      display: none;
      padding: 16px;
    }
    section.active { display: block; }
    .section-head {
      display: flex;
      justify-content: space-between;
      align-items: center;
      gap: 12px;
      margin-bottom: 14px;
    }
    h1, h2, h3 {
      margin: 0;
      letter-spacing: 0;
    }
    h2 { font-size: 18px; }
    h3 { font-size: 14px; }
    .muted { color: var(--muted); }
    .grid {
      display: grid;
      grid-template-columns: repeat(3, minmax(0, 1fr));
      gap: 12px;
    }
    .order-settings-grid {
      grid-template-columns: repeat(4, minmax(0, 1fr));
    }
    .grid.two { grid-template-columns: repeat(2, minmax(0, 1fr)); }
    .gamma-policy-field {
      grid-column: 1 / -1;
      display: grid;
      gap: 8px;
      color: var(--muted);
      font-size: 12px;
    }
    .gamma-policy-options {
      display: grid;
      grid-template-columns: repeat(3, minmax(0, 1fr));
      gap: 10px;
    }
    .gamma-policy-option {
      display: flex;
      align-items: flex-start;
      gap: 8px;
      min-height: 72px;
      padding: 10px;
      border: 1px solid var(--line);
      border-radius: 6px;
      color: var(--text);
      background: var(--control-bg);
      cursor: pointer;
    }
    .gamma-policy-option input {
      flex: 0 0 auto;
      width: 16px;
      min-height: 16px;
      margin-top: 2px;
    }
    .gamma-policy-option strong { display: block; margin-bottom: 4px; }
    label {
      display: grid;
      gap: 6px;
      color: var(--muted);
      font-size: 12px;
    }
    input, select, textarea {
      width: 100%;
      min-height: 36px;
      border: 1px solid var(--line);
      border-radius: 6px;
      padding: 8px 9px;
      color: var(--text);
      background: var(--control-bg);
      font: inherit;
    }
    input:disabled, select:disabled, textarea:disabled {
      opacity: .48;
      cursor: not-allowed;
    }
    textarea {
      min-height: 190px;
      resize: vertical;
      font-family: Consolas, "SFMono-Regular", monospace;
      font-size: 12px;
    }
    .check {
      display: flex;
      align-items: center;
      gap: 8px;
      color: var(--text);
      padding-top: 23px;
      min-height: 36px;
    }
    .check input {
      width: 16px;
      min-height: 16px;
    }
    .actions {
      display: flex;
      gap: 8px;
      flex-wrap: wrap;
      margin-top: 14px;
    }
    .template-title-row {
      display: grid;
      grid-template-columns: minmax(0, 1fr) auto;
      align-items: end;
      gap: 8px;
      margin-bottom: 10px;
    }
    .template-title-row .btn {
      min-height: 36px;
      white-space: nowrap;
    }
    table {
      width: 100%;
      border-collapse: collapse;
      table-layout: fixed;
      background: var(--panel);
      border: 1px solid var(--line);
      border-radius: 8px;
      overflow: hidden;
    }
    th, td {
      border-bottom: 1px solid var(--line);
      padding: 9px;
      text-align: left;
      vertical-align: top;
      overflow-wrap: anywhere;
    }
    td.time {
      white-space: nowrap;
      overflow-wrap: normal;
    }
    th.order-status,
    td.order-status {
      width: 10%;
    }
    th.order-okx,
    td.order-okx {
      width: 24%;
    }
    th.order-target,
    td.order-target {
      width: 9%;
    }
    th.order-signal-route,
    td.order-signal-route {
      width: 8%;
    }
    th.order-strategy,
    td.order-strategy {
      width: 10%;
    }
    th.order-market,
    td.order-market {
      width: 8%;
    }
    #orders .orders-table {
      min-width: 1500px;
    }
    th {
      color: var(--muted);
      font-size: 12px;
      background: var(--control-bg);
      font-weight: 600;
    }
    tr:last-child td { border-bottom: 0; }
    .pill {
      display: inline-flex;
      align-items: center;
      min-height: 24px;
      border-radius: 999px;
      padding: 2px 8px;
      font-size: 12px;
      border: 1px solid var(--line);
      color: var(--muted);
      background: var(--control-bg);
    }
    .pill.ok { color: var(--green); border-color: var(--long-line); }
    .pill.warn { color: var(--amber); border-color: var(--warning-line); }
    .pill.bad { color: var(--red); border-color: var(--short-line); }
    .status-cell {
      display: flex;
      align-items: center;
      gap: 6px;
      flex-wrap: nowrap;
      white-space: nowrap;
    }
    .status-cell .order-json-button {
      flex: 0 0 auto;
    }
    .order-status-actions {
      padding-left: 12px;
    }
    .split {
      display: grid;
      grid-template-columns: 0.95fr 1.05fr;
      gap: 14px;
    }
    .api-key-layout {
      display: grid;
      grid-template-columns: 1.2fr 0.8fr;
      gap: 14px;
      align-items: start;
    }
    .api-key-form {
      display: grid;
      gap: 12px;
      align-content: start;
    }
    .api-key-inputs {
      align-items: start;
    }
    .api-key-inputs label {
      align-content: start;
    }
    .api-key-inputs input {
      min-height: 29px;
      height: 29px;
      padding-top: 5px;
      padding-bottom: 5px;
    }
    .api-key-action-cell {
      text-align: right;
      white-space: nowrap;
    }
    .exchange-tabs {
      display: inline-flex;
      gap: 6px;
      align-items: center;
      flex-wrap: wrap;
      margin-top: 8px;
    }
    .api-key-environment-field {
      display: grid;
      gap: 6px;
      align-content: start;
      color: var(--muted);
      font-size: 12px;
    }
    .api-key-environment-field select {
      min-height: 36px;
    }
    .exchange-tabs button {
      border: 1px solid var(--line);
      border-radius: 6px;
      background: var(--control-bg);
      color: var(--text);
      min-height: 32px;
      padding: 6px 10px;
      font: inherit;
      cursor: pointer;
    }
    .exchange-tabs button[aria-selected="true"] {
      background: var(--blue);
      border-color: var(--blue);
      color: var(--bg);
    }
    .exchange-tabs button.trade-target {
      box-shadow: 0 0 0 2px var(--green);
      font-weight: 750;
    }
    .table-actions {
      display: flex;
      gap: 6px;
      flex-wrap: wrap;
    }
    .position-actions {
      display: flex;
      gap: 4px;
      flex-wrap: nowrap;
      white-space: nowrap;
    }
    .symbol-template-cell {
      display: grid;
      grid-template-columns: minmax(0, 1fr) auto;
      align-items: center;
      gap: 8px;
    }
    .symbol-template-text {
      min-width: 0;
      overflow-wrap: anywhere;
    }
    .symbol-template-btn {
      white-space: nowrap;
    }
    .btn.small {
      min-height: 28px;
      padding: 4px 8px;
      font-size: 12px;
    }
    .api-key-id-row {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 10px;
    }
    .api-key-active-id {
      min-width: 0;
      overflow-wrap: anywhere;
    }
    .api-key-id-row .btn {
      flex: 0 0 auto;
    }
    .btn.order-json-button {
      min-height: 24px;
      padding: 2px 7px;
    }
    .positions-table .position-actions {
      gap: 6px;
      flex-wrap: nowrap;
      white-space: nowrap;
    }
    .position-action-groups {
      display: flex;
      flex-direction: column;
      align-items: flex-start;
      gap: 5.4px;
      min-width: max-content;
    }
    .position-action-group {
      display: flex;
      align-items: center;
      gap: 6px;
      flex-wrap: nowrap;
      white-space: nowrap;
    }
    .position-action-label {
      color: var(--muted);
      font-size: 12px;
      line-height: 32.4px;
      white-space: nowrap;
    }
    .position-percent-close-btn,
    .position-percent-open-btn {
      width: 32.4px;
      height: 32.4px;
      min-width: 32.4px;
      min-height: 32.4px;
      padding: 0;
      border-radius: 999px;
      font-size: 7px;
      line-height: 1;
      flex: 0 0 32.4px;
    }
    .position-open-mode-toggle {
      display: inline-flex;
      align-items: center;
      gap: 4px;
      min-height: 36px;
      color: var(--muted);
      font-size: 12px;
      white-space: nowrap;
    }
    .position-open-mode-control {
      position: relative;
      display: inline-flex;
      width: 36px;
      height: 22px;
      min-width: 36px;
      flex: 0 0 36px;
    }
    .position-open-mode-control input {
      position: absolute;
      inset: 0;
      z-index: 2;
      width: 100%;
      height: 100%;
      margin: 0;
      opacity: 0;
      cursor: pointer;
    }
    .position-open-mode-track {
      position: absolute;
      inset: 0;
      border: 1px solid var(--line);
      border-radius: 999px;
      background: var(--muted);
      transition: transform .18s ease, box-shadow .2s ease, background-color .2s ease, border-color .2s ease;
    }
    .position-open-mode-thumb {
      position: absolute;
      top: 3px;
      left: 3px;
      display: grid;
      width: 14px;
      height: 14px;
      place-items: center;
      border-radius: 50%;
      background: var(--panel);
      color: var(--muted);
      transition: transform 120ms ease, color 120ms ease;
    }
    .position-open-mode-icon {
      width: 11px;
      height: 11px;
      fill: none;
      stroke: currentColor;
      stroke-linecap: round;
      stroke-linejoin: round;
      stroke-width: 2.25;
      transition: transform 120ms ease;
    }
    .position-open-mode-control input:not(:checked) + .position-open-mode-track .position-open-mode-icon {
      transform: rotate(180deg);
    }
    .position-open-mode-control input:checked + .position-open-mode-track {
      background: var(--blue);
      border-color: var(--blue);
    }
    .position-open-mode-control input:checked + .position-open-mode-track .position-open-mode-thumb {
      transform: translateX(16px);
      color: var(--blue);
    }
    .position-open-mode-control input:hover:not(:disabled) + .position-open-mode-track {
      transform: translateY(-1px);
      box-shadow: 0 5px 14px rgba(23, 32, 51, 0.14);
    }
    .position-open-mode-control input:active:not(:disabled) + .position-open-mode-track {
      transform: scale(.98);
      box-shadow: 0 2px 6px rgba(23, 32, 51, 0.12);
      transition-duration: .08s;
    }
    .position-open-mode-control input:focus-visible + .position-open-mode-track {
      outline: 2px solid var(--blue);
      outline-offset: 2px;
    }
    .position-open-mode-control input:disabled + .position-open-mode-track {
      opacity: 0.58;
      cursor: not-allowed;
    }
    @media (prefers-reduced-motion: reduce) {
      .position-open-mode-track,
      .position-open-mode-thumb,
      .position-open-mode-icon {
        transition-duration: .01ms;
      }
      .position-open-mode-control input:hover + .position-open-mode-track,
      .position-open-mode-control input:active + .position-open-mode-track {
        transform: none;
      }
    }
    .position-monitor-panel {
      border-top: 1px solid var(--line);
      border-bottom: 1px solid var(--line);
      padding: 12px 0;
      margin: 14px 0 8px;
    }
    .position-monitor-grid {
      display: grid;
      grid-template-columns: repeat(6, minmax(150px, 1fr));
      gap: 8px 10px;
      align-items: end;
      margin-top: 8px;
    }
    .position-monitor-primary-grid {
      grid-template-columns: repeat(5, minmax(150px, 1fr));
    }
    .position-monitor-secondary-grid {
      grid-template-columns: repeat(6, minmax(150px, 1fr));
    }
    .position-monitor-grid label {
      margin: 0;
      min-width: 0;
    }
    .position-monitor-daily-note {
      grid-column: span 2;
      align-self: end;
      padding-bottom: 8px;
    }
    .position-monitor-status {
      font-size: 12px;
      color: var(--muted);
    }
    .btn:disabled, .btn.is-disabled {
      opacity: 0.58;
      cursor: not-allowed;
    }
    .okx-cell {
      display: flex;
      align-items: flex-start;
      justify-content: space-between;
      gap: 8px;
    }
    .okx-text {
      flex: 1;
      min-width: 0;
    }
    .analysis-controls {
      display: flex;
      gap: 10px;
      align-items: center;
      flex-wrap: wrap;
    }
    .analysis-controls label { min-width: 260px; }
    .analysis-controls .position-environment-control {
      display: flex;
      align-items: center;
      gap: 6px;
      min-width: 0;
      color: var(--muted);
      font-size: 12px;
    }
    .position-environment-control select {
      width: auto;
      min-width: 92px;
    }
    .analysis-period-row {
      display: flex;
      align-items: stretch;
      justify-content: space-between;
      gap: 12px;
      flex-wrap: wrap;
      margin-bottom: 14px;
    }
    .analysis-order-period-row {
      margin-bottom: 8px;
    }
    .analysis-time-status {
      display: grid;
      align-content: center;
      gap: 3px;
      min-width: 260px;
      border: 1px solid var(--line);
      border-radius: 8px;
      padding: 8px 10px;
      background: var(--control-bg);
    }
    .analysis-time-status .label {
      color: var(--muted);
      font-size: 12px;
      font-weight: 650;
    }
    .analysis-time-status .value {
      color: var(--text);
      font-weight: 700;
      overflow-wrap: anywhere;
    }
    .analysis-account-row {
      display: flex;
      align-items: center;
      gap: 7px;
      flex-wrap: wrap;
      min-height: 22px;
    }
    .analysis-api-badge {
      display: inline-flex;
      align-items: center;
      min-height: 22px;
      padding: 2px 8px;
      border: 1px solid var(--line);
      border-radius: 6px;
      background: var(--control-bg);
      color: var(--text);
      font-size: 12px;
      font-weight: 650;
    }
    .analysis-connection-indicator {
      display: inline-flex;
      width: 14px;
      height: 14px;
      flex: 0 0 14px;
      border-radius: 50%;
      background: #8792a2;
      box-shadow: 0 0 0 2px color-mix(in srgb, #8792a2 18%, transparent);
    }
    .analysis-connection-indicator[data-state="connected"] {
      background: #138a55;
      box-shadow: 0 0 0 2px color-mix(in srgb, #138a55 18%, transparent);
    }
    .analysis-connection-indicator[data-state="connecting"] {
      background: #d58b00;
      box-shadow: 0 0 0 2px color-mix(in srgb, #d58b00 18%, transparent);
    }
    .analysis-connection-indicator[data-state="disconnected"],
    .analysis-connection-indicator[data-state="unavailable"] {
      background: #d64545;
      box-shadow: 0 0 0 2px color-mix(in srgb, #d64545 18%, transparent);
    }
    .analysis-cache-status {
      color: var(--muted);
      font-size: 12px;
    }
    .exchange-summary {
      display: inline-flex;
      align-items: center;
      min-height: 36px;
      border: 1px solid var(--line);
      border-radius: 6px;
      padding: 8px 10px;
      color: var(--muted);
      background: var(--control-bg);
      font-weight: 650;
    }
    .position-sync-indicator {
      display: inline-block;
      width: 16px;
      height: 16px;
      flex: 0 0 16px;
      align-self: center;
      border: 1px solid var(--muted);
      border-radius: 50%;
      background: var(--muted);
      box-shadow: 0 0 0 2px color-mix(in srgb, var(--muted) 14%, transparent);
    }
    .position-sync-indicator[data-status="synced"] {
      border-color: var(--green);
      background: var(--green);
      box-shadow: 0 0 0 2px color-mix(in srgb, var(--green) 14%, transparent);
    }
    .position-sync-indicator[data-status="cached"] {
      border-color: var(--blue);
      background: var(--blue);
      box-shadow: 0 0 0 2px color-mix(in srgb, var(--blue) 14%, transparent);
    }
    .position-sync-indicator[data-status="syncing"] {
      border-color: var(--blue);
      background: var(--blue);
      animation: position-sync-indicator-blink 1s ease-in-out infinite;
    }
    .position-sync-indicator[data-status="stale"] {
      border-color: var(--amber);
      background: var(--amber);
      box-shadow: 0 0 0 2px color-mix(in srgb, var(--amber) 14%, transparent);
    }
    .position-sync-indicator[data-status="failed"] {
      border-color: var(--red);
      background: var(--red);
      box-shadow: 0 0 0 2px color-mix(in srgb, var(--red) 14%, transparent);
    }
    @keyframes position-sync-indicator-blink {
      0%, 100% {
        opacity: .45;
        box-shadow: 0 0 0 2px color-mix(in srgb, var(--blue) 14%, transparent);
      }
      50% {
        opacity: 1;
        box-shadow: 0 0 0 5px color-mix(in srgb, var(--blue) 0%, transparent);
      }
    }
    .symbol-controls {
      display: flex;
      gap: 10px;
      align-items: end;
      flex-wrap: wrap;
    }
    .symbol-controls label { min-width: 220px; }
    .symbol-search-label {
      flex: 1 1 280px;
      min-width: 260px;
    }
    .symbol-search-actions {
      display: flex;
      gap: 8px;
      align-items: end;
      flex-wrap: wrap;
    }
    #orders .section-head {
      align-items: flex-start;
      flex-wrap: nowrap;
    }
    #orders .section-head > div:first-child {
      flex: 0 0 auto;
    }
    .order-history-actions {
      display: grid;
      grid-template-columns: minmax(116px, .9fr) minmax(145px, 1.2fr) minmax(140px, 1fr) minmax(140px, 1fr) minmax(220px, 1.7fr) repeat(3, max-content);
      justify-content: flex-end;
      align-items: center;
      gap: 8px;
      flex: 1 1 auto;
      min-width: 0;
    }
    .order-history-actions select,
    .order-history-actions .order-search-input {
      width: 100%;
      min-width: 0;
    }
    .order-history-actions .btn {
      width: auto;
      white-space: nowrap;
    }
    .order-search-input {
      min-width: 0;
    }
    .order-status-filter {
      min-width: 130px;
    }
    .order-signal-filter,
    .order-source-filter,
    .order-coinpair-filter {
      min-width: 150px;
    }
    @media (max-width: 1280px) {
      #orders .section-head {
        flex-wrap: wrap;
      }
      .order-history-actions {
        display: flex;
        flex: 1 1 100%;
        flex-wrap: wrap;
      }
      .order-history-actions select {
        width: auto;
        flex: 1 1 150px;
      }
      .order-history-actions .order-search-input {
        width: auto;
        flex: 1 1 260px;
      }
    }
    .coinpair-filter-card {
      display: flex;
      justify-content: space-between;
      align-items: center;
      gap: 18px;
      flex-wrap: wrap;
      margin-top: 18px;
      padding: 14px;
      border: 1px solid var(--line);
      border-radius: 8px;
      background: var(--panel);
    }
    .coinpair-filter-card h3 {
      margin: 0 0 6px;
    }
    .coinpair-filter-actions {
      display: flex;
      justify-content: flex-end;
      align-items: center;
      gap: 8px;
      flex-wrap: wrap;
    }
    .coinpair-filter-input {
      width: min(260px, 60vw);
      min-width: 180px;
    }
    .coinpair-filter-combined-card {
      display: block;
    }
    .coinpair-filter-parameter-grid {
      display: grid;
      grid-template-columns: repeat(2, minmax(0, 1fr));
      gap: 16px;
      padding-bottom: 14px;
      border-bottom: 1px solid var(--line);
    }
    .coinpair-filter-parameter {
      min-width: 0;
    }
    .coinpair-filter-parameter + .coinpair-filter-parameter {
      padding-left: 16px;
      border-left: 1px solid var(--line);
    }
    .coinpair-filter-parameter .coinpair-filter-actions {
      justify-content: flex-start;
      margin-top: 10px;
    }
    .coinpair-filter-parameter .coinpair-filter-list {
      flex: none;
      margin-top: 10px;
      padding-top: 10px;
    }
    .coinpair-filter-combined-card > .coinpair-filter-group {
      margin-top: 14px;
    }
    .coinpair-cooldown-settings {
      display: grid;
      grid-template-columns: minmax(220px, 1fr) minmax(220px, 1fr) auto;
      align-items: stretch;
      gap: 8px;
    }
    .coinpair-cooldown-card {
      display: grid;
      grid-template-columns: minmax(0, 1fr) auto;
      grid-template-areas:
        "title checkbox"
        "duration duration";
      align-items: center;
      gap: 6px 12px;
      min-width: 0;
      padding: 8px 10px;
      border: 1px solid var(--line);
      border-radius: 8px;
      background: var(--panel);
    }
    .coinpair-cooldown-card h5 {
      grid-area: title;
      margin: 0;
      color: var(--text);
      font-size: 13px;
    }
    .coinpair-cooldown-card label {
      display: inline-flex;
      align-items: center;
      gap: 7px;
      margin: 0;
      color: var(--text);
      font-size: 13px;
      font-weight: 700;
    }
    .coinpair-cooldown-card .coinpair-cooldown-checkbox {
      grid-area: checkbox;
      justify-self: end;
      white-space: nowrap;
      font-size: 12px;
    }
    .coinpair-cooldown-card .coinpair-cooldown-checkbox input {
      flex: 0 0 auto;
      width: 16px;
      min-height: 16px;
    }
    .coinpair-cooldown-card .coinpair-cooldown-duration {
      grid-area: duration;
      justify-content: space-between;
      font-weight: 600;
    }
    .coinpair-cooldown-submit {
      display: flex;
      align-items: center;
    }
    .coinpair-cooldown-submit .btn {
      width: auto;
      margin-top: 0;
      white-space: nowrap;
    }
    .coinpair-cooldown-hours {
      width: 82px;
      min-width: 82px;
      min-height: 30px;
      padding: 5px 7px;
    }
    .coinpair-cooldown-status {
      margin-top: 8px;
    }
    .coinpair-filter-list {
      display: flex;
      align-items: stretch;
      gap: 10px;
      flex-wrap: wrap;
      flex: 1 0 100%;
      padding-top: 12px;
      border-top: 1px solid var(--line);
    }
    .coinpair-filter-group {
      flex: 1 0 100%;
    }
    .coinpair-filter-group-title {
      margin: 0 0 8px;
      font-size: 13px;
      color: var(--muted);
    }
    .coinpair-filter-group .coinpair-filter-list {
      border-top: 0;
      padding-top: 0;
    }
    .coinpair-filter-item {
      position: relative;
      min-width: 112px;
      padding: 13px 34px 13px 14px;
      border: 1px solid var(--strong-line);
      border-radius: 8px;
      background: var(--control-bg);
      color: var(--text);
      font-weight: 700;
      overflow-wrap: anywhere;
    }
    .coinpair-filter-remove {
      position: absolute;
      top: 3px;
      right: 5px;
      width: 24px;
      min-height: 24px;
      padding: 0;
      border: 0;
      background: transparent;
      color: var(--muted);
      font-size: 20px;
      line-height: 1;
      cursor: pointer;
    }
    .coinpair-filter-remove:hover {
      color: var(--red);
    }
    .coinpair-filter-empty {
      padding: 6px 0;
    }
    .coinpair-cooldown-item {
      flex: 1 1 240px;
      min-width: 210px;
      max-width: 420px;
      padding: 8px 30px 8px 10px;
      border-color: var(--warning-line);
      background: var(--warning-bg);
    }
    .coinpair-cooldown-title {
      display: flex;
      align-items: center;
      gap: 6px;
      margin-bottom: 2px;
    }
    .coinpair-cooldown-meta {
      display: inline-block;
      margin-right: 8px;
      color: var(--muted);
      font-size: 11px;
      font-weight: 500;
      line-height: 1.35;
    }
    .menu-hidden-check {
      display: flex;
      align-items: center;
      gap: 8px;
      color: var(--text);
      min-height: 28px;
    }
    .menu-hidden-check input {
      width: 16px;
      min-height: 16px;
    }
    .menu-sort-actions {
      display: flex;
      gap: 6px;
      flex-wrap: wrap;
    }
    .menu-label-input {
      max-width: 260px;
    }
    .analysis-metrics {
      display: grid;
      grid-template-columns: repeat(5, minmax(0, 1fr));
      gap: 10px;
      margin: 12px 0;
    }
    .asset-metrics {
      grid-template-columns: repeat(6, minmax(0, 1fr));
    }
    .symbol-metrics {
      grid-template-columns: repeat(4, minmax(0, 1fr));
    }
    .trade-monitor-metrics {
      grid-template-columns: repeat(5, minmax(0, 1fr));
    }
    .position-metrics {
      grid-template-columns: repeat(7, minmax(0, 1fr));
    }
    .analysis-card {
      border: 1px solid var(--line);
      border-radius: 8px;
      padding: 10px;
      background: var(--panel);
      min-height: 70px;
    }
    .analysis-card .label {
      color: var(--muted);
      font-size: 12px;
    }
    .analysis-card .value {
      margin-top: 5px;
      font-size: 18px;
      font-weight: 700;
      overflow-wrap: anywhere;
    }
    .signed-profit {
      color: var(--green);
      font-weight: 700;
    }
    .signed-loss {
      color: var(--red);
      font-weight: 700;
    }
    .chart-wrap {
      border: 1px solid var(--line);
      border-radius: 8px;
      background: var(--chart-bg);
      padding: 10px;
      min-height: 460px;
    }
    .balance-window-toolbar {
      display: flex;
      align-items: center;
      gap: 7px;
      flex-wrap: wrap;
      flex: 1 1 560px;
      justify-content: flex-end;
      margin: 0;
    }
    .analysis-balance-window-toolbar {
      width: 100%;
      justify-content: flex-start;
      margin: 10px 0 8px;
    }
    .analysis-balance-window-toolbar[hidden] {
      display: none;
    }
    .analysis-balance-window-toolbar + .analysis-peak-snapshots {
      margin-top: 0;
    }
    .balance-window-toolbar .balance-window-btn {
      font-size: 16px;
    }
    .balance-window-btn[aria-selected="true"] {
      background: var(--blue);
      border-color: var(--blue);
      color: var(--bg);
    }
    .pending-order-switch {
      display: flex;
      align-items: center;
      gap: 6px;
      flex-wrap: wrap;
    }
    .pending-order-group-btn[aria-selected="true"] {
      background: var(--blue);
      border-color: var(--blue);
      color: var(--bg);
    }
    .dashboard-balance-grid {
      display: grid;
      grid-template-columns: minmax(0, 1fr);
      gap: 12px;
      margin-top: 14px;
    }
    .analysis-balance-grid {
      display: grid;
      grid-template-columns: minmax(0, 1fr);
      gap: 12px;
      margin-bottom: 14px;
      align-items: start;
    }
    .balance-chart-card {
      border: 1px solid var(--line);
      border-radius: 8px;
      background: var(--chart-bg);
      padding: 10px;
      min-height: 360px;
    }
    .exchange-balance-card {
      display: grid;
      gap: 10px;
      align-content: start;
    }
    .analysis-usdt-block {
      display: grid;
      gap: 10px;
    }
    .exchange-balance-metrics {
      grid-template-columns: repeat(5, minmax(88px, 1fr));
      min-height: 0;
      align-content: start;
      margin: 0;
    }
    #usdt-chart {
      width: 100%;
      height: 420px;
      display: block;
    }
    .mini-usdt-chart {
      width: 100%;
      height: 250px;
      display: block;
    }
    .dashboard-balance-grid .mini-usdt-chart {
      height: 358px;
    }
    #usdt-chart.mini-usdt-chart {
      height: 250px;
    }
    #analysis .mini-usdt-chart {
      height: 360px;
    }
    .chart-grid {
      stroke: #edf1f7;
      stroke-width: 1;
    }
    .chart-grid.chart-time-grid-half {
      stroke: #dfe6f0;
      stroke-opacity: 0.9;
    }
    .chart-grid.chart-time-grid-hour {
      stroke: #c7d2e0;
      stroke-width: 1.2;
      stroke-opacity: 0.95;
    }
    .chart-axis {
      stroke: #d8dee9;
      stroke-width: 1;
    }
    .chart-zero-line {
      stroke: #7c8da5;
      stroke-width: 1.5;
      stroke-dasharray: 5 4;
    }
    .chart-zero-label {
      fill: #43536b;
      font-weight: 700;
    }
    .chart-label {
      fill: #647089;
      font-size: 12px;
    }
    .chart-axis-title {
      fill: #647089;
      font-size: 11px;
      font-weight: 600;
    }
    .symbol-table-wrap {
      overflow-x: auto;
    }
    .symbol-table {
      min-width: 980px;
    }
    .symbol-catalog-table {
      min-width: 1180px;
    }
    .symbol-catalog-table th,
    .symbol-catalog-table td {
      padding: 7px 6px;
      font-size: 13px;
      line-height: 1.32;
    }
    .symbol-catalog-table th {
      font-size: 11px;
    }
    .symbol-catalog-table .pill {
      min-height: 22px;
      padding: 1px 6px;
      font-size: 11px;
    }
    .symbol-catalog-table .symbol-template-cell {
      gap: 5px;
    }
    .symbol-catalog-table .symbol-template-btn {
      min-height: 26px;
      padding: 3px 6px;
      font-size: 11px;
    }
    .symbol-table th[data-symbol-sort] {
      cursor: pointer;
    }
    .symbol-table th[data-symbol-sort][draggable="true"] {
      cursor: grab;
    }
    .balance-pnl-block {
      border-top: 1px solid var(--line);
      padding-top: 10px;
    }
    .balance-pnl-block .analysis-metrics {
      grid-template-columns: repeat(5, minmax(88px, 1fr));
      gap: 8px;
      margin: 0;
    }
    .balance-pnl-block .analysis-card {
      min-height: 58px;
      padding: 8px;
    }
    .balance-pnl-block .analysis-card .value {
      font-size: 15px;
    }
    .analysis-usdt-chart-card {
      border-top: 1px solid var(--line);
      padding-top: 10px;
      min-height: 0;
    }
    .analysis-peak-snapshots {
      display: grid;
      width: 100%;
      grid-template-columns: minmax(0, 1fr);
      gap: 8px;
      margin: 10px 0;
    }
    .analysis-peak-card {
      min-width: 0;
      border: 1px solid var(--line);
      border-radius: 8px;
      padding: 10px;
      background: var(--panel);
    }
    .analysis-peak-card h4 {
      margin: 0 0 8px;
      font-size: 13px;
    }
    .analysis-peak-value {
      font-size: 16px;
      font-weight: 700;
      overflow-wrap: anywhere;
    }
    .analysis-peak-meta {
      color: var(--muted);
      font-size: 12px;
      margin-top: 4px;
      overflow-wrap: anywhere;
    }
    .analysis-peak-card details {
      border-top: 1px solid var(--line);
      margin-top: 8px;
      padding-top: 8px;
    }
    .analysis-peak-card summary {
      cursor: pointer;
      color: var(--text);
      font-size: 12px;
    }
    .analysis-peak-table-wrap {
      margin-top: 8px;
      overflow-x: auto;
    }
    .analysis-peak-table {
      width: 100%;
      border-collapse: collapse;
      font-size: 12px;
      white-space: nowrap;
    }
    .analysis-peak-table th,
    .analysis-peak-table td {
      border-bottom: 1px solid var(--line);
      padding: 6px;
      text-align: left;
    }
    .analysis-exchange-block + .analysis-exchange-block {
      margin-top: 14px;
    }
    .analysis-pagination {
      display: flex;
      align-items: center;
      justify-content: flex-end;
      gap: 8px;
      flex-wrap: wrap;
    }
    .analysis-trade-history-card {
      border-top: 1px solid var(--line);
      padding-top: 12px;
    }
    .analysis-trade-history-actions {
      display: inline-flex;
      align-items: center;
      gap: 10px;
      flex-wrap: wrap;
      justify-content: flex-end;
    }
    .analysis-symbol-stats-card {
      margin-top: 14px;
    }
    .analysis-symbol-stats-table {
      min-width: 900px;
    }
    .analysis-symbol-stats-table th,
    .analysis-symbol-stats-table td {
      white-space: nowrap;
    }
    .exchange-order-history-card {
      margin-top: 16px;
    }
    .exchange-order-history-toolbar {
      display: grid;
      grid-template-columns: minmax(140px, .28fr) minmax(240px, 1fr) auto minmax(240px, 1fr);
      align-items: center;
      gap: 10px;
      margin: 0 0 10px;
    }
    .exchange-order-history-toolbar select,
    .exchange-order-history-toolbar input {
      width: 100%;
      min-width: 0;
    }
    .exchange-order-history-table {
      min-width: 1720px;
    }
    .exchange-order-history-table th,
    .exchange-order-history-table td {
      font-size: 12px;
      line-height: 1.35;
      white-space: nowrap;
      overflow: visible;
      overflow-wrap: normal;
    }
    .exchange-order-history-table .exchange-order-created-col {
      width: 155px;
    }
    .exchange-order-history-table .exchange-order-exchange-col {
      width: 85px;
    }
    .exchange-order-history-table .exchange-order-env-col {
      width: 70px;
    }
    .exchange-order-history-table .exchange-order-inst-id-col {
      width: 100px;
    }
    .exchange-order-history-table .exchange-order-remote-id-col {
      width: 125px;
    }
    .exchange-order-history-table .exchange-order-client-id-col {
      width: 250px;
    }
    .exchange-order-history-table .exchange-order-side-col {
      width: 70px;
    }
    .exchange-order-history-table .exchange-order-status-col {
      width: 90px;
    }
    .exchange-order-history-table .exchange-order-type-col {
      width: 155px;
    }
    .exchange-order-history-table .exchange-order-price-col,
    .exchange-order-history-table .exchange-order-average-price-col {
      width: 105px;
    }
    .exchange-order-history-table .exchange-order-quantity-col {
      width: 90px;
    }
    .exchange-order-history-table td.time {
      text-overflow: clip;
    }
    .exchange-order-history-table td.order-id {
      text-overflow: clip;
    }
    .exchange-order-history-table .status-filled,
    .exchange-order-history-table .status-closed { color: var(--positive); }
    .exchange-order-history-table .status-canceled,
    .exchange-order-history-table .status-rejected,
    .exchange-order-history-table .status-expired { color: var(--negative); }
    .exchange-order-history-error {
      color: var(--negative);
      min-width: 0;
    }
    @media (max-width: 760px) {
      .exchange-order-history-toolbar {
        grid-template-columns: 1fr;
      }
      .exchange-order-history-toolbar select,
      .exchange-order-history-toolbar input {
        min-width: min(100%, 220px);
      }
    }
    .analysis-trade-table {
      min-width: 1560px;
    }
    .analysis-trade-table th,
    .analysis-trade-table td {
      font-size: 12px;
      line-height: 1.35;
    }
    .analysis-trade-table td.time {
      overflow: hidden;
      text-overflow: clip;
    }
    .analysis-trade-table .analysis-entry-time-col { width: 11.4%; }
    .analysis-trade-table .analysis-exit-time-col { width: 11.4%; }
    .analysis-trade-table .analysis-holding-time-col { width: 7%; }
    .analysis-trade-table .analysis-inst-id-col { width: 6.4%; }
    .analysis-trade-table .analysis-side-col { width: 5.4%; }
    .analysis-trade-table .analysis-gamma-col { width: 7.2%; }
    .analysis-trade-table .analysis-strategy-col { width: 9.2%; }
    .analysis-trade-table .analysis-exit-source-col { width: 10%; }
    .analysis-trade-table .analysis-entry-px-col { width: 7%; }
    .analysis-trade-table .analysis-exit-px-col { width: 7%; }
    .analysis-trade-table .analysis-qty-col { width: 7%; }
    .analysis-trade-table .analysis-margin-col { width: 7.6%; }
    .analysis-trade-table .analysis-leverage-col { width: 4.6%; }
    .analysis-trade-table .analysis-realized-pnl-col { width: 7.4%; }
    .analysis-trade-table .analysis-pnl-ratio-col { width: 5.8%; }
    .analysis-trade-table .analysis-fee-col { width: 8.2%; }
    .analysis-trade-table .analysis-net-pnl-col { width: 7.6%; }
    .analysis-trade-table .analysis-turnover-col { width: 8.6%; }
    .analysis-symbol-link {
      appearance: none;
      border: 0;
      background: transparent;
      color: var(--link);
      cursor: pointer;
      font: inherit;
      font-weight: 700;
      padding: 0;
      text-decoration: underline;
      text-decoration-color: color-mix(in srgb, var(--link) 45%, transparent);
      text-underline-offset: 3px;
    }
    .analysis-symbol-link:hover,
    .position-symbol-link:hover { color: var(--text); }
    .analysis-symbol-link:focus-visible,
    .position-symbol-link:focus-visible { outline: 2px solid var(--link); outline-offset: 3px; border-radius: 3px; }
    .position-symbol-link {
      appearance: none;
      border: 0;
      background: transparent;
      color: var(--link);
      cursor: pointer;
      font: inherit;
      font-weight: 700;
      padding: 0;
      text-decoration: underline;
      text-decoration-color: color-mix(in srgb, var(--link) 45%, transparent);
      text-underline-offset: 3px;
    }
    .analysis-realized-pnl-cell {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 6px;
      white-space: nowrap;
    }
    .positions-table {
      min-width: 1600px;
    }
    .positions-table th,
    .positions-table td {
      font-size: 12px;
      line-height: 1.35;
    }
    .symbol-table th[draggable="true"] {
      cursor: grab;
      user-select: none;
    }
    .symbol-table th.is-dragging {
      opacity: 0.55;
    }
    .symbol-table th.is-drop-target {
      outline: 2px solid var(--accent);
      outline-offset: -2px;
    }
    .positions-table .pos-exchange-col { width: 3.84%; }
    .positions-table .pos-symbol-col { width: 7.8%; }
    .positions-table .pos-side-col { width: 5.44%; }
    .positions-table .pos-strategy-col { width: 5.76%; }
    .positions-table .pos-size-col { width: 6.1%; }
    .positions-table .pos-price-col { width: 5.6%; }
    .positions-table .pos-margin-col { width: 5.9%; }
    .positions-table .pos-leverage-col { width: 3.9%; }
    .positions-table .pos-position-amount-col { width: 6.3%; }
    .positions-table .pos-pnl-col { width: 6.5%; }
    .positions-table .pos-rate-col { width: 5.2%; }
    .positions-table .pos-entry-time-col { width: 8.1%; }
    .positions-table .pos-holding-time-col { width: 5.94%; }
    .positions-table .pos-actions-col { width: 23.3%; }
    .pending-order-table {
      min-width: 1500px;
    }
    .pending-order-table th,
    .pending-order-table td {
      padding: 8px 10px;
      vertical-align: middle;
      line-height: 1.35;
    }
    .pending-order-table .pending-price-cell,
    .pending-order-table .pending-mid-cell {
      white-space: nowrap;
      overflow-wrap: normal;
      font-variant-numeric: tabular-nums;
    }
    .pending-price-lines {
      display: flex;
      flex-direction: column;
      gap: 2px;
      min-width: 0;
    }
    .pending-order-table .pending-exchange-col { width: 5.5%; }
    .pending-order-table .pending-time-col { width: 9%; }
    .pending-order-table .pending-symbol-col { width: 8.5%; }
    .pending-order-table .pending-side-col { width: 6%; }
    .pending-order-table .pending-pos-side-col { width: 5%; }
    .pending-order-table .pending-type-col { width: 7%; }
    .pending-order-table .pending-price-col { width: 12%; }
    .pending-order-table .pending-mid-col { width: 10%; }
    .pending-order-table .pending-size-col { width: 7%; }
    .pending-order-table .pending-margin-col { width: 7%; }
    .pending-order-table .pending-filled-col { width: 6%; }
    .pending-order-table .pending-age-col { width: 6.5%; }
    .pending-order-table .pending-state-col { width: 5.5%; }
    .pending-order-table .pending-actions-col {
      width: 8%;
      min-width: 120px;
    }
    .pending-order-table th:last-child,
    .pending-order-table td:last-child {
      position: sticky;
      right: 0;
      z-index: 2;
      background: var(--panel);
      box-shadow: -8px 0 14px -12px rgba(23, 32, 51, 0.75);
    }
    .pending-order-table th:last-child {
      z-index: 3;
    }
    .pending-order-table tbody tr:hover td:last-child {
      background: var(--hover-bg);
    }
    pre {
      margin: 0;
      white-space: pre-wrap;
      overflow-wrap: anywhere;
      background: var(--chart-label-bg);
      color: var(--text);
      border-radius: 8px;
      padding: 12px;
      min-height: 140px;
      font-size: 12px;
    }
    .raw-json-dialog {
      width: min(780px, calc(100vw - 32px));
      border: 1px solid var(--line);
      border-radius: 8px;
      padding: 0;
      color: var(--text);
      background: var(--panel);
      box-shadow: var(--shadow);
    }
    .raw-json-dialog::backdrop {
      background: rgba(15, 23, 42, 0.45);
    }
    .raw-json-dialog:not([open]) {
      display: none;
    }
    .raw-json-head {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 10px;
      padding: 12px 14px;
      border-bottom: 1px solid var(--line);
    }
    .raw-json-dialog pre {
      border-radius: 0;
      min-height: 260px;
      max-height: min(62vh, 560px);
      overflow: auto;
    }
    .raw-json-actions {
      padding: 12px 14px;
      margin-top: 0;
      border-top: 1px solid var(--line);
      justify-content: flex-end;
    }
    .position-symbol-dialog {
      display: flex;
      flex-direction: column;
      width: min(1500px, calc(100vw - 32px));
      height: min(900px, calc(100vh - 32px));
      max-width: none;
      max-height: none;
      border: 1px solid var(--line);
      border-radius: 10px;
      padding: 0;
      box-sizing: border-box;
      overflow: hidden;
      color: var(--text);
      background: var(--panel);
      box-shadow: var(--shadow);
    }
    .position-symbol-dialog::backdrop { background: rgba(15, 23, 42, 0.55); }
    .position-symbol-dialog:not([open]) { display: none; }
    .position-symbol-dialog-head {
      display: flex;
      align-items: flex-start;
      justify-content: space-between;
      gap: 12px;
      flex: 0 0 auto;
      padding: 12px 14px;
      border-bottom: 1px solid var(--line);
    }
    .position-symbol-dialog-head h3 { margin: 0 0 3px; }
    .position-symbol-dialog-body {
      display: flex;
      flex: 1 1 auto;
      height: auto;
      min-height: 0;
      overflow: hidden;
      padding: 12px;
    }
    .position-symbol-detail-panel {
      display: flex;
      flex-direction: column;
      flex: 1 1 auto;
      min-width: 0;
      min-height: 0;
      border: 1px solid var(--line);
      border-radius: 8px;
      background: var(--control-bg);
      padding: 10px;
    }
    .position-symbol-detail-panel h4 { margin: 0 0 8px; }
    .position-symbol-chart-frame {
      display: block;
      flex: 1 1 auto;
      width: 100%;
      height: auto;
      min-height: 420px;
      border: 1px solid var(--line);
      border-radius: 6px;
      background: var(--chart-bg);
    }
    @media (max-width: 1100px) {
      .position-symbol-dialog { height: min(900px, calc(100vh - 20px)); }
      .position-symbol-dialog-body { display: flex; flex-direction: column; overflow: auto; }
      .position-symbol-detail-panel { flex: 0 0 auto; }
      .position-symbol-chart-frame { flex: 0 0 auto; height: min(62vh, 620px); }
    }
    .toast {
      position: fixed;
      top: 50%;
      left: 50%;
      right: auto;
      bottom: auto;
      transform: translate(-50%, -50%);
      max-width: 420px;
      background: var(--nav-bg);
      color: var(--text);
      border-radius: 8px;
      padding: 12px 14px;
      box-shadow: var(--shadow);
      display: none;
      z-index: 10;
      font-size: 16px;
      line-height: 1.5;
      text-align: center;
    }
    .toast.show { display: block; }
    .build-footer {
      width: 100%;
      text-align: center;
      color: var(--muted);
      font-size: 12px;
      line-height: 1.4;
      padding: 8px 18px 18px;
      overflow-wrap: anywhere;
    }
    @media (max-width: 1200px) {
      .position-monitor-grid { grid-template-columns: repeat(4, minmax(150px, 1fr)); }
      .position-monitor-daily-note { grid-column: span 2; }
    }
    @media (max-width: 880px) {
      .bar { gap: 6px; }
      .status, .grid, .grid.two, .split, .api-key-layout, .analysis-metrics, .asset-metrics, .symbol-metrics, .position-metrics, .dashboard-balance-grid, .analysis-balance-grid, .position-monitor-grid { grid-template-columns: 1fr; }
      .position-monitor-daily-note { grid-column: span 1; }
      .template-title-row { grid-template-columns: 1fr; }
      .analysis-period-row { flex-direction: column; }
      .analysis-time-status { min-width: 0; }
      .balance-window-toolbar { justify-content: flex-start; }
      main { padding: 12px; }
      section { padding: 12px; }
      #usdt-chart { height: 320px; }
      #usdt-chart.mini-usdt-chart { height: 240px; }
      .mini-usdt-chart { height: 240px; }
      .dashboard-balance-grid .mini-usdt-chart { height: 343px; }
      #analysis .mini-usdt-chart { height: 346px; }
      .analysis-peak-snapshots { grid-template-columns: minmax(0, 1fr); }
      .exchange-balance-metrics { min-height: 0; }
      .dashboard-balance-grid .analysis-metrics.symbol-metrics {
        grid-template-columns: repeat(2, minmax(0, 1fr));
        gap: 8px;
        margin: 10px 0;
      }
      .dashboard-balance-grid .analysis-card {
        min-height: 62px;
        padding: 8px;
      }
      .dashboard-balance-grid .analysis-card .value {
        font-size: 15px;
      }
      .dashboard-balance-period-row .balance-window-toolbar {
        flex: 0 0 auto;
        width: 100%;
      }
      .tvbot-page-toolbar { justify-content: flex-start; }
      .balance-window-toolbar { gap: 5px; }
      .balance-window-toolbar .balance-window-btn { min-height: 32px; padding: 6px 8px; font-size: 13px; }
      .chart-wrap { min-height: 0; padding: 6px; }
      .section-head { gap: 8px; }
      .coinpair-filter-parameter-grid { grid-template-columns: 1fr; }
      .coinpair-filter-parameter + .coinpair-filter-parameter {
        padding-top: 14px;
        padding-left: 0;
        border-top: 1px solid var(--line);
        border-left: 0;
      }
      .coinpair-cooldown-settings { grid-template-columns: 1fr; }
      .coinpair-cooldown-submit .btn { width: 100%; }
      .coinpair-cooldown-item { max-width: none; }
    }
  </style>
</head>
<body>
  {{UNIFIED_NAV}}

  <main>
    <div class="tvbot-page-toolbar">
      <div class="global-exchange-switch" role="group" aria-label="全局交易所">
        <button type="button" data-global-exchange="binance" aria-selected="true">Binance</button>
        <button type="button" data-global-exchange="gate">Gate</button>
      </div>
    </div>
    <div class="status" id="order-info-status" hidden>
      <div class="metric"><div class="label">交易环境</div><div class="value" id="metric-env">读取中…</div></div>
      <div class="metric"><div class="label">交易 API</div><div class="value" id="metric-api-keys">读取中…</div></div>
      <div class="metric"><div class="label" id="metric-amount-label">下单金额</div><div class="value" id="metric-amount">读取中…</div></div>
      <div class="metric"><div class="label">最近信号</div><div class="value" id="metric-orders">-</div></div>
    </div>

    <section id="dashboard" class="active">
      <div class="section-head">
        <h2>资金</h2>
        <div class="actions" style="margin-top:0">
          <button class="btn" type="button" id="refresh-all">刷新</button>
        </div>
      </div>
      <p class="muted" id="dashboard-balance-sampling-note">后台每 5 分钟采集一次三家交易所余额并生成权益数据点（Gate 含持仓浮盈浮亏）；未配置 API Key 的交易所自动跳过。</p>
      <div class="analysis-period-row dashboard-balance-period-row">
        <div class="analysis-time-status">
          <div class="label">资金回看</div>
          <div class="value" id="dashboard-balance-window-label">24h</div>
        </div>
        <div class="balance-window-toolbar" role="group" aria-label="资金回看周期">
          <button class="btn small balance-window-btn dashboard-balance-window-btn" type="button" data-dashboard-balance-minutes="60">1h</button>
          <button class="btn small balance-window-btn dashboard-balance-window-btn" type="button" data-dashboard-balance-minutes="240">4h</button>
          <button class="btn small balance-window-btn dashboard-balance-window-btn" type="button" data-dashboard-balance-minutes="480">8h</button>
          <button class="btn small balance-window-btn dashboard-balance-window-btn" type="button" data-dashboard-balance-minutes="720">12h</button>
          <button class="btn small balance-window-btn dashboard-balance-window-btn" type="button" data-dashboard-balance-minutes="1440">24h</button>
          <button class="btn small balance-window-btn dashboard-balance-window-btn" type="button" data-dashboard-balance-minutes="2880">2d</button>
          <button class="btn small balance-window-btn dashboard-balance-window-btn" type="button" data-dashboard-balance-minutes="4320">3d</button>
          <button class="btn small balance-window-btn dashboard-balance-window-btn" type="button" data-dashboard-balance-minutes="10080">7d</button>
        </div>
      </div>
      <div class="dashboard-balance-grid">
        <div class="balance-chart-card" data-exchange-view="okx" hidden>
          <div class="section-head" style="margin-bottom:8px">
            <h3>OKX USDT 余额</h3>
            <span class="muted" id="overview-okx-status">-</span>
          </div>
          <div class="analysis-metrics symbol-metrics">
            <div class="analysis-card"><div class="label">USDT估值</div><div class="value" id="overview-okx-eq">-</div></div>
            <div class="analysis-card"><div class="label">可用</div><div class="value" id="overview-okx-avail">-</div></div>
            <div class="analysis-card"><div class="label">交易 API</div><div class="value" id="overview-okx-api">-</div></div>
            <div class="analysis-card"><div class="label">更新时间</div><div class="value" id="overview-okx-updated">-</div></div>
          </div>
          <div class="dashboard-order-stats">
            <div class="section-head" style="margin:12px 0 8px"><h3>历史订单统计</h3><span class="muted" id="overview-okx-order-stats-status">-</span></div>
            <div class="analysis-metrics">
              <div class="analysis-card"><div class="label">已平仓净盈亏</div><div class="value" id="overview-okx-net-pnl">-</div></div>
              <div class="analysis-card"><div class="label">胜率</div><div class="value" id="overview-okx-win-rate">-</div></div>
              <div class="analysis-card"><div class="label">盈利因子</div><div class="value" id="overview-okx-profit-factor">-</div></div>
              <div class="analysis-card"><div class="label">盈亏比</div><div class="value" id="overview-okx-payoff-ratio">-</div></div>
              <div class="analysis-card"><div class="label">仓位数</div><div class="value" id="overview-okx-trades">-</div></div>
              <div class="analysis-card"><div class="label">周期成交额</div><div class="value" id="overview-okx-turnover">-</div></div>
              <div class="analysis-card"><div class="label">周期手续费</div><div class="value" id="overview-okx-fees">-</div></div>
              <div class="analysis-card"><div class="label">当前持仓</div><div class="value" id="overview-okx-position-count">-</div></div>
              <div class="analysis-card"><div class="label">持仓浮盈</div><div class="value" id="overview-okx-position-upl">-</div></div>
            </div>
          </div>
          <svg id="overview-okx-usdt-chart" class="mini-usdt-chart" role="img" aria-label="OKX USDT balance chart"></svg>
        </div>
        <div class="balance-chart-card" data-exchange-view="binance">
          <div class="section-head" style="margin-bottom:8px">
            <h3>Binance USDT 余额</h3>
            <span class="muted" id="overview-binance-status">-</span>
          </div>
          <div class="analysis-metrics symbol-metrics">
            <div class="analysis-card"><div class="label">USDT估值</div><div class="value" id="overview-binance-eq">-</div></div>
            <div class="analysis-card"><div class="label">可用</div><div class="value" id="overview-binance-avail">-</div></div>
            <div class="analysis-card"><div class="label">交易 API</div><div class="value" id="overview-binance-api">-</div></div>
            <div class="analysis-card"><div class="label">更新时间</div><div class="value" id="overview-binance-updated">-</div></div>
          </div>
          <div class="dashboard-order-stats">
            <div class="section-head" style="margin:12px 0 8px"><h3>历史订单统计</h3><span class="muted" id="overview-binance-order-stats-status">-</span></div>
            <div class="analysis-metrics">
              <div class="analysis-card"><div class="label">已平仓净盈亏</div><div class="value" id="overview-binance-net-pnl">-</div></div>
              <div class="analysis-card"><div class="label">胜率</div><div class="value" id="overview-binance-win-rate">-</div></div>
              <div class="analysis-card"><div class="label">盈利因子</div><div class="value" id="overview-binance-profit-factor">-</div></div>
              <div class="analysis-card"><div class="label">盈亏比</div><div class="value" id="overview-binance-payoff-ratio">-</div></div>
              <div class="analysis-card"><div class="label">仓位数</div><div class="value" id="overview-binance-trades">-</div></div>
              <div class="analysis-card"><div class="label">周期成交额</div><div class="value" id="overview-binance-turnover">-</div></div>
              <div class="analysis-card"><div class="label">周期手续费</div><div class="value" id="overview-binance-fees">-</div></div>
              <div class="analysis-card"><div class="label">当前持仓</div><div class="value" id="overview-binance-position-count">-</div></div>
              <div class="analysis-card"><div class="label">持仓浮盈</div><div class="value" id="overview-binance-position-upl">-</div></div>
            </div>
          </div>
          <svg id="overview-binance-usdt-chart" class="mini-usdt-chart" role="img" aria-label="Binance USDT balance chart"></svg>
        </div>
        <div class="balance-chart-card" data-exchange-view="gate">
          <div class="section-head" style="margin-bottom:8px">
            <h3>Gate USDT 余额</h3>
            <span class="muted" id="overview-gate-status">-</span>
          </div>
          <div class="analysis-metrics symbol-metrics">
            <div class="analysis-card"><div class="label">USDT估值</div><div class="value" id="overview-gate-eq">-</div></div>
            <div class="analysis-card"><div class="label">可用</div><div class="value" id="overview-gate-avail">-</div></div>
            <div class="analysis-card"><div class="label">交易 API</div><div class="value" id="overview-gate-api">-</div></div>
            <div class="analysis-card"><div class="label">更新时间</div><div class="value" id="overview-gate-updated">-</div></div>
          </div>
          <div class="dashboard-order-stats">
            <div class="section-head" style="margin:12px 0 8px"><h3>历史订单统计</h3><span class="muted" id="overview-gate-order-stats-status">-</span></div>
            <div class="analysis-metrics">
              <div class="analysis-card"><div class="label">已平仓净盈亏</div><div class="value" id="overview-gate-net-pnl">-</div></div>
              <div class="analysis-card"><div class="label">胜率</div><div class="value" id="overview-gate-win-rate">-</div></div>
              <div class="analysis-card"><div class="label">盈利因子</div><div class="value" id="overview-gate-profit-factor">-</div></div>
              <div class="analysis-card"><div class="label">盈亏比</div><div class="value" id="overview-gate-payoff-ratio">-</div></div>
              <div class="analysis-card"><div class="label">仓位数</div><div class="value" id="overview-gate-trades">-</div></div>
              <div class="analysis-card"><div class="label">周期成交额</div><div class="value" id="overview-gate-turnover">-</div></div>
              <div class="analysis-card"><div class="label">周期手续费</div><div class="value" id="overview-gate-fees">-</div></div>
              <div class="analysis-card"><div class="label">当前持仓</div><div class="value" id="overview-gate-position-count">-</div></div>
              <div class="analysis-card"><div class="label">持仓浮盈</div><div class="value" id="overview-gate-position-upl">-</div></div>
            </div>
          </div>
          <svg id="overview-gate-usdt-chart" class="mini-usdt-chart" role="img" aria-label="Gate USDT balance chart"></svg>
        </div>
      </div>
    </section>

    <section id="system">
      <div class="section-head">
        <h2>系统信息</h2>
        <div class="actions" style="margin-top:0">
          <button class="btn success" type="button" id="check-okx">检查交易所</button>
        </div>
      </div>
      <div class="split">
        <div>
          <h3>运行配置</h3>
          <table style="margin-top:10px">
            <tbody id="system-config"></tbody>
          </table>
        </div>
        <div>
          <h3>交易所检查</h3>
          <pre id="okx-output">-</pre>
        </div>
      </div>
    </section>

    <section id="positions">
      <div class="section-head">
        <h2>当前持仓</h2>
        <div class="analysis-controls">
          <label class="position-environment-control">交易环境<select id="position-environment" aria-label="持仓交易环境">
            <option value="demo">模拟盘</option>
            <option value="live">实盘</option>
          </select></label>
          <span class="exchange-summary" id="position-exchange-summary">Binance USDⓈ-M / Gate.io</span>
          <span class="position-sync-indicator" id="position-sync-indicator" data-status="syncing" role="status" aria-label="持仓同步中" title="持仓同步中"></span>
          <button class="btn danger" type="button" id="close-all-positions" disabled>一键平仓</button>
          <button class="btn primary" type="button" id="refresh-positions">刷新持仓</button>
        </div>
      </div>
      <div class="analysis-metrics position-metrics">
        <div class="analysis-card"><div class="label">持仓数</div><div class="value" id="positions-count">-</div></div>
        <div class="analysis-card"><div class="label">名义价值</div><div class="value" id="positions-notional">-</div></div>
        <div class="analysis-card"><div class="label">未实现盈亏</div><div class="value" id="positions-upl">-</div></div>
        <div class="analysis-card"><div class="label">收益率</div><div class="value" id="positions-return">-</div></div>
        <div class="analysis-card"><div class="label">USDT权益</div><div class="value" id="positions-balance">-</div><div class="muted" id="positions-balance-status"></div></div>
        <div class="analysis-card"><div class="label">可用USDT</div><div class="value" id="positions-available">-</div></div>
        <div class="analysis-card"><div class="label">更新时间</div><div class="value" id="positions-updated">-</div></div>
      </div>
      <div class="symbol-table-wrap">
        <table class="symbol-table positions-table">
          <colgroup id="position-cols"></colgroup>
          <thead id="position-head"></thead>
          <tbody id="position-rows"></tbody>
        </table>
      </div>
      <div class="position-monitor-panel">
        <div class="section-head">
          <div>
            <h3>自动扫描持仓</h3>
            <div class="position-monitor-status" id="position-monitor-status">-</div>
            <div class="position-monitor-status" id="position-monitor-active-exchanges">当前租户启用交易所：-</div>
          </div>
          <button class="btn primary" type="button" id="save-position-monitor">保存自动扫描</button>
        </div>
        <div class="position-monitor-grid position-monitor-primary-grid">
          <label class="check"><input id="position-monitor-enabled" type="checkbox">启用自动扫描/平仓</label>
          <label>扫描间隔秒<input id="position-monitor-interval" type="number" min="1" step="1"></label>
          <label>止盈 %<input id="position-monitor-tp" type="number" min="0.01" step="0.01"></label>
          <label>止损 %<input id="position-monitor-sl" type="number" min="0.01" step="0.01"></label>
          <label>自动平仓最短持仓（分钟）<input id="position-monitor-min-minutes" type="number" min="15" step="1"></label>
          <input id="position-monitor-sl-minutes" type="hidden" value="30">
          </div>
        <div class="position-monitor-grid position-monitor-secondary-grid">
          <label class="check"><input id="position-monitor-low-margin-enabled" type="checkbox">低保证金自动清理</label>
          <label>保证金阈值（USDT）<input id="position-monitor-low-margin-threshold" type="number" min="0.01" step="0.01"></label>
          <label>低保证金持仓小时数<input id="position-monitor-low-margin-hours" type="number" min="1" step="1"></label>
          <label class="check"><input id="position-monitor-daily-enabled" type="checkbox">每日定时平仓</label>
          <label>平仓时间（中国时间）<input id="position-monitor-daily-time" type="time" min="00:00" max="23:59" step="60"></label>
          <div class="muted position-monitor-daily-note">自动扫描止盈/止损只处理持仓超过15分钟的币对；每日平仓在设定时间前8分钟、设定时间、后7分钟各执行一次，三次均处理主交易所全部未平仓位（包含低于保证金阈值的仓位）；低保证金自动清理另按持仓时长和减仓记录条件触发。交易所原生保护单仍禁用；限价追价。</div>
        </div>
      </div>
      <div class="section-head" style="margin:18px 0 10px">
        <h3>当前挂单</h3>
        <div class="actions" style="margin-top:0">
          <div class="pending-order-switch" role="group" aria-label="挂单类型">
            <button class="btn small pending-order-group-btn" type="button" data-pending-order-group="normal" aria-selected="true">基础订单 (0)</button>
            <button class="btn small pending-order-group-btn" type="button" data-pending-order-group="algo">算法订单 (0)</button>
          </div>
          <span class="muted" id="pending-orders-updated">-</span>
        </div>
      </div>
      <div class="symbol-table-wrap">
        <table class="symbol-table pending-order-table">
          <colgroup id="pending-order-cols"></colgroup>
          <thead id="pending-order-head"></thead>
          <tbody id="pending-order-rows"></tbody>
        </table>
      </div>
    </section>

    <section id="analysis" aria-label="订单分析">
      <div class="analysis-period-row analysis-order-period-row">
        <div class="analysis-time-status">
          <div class="label">订单时间</div>
          <div class="value" id="analysis-updated">-</div>
          <div class="analysis-account-row">
            <span class="analysis-api-badge" id="analysis-api-badge" hidden></span>
            <span class="analysis-connection-indicator" id="analysis-connection-indicator" data-state="unknown" role="status" aria-live="polite" hidden></span>
            <span class="analysis-cache-status" id="analysis-cache-status"></span>
          </div>
        </div>
      </div>
      <div class="analysis-balance-grid">
        <div class="balance-chart-card exchange-balance-card" data-exchange-view="okx" hidden>
          <div class="section-head" style="margin-bottom:0">
            <h3>OKX 订单</h3>
            <span class="muted" id="analysis-okx-balance-status">-</span>
          </div>
          <div class="analysis-usdt-block">
            <div class="section-head" style="margin-bottom:0">
              <h3>USDT 估值表</h3>
            </div>
            <div class="analysis-metrics symbol-metrics exchange-balance-metrics">
              <div class="analysis-card"><div class="label">周期起始</div><div class="value" id="analysis-okx-window-start">-</div></div>
              <div class="analysis-card"><div class="label">当前USDT</div><div class="value" id="analysis-usdt-eq">-</div></div>
              <div class="analysis-card"><div class="label">周期变化（含资金流）</div><div class="value" id="analysis-okx-window-change">-</div></div>
              <div class="analysis-card"><div class="label">最大回撤</div><div class="value" id="analysis-okx-max-drawdown">-</div></div>
              <div class="analysis-card"><div class="label">更新时间</div><div class="value" id="analysis-balance-updated">-</div></div>
            </div>
          </div>
          <div class="analysis-exchange-block balance-pnl-block">
            <div class="analysis-metrics">
              <div class="analysis-card"><div class="label">周期已平仓净盈亏</div><div class="value" id="analysis-okx-net-pnl">-</div></div>
              <div class="analysis-card"><div class="label">胜率</div><div class="value" id="analysis-okx-win-rate">-</div></div>
              <div class="analysis-card"><div class="label">盈利因子</div><div class="value" id="analysis-okx-profit-factor">-</div></div>
              <div class="analysis-card"><div class="label">盈亏比</div><div class="value" id="analysis-okx-payoff-ratio">-</div></div>
              <div class="analysis-card"><div class="label">仓位数</div><div class="value" id="analysis-okx-trades">-</div></div>
              <div class="analysis-card"><div class="label">已平仓成交额</div><div class="value" id="analysis-okx-turnover">-</div></div>
              <div class="analysis-card"><div class="label">已平仓手续费</div><div class="value" id="analysis-okx-fees">-</div></div>
              <div class="analysis-card"><div class="label">当前持仓</div><div class="value" id="analysis-okx-position-count">-</div></div>
              <div class="analysis-card"><div class="label">持仓浮盈</div><div class="value" id="analysis-okx-position-upl">-</div></div>
            </div>
          </div>
          <div class="analysis-usdt-chart-card">
            <div id="analysis-balance-window-toolbar" class="balance-window-toolbar analysis-balance-window-toolbar" role="group" aria-label="USDT余额周期" hidden>
              <button class="btn small balance-window-btn" type="button" data-balance-minutes="0">当前</button>
              <button class="btn small balance-window-btn" type="button" data-balance-minutes="5">5m</button>
              <button class="btn small balance-window-btn" type="button" data-balance-minutes="10">10m</button>
              <button class="btn small balance-window-btn" type="button" data-balance-minutes="15">15m</button>
              <button class="btn small balance-window-btn" type="button" data-balance-minutes="30">30m</button>
              <button class="btn small balance-window-btn" type="button" data-balance-minutes="60">1h</button>
              <button class="btn small balance-window-btn" type="button" data-balance-minutes="240">4h</button>
              <button class="btn small balance-window-btn" type="button" data-balance-minutes="480">8h</button>
              <button class="btn small balance-window-btn" type="button" data-balance-minutes="720">12h</button>
              <button class="btn small balance-window-btn" type="button" data-balance-minutes="1440">24h</button>
              <button class="btn small balance-window-btn" type="button" data-balance-minutes="2880">48h</button>
              <button class="btn small balance-window-btn" type="button" data-balance-minutes="4320">3d</button>
              <button class="btn small balance-window-btn" type="button" data-balance-minutes="10080">7d</button>
              <button class="btn small balance-window-btn" type="button" data-balance-minutes="43200">30d</button>
              <button class="btn small balance-window-btn" type="button" data-balance-minutes="129600">90d</button>
              <button class="btn small" type="button" id="reset-balance-baseline">重置基准</button>
              <button class="btn small" type="button" id="sync-balance-history">同步历史</button>
            </div>
            <div class="section-head" style="margin:12px 0 8px">
              <h3 id="analysis-okx-usdt-title">USDT 权益图</h3>
              <label class="position-environment-control">API账户<select id="analysis-okx-account" aria-label="OKX 权益账户"></select></label>
            </div>
            <svg id="usdt-chart" class="mini-usdt-chart" role="img" aria-label="OKX USDT equity chart"></svg>
          </div>
        </div>
        <div class="balance-chart-card exchange-balance-card" data-exchange-view="binance">
          <div class="section-head" style="margin-bottom:0">
            <h3>Binance 订单</h3>
            <span class="muted" id="analysis-binance-balance-status">-</span>
          </div>
          <div class="analysis-usdt-block">
            <div class="section-head" style="margin-bottom:0">
              <h3>USDT 估值表</h3>
            </div>
            <div class="analysis-metrics symbol-metrics exchange-balance-metrics">
              <div class="analysis-card"><div class="label">周期起始</div><div class="value" id="analysis-binance-window-start">-</div></div>
              <div class="analysis-card"><div class="label">当前USDT</div><div class="value" id="analysis-binance-usdt-eq">-</div></div>
              <div class="analysis-card"><div class="label">周期变化（含资金流）</div><div class="value" id="analysis-binance-window-change">-</div></div>
              <div class="analysis-card"><div class="label">最大回撤</div><div class="value" id="analysis-binance-max-drawdown">-</div></div>
              <div class="analysis-card"><div class="label">更新时间</div><div class="value" id="analysis-binance-balance-updated">-</div></div>
            </div>
          </div>
          <div class="analysis-exchange-block balance-pnl-block">
            <div class="analysis-metrics">
              <div class="analysis-card"><div class="label">周期已平仓净盈亏</div><div class="value" id="analysis-binance-net-pnl">-</div></div>
              <div class="analysis-card"><div class="label">胜率</div><div class="value" id="analysis-binance-win-rate">-</div></div>
              <div class="analysis-card"><div class="label">盈利因子</div><div class="value" id="analysis-binance-profit-factor">-</div></div>
              <div class="analysis-card"><div class="label">盈亏比</div><div class="value" id="analysis-binance-payoff-ratio">-</div></div>
              <div class="analysis-card"><div class="label">仓位数</div><div class="value" id="analysis-binance-trades">-</div></div>
              <div class="analysis-card"><div class="label">已平仓成交额</div><div class="value" id="analysis-binance-turnover">-</div></div>
              <div class="analysis-card"><div class="label">已平仓手续费</div><div class="value" id="analysis-binance-fees">-</div></div>
              <div class="analysis-card"><div class="label">当前持仓</div><div class="value" id="analysis-binance-position-count">-</div></div>
              <div class="analysis-card"><div class="label">持仓浮盈</div><div class="value" id="analysis-binance-position-upl">-</div></div>
            </div>
          </div>
          <div class="analysis-usdt-chart-card">
            <div class="section-head" style="margin:12px 0 8px">
              <h3 id="analysis-binance-usdt-title">USDT 权益图</h3>
              <label class="position-environment-control">API账户<select id="analysis-binance-account" aria-label="Binance 权益账户"></select></label>
            </div>
            <svg id="analysis-binance-usdt-chart" class="mini-usdt-chart" role="img" aria-label="Binance USDT equity chart"></svg>
            <p class="muted" id="analysis-binance-equity-reconciliation" hidden></p>
          </div>
        </div>
        <div class="balance-chart-card exchange-balance-card" data-exchange-view="gate">
          <div class="section-head" style="margin-bottom:0">
            <h3>Gate 订单</h3>
            <span class="muted" id="analysis-gate-balance-status">-</span>
          </div>
          <div class="analysis-usdt-block">
            <div class="section-head" style="margin-bottom:0"><h3>USDT 估值表</h3></div>
            <div class="analysis-metrics symbol-metrics exchange-balance-metrics">
              <div class="analysis-card"><div class="label">周期起始</div><div class="value" id="analysis-gate-window-start">-</div></div>
              <div class="analysis-card"><div class="label">当前USDT</div><div class="value" id="analysis-gate-usdt-eq">-</div></div>
              <div class="analysis-card"><div class="label">周期变化（含资金流）</div><div class="value" id="analysis-gate-window-change">-</div></div>
              <div class="analysis-card"><div class="label">最大回撤</div><div class="value" id="analysis-gate-max-drawdown">-</div></div>
              <div class="analysis-card"><div class="label">更新时间</div><div class="value" id="analysis-gate-balance-updated">-</div></div>
            </div>
          </div>
          <div class="analysis-exchange-block balance-pnl-block">
            <div class="analysis-metrics">
              <div class="analysis-card"><div class="label">周期已平仓净盈亏</div><div class="value" id="analysis-gate-net-pnl">-</div></div>
              <div class="analysis-card"><div class="label">胜率</div><div class="value" id="analysis-gate-win-rate">-</div></div>
              <div class="analysis-card"><div class="label">盈利因子</div><div class="value" id="analysis-gate-profit-factor">-</div></div>
              <div class="analysis-card"><div class="label">盈亏比</div><div class="value" id="analysis-gate-payoff-ratio">-</div></div>
              <div class="analysis-card"><div class="label">仓位数</div><div class="value" id="analysis-gate-trades">-</div></div>
              <div class="analysis-card"><div class="label">已平仓成交额</div><div class="value" id="analysis-gate-turnover">-</div></div>
              <div class="analysis-card"><div class="label">已平仓手续费</div><div class="value" id="analysis-gate-fees">-</div></div>
              <div class="analysis-card"><div class="label">当前持仓</div><div class="value" id="analysis-gate-position-count">-</div></div>
              <div class="analysis-card"><div class="label">持仓浮盈</div><div class="value" id="analysis-gate-position-upl">-</div></div>
            </div>
          </div>
          <div class="analysis-usdt-chart-card">
            <div class="section-head" style="margin:12px 0 8px">
              <h3 id="analysis-gate-usdt-title">USDT 权益图</h3>
              <label class="position-environment-control">API账户<select id="analysis-gate-account" aria-label="Gate 权益账户"></select></label>
            </div>
            <svg id="analysis-gate-usdt-chart" class="mini-usdt-chart" role="img" aria-label="Gate USDT equity chart"></svg>
          </div>
        </div>
      </div>
      <div class="analysis-trade-history-card analysis-symbol-stats-card" id="analysis-symbol-stats-section">
        <div class="section-head" style="margin-bottom:10px">
          <h3 id="analysis-symbol-stats-title">币对已平仓盈亏</h3>
          <span class="muted" id="analysis-symbol-stats-status">-</span>
        </div>
        <div class="symbol-table-wrap">
          <table class="symbol-table analysis-symbol-stats-table">
            <thead>
              <tr><th>币对</th><th>仓位数</th><th>方向</th><th>策略</th><th>平均持仓时间</th><th>平均杠杆</th><th>胜 / 负</th><th>胜率</th><th>盈利合计</th><th>亏损合计</th><th>手续费</th><th>净盈亏</th><th>成交额</th></tr>
            </thead>
            <tbody id="analysis-symbol-stats-rows"></tbody>
          </table>
        </div>
      </div>
      <div class="analysis-trade-history-card" id="analysis-trade-history-section">
        <div class="section-head" style="margin-bottom:10px">
          <h3 id="analysis-trade-history-title">下单盈亏分析</h3>
          <div class="analysis-trade-history-actions">
            <a href="{{DIRECTION_BACKTEST_LINK}}">激进信号方向回测</a>
            <button class="btn small" type="button" id="analysis-trade-aggregate-toggle" hidden aria-pressed="false" aria-label="开启按币对和平仓时间聚合订单" title="按币对和平仓时间聚合订单">聚合</button>
            <span class="muted" id="analysis-trade-history-status">-</span>
          </div>
        </div>
        <div class="symbol-table-wrap">
          <table class="symbol-table analysis-trade-table">
            <colgroup id="analysis-trade-cols"></colgroup>
            <thead id="analysis-trade-head"></thead>
            <tbody id="analysis-trade-rows"></tbody>
          </table>
        </div>
        <div class="analysis-pagination" style="margin-top:10px">
          <button class="btn small" type="button" id="analysis-trade-prev">上一页</button>
          <span class="muted" id="analysis-trade-page-info">-</span>
          <button class="btn small" type="button" id="analysis-trade-next">下一页</button>
        </div>
      </div>
    </section>

    <section id="stopLossAnalysis" aria-label="止盈止损分析">
      <div class="analysis-trade-history-card">
        <div class="section-head" style="margin-bottom:10px">
          <h2>图表周期最高</h2>
          <span class="muted" id="analysis-period-peak-status">-</span>
        </div>
        <div id="analysis-period-peak-card" class="analysis-peak-snapshots"></div>
      </div>
    </section>

    <section id="historyOrders" aria-label="历史订单">
      <div class="analysis-trade-history-card exchange-order-history-card">
        <div class="section-head" style="margin-bottom:10px">
          <h2>交易所历史订单</h2>
          <div class="analysis-trade-history-actions">
            <button class="btn small" type="button" id="exchange-order-sync">同步交易所订单</button>
            <span class="muted" id="exchange-order-sync-status">本地优先加载</span>
          </div>
        </div>
        <div class="exchange-order-history-toolbar" role="group" aria-label="交易所历史订单筛选">
          <select id="exchange-order-status-filter" aria-label="订单状态">
            <option value="">全部状态</option>
            <option value="filled">已成交</option>
            <option value="live">未完成</option>
            <option value="canceled">已取消</option>
            <option value="rejected">已拒绝</option>
            <option value="expired">已过期</option>
          </select>
          <input id="exchange-order-search" type="search" placeholder="搜索订单号、客户订单号或币对" aria-label="搜索交易所历史订单">
          <span class="muted" id="exchange-order-target">-</span>
          <span class="exchange-order-history-error" id="exchange-order-error" role="status"></span>
        </div>
        <div class="symbol-table-wrap">
          <table class="symbol-table exchange-order-history-table">
            <colgroup>
              <col class="exchange-order-created-col"><col class="exchange-order-exchange-col"><col class="exchange-order-env-col">
              <col class="exchange-order-inst-id-col"><col class="exchange-order-remote-id-col"><col class="exchange-order-client-id-col">
              <col class="exchange-order-side-col"><col class="exchange-order-status-col"><col class="exchange-order-type-col">
              <col class="exchange-order-price-col"><col class="exchange-order-average-price-col">
              <col class="exchange-order-quantity-col"><col class="exchange-order-quantity-col"><col class="exchange-order-quantity-col">
            </colgroup>
            <thead>
              <tr>
                <th>创建时间</th><th>交易所</th><th>环境</th><th>币对</th><th>远端订单 ID</th>
                <th>客户订单 ID</th><th>方向</th><th>状态</th><th>类型</th><th>委托价</th><th>均价</th>
                <th>原始量</th><th>成交量</th><th>剩余量</th>
              </tr>
            </thead>
            <tbody id="exchange-order-rows"></tbody>
          </table>
        </div>
        <div class="analysis-pagination" style="margin-top:10px">
          <button class="btn small" type="button" id="exchange-order-prev">上一页</button>
          <span class="muted" id="exchange-order-page-info">-</span>
          <button class="btn small" type="button" id="exchange-order-next">下一页</button>
        </div>
      </div>
    </section>

    <section id="apiKeys">
      <div class="section-head">
        <div>
          <h2>API Key</h2>
          <div class="exchange-tabs" id="api-key-exchange-tabs">
            <button type="button" data-api-key-exchange="binance" aria-selected="true">Binance</button>
            <button type="button" data-api-key-exchange="gate">Gate.io</button>
          </div>
        </div>
      </div>
      <div class="api-key-layout">
        <div class="api-key-form">
          <div class="grid two">
            <label class="api-key-environment-field">交易环境<select id="api-key-environment" aria-label="交易环境">
              <option value="demo">模拟盘</option>
              <option value="live">实盘</option>
            </select></label>
            <label>账户名称<input id="key-name" autocomplete="off" spellcheck="false"></label>
            <label>API ID<input id="key-id" autocomplete="off" spellcheck="false" placeholder="default" readonly></label>
            <label class="check"><input id="key-active" type="checkbox">设为交易 API</label>
          </div>
          <div class="grid api-key-inputs">
            <label id="key-api-label">Binance API Key<input id="key-api" autocomplete="off" spellcheck="false"></label>
            <label id="key-secret-label">Binance Secret Key<input id="key-secret" type="password" autocomplete="new-password" spellcheck="false"></label>
            <label hidden id="key-passphrase-label">Passphrase<input id="key-passphrase" type="password" autocomplete="new-password" spellcheck="false"></label>
          </div>
          <div class="actions api-key-actions">
            <button class="btn success" type="button" id="test-api-keys">测试 API</button>
            <button class="btn primary" type="button" id="save-api-keys" disabled>保存 API Key</button>
            <button class="btn" type="button" id="save-api-key-page">保存页面状态</button>
          </div>
        </div>
        <div>
          <h3>当前状态</h3>
          <table style="margin-top:10px">
            <tbody id="api-key-status"></tbody>
          </table>
        </div>
      </div>
    </section>

    <section id="symbols">
      <div class="section-head">
        <h2>币对配置</h2>
        <div class="symbol-controls">
        <label>交易所<select id="symbol-exchange"><option value="binance">Binance</option><option value="gate">Gate</option></select></label>
          <label>环境<select id="symbol-env"><option value="live">实盘</option><option value="demo">模拟</option></select></label>
          <label>交易范围<select id="symbol-turnover-scope"><option value="top5">成交量前 5</option><option value="top10">成交量前 10</option><option value="top20">成交量前 20</option><option value="top50">成交量前 50</option><option value="top100">成交量前 100</option><option value="top200">成交量前 200</option><option value="top500">成交量前 500</option><option value="all">全部</option></select></label>
          <label class="symbol-search-label"><span id="symbol-search-label-text">搜索成交量前 100 币对</span><input id="symbol-search" autocomplete="off" spellcheck="false" placeholder="例如 BTC"></label>
          <div class="symbol-search-actions">
            <button class="btn" type="button" id="clear-symbol-search" disabled>清除搜索</button>
            <button class="btn primary" type="button" id="refresh-symbols">刷新币对</button>
          </div>
        </div>
      </div>
      <div class="analysis-metrics symbol-metrics">
        <div class="analysis-card"><div class="label">实盘币对</div><div class="value" id="symbol-live-count">-</div></div>
        <div class="analysis-card"><div class="label">模拟币对</div><div class="value" id="symbol-demo-count">-</div></div>
        <div class="analysis-card"><div class="label">本地已配置</div><div class="value" id="symbol-configured-count">-</div></div>
        <div class="analysis-card"><div class="label">当前显示</div><div class="value" id="symbol-visible-count">-</div></div>
      </div>
      <div class="muted" id="symbol-errors" style="margin:0 0 10px"></div>
      <p class="muted" id="symbol-catalog-note" role="status" hidden></p>
      <div class="symbol-table-wrap">
        <table class="symbol-table symbol-catalog-table">
          <colgroup id="symbol-cols"></colgroup>
          <thead id="symbol-head"></thead>
          <tbody id="symbol-rows"></tbody>
        </table>
      </div>
    </section>

    <section id="config">
      <div class="section-head">
        <h2>订单配置</h2>
        <button class="btn primary" type="button" id="save-config">保存订单配置</button>
      </div>
      <div class="grid">
        <label>监听地址<input id="cfg-addr" autocomplete="off"></label>
        <label>数据文件<input id="cfg-data-file" autocomplete="off"></label>
        <label>SQLite 数据库<input id="cfg-database-file" autocomplete="off"></label>
        <label>Binance Base URL<input id="cfg-binance-base-url" autocomplete="off"></label>
        <label>Binance Demo Base URL<input id="cfg-binance-demo-base-url" autocomplete="off"></label>
        <label>Gate Base URL<input id="cfg-gate-base-url" autocomplete="off"></label>
        <label>Gate Demo Base URL<input id="cfg-gate-demo-base-url" autocomplete="off"></label>
        <label>交易环境<select id="cfg-env"><option value="demo">模拟盘</option><option value="live">实盘</option></select></label>
        <label>保证金模式<select id="cfg-margin"><option value="isolated">逐仓</option><option value="cross">全仓</option></select></label>
        <label>持仓模式<select id="cfg-position"><option value="net">单向持仓</option><option value="long_short">双向持仓</option></select></label>
        <label>信号有效秒数<input id="cfg-ttl" type="number" min="1" step="1"></label>
        <label class="check"><input id="cfg-live" type="checkbox">允许实盘交易</label>
      </div>
    </section>

    <section id="orderSettings">
      <div class="section-head">
        <h2>下单设置</h2>
        <button class="btn primary" type="button" id="save-order-settings">保存下单设置</button>
      </div>
      <fieldset style="margin:18px 0; padding:16px; border:1px solid var(--border, #d9dfe8); border-radius:8px"><legend>QuantGlass 策略参数</legend>
      <div class="grid order-settings-grid">
        <label>币对<select id="qg-symbol"><option value="ETHUSDT">ETHUSDT</option><option value="BTCUSDT">BTCUSDT</option><option value="SOLUSDT">SOLUSDT</option></select></label>
        <label>单笔名义金额 USDT<input id="qg-amount" type="number" min="0" step="any" required></label>
        <label>杠杆（留空沿用币安当前值）<input id="qg-leverage" type="number" min="1" max="125" step="1" placeholder="沿用当前杠杆"></label>
        <label>平仓确认方式<select id="qg-mode"><option value="consecutive">连续反向信号</option><option value="cumulative">累计反向信号</option></select></label>
        <label>反向信号确认次数<input id="qg-count" type="number" min="1" max="144" step="1" required></label>
        <label>反向平仓最低强度差（%）<input id="qg-close-imbalance" type="number" min="15" max="99" step="1" required aria-describedby="qg-close-note"></label>
        <label>持仓更新后等待（分钟）<input id="qg-close-delay" type="number" min="0" max="10080" step="1" required aria-describedby="qg-close-note"></label>
        <label>震荡行情首次开仓确认次数<input id="qg-entry-count" type="number" min="1" max="144" step="1" required></label>
        <label>开仓及加仓间隔（分钟）<input id="qg-interval" type="number" min="0" max="10080" step="1" required></label>
        <label>平仓后等待（分钟，0 为关闭）<input id="qg-cooldown" type="number" min="0" max="10080" step="1" required></label>
        <label>加多价格偏离（%）<input id="qg-long-deviation" type="number" min="0.01" max="99" step="any" required></label>
        <label>加空价格偏离（%）<input id="qg-short-deviation" type="number" min="0.01" max="99" step="any" required></label>
        <label>同方向最多入场次数（含首单）<input id="qg-max" type="number" min="1" max="100" step="1" required></label>
        <label class="check"><input id="qg-open" type="checkbox">启用按方向开仓</label>
        <label class="check"><input id="qg-close" type="checkbox">启用反向平仓</label>
      </div>
      <p class="muted"><strong>震荡行情（Gamma &gt; 0）</strong>　首次开仓按 CoinGlass 新快照方向和设置的次数连续确认，加仓独立判断。开多、加多须有多单爆仓，开空、加空须有空单爆仓。</p>
      <p class="muted"><strong>趋势行情（Gamma &lt; 0）</strong>　币安标记价严格低于 VAL 且多单爆仓时开空或加空，严格高于 VAH 且空单爆仓时开多或加多。无需 CoinGlass 方向。首次开仓满足条件和风控后当次下单，无需连续确认。价值区缺失或过期时暂停开仓和加仓。</p>
      <p class="muted">Gamma 为零、缺失、无效或过期时暂停开仓和加仓。SOLUSDT 暂无 Gamma，暂不入场。两种行情均要求同币对指定方向最近 10 分钟单笔爆仓至少 200,000 USDT，或最近 30 分钟累计大于 500,000 USDT。</p>
      <p class="muted">加仓还须满足币安标记价相对持仓均价的偏离要求（加多向下、加空向上）。加仓优先于反向平仓，双向持仓禁止加仓。CoinGlass 反向平仓不受 Gamma、入场间隔和爆仓金额限制。全局负 Gamma 策略选“忽略”时仍可能自动平仓。</p>
      <p id="qg-close-note" class="muted">反向平仓每 10 分钟检查一次。开仓、加仓等持仓更新后，等待期结束才开始计数。上下两侧加权清算强度差的绝对值占合计的比例须达到门槛。弱信号会打断连续确认，累计确认保留已有次数。默认 15%、等待 0 分钟。提高门槛或延长等待可能推迟亏损仓位的退出，不影响开仓和加仓。</p>
      <p class="muted">反向平仓还要求币安标记价：平多高于、平空低于当前成交量 POC（最高成交量区间的中点）。POC 使用当前成交量分布时段；数据缺失或过期时仍按原反向信号平仓。</p>
      <span id="qg-status" role="status" aria-live="polite"></span>
      </fieldset>
      <div class="grid order-settings-grid">
        <label>下单金额模式<select id="order-amount-mode"><option value="fixed_usdt">固定 USDT</option><option value="equity_pct">总权益百分比</option></select></label>
        <label id="order-fixed-amount-field">固定/余额失败回退 USDT 金额<input id="order-amount" type="number" min="0" step="0.01"></label>
        <label id="order-equity-pct-field">单笔总权益百分比 %<input id="order-amount-pct" type="number" min="0.01" max="100" step="0.01"></label>
        <label>最多持仓币对数（0=不限）<input id="order-max-open-coinpairs" type="number" min="0" step="1"></label>
        <label>杠杆<input id="order-leverage" type="number" min="1" step="1"></label>
        <label>订单类型<select id="order-type"><option value="market">市价单</option><option value="limit">限价单</option><option value="layered">多层订单</option></select></label>
        <label>风控模式<select id="order-risk-type" disabled><option value="none">不设置（SL/TP已禁用）</option></select></label>
        <label>固定止盈（已禁用）%<input id="order-tp" type="number" min="0" step="0.01" disabled></label>
        <label>固定止损（已禁用）%<input id="order-sl" type="number" min="0" step="0.01" disabled></label>
        <label>移动止损（已禁用）%<input id="order-trailing" type="number" min="0" step="0.01" disabled></label>
        <label>多单限价倍率<input id="order-long-multiplier" type="number" min="0" step="0.000001"></label>
        <label>空单限价倍率<input id="order-short-multiplier" type="number" min="0" step="0.000001"></label>
        <label>24h 交易额排名限制<select id="order-turnover-scope"><option value="top5">前 5</option><option value="top10">前 10</option><option value="top20">前 20</option><option value="top50">前 50</option><option value="top100">前 100</option><option value="top200">前 200</option><option value="top500">前 500</option><option value="all">不限排名</option></select></label>
        <div class="gamma-policy-field" id="gamma-negative-policy-field">
          <div>币对 Gamma&lt;0 开仓策略</div>
          <div class="gamma-policy-options" role="radiogroup" aria-label="币对 Gamma 负值开仓策略">
            <label class="gamma-policy-option"><input type="radio" name="gamma-negative-policy" value="ignore"><span><strong>选项 1：忽略</strong>禁止负 Gamma 币对自动开仓，Binance 同币对持仓满足最短持仓时间后自动平仓。</span></label>
            <label class="gamma-policy-option"><input type="radio" name="gamma-negative-policy" value="passthrough"><span><strong>选项 2：不动</strong>负 Gamma 时保持现有下单逻辑。</span></label>
            <label class="gamma-policy-option"><input type="radio" name="gamma-negative-policy" value="adaptive"><span><strong>选项 3：自适应 Gamma（影子验证）</strong>负 Gamma 首次越过 VAL/VAH 后观察逐笔成交，记录延续或收回。刷单仅记历史。普通信号保持原方向，同账户同币对有冲突时跳过且不反手。</span></label>
          </div>
          <div class="muted">每个币对使用自身的 Deribit Gamma。数据缺失或过期时，信号按无 Gamma 数据处理。自适应 VAL/VAH 信号仍用于影子验证。</div>
          <div class="grid three" style="margin-top:10px">
            <label><span><input id="gamma-flip-guard-enabled" type="checkbox"> 启用 Gamma Flip 开仓保护</span></label>
            <label>Flip 观望区（%）<input id="gamma-flip-near-pct" type="number" min="0.1" max="10" step="0.1"></label>
            <label>连续确认样本数<input id="gamma-flip-confirm-samples" type="number" min="1" max="12" step="1"></label>
          </div>
          <div class="muted">价格进入 Flip 观望区时跳过自动开仓；离开观望区后仍需连续样本保持同一 Gamma 正负状态。数据过期或缺失时按现有信号流程执行，快照仍写入订单记录。</div>
        </div>
      </div>
      <div id="layered-order-fields" style="display:none;margin-top:14px">
        <div class="muted">SL/TP、移动止损及交易所保护单已禁用；多层订单只提交普通入场订单，比例合计必须为 100%。</div>
        <div class="grid two" style="margin-top:10px">
          <label>市价层金额 %<input id="order-layered-market-pct" type="number" min="0" step="0.01"></label>
          <label>信号价限价层金额 %<input id="order-layered-signal-pct" type="number" min="0" step="0.01"></label>
        </div>
        <table style="margin-top:10px">
          <thead><tr><th>层级</th><th>金额比例 %</th><th>实时价偏移 %</th></tr></thead>
          <tbody>
            <tr><th>第 1 层</th><td><input id="order-layered-layer-0-amount" type="number" min="0" step="0.01"></td><td><input id="order-layered-layer-0-offset" type="number" min="0" step="0.01"></td></tr>
            <tr><th>第 2 层</th><td><input id="order-layered-layer-1-amount" type="number" min="0" step="0.01"></td><td><input id="order-layered-layer-1-offset" type="number" min="0" step="0.01"></td></tr>
            <tr><th>第 3 层</th><td><input id="order-layered-layer-2-amount" type="number" min="0" step="0.01"></td><td><input id="order-layered-layer-2-offset" type="number" min="0" step="0.01"></td></tr>
            <tr><th>第 4 层</th><td><input id="order-layered-layer-3-amount" type="number" min="0" step="0.01"></td><td><input id="order-layered-layer-3-offset" type="number" min="0" step="0.01"></td></tr>
          </tbody>
        </table>
      </div>
      <div id="pyramid-order-fields" style="margin-top:14px">
        <label class="check"><input id="order-pyramid-enabled" type="checkbox">启用信号型金字塔加仓</label>
        <div id="pyramid-order-details" style="display:none;margin-top:10px">
          <div class="muted">首单沿用上方金额；同方向信号满足有利价格门槛后，按下方各级总权益百分比加仓。一次多层订单只计作一个金字塔级别。</div>
          <div class="grid two" style="margin-top:10px">
            <label>最多加仓次数<input id="order-pyramid-max-additional" type="number" min="0" max="20" step="1"></label>
            <label>统一有利价格门槛 %<input id="order-pyramid-threshold" type="number" min="0" max="100" step="0.01"></label>
          </div>
          <div id="order-pyramid-levels" class="grid two" style="margin-top:10px"></div>
        </div>
      </div>
      <div class="muted" style="margin-top:10px">按各交易所、各交易环境的 24 小时交易额排名过滤新开仓，适用于 Binance 和 Gate.io；平仓不受影响。点击“保存下单设置”后生效。</div>
      <table style="margin-top:14px">
        <tbody id="order-settings-preview"></tbody>
      </table>
    </section>

    <section id="template">
      <div class="section-head">
        <h2>告警模板</h2>
        <button class="btn primary" type="button" id="make-template">生成模板</button>
      </div>
      <div class="split">
        <div class="grid two">
          <label>Webhook URL<input id="template-webhook-url" readonly></label>
          <label>下单去向<select id="tpl-target-exchange"><option value="binance">Binance USDⓈ-M</option><option value="gate">Gate Futures</option></select></label>
          <label>交易环境<select id="tpl-trade-env"><option value="demo">模拟</option><option value="live">实盘</option></select></label>
          <label>交易 API<select id="tpl-api-id"></select></label>
          <label>币对<input id="tpl-coinpair" list="tpl-coinpair-list" autocomplete="off" spellcheck="false" placeholder="跟随 TradingView ({{ticker}})"><datalist id="tpl-coinpair-list"></datalist></label>
          <label>方向<select id="tpl-direction"><option value="both">多空都做</option><option value="long">只做多</option><option value="short">只做空</option></select></label>
          <label>价格源<select id="tpl-price-source"><option value="close">close</option><option value="high">high</option><option value="low">low</option></select></label>
          <div class="actions" style="margin-top:0"><button class="btn" type="button" id="copy-webhook-url">复制 URL</button></div>
        </div>
        <div>
          <div class="template-title-row">
            <label>报警标题<input id="template-title" readonly></label>
            <button class="btn" type="button" id="copy-template-title">复制标题</button>
          </div>
          <textarea id="template-output" readonly></textarea>
          <div class="actions"><button class="btn" type="button" id="copy-template">复制 JSON</button></div>
        </div>
      </div>
    </section>

    <section id="orders">
      <div class="section-head">
        <div>
          <h2>订单 / 信号历史</h2>
          <span class="muted" id="order-history-status">-</span>
        </div>
        <div class="order-history-actions">
          <select class="order-status-filter" id="order-status-filter" aria-label="筛选订单状态">
            <option value="">全部状态</option>
            <option value="submitted">已下单</option>
            <option value="partial">部分成功</option>
            <option value="ignored">已忽略</option>
            <option value="failed">下单失败</option>
            <option value="rejected">已拒绝</option>
            <option value="duplicate">重复信号</option>
            <option value="accepted">处理中</option>
          </select>
          <select class="order-signal-filter" id="order-signal-filter" aria-label="筛选信号策略">
            <option value="">全部信号</option>
            <option value="aggressive">爆仓策略（激进）</option>
            <option value="steady">爆仓策略（稳健）</option>
            <option value="alert">爆仓策略（预警）</option>
            <option value="manual">爆仓策略（手动）</option>
            <option value="value_area">价值区策略</option>
            <option value="tradingview">TradingView策略</option>
            <option value="position_monitor">持仓监控策略</option>
            <option value="stop_loss">止损策略</option>
            <option value="take_profit">止盈策略</option>
            <option value="analysis_manual">分析手动策略</option>
          </select>
          <select class="order-source-filter" id="order-source-filter" aria-label="筛选信号来源">
            <option value="">全部信号来源</option>
            <option value="binance">Binance</option>
            <option value="gate">Gate</option>
          </select>
          <select class="order-coinpair-filter" id="order-coinpair-filter" aria-label="筛选币对">
            <option value="">全部币对</option>
          </select>
          <input class="order-search-input" id="order-search" autocomplete="off" spellcheck="false" placeholder="币对模糊搜索（如 LTC、LTCUST）/ 金额 / 订单号" aria-label="搜索订单历史">
          <button class="btn" type="button" id="search-orders">搜索</button>
          <button class="btn" type="button" id="clear-order-search" disabled>清除</button>
          <button class="btn" type="button" id="refresh-orders">刷新历史</button>
        </div>
      </div>
      <div class="symbol-table-wrap">
        <table class="orders-table">
          <thead>
            <tr><th>时间</th><th class="order-status">状态</th><th>信号来源</th><th class="order-target">下单去向</th><th>方向</th><th class="order-strategy">策略</th><th class="order-signal-route">信号执行</th><th class="order-market">市场类型</th><th>币对</th><th>价格</th><th>金额</th><th class="order-okx">交易所 / 返回</th></tr>
          </thead>
          <tbody id="order-rows"></tbody>
        </table>
      </div>
      <div class="analysis-pagination" style="margin-top:10px">
        <button class="btn small" type="button" id="order-prev">上一页</button>
        <span class="muted" id="order-page-info">-</span>
        <button class="btn small" type="button" id="order-next">下一页</button>
      </div>
      <div class="coinpair-filter-card coinpair-filter-combined-card">
        <div class="coinpair-filter-parameter-grid">
          <div class="coinpair-filter-parameter">
            <h3>币对黑名单</h3>
            <div class="muted" id="ignored-coinpair-status">当前未启用</div>
            <div class="muted">不区分大小写，采用包含匹配并忽略常见分隔符；只过滤开仓信号，平仓和系统持仓保护不受影响。</div>
            <div class="coinpair-filter-actions">
              <input class="coinpair-filter-input" id="ignored-coinpair" autocomplete="off" spellcheck="false" placeholder="例如 ETH" aria-label="币对黑名单关键字">
              <button class="btn primary" type="button" id="add-ignored-coinpair" disabled>添加黑名单</button>
            </div>
            <h4 class="coinpair-filter-group-title">已添加黑名单</h4>
            <div class="coinpair-filter-list" id="ignored-coinpair-list"><span class="muted coinpair-filter-empty">暂无已添加的币对黑名单</span></div>
          </div>
          <div class="coinpair-filter-parameter">
            <h3>币对白名单</h3>
            <div class="muted" id="coinpair-whitelist-status">当前未启用</div>
            <div class="muted">不区分大小写，采用包含匹配并忽略常见分隔符；填写后只执行命中任一关键字的开仓信号，平仓不受影响。例如输入 ETH，可匹配 ETHUSDT、ETHUSDC、ETHFIUSDT、ETHUSDG 等。</div>
            <div class="coinpair-filter-actions">
              <input class="coinpair-filter-input" id="coinpair-whitelist-keyword" autocomplete="off" spellcheck="false" placeholder="例如 ETH" aria-label="币对白名单关键字">
              <button class="btn primary" type="button" id="add-coinpair-whitelist" disabled>添加白名单</button>
            </div>
            <h4 class="coinpair-filter-group-title">已添加白名单</h4>
            <div class="coinpair-filter-list" id="coinpair-whitelist-list"><span class="muted coinpair-filter-empty">暂无已添加的币对白名单</span></div>
          </div>
        </div>
        <div class="coinpair-filter-group">
          <h4 class="coinpair-filter-group-title">亏损平仓后冷静期</h4>
          <div class="coinpair-filter-actions coinpair-cooldown-settings">
            <div class="coinpair-cooldown-card" id="loss-cooldown-coinpair-card">
              <h5>单币对设置</h5>
              <label class="coinpair-cooldown-checkbox"><input id="loss-cooldown-enabled" type="checkbox">启用亏损平仓后同币对冷静期</label>
              <label class="coinpair-cooldown-duration">时长（小时）<input class="coinpair-cooldown-hours" id="loss-cooldown-coinpair-hours" type="number" min="1" max="8760" step="1" inputmode="numeric"></label>
            </div>
            <div class="coinpair-cooldown-card" id="loss-cooldown-global-card">
              <h5>全局设置</h5>
              <label class="coinpair-cooldown-checkbox"><input id="loss-cooldown-global-enabled" type="checkbox">启用亏损平仓后全局冷静期</label>
              <label class="coinpair-cooldown-duration">时长（小时）<input class="coinpair-cooldown-hours" id="loss-cooldown-global-hours" type="number" min="1" max="8760" step="1" inputmode="numeric"></label>
            </div>
            <div class="coinpair-cooldown-submit">
              <button class="btn primary" type="button" id="save-loss-cooldown">保存冷静期设置</button>
            </div>
          </div>
          <div class="muted coinpair-cooldown-status" id="loss-cooldown-status">-</div>
        </div>
        <div class="coinpair-filter-group">
          <h4 class="coinpair-filter-group-title">动态冷静期（按来源生效）</h4>
          <div class="coinpair-filter-list coinpair-cooldown-list" id="coinpair-cooldown-list"><span class="muted coinpair-filter-empty">暂无冷静期币对</span></div>
        </div>
      </div>
    </section>

    <section id="tradeMonitor">
      <div class="section-head">
        <div>
          <h2>成交监听</h2>
          <span class="muted" id="trade-monitor-status">-</span>
        </div>
        <button class="btn" type="button" id="refresh-trade-monitor">刷新状态</button>
      </div>
      <div class="analysis-metrics symbol-metrics trade-monitor-metrics">
        <div class="analysis-card"><div class="label">监听状态</div><div class="value" id="trade-monitor-running">-</div></div>
        <div class="analysis-card"><div class="label">自动补回</div><div class="value" id="trade-monitor-reentry">-</div></div>
        <div class="analysis-card"><div class="label">Lifecycle</div><div class="value" id="trade-monitor-lifecycle-count">-</div></div>
        <div class="analysis-card"><div class="label">待核对出场</div><div class="value" id="trade-monitor-unreconciled-count">-</div></div>
        <div class="analysis-card"><div class="label">最近事件</div><div class="value" id="trade-monitor-event-count">-</div></div>
      </div>
      <div class="section-head" style="margin:18px 0 10px">
        <h3>监听 Checkpoint</h3>
      </div>
      <div class="symbol-table-wrap">
        <table class="symbol-table">
          <thead><tr><th>交易所</th><th>API</th><th>Symbol</th><th>最近成交</th><th>最近轮询</th><th>错误</th></tr></thead>
          <tbody id="trade-monitor-checkpoints"></tbody>
        </table>
      </div>
      <div class="section-head" style="margin:18px 0 10px">
        <h3>Lifecycle</h3>
      </div>
      <div class="symbol-table-wrap">
        <table class="symbol-table">
          <thead><tr><th>最近更新</th><th>状态</th><th>API</th><th>Symbol</th><th>方向</th><th>入口订单</th><th>退出订单</th><th>补回</th></tr></thead>
          <tbody id="trade-monitor-lifecycles"></tbody>
        </table>
      </div>
      <div class="section-head" style="margin:18px 0 10px">
        <h3>待核对出场成交</h3>
      </div>
      <div class="symbol-table-wrap">
        <table class="symbol-table">
          <thead><tr><th>成交时间</th><th>API</th><th>Symbol</th><th>订单 / 成交</th><th>方向</th><th>归属状态</th><th>原因</th><th>候选 Lifecycle</th><th>尝试次数 / 最近重试</th></tr></thead>
          <tbody id="trade-monitor-unreconciled-fills"></tbody>
        </table>
      </div>
      <div class="section-head" style="margin:18px 0 10px">
        <h3>最近事件</h3>
      </div>
      <div class="symbol-table-wrap">
        <table class="symbol-table">
          <thead><tr><th>时间</th><th>事件</th><th>API</th><th>Symbol</th><th>状态</th><th>说明</th></tr></thead>
          <tbody id="trade-monitor-events"></tbody>
        </table>
      </div>
    </section>

    <section id="menuSettings">
      <div class="section-head">
        <h2>菜单设置</h2>
        <button class="btn primary" type="button" id="save-menu-settings">保存菜单设置</button>
      </div>
      <table>
        <thead>
          <tr><th>首页</th><th>默认菜单</th><th>菜单名称</th><th>是否隐藏</th><th>排序</th></tr>
        </thead>
        <tbody id="menu-settings-rows"></tbody>
      </table>
    </section>

    <section id="upgrade">
      <div class="section-head">
        <h2>升级</h2>
        <div class="actions" style="margin-top:0">
          <button class="btn" type="button" id="refresh-upgrade">刷新状态</button>
          <button class="btn primary" type="button" id="start-upgrade" disabled>开始升级</button>
        </div>
      </div>
      <pre id="upgrade-output">-</pre>
    </section>
  </main>
  <footer class="build-footer">{{APP_FOOTER}}</footer>
  <div class="toast" id="toast"></div>
  <dialog class="raw-json-dialog" id="raw-json-dialog">
    <div class="raw-json-head">
      <h3>原始 JSON</h3>
      <button class="btn small" type="button" id="close-raw-json">关闭</button>
    </div>
    <pre id="raw-json-output">-</pre>
    <div class="actions raw-json-actions">
      <button class="btn" type="button" id="copy-raw-json">复制 JSON</button>
    </div>
  </dialog>
  <dialog class="position-symbol-dialog" id="position-symbol-dialog">
    <div class="position-symbol-dialog-head">
      <div>
        <h3 id="position-symbol-dialog-title">币对详情</h3>
        <div class="muted" id="position-symbol-dialog-status">-</div>
      </div>
      <button class="btn small" type="button" id="close-position-symbol-dialog">关闭</button>
    </div>
    <div class="position-symbol-dialog-body">
      <section class="position-symbol-detail-panel">
        <h4>K线 / 开平仓信息</h4>
        <iframe class="position-symbol-chart-frame" id="position-symbol-chart-frame" title="币对 K 线和开平仓信息" src="about:blank"></iframe>
      </section>
    </div>
  </dialog>

  <script>
    const state = {
      config: null,
      configLoadError: "",
      apiKeys: null,
      apiKeysByExchange: { okx: null, binance: null, gate: null },
      apiKeysByEnvironment: { demo: { okx: null, binance: null, gate: null }, live: { okx: null, binance: null, gate: null } },
      exchangeAvailabilityReady: false,
      apiKeyEnv: "demo",
      apiKeyExchange: "binance",
      selectedAPIID: "",
      selectedAPIIDs: { okx: "", binance: "", gate: "" },
      apiKeyTest: null,
      apiKeyTestID: "",
      apiKeyTestExchange: "binance",
      apiKeyTestEnv: "demo",
      apiKeyTestStale: false,
      apiKeyTestError: null,
      apiKeyTestFingerprint: "",
      orders: [],
      ordersTotal: 0,
      ordersPage: 1,
      ordersSearch: "",
      ordersStatus: "",
      ordersSignal: "",
      ordersSource: "",
      ordersCoinpair: "",
      coinpairBlocks: null,
      coinpairCooldownRemoving: {},
      retrying: {},
      positionClosing: {},
      positionOpening: {},
      positionOpenModeSaving: {},
      positionOpenModePending: {},
      positionOpenModeRequestSeq: {},
      positionClosingAll: false,
      pendingOrderActions: {},
      analysis: null,
      analysisFills: [],
      analysisError: "",
      selectedExchange: "binance",
      analysisTradePage: 1,
      analysisTradeAggregate: false,
      exchangeOrders: [],
      exchangeOrdersLoaded: false,
      exchangeOrdersTotal: 0,
      exchangeOrdersPage: 1,
      exchangeOrderStatus: "",
      exchangeOrderSearch: "",
      exchangeOrderSync: null,
      exchangeOrdersError: "",
      exchangeOrderTarget: null,
      symbolPrecisions: {},
      balanceOverview: null,
      balanceOverviewError: "",
      balanceOverviewLoading: false,
      analysisBalanceOverview: null,
      analysisBalanceOverviewError: "",
      analysisBalanceAPIIDs: { demo: { okx: "", binance: "", gate: "" }, live: { okx: "", binance: "", gate: "" } },
      dashboardBalanceWindowMinutes: 1440,
      dashboardAnalysis: null,
      dashboardAnalysisError: "",
      balanceWindowMinutes: 1440,
      analysisPositions: null,
      analysisAccountPositions: null,
      analysisPositionsError: "",
      positions: null,
      positionsError: "",
      positionSync: { status: "syncing", message: "持仓同步中" },
      positionSyncFailureCount: 0,
      positionSyncStableStatus: "syncing",
      positionSnapshotExpired: false,
      pendingOrders: null,
      pendingOrderGroup: "normal",
      localPendingLimitCloses: [],
      pendingOrdersError: "",
      pendingOrdersLoading: false,
      symbols: null,
      symbolsError: "",
      symbolSort: null,
      symbolMarketInitialized: false,
      tradeMonitor: null,
      tradeMonitorError: "",
      upgrade: null
    };
    let positionViewPollTimer = null;
    let positionViewPollBusy = false;
    let positionRemoteLoadPromise = null;
    let positionRemoteLoadForce = false;
    let positionRemoteLoadController = null;
    let positionSnapshotRevalidationStarted = false;
    let positionLoadSequence = 0;
    let balanceOverviewLoad = null;
    let balanceOverviewLoadSequence = 0;
    let pendingOrdersLoad = null;
    let pendingOrdersLoadSequence = 0;
    let positionEntryTimeSyncTimer = null;
    let positionEntryTimeSyncBusy = false;
    let analysisBalanceRefreshTimer = null;
    let analysisBalanceRefreshBusy = false;
    let analysisConnectionPollTimer = null;
    let analysisConnectionPollBusy = false;
    let dashboardBalanceRefreshTimer = null;
    let dashboardBalanceRefreshBusy = false;
    const apiKeyLoadPromises = {};
    let coinpairBlockPollTimer = null;
    let coinpairBlockPollBusy = false;
    let coinpairBlockCountdownTimer = null;
    let positionSymbolDetailsSequence = 0;
    let analysisLoadPromise = null;
    let analysisLoadKey = "";
    let analysisLoadSequence = 0;
    let analysisTradeLoadSequence = 0;
    let analysisTradeSyncTimer = null;
    let menuSettingsSynced = false;
    let tableColumnDrag = null;
    let tableColumnDropSuppressClick = false;
    let templateTitleGeneratedAt = new Date();
    const positionViewPollIntervalMs = 15 * 1000;
    const positionPageRequestTimeoutMs = 25 * 1000;
    const positionSyncStaleAfterMs = 60 * 1000;
    const positionSnapshotMaxAgeMs = positionSyncStaleAfterMs;
    const positionSyncFailureThreshold = 3;
    const pendingLimitCloseOrderCacheMs = 90000;
    const missingPositionEntrySyncIntervalMs = 180000;
    const analysisBalanceRefreshIntervalMs = 5 * 60 * 1000;
    const dashboardBalanceRefreshIntervalMs = 5 * 60 * 1000;
    const coinpairBlockPollIntervalMs = 20000;
    const defaultMenuItems = [
      { tab: "dashboard", label: "资金" },
      { tab: "system", label: "系统信息", locked: true },
      { tab: "positions", label: "持仓" },
      { tab: "analysis", label: "订单分析" },
      { tab: "historyOrders", label: "历史订单" },
      { tab: "stopLossAnalysis", label: "止盈止损分析" },
      { tab: "symbols", label: "币对配置" },
      { tab: "config", label: "订单配置" },
      { tab: "apiKeys", label: "API Key" },
      { tab: "orderSettings", label: "下单设置" },
      { tab: "template", label: "告警模板" },
      { tab: "orders", label: "订单" },
      { tab: "tradeMonitor", label: "成交监听" },
      { tab: "menuSettings", label: "菜单设置", locked: true },
      { tab: "upgrade", label: "升级" }
    ];
    const positionExchanges = ["binance", "gate"];
    const globalExchangeStorageKey = "tvbot.selectedExchange";
    const apiKeyPageStorageKey = "tvbot.apiKeyPage.v1";
    const positionSnapshotStorageKey = "tvbot.positionSnapshot.v1";
    const ordersPageSize = 20;
    const analysisTradePageSize = 20;
    const exchangeOrderPageSize = 20;
    const analysisTradeAggregateWindowMs = 1000;
    const analysisTradeColumnStorageKey = "tvbot.analysisTradeColumns.v3";
    const analysisTradeColumnDefs = [
      { id: "entry_time", title: "开仓时间", colClass: "analysis-entry-time-col", tdClass: "time", render: (row) => analysisTradeTimeRangeText(row, "entry_time") },
      { id: "exit_time", title: "平仓时间", colClass: "analysis-exit-time-col", tdClass: "time", render: (row) => analysisTradeTimeRangeText(row, "exit_time") },
      { id: "holding_time", title: "单笔持仓时长", colClass: "analysis-holding-time-col", tdClass: "time", render: (row) => analysisTradeHoldingTimeText(row) },
      { id: "inst_id", title: "币对", colClass: "analysis-inst-id-col", renderHTML: (row) => analysisTradeSymbolHTML(row) },
      { id: "side", title: "方向", colClass: "analysis-side-col", toneClass: (row) => analysisPositionSideToneClass(row.side), render: (row) => analysisPositionSideText(row.side) },
      { id: "gamma", title: "Gamma", colClass: "analysis-gamma-col", render: (row) => analysisGammaDirectionText(row) },
      { id: "strategy", title: "策略", colClass: "analysis-strategy-col", render: (row) => analysisStrategyText(row) },
      { id: "exit_source", title: "平仓来源", colClass: "analysis-exit-source-col", render: (row) => analysisExitSourceText(row) },
      { id: "entry_px", title: "开仓价", colClass: "analysis-entry-px-col", render: (row) => analysisPriceText(row, row.entry_px) },
      { id: "exit_px", title: "平仓价", colClass: "analysis-exit-px-col", render: (row) => analysisPriceText(row, row.exit_px) },
      { id: "qty", title: "数量", colClass: "analysis-qty-col", render: (row) => analysisAmountText(row.qty) },
      { id: "margin", title: "保证金", colClass: "analysis-margin-col", render: (row) => analysisFixed2Text(row.margin) },
      { id: "leverage", title: "杠杆", colClass: "analysis-leverage-col", render: (row) => analysisTradeLeverageText(row) },
      { id: "realized_pnl", title: "盈亏", colClass: "analysis-realized-pnl-col", signedField: "realized_pnl", render: (row) => analysisFixed2Text(row.realized_pnl) },
      { id: "pnl_ratio", title: "盈亏比", colClass: "analysis-pnl-ratio-col", toneClass: (row) => signedToneClass(analysisPnLRatioValue(row)), render: (row) => analysisPnLRatioText(row) },
      { id: "fee", title: "手续费", colClass: "analysis-fee-col", render: (row) => tradeFeeText(row) },
      { id: "net_pnl", title: "净盈亏", colClass: "analysis-net-pnl-col", signedField: "net_pnl", render: (row) => analysisFixed2Text(row.net_pnl) },
      { id: "turnover", title: "成交额", colClass: "analysis-turnover-col", render: (row) => analysisFixed2Text(row.turnover) }
    ];
    const balanceWindowOptions = [
      { minutes: 0, label: "当前" },
      { minutes: 5, label: "5m" },
      { minutes: 10, label: "10m" },
      { minutes: 15, label: "15m" },
      { minutes: 30, label: "30m" },
      { minutes: 60, label: "1h" },
      { minutes: 240, label: "4h" },
      { minutes: 480, label: "8h" },
      { minutes: 720, label: "12h" },
      { minutes: 1440, label: "24h" },
      { minutes: 2880, label: "48h" },
      { minutes: 4320, label: "3d" },
      { minutes: 10080, label: "7d" },
      { minutes: 43200, label: "30d" },
      { minutes: 129600, label: "90d" }
    ];
    const $ = (id) => document.getElementById(id);

    const positionTableColumnDefs = [
      { id: "exchange", title: "交易所", colClass: "pos-exchange-col", cell: (row) => textTableCell(exchangeLabel(normalizeExchange(row._exchange || "okx"))) },
      { id: "symbol", title: "币对", colClass: "pos-symbol-col", cell: (row) => positionSymbolCell(row) },
      { id: "side", title: "方向", colClass: "pos-side-col", cell: (row) => positionSideCell(row) },
      { id: "strategy", title: "策略", colClass: "pos-strategy-col", cell: (row) => textTableCell(positionStrategyText(row)) },
      { id: "size", title: "持仓量", colClass: "pos-size-col", cell: (row) => textTableCell(formatQuantityAmount(row, row.pos)) },
      { id: "avg_price", title: "均价", colClass: "pos-price-col", cell: (row) => textTableCell(formatAveragePriceAmount(row, row.avgPx)) },
      { id: "margin", title: "保证金", colClass: "pos-margin-col", cell: (row) => textTableCell(formatFixed2(row.margin)) },
      { id: "leverage", title: "杠杆", colClass: "pos-leverage-col", cell: (row) => textTableCell(asText(row.lever)) },
      { id: "position_amount", title: "仓位金额", colClass: "pos-position-amount-col", cell: (row) => textTableCell(positionAmount(row)) },
      { id: "mark_price", title: "标记价", colClass: "pos-price-col", cell: (row) => textTableCell(formatPriceAmount(row, row.markPx)) },
      { id: "upl", title: "未实现盈亏", colClass: "pos-pnl-col", cell: (row) => signedCell(row.upl, formatUSDTAmount(row.upl)) },
      { id: "return_rate", title: "收益率", colClass: "pos-rate-col", cell: (row) => signedCell(positionReturnRatio(row), positionReturnPercent(row)) },
      { id: "entry_time", title: "下单时间", colClass: "pos-entry-time-col", cell: (row) => positionEntryTimeCell(row) },
      { id: "holding_time", title: "持仓时间", colClass: "pos-holding-time-col", cell: (row) => positionHoldingTimeCell(row) },
      { id: "actions", title: "操作", colClass: "pos-actions-col", cell: (row) => positionActionCell(row) }
    ];
    const pendingOrderTableColumnDefs = [
      { id: "exchange", title: "交易所", colClass: "pending-exchange-col", cell: (row) => textTableCell(exchangeLabel(normalizeExchange(row._exchange || "okx"))) },
      { id: "time", title: "时间", colClass: "pending-time-col", cell: (row) => timeTableCell(shanghaiTimeFromOKX(row.cTime || row.uTime)) },
      { id: "symbol", title: "币对", colClass: "pending-symbol-col", cell: (row) => textTableCell(displayInstID(row.instId)) },
      { id: "side", title: "方向", colClass: "pending-side-col", cell: (row) => textTableCell(pendingOrderDirectionText(row)) },
      { id: "position_side", title: "持仓方向", colClass: "pending-pos-side-col", cell: (row) => textTableCell(positionSideText(row.posSide, "")) },
      { id: "type", title: "类型", colClass: "pending-type-col", cell: (row) => textTableCell(pendingOrderTypeText(row)) },
      { id: "price", title: "委托价格", colClass: "pending-price-col", cell: (row) => pendingOrderPriceCell(row) },
      { id: "mid_price", title: "中间价", colClass: "pending-mid-col", cell: (row) => pendingOrderMidPriceCell(row) },
      { id: "size", title: "委托量", colClass: "pending-size-col", cell: (row) => textTableCell(formatQuantityAmount(row, row.sz)) },
      { id: "margin", title: "保证金", colClass: "pending-margin-col", cell: (row) => textTableCell(formatFixed2(row.margin)) },
      { id: "filled", title: "已成交", colClass: "pending-filled-col", cell: (row) => textTableCell(formatQuantityAmount(row, row.accFillSz)) },
      { id: "pending_age", title: "挂单计时", colClass: "pending-age-col", cell: (row) => pendingOrderAgeCell(row) },
      { id: "state", title: "状态", colClass: "pending-state-col", cell: (row) => textTableCell(pendingOrderStateText(row.state)) },
      { id: "actions", title: "操作", colClass: "pending-actions-col", cell: (row) => pendingOrderActionCell(row) }
    ];
    const symbolTableColumnDefs = [
      { id: "env", title: "交易所 / 环境", colClass: "symbol-env-col", sortType: "text", cell: (row) => tableCell(pill(symbolExchangeEnvText(row), row.env === "live" ? "ok" : "warn")), sortValue: (row) => symbolExchangeEnvText(row) },
      { id: "symbol", title: "币对", colClass: "symbol-symbol-col", sortType: "text", cell: (row) => symbolTemplateButtonCell(row), sortValue: (row) => symbolInstID(row) },
      { id: "configured", title: "本地配置", colClass: "symbol-configured-col", sortType: "text", cell: (row) => symbolConfiguredCell(row), sortValue: (row) => symbolConfigured(row) ? "1" : "0" },
      { id: "state", title: "状态", colClass: "symbol-state-col", sortType: "text", cell: (row) => textTableCell(asText(symbolState(row))), sortValue: (row) => symbolState(row) },
      { id: "base_quote", title: "基础 / 计价", colClass: "symbol-base-quote-col", sortType: "text", cell: (row) => textTableCell(symbolBaseQuoteText(row)), sortValue: (row) => symbolBaseQuoteText(row) },
      { id: "settle", title: "结算币", colClass: "symbol-settle-col", sortType: "text", cell: (row) => textTableCell(asText(symbolSettle(row))), sortValue: (row) => symbolSettle(row) },
      { id: "ct_val", title: "合约面值", colClass: "symbol-ct-val-col", sortType: "number", cell: (row) => textTableCell(valueWithUnit(symbolCtVal(row), symbolCtValUnit(row))), sortValue: (row) => symbolCtVal(row) },
      { id: "min_size", title: "最小下单", colClass: "symbol-min-size-col", sortType: "number", cell: (row) => textTableCell(asText(symbolMinSize(row))), sortValue: (row) => symbolMinSize(row) },
      { id: "lot_size", title: "数量步长", colClass: "symbol-lot-size-col", sortType: "number", cell: (row) => textTableCell(asText(symbolLotSize(row))), sortValue: (row) => symbolLotSize(row) },
      { id: "leverage", title: "杠杆", colClass: "symbol-leverage-col", sortType: "number", cell: (row) => textTableCell(asText(symbolLeverage(row))), sortValue: (row) => symbolLeverage(row) },
      { id: "turnover", title: "今日累计成交金额", colClass: "symbol-turnover-col", sortType: "number", defaultSort: "desc", cell: (row) => textTableCell(formatSymbolTurnover(symbolTurnover(row))), sortValue: (row) => symbolTurnover(row) }
    ];

    const analysisRecordColumnDefs = [
      { id: "time", title: "平仓时间（北京时间）", render: (row) => analysisTimeText(row.fill_time) },
      { id: "symbol", title: "币对", render: (row) => row.inst_id || "-" },
      { id: "side", title: "开仓方向", render: (row) => row.entry_side || "-" },
      { id: "entry", title: "开仓价格", render: (row) => analysisAmountText(row.entry_px) },
      { id: "exit", title: "平仓价格", render: (row) => analysisAmountText(row.fill_px) },
      { id: "quantity", title: "成交数量", render: (row) => analysisAmountText(row.fill_sz) },
      { id: "margin", title: "保证金（USDT）", render: (row) => analysisAmountText(row.margin) },
      { id: "position_amount", title: "持仓金额（USDT）", render: (row) => analysisAmountText(row.position_amount) },
      { id: "pnl", title: "已实现盈亏", render: (row) => analysisAmountText(row.fill_pnl) },
      { id: "pnl_ratio", title: "盈亏比", render: (row) => analysisRecordPnLRatioText(row) },
      { id: "fee", title: "手续费", render: (row) => (row.fee || "-") + (row.fee_ccy ? " " + row.fee_ccy : "") }
    ];

    function tableColumnDefs(tableID) {
      if (tableID === "analysis_records") return analysisRecordColumnDefs;
      if (tableID === "pending_orders") return pendingOrderTableColumnDefs;
      if (tableID === "symbols") return symbolTableColumnDefs;
      return positionTableColumnDefs;
    }

    function tableColumnPartIDs(tableID) {
      if (tableID === "pending_orders") return { cols: "pending-order-cols", head: "pending-order-head" };
      if (tableID === "symbols") return { cols: "symbol-cols", head: "symbol-head" };
      return { cols: "position-cols", head: "position-head" };
    }

    function normalizeTableColumnOrder(tableID, order) {
      const defs = tableColumnDefs(tableID);
      const known = {};
      const seen = {};
      const out = [];
      const hadPendingAge = Array.isArray(order) && order.some((raw) => String(raw || "").trim() === "pending_age");
      defs.forEach((def) => { known[def.id] = true; });
      (Array.isArray(order) ? order : []).forEach((raw) => {
        const id = String(raw || "").trim();
        if (!known[id] || seen[id]) return;
        out.push(id);
        seen[id] = true;
      });
      defs.forEach((def) => {
        if (!seen[def.id]) out.push(def.id);
      });
      if (tableID === "pending_orders" && !hadPendingAge) {
        moveColumnBefore(out, "pending_age", "state");
      }
      if (tableID === "positions") {
        moveColumnAfter(out, "strategy", "side");
      }
      return out;
    }

    function moveColumnBefore(order, columnID, beforeID) {
      const from = order.indexOf(columnID);
      const to = order.indexOf(beforeID);
      if (from < 0 || to < 0 || from === to - 1) return order;
      order.splice(from, 1);
      const nextTo = order.indexOf(beforeID);
      if (nextTo >= 0) order.splice(nextTo, 0, columnID);
      return order;
    }

    function moveColumnAfter(order, columnID, afterID) {
      const from = order.indexOf(columnID);
      const after = order.indexOf(afterID);
      if (from < 0 || after < 0 || from === after + 1) return order;
      order.splice(from, 1);
      const nextAfter = order.indexOf(afterID);
      if (nextAfter >= 0) order.splice(nextAfter + 1, 0, columnID);
      return order;
    }

    function currentTableColumnOrder(tableID) {
      const ui = state.config && state.config.ui ? state.config.ui : {};
      const columns = ui.table_columns || {};
      return normalizeTableColumnOrder(tableID, columns[tableID]);
    }

    function setCurrentTableColumnOrder(tableID, order) {
      if (!state.config) state.config = {};
      if (!state.config.ui) state.config.ui = {};
      if (!state.config.ui.table_columns) state.config.ui.table_columns = {};
      state.config.ui.table_columns[tableID] = normalizeTableColumnOrder(tableID, order);
    }

    function currentTableColumnDefs(tableID) {
      const byID = {};
      tableColumnDefs(tableID).forEach((def) => { byID[def.id] = def; });
      return currentTableColumnOrder(tableID).map((id) => byID[id]).filter(Boolean);
    }

    function tableColumnCount(tableID) {
      return currentTableColumnDefs(tableID).length;
    }

    function renderTableStructure(tableID) {
      const parts = tableColumnPartIDs(tableID);
      const cols = $(parts.cols);
      const head = $(parts.head);
      const columnDefs = currentTableColumnDefs(tableID);
      if (cols) {
        cols.innerHTML = columnDefs.map((col) => '<col class="' + escapeHTML(col.colClass) + '">').join("");
      }
      if (head) {
        head.innerHTML = "<tr>" + columnDefs.map((col) =>
          tableColumnHeaderHTML(tableID, col)
        ).join("") + "</tr>";
      }
    }

    function tableColumnHeaderHTML(tableID, col) {
      const attrs = [
        'draggable="true"',
        'data-table-columns="' + escapeHTML(tableID) + '"',
        'data-column-id="' + escapeHTML(col.id) + '"'
      ];
      let title = "拖动调整栏目顺序";
      let label = col.title;
      if (tableID === "symbols" && col.sortType) {
        attrs.push('data-symbol-sort="' + escapeHTML(col.id) + '"');
        title = "点击排序，拖动调整栏目顺序";
        const sort = state.symbolSort || {};
        if (sort.column === col.id) {
          label += sort.direction === "desc" ? " ▼" : " ▲";
          attrs.push('aria-sort="' + (sort.direction === "desc" ? "descending" : "ascending") + '"');
        }
      }
      attrs.push('title="' + escapeHTML(title) + '"');
      return "<th " + attrs.join(" ") + ">" + escapeHTML(label) + "</th>";
    }

    function currentTableColumnsPatch() {
      return {
        positions: currentTableColumnOrder("positions"),
        pending_orders: currentTableColumnOrder("pending_orders"),
        symbols: currentTableColumnOrder("symbols"),
        analysis_records: currentTableColumnOrder("analysis_records")
      };
    }

    function renderTableByID(tableID) {
      if (tableID === "analysis_records") { renderAnalysisTradeHistory(state.analysisError); return; }
      if (tableID === "pending_orders") {
        renderPendingOrders();
        return;
      }
      if (tableID === "symbols") {
        renderSymbols();
        return;
      }
      renderPositions();
    }

    async function saveTableColumnOrder(tableID, previousOrder) {
      try {
        if (tableID === "analysis_records") {
          const result = await api("/tvbot/analysis/record-columns", { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ columns: currentTableColumnOrder(tableID) }) });
          setCurrentTableColumnOrder(tableID, result.columns);
          toast("栏目顺序已保存");
          return;
        }
        const patch = { ui: { table_columns: currentTableColumnsPatch() } };
        state.config = await api("/tvbot/config", { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(patch) });
        toast("栏目顺序已保存");
      } catch (err) {
        setCurrentTableColumnOrder(tableID, previousOrder);
        renderTableByID(tableID);
        toast(err.message);
      }
    }

    function clearTableColumnDropTargets() {
      document.querySelectorAll(".symbol-table th.is-drop-target, .symbol-table th.is-dragging").forEach((node) => {
        node.classList.remove("is-drop-target");
        node.classList.remove("is-dragging");
      });
    }

    function handleTableColumnDragStart(event) {
      const th = event.target.closest("th[data-table-columns][data-column-id]");
      if (!th) return;
      tableColumnDrag = { tableID: th.dataset.tableColumns, columnID: th.dataset.columnId };
      th.classList.add("is-dragging");
      if (event.dataTransfer) {
        event.dataTransfer.effectAllowed = "move";
        event.dataTransfer.setData("text/plain", tableColumnDrag.columnID);
      }
    }

    function handleTableColumnDragOver(event) {
      const th = event.target.closest("th[data-table-columns][data-column-id]");
      if (!th || !tableColumnDrag || th.dataset.tableColumns !== tableColumnDrag.tableID) return;
      event.preventDefault();
      th.classList.add("is-drop-target");
      if (event.dataTransfer) event.dataTransfer.dropEffect = "move";
    }

    function handleTableColumnDragLeave(event) {
      const th = event.target.closest("th[data-table-columns][data-column-id]");
      if (th) th.classList.remove("is-drop-target");
    }

    function handleTableColumnDragEnd() {
      tableColumnDrag = null;
      clearTableColumnDropTargets();
    }

    function handleTableColumnDrop(event) {
      const th = event.target.closest("th[data-table-columns][data-column-id]");
      if (!th || !tableColumnDrag || th.dataset.tableColumns !== tableColumnDrag.tableID) return;
      event.preventDefault();
      const tableID = tableColumnDrag.tableID;
      const fromID = tableColumnDrag.columnID;
      const toID = th.dataset.columnId;
      const previousOrder = currentTableColumnOrder(tableID);
      const fromIndex = previousOrder.indexOf(fromID);
      const toIndex = previousOrder.indexOf(toID);
      tableColumnDrag = null;
      clearTableColumnDropTargets();
      if (tableID === "symbols") {
        tableColumnDropSuppressClick = true;
        window.setTimeout(() => { tableColumnDropSuppressClick = false; }, 0);
      }
      if (fromIndex < 0 || toIndex < 0 || fromIndex === toIndex) return;
      const nextOrder = previousOrder.slice();
      const moved = nextOrder.splice(fromIndex, 1)[0];
      nextOrder.splice(toIndex, 0, moved);
      setCurrentTableColumnOrder(tableID, nextOrder);
      renderTableByID(tableID);
      saveTableColumnOrder(tableID, previousOrder).catch((err) => toast(err.message));
    }

    function initTableColumnDrag() {
      ["position-head", "pending-order-head", "symbol-head", "analysis-trade-head"].forEach((id) => {
        const head = $(id);
        if (!head) return;
        head.addEventListener("dragstart", handleTableColumnDragStart);
        head.addEventListener("dragover", handleTableColumnDragOver);
        head.addEventListener("dragleave", handleTableColumnDragLeave);
        head.addEventListener("dragend", handleTableColumnDragEnd);
        head.addEventListener("drop", handleTableColumnDrop);
      });
    }

    async function api(path, options) {
      const requestOptions = Object.assign({ credentials: "same-origin" }, options || {});
      const timeoutMs = Math.max(0, Number(requestOptions.timeoutMs || 0));
      delete requestOptions.timeoutMs;
      let timeoutID = null;
      let timeoutController = null;
      let abortFromCaller = null;
      const callerSignal = requestOptions.signal;
      if (typeof AbortController !== "undefined" && (timeoutMs > 0 || callerSignal)) {
        timeoutController = new AbortController();
        requestOptions.signal = timeoutController.signal;
        if (callerSignal) {
          abortFromCaller = () => timeoutController.abort(callerSignal.reason);
          if (callerSignal.aborted) abortFromCaller();
          else callerSignal.addEventListener("abort", abortFromCaller, { once: true });
        }
        if (timeoutMs > 0) timeoutID = window.setTimeout(() => timeoutController.abort(), timeoutMs);
      }
      try {
        const res = await fetch(path, requestOptions);
        if (res.status === 401) {
          const appBase = (document.querySelector('meta[name="app-base"]') || {}).content || "/";
          const loginURL = new URL(appBase, window.location.origin);
          loginURL.searchParams.set("next", window.location.pathname + window.location.search);
          window.location.assign(loginURL.href);
          throw new Error("登录已过期");
        }
        const text = await res.text();
        let data = null;
        try { data = text ? JSON.parse(text) : null; } catch (_) { data = text; }
        if (!res.ok) {
          const msg = data && data.message ? data.message : res.status + " " + res.statusText;
          const error = new Error(localizeErrorMessage(msg));
          error.code = data && (data.error || data.code) ? String(data.error || data.code) : "";
          error.status = res.status;
          throw error;
        }
        return data;
      } catch (err) {
        if (timeoutController && timeoutController.signal.aborted && !(callerSignal && callerSignal.aborted)) {
          throw new Error("请求超过 " + Math.round(timeoutMs / 1000) + " 秒，已停止等待");
        }
        throw err;
      } finally {
        if (timeoutID !== null) window.clearTimeout(timeoutID);
        if (callerSignal && abortFromCaller) callerSignal.removeEventListener("abort", abortFromCaller);
      }
    }

    function localizeErrorMessage(message) {
      const raw = String(message || "");
      if (raw === "close size is below minimum step") {
        return "平仓数量低于最小步长，请提高平仓比例或选择全部平仓";
      }
      const minimum = raw.match(/^close size (.+) is below minimum size (.+)$/);
      if (minimum) {
        return "平仓数量 " + minimum[1] + " 低于最小数量 " + minimum[2];
      }
      return raw;
    }

    function toast(message) {
      const node = $("toast");
      node.textContent = message;
      node.classList.add("show");
      window.setTimeout(() => node.classList.remove("show"), 2600);
    }

    function asText(v) {
      if (v === null || v === undefined || v === "") return "-";
      return String(v);
    }

    function normalizeExchange(value) {
      const raw = String(value || "").trim().toLowerCase();
      if (raw === "binance" || raw === "binance_usdm" || raw === "binance-usdm" || raw === "usdm") return "binance";
      if (raw === "gate" || raw === "gateio" || raw === "gate_io" || raw === "gate.io" || raw === "gate futures") return "gate";
      return "okx";
    }

    function exchangeLabel(value) {
      const exchange = normalizeExchange(value);
      if (exchange === "binance") return "Binance";
      if (exchange === "gate") return "Gate.io";
      return "OKX";
    }

    function selectableExchange(value) {
      const exchange = normalizeExchange(value);
      return positionExchanges.includes(exchange) ? exchange : "binance";
    }

    function storedSelectedExchange() {
      try {
        return selectableExchange(window.localStorage.getItem(globalExchangeStorageKey));
      } catch (_) {
        return "binance";
      }
    }

    function activeExchange() {
      return selectableExchange(state.selectedExchange);
    }

    function initialExchangeSelection() {
      const requested = new URLSearchParams(window.location.search).get("exchange");
      return requested ? selectableExchange(requested) : storedSelectedExchange();
    }

    function requestedPositionEnvironment() {
      const requested = String(new URLSearchParams(window.location.search).get("env") || "").trim().toLowerCase();
      return requested === "live" || requested === "demo" ? requested : "";
    }

    function positionEnvironment() {
      const requested = requestedPositionEnvironment();
      if (requested) return requested;
      const configured = state.config && state.config.trading ? String(state.config.trading.env || "").trim().toLowerCase() : "";
      return configured === "live" ? "live" : "demo";
    }

    function normalizeTradeEnvironment(value) {
      return String(value || "").trim().toLowerCase() === "live" ? "live" : "demo";
    }

    function tradeEnvironmentLabel(value) {
      const env = String(value || "").trim().toLowerCase();
      if (env === "demo") return "模拟盘";
      if (env === "live") return "实盘";
      return asText(value) || "-";
    }

    function marginModeLabel(value) {
      const mode = String(value || "").trim().toLowerCase();
      if (mode === "isolated") return "逐仓";
      if (mode === "cross") return "全仓";
      return asText(value) || "-";
    }

    function positionModeLabel(value) {
      const mode = String(value || "").trim().toLowerCase();
      if (mode === "net") return "单向持仓";
      if (mode === "long_short") return "双向持仓";
      return asText(value) || "-";
    }

    function configuredAPIKeyTarget() {
      const trading = state.config && state.config.trading ? state.config.trading : {};
      const configuredExchange = String(trading.target_exchange || "").trim();
      const configuredEnvironment = String(trading.target_trade_env || trading.env || "").trim();
      return {
        exchange: configuredExchange ? selectableExchange(configuredExchange) : activeExchange(),
        env: normalizeTradeEnvironment(configuredEnvironment)
      };
    }

    function addRequestedPositionEnvironment(body) {
      const env = requestedPositionEnvironment();
      if (env) body.env = env;
      return body;
    }

    function sectionActive(tabID) {
      const section = $(tabID);
      return !!(section && section.classList.contains("active"));
    }

    function primaryExchangeForUI() {
      const trading = state.config && state.config.trading ? state.config.trading : {};
      const rawTarget = String(trading.target_exchange || "").trim();
      if (rawTarget) {
        const explicit = normalizeExchange(rawTarget);
        if (positionExchanges.includes(explicit)) return explicit;
        return "";
      }
      const configured = positionExchanges.filter((exchange) => {
        return ["demo", "live"].some((env) => {
          if (!apiKeyStatusLoaded(exchange, env)) return false;
          const status = apiKeyStatusForEnv(exchange, env);
          return !!(status && status.configured);
        });
      });
      return configured.length === 1 ? configured[0] : "";
    }

    function renderGlobalExchangeSwitch() {
      const selected = ensureSelectedExchangeAvailable();
      const allowUnconfigured = allExchangesUnconfiguredForCurrentEnvironment();
      const primary = primaryExchangeForUI();
      document.querySelectorAll("[data-global-exchange]").forEach((button) => {
        const exchange = normalizeExchange(button.dataset.globalExchange);
        const configured = exchangeConfiguredForCurrentEnvironment(exchange);
        const nonPrimary = !!primary && exchange !== primary;
        const disabled = state.exchangeAvailabilityReady && !configured && !allowUnconfigured;
        const disabledByPrimary = nonPrimary;
        button.hidden = nonPrimary;
        button.disabled = disabled || disabledByPrimary;
        button.setAttribute("aria-disabled", disabled ? "true" : "false");
        if (disabledByPrimary) button.setAttribute("aria-disabled", "true");
        if (nonPrimary) {
          button.title = exchangeLabel(exchange) + " 非交易交易所，已停用";
        } else if (disabled) {
          button.title = exchangeLabel(exchange) + " 未配置当前交易环境 API";
        } else {
          button.removeAttribute("title");
        }
        button.setAttribute("aria-selected", exchange === selected ? "true" : "false");
      });
      const symbolExchange = $("symbol-exchange");
      const symbolExchangeBefore = symbolExchange ? normalizeExchange(symbolExchange.value) : "";
      syncSymbolExchangeSelector(selected);
      if (symbolExchange && symbolExchangeBefore !== normalizeExchange(symbolExchange.value)) renderSymbols();
      document.querySelectorAll("[data-exchange-view]").forEach((panel) => {
        const exchange = normalizeExchange(panel.dataset.exchangeView);
        panel.hidden = primary ? exchange !== primary : exchange !== selected;
      });
      placeAnalysisBalanceWindowToolbar(selected);
      renderPositionAPIs();
    }

    function exchangeConfiguredForCurrentEnvironment(exchange) {
      if (!state.exchangeAvailabilityReady || !state.config) return true;
      const status = apiKeyStatusForEnv(exchange, positionEnvironment());
      if (!apiKeyStatusLoaded(exchange, positionEnvironment())) return true;
      return !!(status && status.configured);
    }

    function allExchangesUnconfiguredForCurrentEnvironment() {
      if (!state.exchangeAvailabilityReady || !state.config) return false;
      const env = positionEnvironment();
      const loaded = positionExchanges.filter((exchange) => apiKeyStatusLoaded(exchange, env));
      return loaded.length > 0 && !loaded.some((exchange) => exchangeConfiguredForCurrentEnvironment(exchange));
    }

    function configuredExchangesForCurrentEnvironment() {
      const env = positionEnvironment();
      const primary = primaryExchangeForUI();
      if (!primary || !apiKeyStatusLoaded(primary, env) || !exchangeConfiguredForCurrentEnvironment(primary)) return [];
      return [primary];
    }

    function exchangeSelectionAllowed(exchange) {
      if (!state.exchangeAvailabilityReady) return true;
      const primary = primaryExchangeForUI();
      return !!primary && normalizeExchange(exchange) === primary && exchangeConfiguredForCurrentEnvironment(primary);
    }

    function syncSymbolExchangeSelector(selected) {
      const select = $("symbol-exchange");
      if (!select) return;
      Array.from(select.options).forEach((option) => {
        const exchange = normalizeExchange(option.value);
        const allowed = exchangeSelectionAllowed(exchange);
        option.disabled = !allowed;
        if (!allowed) {
          const primary = primaryExchangeForUI();
          option.title = primary && exchange !== primary
            ? exchangeLabel(exchange) + " 非交易交易所，已停用"
            : exchangeLabel(exchange) + " 未配置当前交易环境 API";
        } else {
          option.removeAttribute("title");
        }
      });
      if (!exchangeSelectionAllowed(normalizeExchange(select.value))) select.value = selected;
    }

    function ensureSelectedExchangeAvailable() {
      const selected = activeExchange();
      const primary = primaryExchangeForUI();
      if (primary && selected !== primary) {
        state.selectedExchange = primary;
        try {
          window.localStorage.setItem(globalExchangeStorageKey, primary);
        } catch (_) {}
        return primary;
      }
      const env = positionEnvironment();
      if (!state.exchangeAvailabilityReady || !apiKeyStatusLoaded(selected, env) || exchangeConfiguredForCurrentEnvironment(selected)) return selected;
      const fallback = ["binance", "gate"].find((exchange) => apiKeyStatusLoaded(exchange, env) && exchangeConfiguredForCurrentEnvironment(exchange));
      if (!fallback) return selected;
      state.selectedExchange = fallback;
      try {
        window.localStorage.setItem(globalExchangeStorageKey, fallback);
      } catch (_) {}
      return fallback;
    }

    function setSelectedExchange(exchange) {
      const selected = normalizeExchange(exchange);
      if (!exchangeSelectionAllowed(selected)) {
        renderGlobalExchangeSwitch();
        return;
      }
      if (selected === activeExchange()) {
        if ($("symbol-exchange")) {
          $("symbol-exchange").value = selected;
          renderSymbols();
        }
        renderGlobalExchangeSwitch();
        return;
      }
      state.selectedExchange = selected;
      positionLoadSequence++;
      if (positionRemoteLoadController) positionRemoteLoadController.abort();
      positionRemoteLoadController = null;
      positionRemoteLoadPromise = null;
      positionRemoteLoadForce = false;
      positionSnapshotRevalidationStarted = false;
      state.analysisTradePage = 1;
      state.analysis = null;
      state.analysisFills = [];
      analysisTradeLoadSequence++;
      state.orders = [];
      state.ordersTotal = 0;
      state.ordersPage = 1;
      state.ordersCoinpair = "";
      if ($("order-coinpair-filter")) $("order-coinpair-filter").value = "";
      state.analysisPositions = null;
      state.analysisPositionsError = "";
      state.positions = null;
      state.positionSyncFailureCount = 0;
      state.positionSyncStableStatus = "syncing";
      setPositionSyncStatus("syncing");
      state.pendingOrders = null;
      state.pendingOrderGroup = "normal";
      try {
        window.localStorage.setItem(globalExchangeStorageKey, selected);
      } catch (_) {}
      if ($("symbol-exchange")) {
        $("symbol-exchange").value = selected;
        renderSymbols();
      }
      renderGlobalExchangeSwitch();
      renderDashboard();
      renderAnalysis();
      renderOrders();
      updateMetrics();
      loadOrderCoinpairOptions().catch((err) => toast(err.message));
      loadOrders(true).catch((err) => toast(err.message));
      loadAPIKeys(selected, positionEnvironment()).catch((err) => toast(err.message));
      if (sectionActive("dashboard")) {
        Promise.all([loadBalanceOverview(true), loadDashboardOrderAnalysis(true)]).then(() => renderDashboard()).catch((err) => toast(err.message));
      }
      if (sectionActive("analysis") || sectionActive("stopLossAnalysis")) {
        loadAnalysis(false).catch((err) => toast(err.message));
      }
      if (sectionActive("positions")) {
        loadPositionView(false).catch((err) => toast(err.message));
      } else {
        renderPositions();
        renderPendingOrders();
      }
    }

    async function setPositionEnvironment(value) {
      const env = normalizeTradeEnvironment(value);
      const current = positionEnvironment();
      if (env === current && state.apiKeyEnv === env) {
        renderPositionAPIs();
        return;
      }
      const url = new URL(window.location.href);
      if (env === "demo") url.searchParams.delete("env");
      else url.searchParams.set("env", env);
      url.search = url.searchParams.toString();
      window.location.href = url.toString();
    }

    function formatNumber(v) {
      const n = Number(v);
      if (!Number.isFinite(n)) return "-";
      return n.toLocaleString("zh-CN", { minimumFractionDigits: 2, maximumFractionDigits: 6 });
    }

    function formatFixed2(v) {
      if (v === null || v === undefined || String(v).trim() === "") return "-";
      const n = Number(v);
      if (!Number.isFinite(n)) return "-";
      return n.toLocaleString("zh-CN", { minimumFractionDigits: 2, maximumFractionDigits: 2 });
    }

    function formatUSDTAmount(v) {
      return formatFixed2(v);
    }

    function formatUSDTLabel(v) {
      const formatted = formatUSDTAmount(v);
      return formatted === "-" ? "-" : formatted + " USDT";
    }

    function formatUSD(v) {
      const formatted = formatUSDTAmount(v);
      return formatted === "-" ? "-" : formatted + " USD";
    }

    function formatSymbolTurnover(v) {
      return formatUSDTLabel(v);
    }

    function formatAssetAmount(v) {
      const n = Number(v);
      if (!Number.isFinite(n)) return "-";
      return n.toLocaleString("zh-CN", { minimumFractionDigits: 0, maximumFractionDigits: 8 });
    }

    function displayInstID(v) {
      const raw = asText(v);
      if (raw === "-") return raw;
      const upper = raw.toUpperCase();
      const okxMatch = upper.match(/^([A-Z0-9]+)-USDT-SWAP$/);
      if (okxMatch) return okxMatch[1];
      const binanceMatch = upper.match(/^([A-Z0-9]+)USDT$/);
      if (binanceMatch) return binanceMatch[1];
      const gateMatch = upper.match(/^([A-Z0-9]+)[_-]USDT(?:[_-]SWAP)?$/);
      if (gateMatch) return gateMatch[1];
      return raw;
    }

    function normalizedPrecision(value) {
      const precision = Number(value);
      if (!Number.isFinite(precision) || precision < 0) return null;
      return Math.min(20, Math.floor(precision));
    }

    function formatFixedPrecision(v, precision, fallback) {
      if (v === null || v === undefined || String(v).trim() === "") return "-";
      const n = Number(v);
      if (!Number.isFinite(n)) return "-";
      const digits = normalizedPrecision(precision);
      if (digits === null) return fallback(v);
      return n.toLocaleString("zh-CN", { minimumFractionDigits: digits, maximumFractionDigits: digits });
    }

    function formatPriceAmount(row, value) {
      return formatFixedPrecision(value, row ? row.price_precision : null, formatNumber);
    }

    function rawDecimalPrecision(value) {
      const raw = String(value === null || value === undefined ? "" : value).trim();
      if (!raw) return null;
      const match = raw.match(/^[+-]?\d+\.(\d+)$/);
      if (match) return normalizedPrecision(match[1].length);
      return /^[+-]?\d+$/.test(raw) ? 0 : null;
    }

    function formatAveragePriceAmount(row, value) {
      const markPrecision = normalizedPrecision(row && row.price_precision);
      if (markPrecision !== null) return formatFixedPrecision(value, markPrecision, formatNumber);
      const rawMarkPrecision = rawDecimalPrecision(row && row.markPx);
      if (rawMarkPrecision !== null) return formatFixedPrecision(value, rawMarkPrecision, formatNumber);
      return formatFixedPrecision(value, row ? row.price_precision : null, formatNumber);
    }

    function formatQuantityAmount(row, value) {
      return formatFixedPrecision(value, row ? row.quantity_precision : null, formatAssetAmount);
    }

    function symbolPrecisionKey(exchange, instID) {
      const normalized = normalizeExchange(exchange);
      const key = normalizePrecisionInstID(normalized, instID);
      return key ? normalized + "|" + key : "";
    }

    function normalizePrecisionInstID(exchange, value) {
      let raw = String(value || "").trim().toUpperCase();
      if (!raw) return "";
      const colon = raw.lastIndexOf(":");
      if (colon >= 0) raw = raw.slice(colon + 1);
      raw = raw.replace(/\.P$/, "").replace(/\.PERP$/, "").replace(/PERP$/, "");
      raw = raw.replace(/\s+/g, "");
      if (normalizeExchange(exchange) === "binance") {
        raw = raw.replace(/[-_/]/g, "");
        if (raw && !raw.endsWith("USDT")) raw += "USDT";
        return raw;
      }
      raw = raw.replace(/_/g, "-").replace(/\//g, "-");
      if (raw.endsWith("-SWAP")) return raw;
      if (raw.includes("-")) {
        const parts = raw.split("-").filter(Boolean);
        if (parts.length >= 2) return parts[0] + "-" + parts[1] + "-SWAP";
      }
      if (raw.endsWith("USDT") && raw.length > 4) return raw.slice(0, -4) + "-USDT-SWAP";
      return raw + "-USDT-SWAP";
    }

    function rememberSymbolPrecision(exchange, row) {
      const key = symbolPrecisionKey(exchange, row && row.instId);
      if (!key) return;
      const pricePrecision = normalizedPrecision(row && row.price_precision);
      const quantityPrecision = normalizedPrecision(row && row.quantity_precision);
      if (pricePrecision === null && quantityPrecision === null) return;
      const current = state.symbolPrecisions[key] || {};
      state.symbolPrecisions[key] = Object.assign({}, current, {
        price_precision: pricePrecision === null ? current.price_precision : pricePrecision,
        quantity_precision: quantityPrecision === null ? current.quantity_precision : quantityPrecision
      });
    }

    function symbolPrecision(exchange, instID) {
      return state.symbolPrecisions[symbolPrecisionKey(exchange, instID)] || null;
    }

    function formatCachedSymbolPrice(exchange, instID, value) {
      const precision = symbolPrecision(exchange, instID);
      return formatFixedPrecision(value, precision ? precision.price_precision : null, formatNumber);
    }

    function formatCachedSymbolQuantity(exchange, instID, value) {
      const precision = symbolPrecision(exchange, instID);
      return formatFixedPrecision(value, precision ? precision.quantity_precision : null, formatAssetAmount);
    }

    function formatUSDTBalance(v) {
      return formatUSDTAmount(v);
    }

    function formatPct(v) {
      const n = Number(v);
      if (!Number.isFinite(n)) return "-";
      return (n * 100).toLocaleString("zh-CN", { minimumFractionDigits: 2, maximumFractionDigits: 2 }) + "%";
    }

    function formatFactor(row) {
      if (row && row.profit_factor_text) return row.profit_factor_text;
      return formatNumber(row ? row.profit_factor : null);
    }

    function riskText(v) {
      if (v === "tp_sl") return "固定止盈止损";
      if (v === "trailing") return "移动止损";
      if (v === "none") return "不设置";
      return asText(v);
    }

    function orderTypeText(v) {
      if (v === "limit") return "限价单";
      if (v === "market") return "市价单";
      if (v === "layered") return "多层订单";
      return asText(v);
    }

    function shanghaiTime(v) {
      if (!v) return "-";
      const date = new Date(v);
      if (Number.isNaN(date.getTime())) return asText(v);
      const parts = new Intl.DateTimeFormat("zh-CN", {
        timeZone: "Asia/Shanghai",
        year: "numeric",
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        second: "2-digit",
        hour12: false
      }).formatToParts(date).reduce((acc, part) => {
        if (part.type !== "literal") acc[part.type] = part.value;
        return acc;
      }, {});
      return parts.year + "-" + parts.month + "-" + parts.day + " " + parts.hour + ":" + parts.minute + ":" + parts.second;
    }

    function analysisTimeText(v) {
      return zeroTime(v) ? "-" : shanghaiTime(v);
    }

    function shanghaiTimeFromOKX(v) {
      if (!v) return "-";
      const raw = String(v).trim();
      const epoch = Number(raw);
      if (Number.isFinite(epoch) && epoch > 0) {
        const ms = Math.abs(epoch) < 1e12 ? epoch * 1000 : epoch;
        const date = new Date(ms);
        if (!Number.isNaN(date.getTime())) return shanghaiTime(date.toISOString());
      }
      return shanghaiTime(raw);
    }

    function formatHoldingSeconds(value) {
      const seconds = Number(value);
      if (!Number.isFinite(seconds) || seconds < 0) return "-";
      if (seconds < 60) return "<1分钟";
      const totalMinutes = Math.floor(seconds / 60);
      const days = Math.floor(totalMinutes / 1440);
      const hours = Math.floor((totalMinutes % 1440) / 60);
      const minutes = totalMinutes % 60;
      if (days > 0) return days + "天" + hours + "小时" + minutes + "分";
      if (hours > 0) return hours + "小时" + minutes + "分";
      return minutes + "分";
    }

    function exchangeTimestampMs(value) {
      if (!value) return null;
      const raw = String(value).trim();
      if (!raw) return null;
      if (/^\d+$/.test(raw)) {
        const ms = Number(raw);
        return Number.isFinite(ms) && ms > 0 ? ms : null;
      }
      const parsed = Date.parse(raw);
      return Number.isFinite(parsed) ? parsed : null;
    }

    function formatPendingOrderAgeSeconds(value) {
      const seconds = Number(value);
      if (!Number.isFinite(seconds) || seconds < 0) return "-";
      const wholeSeconds = Math.floor(seconds);
      const days = Math.floor(wholeSeconds / 86400);
      const hours = Math.floor((wholeSeconds % 86400) / 3600);
      const minutes = Math.floor((wholeSeconds % 3600) / 60);
      const secs = wholeSeconds % 60;
      const hh = String(hours).padStart(2, "0");
      const mm = String(minutes).padStart(2, "0");
      const ss = String(secs).padStart(2, "0");
      return days > 0 ? (days + "天 " + hh + ":" + mm + ":" + ss) : (hh + ":" + mm + ":" + ss);
    }

    function pendingOrderAgeCell(row) {
      const ms = exchangeTimestampMs(row && (row.cTime || row.uTime));
      if (ms === null) return textTableCell("-");
      const ageSeconds = Math.max(0, Math.floor((Date.now() - ms) / 1000));
      return textTableCell(formatPendingOrderAgeSeconds(ageSeconds));
    }

    function entryTimeSourceText(value) {
      const source = String(value || "").toLowerCase();
      if (source === "okx_fills_history") return "OKX 成交明细";
      if (source === "binance_user_trades") return "Binance 成交明细";
      if (source === "gate_my_trades") return "Gate 成交明细";
      if (source === "exchange_position_time") return "交易所持仓时间";
      return asText(value);
    }

    function balanceAmount(v) {
      return formatUSDTLabel(v);
    }

    function balanceWindowLabel(minutes) {
      const normalized = Number(minutes || 0);
      const found = balanceWindowOptions.find((item) => item.minutes === normalized);
      if (found) return found.label;
      if (normalized <= 0) return "当前";
      if (normalized % 1440 === 0) return (normalized / 1440) + "d";
      if (normalized % 60 === 0) return (normalized / 60) + "h";
      return normalized + "m";
    }

    function analysisPNLWindowMinutes() {
      const minutes = Math.max(0, Number(state.balanceWindowMinutes || 0));
      if (!Number.isFinite(minutes) || minutes <= 0) return 5;
      return Math.min(minutes, 90 * 24 * 60);
    }

    function balanceOverviewPath(forceRefresh, minutes) {
      const selectedMinutes = minutes === undefined ? state.dashboardBalanceWindowMinutes : minutes;
      const qs = new URLSearchParams({ minutes: String(Math.max(0, Number(selectedMinutes || 0))) });
      qs.set("env", positionEnvironment());
      if (forceRefresh) qs.set("refresh", "true");
      return "/tvbot/balances/overview?" + qs.toString();
    }

    const analysisAccountParams = { okx: "api_id", binance: "binance_api_id", gate: "gate_api_id" };

    function analysisAccountID(exchange, env) {
      const accounts = state.analysisBalanceAPIIDs[env] || {};
      return String(accounts[exchange] || activeAPIID(exchange, env) || "").trim();
    }

    function analysisBalanceOverviewPath(forceRefresh, minutes) {
      const selectedMinutes = minutes === undefined ? state.balanceWindowMinutes : minutes;
      const qs = new URLSearchParams({ minutes: String(Math.max(0, Number(selectedMinutes || 0))) });
      const env = positionEnvironment();
      qs.set("env", env);
      Object.entries(analysisAccountParams).forEach(([exchange, param]) => {
        const apiID = analysisAccountID(exchange, env);
        if (apiID) qs.set(param, apiID);
      });
      if (forceRefresh) qs.set("refresh", "true");
      return "/tvbot/balances/overview?" + qs.toString();
    }

    function updateBalanceWindowButtons() {
      document.querySelectorAll("[data-balance-minutes]").forEach((button) => {
        const selected = Number(button.dataset.balanceMinutes || "0") === Number(state.balanceWindowMinutes || 0);
        button.setAttribute("aria-selected", selected ? "true" : "false");
      });
    }

    function updateDashboardBalanceWindowButtons() {
      const selectedMinutes = Number(state.dashboardBalanceWindowMinutes || 0);
      document.querySelectorAll("[data-dashboard-balance-minutes]").forEach((button) => {
        const selected = Number(button.dataset.dashboardBalanceMinutes || "0") === selectedMinutes;
        button.setAttribute("aria-selected", selected ? "true" : "false");
      });
      const label = $("dashboard-balance-window-label");
      if (label) label.textContent = balanceWindowLabel(selectedMinutes);
    }

    function chartPointDate(point) {
      if (!point) return null;
      if (point.date instanceof Date) return point.date;
      if (point.date) {
        const date = new Date(point.date);
        if (!Number.isNaN(date.getTime())) return date;
      }
      if (point.ts !== null && point.ts !== undefined && point.ts !== "") {
        const ms = Number(point.ts);
        if (Number.isFinite(ms)) return new Date(ms);
      }
      if (!point.time) return null;
      const date = new Date(point.time);
      return Number.isNaN(date.getTime()) ? null : date;
    }

    function chartTimeLabel(date) {
      if (!date || Number.isNaN(date.getTime())) return "";
      const parts = new Intl.DateTimeFormat("zh-CN", {
        timeZone: "Asia/Shanghai",
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        hour12: false
      }).formatToParts(date).reduce((acc, part) => {
        if (part.type !== "literal") acc[part.type] = part.value;
        return acc;
      }, {});
      return parts.month + "-" + parts.day + " " + parts.hour + ":" + parts.minute;
    }

    function chartTickIndexes(length, maxTicks) {
      if (length <= 0) return [];
      if (length === 1) return [0];
      const count = Math.min(maxTicks, length);
      const indexes = [];
      for (let i = 0; i < count; i++) {
        indexes.push(Math.round(i * (length - 1) / (count - 1)));
      }
      return Array.from(new Set(indexes));
    }

    function chartTimeGridTicks(minTime, maxTime, step) {
      const start = Number(minTime);
      const end = Number(maxTime);
      const interval = Number(step);
      if (!Number.isFinite(start) || !Number.isFinite(end) || !(end > start) || !Number.isFinite(interval) || interval <= 0) return [];
      const ticks = [];
      const first = Math.ceil(start / interval) * interval;
      for (let tickTime = first; tickTime <= end; tickTime += interval) {
        ticks.push(tickTime);
        if (ticks.length >= 10000) break;
      }
      return ticks;
    }

    function chartTimeLabelStep(timeSpan, plotWidth) {
      const hourMS = 60 * 60 * 1000;
      const candidates = [hourMS, 2 * hourMS, 3 * hourMS, 4 * hourMS, 6 * hourMS, 8 * hourMS, 12 * hourMS, 24 * hourMS, 48 * hourMS, 7 * 24 * hourMS];
      return candidates.find((step) => step * plotWidth / timeSpan >= 90) || candidates[candidates.length - 1];
    }

    function chartAxisValue(v) {
      const formatted = formatUSDTBalance(v);
      return formatted === "-" ? asText(v) : formatted;
    }

    function chartAxisPercentValue(value, baseline) {
      const current = Number(value);
      const start = Number(baseline);
      if (!Number.isFinite(current) || !Number.isFinite(start) || start === 0) return "-";
      return formatPct((current - start) / Math.abs(start));
    }

    function usdtBalanceDetail(balance) {
      const details = balance && Array.isArray(balance.details) ? balance.details : [];
      const currency = String(balance && balance.currency || "USDT").trim().toUpperCase() || "USDT";
      return details.find((row) => String(row.ccy || "").toUpperCase() === currency) ||
        details.find((row) => String(row.ccy || "").toUpperCase() === "USDT") || null;
    }

    function balanceCurrencyLabel(balance) {
      const currency = String(balance && balance.currency || "USDT").trim().toUpperCase();
      return currency || "USDT";
    }

    function binanceBalanceSourceNotice(item, balance) {
      const points = item && Array.isArray(item.balance_points) ? item.balance_points : [];
      const sources = Array.from(new Set(points.map((point) => String(point && point.eq_source || "").trim()).filter(Boolean)));
      const hasOfficial = sources.includes("binance_account_v3");
      const hasLegacy = sources.includes("legacy") || (sources.length === 0 && points.length > 0);
      const notices = [];
      if (hasOfficial && hasLegacy) {
        notices.push("新点为官方账户权益，历史点保留旧口径");
      } else if (hasOfficial || (balance && balance.eq_source === "binance_account_v3")) {
        notices.push("Binance 官方账户权益");
      }
      if (balanceCurrencyLabel(balance) === "USD") notices.push("USD 多资产账户");
      return notices.join(" · ");
    }

    function balanceWindowNotice(item) {
      const warnings = item && item.window && Array.isArray(item.window.warnings) ? item.window.warnings : [];
      return warnings.join("；");
    }

    function usdtBalanceRawValue(row) {
      const raw = row && row.eq;
      return raw !== undefined && raw !== null && String(raw).trim() !== "" ? raw : "";
    }

    function usdtBalancePoints(balancePoints, balance, liveUpdatedAt) {
      const stored = (Array.isArray(balancePoints) ? balancePoints : []).map((point, index) => {
        return {
          index: index,
          value: Number(usdtBalanceRawValue(point)),
          date: chartPointDate(point)
        };
      }).filter((point) => Number.isFinite(point.value));
      const usdt = usdtBalanceDetail(balance);
      const currentValue = Number(usdtBalanceRawValue(usdt));
      if (liveUpdatedAt && Number.isFinite(currentValue)) {
        const liveDate = new Date(liveUpdatedAt);
        if (!Number.isNaN(liveDate.getTime())) {
          const last = stored[stored.length - 1];
          if (last && last.date && last.date.getTime() === liveDate.getTime()) {
            stored[stored.length - 1] = { index: last.index, value: currentValue, date: liveDate };
          } else {
            stored.push({ index: stored.length, value: currentValue, date: liveDate });
          }
        }
      }
      if (stored.length) return stored;
      if (!Number.isFinite(currentValue)) return [];
      return [{ index: 0, value: currentValue, date: balance && balance.updated_at ? new Date(balance.updated_at) : null }];
    }

    function pill(text, tone) {
      return '<span class="pill ' + (tone || "") + '">' + escapeHTML(asText(text)) + '</span>';
    }

    function orderRawJSONText(order) {
      const raw = order && order.raw_json ? order.raw_json : "";
      if (!raw) return "";
      if (typeof raw !== "string") return JSON.stringify(raw, null, 2);
      try {
        return JSON.stringify(JSON.parse(raw), null, 2);
      } catch (err) {
        return raw;
      }
    }

    function showOrderRawJSON(order) {
      const text = orderRawJSONText(order);
      if (!text) {
        toast("暂无原始 JSON");
        return;
      }
      $("raw-json-output").textContent = text;
      const dialog = $("raw-json-dialog");
      if (dialog.showModal) {
        dialog.showModal();
      } else {
        dialog.setAttribute("open", "open");
      }
    }

    function closeRawJSONDialog() {
      const dialog = $("raw-json-dialog");
      if (dialog.close) {
        dialog.close();
      } else {
        dialog.removeAttribute("open");
      }
    }

    function escapeHTML(v) {
      return String(v).replace(/[&<>"']/g, (ch) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[ch]));
    }

    function textTableCell(value) {
      return "<td>" + escapeHTML(value) + "</td>";
    }

    function tableCell(html) {
      return "<td>" + html + "</td>";
    }

    function timeTableCell(value) {
      return '<td class="time">' + escapeHTML(value) + "</td>";
    }

    function menuDefinition(tabID) {
      return defaultMenuItems.find((item) => item.tab === tabID) || null;
    }

    function defaultMenuTabByLabel(label) {
      const normalized = String(label || "").trim();
      const found = defaultMenuItems.find((item) => item.label === normalized);
      return found ? found.tab : "";
    }

    function menuLabel(item, def) {
      const label = item && item.label ? String(item.label).trim() : "";
      if (!label) return def ? def.label : "";
      if (def && def.tab === "dashboard" && label === "总览") return def.label;
      const owner = defaultMenuTabByLabel(label);
      if (owner && def && owner !== def.tab) return def.label;
      return label;
    }

    function normalizeMenuItems(items) {
      const seen = {};
      const normalized = [];
      (Array.isArray(items) ? items : []).forEach((item) => {
        const tab = item && item.tab ? String(item.tab) : "";
        const def = menuDefinition(tab);
        if (!def || seen[tab]) return;
        normalized.push({ tab: tab, hidden: def.locked ? false : !!item.hidden, label: menuLabel(item, def) });
        seen[tab] = true;
      });
      defaultMenuItems.forEach((def) => {
        if (seen[def.tab]) return;
        const item = { tab: def.tab, hidden: false, label: def.label };
        if (def.tab === "stopLossAnalysis") {
          const historyIndex = normalized.findIndex((entry) => entry.tab === "historyOrders");
          normalized.splice(historyIndex >= 0 ? historyIndex + 1 : normalized.length, 0, item);
        } else {
          normalized.push(item);
        }
        seen[def.tab] = true;
      });
      return normalized;
    }

    function currentMenuItems() {
      const ui = state.config && state.config.ui ? state.config.ui : {};
      return normalizeMenuItems(ui.menu_items);
    }

    function setCurrentMenuItems(items) {
      if (!state.config) state.config = {};
      if (!state.config.ui) state.config.ui = {};
      state.config.ui.menu_items = normalizeMenuItems(items);
    }

    function configuredDefaultTab() {
      const ui = state.config && state.config.ui ? state.config.ui : {};
      const tab = ui.default_tab ? String(ui.default_tab) : "dashboard";
      return menuDefinition(tab) && $(tab) ? tab : "dashboard";
    }

    function tabButton(tabID) {
      return Array.from(document.querySelectorAll("nav a[data-tab]")).find((button) => button.dataset.tab === tabID) || null;
    }

    function tabVisible(tabID) {
      const button = tabButton(tabID);
      return !!$(tabID) && (!button || !button.hidden);
    }

    function firstVisibleTab() {
      const button = Array.from(document.querySelectorAll("nav a[data-tab]")).find((item) => !item.hidden && $(item.dataset.tab));
      return button ? button.dataset.tab : "menuSettings";
    }

    function effectiveDefaultTab() {
      const tab = configuredDefaultTab();
      return tabVisible(tab) ? tab : firstVisibleTab();
    }

    function activeTabID() {
      const active = document.querySelector('nav a[data-tab][aria-current="page"]');
      return active ? active.dataset.tab : "";
    }

    function syncActiveTabAfterMenuSettings() {
      const pathTab = tabFromRoute();
      const active = activeTabID();
      if (!pathTab && !menuSettingsSynced) {
        menuSettingsSynced = true;
        activateTab(effectiveDefaultTab());
        return;
      }
      if (pathTab && tabVisible(pathTab)) {
        menuSettingsSynced = true;
        activateTab(pathTab);
        return;
      }
      menuSettingsSynced = true;
      if (!active || !tabVisible(active)) {
        activateTab(effectiveDefaultTab());
      }
    }

    function applyMenuSettings() {
      const nav = document.querySelector("nav");
      if (!nav) return;
      if (nav.dataset.unifiedMenu === "true") {
        syncOrderInfoVisibility(activeTabID() || tabFromRoute() || "dashboard");
        return;
      }
      const known = {};
      currentMenuItems().forEach((item) => {
        const button = tabButton(item.tab);
        const def = menuDefinition(item.tab);
        if (!button || !def) return;
        button.textContent = menuLabel(item, def);
        button.hidden = !!item.hidden;
        nav.appendChild(button);
        known[item.tab] = true;
      });
      document.querySelectorAll("nav a[data-tab]").forEach((button) => {
        if (!known[button.dataset.tab]) button.hidden = true;
      });
      const activeButton = document.querySelector('nav a[data-tab][aria-current="page"]');
      if (!activeButton || activeButton.hidden) {
        activateTab(effectiveDefaultTab());
      } else {
        syncOrderInfoVisibility(activeButton.dataset.tab || activeTabID());
      }
    }

    function renderMenuSettings() {
      const items = currentMenuItems();
      const defaultTab = configuredDefaultTab();
      $("menu-settings-rows").innerHTML = items.map((item, index) => {
        const def = menuDefinition(item.tab) || { label: item.tab };
        const hiddenCell = def.locked
          ? '<span class="muted">固定显示</span>'
          : '<label class="menu-hidden-check"><input type="checkbox" data-menu-hidden="' + escapeHTML(item.tab) + '"' + (item.hidden ? " checked" : "") + '>隐藏</label>';
        return "<tr>" +
          '<td><input type="radio" name="menu-default-tab" data-menu-home="' + escapeHTML(item.tab) + '"' + (item.tab === defaultTab ? " checked" : "") + ' aria-label="设为首页"></td>' +
          "<td>" + escapeHTML(def.label) + "</td>" +
          '<td><input class="menu-label-input" data-menu-label="' + escapeHTML(item.tab) + '" value="' + escapeHTML(menuLabel(item, def)) + '" maxlength="24" autocomplete="off" spellcheck="false"></td>' +
          "<td>" + hiddenCell + "</td>" +
          '<td><div class="menu-sort-actions">' +
            '<button class="btn small" type="button" data-menu-index="' + index + '" data-menu-move="-1"' + (index === 0 ? " disabled" : "") + ">上移</button>" +
            '<button class="btn small" type="button" data-menu-index="' + index + '" data-menu-move="1"' + (index === items.length - 1 ? " disabled" : "") + ">下移</button>" +
          "</div></td>" +
          "</tr>";
      }).join("");
    }

    function moveMenuItem(index, direction) {
      const items = currentMenuItems();
      const next = index + direction;
      if (index < 0 || next < 0 || index >= items.length || next >= items.length) return;
      const current = items[index];
      items[index] = items[next];
      items[next] = current;
      setCurrentMenuItems(items);
      renderMenuSettings();
      applyMenuSettings();
    }

    function positionsTabActive() {
      const section = $("positions");
      return !!(section && section.classList.contains("active"));
    }

    function positionEntryTimesMissing(row) {
      const entryTime = String(row && row.entry_fill_time ? row.entry_fill_time : "").trim();
      const holdingSeconds = Number(row && row.holding_seconds);
      return !entryTime || !Number.isFinite(holdingSeconds) || holdingSeconds < 0;
    }

    function missingPositionEntryTimesDetected() {
      const rows = state.positions && Array.isArray(state.positions.positions) ? state.positions.positions : [];
      return rows.some((row) => positionEntryTimesMissing(row));
    }

    function startPositionViewPolling() {
      if (!positionViewPollTimer) {
        positionViewPollTimer = window.setInterval(async () => {
          if (positionViewPollBusy || document.hidden || !positionsTabActive()) return;
          positionViewPollBusy = true;
          try {
            // The user stream keeps account positions current. Automatic
            // polling should refresh the live position view without forcing
            // the expensive historical userTrades lookup on every tick.
            await loadPositionView(false);
          } catch (err) {
            toast(err.message);
          } finally {
            positionViewPollBusy = false;
          }
        }, positionViewPollIntervalMs);
      }
      startMissingPositionEntryTimeSync();
    }

    function stopPositionViewPolling() {
      if (positionViewPollTimer) {
        window.clearInterval(positionViewPollTimer);
        positionViewPollTimer = null;
      }
      stopMissingPositionEntryTimeSync();
      positionViewPollBusy = false;
    }

    function startMissingPositionEntryTimeSync() {
      if (positionEntryTimeSyncTimer) return;
      positionEntryTimeSyncTimer = window.setInterval(() => {
        syncMissingPositionEntryTimes().catch((err) => toast(err.message));
      }, missingPositionEntrySyncIntervalMs);
    }

    function stopMissingPositionEntryTimeSync() {
      if (!positionEntryTimeSyncTimer) return;
      window.clearInterval(positionEntryTimeSyncTimer);
      positionEntryTimeSyncTimer = null;
      positionEntryTimeSyncBusy = false;
    }

    async function syncMissingPositionEntryTimes() {
      if (positionEntryTimeSyncBusy || positionViewPollBusy || !positionsTabActive() || !missingPositionEntryTimesDetected()) return;
      positionEntryTimeSyncBusy = true;
      positionViewPollBusy = true;
      try {
        await loadPositions(true);
      } finally {
        positionEntryTimeSyncBusy = false;
        positionViewPollBusy = false;
      }
    }

    function analysisTabActive() {
      const section = $("analysis");
      const peakSection = $("stopLossAnalysis");
      return !!((section && section.classList.contains("active")) || (peakSection && peakSection.classList.contains("active")));
    }

    function analysisBalanceAutoRefreshAllowed() {
      return analysisTabActive() && !(document.hidden);
    }

    function startAnalysisBalanceAutoRefresh() {
      if (analysisBalanceRefreshTimer) return;
      analysisBalanceRefreshTimer = window.setInterval(() => {
        refreshAnalysisBalanceOverviewAuto();
      }, analysisBalanceRefreshIntervalMs);
    }

    function stopAnalysisBalanceAutoRefresh() {
      if (!analysisBalanceRefreshTimer) return;
      window.clearInterval(analysisBalanceRefreshTimer);
      analysisBalanceRefreshTimer = null;
      analysisBalanceRefreshBusy = false;
    }

    function analysisConnectionPollAllowed() {
      return analysisTabActive() && !document.hidden;
    }

    function startAnalysisConnectionPolling() {
      if (analysisConnectionPollTimer) return;
      refreshAnalysisConnectionStatus();
      analysisConnectionPollTimer = window.setInterval(() => {
        refreshAnalysisConnectionStatus();
      }, 15000);
    }

    function stopAnalysisConnectionPolling() {
      if (!analysisConnectionPollTimer) return;
      window.clearInterval(analysisConnectionPollTimer);
      analysisConnectionPollTimer = null;
      analysisConnectionPollBusy = false;
    }

    async function refreshAnalysisConnectionStatus() {
      const badge = $("analysis-api-badge");
      const indicator = $("analysis-connection-indicator");
      if (!badge || !indicator) return;
      const exchange = activeExchange();
      if (exchange !== "binance") {
        indicator.hidden = true;
        return;
      }
      const env = normalizeTradeEnvironment(state.analysis && state.analysis.env || positionEnvironment());
      const keyStatus = apiKeyStatusForEnv("binance", env);
      const apiID = String(state.analysis && state.analysis.binance_api_id || keyStatus && keyStatus.active_id || "").trim();
      if (!apiID) {
        indicator.dataset.state = "unknown";
        indicator.title = "Binance API 未配置";
        indicator.setAttribute("aria-label", "Binance API 未配置");
        indicator.hidden = false;
        return;
      }
      if (!analysisConnectionPollAllowed() || analysisConnectionPollBusy) return;
      analysisConnectionPollBusy = true;
      try {
        const qs = new URLSearchParams({ exchange: "binance", env: env, api_id: apiID });
        const response = await api("/tvbot/exchange-connection?" + qs.toString());
        const status = String(response && response.status || "unavailable");
        const labels = {
          connected: "Binance 用户数据 WebSocket 已连接",
          connecting: "Binance 用户数据 WebSocket 正在连接",
          disconnected: "Binance 用户数据 WebSocket 已断开",
          not_configured: "Binance API 未配置",
          unavailable: "Binance 连接状态暂不可用"
        };
        const label = labels[status] || "Binance 连接状态暂不可用";
        indicator.dataset.state = ["connected", "connecting", "disconnected", "not_configured"].includes(status) ? status : "unavailable";
        indicator.title = label;
        indicator.setAttribute("aria-label", label);
        indicator.hidden = false;
      } catch (_) {
        indicator.dataset.state = "unavailable";
        indicator.title = "Binance 连接状态暂不可用";
        indicator.setAttribute("aria-label", "Binance 连接状态暂不可用");
        indicator.hidden = false;
      } finally {
        analysisConnectionPollBusy = false;
      }
    }

    function dashboardTabActive() {
      const section = $("dashboard");
      return !!(section && section.classList.contains("active"));
    }

    function dashboardBalanceAutoRefreshAllowed() {
      return dashboardTabActive() && !(document.hidden);
    }

    function startDashboardBalanceAutoRefresh() {
      if (dashboardBalanceRefreshTimer) return;
      dashboardBalanceRefreshTimer = window.setInterval(() => {
        refreshDashboardBalanceOverviewAuto();
      }, dashboardBalanceRefreshIntervalMs);
    }

    function stopDashboardBalanceAutoRefresh() {
      if (!dashboardBalanceRefreshTimer) return;
      window.clearInterval(dashboardBalanceRefreshTimer);
      dashboardBalanceRefreshTimer = null;
      dashboardBalanceRefreshBusy = false;
    }

    async function refreshDashboardBalanceOverviewAuto() {
      if (dashboardBalanceRefreshBusy || !dashboardBalanceAutoRefreshAllowed()) return;
      dashboardBalanceRefreshBusy = true;
      try {
        await Promise.all([
          loadBalanceOverview(false, state.dashboardBalanceWindowMinutes),
          loadDashboardOrderAnalysis(false)
        ]);
        renderDashboard();
      } finally {
        dashboardBalanceRefreshBusy = false;
      }
    }

    async function refreshAnalysisBalanceOverviewAuto() {
      if (analysisBalanceRefreshBusy || !analysisBalanceAutoRefreshAllowed()) return;
      analysisBalanceRefreshBusy = true;
      try {
        await loadAnalysis(true, state.analysisTradePage);
      } finally {
        analysisBalanceRefreshBusy = false;
      }
    }

    function syncOrderInfoVisibility(tabID) {
      const box = $("order-info-status");
      if (!box) return;
      box.hidden = tabID !== "orderSettings";
    }

    function tabFromRoute() {
      const requested = new URLSearchParams(location.search).get("tab");
      if (requested && $(requested)) return requested;
      const path = location.pathname.replace(/\/+$/, "");
      const routes = {"orders": "orders", "positions": "positions", "analysis": "analysis", "historyOrders": "historyOrders", "stopLossAnalysis": "stopLossAnalysis", "symbols": "symbols", "oderConfig": "config", "apiKeys": "apiKeys", "orderSettings": "orderSettings", "template": "template", "tradeMonitor": "tradeMonitor", "upgradePage": "upgrade"};
      return routes[path.split("/").pop()] || (path.endsWith("/system") ? "system" : "");
    }

    function tvbotPageURL(tab) {
      const appBase = (document.querySelector('meta[name="app-base"]') || {}).content || "/";
      const routes = {"orders": "orders", "positions": "positions", "analysis": "analysis", "historyOrders": "historyOrders", "stopLossAnalysis": "stopLossAnalysis", "symbols": "symbols", "config": "oderConfig", "apiKeys": "apiKeys", "orderSettings": "orderSettings", "template": "template", "tradeMonitor": "tradeMonitor", "upgrade": "upgradePage"};
      const url = new URL(routes[tab] || "tvbot", new URL(appBase, window.location.origin));
      if (tab && !routes[tab]) url.searchParams.set("tab", tab);
      return url;
    }

    let quantGlassSettingsLoaded = false;
    function activateTab(tabID) {
      let target = tabID || "dashboard";
      let button = tabButton(target);
      let section = $(target);
      const routeTab = tabFromRoute();
      if ((!button || button.hidden || !section) && routeTab !== target) {
        target = firstVisibleTab();
        button = tabButton(target);
        section = $(target);
      }
      document.querySelectorAll("nav a[data-tab]").forEach((b) => b.removeAttribute("aria-current"));
      document.querySelectorAll("main section").forEach((s) => s.classList.remove("active"));
      if (section) {
        if (button) button.setAttribute("aria-current", "page");
        section.classList.add("active");
      }
      syncOrderInfoVisibility(target);
      if (target === "orderSettings" && !quantGlassSettingsLoaded) loadQuantGlassSettings().catch((err) => { $("qg-status").textContent = "读取失败：" + err.message; });
      if (target === "positions") {
        startPositionViewPolling();
      } else {
        stopPositionViewPolling();
      }
      if (target === "analysis" || target === "stopLossAnalysis") {
        startAnalysisBalanceAutoRefresh();
        startAnalysisConnectionPolling();
      } else {
        stopAnalysisBalanceAutoRefresh();
        stopAnalysisConnectionPolling();
      }
      if (target === "dashboard") {
        startDashboardBalanceAutoRefresh();
      } else {
        stopDashboardBalanceAutoRefresh();
      }
      if (target === "orders" || target === "analysis") {
        startCoinpairBlockPolling();
      } else {
        stopCoinpairBlockPolling();
      }
      if ((target === "analysis" || target === "stopLossAnalysis") && !state.analysis) {
        loadAnalysis(false).catch((err) => toast(err.message));
      }
      if (target === "historyOrders" && !state.exchangeOrdersLoaded) {
        loadHistoryOrders(false).catch((err) => toast(err.message));
      }
      if (target === "dashboard" && !state.dashboardAnalysis) {
        loadDashboardOrderAnalysis(false).catch((err) => toast(err.message));
      }
      if (target === "positions" && state.config && (!state.positions || !state.pendingOrders)) {
        loadPositionView().catch((err) => toast(err.message));
      }
      if (target === "symbols" && !state.symbols) {
        loadSymbols(true).catch((err) => toast(err.message));
      }
      if (target === "template" && !state.symbols) {
        loadSymbols(false).catch((err) => toast(err.message));
      }
      if (target === "tradeMonitor" && !state.tradeMonitor) {
        loadTradeMonitor().catch((err) => toast(err.message));
      }
    }

    function initialTab() {
      const fromPath = tabFromRoute();
      if (fromPath && tabVisible(fromPath)) return fromPath;
      return effectiveDefaultTab();
    }

    function activeTabID() {
      const section = document.querySelector("main section.active");
      return section ? section.id : initialTab();
    }

    async function loadAll() {
      // Start the visible order history before the API-key request. Both
      // environments are loaded after config so the tenant-wide primary
      // exchange fallback is resolved consistently.
      const ordersPromise = loadOrders();
      const configPromise = loadConfig();
      const apiKeysPromise = configPromise.then(() => loadInitialAPIKeys(), () => loadInitialAPIKeys());
      const bootstrapPromise = Promise.allSettled([configPromise, apiKeysPromise, loadCoinpairBlocks(), loadOrderCoinpairOptions(), loadUpgrade()]);
      await Promise.allSettled([ordersPromise, bootstrapPromise]);
      const target = activeTabID();
      const tabLoads = [];
      if (target === "dashboard") {
        tabLoads.push(loadBalanceOverview(false));
        tabLoads.push(loadDashboardOrderAnalysis(false));
      } else if (target === "analysis") {
        tabLoads.push(loadAnalysis(false));
      } else if (target === "historyOrders" && !state.exchangeOrdersLoaded) {
        tabLoads.push(loadHistoryOrders(false));
      } else if (target === "positions") {
        tabLoads.push(loadPositionView(false));
      } else if (target === "tradeMonitor") {
        tabLoads.push(loadTradeMonitor());
      }
      await Promise.allSettled(tabLoads);
      renderSystem();
      if (target === "dashboard") renderDashboard();
    }

    async function loadConfig() {
      try {
        state.config = await api("/tvbot/config");
        state.configLoadError = "";
      } catch (error) {
        state.configLoadError = error && error.message ? error.message : "配置读取失败";
        updateMetrics();
        throw error;
      }
      applyMenuSettings();
      syncActiveTabAfterMenuSettings();
      renderConfig();
      renderGlobalExchangeSwitch();
      renderSystem();
      initializeSymbolMarket();
      renderOrderSettings();
      renderPositionMonitor();
      renderMenuSettings();
      renderTemplateCoinpairs();
      renderPositions();
      renderPendingOrders();
      renderAnalysisTradeHistory(state.analysisError);
      updateMetrics();
    }

    async function loadAPIKeyStatus(exchange, env) {
      exchange = normalizeExchange(exchange);
      env = normalizeTradeEnvironment(env);
      const cached = state.apiKeysByEnvironment[env][exchange];
      if (cached !== null && cached !== undefined) return cached;
      const requestKey = env + ":" + exchange;
      if (apiKeyLoadPromises[requestKey]) return apiKeyLoadPromises[requestKey];
      const request = api("/tvbot/api-keys?exchange=" + exchange + "&env=" + env).then((value) => {
        state.apiKeysByEnvironment[env][exchange] = value;
        return value;
      }).catch((error) => {
        const value = {
          configured: false,
          credentials: [],
          error: error && error.message ? error.message : exchangeLabel(exchange) + " API Key 读取失败",
          error_code: error && error.code ? error.code : ""
        };
        state.apiKeysByEnvironment[env][exchange] = value;
        return value;
      });
      apiKeyLoadPromises[requestKey] = request;
      try {
        return await request;
      } finally {
        delete apiKeyLoadPromises[requestKey];
      }
    }

    async function loadAPIKeys(exchange, env) {
      exchange = normalizeExchange(exchange || activeExchange());
      env = normalizeTradeEnvironment(env || positionEnvironment());
      await loadAPIKeyStatus(exchange, env);
      state.apiKeysByExchange = state.apiKeysByEnvironment[state.apiKeyEnv];
      state.apiKeys = apiKeyStatus(state.apiKeyExchange);
      state.exchangeAvailabilityReady = true;
      renderGlobalExchangeSwitch();
      renderAPIKeys();
      renderTemplateAPIs();
      renderPositionAPIs();
      renderPositionMonitor();
      renderSystem();
      renderOrders();
      updateMetrics();
    }

    function readAPIKeyPageState() {
      try {
        const saved = JSON.parse(window.localStorage.getItem(apiKeyPageStorageKey) || "null");
        if (!saved || !positionExchanges.includes(saved.exchange) || !["demo", "live"].includes(saved.env)) return null;
        return { exchange: saved.exchange, env: saved.env };
      } catch (_) {
        return null;
      }
    }

    function saveAPIKeyPageState() {
      try {
        window.localStorage.setItem(apiKeyPageStorageKey, JSON.stringify({
          exchange: normalizeExchange(state.apiKeyExchange),
          env: state.apiKeyEnv === "live" ? "live" : "demo"
        }));
        toast("页面状态已保存，刷新后恢复交易所和交易环境");
      } catch (_) {
        toast("页面状态保存失败，请检查浏览器存储设置");
      }
    }

    async function loadInitialAPIKeys() {
      const target = configuredAPIKeyTarget();
      const savedPage = tabFromRoute() === "apiKeys" ? readAPIKeyPageState() : null;
      const env = savedPage ? savedPage.env : (requestedPositionEnvironment() || target.env);
      state.apiKeyExchange = savedPage ? savedPage.exchange : target.exchange;
      state.apiKeyEnv = env;
      await Promise.all(positionExchanges.map((exchange) => loadAPIKeyStatus(exchange, target.env)));
      await Promise.all(["demo", "live"].flatMap((statusEnv) => positionExchanges.map((exchange) => loadAPIKeyStatus(exchange, statusEnv))));
      return loadAPIKeys(state.apiKeyExchange, state.apiKeyEnv);
    }

    async function loadBalanceOverview(forceRefresh, minutes) {
      if (balanceOverviewLoad) {
        if (!forceRefresh) return balanceOverviewLoad.promise;
        balanceOverviewLoad.controller.abort();
      }
      const requestSequence = ++balanceOverviewLoadSequence;
      const controller = new AbortController();
      state.balanceOverviewLoading = true;
      renderBalanceOverview();
      const task = (async () => {
        try {
          const result = await api(balanceOverviewPath(!!forceRefresh, minutes), { timeoutMs: positionPageRequestTimeoutMs, signal: controller.signal });
          if (requestSequence !== balanceOverviewLoadSequence) return;
          state.balanceOverview = result;
          state.balanceOverviewError = "";
        } catch (err) {
          if (requestSequence === balanceOverviewLoadSequence && !(controller.signal.aborted && err.name === "AbortError")) {
            state.balanceOverviewError = err.message;
          }
        } finally {
          if (requestSequence === balanceOverviewLoadSequence) {
            state.balanceOverviewLoading = false;
            renderBalanceOverview();
          }
        }
      })();
      balanceOverviewLoad = { promise: task, controller };
      try {
        await task;
      } finally {
        if (requestSequence === balanceOverviewLoadSequence) balanceOverviewLoad = null;
      }
      return state.balanceOverview;
    }

    async function loadAnalysisBalanceOverview(path, sequence) {
      try {
        const result = await api(path);
        if (sequence !== analysisLoadSequence) return;
        state.analysisBalanceOverview = result;
        state.analysisBalanceOverviewError = "";
      } catch (err) {
        if (sequence !== analysisLoadSequence) return;
        state.analysisBalanceOverview = null;
        state.analysisBalanceOverviewError = err.message;
      }
      renderAnalysisExchangeBalances();
    }

    async function loadDashboardOrderAnalysis(refresh) {
      const minutes = Math.max(0, Number(state.dashboardBalanceWindowMinutes || 0));
      const pnlMinutes = Number.isFinite(minutes) && minutes > 0 ? Math.min(minutes, 90 * 24 * 60) : 5;
      const qs = new URLSearchParams({ price_days: "3", pnl_minutes: String(pnlMinutes) });
      if (refresh) qs.set("refresh", "true");
      const result = await Promise.allSettled([
        api("/tvbot/analysis/summary?" + qs.toString()),
        loadAnalysisPositions(!!refresh)
      ]);
      if (result[0].status === "fulfilled") {
        state.dashboardAnalysis = result[0].value;
        state.dashboardAnalysisError = "";
      } else {
        state.dashboardAnalysis = null;
        state.dashboardAnalysisError = result[0].reason ? result[0].reason.message : "历史订单统计加载失败";
      }
      renderDashboardOrderStats();
    }

    function ordersTotalPages() {
      return Math.max(1, Math.ceil(Number(state.ordersTotal || 0) / ordersPageSize));
    }

    async function loadOrders(resetPage) {
      if (resetPage) state.ordersPage = 1;
      state.ordersPage = Math.max(1, Number(state.ordersPage || 1));
      const offset = (state.ordersPage - 1) * ordersPageSize;
      const qs = new URLSearchParams({ limit: String(ordersPageSize), offset: String(offset), exchange: activeExchange() });
      state.ordersSearch = String(state.ordersSearch || "").trim();
      state.ordersStatus = String(state.ordersStatus || "").trim().toLowerCase();
      if (state.ordersSearch) qs.set("q", state.ordersSearch);
      if (state.ordersStatus) qs.set("status", state.ordersStatus);
      if (state.ordersSignal) qs.set("signal", state.ordersSignal);
      if (state.ordersSource) qs.set("source_exchange", state.ordersSource);
      if (state.ordersCoinpair) qs.set("coinpair", state.ordersCoinpair);
      const data = await api("/tvbot/orders?" + qs.toString());
      state.orders = data.orders || [];
      state.ordersTotal = Number(data.total || 0);
      const totalPages = ordersTotalPages();
      if (state.ordersPage > totalPages) {
        state.ordersPage = totalPages;
        return loadOrders(false);
      }
      renderOrders();
      updateMetrics();
    }

    async function loadOrderCoinpairOptions() {
      const select = $("order-coinpair-filter");
      if (!select) return;
      const qs = new URLSearchParams({ exchange: activeExchange() });
      const data = await api("/tvbot/order-filters?" + qs.toString());
      const coinpairs = Array.isArray(data.coinpairs) ? data.coinpairs.map((value) => String(value || "").trim()).filter(Boolean) : [];
      const selected = coinpairs.includes(state.ordersCoinpair) ? state.ordersCoinpair : "";
      state.ordersCoinpair = selected;
      select.innerHTML = '<option value="">全部币对</option>' + coinpairs.map((coinpair) => '<option value="' + escapeHTML(coinpair) + '">' + escapeHTML(coinpair) + '</option>').join("");
      select.value = selected;
    }

    async function loadCoinpairBlocks() {
      const data = await api("/tvbot/coinpair-blocks");
      state.coinpairBlocks = Array.isArray(data.blocks) ? data.blocks : [];
      renderIgnoredCoinpairFilter();
      if (state.analysis) renderAnalysisTradeHistory("");
    }

    function startCoinpairBlockPolling() {
      if (!coinpairBlockPollTimer) {
        coinpairBlockPollTimer = window.setInterval(async () => {
          const activeTab = activeTabID();
          if (coinpairBlockPollBusy || (activeTab !== "orders" && activeTab !== "analysis")) return;
          coinpairBlockPollBusy = true;
          try {
            await loadCoinpairBlocks();
          } catch (err) {
            toast(err.message);
          } finally {
            coinpairBlockPollBusy = false;
          }
        }, coinpairBlockPollIntervalMs);
      }
      if (!coinpairBlockCountdownTimer) {
        coinpairBlockCountdownTimer = window.setInterval(() => {
          renderCoinpairCooldownList();
        }, 1000);
      }
      if (state.coinpairBlocks === null && !coinpairBlockPollBusy) {
        coinpairBlockPollBusy = true;
        loadCoinpairBlocks().catch((err) => toast(err.message)).finally(() => { coinpairBlockPollBusy = false; });
      } else {
        renderCoinpairCooldownList();
      }
    }

    function stopCoinpairBlockPolling() {
      if (coinpairBlockPollTimer) window.clearInterval(coinpairBlockPollTimer);
      if (coinpairBlockCountdownTimer) window.clearInterval(coinpairBlockCountdownTimer);
      coinpairBlockPollTimer = null;
      coinpairBlockCountdownTimer = null;
    }

    async function loadUpgrade() {
      state.upgrade = await api("/upgrade");
      renderUpgrade();
      updateMetrics();
    }

    async function loadTradeMonitor() {
      try {
        state.tradeMonitor = await api("/tvbot/trade-monitor?exchange=binance");
        const errors = Array.isArray(state.tradeMonitor.errors) ? state.tradeMonitor.errors : [];
        state.tradeMonitorError = errors.join(" / ");
      } catch (err) {
        state.tradeMonitor = null;
        state.tradeMonitorError = err.message;
        renderTradeMonitor();
        throw err;
      }
      renderTradeMonitor();
      renderDashboard();
    }

    async function loadAnalysis(refresh, page = 1) {
      const exchange = activeExchange();
      const balancePath = analysisBalanceOverviewPath(false, state.balanceWindowMinutes);
      const scopeKey = exchange + "|" + balancePath;
      if (analysisLoadPromise && !refresh && analysisLoadKey === scopeKey) return analysisLoadPromise;
      const sequence = ++analysisLoadSequence;
      if (analysisLoadKey !== scopeKey) {
        state.analysis = null;
        state.analysisTradePage = 1;
        state.analysisBalanceOverview = null;
        state.analysisBalanceOverviewError = "";
        state.analysisAccountPositions = null;
        state.analysisError = "";
        renderAnalysis();
      }
      analysisLoadKey = scopeKey;
      const env = positionEnvironment();
      const apiID = analysisAccountID(exchange, env);
      const task = Promise.all([
        loadAnalysisTradesPage(page, sequence).catch((err) => {
          if (sequence !== analysisLoadSequence) return;
          state.analysis = null;
          state.analysisError = err.message;
          renderAnalysis();
        }),
        loadAnalysisBalanceOverview(analysisBalanceOverviewPath(!!refresh, state.balanceWindowMinutes), sequence),
        loadPositionExchange(exchange, !!refresh, undefined, apiID, env).then((result) => {
          if (sequence !== analysisLoadSequence) return;
          state.analysisAccountPositions = positionSnapshot([result]);
          renderAnalysisExchangeStats(exchange, state.analysisError);
        })
      ]);
      analysisLoadPromise = task;
      try {
        return await task;
      } finally {
        if (analysisLoadPromise === task) analysisLoadPromise = null;
      }
    }

    async function loadAnalysisTradesPage(page, sequence) {
      if (analysisTradeSyncTimer) {
        window.clearTimeout(analysisTradeSyncTimer);
        analysisTradeSyncTimer = null;
      }
      const requestedPage = Math.max(1, Number(page || 1));
      const requestSequence = ++analysisTradeLoadSequence;
      const exchange = activeExchange();
      const env = positionEnvironment();
      const qs = new URLSearchParams({
        price_days: "3",
        pnl_minutes: String(analysisPNLWindowMinutes()),
        page: String(requestedPage),
        page_size: String(analysisTradePageSize),
        env
      });
      qs.set("exchange", exchange);
      const apiID = analysisAccountID(exchange, env);
      if (apiID) qs.set(analysisAccountParams[exchange], apiID);
      try {
        const result = await api("/tvbot/analysis/trades?" + qs.toString());
        if (sequence !== analysisLoadSequence || requestSequence !== analysisTradeLoadSequence) return;
        state.analysis = result;
        state.analysisError = "";
        state.analysisFills = [];
        state.analysisTradePage = Number(result.page || requestedPage);
        renderAnalysis();
        if (result.sync_state === "syncing") {
          analysisTradeSyncTimer = window.setTimeout(() => {
            analysisTradeSyncTimer = null;
            loadAnalysisTradesPage(requestedPage, sequence).catch((err) => {
              state.analysisError = err.message;
              renderAnalysisTradeHistory(err.message);
            });
          }, 5000);
        }
      } catch (err) {
        if (sequence === analysisLoadSequence && requestSequence === analysisTradeLoadSequence) throw err;
      }
    }

    async function loadHistoryOrders(refresh) {
      try {
        await loadExchangeOrders(!!refresh);
        queueExchangeOrderSync();
      } catch (err) {
        state.exchangeOrdersLoaded = false;
        state.exchangeOrders = [];
        state.exchangeOrdersTotal = 0;
        state.exchangeOrdersError = err.message;
        renderExchangeOrders();
        throw err;
      }
    }

    async function loadExchangeOrders(resetPage) {
      if (resetPage) state.exchangeOrdersPage = 1;
      const qs = new URLSearchParams({
        limit: String(exchangeOrderPageSize),
        offset: String(Math.max(0, state.exchangeOrdersPage - 1) * exchangeOrderPageSize)
      });
      if (state.exchangeOrderStatus) qs.set("status", state.exchangeOrderStatus);
      if (state.exchangeOrderSearch) qs.set("q", state.exchangeOrderSearch);
      const result = await api("/tvbot/exchange-orders?" + qs.toString());
      state.exchangeOrders = Array.isArray(result.orders) ? result.orders : [];
      state.exchangeOrdersTotal = Number(result.total || 0);
      state.exchangeOrderTarget = result.target || null;
      state.exchangeOrderSync = result.sync || null;
      state.exchangeOrdersError = result.target_error || "";
      state.exchangeOrdersLoaded = true;
      renderExchangeOrders();
      return result;
    }

    function exchangeOrderStatusText(status) {
      const value = String(status || "").trim().toLowerCase();
      const labels = {
        filled: "已成交",
        live: "未完成",
        open: "未完成",
        new: "新建",
        canceled: "已取消",
        cancelled: "已取消",
        rejected: "已拒绝",
        expired: "已过期",
        partially_filled: "部分成交",
        partially_filled_canceled: "部分成交后取消"
      };
      return labels[value] || asText(status);
    }

    function exchangeOrderStatusClass(status) {
      const value = String(status || "").trim().toLowerCase().replace(/[^a-z0-9_-]/g, "");
      return value ? "status-" + value : "";
    }

    function exchangeOrderSyncStatusText(sync) {
      if (!sync) return "尚未同步 · 自动每 15 分钟";
      const status = String(sync.status || "").toLowerCase();
      if (status === "syncing") return "同步中…";
      if (status === "failed") return (sync.last_error ? "同步失败：" + sync.last_error : "同步失败，可重试") + " · 5 分钟后重试";
      if (sync.last_success_at) return "最近同步 " + shanghaiTime(sync.last_success_at) + " · 自动每 15 分钟";
      return status === "synced" ? "已同步 · 自动每 15 分钟" : "尚未同步 · 自动每 15 分钟";
    }

    function renderExchangeOrders() {
      const rowsEl = $("exchange-order-rows");
      const statusEl = $("exchange-order-sync-status");
      const targetEl = $("exchange-order-target");
      const errorEl = $("exchange-order-error");
      const pageInfo = $("exchange-order-page-info");
      const prev = $("exchange-order-prev");
      const next = $("exchange-order-next");
      if (!rowsEl) return;
      const target = state.exchangeOrderTarget || {};
      if (targetEl) {
        targetEl.textContent = target.exchange
          ? exchangeLabel(target.exchange) + " / " + asText(target.api_id) + " / " + asText(target.trade_env)
          : "未配置目标交易账户";
      }
      if (statusEl) statusEl.textContent = exchangeOrderSyncStatusText(state.exchangeOrderSync);
      if (errorEl) errorEl.textContent = state.exchangeOrdersError || "";
      const rows = Array.isArray(state.exchangeOrders) ? state.exchangeOrders : [];
      rowsEl.innerHTML = rows.map((row) => {
        const status = String(row && row.status || "").trim();
        const statusClass = exchangeOrderStatusClass(status);
        const cell = (value, className) => '<td' + (className ? ' class="' + escapeHTML(className) + '"' : "") + '>' + escapeHTML(asText(value)) + '</td>';
        return "<tr>" +
          cell(row.created_at ? shanghaiTime(row.created_at) : "-", "time") +
          cell(exchangeLabel(row.exchange)) +
          cell(row.trade_env) +
          cell(row.inst_id) +
          cell(row.remote_order_id, "order-id") +
          cell(row.client_order_id, "order-id") +
          cell(row.side) +
          cell(exchangeOrderStatusText(status), statusClass) +
          cell(row.order_type) +
          cell(formatCachedSymbolPrice(row.exchange, row.inst_id, row.price)) +
          cell(formatCachedSymbolPrice(row.exchange, row.inst_id, row.average_price)) +
          cell(formatCachedSymbolQuantity(row.exchange, row.inst_id, row.original_qty)) +
          cell(formatCachedSymbolQuantity(row.exchange, row.inst_id, row.executed_qty)) +
          cell(formatCachedSymbolQuantity(row.exchange, row.inst_id, row.remaining_qty)) +
          "</tr>";
      }).join("") || '<tr><td colspan="14" class="muted">' + escapeHTML(state.exchangeOrdersError || "暂无交易所历史订单") + "</td></tr>";
      const totalPages = state.exchangeOrdersTotal ? Math.ceil(state.exchangeOrdersTotal / exchangeOrderPageSize) : 0;
      if (pageInfo) pageInfo.textContent = totalPages ? "第 " + state.exchangeOrdersPage + " / " + totalPages + " 页，共 " + state.exchangeOrdersTotal + " 条" : "暂无数据";
      if (prev) prev.disabled = state.exchangeOrdersPage <= 1;
      if (next) next.disabled = !totalPages || state.exchangeOrdersPage >= totalPages;
    }

    function setExchangeOrderSyncButtonState(button, saving) {
      if (!button) return;
      if (saving) {
        button.disabled = true;
        button.classList.add("is-saving");
        button.setAttribute("aria-busy", "true");
        button.textContent = "同步中…";
        return;
      }
      button.disabled = false;
      button.classList.remove("is-saving");
      button.removeAttribute("aria-busy");
      button.textContent = "同步交易所订单";
    }

    async function triggerExchangeOrderSync(button, quiet) {
      setExchangeOrderSyncButtonState(button, true);
      try {
        const result = await api("/tvbot/exchange-orders/sync", { method: "POST" });
        state.exchangeOrderSync = result && result.status ? result.status : state.exchangeOrderSync;
        renderExchangeOrders();
        for (let i = 0; i < 4; i++) {
          await new Promise((resolve) => window.setTimeout(resolve, 1200));
          const current = await loadExchangeOrders(false);
          if (!current.sync || current.sync.status !== "syncing") break;
        }
        if (!quiet) toast("交易所历史订单同步已触发");
      } finally {
        setExchangeOrderSyncButtonState(button, false);
      }
    }

    let exchangeOrderAutoSyncAt = 0;
    let exchangeOrderAutoSyncBusy = false;
    const exchangeOrderSyncIntervalMs = 15 * 60 * 1000;
    const exchangeOrderSyncRetryIntervalMs = 5 * 60 * 1000;
    function exchangeOrderSyncIsDue(sync) {
      if (!sync) return true;
      const status = String(sync.status || "").toLowerCase();
      if (status === "syncing") return false;
      const lastActivity = status === "failed"
        ? (sync.last_attempted_at || sync.last_success_at)
        : (sync.last_success_at || sync.last_attempted_at);
      if (!lastActivity) return true;
      const timestamp = Date.parse(lastActivity);
      const interval = status === "failed" ? exchangeOrderSyncRetryIntervalMs : exchangeOrderSyncIntervalMs;
      return !Number.isFinite(timestamp) || Date.now() - timestamp >= interval;
    }

    function queueExchangeOrderSync() {
      const now = Date.now();
      if (!exchangeOrderSyncIsDue(state.exchangeOrderSync) || exchangeOrderAutoSyncBusy || now - exchangeOrderAutoSyncAt < exchangeOrderSyncRetryIntervalMs) return;
      exchangeOrderAutoSyncAt = now;
      exchangeOrderAutoSyncBusy = true;
      triggerExchangeOrderSync(null, true).catch((err) => {
        state.exchangeOrdersError = err.message;
        renderExchangeOrders();
      }).finally(() => {
        exchangeOrderAutoSyncBusy = false;
      });
    }

    function changeExchangeOrderPage(delta) {
      const totalPages = state.exchangeOrdersTotal ? Math.ceil(state.exchangeOrdersTotal / exchangeOrderPageSize) : 1;
      state.exchangeOrdersPage = Math.min(Math.max(1, state.exchangeOrdersPage + delta), totalPages);
      loadExchangeOrders(false).catch((err) => {
        state.exchangeOrdersError = err.message;
        renderExchangeOrders();
      });
    }

    async function loadAnalysisPositions(forceRefresh) {
      const exchanges = configuredExchangesForCurrentEnvironment();
      if (!forceRefresh && exchanges.length === 1) {
        const cached = readLocalPositionSnapshot(exchanges[0]);
        if (cached) {
          const snapshot = positionSnapshot([cached]);
          state.analysisPositions = snapshot;
          state.analysisPositionsError = "";
          syncActivePositionSnapshot(snapshot);
          return;
        }
      }
      const refreshRemote = !!forceRefresh || state.positionSnapshotExpired;
      state.positionSnapshotExpired = false;
      const results = await Promise.all(exchanges.map((exchange) => loadPositionExchange(exchange, refreshRemote)));
      results.forEach((result) => {
        if (result && result.ok) saveLocalPositionSnapshot(result);
      });
      const snapshot = positionSnapshot(results);
      if (results.some((result) => result && result.ok) || !state.analysisPositions) {
        state.analysisPositions = snapshot;
        syncActivePositionSnapshot(snapshot);
      }
      state.analysisPositionsError = combinedErrors(results);
    }

    async function loadPositions(forceRefresh, syncMessageOverride) {
      if (!forceRefresh && loadLocalPositionSnapshot()) return { source: "local" };
      if (forceRefresh) positionSnapshotRevalidationStarted = true;
      if (positionRemoteLoadPromise) {
        if (!forceRefresh || positionRemoteLoadForce) return positionRemoteLoadPromise;
        if (positionRemoteLoadController) positionRemoteLoadController.abort();
        positionLoadSequence++;
        positionRemoteLoadPromise = null;
        positionRemoteLoadController = null;
        positionRemoteLoadForce = false;
      }
      const requestSequence = positionLoadSequence;
      const exchange = activeExchange();
      const refreshRemote = !!forceRefresh || state.positionSnapshotExpired;
      const syncMessage = syncMessageOverride || (!forceRefresh && state.positionSnapshotExpired
        ? "持仓信息超过1分钟，正在重新同步"
        : "持仓同步中");
      state.positionSnapshotExpired = false;
      setPositionSyncStatus("syncing", syncMessage);
      if (state.positions) renderPositions();
      const controller = new AbortController();
      const task = (async () => {
        try {
          const results = await Promise.all([loadPositionExchange(exchange, refreshRemote, controller.signal)]);
          const remoteResult = results[0];
          if (requestSequence !== positionLoadSequence) {
            return { source: "remote", ignored: true, result: remoteResult };
          }
          const status = positionSyncStatusForResult(remoteResult);
          setPositionSyncStatus(status.status, status.message);
          if (remoteResult && remoteResult.ok) {
            saveLocalPositionSnapshot(remoteResult);
            const snapshot = positionSnapshot(results);
            state.positions = snapshot;
            syncAnalysisPositionSnapshot(snapshot);
            state.positionsError = combinedErrors(results);
          } else {
            state.positionsError = combinedErrors(results);
            if (!state.positions) {
              const snapshot = positionSnapshot(results);
              state.positions = snapshot;
              syncAnalysisPositionSnapshot(snapshot);
            }
          }
          renderPositions();
          return { source: "remote", ok: !!(remoteResult && remoteResult.ok), result: remoteResult };
        } catch (err) {
          if (requestSequence === positionLoadSequence) {
            const status = positionSyncStatusForResult(null);
            setPositionSyncStatus(status.status, status.message);
          }
          throw err;
        }
      })();
      positionRemoteLoadPromise = task;
      positionRemoteLoadController = controller;
      positionRemoteLoadForce = !!refreshRemote;
      try {
        return await task;
      } finally {
        if (positionRemoteLoadPromise === task) {
          positionRemoteLoadPromise = null;
          positionRemoteLoadController = null;
          positionRemoteLoadForce = false;
        }
      }
    }

    function positionSnapshotStorageID(exchange) {
      const env = positionEnvironment();
      const apiID = activeAPIID(exchange, env) || "default";
      return [env, normalizeExchange(exchange), apiID].map((value) => encodeURIComponent(String(value || ""))).join(":");
    }

    function readLocalPositionSnapshot(exchange) {
      const storageKey = positionSnapshotStorageKey + ":" + positionSnapshotStorageID(exchange);
      state.positionSnapshotExpired = false;
      try {
        const raw = window.localStorage.getItem(storageKey);
        if (!raw) return null;
        const payload = JSON.parse(raw);
        const cachedAt = new Date(payload && payload.cached_at ? payload.cached_at : "").getTime();
        const result = payload && payload.result;
        const age = Date.now() - cachedAt;
        if (!result || !Array.isArray(result.positions) || !Number.isFinite(cachedAt) || age < 0 || age > positionSnapshotMaxAgeMs) {
          window.localStorage.removeItem(storageKey);
          state.positionSnapshotExpired = !!raw;
          return null;
        }
        return Object.assign({}, result, {
          exchange: normalizeExchange(result.exchange || exchange),
          local_snapshot: true,
          local_snapshot_at: new Date(cachedAt).toISOString(),
          stale: false
        });
      } catch (_) {
        try {
          window.localStorage.removeItem(storageKey);
          state.positionSnapshotExpired = true;
        } catch (_) {}
        return null;
      }
    }

    function saveLocalPositionSnapshot(result) {
      if (!result || !result.ok || !Array.isArray(result.positions)) return;
      try {
        window.localStorage.setItem(
          positionSnapshotStorageKey + ":" + positionSnapshotStorageID(result.exchange || activeExchange()),
          JSON.stringify({ version: 1, cached_at: new Date().toISOString(), result: result })
        );
        state.positionSnapshotExpired = false;
      } catch (_) {}
    }

    function loadLocalPositionSnapshot() {
      const result = readLocalPositionSnapshot(activeExchange());
      if (!result) return false;
      const snapshot = positionSnapshot([result]);
      state.positions = snapshot;
      state.positionsError = "";
      state.positionSyncFailureCount = 0;
      state.positionSyncStableStatus = "cached";
      setPositionSyncStatus("cached", "持仓本地快照（未满1分钟）");
      syncAnalysisPositionSnapshot(snapshot);
      renderPositions();
      return true;
    }

    function positionSnapshot(results) {
      const exchanges = [];
      const rows = [];
      (Array.isArray(results) ? results : []).forEach((result) => {
        const exchange = normalizeExchange(result && result.exchange);
        const apiID = result && result.api_id || "";
        const exchangeRows = (Array.isArray(result && result.positions) ? result.positions : []).map((row) => {
          const view = Object.assign({}, row, { _exchange: exchange, _api_id: apiID });
          rememberSymbolPrecision(exchange, view);
          rows.push(view);
          return view;
        });
        exchanges.push(Object.assign({}, result, { exchange, positions: exchangeRows }));
      });
      return {
        ok: exchanges.some((result) => result.ok),
        count: rows.length,
        refreshed_at: combinedRefreshedAt(exchanges),
        exchanges,
        positions: rows
      };
    }

    function syncActivePositionSnapshot(snapshot) {
      if (!snapshot || !Array.isArray(snapshot.exchanges)) return;
      const exchange = activeExchange();
      const result = snapshot.exchanges.find((item) => normalizeExchange(item && item.exchange) === exchange);
      if (!result) return;
      state.positions = positionSnapshot([result]);
    }

    function syncAnalysisPositionSnapshot(snapshot) {
      if (!snapshot || !Array.isArray(snapshot.exchanges) || !state.analysisPositions) return;
      const exchange = activeExchange();
      const result = snapshot.exchanges.find((item) => normalizeExchange(item && item.exchange) === exchange);
      if (!result) return;
      const exchanges = state.analysisPositions.exchanges.slice();
      const index = exchanges.findIndex((item) => normalizeExchange(item && item.exchange) === exchange);
      if (index < 0) return;
      exchanges[index] = result;
      state.analysisPositions = positionSnapshot(exchanges);
    }

    async function loadPendingOrders(forceRefresh) {
      if (pendingOrdersLoad) {
        if (!forceRefresh) return pendingOrdersLoad.promise;
        pendingOrdersLoad.controller.abort();
      }
      const requestSequence = ++pendingOrdersLoadSequence;
      const controller = new AbortController();
      state.pendingOrdersLoading = true;
      renderPendingOrders();
      const task = (async () => {
        const results = await Promise.all([loadPendingOrdersExchange(activeExchange(), !!forceRefresh, controller.signal)]);
        if (requestSequence !== pendingOrdersLoadSequence) return state.pendingOrders;
        if (results.some((result) => !result.ok) && state.pendingOrders && state.pendingOrders.ok) {
          state.pendingOrdersError = combinedErrors(results);
          return state.pendingOrders;
        }
        const rows = [];
        const algoRows = [];
        let normalCount = 0;
        let algoCount = 0;
        results.forEach((result) => {
          const exchange = normalizeExchange(result.exchange);
          const apiID = result.api_id || "";
          (Array.isArray(result.orders) ? result.orders : []).forEach((row) => {
            const view = Object.assign({}, row, { _exchange: exchange, _api_id: apiID });
            rememberSymbolPrecision(exchange, view);
            rows.push(view);
          });
          (Array.isArray(result.algo_orders) ? result.algo_orders : []).forEach((row) => {
            const view = Object.assign({}, row, { _exchange: exchange, _api_id: apiID });
            rememberSymbolPrecision(exchange, view);
            algoRows.push(view);
          });
          normalCount += pendingOrderNormalCount(result);
          algoCount += pendingOrderAlgoCount(result);
        });
        const mergedRows = mergeLocalPendingLimitCloseOrders(rows);
        const localCount = Math.max(0, mergedRows.length - rows.length);
        state.pendingOrders = {
          ok: results.some((result) => result.ok),
          count: normalCount + localCount,
          normal_count: normalCount + localCount,
          algo_count: algoCount,
          total_count: normalCount + algoCount + localCount,
          local_pending_count: localCount,
          refreshed_at: combinedRefreshedAt(results),
          stale: results.some((result) => result.stale),
          warning: results.map((result) => result.warning).filter(Boolean).join(" / "),
          exchanges: results,
          orders: mergedRows,
          algo_orders: algoRows
        };
        state.pendingOrdersError = combinedErrors(results);
        return state.pendingOrders;
      })();
      pendingOrdersLoad = { promise: task, controller };
      try {
        await task;
      } catch (err) {
        if (requestSequence === pendingOrdersLoadSequence && !controller.signal.aborted) state.pendingOrdersError = err.message;
      } finally {
        if (requestSequence === pendingOrdersLoadSequence) {
          state.pendingOrdersLoading = false;
          pendingOrdersLoad = null;
          renderPendingOrders();
        }
      }
      return state.pendingOrders;
    }

    async function loadPositionExchange(exchange, forceRefresh, signal, accountID, env) {
      const qs = new URLSearchParams({ inst_type: "SWAP", exchange });
      const requestedEnv = env || requestedPositionEnvironment();
      const apiID = accountID === undefined ? activeAPIID(exchange, positionEnvironment()) : accountID;
      if (apiID) qs.set("api_id", apiID);
      if (requestedEnv) qs.set("env", requestedEnv);
      if (forceRefresh) qs.set("refresh", "true");
      try {
        const result = await api("/tvbot/positions?" + qs.toString(), { timeoutMs: positionPageRequestTimeoutMs, signal });
        result.exchange = normalizeExchange(result.exchange || exchange);
        return result;
      } catch (err) {
        return positionExchangeError(exchange, err);
      }
    }

    async function loadPendingOrdersExchange(exchange, forceRefresh, signal) {
      const qs = new URLSearchParams({ inst_type: "SWAP", exchange });
      const requestedEnv = requestedPositionEnvironment();
      const apiID = activeAPIID(exchange, positionEnvironment());
      if (apiID) qs.set("api_id", apiID);
      if (requestedEnv) qs.set("env", requestedEnv);
      if (forceRefresh) qs.set("refresh", "true");
      try {
        const result = await api("/tvbot/pending-orders?" + qs.toString(), { timeoutMs: positionPageRequestTimeoutMs, signal });
        result.exchange = normalizeExchange(result.exchange || exchange);
        return result;
      } catch (err) {
        const result = positionExchangeError(exchange, err);
        result.orders = [];
        result.algo_orders = [];
        result.normal_count = 0;
        result.algo_count = 0;
        result.total_count = 0;
        return result;
      }
    }

    function positionExchangeError(exchange, err) {
      return {
        ok: false,
        exchange: normalizeExchange(exchange),
        api_id: "",
        count: 0,
        normal_count: 0,
        algo_count: 0,
        total_count: 0,
        refreshed_at: "",
        positions: [],
        error: err && err.message ? err.message : String(err || "读取失败")
      };
    }

    function combinedErrors(results) {
      return results
        .filter((result) => result && result.error)
        .map((result) => exchangeLabel(result.exchange) + ": " + result.error)
        .join(" / ");
    }

    function combinedRefreshedAt(results) {
      return results.reduce((latest, result) => {
        const value = result && result.refreshed_at ? new Date(result.refreshed_at).getTime() : 0;
        if (!Number.isFinite(value) || value <= 0) return latest;
        return value > latest ? value : latest;
      }, 0);
    }

    function combinedStatusText(response) {
      const exchanges = response && Array.isArray(response.exchanges) ? response.exchanges : [];
      if (exchanges.length === 0) return "-";
      return exchanges.map((result) => {
        const label = exchangeLabel(result.exchange);
        if (result && result.refreshed_at) {
          const source = result.local_snapshot ? "本地快照 " : "";
          const syncing = result.local_snapshot && state.positionSync && state.positionSync.status === "syncing";
          const suffix = syncing ? "（正在后台同步）" : (result.stale ? "（最近成功快照）" : "");
          return label + " " + source + shanghaiTime(result.refreshed_at) + suffix;
        }
        if (result && result.error) return label + " 失败";
        return label + " -";
      }).join(" / ");
    }

    function pendingOrderCountValue(result, key, fallback) {
      const value = Number(result && result[key]);
      if (Number.isFinite(value)) return Math.max(0, Math.trunc(value));
      return Math.max(0, Math.trunc(Number(fallback || 0)));
    }

    function pendingOrderNormalCount(result) {
      const orderCount = Array.isArray(result && result.orders) ? result.orders.length : 0;
      return pendingOrderCountValue(result, "normal_count", pendingOrderCountValue(result, "count", orderCount));
    }

    function pendingOrderAlgoCount(result) {
      const orderCount = Array.isArray(result && result.algo_orders) ? result.algo_orders.length : 0;
      return pendingOrderCountValue(result, "algo_count", orderCount);
    }

    function pendingOrdersSummaryText(response) {
      const exchanges = response && Array.isArray(response.exchanges) ? response.exchanges : [];
      if (exchanges.length === 0) return "-";
      const summary = [activeExchange()].map((exchange) => {
        const result = exchanges.find((item) => normalizeExchange(item && item.exchange) === exchange);
        const localCount = exchange === activeExchange() ? pendingOrderCountValue(response, "local_pending_count", 0) : 0;
        const label = exchangeLabel(exchange);
        if (!result) return label + " -";
        if (!result.ok || result.error) return label + " 失败";
        if (exchange === "okx") return "OKX 普通单 " + (pendingOrderNormalCount(result) + localCount) + " / 算法订单 " + pendingOrderAlgoCount(result);
        if (exchange === "binance") return "Binance 普通单 " + (pendingOrderNormalCount(result) + localCount) + " / 算法单 " + pendingOrderAlgoCount(result);
        return label + " 普通单 " + (pendingOrderNormalCount(result) + localCount) + " / 算法单 " + pendingOrderAlgoCount(result);
      }).join(" . ");
      if (response && response.stale && response.warning) return summary + " · " + response.warning;
      return summary;
    }

    function pendingOrderGroupCount(group) {
      const response = state.pendingOrders || {};
      if (group === "algo") return pendingOrderCountValue(response, "algo_count", Array.isArray(response.algo_orders) ? response.algo_orders.length : 0);
      return pendingOrderCountValue(response, "normal_count", Array.isArray(response.orders) ? response.orders.length : 0);
    }

    function updatePendingOrderGroupButtons() {
      document.querySelectorAll("[data-pending-order-group]").forEach((button) => {
        const group = button.dataset.pendingOrderGroup === "algo" ? "algo" : "normal";
        button.setAttribute("aria-selected", state.pendingOrderGroup === group ? "true" : "false");
        button.textContent = (group === "algo" ? "算法订单" : "基础订单") + " (" + pendingOrderGroupCount(group) + ")";
      });
    }

    function pendingOrderDisplayRows() {
      if (!state.pendingOrders) return [];
      if (state.pendingOrderGroup === "algo") {
        return Array.isArray(state.pendingOrders.algo_orders) ? state.pendingOrders.algo_orders : [];
      }
      return Array.isArray(state.pendingOrders.orders) ? state.pendingOrders.orders : [];
    }

    async function loadPositionView(forceRefresh) {
      const positionTask = loadPositions(!!forceRefresh);
      loadPendingOrders(!!forceRefresh).catch((err) => {
        state.pendingOrdersError = err.message;
        renderPendingOrders();
      });
      if (forceRefresh || !state.balanceOverview) {
        loadBalanceOverview(!!forceRefresh, 0).catch((err) => {
          state.balanceOverviewError = err.message;
          renderBalanceOverview();
        });
      }
      const result = await positionTask;
      renderPositions();
      if (!forceRefresh && result && result.source === "local") {
        revalidatePositionSnapshotInBackground();
      }
      return result;
    }

    function revalidatePositionSnapshotInBackground() {
      if (positionSnapshotRevalidationStarted) return;
      positionSnapshotRevalidationStarted = true;
      loadPositions(true, "本地快照，正在后台同步").catch((err) => toast(err.message));
    }

    async function refreshPositionView() {
      const button = $("refresh-positions");
      if (button) {
        button.setAttribute("aria-busy", "true");
        button.disabled = true;
      }
      try {
        const result = await loadPositionView(true);
        toast(result && result.ok === false ? "持仓同步失败；余额和挂单仍在后台更新" : "持仓已刷新；余额和挂单在后台更新");
      } finally {
        if (button) {
          button.removeAttribute("aria-busy");
          button.disabled = false;
        }
      }
    }

    async function loadSymbols(showLoading) {
      if (showLoading) {
        $("symbol-rows").innerHTML = '<tr><td colspan="' + tableColumnCount("symbols") + '" class="muted">载入中...</td></tr>';
      }
      try {
        state.symbols = await api("/tvbot/symbols");
        state.symbolsError = "";
      } catch (err) {
        state.symbols = null;
        state.symbolsError = err.message;
        renderSymbols();
        renderTemplateCoinpairs();
        throw err;
      }
      renderSymbols();
      renderTemplateCoinpairs();
    }

    async function syncSymbols(showLoading) {
      if (showLoading) {
        $("symbol-rows").innerHTML = '<tr><td colspan="' + tableColumnCount("symbols") + '" class="muted">同步中...</td></tr>';
      }
      try {
        state.symbols = await api("/tvbot/symbols", { method: "POST" });
        state.symbolsError = "";
      } catch (err) {
        state.symbolsError = err.message;
        renderSymbols();
        renderTemplateCoinpairs();
        throw err;
      }
      renderSymbols();
      renderTemplateCoinpairs();
    }

    function updateMetrics() {
      const configLoaded = !!state.config;
      const configStatus = configLoaded ? "" : (state.configLoadError ? "读取失败" : "读取中…");
      const trading = state.config && state.config.trading ? state.config.trading : {};
      $("metric-env").textContent = configLoaded ? tradeEnvironmentLabel(trading.env) : configStatus;
      $("metric-api-keys").textContent = configuredAPIExchangeSummary();
      $("metric-api-keys").title = ["binance", "gate"].map((exchange) => {
        const status = apiKeyStatusForEnv(exchange, state.apiKeyEnv);
        return status && status.error && status.error_code !== "not_configured" ? exchangeLabel(exchange) + ": " + status.error : "";
      }).filter(Boolean).join("\n");
      $("metric-env").title = configLoaded ? "" : state.configLoadError;
      const metricAmountLabel = $("metric-amount-label");
      const metricAmount = $("metric-amount");
      if (!configLoaded) {
        if (metricAmountLabel) metricAmountLabel.textContent = "下单金额";
        metricAmount.textContent = configStatus;
      } else if (orderAmountMode(trading) === "equity_pct") {
        const rawPct = Number(trading.order_amount_pct || 10);
        const pct = Number.isFinite(rawPct) && rawPct > 0 ? rawPct : 10;
        const pctLabel = pct.toLocaleString("zh-CN", { minimumFractionDigits: 0, maximumFractionDigits: 2 }) + "%";
        if (metricAmountLabel) metricAmountLabel.textContent = "权益" + pctLabel;
        const overviewEnv = state.balanceOverview && state.balanceOverview.env;
        if ((!state.balanceOverview || (overviewEnv && normalizeTradeEnvironment(overviewEnv) !== positionEnvironment())) && !state.balanceOverviewLoading) {
          loadBalanceOverview(false).catch(() => {});
        }
        const overviewMatchesEnv = !overviewEnv || normalizeTradeEnvironment(overviewEnv) === positionEnvironment();
        const balanceItem = overviewMatchesEnv ? balanceOverviewExchange(activeExchange()) : null;
        const equity = Number(balanceItem && balanceItem.balance && balanceItem.balance.total_eq);
        metricAmount.textContent = Number.isFinite(equity) && equity > 0
          ? "估算 " + formatUSDTLabel(equity * pct / 100)
          : (state.balanceOverviewLoading ? "读取权益中…" : (state.balanceOverviewError ? "暂不可估算" : "暂无权益数据"));
      } else {
        if (metricAmountLabel) metricAmountLabel.textContent = "固定下单金额";
        metricAmount.textContent = formatUSDTLabel(trading.order_amount_usdt);
      }
      $("metric-amount").title = configLoaded ? "" : state.configLoadError;
      $("metric-orders").textContent = Number.isFinite(Number(state.ordersTotal)) ? String(Number(state.ordersTotal || 0)) : (state.orders ? state.orders.length : "-");
    }

    function positionMonitorConfig() {
      const trading = state.config && state.config.trading ? state.config.trading : {};
      const monitor = trading.position_monitor || {};
      return {
        enabled: monitor.enabled !== false,
        poll_interval_seconds: Number(monitor.poll_interval_seconds || 60),
        take_profit_pct: Number(monitor.take_profit_pct || 5),
        stop_loss_pct: Number(monitor.stop_loss_pct || 8),
        min_holding_minutes: Math.max(15, Number(monitor.min_holding_minutes || 15)),
        stop_loss_min_holding_minutes: Number(monitor.stop_loss_min_holding_minutes || 30),
        low_margin_close_enabled: !!monitor.low_margin_close_enabled,
        low_margin_threshold_usdt: Number(monitor.low_margin_threshold_usdt || 50),
        low_margin_holding_hours: Number(monitor.low_margin_holding_hours || 1),
        daily_close_enabled: monitor.daily_close_enabled !== false,
        daily_close_time: String(monitor.daily_close_time || "06:00")
      };
    }

    function dailyCloseAttemptTimes(value) {
      const raw = String(value || "06:00");
      const match = /^([01]\d|2[0-3]):([0-5]\d)$/.exec(raw);
      if (!match) return raw;
      const configuredMinutes = Number(match[1]) * 60 + Number(match[2]);
      const formatMinutes = (minutes) => {
        const normalized = (minutes + 1440) % 1440;
        return String(Math.floor(normalized / 60)).padStart(2, "0") + ":" + String(normalized % 60).padStart(2, "0");
      };
      return [configuredMinutes - 8, configuredMinutes, configuredMinutes + 7].map(formatMinutes).join(" / ");
    }

    function renderPositionMonitor() {
      if (!$("position-monitor-interval")) return;
      const monitor = positionMonitorConfig();
      $("position-monitor-enabled").checked = !!monitor.enabled;
      $("position-monitor-interval").value = monitor.poll_interval_seconds || 60;
      $("position-monitor-tp").value = monitor.take_profit_pct || 5;
      $("position-monitor-sl").value = monitor.stop_loss_pct || 8;
      $("position-monitor-min-minutes").value = monitor.min_holding_minutes || 15;
      $("position-monitor-low-margin-enabled").checked = !!monitor.low_margin_close_enabled;
      $("position-monitor-low-margin-threshold").value = monitor.low_margin_threshold_usdt || 50;
      $("position-monitor-low-margin-hours").value = monitor.low_margin_holding_hours || 1;
      $("position-monitor-daily-enabled").checked = !!monitor.daily_close_enabled;
      $("position-monitor-daily-time").value = monitor.daily_close_time || "06:00";
      const activeExchanges = state.exchangeAvailabilityReady
        ? configuredExchangesForCurrentEnvironment().map(exchangeLabel).join("、")
        : "读取中";
      $("position-monitor-active-exchanges").textContent = "当前租户启用交易所：" + (activeExchanges || "无");
      const dailyLabel = monitor.daily_close_enabled
        ? " / 每日 " + dailyCloseAttemptTimes(monitor.daily_close_time) + " 中国时间平仓（含低于保证金阈值仓位）"
        : " / 每日定时平仓关闭";
      $("position-monitor-status").textContent = (monitor.enabled ? "已启用" : "已关闭") +
        " / " + asText(monitor.poll_interval_seconds || 60) + "s" +
        " / 自动平仓最短" + asText(monitor.min_holding_minutes || 15) + "分钟" +
        " / 自动止盈" + asText(monitor.take_profit_pct || 5) + "% / 自动止损" + asText(monitor.stop_loss_pct || 8) + "% / 原生保护单禁用" +
        " / 低保证金" + (monitor.low_margin_close_enabled ? " <" + formatUSDTLabel(monitor.low_margin_threshold_usdt || 50) + " / " + asText(monitor.low_margin_holding_hours || 1) + "h" : "关闭") + dailyLabel;
    }

    function renderDashboard() {
      if (!state.config) return;
      renderGlobalExchangeSwitch();
      updateDashboardBalanceWindowButtons();
      renderBalanceOverview();
      renderDashboardOrderStats();
    }

    function dashboardAnalysisExchangeSummary(exchange) {
      const summaries = state.dashboardAnalysis && Array.isArray(state.dashboardAnalysis.exchange_summaries)
        ? state.dashboardAnalysis.exchange_summaries : [];
      const found = summaries.find((row) => normalizeExchange(row.exchange) === normalizeExchange(exchange));
      return found || { exchange: normalizeExchange(exchange), trade_count: 0, wins: 0, losses: 0, net_pnl: 0, fees: 0, turnover: 0, win_rate: 0, profit_factor: 0, payoff_ratio: 0 };
    }

    function renderDashboardOrderStats() {
      ["binance", "gate"].forEach((exchange) => {
        const prefix = "overview-" + exchange;
        const status = $(prefix + "-order-stats-status");
        const fields = ["net-pnl", "win-rate", "profit-factor", "payoff-ratio", "trades", "turnover", "fees", "position-count", "position-upl"];
        if (!state.dashboardAnalysis) {
          const positionSummary = analysisPositionSummary(exchange);
          fields.forEach((field) => {
            const element = $(prefix + "-" + field);
            if (element) {
              if (field === "position-count") {
                element.textContent = positionSummary.ready ? asText(positionSummary.count) : "-";
              } else if (field === "position-upl") {
                element.textContent = positionSummary.ready ? formatUSDTAmount(positionSummary.upl) : "-";
              } else {
                element.textContent = "-";
              }
              if (field === "position-upl") element.className = "value";
            }
          });
          if (status) status.textContent = state.dashboardAnalysisError || "-";
          return;
        }
        const summary = dashboardAnalysisExchangeSummary(exchange);
        const positionSummary = analysisPositionSummary(exchange);
        const values = {
          "net-pnl": formatUSDTAmount(summary.net_pnl),
          "win-rate": formatPct(summary.win_rate),
          "profit-factor": formatFactor(summary),
          "payoff-ratio": formatNumber(summary.payoff_ratio),
          trades: asText(summary.trade_count || 0),
          turnover: formatUSDTAmount(summary.turnover),
          fees: formatUSDTAmount(summary.fees),
          "position-count": positionSummary.ready ? asText(positionSummary.count) : "-",
          "position-upl": positionSummary.ready ? formatUSDTAmount(positionSummary.upl) : "-"
        };
        Object.entries(values).forEach(([field, value]) => {
          const element = $(prefix + "-" + field);
          if (!element) return;
          element.textContent = value;
          if (field === "position-upl") {
            element.className = ["value", positionSummary.ready ? signedToneClass(positionSummary.upl) : ""].filter(Boolean).join(" ");
          }
        });
        if (status) status.textContent = state.dashboardAnalysis.cache && state.dashboardAnalysis.cache.stale ? "缓存数据" : "已更新";
      });
    }

    function renderSystem() {
      if (!state.config) return;
      const t = state.config.trading || {};
      const fillMonitor = t.fill_monitor || {};
      const fillMonitorExchanges = Array.isArray(fillMonitor.exchange) ? fillMonitor.exchange.join(", ") : "binance";
      const autoReentry = t.auto_reentry || {};
      const positionMonitor = positionMonitorConfig();
      const positionMonitorExchanges = configuredExchangesForCurrentEnvironment().map(exchangeLabel).join(", ");
      const rows = [
        ["服务地址", state.config.server ? state.config.server.addr : "-"],
        ["数据文件", state.config.data_file],
        ["SQLite 数据库", state.config.database_file],
        ["Binance Base URL", t.binance_base_url],
        ["Binance Demo Base URL", t.binance_demo_base_url],
        ["Gate Base URL", t.gate_base_url],
        ["Gate Demo Base URL", t.gate_demo_base_url],
        ["交易环境", tradeEnvironmentLabel(t.env)],
        ["实盘开关", t.allow_live_trading ? "enabled" : "disabled"],
        ["保证金模式", marginModeLabel(t.default_margin_mode)],
        ["持仓模式", positionModeLabel(t.position_mode)],
        ["信号有效秒数", t.signal_ttl_seconds],
        ["忽略币对", configuredIgnoredCoinpairs().join(", ") || "未启用"],
        ["币对白名单", configuredCoinpairWhitelist().join(", ") || "未启用"],
        ["USDT 下单金额", formatUSDTAmount(t.order_amount_usdt)],
        ["杠杆", t.leverage],
        ["订单类型", orderTypeText(t.order_type || "market")],
        ["风控模式", riskText(t.risk_type)],
        ["多单限价", "当前价格 x " + asText(t.long_limit_price_multiplier)],
        ["空单限价", "当前价格 x " + asText(t.short_limit_price_multiplier)],
        ["成交监听", fillMonitor.enabled ? ("enabled / " + fillMonitorExchanges + " / " + asText(fillMonitor.poll_interval_seconds) + "s") : "disabled"],
        ["自动补回", autoReentry.enabled ? ("enabled / " + asText(autoReentry.reentry_amount_pct) + "%") : "disabled"],
        ["持仓扫描", positionMonitor.enabled && positionMonitorExchanges ? (positionMonitorExchanges + " / " + asText(positionMonitor.poll_interval_seconds) + "s / +" + asText(positionMonitor.take_profit_pct) + "% / -" + asText(positionMonitor.stop_loss_pct) + "%") : "disabled"]
      ];
      $("system-config").innerHTML = rows.map((row) => "<tr><th>" + escapeHTML(row[0]) + "</th><td>" + escapeHTML(asText(row[1])) + "</td></tr>").join("");
    }

    function renderBalanceOverview() {
      renderGlobalExchangeSwitch();
      updateDashboardBalanceWindowButtons();
      ["binance", "gate"].forEach((exchange) => {
        const item = balanceOverviewExchange(exchange);
        const prefix = "overview-" + exchange;
        const label = exchangeLabel(exchange);
        if (!item) {
          $(prefix + "-status").textContent = state.balanceOverviewLoading ? "余额同步中" : (state.balanceOverviewError || "-");
          $(prefix + "-eq").textContent = "-";
          $(prefix + "-avail").textContent = "-";
          $(prefix + "-api").textContent = "-";
          $(prefix + "-updated").textContent = "-";
          drawUSDTChart([], prefix + "-usdt-chart", "暂无 " + label + " USDT 估值数据", exchange === "binance" ? "#138a55" : (exchange === "gate" ? "#1a9b8a" : "#1f6feb"));
          return;
        }
        const balance = item.balance || {};
        const usdt = usdtBalanceDetail(balance);
        const configured = !!item.configured;
        const statusText = item.status === "non_trading"
          ? (item.error || "非交易交易所，已停用")
          : (configured ? (item.status === "ok" ? "已更新" : (item.error || item.status || "错误")) : "未配置");
        $(prefix + "-status").textContent = statusText;
        $(prefix + "-eq").textContent = usdt ? formatUSD(usdt.eq_usd || usdt.eq) : "-";
        $(prefix + "-avail").textContent = usdt ? formatUSDTLabel(usdt.avail_bal || usdt.avail_eq) : "-";
        $(prefix + "-api").textContent = item.api_id ? apiDisplayName(item.api_id, exchange, item.env) : "-";
        $(prefix + "-updated").textContent = balance.updated_at ? shanghaiTime(balance.updated_at) : (item.refreshed_at ? shanghaiTime(item.refreshed_at) : "-");
        const points = usdtBalancePoints(item.balance_points || [], balance);
        drawUSDTChart(points, prefix + "-usdt-chart", item.status === "non_trading" ? "非交易交易所，已停用" : (configured ? "暂无 " + label + " USDT 估值数据" : label + " 未配置"), exchange === "binance" ? "#138a55" : (exchange === "gate" ? "#1a9b8a" : "#1f6feb"));
      });
      renderPositionBalance();
      renderAnalysisExchangeBalances();
      updateMetrics();
    }

    function balanceOverviewExchange(exchange) {
      const rows = state.balanceOverview && Array.isArray(state.balanceOverview.exchanges) ? state.balanceOverview.exchanges : [];
      return rows.find((row) => normalizeExchange(row.exchange) === normalizeExchange(exchange)) || null;
    }

    function analysisBalanceOverviewExchange(exchange) {
      const rows = state.analysisBalanceOverview && Array.isArray(state.analysisBalanceOverview.exchanges) ? state.analysisBalanceOverview.exchanges : [];
      return rows.find((row) => normalizeExchange(row.exchange) === normalizeExchange(exchange)) || null;
    }

    function renderConfig() {
      const cfg = state.config || {};
      const trading = cfg.trading || {};
      $("cfg-addr").value = cfg.server && cfg.server.addr ? cfg.server.addr : "";
      $("cfg-data-file").value = cfg.data_file || "";
      $("cfg-database-file").value = cfg.database_file || "";
      $("cfg-binance-base-url").value = trading.binance_base_url || "";
      $("cfg-binance-demo-base-url").value = trading.binance_demo_base_url || "";
      $("cfg-gate-base-url").value = trading.gate_base_url || "";
      $("cfg-gate-demo-base-url").value = trading.gate_demo_base_url || "";
      $("cfg-env").value = trading.env || "demo";
      $("cfg-margin").value = trading.default_margin_mode || "isolated";
      $("cfg-position").value = trading.position_mode || "net";
      $("cfg-ttl").value = trading.signal_ttl_seconds || 120;
      $("cfg-live").checked = !!trading.allow_live_trading;
      renderMarketTurnoverScope();
      renderIgnoredCoinpairFilter();
      renderCoinpairWhitelist();
    }

    function renderSymbols() {
      syncSymbolExchangeSelector(ensureSelectedExchangeAvailable());
      const data = state.symbols || {};
      const binanceCatalog = data.binance || {};
      const gateCatalog = data.gate || {};
      const binanceLive = binanceCatalog.live || {};
      const binanceDemo = binanceCatalog.demo || {};
      const gateLive = gateCatalog.live || {};
      const gateDemo = gateCatalog.demo || {};
      const configured = data.symbols || {};
      const keyword = currentSymbolSearchKeyword();
      const rows = sortedSymbolRows(filteredSymbolRows());
      $("symbol-live-count").textContent = asText(symbolSetCount(binanceLive) + symbolSetCount(gateLive));
      $("symbol-demo-count").textContent = asText(symbolSetCount(binanceDemo) + symbolSetCount(gateDemo));
      $("symbol-configured-count").textContent = asText(Object.keys(configured).length);
      $("symbol-visible-count").textContent = asText(rows.length);
      renderMarketTurnoverScope();
      updateSymbolSearchControls(keyword);
      renderTableStructure("symbols");
      const errors = [];
      if (state.symbolsError) errors.push(state.symbolsError);
      collectSymbolSetErrors(errors, "Binance 实盘", binanceLive);
      collectSymbolSetErrors(errors, "Binance 模拟", binanceDemo);
      collectSymbolSetErrors(errors, "Gate 实盘", gateLive);
      collectSymbolSetErrors(errors, "Gate 模拟", gateDemo);
      $("symbol-errors").textContent = errors.join(" / ");
      const note = $("symbol-catalog-note");
      note.hidden = !gateDemoZeroTurnover();
      note.textContent = note.hidden ? "" : showGateDemoCatalog()
        ? "Gate 模拟盘近 24 小时成交额为 0，暂无可用的实盘排名。仅展示合约目录，暂停按排名开仓。"
        : "Gate 模拟盘近 24 小时成交额为 0，已按 Gate 实盘 24 小时成交额对模拟合约排名。下单仍使用模拟盘。";
      const columns = currentTableColumnDefs("symbols");
      $("symbol-rows").innerHTML = rows.map((row) => "<tr>" + columns.map((col) => col.cell(row)).join("") + "</tr>").join("") || '<tr><td colspan="' + tableColumnCount("symbols") + '" class="muted">' + escapeHTML(symbolEmptyMessage(keyword)) + '</td></tr>';
    }

    function marketTurnoverScope() {
      const trading = state.config && state.config.trading ? state.config.trading : {};
      const scope = String(trading.market_turnover_scope || "top100").trim().toLowerCase();
      return ["top5", "top10", "top20", "top50", "top100", "top200", "top500", "all"].includes(scope) ? scope : "top100";
    }

    function marketTurnoverScopeLabel(scope) {
      const labels = { top5: "成交量前 5", top10: "成交量前 10", top20: "成交量前 20", top50: "成交量前 50", top100: "成交量前 100", top200: "成交量前 200", top500: "成交量前 500", all: "全部符合条件" };
      return labels[scope] || labels.top100;
    }

    function orderTurnoverScopeLabel(scope) {
      const labels = { top5: "前 5", top10: "前 10", top20: "前 20", top50: "前 50", top100: "前 100", top200: "前 200", top500: "前 500", all: "不限排名" };
      return labels[scope] || labels.top100;
    }

    function gateDemoZeroTurnover() {
      return $("symbol-exchange")?.value === "gate" && $("symbol-env")?.value === "demo" &&
        state.symbols?.gate?.demo?.no_turnover === true;
    }

    function showGateDemoCatalog() {
      return gateDemoZeroTurnover() && !state.symbols.gate.demo.live_turnover_count;
    }

    function renderMarketTurnoverScope() {
      const scope = marketTurnoverScope();
      const select = $("symbol-turnover-scope");
      if (select && !select.disabled) select.value = scope;
      const label = $("symbol-search-label-text");
      if (label) label.textContent = showGateDemoCatalog() ? "搜索 Gate 模拟合约" :
        scope === "all" ? "搜索全部符合条件币对" : "搜索" + marketTurnoverScopeLabel(scope) + " 币对";
    }

    async function saveMarketTurnoverScope() {
      const select = $("symbol-turnover-scope");
      if (!select) return;
      const previous = marketTurnoverScope();
      const next = String(select.value || "top100");
      if (next === previous) return;
      select.disabled = true;
      try {
        state.config = await api("/tvbot/config", { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ trading: { market_turnover_scope: next } }) });
      } catch (err) {
        select.value = previous;
        throw err;
      } finally {
        select.disabled = false;
      }
      renderMarketTurnoverScope();
      $("order-turnover-scope").value = marketTurnoverScope();
      renderOrderSettingsPreview();
      await loadSymbols(true);
      toast("交易范围已保存为" + marketTurnoverScopeLabel(next));
    }

    function filteredSymbolRows() {
      const data = state.symbols || {};
      const binanceCatalog = data.binance || {};
      const gateCatalog = data.gate || {};
      const exchangeFilter = $("symbol-exchange") ? normalizeExchange($("symbol-exchange").value) : activeExchange();
      const envFilter = $("symbol-env") && $("symbol-env").value === "live" ? "live" : "demo";
      if (!exchangeSelectionAllowed(exchangeFilter)) return [];
      const terms = symbolSearchTerms(currentSymbolSearchKeyword());
      const configuredLookup = configuredSymbolMap();
      const groups = [
        { exchange: "binance", exchangeLabel: "Binance", env: "live", envLabel: "实盘", set: binanceCatalog.live || {} },
        { exchange: "binance", exchangeLabel: "Binance", env: "demo", envLabel: "模拟", set: binanceCatalog.demo || {} },
        { exchange: "gate", exchangeLabel: "Gate", env: "live", envLabel: "实盘", set: gateCatalog.live || {} },
        { exchange: "gate", exchangeLabel: "Gate", env: "demo", envLabel: "模拟", set: gateCatalog.demo || {} }
      ];
      const rows = [];
      groups.forEach((group) => {
        if (exchangeFilter !== group.exchange || envFilter !== group.env) return;
        const instruments = showGateDemoCatalog() ? group.set.instruments : group.set.top_instruments;
        if (!Array.isArray(instruments)) return;
        instruments.forEach((instrument) => {
          const configured = symbolConfiguredByLookup(instrument, configuredLookup);
          if (!symbolSearchMatches(symbolSearchFields(group, instrument, configured), terms)) return;
          rows.push({
            exchange: group.exchange,
            exchangeLabel: group.exchangeLabel,
            env: group.env,
            envLabel: group.envLabel,
            label: symbolExchangeEnvText(group),
            instrument: instrument,
            configured: configured,
            index: rows.length
          });
        });
      });
      return rows;
    }

    function initializeSymbolMarket() {
      if (state.symbolMarketInitialized) return;
      if ($("symbol-exchange")) $("symbol-exchange").value = activeExchange();
      const trading = state.config && state.config.trading ? state.config.trading : {};
      if ($("symbol-env")) $("symbol-env").value = trading.env === "live" ? "live" : "demo";
      state.symbolMarketInitialized = true;
      renderSymbols();
    }

    function currentSymbolSearchKeyword() {
      return $("symbol-search") ? $("symbol-search").value.trim() : "";
    }

    function updateSymbolSearchControls(keyword) {
      const clearButton = $("clear-symbol-search");
      if (clearButton) clearButton.disabled = !keyword;
    }

    function clearSymbolSearch() {
      const input = $("symbol-search");
      if (!input) return;
      input.value = "";
      renderSymbols();
      input.focus();
    }

    function symbolEmptyMessage(keyword) {
      if (keyword) return "没有匹配的币对";
      return state.symbolsError || "暂无币对数据";
    }

    function symbolSearchTerms(keyword) {
      return String(keyword || "").trim().toLowerCase().split(/\s+/).filter(Boolean);
    }

    function symbolSearchCompact(value) {
      return String(value || "").toLowerCase().replace(/[^a-z0-9]+/g, "");
    }

    function symbolSearchMatches(fields, terms) {
      if (!terms.length) return true;
      const raw = fields.map((value) => asText(value)).join(" ").toLowerCase();
      const compact = symbolSearchCompact(raw);
      return terms.every((term) => {
        const compactTerm = symbolSearchCompact(term);
        return raw.includes(term) || (compactTerm && compact.includes(compactTerm));
      });
    }

    function symbolSearchFields(group, instrument, configured) {
      return [
        group.exchange,
        group.exchangeLabel,
        group.env,
        group.envLabel,
        instrument.instId,
        instrument.symbol,
        instrument.baseCcy,
        instrument.baseAsset,
        instrument.quoteCcy,
        instrument.quoteAsset,
        instrument.settleCcy,
        instrument.marginAsset,
        instrument.instFamily,
        instrument.uly,
        instrument.pair,
        configured ? "本地已配置 configured" : "本地未配置 unconfigured"
      ];
    }

    function sortedSymbolRows(rows) {
      const sort = state.symbolSort || {};
      const col = symbolTableColumnDefs.find((def) => def.id === sort.column && def.sortType);
      if (!col) return rows;
      const direction = sort.direction === "desc" ? "desc" : "asc";
      return rows.slice().sort((a, b) => {
        const result = compareSymbolRows(col, a, b, direction);
        if (result !== 0) return result;
        return (a.index || 0) - (b.index || 0);
      });
    }

    function compareSymbolRows(col, a, b, direction) {
      const leftRaw = col.sortValue ? col.sortValue(a) : "";
      const rightRaw = col.sortValue ? col.sortValue(b) : "";
      if (col.sortType === "number") {
        const left = Number(leftRaw);
        const right = Number(rightRaw);
        const leftOK = Number.isFinite(left);
        const rightOK = Number.isFinite(right);
        if (leftOK && rightOK) {
          const result = left === right ? 0 : (left < right ? -1 : 1);
          return direction === "desc" ? -result : result;
        }
        if (leftOK !== rightOK) return leftOK ? -1 : 1;
        return 0;
      }
      const result = String(leftRaw || "").localeCompare(String(rightRaw || ""), "zh-CN", { numeric: true, sensitivity: "base" });
      return direction === "desc" ? -result : result;
    }

    function setSymbolSort(columnID) {
      const col = symbolTableColumnDefs.find((def) => def.id === columnID && def.sortType);
      if (!col) return;
      const current = state.symbolSort || {};
      if (current.column === columnID) {
        state.symbolSort = { column: columnID, direction: current.direction === "desc" ? "asc" : "desc" };
      } else {
        state.symbolSort = { column: columnID, direction: col.defaultSort === "desc" ? "desc" : "asc" };
      }
      renderSymbols();
    }

    function symbolSetCount(set) {
      const count = Number((set || {}).count);
      if (Number.isFinite(count)) return count;
      return Array.isArray((set || {}).instruments) ? set.instruments.length : 0;
    }

    function collectSymbolSetErrors(errors, label, set) {
      set = set || {};
      if (set.error) errors.push(label + ": " + set.error);
      if (set.ticker_error) errors.push(label + " ticker: " + set.ticker_error);
    }

    function symbolExchangeEnvText(row) {
      row = row || {};
      const exchange = row.exchangeLabel || exchangeLabel(row.exchange);
      const env = row.envLabel || (row.env === "demo" ? "模拟" : "实盘");
      return exchange + " " + env;
    }

    function symbolInstID(row) {
      const inst = row && row.instrument ? row.instrument : {};
      return inst.instId || inst.symbol || "";
    }

    function symbolTemplateButtonCell(row) {
      const symbol = asText(symbolInstID(row));
      const displaySymbol = asText(symbolBase(row && row.instrument ? row.instrument : {}));
      const exchange = normalizeExchange((row || {}).exchange || "okx");
      const env = (row || {}).env === "live" ? "live" : "demo";
      const disabled = symbol ? "" : " disabled";
      return tableCell(
        '<div class="symbol-template-cell"><span class="symbol-template-text">' + escapeHTML(displaySymbol) + '</span>' +
        '<button class="btn small symbol-template-btn" type="button" data-symbol-template="true" data-template-exchange="' + escapeHTML(exchange) + '" data-template-env="' + escapeHTML(env) + '" data-template-symbol="' + escapeHTML(symbol) + '"' + disabled + '>生成报警</button></div>'
      );
    }

    function symbolState(row) {
      const inst = row && row.instrument ? row.instrument : {};
      return inst.state || inst.status || "";
    }

    function symbolSettle(row) {
      const inst = row && row.instrument ? row.instrument : {};
      return inst.settleCcy || inst.marginAsset || "";
    }

    function symbolCtVal(row) {
      const inst = row && row.instrument ? row.instrument : {};
      return inst.ctVal || "";
    }

    function symbolCtValUnit(row) {
      const inst = row && row.instrument ? row.instrument : {};
      return inst.ctValCcy || "";
    }

    function symbolMinSize(row) {
      const inst = row && row.instrument ? row.instrument : {};
      return inst.minSz || inst.min_qty || "";
    }

    function symbolLotSize(row) {
      const inst = row && row.instrument ? row.instrument : {};
      return inst.lotSz || inst.step_size || "";
    }

    function symbolLeverage(row) {
      const inst = row && row.instrument ? row.instrument : {};
      return inst.lever || "";
    }

    function symbolTurnover(row) {
      const inst = row && row.instrument ? row.instrument : {};
      return inst.turnover_usdt_24h || "";
    }

    function symbolConfiguredByLookup(inst, configuredLookup) {
      const base = symbolBase(inst);
      const symbol = symbolInstID({ instrument: inst });
      return !!(configuredLookup[String(symbol || "").toUpperCase()] || configuredLookup[String(base || "").toUpperCase()]);
    }

    function symbolConfigured(row) {
      return !!(row && row.configured);
    }

    function symbolConfiguredCell(row) {
      const configured = symbolConfigured(row);
      return tableCell(pill(configured ? "已配置" : "未配置", configured ? "ok" : ""));
    }

    function symbolBase(inst) {
      inst = inst || {};
      return inst.baseCcy || inst.baseAsset || baseFromInstID(inst.instId || inst.symbol);
    }

    function symbolQuote(inst) {
      inst = inst || {};
      return inst.quoteCcy || inst.quoteAsset || quoteFromInstID(inst.instId || inst.symbol);
    }

    function symbolBaseQuoteText(row) {
      const inst = row && row.instrument ? row.instrument : {};
      return asText(symbolBase(inst)) + " / " + asText(symbolQuote(inst));
    }

    function configuredSymbolMap() {
      const configured = state.symbols && state.symbols.symbols ? state.symbols.symbols : {};
      const out = {};
      Object.keys(configured).forEach((key) => {
        const item = configured[key] || {};
        out[String(key).toUpperCase()] = true;
        if (item.coinpair) out[String(item.coinpair).toUpperCase()] = true;
        if (item.inst_id) out[String(item.inst_id).toUpperCase()] = true;
      });
      return out;
    }

    function baseFromInstID(instID) {
      const raw = String(instID || "");
      if (!raw.includes("-")) {
        if (raw.endsWith("USDT")) return raw.slice(0, -4);
        if (raw.endsWith("USDC")) return raw.slice(0, -4);
      }
      const parts = raw.split("-");
      return parts[0] || "";
    }

    function quoteFromInstID(instID) {
      const raw = String(instID || "");
      if (!raw.includes("-")) {
        if (raw.endsWith("USDT")) return "USDT";
        if (raw.endsWith("USDC")) return "USDC";
      }
      const parts = raw.split("-");
      return parts[1] || "";
    }

    function valueWithUnit(value, unit) {
      const text = asText(value);
      if (text === "-") return text;
      return unit ? text + " " + unit : text;
    }

    function renderOrderSettings() {
      const trading = state.config && state.config.trading ? state.config.trading : {};
      const layered = layeredOrderConfig(trading);
      const amountMode = orderAmountMode(trading);
      const pyramid = pyramidOrderConfig(trading);
      $("order-amount-mode").value = amountMode;
      $("order-amount").value = trading.order_amount_usdt || 100;
      $("order-amount-pct").value = trading.order_amount_pct || 10;
      $("order-max-open-coinpairs").value = Math.max(0, Number(trading.max_open_coinpairs || 0));
      $("order-leverage").value = trading.leverage || 5;
      $("order-type").value = trading.order_type || "layered";
      $("order-turnover-scope").value = marketTurnoverScope();
      const gammaPolicy = gammaNegativePolicy(trading);
      document.querySelectorAll('input[name="gamma-negative-policy"]').forEach((input) => {
        input.checked = input.value === gammaPolicy;
      });
      $("gamma-flip-guard-enabled").checked = trading.gamma_flip_guard_enabled !== false;
      $("gamma-flip-near-pct").value = trading.gamma_flip_near_pct || 1;
      $("gamma-flip-confirm-samples").value = trading.gamma_flip_confirm_samples || 2;
      $("order-risk-type").value = trading.risk_type || "tp_sl";
      $("order-risk-type").value = "none";
      updateOrderRiskFields();
      $("order-tp").value = trading.take_profit_pct || 2;
      $("order-sl").value = trading.stop_loss_pct || 1;
      $("order-trailing").value = trading.trailing_pct || 1;
      $("order-long-multiplier").value = trading.long_limit_price_multiplier || 0.997;
      $("order-short-multiplier").value = trading.short_limit_price_multiplier || 1.003;
      $("order-layered-market-pct").value = layered.market_amount_pct;
      $("order-layered-signal-pct").value = layered.signal_limit_amount_pct;
      layered.price_layers.forEach((layer, index) => {
        $("order-layered-layer-" + index + "-amount").value = layer.amount_pct;
        $("order-layered-layer-" + index + "-offset").value = layer.offset_pct;
      });
      $("order-pyramid-enabled").checked = pyramid.enabled;
      $("order-pyramid-max-additional").value = pyramid.max_additional_entries;
      $("order-pyramid-threshold").value = pyramid.min_favorable_move_pct;
      updateOrderAmountFields();
      updateLayeredOrderFields();
      updatePyramidOrderFields(pyramid.add_amount_pcts);
      renderOrderSettingsPreview();
    }

    function orderAmountMode(trading) {
      const value = String(trading && trading.order_amount_mode || "fixed_usdt").toLowerCase();
      return value === "equity_pct" ? "equity_pct" : "fixed_usdt";
    }

    function pyramidOrderConfig(trading) {
      const raw = trading && trading.pyramid_order ? trading.pyramid_order : {};
      const maxRaw = raw.max_additional_entries === undefined ? 3 : Number(raw.max_additional_entries);
      const max = Math.max(0, Math.min(20, Number.isFinite(maxRaw) ? Math.floor(maxRaw) : 3));
      const rawPcts = Array.isArray(raw.add_amount_pcts) ? raw.add_amount_pcts : [];
      const pcts = Array.from({ length: max }, (_, index) => {
        const value = Number(rawPcts[index]);
        return Number.isFinite(value) && value > 0 ? value : 5;
      });
      const threshold = Number(raw.min_favorable_move_pct);
      return {
        enabled: !!raw.enabled,
        max_additional_entries: max,
        add_amount_pcts: pcts,
        min_favorable_move_pct: Number.isFinite(threshold) && threshold >= 0 ? threshold : 1
      };
    }

    function updateOrderAmountFields() {
      const mode = $("order-amount-mode").value === "equity_pct" ? "equity_pct" : "fixed_usdt";
      $("order-fixed-amount-field").style.display = mode === "fixed_usdt" ? "" : "none";
      $("order-equity-pct-field").style.display = mode === "equity_pct" ? "" : "none";
    }

    function updatePyramidOrderFields(existingPcts) {
      const enabled = $("order-pyramid-enabled").checked;
      $("pyramid-order-details").style.display = enabled ? "block" : "none";
      const rawMax = Number($("order-pyramid-max-additional").value);
      const max = Math.max(0, Math.min(20, Number.isFinite(rawMax) ? Math.floor(rawMax) : 0));
      const currentPcts = Array.from(document.querySelectorAll("[data-pyramid-level]"))
        .map((input) => Number(input.value));
      const source = Array.isArray(existingPcts) ? existingPcts : currentPcts;
      $("order-pyramid-levels").innerHTML = Array.from({ length: max }, (_, index) => {
        const value = Number(source[index]);
        const pct = Number.isFinite(value) && value > 0 ? value : 5;
        return '<label>第 ' + (index + 1) + ' 次加仓总权益 %<input data-pyramid-level="' + index + '" id="order-pyramid-level-' + index + '" type="number" min="0.01" max="100" step="0.01" value="' + escapeHTML(String(pct)) + '"></label>';
      }).join("");
    }

    function layeredOrderConfig(trading) {
      const raw = trading && trading.layered_order ? trading.layered_order : {};
      const defaults = [
        { amount_pct: 18, offset_pct: 0.5 },
        { amount_pct: 18, offset_pct: 1 },
        { amount_pct: 18, offset_pct: 2 },
        { amount_pct: 18, offset_pct: 3 }
      ];
      const layers = Array.isArray(raw.price_layers) && raw.price_layers.length === 4 ? raw.price_layers : defaults;
      return {
        market_amount_pct: Number(raw.market_amount_pct === undefined ? 10 : raw.market_amount_pct),
        signal_limit_amount_pct: Number(raw.signal_limit_amount_pct === undefined ? 18 : raw.signal_limit_amount_pct),
        price_layers: layers.map((layer, index) => ({
          amount_pct: Number(layer && layer.amount_pct !== undefined ? layer.amount_pct : defaults[index].amount_pct),
          offset_pct: Number(layer && layer.offset_pct !== undefined ? layer.offset_pct : defaults[index].offset_pct)
        }))
      };
    }

    function readLayeredOrderConfig() {
      return {
        market_amount_pct: Number($("order-layered-market-pct").value),
        signal_limit_amount_pct: Number($("order-layered-signal-pct").value),
        price_layers: [0, 1, 2, 3].map((index) => ({
          amount_pct: Number($("order-layered-layer-" + index + "-amount").value),
          offset_pct: Number($("order-layered-layer-" + index + "-offset").value)
        }))
      };
    }

    function readPyramidOrderConfig() {
      const maxRaw = Number($("order-pyramid-max-additional").value);
      const max = Math.max(0, Math.min(20, Number.isFinite(maxRaw) ? Math.floor(maxRaw) : 0));
      return {
        enabled: $("order-pyramid-enabled").checked,
        max_additional_entries: max,
        add_amount_pcts: Array.from(document.querySelectorAll("[data-pyramid-level]"))
          .slice(0, max)
          .map((input) => Number(input.value)),
        min_favorable_move_pct: Number($("order-pyramid-threshold").value)
      };
    }

    function updateLayeredOrderFields() {
      const visible = $("order-type").value === "layered";
      $("layered-order-fields").style.display = visible ? "block" : "none";
    }

    function updateOrderRiskFields() {
      const riskType = "none";
      $("order-risk-type").value = riskType;
      $("order-risk-type").disabled = true;
      const fixedEnabled = riskType === "tp_sl";
      const trailingEnabled = riskType === "trailing";
      $("order-tp").disabled = !fixedEnabled;
      $("order-sl").disabled = !fixedEnabled;
      $("order-trailing").disabled = !trailingEnabled;
      $("order-tp").disabled = true;
      $("order-sl").disabled = true;
      $("order-trailing").disabled = true;
    }

    function gammaNegativePolicy(trading) {
      const value = String(trading && trading.gamma_negative_policy || "ignore").toLowerCase();
      return ["ignore", "passthrough", "adaptive"].includes(value) ? value : "ignore";
    }

    function gammaNegativePolicyLabel(policy) {
      return { ignore: "忽略开仓（默认）", passthrough: "不动", adaptive: "自适应 Gamma" }[policy] || "忽略开仓（默认）";
    }

    function selectedGammaNegativePolicy() {
      const input = document.querySelector('input[name="gamma-negative-policy"]:checked');
      return input ? input.value : "ignore";
    }

    function renderOrderSettingsPreview() {
      const orderType = $("order-type").value || "layered";
      const amountMode = $("order-amount-mode").value === "equity_pct" ? "equity_pct" : "fixed_usdt";
      const pyramid = readPyramidOrderConfig();
      const layered = readLayeredOrderConfig();
      const layeredTotal = layered.market_amount_pct + layered.signal_limit_amount_pct + layered.price_layers.reduce((total, layer) => total + layer.amount_pct, 0);
      const rows = [
        ["订单类型", orderTypeText(orderType)],
        ["下单金额", amountMode === "equity_pct" ? asText($("order-amount-pct").value) + "% 总权益（余额失败回退 " + asText($("order-amount").value) + " USDT）" : asText($("order-amount").value) + " USDT"],
        ["最多持仓币对数", asText($("order-max-open-coinpairs").value || 0) + (Number($("order-max-open-coinpairs").value || 0) === 0 ? "（不限）" : "")],
        ["24h 交易额排名限制", orderTurnoverScopeLabel($("order-turnover-scope").value)],
        ["币对 Gamma<0", gammaNegativePolicyLabel(selectedGammaNegativePolicy())],
        ["Gamma Flip 保护", $("gamma-flip-guard-enabled").checked ? ("观望 " + asText($("gamma-flip-near-pct").value) + "% / 连续确认 " + asText($("gamma-flip-confirm-samples").value) + " 个样本") : "关闭"],
        [orderType === "limit" ? "多单限价单价格" : "市价单估算价格", orderType === "limit" ? "TradingView 当前价格 x " + asText($("order-long-multiplier").value) : "TradingView 当前价格"],
        [orderType === "limit" ? "空单限价单价格" : "交易所下单价格", orderType === "limit" ? "TradingView 当前价格 x " + asText($("order-short-multiplier").value) : "市价"],
        ["固定止盈止损", asText($("order-tp").value) + "% / " + asText($("order-sl").value) + "%"],
        ["移动止损", asText($("order-trailing").value) + "%"]
      ];
      if (orderType === "layered") {
        rows.splice(1, 0, ["分层比例合计", asText(layeredTotal) + "%" + (Math.abs(layeredTotal - 100) < 0.000001 ? "" : "（必须为 100%）")]);
        rows.splice(2, 0, ["分层价格", "市价 + 信号价 + 实时价方向偏移 " + layered.price_layers.map((layer) => asText(layer.offset_pct) + "%").join(" / ")]);
      }
      rows.splice(3, 0, ["金字塔加仓", pyramid.enabled ? ("最多 " + pyramid.max_additional_entries + " 次，" + pyramid.add_amount_pcts.join("% / ") + "%，门槛 " + asText(pyramid.min_favorable_move_pct) + "%") : "关闭"]);
      $("order-settings-preview").innerHTML = rows.map((row) => "<tr><th>" + escapeHTML(row[0]) + "</th><td>" + escapeHTML(row[1]) + "</td></tr>").join("");
    }

    function renderAPIKeys(preserveCredentials) {
      const exchange = normalizeExchange(state.apiKeyExchange);
      const env = state.apiKeyEnv === "live" ? "live" : "demo";
      const status = apiKeyStatus(exchange);
      state.apiKeys = status;
      const accounts = apiAccounts(exchange);
      const previous = state.selectedAPIIDs[exchange] || status.active_id || "";
      document.querySelectorAll("[data-api-key-exchange]").forEach((button) => {
        button.setAttribute("aria-selected", normalizeExchange(button.dataset.apiKeyExchange) === exchange ? "true" : "false");
        const isTarget = primaryExchangeForUI() === normalizeExchange(button.dataset.apiKeyExchange);
        button.classList.toggle("trade-target", isTarget);
        button.title = isTarget ? "当前主交易所" : "非交易交易所，凭据仍可维护";
      });
      const environmentSelect = $("api-key-environment");
      if (environmentSelect) environmentSelect.value = env;
      $("key-api-label").childNodes[0].nodeValue = exchangeLabel(exchange) + " API Key";
      $("key-secret-label").childNodes[0].nodeValue = exchangeLabel(exchange) + " Secret Key";
      $("key-passphrase-label").style.display = exchange === "okx" ? "" : "none";
      const selected = accounts.some((account) => account.id === previous) ? previous : (status.active_id || (accounts[0] && accounts[0].id) || "default");
      state.selectedAPIID = selected;
      state.selectedAPIIDs[exchange] = selected;
      fillAPIForm(selected, preserveCredentials);
      renderAPIKeyStatus(selected);
      updateAPIKeySaveState();
    }

    function activeAPIIDStatusHTML(activeID) {
      const apiID = String(activeID || "").trim();
      if (!apiID) return "-";
      const escaped = escapeHTML(apiID);
      return '<span class="api-key-active-id">' + escaped + '</span>';
    }

    function apiKeyFormFingerprint(exchange, env) {
      return JSON.stringify({
        exchange: normalizeExchange(exchange),
        env: env === "live" ? "live" : "demo",
        id: $("key-id").value.trim(),
        name: $("key-name").value.trim(),
        api_key: $("key-api").value.trim(),
        secret_key: $("key-secret").value.trim(),
        passphrase: normalizeExchange(exchange) === "okx" ? $("key-passphrase").value.trim() : "",
        active: $("key-active").checked
      });
    }

    function apiKeyTestHasNormalBalance(result) {
      if (!result || result.ok !== true || result.usdt_balance_found !== true) return false;
      const balance = result.usdt_balance || {};
      const equity = Number(balance.eq);
      return Number.isFinite(equity) && equity >= 0;
    }

    function apiKeyTestMatchesCurrentForm() {
      const exchange = normalizeExchange(state.apiKeyExchange);
      const env = state.apiKeyEnv === "live" ? "live" : "demo";
      return apiKeyTestHasNormalBalance(state.apiKeyTest) &&
        state.apiKeyTestExchange === exchange &&
        state.apiKeyTestEnv === env &&
        state.apiKeyTestFingerprint === apiKeyFormFingerprint(exchange, env);
    }

    function updateAPIKeySaveState() {
      const button = $("save-api-keys");
      if (button) button.disabled = !apiKeyTestMatchesCurrentForm();
    }

    function renderAPIKeyStatus(selected) {
      const exchange = normalizeExchange(state.apiKeyExchange);
      const env = state.apiKeyEnv === "live" ? "live" : "demo";
      const status = apiKeyStatus(exchange);
      const primary = primaryExchangeForUI();
      const rows = [
        ["交易所", exchangeLabel(exchange)],
        ["交易环境", state.apiKeyEnv === "live" ? "实盘" : "模拟盘"],
        ["交易角色", primary === exchange ? "主交易所" : "非交易交易所，已停用"],
        ["报警交易目标", configuredTradeTarget().exchange === exchange && configuredTradeTarget().env === env ? "是" : "否"],
        ["配置状态", status.configured ? "已配置" : "未配置"],
        ["交易 API", activeAPIIDStatusHTML(status.active_id), true],
        ["API Key", status.api_key_masked || "-"],
        ["Secret Key", status.secret_key_set ? "已保存" : "未保存"]
      ];
      if (exchange === "okx") rows.push(["Passphrase", status.passphrase_set ? "已保存" : "未保存"]);
      rows.push(["来源", status.source || "-"]);
      rows.push(["更新时间", zeroTime(status.updated_at) ? "-" : status.updated_at]);
      if (status.error) rows.push(["读取错误", status.error]);
      const test = state.apiKeyTest;
      const testID = state.apiKeyTestID || (test && test.api_id) || "";
      const testMatches = test && state.apiKeyTestExchange === exchange && state.apiKeyTestEnv === env && state.apiKeyTestFingerprint === apiKeyFormFingerprint(exchange, env) && (!selected || !testID || selected === testID || test.api_id === "input");
      if (testMatches) {
        const balance = test.usdt_balance || {};
        rows.push(["连接测试", "已通过"]);
        rows.push(["测试 API", test.api_id || testID || "-"]);
        if (test.usdt_balance_found && balance) {
          const suffix = state.apiKeyTestStale ? "（上次结果）" : "";
          rows.push(["USDT 总权益" + suffix, balanceAmount(balance.eq)]);
          rows.push(["USDT 可用" + suffix, balanceAmount(balance.avail_eq || balance.avail_bal)]);
          rows.push(["USDT 冻结" + suffix, balanceAmount(balance.frozen_bal)]);
          rows.push(["余额更新时间", shanghaiTimeFromOKX(balance.u_time)]);
        } else {
          rows.push(["USDT 余额", exchangeLabel(exchange) + " 未返回 USDT 明细"]);
        }
      }
      const testError = state.apiKeyTestError;
      if (testError && testError.exchange === exchange && testError.env === env && (!selected || !testError.api_id || selected === testError.api_id)) {
        rows.push(["余额刷新", (state.apiKeyTest ? "失败（沿用上次结果）: " : "失败: ") + testError.message]);
      }
      $("api-key-status").innerHTML = rows.map((row) => "<tr><th>" + escapeHTML(row[0]) + "</th><td>" + (row[2] ? row[1] : escapeHTML(row[1])) + "</td></tr>").join("");
      updateAPIKeySaveState();
    }

    function apiKeyStatus(exchange) {
      return apiKeyStatusForEnv(exchange, state.apiKeyEnv);
    }

    function apiKeyStatusLoaded(exchange, env) {
      const byEnvironment = state.apiKeysByEnvironment && state.apiKeysByEnvironment[normalizeTradeEnvironment(env)];
      const normalizedExchange = normalizeExchange(exchange);
      return !!byEnvironment && byEnvironment[normalizedExchange] !== null && byEnvironment[normalizedExchange] !== undefined;
    }

    function configuredTradeTarget() {
      const trading = state.config && state.config.trading ? state.config.trading : {};
      const rawExchange = String(trading.target_exchange || "").trim();
      const exchange = rawExchange ? normalizeExchange(rawExchange) : "";
      const env = trading.target_trade_env === "live" ? "live" : (trading.target_trade_env === "demo" ? "demo" : "");
      return { exchange: exchange, apiID: String(trading.target_api_id || "").trim(), env: env };
    }

    function apiKeyStatusForEnv(exchange, env) {
      exchange = normalizeExchange(exchange);
      env = env === "live" ? "live" : "demo";
      const byEnvironment = state.apiKeysByEnvironment && state.apiKeysByEnvironment[env];
      return (byEnvironment && byEnvironment[exchange]) || { configured: false, credentials: [] };
    }

    function apiMetricText(exchange) {
      const status = apiKeyStatus(exchange);
      return status && status.configured ? (status.active_id || "已配置") : "未配置";
    }

    function configuredAPIExchangeSummary() {
      const exchanges = positionExchanges;
      const loaded = exchanges.filter((exchange) => apiKeyStatusLoaded(exchange, state.apiKeyEnv));
      const statuses = loaded.map((exchange) => apiKeyStatusForEnv(exchange, state.apiKeyEnv));
      const failed = statuses.filter((status) => status && status.error && status.error_code !== "not_configured");
      const configured = exchanges.filter((exchange) => {
        const status = apiKeyStatus(exchange);
        return !!(status && status.configured);
      }).map((exchange) => exchangeLabel(exchange) + " " + apiMetricText(exchange));
      const summary = configured.join(" / ");
      if (summary) return summary + (failed.length ? "（部分状态读取失败）" : "");
      if (loaded.length < exchanges.length) return "读取中…";
      return failed.length ? "API 状态读取失败" : "无已配置交易所";
    }

    function activeAPIID(exchange, env) {
      const status = env === undefined ? apiKeyStatus(exchange) : apiKeyStatusForEnv(exchange, env);
      return status && status.configured && status.active_id ? status.active_id : "";
    }

    function apiAccounts(exchange, env) {
      const status = apiKeyStatusForEnv(exchange || state.apiKeyExchange, env === undefined ? state.apiKeyEnv : env);
      const accounts = status && Array.isArray(status.credentials) ? status.credentials : [];
      if (accounts.length <= 1) return accounts;
      const active = accounts.find((account) => account.id === status.active_id);
      return active ? [active] : [accounts[0]];
    }

    function selectedAPIAccount(id, exchange, env) {
      return apiAccounts(exchange, env).find((account) => account.id === id) || null;
    }

    function apiDisplayName(id, exchange, env) {
      const apiID = String(id || "").trim();
      if (!apiID) return "-";
      const account = selectedAPIAccount(apiID, exchange, env) || selectedAPIAccount(apiID, "binance", env) || selectedAPIAccount(apiID, "gate", env);
      return account && account.name ? account.name : apiID;
    }

    function fillAPIForm(id, preserveCredentials) {
      const account = selectedAPIAccount(id, state.apiKeyExchange);
      const apiKey = preserveCredentials ? $("key-api").value : "";
      const secretKey = preserveCredentials ? $("key-secret").value : "";
      const passphrase = preserveCredentials ? $("key-passphrase").value : "";
      $("key-id").value = account ? account.id : (id || "default");
      $("key-name").value = account ? (account.name || "") : "";
      $("key-active").checked = account ? !!account.active : true;
      $("key-api").value = apiKey;
      $("key-secret").value = secretKey;
      $("key-passphrase").value = passphrase;
      updateAPIKeySaveState();
    }

    function renderTemplateAPIs() {
      syncTemplateTargetExchange();
      const exchange = $("tpl-target-exchange") ? normalizeExchange($("tpl-target-exchange").value) : activeExchange();
      const env = templateTradeEnv();
      const status = apiKeyStatusForEnv(exchange, env);
      const options = apiAccounts(exchange, env).map((account) => '<option value="' + escapeHTML(account.id) + '">' + escapeHTML(account.id + (account.name ? " - " + account.name : "") + (account.active ? " (交易)" : "")) + '</option>');
      $("tpl-api-id").innerHTML = '<option value="">默认交易 API</option>' + options.join("");
      if (status && status.active_id) {
        $("tpl-api-id").value = status.active_id;
      }
    }

    function syncTemplateTargetExchange() {
      const select = $("tpl-target-exchange");
      if (!select) return;
      const primary = primaryExchangeForUI();
      Array.from(select.options).forEach((option) => {
        const exchange = normalizeExchange(option.value);
        const nonPrimary = !!primary && exchange !== primary;
        option.hidden = nonPrimary;
        option.disabled = nonPrimary;
        option.title = nonPrimary ? exchangeLabel(exchange) + " 非交易交易所，已停用" : "";
      });
      if (primary) select.value = primary;
    }

    function renderTemplateCoinpairs() {
      const input = $("tpl-coinpair");
      const list = $("tpl-coinpair-list");
      if (!input || !list) return;
      const previous = input.value;
      const pairs = templateCoinpairOptions();
      list.innerHTML = pairs.map((pair) => '<option value="' + escapeHTML(pair) + '"></option>').join("");
      if (previous && !pairs.includes(String(previous).trim().toUpperCase())) {
        input.value = previous;
      }
    }

    function templateCoinpairOptions() {
      const seen = {};
      const out = [];
      const add = (value) => {
        const normalized = String(value || "").trim().toUpperCase();
        if (!normalized || seen[normalized]) return;
        seen[normalized] = true;
        out.push(normalized);
      };
      const data = state.symbols || {};
      const exchange = $("tpl-target-exchange") ? normalizeExchange($("tpl-target-exchange").value) : activeExchange();
      const env = templateTradeEnv();
      const catalog = data[exchange] || {};
      const set = catalog[env] || {};
      const instruments = Array.isArray(set.top_instruments) ? set.top_instruments : [];
      instruments.forEach((instrument) => add(symbolInstID({ instrument: instrument })));
      return out.sort((a, b) => a.localeCompare(b));
    }

    function templateTradeEnv() {
      const raw = $("tpl-trade-env") ? String($("tpl-trade-env").value || "").trim().toLowerCase() : "demo";
      return raw === "live" ? "live" : "demo";
    }

    function templateWebhookURL() {
      return new URL("/tvorder", window.location.origin).toString();
    }

    function templatePageURLFromButton(button) {
      const params = new URLSearchParams();
      params.set("target_exchange", selectableExchange(button.dataset.templateExchange));
      params.set("trade_env", button.dataset.templateEnv === "live" ? "live" : "demo");
      params.set("coinpair", String(button.dataset.templateSymbol || "").trim());
      params.set("direction", "both");
      params.set("price_source", "close");
      const url = tvbotPageURL("template");
      url.search = params.toString();
      return url.toString();
    }

    function renderTemplateWebhookURL() {
      if ($("template-webhook-url")) {
        $("template-webhook-url").value = templateWebhookURL();
      }
    }

    function templateTradeEnvLabel() {
      return templateTradeEnv() === "live" ? "实盘" : "模拟";
    }

    function templateCoinpairTitleText() {
      const raw = $("tpl-coinpair") ? String($("tpl-coinpair").value || "").trim() : "";
      return raw ? raw.toUpperCase() : "{{ticker}}";
    }

    function templateAlertTitle(generatedAt) {
      const exchange = $("tpl-target-exchange") ? normalizeExchange($("tpl-target-exchange").value) : activeExchange();
      return [
        exchangeLabel(exchange),
        templateTradeEnvLabel(),
        templateCoinpairTitleText(),
        shanghaiTime(generatedAt || new Date())
      ].join(" ");
    }

    function renderTemplateTitle(generatedAt) {
      if (generatedAt) templateTitleGeneratedAt = generatedAt;
      if (!$("template-title")) return "";
      const title = templateAlertTitle(templateTitleGeneratedAt);
      $("template-title").value = title;
      return title;
    }

    function renderPositionAPIs() {
      const summary = $("position-exchange-summary");
      if (!summary) return;
      const exchange = activeExchange();
      const env = positionEnvironment();
      const environmentSelect = $("position-environment");
      if (environmentSelect) environmentSelect.value = env;
      const status = apiKeyStatusForEnv(exchange, env);
      const envLabel = env === "live" ? "实盘" : "模拟盘";
      if (!status || !status.configured) {
        summary.textContent = exchangeLabel(exchange) + " 未配置" + envLabel + " API";
        return;
      }
      const apiID = status && status.active_id ? status.active_id : "default";
      summary.textContent = exchangeLabel(exchange) + " " + apiDisplayName(apiID, exchange, env) + " · " + envLabel;
    }

    function renderPositionBalance() {
      const exchange = activeExchange();
      const item = balanceOverviewExchange(exchange);
      const balance = item && item.balance ? item.balance : null;
      const usdt = usdtBalanceDetail(balance);
      const configured = !!(item && item.configured);
      $("positions-balance").textContent = usdt ? balanceAmount(usdt.eq_usd || usdt.eq) : "-";
      $("positions-available").textContent = usdt ? balanceAmount(usdt.avail_bal || usdt.avail_eq) : "-";
      const balanceStatus = $("positions-balance-status");
      if (balanceStatus) {
        const statusParts = [];
        if (item && item.status === "stale") statusParts.push("最近成功数据");
        if (state.balanceOverviewLoading) statusParts.push(usdt ? "更新中" : "余额同步中");
        if (state.balanceOverviewError) statusParts.push(usdt ? "更新失败" : state.balanceOverviewError);
        if (item && item.error && item.status === "stale") statusParts.push("上游暂不可用");
        balanceStatus.textContent = statusParts.join(" · ");
      }
      if (item && !configured && !usdt) {
        $("positions-balance").title = exchangeLabel(exchange) + " 当前环境未配置 API";
        $("positions-available").title = $("positions-balance").title;
      } else {
        $("positions-balance").removeAttribute("title");
        $("positions-available").removeAttribute("title");
      }
    }

    function setPositionSyncStatus(status, message) {
      const allowed = ["synced", "cached", "syncing", "stale", "failed"];
      const normalized = allowed.includes(status) ? status : "failed";
      const messages = {
        synced: "持仓已同步",
        cached: "持仓本地快照（未满1分钟）",
        syncing: "持仓同步中",
        stale: "持仓信息超过1分钟，正在重新同步",
        failed: "持仓同步失败"
      };
      state.positionSync = { status: normalized, message: message || messages[normalized] };
      renderPositionSyncStatus();
    }

    function renderPositionSyncStatus() {
      const indicator = $("position-sync-indicator");
      if (!indicator) return;
      const status = state.positionSync || { status: "syncing", message: "持仓同步中" };
      indicator.dataset.status = status.status;
      indicator.title = status.message;
      indicator.setAttribute("aria-label", status.message);
    }

    function positionSyncStatusForResult(result) {
      if (!result || result.ok !== true || result.error) {
        state.positionSyncFailureCount = Number(state.positionSyncFailureCount || 0) + 1;
        const failureCount = state.positionSyncFailureCount;
        if (failureCount > positionSyncFailureThreshold) {
          return { status: "failed", message: "持仓同步失败（连续" + failureCount + "次）" };
        }
        const stableStatus = ["synced", "cached", "stale", "syncing"].includes(state.positionSyncStableStatus)
          ? state.positionSyncStableStatus
          : "syncing";
        const displayStatus = ["synced", "cached"].includes(stableStatus) ? "stale" : stableStatus;
        return {
          status: displayStatus,
          message: "持仓远端同步失败，显示已过期数据（连续" + failureCount + "次，超过" + positionSyncFailureThreshold + "次后标红）"
        };
      }
      const refreshedAt = new Date(result.refreshed_at || "").getTime();
      if (!Number.isFinite(refreshedAt) || refreshedAt <= 0) {
        return positionSyncStatusForResult({ ok: false, error: "invalid_refreshed_at" });
      }
      state.positionSyncFailureCount = 0;
      if (result.stale || Date.now() - refreshedAt > positionSyncStaleAfterMs) {
        state.positionSyncStableStatus = "stale";
        return { status: "stale", message: "持仓信息超过 1 分钟" };
      }
      state.positionSyncStableStatus = "synced";
      return { status: "synced", message: "持仓已同步" };
    }

    function positionSideText(posSide, pos) {
      const kind = positionSideKind(posSide, pos);
      if (kind === "long") return "多单";
      if (kind === "short") return "空单";
      if (kind === "net") return "持仓";
      return asText(posSide);
    }

    function positionEffectText(effect) {
      const value = String(effect || "").toLowerCase();
      if (value === "close" || value === "reduce") return "平仓";
      return "开仓";
    }

    function positionDirectionText(side) {
      const value = String(side || "").toLowerCase();
      if (value === "long") return "多单";
      if (value === "short") return "空单";
      if (value === "net") return "持仓";
      return asText(side);
    }

    function positionSignalTriggerText(row) {
      const value = String(row && (row.signal_kind || row.signal_type || row.condition || row.source) || "").toLowerCase();
      if (value === "manual" || value.includes("manual_liquidation")) return "手动";
      if (value === "value_area" || value.includes("value_area")) return "价值区";
      if (value === "alert" || value.includes("liquidation_alert") || value.includes("预警")) return "预警";
      if (value === "aggressive" || value.includes("aggressive") || value.includes("激进")) return "激进";
      if (value === "steady" || value.includes("steady") || value.includes("稳健")) return "稳健";
      return "-";
    }

    function positionStrategyText(row) {
      const marketStrategy = String(row && row.market_strategy || "").trim().toLowerCase();
      if (marketStrategy === "quantglass") return "QuantGlass 策略";
      if (marketStrategy === "trend") return "趋势策略";
      if (marketStrategy === "scalp") return "震荡策略";
      if (marketStrategy === "transition") return "过渡策略";
      const signalKind = String(row && (row.signal_kind || row.signal_type || row.condition || row.source) || "").trim().toLowerCase();
      if (signalKind === "manual" || signalKind.includes("manual_liquidation") || signalKind.includes("liquidation_alert_manual")) return "爆仓策略（手动）";
      if (signalKind === "aggressive" || signalKind.includes("aggressive") || signalKind.includes("激进")) return "爆仓策略（激进）";
      if (signalKind === "steady" || signalKind.includes("steady") || signalKind.includes("稳健")) return "爆仓策略（稳健）";
      if (signalKind === "alert" || signalKind.includes("liquidation_alert") || signalKind.includes("预警")) return "爆仓策略（预警）";
      if (signalKind === "value_area" || signalKind.includes("value_area")) return "价值区策略";
      return "-";
    }

    function positionSideFromAction(action, effect) {
      const side = String(action || "").toLowerCase();
      const closing = String(effect || "").toLowerCase() === "close";
      if (side === "buy" || side === "long") return closing ? "short" : "long";
      if (side === "sell" || side === "short") return closing ? "long" : "short";
      return "";
    }

    function positionDirectionLabel(effect, side, fallbackAction) {
      const normalizedEffect = String(effect || "").toLowerCase() === "close" ? "close" : "open";
      let normalizedSide = String(side || "").toLowerCase();
      if (!normalizedSide) normalizedSide = positionSideFromAction(fallbackAction, normalizedEffect);
      const direction = positionDirectionText(normalizedSide);
      const effectText = positionEffectText(normalizedEffect);
      return direction === "-" ? effectText : (effectText + " " + direction);
    }

    function orderHistoryDirectionText(order) {
      const result = order && order.result ? order.result : {};
      const effect = order && order.position_effect ? order.position_effect : result.position_effect;
      const side = order && order.position_side ? order.position_side : result.position_side;
      return positionDirectionLabel(effect || "open", side, order ? order.action : "");
    }

    function normalizedOrderRouteAction(action) {
      const value = String(action || "").trim().toLowerCase();
      if (value === "buy" || value === "long") return "long";
      if (value === "sell" || value === "short") return "short";
      return "";
    }

    function orderHistorySignalRouteText(order) {
      const source = normalizedOrderRouteAction(order && order.source_action);
      const executed = normalizedOrderRouteAction(order && order.action);
      if (!source || !executed) return "-";
      return source === executed ? "同步信号" : "反转信号";
    }

    function orderHistoryRawPayload(order) {
      const raw = order && order.raw_json ? order.raw_json : "";
      if (!raw) return {};
      if (typeof raw === "object") return raw;
      try {
        const parsed = JSON.parse(raw);
        return parsed && typeof parsed === "object" ? parsed : {};
      } catch (_) {
        return {};
      }
    }

    function orderHistoryStrategyText(order) {
      const marketStrategy = String(order && order.market_strategy || "").trim().toLowerCase();
      if (marketStrategy === "quantglass") return "QuantGlass 策略";
      if (marketStrategy === "trend") return "趋势策略";
      if (marketStrategy === "scalp") return "震荡策略";
      if (marketStrategy === "transition") return "过渡策略";
      const raw = orderHistoryRawPayload(order);
      const condition = String(raw.condition || "").trim().toLowerCase();
      const source = String(raw.source || "").trim().toLowerCase();
      if (condition === "manual_liquidation_trigger" || source === "liquidation_alert_manual") return "爆仓策略（手动）";
      if (condition === "aggressive_liquidation_signal" || condition === "aggressive_liquidation_preclose") return "爆仓策略（激进）";
      if (condition === "steady_liquidation_confirmation" || condition === "steady_liquidation_preclose") return "爆仓策略（稳健）";
      if (condition === "liquidation_alert" || condition === "liquidation_alert_preclose") return "爆仓策略（预警）";
      if (condition === "value_area_signal" || condition === "value_area_manual" || condition === "value_area_close" || condition === "value_area_preclose" || source.indexOf("value_area") >= 0) return "价值区策略";
      if (source === "tradingview") return "TradingView策略";
      if (source === "position_monitor") return "持仓监控策略";
      if (source === "stop_loss_webhook") return "止损策略";
      if (source === "take_profit_webhook") return "止盈策略";
      if (source === "analysis_manual") return "分析手动策略";
      return "-";
    }

    function orderHistoryMarketText(order) {
      const strategy = String(order && order.market_strategy || "").trim().toLowerCase();
      if (strategy === "trend") return "单边市场";
      if (strategy === "scalp") return "震荡市场";
      if (strategy === "transition") return "过渡市场";
      const rawADX = order ? order.adx : null;
      if (rawADX === null || rawADX === undefined || rawADX === "") return "-";
      const adx = Number(rawADX);
      if (!Number.isFinite(adx)) return "-";
      if (adx >= 25) return "单边市场";
      return "震荡市场";
    }

    function isTrueValue(value) {
      if (value === true) return true;
      if (value === 1) return true;
      const text = String(value || "").toLowerCase();
      return text === "true" || text === "1" || text === "yes";
    }

    function pendingOrderIdentity(row) {
      const keys = pendingOrderIdentityKeys(row);
      return keys.length ? keys[0] : "";
    }

    function pendingOrderIdentityKeys(row) {
      if (!row) return [];
      const exchange = normalizeExchange(row._exchange || "okx");
      const apiID = row._api_id || "";
      const instID = String(row.instId || "").toUpperCase();
      const group = pendingOrderGroup(row);
      const ordID = String(row.ordId || "").trim();
      const clOrdID = String(row.clOrdId || "").trim();
      const algoID = String(row.algo_id || "").trim();
      const algoClOrdID = String(row.algo_cl_ord_id || "").trim();
      const keys = [];
      if (!instID) return keys;
      if (group === "algo") {
        if (algoID) keys.push([exchange, apiID, instID, group, "algo:" + algoID].join("|"));
        if (algoClOrdID) keys.push([exchange, apiID, instID, group, "algo-cl:" + algoClOrdID].join("|"));
        return keys;
      }
      if (ordID) keys.push([exchange, apiID, instID, group, "ord:" + ordID].join("|"));
      if (clOrdID) keys.push([exchange, apiID, instID, group, "cl:" + clOrdID].join("|"));
      return keys;
    }

    function markPendingOrderIdentity(row, seen) {
      pendingOrderIdentityKeys(row).forEach((key) => { seen[key] = true; });
    }

    function hasPendingOrderIdentity(row, seen) {
      return pendingOrderIdentityKeys(row).some((key) => !!seen[key]);
    }

    function mergeLocalPendingLimitCloseOrders(rows) {
      const now = Date.now();
      const baseRows = (Array.isArray(rows) ? rows : []).filter((row) => !(row && row._local_pending_limit_close));
      const seen = {};
      baseRows.forEach((row) => markPendingOrderIdentity(row, seen));
      const active = activeExchange();
      const kept = [];
      const merged = baseRows.slice();
      (Array.isArray(state.localPendingLimitCloses) ? state.localPendingLimitCloses : []).forEach((row) => {
        if (!row || Number(row._expires_at || 0) <= now) return;
        if (hasPendingOrderIdentity(row, seen)) return;
        kept.push(row);
        if (normalizeExchange(row._exchange || "okx") !== active) return;
        merged.unshift(row);
        markPendingOrderIdentity(row, seen);
      });
      state.localPendingLimitCloses = kept;
      return merged;
    }

    function positionCloseSideForPendingRow(posSide, pos) {
      const kind = positionSideKind(posSide, pos);
      if (kind === "short") return "buy";
      return "sell";
    }

    function localPendingLimitCloseRow(result, request) {
      const exchange = normalizeExchange(request && request.exchange);
      const precision = symbolPrecision(exchange, result && result.inst_id ? result.inst_id : request.inst_id);
      const now = Date.now();
      const status = result && result.status === "unknown" ? "syncing" : "live";
      return {
        _exchange: exchange,
        _api_id: (result && result.api_id) || (request && request.api_id) || "",
        _expires_at: now + pendingLimitCloseOrderCacheMs,
        _local_pending_limit_close: true,
        order_group: "normal",
        instType: exchange === "binance" ? "USDT-M" : "SWAP",
        instId: (result && result.inst_id) || (request && request.inst_id) || "",
        ordId: result && result.ord_id ? result.ord_id : "",
        clOrdId: result && result.cl_ord_id ? result.cl_ord_id : "",
        tdMode: "",
        side: positionCloseSideForPendingRow(request && request.pos_side, request && request.pos),
        posSide: request && request.pos_side ? request.pos_side : "",
        ordType: "limit",
        px: result && result.px ? result.px : "",
        sz: result && result.sz ? result.sz : "",
        accFillSz: "0",
        avgPx: "",
        state: status,
        reduceOnly: true,
        closePosition: false,
        cTime: String(now),
        uTime: String(now),
        price_precision: precision ? precision.price_precision : null,
        quantity_precision: precision ? precision.quantity_precision : null,
        chaseable: true,
        chasing: false
      };
    }

    function rememberLimitClosePendingOrder(result, request) {
      if (!result || !request || request.mode !== "limit") return;
      const row = localPendingLimitCloseRow(result, request);
      const key = pendingOrderIdentity(row);
      if (!key) return;
      const rows = Array.isArray(state.localPendingLimitCloses) ? state.localPendingLimitCloses : [];
      const nextSeen = {};
      markPendingOrderIdentity(row, nextSeen);
      state.localPendingLimitCloses = rows.filter((item) => !hasPendingOrderIdentity(item, nextSeen));
      state.localPendingLimitCloses.unshift(row);
      if (!state.pendingOrders) {
        state.pendingOrders = {
          ok: true,
          count: 0,
          normal_count: 0,
          algo_count: 0,
          total_count: 0,
          refreshed_at: new Date().toISOString(),
          exchanges: [{
            ok: true,
            exchange: row._exchange,
            api_id: row._api_id,
            count: 0,
            normal_count: 0,
            algo_count: 0,
            total_count: 0
          }],
          orders: [],
          algo_orders: []
        };
      }
      state.pendingOrders.orders = mergeLocalPendingLimitCloseOrders(state.pendingOrders.orders);
      const localCount = state.pendingOrders.orders.filter((item) => item && item._local_pending_limit_close).length;
      const actualCount = state.pendingOrders.orders.filter((item) => !(item && item._local_pending_limit_close)).length;
      state.pendingOrders.local_pending_count = localCount;
      state.pendingOrders.count = actualCount + localCount;
      state.pendingOrders.normal_count = actualCount + localCount;
      state.pendingOrders.total_count = Number(state.pendingOrders.normal_count || 0) + Number(state.pendingOrders.algo_count || 0);
      renderPendingOrders();
    }

    function pendingOrderPositionEffect(row) {
      if (!row) return "open";
      if (isTrueValue(row.reduceOnly) || isTrueValue(row.closePosition) || isTrueValue(row.close_position)) return "close";
      return "open";
    }

    function pendingOrderPositionSide(row) {
      if (!row) return "";
      const effect = pendingOrderPositionEffect(row);
      const fromPosSide = positionSideKind(row.posSide, "");
      if (fromPosSide && fromPosSide !== "net") return fromPosSide;
      return positionSideFromAction(row.side, effect);
    }

    function pendingOrderDirectionText(row) {
      return positionDirectionLabel(pendingOrderPositionEffect(row), pendingOrderPositionSide(row), row ? row.side : "");
    }

    function pendingOrderGroup(row) {
      return String(row && row.order_group ? row.order_group : "").toLowerCase() === "algo" ? "algo" : "normal";
    }

    function algoOrderTypeText(v) {
      const raw = String(v || "").trim();
      const value = raw.toLowerCase();
      if (value === "conditional") return "止盈止损";
      if (value === "trigger") return "触发单";
      if (value === "move_order_stop") return "移动止损";
      if (value === "iceberg") return "冰山委托";
      if (value === "twap") return "TWAP";
      if (value === "oco") return "OCO";
      if (value === "stop_market") return "止损市价";
      if (value === "take_profit_market") return "止盈市价";
      if (value === "stop") return "止损限价";
      if (value === "take_profit") return "止盈限价";
      if (value === "trailing_stop_market") return "移动止损";
      return asText(raw);
    }

    function pendingOrderTypeText(row) {
      if (pendingOrderGroup(row) !== "algo") return orderTypeText(row ? row.ordType : "");
      return "算法 " + algoOrderTypeText(row ? row.ordType : "");
    }

    function formatCallbackRatio(value) {
      if (value === null || value === undefined || String(value).trim() === "") return "-";
      const text = String(value).trim();
      return text.includes("%") ? text : text + "%";
    }

    function pendingOrderPriceParts(row) {
      if (pendingOrderGroup(row) !== "algo") return [formatPriceAmount(row, row ? row.px : null)];
      const parts = [];
      if (row && row.trigger_px) parts.push("触发 " + formatPriceAmount(row, row.trigger_px));
      if (row && row.activation_px) parts.push("激活 " + formatPriceAmount(row, row.activation_px));
      if (row && row.callback_ratio) parts.push("回调 " + formatCallbackRatio(row.callback_ratio));
      if (row && row.px && !row.trigger_px && !row.activation_px) parts.push("委托 " + formatPriceAmount(row, row.px));
      return parts.length ? parts : ["-"];
    }

    function pendingOrderPriceText(row) {
      return pendingOrderPriceParts(row).join(" / ");
    }

    function pendingOrderPriceCell(row) {
      const lines = pendingOrderPriceParts(row).map((part) => '<span>' + escapeHTML(part) + '</span>').join("");
      return '<td class="pending-price-cell"><div class="pending-price-lines">' + lines + '</div></td>';
    }

    function pendingOrderMidPriceCell(row) {
      const value = row.price_error ? row.price_error : formatPriceAmount(row, row.mid_px);
      return '<td class="pending-mid-cell">' + escapeHTML(value) + '</td>';
    }

    function pendingOrderChaseUnavailable(row) {
      if (!row) return "";
      if (!isTrueValue(row.chaseable)) {
        if (pendingOrderGroup(row) === "algo") return row.chase_unavailable_reason || row.price_error || "该算法订单不支持追单";
        return row.chase_unavailable_reason || row.price_error || "该挂单不支持追单";
      }
      return row.price_error || "";
    }

    function positionSideKind(posSide, pos) {
      const side = String(posSide || "").toLowerCase();
      if (side === "long") return "long";
      if (side === "short") return "short";
      if (side === "net") {
        const value = Number(pos);
        if (Number.isFinite(value) && value < 0) return "short";
        if (Number.isFinite(value) && value > 0) return "long";
        return "net";
      }
      return "";
    }

    function tradeSideText(side) {
      const value = String(side || "").toLowerCase();
      if (value === "buy") return "买入";
      if (value === "sell") return "卖出";
      return asText(side);
    }

    function pendingOrderStateText(value) {
      const stateText = String(value || "").toLowerCase();
      if (stateText === "syncing" || stateText === "unknown") return "等待同步";
      if (stateText === "new") return "等待成交";
      if (stateText === "live") return "等待成交";
      if (stateText === "partially_filled") return "部分成交";
      return asText(value);
    }

    function pendingOrderRowKey(row) {
      const apiID = row._api_id || "";
      const exchange = row._exchange || "okx";
      const group = pendingOrderGroup(row);
      const orderID = group === "algo"
        ? (row.algo_id || ("algo-cl:" + (row.algo_cl_ord_id || "")))
        : (row.ordId || ("cl:" + (row.clOrdId || "")));
      return [normalizeExchange(exchange), apiID, String(row.instId || "").toUpperCase(), group, orderID].join("|");
    }

    function pendingOrderActionCell(row) {
      if (row && row._local_pending_limit_close) return tableCell('<span class="muted">同步中</span>');
      const exchange = normalizeExchange(row._exchange || "okx");
      const group = pendingOrderGroup(row);
      const key = pendingOrderRowKey(row);
      const busy = !!state.pendingOrderActions[key];
      const chasing = !!row.chasing;
      const unavailableReason = !chasing ? pendingOrderChaseUnavailable(row) : "";
      const unavailable = !!unavailableReason;
      const disabled = busy;
      const label = busy ? "处理中" : (chasing ? "停止追单" : "追单");
      const mode = chasing ? "stop" : "start";
      const chaseButton = '<button class="btn small' + (unavailable ? " is-disabled" : "") + '" type="button" data-pending-chase="' + mode + '"' +
        ' data-exchange="' + exchange + '"' +
        ' data-order-group="' + group + '"' +
        ' data-api-id="' + escapeHTML(row._api_id || "") + '"' +
        ' data-inst-id="' + escapeHTML(asText(row.instId)) + '"' +
        ' data-ord-id="' + escapeHTML(row.ordId || "") + '"' +
        ' data-cl-ord-id="' + escapeHTML(row.clOrdId || "") + '"' +
        ' data-algo-id="' + escapeHTML(row.algo_id || "") + '"' +
        ' data-algo-cl-ord-id="' + escapeHTML(row.algo_cl_ord_id || "") + '"' +
        ' data-price-error="' + escapeHTML(unavailableReason) + '"' +
        (unavailable ? ' aria-disabled="true"' : "") +
        ' title="' + escapeHTML(unavailableReason || label) + '"' +
        (disabled || unavailable ? " disabled" : "") + ">" + label + "</button>";
      const cancelTitle = group === "algo" ? "取消算法订单" : "取消挂单";
      const cancelButton = '<button class="btn small danger" type="button" data-pending-cancel="true"' +
        ' data-exchange="' + exchange + '"' +
        ' data-order-group="' + group + '"' +
        ' data-api-id="' + escapeHTML(row._api_id || "") + '"' +
        ' data-inst-id="' + escapeHTML(asText(row.instId)) + '"' +
        ' data-ord-id="' + escapeHTML(row.ordId || "") + '"' +
        ' data-cl-ord-id="' + escapeHTML(row.clOrdId || "") + '"' +
        ' data-algo-id="' + escapeHTML(row.algo_id || "") + '"' +
        ' data-algo-cl-ord-id="' + escapeHTML(row.algo_cl_ord_id || "") + '"' +
        ' title="' + escapeHTML(cancelTitle) + '"' +
        (disabled ? " disabled" : "") + ">取消</button>";
      return '<td><div class="position-actions">' + chaseButton + cancelButton + "</div></td>";
    }

    function positionPercent(v) {
      if (v === null || v === undefined || v === "") return "-";
      const formatted = formatPct(v);
      return formatted === "-" ? asText(v) : formatted;
    }

    function positionNumber(value) {
      if (value === null || value === undefined) return null;
      const text = String(value).trim();
      if (!text || text === "-") return null;
      const number = Number(text.replace(/,/g, ""));
      return Number.isFinite(number) ? number : null;
    }

    function positionReturnRatio(row) {
      const upl = positionNumber(row ? row.upl : null);
      const margin = positionNumber(row ? row.margin : null);
      if (upl !== null && margin !== null && margin !== 0) return upl / Math.abs(margin);
      return null;
    }

    function positionReturnPercent(row) {
      const ratio = positionReturnRatio(row);
      return ratio === null ? "-" : formatPct(ratio);
    }

    function positionSum(rows, field) {
      return rows.reduce((sum, row) => {
        const value = Number(row[field]);
        return Number.isFinite(value) ? sum + value : sum;
      }, 0);
    }

    function positionOverallReturnRatio(rows) {
      let totalMargin = 0;
      let totalUpl = 0;
      rows.forEach((row) => {
        const margin = positionNumber(row ? row.margin : null);
        const upl = positionNumber(row ? row.upl : null);
        if (margin === null || margin === 0 || upl === null) return;
        totalMargin += Math.abs(margin);
        totalUpl += upl;
      });
      if (!Number.isFinite(totalMargin) || totalMargin <= 0 || !Number.isFinite(totalUpl)) return null;
      return totalUpl / totalMargin;
    }

    function positionAmount(row) {
      const notionalRaw = row ? row.notionalUsd : null;
      if (notionalRaw !== null && notionalRaw !== undefined) {
        const notionalText = String(notionalRaw).trim();
        if (notionalText && notionalText !== "-") {
          const notional = positionNumber(notionalText);
          if (Number.isFinite(notional) && notional !== 0) return formatFixed2(Math.abs(notional));
        }
      }
      const marginRaw = row ? row.margin : null;
      const leverRaw = row ? row.lever : null;
      if (marginRaw === null || marginRaw === undefined || leverRaw === null || leverRaw === undefined) return "-";
      const marginText = String(marginRaw).trim();
      const leverText = String(leverRaw).trim();
      if (!marginText || marginText === "-" || !leverText || leverText === "-") return "-";
      const margin = positionNumber(marginText);
      const lever = positionNumber(leverText);
      if (!Number.isFinite(margin) || !Number.isFinite(lever)) return "-";
      return formatFixed2(margin * lever);
    }

    function signedToneClass(v) {
      const value = Number(v);
      if (!Number.isFinite(value) || value === 0) return "";
      return value > 0 ? "signed-profit" : "signed-loss";
    }

    function signedCell(v, formatted) {
      const tone = signedToneClass(v);
      return '<td' + (tone ? ' class="' + tone + '"' : "") + ">" + escapeHTML(formatted) + "</td>";
    }

    function positionSymbolCell(row) {
      const instID = asText(row && row.instId);
      const display = displayInstID(instID);
      const symbol = analysisGateChartSymbol(instID);
      if (!instID || display === "-" || !symbol) return textTableCell(display);
      const base = document.querySelector('meta[name="app-base"]')?.content || "/";
      const bubbleURL = new URL(base + "bubbles", window.location.origin);
      bubbleURL.searchParams.set("symbol", symbol);
      const title = "在新标签页打开 " + display + " 气泡图";
      return tableCell('<a class="position-symbol-link" href="' + escapeHTML(bubbleURL.toString()) + '" target="_blank" rel="noopener noreferrer" title="' + escapeHTML(title) + '">' + escapeHTML(display) + '</a>');
    }

    function positionSideCell(row) {
      const kind = positionSideKind(row ? row.posSide : "", row ? row.pos : "");
      const tone = kind === "long" ? "signed-profit" : (kind === "short" ? "signed-loss" : "");
      const label = positionDirectionLabel("open", kind || positionSideKind(row ? row.posSide : "", row ? row.pos : ""), "");
      return '<td' + (tone ? ' class="' + tone + '"' : "") + ">" + escapeHTML(label) + "</td>";
    }

    function positionCloseRowKey(row) {
      const posSide = String(row.posSide || "net").toLowerCase();
      return [normalizeExchange(row._exchange || "okx"), row._api_id || "", String(row.instId || "").toUpperCase(), posSide === "both" ? "net" : posSide].join("|");
    }

    function positionOpenModeMap() {
      const ui = state.config && state.config.ui;
      return ui && ui.position_open_modes && typeof ui.position_open_modes === "object" ? ui.position_open_modes : {};
    }

    function positionOpenModeForKey(key) {
      return positionOpenModeMap()[key] === "limit" ? "limit" : "market";
    }

    function pendingPositionOpenModeForKey(key) {
      const mode = state.positionOpenModePending[key];
      return mode === "limit" || mode === "market" ? mode : "";
    }

    function positionOpenMode(row) {
      const key = positionCloseRowKey(row);
      return pendingPositionOpenModeForKey(key) || positionOpenModeForKey(key);
    }

    function setPositionOpenModeForKey(key, mode) {
      if (!state.config) state.config = {};
      if (!state.config.ui) state.config.ui = {};
      if (!state.config.ui.position_open_modes || typeof state.config.ui.position_open_modes !== "object") {
        state.config.ui.position_open_modes = {};
      }
      state.config.ui.position_open_modes[key] = mode === "limit" ? "limit" : "market";
    }

    function positionActionCell(row) {
      const exchange = normalizeExchange(row._exchange || "okx");
      const key = positionCloseRowKey(row);
      const closing = !!state.positionClosing[key];
      const opening = !!state.positionOpening[key];
      const modeSaving = !!state.positionOpenModeSaving[key];
      const busy = closing || opening || state.positionClosingAll;
      const closeBusy = closing || state.positionClosingAll;
      const closeBusyClass = closeBusy ? " is-saving" : "";
      const closeBusyAttr = closeBusy ? ' aria-busy="true"' : "";
      const openMode = positionOpenMode(row);
      const instID = escapeHTML(asText(row.instId));
      const posSide = escapeHTML(String(row.posSide || ""));
      const pos = escapeHTML(String(row.pos || ""));
      const apiID = escapeHTML(row._api_id || "");
      const keyAttr = escapeHTML(key);
      const baseAttrs = ' data-exchange="' + exchange + '" data-api-id="' + apiID + '" data-inst-id="' + instID + '" data-pos-side="' + posSide + '" data-pos="' + pos + '"';
      const openPercentButtons = [
        { label: "10%", ratio: "0.1" },
        { label: "25%", ratio: "0.25" },
        { label: "50%", ratio: "0.5" },
        { label: "75%", ratio: "0.75" }
      ].map((item) => '<button class="btn small position-percent-open-btn" type="button" data-position-open="' + openMode + '" data-position-ratio="' + item.ratio + '"' + baseAttrs + ' title="' + (openMode === "limit" ? "限价" : "市价") + '开仓 ' + item.label + '（同向加仓）"' + (busy ? " disabled" : "") + '>' + item.label + '</button>').join("");
      const openModeToggle = '<label class="position-open-mode-toggle" title="切换本行增仓订单方式"><span>限价</span><span class="position-open-mode-control"><input type="checkbox" data-position-open-mode="true" data-position-key="' + keyAttr + '"' + baseAttrs + (openMode === "market" ? " checked" : "") + (busy || modeSaving ? " disabled" : "") + (modeSaving ? ' aria-busy="true"' : "") + ' aria-label="当前' + (openMode === "market" ? "市价" : "限价") + '，点击切换" /><span class="position-open-mode-track" aria-hidden="true"><span class="position-open-mode-thumb"><svg class="position-open-mode-icon" viewBox="0 0 24 24" focusable="false"><path d="M5 12h14M13 6l6 6-6 6"></path></svg></span></span></span><span>市价</span></label>';
      const closePercentButtons = [
        { label: "10%", ratio: "0.1" },
        { label: "25%", ratio: "0.25" },
        { label: "50%", ratio: "0.5" },
        { label: "75%", ratio: "0.75" }
      ].map((item) => '<button class="btn small position-percent-close-btn' + closeBusyClass + '" type="button" data-position-close="limit" data-position-ratio="' + item.ratio + '"' + baseAttrs + closeBusyAttr + ' title="限价平仓 ' + item.label + '，60秒后市价兜底"' + (busy ? " disabled" : "") + '>' + item.label + '</button>').join("");
      return '<td><div class="position-action-groups">' +
        '<div class="position-actions position-action-group position-open-actions">' +
        '<span class="position-action-label">增仓</span>' + openPercentButtons + openModeToggle + '</div>' +
        '<div class="position-actions position-action-group position-close-actions">' +
        '<span class="position-action-label">平仓</span>' + closePercentButtons +
        '<button class="btn small danger' + closeBusyClass + '" type="button" data-position-close="market"' + baseAttrs + closeBusyAttr + (busy ? " disabled" : "") + '>市价平仓</button>' +
        '<button class="btn small' + closeBusyClass + '" type="button" data-position-close="limit"' + baseAttrs + closeBusyAttr + (busy ? " disabled" : "") + '>限价平仓</button>' +
        '</div>' +
        '</div></td>';
    }

    function positionEntryTimeTitle(row) {
      const parts = [];
      if (row && row.entry_time_source) parts.push(entryTimeSourceText(row.entry_time_source));
      if (row && row.entry_time_error) parts.push(row.entry_time_error);
      return parts.join(" / ");
    }

    function positionEntryTimeCell(row) {
      const title = positionEntryTimeTitle(row);
      const attr = title ? ' title="' + escapeHTML(title) + '"' : "";
      const text = row && row.entry_fill_time ? shanghaiTime(row.entry_fill_time) : "-";
      return '<td class="time"' + attr + '>' + escapeHTML(text) + '</td>';
    }

    function positionHoldingTimeCell(row) {
      const title = positionEntryTimeTitle(row);
      const attr = title ? ' title="' + escapeHTML(title) + '"' : "";
      const text = row && row.entry_fill_time ? formatHoldingSeconds(row.holding_seconds) : "-";
      return '<td class="time"' + attr + '>' + escapeHTML(text) + '</td>';
    }

    function renderPositions() {
      renderPositionSyncStatus();
      renderTableStructure("positions");
      const columnDefs = currentTableColumnDefs("positions");
      const colspan = tableColumnCount("positions");
      const rows = state.positions && Array.isArray(state.positions.positions) ? state.positions.positions : [];
      const totalUpl = positionSum(rows, "upl");
      const positionsReady = state.positions && state.positions.ok;
      const overallReturn = positionsReady ? positionOverallReturnRatio(rows) : null;
      const closeAllButton = $("close-all-positions");
      if (closeAllButton) {
        const closeAllBusy = !!state.positionClosingAll;
        closeAllButton.disabled = !positionsReady || rows.length === 0 || closeAllBusy;
        closeAllButton.classList.toggle("is-saving", closeAllBusy);
        if (closeAllBusy) closeAllButton.setAttribute("aria-busy", "true");
        else closeAllButton.removeAttribute("aria-busy");
        closeAllButton.textContent = closeAllBusy ? "平仓中..." : "一键平仓";
      }
      $("positions-count").textContent = positionsReady ? asText(state.positions.count || rows.length) : "-";
      $("positions-upl").textContent = positionsReady ? formatUSDTLabel(totalUpl) : "-";
      $("positions-upl").className = ["value", positionsReady ? signedToneClass(totalUpl) : ""].filter(Boolean).join(" ");
      $("positions-notional").textContent = positionsReady ? formatUSD(positionSum(rows, "notionalUsd")) : "-";
      $("positions-return").textContent = overallReturn === null ? "-" : formatPct(overallReturn);
      $("positions-return").className = ["value", signedToneClass(overallReturn)].filter(Boolean).join(" ");
      $("positions-updated").textContent = state.positions ? combinedStatusText(state.positions) : "-";
      if (!state.positions) {
        $("position-rows").innerHTML = '<tr><td colspan="' + colspan + '" class="muted">' + escapeHTML(state.positionsError || "-") + '</td></tr>';
        return;
      }
      const positionRows = rows.map((row) => {
        return "<tr>" + columnDefs.map((col) => col.cell(row)).join("") + "</tr>";
      }).join("");
      const warningRow = state.positionsError ? '<tr><td colspan="' + colspan + '" class="muted">' + escapeHTML(state.positionsError) + '</td></tr>' : "";
      const emptyText = state.positionSync && state.positionSync.status === "syncing" &&
        state.positions.exchanges && state.positions.exchanges.some((result) => result && result.local_snapshot)
        ? "本地快照为空，正在同步交易所"
        : "暂无当前持仓";
      $("position-rows").innerHTML = positionRows + warningRow || '<tr><td colspan="' + colspan + '" class="muted">' + emptyText + '</td></tr>';
    }

    function renderPendingOrders() {
      renderTableStructure("pending_orders");
      updatePendingOrderGroupButtons();
      const columnDefs = currentTableColumnDefs("pending_orders");
      const colspan = tableColumnCount("pending_orders");
      const rows = pendingOrderDisplayRows();
      if (!state.pendingOrders) {
        const status = state.pendingOrdersLoading ? "挂单同步中" : (state.pendingOrdersError || "-");
        $("pending-orders-updated").textContent = status;
        $("pending-order-rows").innerHTML = '<tr><td colspan="' + colspan + '" class="muted">' + escapeHTML(status) + '</td></tr>';
        return;
      }
      const pendingReady = state.pendingOrders && state.pendingOrders.ok;
      const summary = pendingReady ? pendingOrdersSummaryText(state.pendingOrders) : state.pendingOrdersError || "-";
      $("pending-orders-updated").textContent = state.pendingOrdersLoading ? summary + " · 正在更新" : summary;
      const orderRows = rows.map((row) => {
        return "<tr>" + columnDefs.map((col) => col.cell(row)).join("") + "</tr>";
      }).join("");
      const warning = state.pendingOrdersError || (state.pendingOrders.stale ? state.pendingOrders.warning : "");
      const warningRow = warning ? '<tr><td colspan="' + colspan + '" class="muted">' + escapeHTML(warning) + '</td></tr>' : "";
      const emptyText = state.pendingOrderGroup === "algo" ? "暂无当前算法订单" : "暂无当前挂单";
      $("pending-order-rows").innerHTML = orderRows + warningRow || '<tr><td colspan="' + colspan + '" class="muted">' + emptyText + '</td></tr>';
    }

    function renderAnalysis() {
      renderGlobalExchangeSwitch();
      if (!state.analysis) {
        $("analysis-updated").textContent = state.analysisError || "-";
        $("analysis-api-badge").hidden = true;
        $("analysis-connection-indicator").hidden = true;
        $("analysis-cache-status").textContent = "";
        renderAnalysisExchangeBalances();
        renderAnalysisExchangeStats("okx", state.analysisError || "-");
        renderAnalysisExchangeStats("binance", state.analysisError || "-");
        renderAnalysisExchangeStats("gate", state.analysisError || "-");
        renderAnalysisSymbolStats(state.analysisError || "-");
        renderAnalysisTradeHistory(state.analysisError || "-");
        return;
      }
      renderAnalysisExchangeBalances();
      const exchange = activeExchange();
      const apiID = exchange === "binance" ? state.analysis.binance_api_id : (exchange === "gate" ? state.analysis.gate_api_id : state.analysis.api_id);
      const envName = normalizeTradeEnvironment(state.analysis.env || positionEnvironment()) === "live" ? "实盘" : "模拟盘";
      $("analysis-updated").textContent = shanghaiTime(state.analysis.refreshed_at);
      $("analysis-api-badge").textContent = exchangeLabel(exchange) + " " + asText(apiDisplayName(apiID, exchange, state.analysis.env)) + " · " + envName;
      $("analysis-api-badge").hidden = !apiID;
      $("analysis-cache-status").textContent = state.analysis.cache && state.analysis.cache.stale ? "缓存数据（上游暂不可用，订单时间可能落后）" : "";
      refreshAnalysisConnectionStatus();
      renderAnalysisExchangeStats("okx", "");
      renderAnalysisExchangeStats("binance", "");
      renderAnalysisExchangeStats("gate", "");
      renderAnalysisSymbolStats("");
      renderAnalysisTradeHistory("");
    }

    function renderAnalysisSymbolStats(errorText) {
      const rowsEl = $("analysis-symbol-stats-rows");
      const status = $("analysis-symbol-stats-status");
      if (!rowsEl) return;
      const colspan = 13;
      if (errorText) {
        rowsEl.innerHTML = '<tr><td colspan="' + colspan + '" class="muted">' + escapeHTML(errorText) + '</td></tr>';
        if (status) status.textContent = "-";
        return;
      }
      if (!state.analysis) {
        rowsEl.innerHTML = '<tr><td colspan="' + colspan + '" class="muted">正在加载币对盈亏分析…</td></tr>';
        if (status) status.textContent = "正在加载…";
        return;
      }
      const exchange = activeExchange();
      const rows = (Array.isArray(state.analysis.symbols) ? state.analysis.symbols : [])
        .filter((row) => normalizeExchange(row && row.exchange) === exchange)
        .slice()
        .sort((left, right) => {
          const pnlDifference = Number(right && right.net_pnl || 0) - Number(left && left.net_pnl || 0);
          if (Number.isFinite(pnlDifference) && pnlDifference !== 0) return pnlDifference;
          return String(left && left.inst_id || "").localeCompare(String(right && right.inst_id || ""));
        });
      if (status) status.textContent = exchangeLabel(exchange) + " · " + balanceWindowLabel(analysisPNLWindowMinutes()) + " · 已平仓 · " + rows.length + " 个币对";
      rowsEl.innerHTML = rows.map((row) => {
        const tone = signedToneClass(row && row.net_pnl);
        const strategy = String(row && row.strategy || "");
        const side = String(row && row.side || "");
        return "<tr>" +
          "<td>" + analysisTradeSymbolHTML(row) + "</td>" +
          "<td>" + escapeHTML(asText(row && row.trade_count || 0)) + "</td>" +
          "<td>" + escapeHTML(side === "mixed" ? "多种" : analysisPositionSideText(side)) + "</td>" +
          "<td>" + escapeHTML(strategy === "mixed" ? "多种" : analysisStrategyText(row)) + "</td>" +
          "<td>" + escapeHTML(Number(row && row.avg_holding_seconds) > 0 ? formatHoldingSeconds(row.avg_holding_seconds) : "-") + "</td>" +
          "<td>" + escapeHTML(Number(row && row.avg_leverage) > 0 ? formatNumber(row.avg_leverage) + "x" : "-") + "</td>" +
          "<td>" + escapeHTML(asText(row && row.wins || 0)) + " / " + escapeHTML(asText(row && row.losses || 0)) + "</td>" +
          "<td>" + escapeHTML(formatPct(row && row.win_rate)) + "</td>" +
          "<td>" + escapeHTML(formatUSDTAmount(row && row.gross_profit)) + "</td>" +
          "<td>" + escapeHTML(formatUSDTAmount(row && row.gross_loss)) + "</td>" +
          "<td>" + escapeHTML(formatUSDTAmount(row && row.closed_fees)) + "</td>" +
          "<td" + (tone ? ' class="' + tone + '"' : "") + ">" + escapeHTML(formatUSDTAmount(row && row.net_pnl)) + "</td>" +
          "<td>" + escapeHTML(formatUSDTAmount(row && row.closed_turnover)) + "</td>" +
          "</tr>";
      }).join("") || '<tr><td colspan="' + colspan + '" class="muted">所选周期内暂无已平仓币对盈亏</td></tr>';
    }

    function renderAnalysisExchangeStats(exchange, errorText) {
      const normalized = normalizeExchange(exchange);
      const prefix = normalized === "binance" ? "analysis-binance" : (normalized === "gate" ? "analysis-gate" : "analysis-okx");
      const positionSummary = analysisPositionSummary(normalized, state.analysisAccountPositions);
      if (errorText || !state.analysis) {
        $(prefix + "-net-pnl").textContent = "-";
        $(prefix + "-win-rate").textContent = "-";
        $(prefix + "-profit-factor").textContent = "-";
        $(prefix + "-payoff-ratio").textContent = "-";
        $(prefix + "-trades").textContent = "-";
        $(prefix + "-turnover").textContent = "-";
        $(prefix + "-fees").textContent = "-";
        $(prefix + "-position-count").textContent = positionSummary.ready ? asText(positionSummary.count) : "-";
        $(prefix + "-position-upl").textContent = positionSummary.ready ? formatUSDTAmount(positionSummary.upl) : "-";
        $(prefix + "-position-upl").className = ["value", positionSummary.ready ? signedToneClass(positionSummary.upl) : ""].filter(Boolean).join(" ");
        return;
      }
      const summary = analysisExchangeSummary(normalized);
      $(prefix + "-net-pnl").textContent = formatUSDTAmount(summary.net_pnl);
      $(prefix + "-win-rate").textContent = formatPct(summary.win_rate);
      $(prefix + "-profit-factor").textContent = formatFactor(summary);
      $(prefix + "-payoff-ratio").textContent = formatNumber(summary.payoff_ratio);
      $(prefix + "-trades").textContent = asText(summary.trade_count || 0);
      $(prefix + "-turnover").textContent = formatUSDTAmount(summary.closed_turnover ?? 0);
      $(prefix + "-fees").textContent = formatUSDTAmount(summary.closed_fees ?? 0);
      $(prefix + "-position-count").textContent = positionSummary.ready ? asText(positionSummary.count) : "-";
      $(prefix + "-position-upl").textContent = positionSummary.ready ? formatUSDTAmount(positionSummary.upl) : "-";
      $(prefix + "-position-upl").className = ["value", positionSummary.ready ? signedToneClass(positionSummary.upl) : ""].filter(Boolean).join(" ");
    }

    function analysisExchangeSummary(exchange) {
      const summaries = state.analysis && Array.isArray(state.analysis.exchange_summaries) ? state.analysis.exchange_summaries : [];
      const found = summaries.find((row) => normalizeExchange(row.exchange) === normalizeExchange(exchange));
      return found || { exchange: normalizeExchange(exchange), trade_count: 0, wins: 0, losses: 0, net_pnl: 0, fees: 0, turnover: 0, win_rate: 0, profit_factor: 0, payoff_ratio: 0 };
    }

    function analysisPositionRows(exchange, snapshot) {
      const rows = snapshot && Array.isArray(snapshot.positions) ? snapshot.positions : [];
      return rows.filter((row) => normalizeExchange(row._exchange || "okx") === normalizeExchange(exchange));
    }

    function analysisPositionSummary(exchange, response = state.analysisPositions) {
      const normalized = normalizeExchange(exchange);
      const exchangeResult = response && Array.isArray(response.exchanges)
        ? response.exchanges.find((result) => normalizeExchange(result && result.exchange) === normalized)
        : null;
      const ready = !!(exchangeResult && exchangeResult.ok);
      const rows = ready ? analysisPositionRows(normalized, response) : [];
      return {
        ready: ready,
        count: rows.length,
        upl: ready ? positionSum(rows, "upl") : null
      };
    }

    function analysisTradesForActiveExchange() {
      const exchange = activeExchange();
      const closedRows = state.analysis && Array.isArray(state.analysis.trades) ? state.analysis.trades : [];
      return closedRows
        .filter((row) => normalizeExchange(row.exchange) === exchange)
        .filter((row) => !zeroTime(row && row.exit_time))
        .sort((left, right) => {
          const leftValue = analysisTradeTimestamp(left, "exit_time") || 0;
          const rightValue = analysisTradeTimestamp(right, "exit_time") || 0;
          return rightValue - leftValue;
        });
    }

    function analysisTradeTimestamp(row, field) {
      const value = row && row[field];
      if (zeroTime(value)) return null;
      const timestamp = new Date(value).getTime();
      return Number.isFinite(timestamp) ? timestamp : null;
    }

    function analysisTradeTimeBounds(rows, field) {
      let min = Infinity;
      let max = -Infinity;
      (Array.isArray(rows) ? rows : []).forEach((row) => {
        const timestamp = analysisTradeTimestamp(row, field);
        if (timestamp === null) return;
        min = Math.min(min, timestamp);
        max = Math.max(max, timestamp);
      });
      if (!Number.isFinite(min) || !Number.isFinite(max)) return { start: "", end: "" };
      return { start: new Date(min).toISOString(), end: new Date(max).toISOString() };
    }

    function analysisTradeSum(rows, field, fallback) {
      let total = 0;
      let found = false;
      (Array.isArray(rows) ? rows : []).forEach((row) => {
        const raw = row && row[field];
        if (raw === null || raw === undefined || String(raw).trim() === "") {
          if (fallback !== undefined) {
            total += fallback;
            found = true;
          }
          return;
        }
        const value = Number(raw);
        if (Number.isFinite(value)) {
          total += value;
          found = true;
        } else if (fallback !== undefined) {
          total += fallback;
          found = true;
        }
      });
      return found ? total : "";
    }

    function analysisTradeWeightedAverage(rows, field) {
      let weightedTotal = 0;
      let weight = 0;
      let fallbackTotal = 0;
      let fallbackCount = 0;
      (Array.isArray(rows) ? rows : []).forEach((row) => {
        const raw = row && row[field];
        if (raw === null || raw === undefined || String(raw).trim() === "") return;
        const value = Number(raw);
        if (!Number.isFinite(value)) return;
        const quantity = Number(row && row.qty);
        if (Number.isFinite(quantity) && quantity > 0) {
          weightedTotal += value * quantity;
          weight += quantity;
          return;
        }
        fallbackTotal += value;
        fallbackCount++;
      });
      if (weight > 0) return weightedTotal / weight;
      return fallbackCount > 0 ? fallbackTotal / fallbackCount : "";
    }

    function analysisTradeUniformField(rows, field, normalizer) {
      const values = (Array.isArray(rows) ? rows : []).map((row) => {
        const raw = row && row[field];
        return raw === null || raw === undefined ? "" : String(raw).trim();
      });
      const present = values.filter((value) => value !== "").map((value) => normalizer ? normalizer(value) : value);
      if (!present.length) return "";
      return present.every((value) => value === present[0]) && present.length === values.length ? present[0] : "mixed";
    }

    function analysisTradeUniformNumber(rows, field) {
      const values = (Array.isArray(rows) ? rows : []).map((row) => {
        const raw = row && row[field];
        return raw === null || raw === undefined || String(raw).trim() === "" ? NaN : Number(raw);
      });
      if (!values.length || values.some((value) => !Number.isFinite(value))) return values.length ? "mixed" : "";
      return values.every((value) => value === values[0]) ? values[0] : "mixed";
    }

    function analysisTradeMaxPrecision(rows) {
      const values = (Array.isArray(rows) ? rows : []).map((row) => {
        const raw = row && row.price_precision;
        return raw === null || raw === undefined || String(raw).trim() === "" ? NaN : Number(raw);
      }).filter((value) => Number.isFinite(value) && value >= 0);
      return values.length ? Math.max.apply(null, values) : undefined;
    }

    function aggregateAnalysisTradeGroup(members) {
      const first = members[0] || {};
      const entryBounds = analysisTradeTimeBounds(members, "entry_time");
      const exitBounds = analysisTradeTimeBounds(members, "exit_time");
      const side = analysisTradeUniformField(members, "side", (value) => value.toLowerCase());
      const gamma = analysisTradeUniformField(members, "gamma_direction", (value) => value.toLowerCase());
      const strategy = analysisTradeUniformField(members, "strategy", (value) => value.toLowerCase());
      const exitSource = analysisTradeUniformField(members, "exit_source", (value) => value.toLowerCase());
      const feeCcy = analysisTradeUniformField(members, "fee_ccy", (value) => value.toUpperCase());
      return Object.assign({}, first, {
        aggregate_count: members.length,
        aggregate_key: "aggregate:" + members.map((row) => analysisTradeRowKey(row)).join("||"),
        aggregate_members: members.slice(),
        entry_time: entryBounds.start || first.entry_time || "",
        entry_time_end: entryBounds.end || entryBounds.start || first.entry_time || "",
        exit_time: exitBounds.start || first.exit_time || "",
        exit_time_end: exitBounds.end || exitBounds.start || first.exit_time || "",
        side: side,
        gamma_direction: gamma,
        strategy: strategy,
        exit_source: exitSource,
        min_holding_violation: members.some((row) => !!(row && row.min_holding_violation)),
        entry_px: analysisTradeWeightedAverage(members, "entry_px"),
        exit_px: analysisTradeWeightedAverage(members, "exit_px"),
        qty: analysisTradeSum(members, "qty"),
        margin: analysisTradeSum(members, "margin"),
        leverage: analysisTradeUniformNumber(members, "leverage"),
        realized_pnl: analysisTradeSum(members, "realized_pnl"),
        fee: analysisTradeSum(members, "fee"),
        fee_ccy: feeCcy === "mixed" ? "" : feeCcy,
        net_pnl: analysisTradeSum(members, "net_pnl"),
        turnover: analysisTradeSum(members, "turnover"),
        fill_count: analysisTradeSum(members, "fill_count", 1),
        price_precision: analysisTradeMaxPrecision(members)
      });
    }

    function aggregateAnalysisTrades(rows) {
      const groups = [];
      const lastGroupBySymbol = new Map();
      (Array.isArray(rows) ? rows : []).forEach((row) => {
        const symbol = String(row && row.inst_id || "").trim().toUpperCase();
        const exitTimestamp = analysisTradeTimestamp(row, "exit_time");
        if (!symbol || exitTimestamp === null) {
          groups.push({ members: [row] });
          return;
        }
        const previous = lastGroupBySymbol.get(symbol);
        if (previous && Math.abs(exitTimestamp - previous.anchor) <= analysisTradeAggregateWindowMs) {
          previous.members.push(row);
          return;
        }
        const group = { anchor: exitTimestamp, members: [row] };
        groups.push(group);
        lastGroupBySymbol.set(symbol, group);
      });
      return groups.map((group) => group.members.length > 1 ? aggregateAnalysisTradeGroup(group.members) : group.members[0]);
    }

    function analysisTradesForDisplay() {
      const rows = analysisTradesForActiveExchange();
      return state.analysisTradeAggregate ? aggregateAnalysisTrades(rows) : rows;
    }

    function analysisTradeColumnIDs() {
      return analysisTradeColumnDefs.map((col) => col.id);
    }

    function normalizeAnalysisTradeColumnOrder(order) {
      const valid = new Set(analysisTradeColumnIDs());
      const next = [];
      const source = Array.isArray(order) ? order : [];
      const hadEntryTime = source.some((id) => String(id || "").trim() === "entry_time");
      source.forEach((id) => {
        id = String(id || "").trim();
        if (!id || id === "order_id" || !valid.has(id) || next.includes(id)) return;
        next.push(id);
      });
      const defaultColumnIDs = analysisTradeColumnIDs();
      defaultColumnIDs.forEach((id, defaultIndex) => {
        if (next.includes(id)) return;
        const previous = defaultColumnIDs.slice(0, defaultIndex).reverse().find((candidate) => next.includes(candidate));
        const insertIndex = previous ? next.indexOf(previous) + 1 : next.length;
        next.splice(insertIndex, 0, id);
      });
      if (!source.some((id) => String(id || "").trim() === "gamma")) {
        const gammaIndex = next.indexOf("gamma");
        if (gammaIndex >= 0) next.splice(gammaIndex, 1);
        const sideIndex = next.indexOf("side");
        next.splice(sideIndex >= 0 ? sideIndex + 1 : 0, 0, "gamma");
      }
      if (!source.some((id) => String(id || "").trim() === "strategy")) {
        const strategyIndex = next.indexOf("strategy");
        if (strategyIndex >= 0) next.splice(strategyIndex, 1);
        const gammaIndex = next.indexOf("gamma");
        next.splice(gammaIndex >= 0 ? gammaIndex + 1 : 0, 0, "strategy");
      }
      if (!source.some((id) => String(id || "").trim() === "exit_source")) {
        const exitSourceIndex = next.indexOf("exit_source");
        if (exitSourceIndex >= 0) next.splice(exitSourceIndex, 1);
        const strategyIndex = next.indexOf("strategy");
        next.splice(strategyIndex >= 0 ? strategyIndex + 1 : 0, 0, "exit_source");
      }
      if (!hadEntryTime) {
        const entryIndex = next.indexOf("entry_time");
        if (entryIndex >= 0) next.splice(entryIndex, 1);
        const exitIndex = next.indexOf("exit_time");
        next.splice(exitIndex >= 0 ? exitIndex : 0, 0, "entry_time");
      }
      return next;
    }

    function currentAnalysisTradeColumnOrder() {
      let raw = null;
      let parsed = null;
      try {
        raw = window.localStorage.getItem(analysisTradeColumnStorageKey);
        parsed = raw ? JSON.parse(raw) : null;
      } catch (_) {
        parsed = null;
      }
      const normalized = normalizeAnalysisTradeColumnOrder(parsed);
      try {
        if (JSON.stringify(parsed) !== JSON.stringify(normalized)) {
          window.localStorage.setItem(analysisTradeColumnStorageKey, JSON.stringify(normalized));
        }
      } catch (_) {}
      return normalized;
    }

    function setAnalysisTradeColumnOrder(order) {
      const normalized = normalizeAnalysisTradeColumnOrder(order);
      try {
        window.localStorage.setItem(analysisTradeColumnStorageKey, JSON.stringify(normalized));
      } catch (_) {}
      return normalized;
    }

    function currentAnalysisTradeColumns() {
      const byID = {};
      analysisTradeColumnDefs.forEach((col) => { byID[col.id] = col; });
      return currentAnalysisTradeColumnOrder().map((id) => byID[id]).filter(Boolean);
    }

    function analysisTradeColumnCount() {
      return currentAnalysisTradeColumnOrder().length;
    }

    function analysisAmountText(value) {
      if (value === null || value === undefined || String(value).trim() === "") return "-";
      const formatted = formatNumber(value);
      if (formatted === "-") return asText(value);
      return formatted;
    }

    function analysisFixed2Text(value) {
      return formatUSDTAmount(value);
    }

    function analysisPriceText(row, value) {
      if (value === null || value === undefined || String(value).trim() === "") return "-";
      return formatFixedPrecision(value, row && row.price_precision, formatNumber);
    }

    function analysisTradeTimeRangeText(row, field) {
      const start = analysisTimeText(row && row[field]);
      if (!row || !row.aggregate_count || !row[field + "_end"]) return start;
      const end = analysisTimeText(row[field + "_end"]);
      return start === "-" || end === "-" || start === end ? start : start + " ~ " + end;
    }

    function analysisTradeHoldingSeconds(row, nowMs) {
      const entry = analysisTradeTimestamp(row, "entry_time");
      if (entry === null) return null;
      const exit = analysisTradeTimestamp(row, "exit_time");
      const end = exit === null ? (Number.isFinite(nowMs) ? nowMs : Date.now()) : exit;
      return Math.max(0, (end - entry) / 1000);
    }

    function analysisTradeHoldingTimeText(row) {
      if (!row) return "-";
      const members = row.aggregate_count && Array.isArray(row.aggregate_members) ? row.aggregate_members : [row];
      const nowMs = Date.now();
      const values = members.map((member) => analysisTradeHoldingSeconds(member, nowMs)).filter((value) => value !== null);
      if (!values.length) return "-";
      const min = Math.min.apply(null, values);
      const max = Math.max.apply(null, values);
      const text = min === max ? formatHoldingSeconds(min) : formatHoldingSeconds(min) + " ~ " + formatHoldingSeconds(max);
      const open = members.some((member) => analysisTradeTimestamp(member, "exit_time") === null);
      return open ? "持仓中 · " + text : text;
    }

    function analysisTradeLeverageText(row) {
      const value = String(row && row.leverage || "").toLowerCase();
      if (value === "mixed") return "多种";
      return row && row.leverage ? asText(row.leverage) + "x" : "-";
    }

    function tradeFeeText(row) {
      const fee = analysisFixed2Text(row && row.fee);
      const ccy = row && row.fee_ccy ? String(row.fee_ccy).trim() : "";
      if (fee === "-") return "-";
      return ccy && ccy.toUpperCase() !== "USDT" ? fee + " " + ccy : fee;
    }

    function analysisInstIDText(instID) {
      const original = String(instID || "").trim();
      if (!original) return "-";
      let value = original.toUpperCase();
      const colon = value.lastIndexOf(":");
      if (colon >= 0) value = value.slice(colon + 1);
      value = value.replace(/\.P$/, "").replace(/\.PERP$/, "").replace(/PERP$/, "");
      if (value.endsWith("-USDT-SWAP") || value.endsWith("-USDC-SWAP")) {
        return value.split("-")[0] || original;
      }
      if (value.endsWith("USDT") && value.length > 4) return value.slice(0, -4).replace(/[-_/]+$/, "") || original;
      if (value.endsWith("USDC") && value.length > 4) return value.slice(0, -4).replace(/[-_/]+$/, "") || original;
      return value.replace(/[-_/]+$/, "") || original;
    }

    function analysisGateChartSymbol(instID) {
      let value = String(instID || "").trim().toUpperCase();
      const colon = value.lastIndexOf(":");
      if (colon >= 0) value = value.slice(colon + 1);
      value = value.replace(/\.(P|PERP)$/, "").replace(/[-_]?(PERP|SWAP)$/, "");
      value = value.replace(/[-_/]+/g, "");
      return /^[A-Z0-9]+USDT$/.test(value) && value.length > 4 ? value : "";
    }

    function analysisTradeRowKey(row) {
      if (row && row.aggregate_key) return String(row.aggregate_key);
      return [row && row.inst_id, row && row.side, row && row.entry_time, row && row.exit_time, row && row.entry_px, row && row.exit_px, row && row.net_pnl].map((value) => String(value == null ? "" : value)).join("|");
    }

    function tradeChartRowKey(row) {
      return [
        analysisTradeRowKey(row),
        row && row.ord_id,
        row && row.trade_id,
        row && row.fill_time,
        row && row.fill_px,
        row && row.position_effect,
        row && row.operation,
        row && row.operation_source
      ].map((value) => String(value == null ? "" : value)).join("|");
    }

    function tradeChartFocusTime(row) {
      return row && (row.fill_time || row.exit_time || row.entry_time) ? (row.fill_time || row.exit_time || row.entry_time) : "";
    }

    function tradeChartPayloadRow(item) {
      const rawEffect = String(item && item.position_effect || "").trim().toLowerCase();
      const isRawFill = !!(item && (item.fill_time || rawEffect));
      const isClose = rawEffect === "close";
      return {
        exchange: String(item && item.exchange || "").trim() ? normalizeExchange(item && item.exchange) : "",
        inst_id: String(item && item.inst_id || ""),
        side: String(item && (item.side || item.pos_side) || "").toLowerCase(),
        entry_time: isRawFill ? (isClose ? "" : item.fill_time || "") : item && item.entry_time || "",
        exit_time: isRawFill ? (isClose ? item.fill_time || "" : "") : item && item.exit_time || "",
        entry_px: isRawFill ? (isClose ? "" : item.fill_px) : item && item.entry_px,
        exit_px: isRawFill ? (isClose ? item.fill_px : "") : item && item.exit_px,
        row_key: tradeChartRowKey(item),
        ord_id: String(item && (item.ord_id || item.entry_ord_id || item.exit_ord_id) || ""),
        entry_ord_id: String(item && item.entry_ord_id || ""),
        exit_ord_id: String(item && item.exit_ord_id || ""),
        trade_id: String(item && item.trade_id || ""),
        position_effect: rawEffect,
        operation: String(item && item.operation || "").trim().toLowerCase(),
        operation_source: String(item && item.operation_source || "").trim().toLowerCase(),
        fill_sz: item && (item.fill_sz || item.qty) || "",
        qty: item && item.qty || "",
        turnover: item && item.turnover || "",
        notional_usdt: item && (item.notional_usdt || item.notional || item.turnover) || "",
        margin_usdt: item && (item.margin_usdt || item.margin) || "",
        fill_pnl: item && (item.fill_pnl || item.realized_pnl) || "",
        fee: item && item.fee || "",
        fee_ccy: item && item.fee_ccy || "",
        net_pnl: item && item.net_pnl || ""
      };
    }

    function analysisTradeSymbolHTML(row) {
      const text = analysisInstIDText(row && row.inst_id);
      const exchange = activeExchange();
      if (exchange !== "gate" && exchange !== "binance") return escapeHTML(text);
      const symbol = analysisGateChartSymbol(row && row.inst_id);
      if (!symbol) return escapeHTML(text);
      const base = document.querySelector('meta[name="app-base"]')?.content || "/";
      const href = base + "bubbles?symbol=" + encodeURIComponent(symbol);
      return '<a class="analysis-symbol-link" target="_blank" rel="noopener" href="' + escapeHTML(href) + '" title="在新标签页打开 ' + escapeHTML(symbol) + ' 气泡图，查看历史报警和实际开平仓点">' + escapeHTML(text) + '</a>';
    }

    function analysisPositionKlineURL() {
      const marker = "/tvbot/";
      const start = location.pathname.indexOf(marker);
      const base = start >= 0 ? location.pathname.slice(0, start) : "";
      return new URL(base + "/alerts/chart", window.location.origin);
    }

    function buildPositionChartURL(symbol, exchange, trades, selectedRow) {
      const normalizedSymbol = analysisGateChartSymbol(symbol);
      if (!normalizedSymbol) return null;
      const rawExchange = String(exchange || (selectedRow && selectedRow.exchange) || "").trim();
      const normalizedExchange = rawExchange ? normalizeExchange(rawExchange) : "";
      const tokenSource = window.crypto && typeof window.crypto.randomUUID === "function" ? window.crypto.randomUUID() : (Date.now().toString(36) + "-" + Math.random().toString(36).slice(2));
      const token = tokenSource.replace(/[^A-Za-z0-9_-]/g, "");
      const payload = {
        version: 1,
        created_at: Date.now(),
        exchange: normalizedExchange,
        symbol: normalizedSymbol,
        focus_at: tradeChartFocusTime(selectedRow),
        selected_key: selectedRow ? tradeChartRowKey(selectedRow) : "",
        rows: (Array.isArray(trades) ? trades : []).map((item) => tradeChartPayloadRow(item))
      };
      const url = analysisPositionKlineURL();
      url.searchParams.set("position", "1");
      if (normalizedExchange) url.searchParams.set("exchange", normalizedExchange);
      url.searchParams.set("symbol", normalizedSymbol);
      if (!payload.rows.length) return url;
      try {
        window.localStorage.setItem("tvbot.analysisChart." + token, JSON.stringify(payload));
      } catch (_) {
        return null;
      }
      url.searchParams.set("trade_ref", token);
      if (payload.focus_at) url.searchParams.set("focus_at", payload.focus_at);
      return url;
    }

    async function openSharedPositionKlineDialog(options) {
      const config = options || {};
      const symbol = String(config.symbol || "");
      const exchange = normalizeExchange(config.exchange || activeExchange());
      const initialRows = Array.isArray(config.initialRows) ? config.initialRows : [];
      const dialog = $("position-symbol-dialog");
      const title = $("position-symbol-dialog-title");
      const status = $("position-symbol-dialog-status");
      const frame = $("position-symbol-chart-frame");
      const sequence = ++positionSymbolDetailsSequence;
      if (title) title.textContent = String(config.label || symbol) + " · " + exchangeLabel(exchange) + " " + String(config.titleSuffix || "持仓详情");
      if (status) status.textContent = String(config.loadingStatus || "正在读取 K 线和开平仓信息…");
      if (frame) frame.src = "about:blank";
      if (dialog) {
        if (dialog.showModal) dialog.showModal();
        else dialog.setAttribute("open", "open");
      }
      const initialURL = buildPositionChartURL(symbol, exchange, initialRows, initialRows[0]);
      if (frame && initialURL) frame.src = initialURL.toString();
      if (status) status.textContent = "正在加载 K 线…";
      try {
        const rows = typeof config.loadRows === "function" ? await config.loadRows() : initialRows;
        if (sequence !== positionSymbolDetailsSequence) return;
        const chartRows = Array.isArray(rows) ? rows : [];
        const chartURL = buildPositionChartURL(symbol, exchange, chartRows, chartRows[0]);
        if (frame && chartURL) frame.src = chartURL.toString();
        if (status) status.textContent = String(config.loadedStatus || "K 线已加载 · 开平仓标记 " + chartRows.length + " 个");
      } catch (err) {
        if (sequence !== positionSymbolDetailsSequence) return;
        if (status) status.textContent = String(config.errorStatus || "K 线加载完成；开平仓信息读取失败");
        toast(err && err.message ? err.message : "K 线下单信息读取失败");
      }
    }

    function positionSymbolTradeRows(row, includeAnalysis) {
      const exchange = normalizeExchange(row && row._exchange || activeExchange());
      const apiID = String(row && row._api_id || "").trim();
      const symbol = analysisGateChartSymbol(row && row.instId);
      // Position charts must be grounded in exchange fills returned by the
      // analysis endpoint. Do not synthesize an opening marker from the
      // current position snapshot: its average price is not an order fill.
      const source = includeAnalysis !== false
        ? (Array.isArray(state.analysisFills) && state.analysisFills.length ? state.analysisFills : (state.analysis && Array.isArray(state.analysis.trades) ? state.analysis.trades : []))
        : [];
      const trades = source
        .filter((item) => normalizeExchange(item && item.exchange) === exchange)
        .filter((item) => analysisGateChartSymbol(item && item.inst_id) === symbol)
        .filter((item) => !apiID || !item.api_id || String(item.api_id).trim() === apiID)
        .filter((item) => String(item && item.position_effect || "").trim().toLowerCase() === "open" || String(item && item.position_effect || "").trim().toLowerCase() === "close")
        .filter((item) => String(item && (item.trade_id || item.ord_id) || "").trim())
        .map((item) => {
          const positionSide = String(item && item.pos_side || "").trim().toLowerCase();
          if (positionSide === "short" || positionSide === "long") return Object.assign({}, item, { side: positionSide });
          const effect = String(item && item.position_effect || "").trim().toLowerCase();
          const orderSide = String(item && item.side || "").trim().toLowerCase();
          const side = effect === "open"
            ? (orderSide === "buy" ? "long" : orderSide === "sell" ? "short" : "")
            : (orderSide === "sell" ? "long" : orderSide === "buy" ? "short" : "");
          return Object.assign({}, item, { side });
        })
        .filter((item) => item.side)
        .slice()
        .sort((a, b) => String(b && b.fill_time || "").localeCompare(String(a && a.fill_time || "")));
      return trades;
    }

    async function loadPositionSymbolAnalysis(row) {
      const qs = new URLSearchParams({
        price_days: "3",
        pnl_minutes: String(analysisPNLWindowMinutes()),
        exchange: normalizeExchange(row && row._exchange || activeExchange()),
        inst_id: String(row && row.instId || ""),
        api_id: String(row && row._api_id || ""),
        page_size: "1000"
      });
      const exchange = qs.get("exchange");
      const env = positionEnvironment();
      qs.set("env", env);
      const apiID = qs.get("api_id");
      if (apiID && exchange !== "okx") {
        qs.set(analysisAccountParams[exchange], apiID);
        qs.delete("api_id");
      }
      const result = await api("/tvbot/analysis/fills?" + qs.toString());
      state.analysisFills = Array.isArray(result.trades) ? result.trades : [];
    }

    function closePositionSymbolDetails() {
      positionSymbolDetailsSequence++;
      const dialog = $("position-symbol-dialog");
      if (dialog && dialog.close) dialog.close();
      else if (dialog) dialog.removeAttribute("open");
      const frame = $("position-symbol-chart-frame");
      if (frame) frame.src = "about:blank";
    }

    function analysisPositionSideText(side) {
      if (String(side || "").toLowerCase() === "mixed") return "多种";
      return positionDirectionText(side);
    }

    function analysisPositionSideToneClass(side) {
      const value = String(side || "").toLowerCase();
      if (value === "long") return "signed-profit";
      if (value === "short") return "signed-loss";
      return "";
    }

    function analysisGammaDirectionText(row) {
      const value = String(row && row.gamma_direction || "").trim().toLowerCase();
      if (value === "forward") return "正向开仓";
      if (value === "reverse") return "反向开仓";
      if (value === "mixed") return "多种";
      return "-";
    }

    function analysisGammaFlipSnapshotText(row) {
      const members = row && row.aggregate_count && Array.isArray(row.aggregate_members) ? row.aggregate_members : [row || {}];
      const snapshots = members.map((member) => member && member.gamma_flip_snapshot).filter((snapshot) => snapshot && snapshot.time);
      if (!snapshots.length) return "-";
      const signature = (snapshot) => [snapshot.symbol, snapshot.time, snapshot.gamma_value, snapshot.gamma_flip, snapshot.flip_state].join("|");
      if (snapshots.length !== members.length || new Set(snapshots.map(signature)).size > 1) return "多时点";
      const snapshot = snapshots[0];
      const gamma = formatUSD(snapshot.gamma_value);
      const flip = snapshot.gamma_flip === null || snapshot.gamma_flip === undefined ? "Flip —" : "Flip " + formatNumber(snapshot.gamma_flip);
      return (snapshot.symbol || "Gamma") + " " + gamma + " / " + flip + " / " + analysisTimeText(snapshot.time);
    }

    function analysisStrategyText(row) {
      const value = String(row && row.strategy || "").trim().toLowerCase();
      if (value === "trend") return "趋势策略";
      if (value === "scalp") return "震荡策略";
      if (value === "transition") return "过渡策略";
      if (value === "manual") return "爆仓策略（手动）";
      if (value === "aggressive") return "爆仓策略（激进）";
      if (value === "steady") return "爆仓策略（稳健）";
      if (value === "alert") return "爆仓策略（预警）";
      if (value === "value_area") return "价值区策略";
      if (value === "tradingview") return "TradingView策略";
      if (value === "position_monitor") return "持仓监控策略";
      if (value === "stop_loss_webhook") return "止损策略";
      if (value === "take_profit_webhook") return "止盈策略";
      if (value === "analysis_manual") return "分析手动策略";
      if (value === "mixed") return "多种";
      return "-";
    }

    function analysisExitSourceText(row) {
      const source = String(row && row.exit_source || "").trim().toLowerCase();
      let label = "未识别";
      if (source === "auto") label = "TVBot自动";
      else if (source === "manual") label = "手动";
      else if (source === "monitor") label = "成交监听";
      else if (source === "exchange") label = "交易所/外部";
      else if (source === "mixed") label = "多种";
      const violation = !!(row && row.min_holding_violation);
      return violation ? label + " · <15分钟" : label;
    }

    function analysisPnLRatioValue(row) {
      const pnl = Number(row && row.net_pnl);
      const margin = Number(row && row.margin);
      if (!Number.isFinite(pnl) || !Number.isFinite(margin) || margin === 0) return null;
      return pnl / margin;
    }

    function analysisPnLRatioText(row) {
      const ratio = analysisPnLRatioValue(row);
      return ratio === null ? "-" : formatPct(ratio);
    }

    function analysisRecordPnLRatioValue(row) {
      const pnl = Number(row && row.fill_pnl);
      const margin = Number(row && row.margin);
      if (!Number.isFinite(pnl) || !Number.isFinite(margin) || margin <= 0) return null;
      return pnl / margin;
    }

    function analysisRecordPnLRatioText(row) {
      const ratio = analysisRecordPnLRatioValue(row);
      return ratio === null ? "-" : formatPct(ratio);
    }

    function renderAnalysisTradeHead() {
      const head = $("analysis-trade-head");
      const cols = $("analysis-trade-cols");
      const columns = currentAnalysisTradeColumns();
      if (cols) {
        cols.innerHTML = columns.map((col) => '<col class="' + escapeHTML(col.colClass || "") + '">').join("");
      }
      if (!head) return;
      head.innerHTML = "<tr>" + columns.map((col) =>
        '<th draggable="true" data-analysis-trade-column="' + escapeHTML(col.id) + '" title="拖动调整栏目顺序">' + escapeHTML(col.title) + "</th>"
      ).join("") + "</tr>";
    }

    function analysisTradeCellHTML(col, row) {
      const classes = [];
      if (col.tdClass) classes.push(col.tdClass);
      if (col.signedField) {
        const tone = signedToneClass(row && row[col.signedField]);
        if (tone) classes.push(tone);
      }
      if (col.toneClass) {
        const tone = col.toneClass(row || {});
        if (tone) classes.push(tone);
      }
      const classAttr = classes.length ? ' class="' + classes.map(escapeHTML).join(" ") + '"' : "";
      let content;
      content = col.renderHTML ? col.renderHTML(row || {}) : escapeHTML(col.render(row || {}));
      return "<td" + classAttr + ">" + content + "</td>";
    }

    function renderAnalysisTradeAggregateToggle() {
      const button = $("analysis-trade-aggregate-toggle");
      if (!button) return;
      const enabled = !!state.analysisTradeAggregate;
      button.setAttribute("aria-pressed", enabled ? "true" : "false");
      button.classList.toggle("primary", enabled);
      button.setAttribute("aria-label", enabled ? "关闭按币对和平仓时间聚合订单" : "开启按币对和平仓时间聚合订单");
      button.title = enabled ? "关闭按币对和平仓时间聚合订单" : "按币对和平仓时间聚合订单";
    }

    function renderAnalysisTradeHistory(errorText) {
      const exchange = activeExchange();
      const label = exchangeLabel(exchange);
      const section = $("analysis-trade-history-section");
      const title = $("analysis-trade-history-title");
      const status = $("analysis-trade-history-status");
      const rowsEl = $("analysis-trade-rows");
      const pageInfo = $("analysis-trade-page-info");
      const prev = $("analysis-trade-prev");
      const next = $("analysis-trade-next");
      if (section) section.hidden = false;
      if (title) title.textContent = label + " 逐笔持仓盈亏";
      renderAnalysisTradeHead();
      const columns = currentAnalysisTradeColumns();
      const columnCount = analysisTradeColumnCount();
      if (!rowsEl) return;
      if (errorText || !state.analysis) {
        const message = errorText || "正在加载逐笔持仓记录…";
        rowsEl.innerHTML = '<tr><td colspan="' + columnCount + '" class="muted">' + escapeHTML(message) + '</td></tr>';
        if (status) status.textContent = message;
        if (pageInfo) pageInfo.textContent = "-";
        if (prev) prev.disabled = true;
        if (next) next.disabled = true;
        return;
      }
      const packet = state.analysis;
      const rawTrades = analysisTradesForActiveExchange();
      const trades = state.analysisTradeAggregate ? aggregateAnalysisTrades(rawTrades) : rawTrades;
      rowsEl.innerHTML = trades.map((row) => "<tr>" + columns.map((col) => analysisTradeCellHTML(col, row)).join("") + "</tr>").join("") || '<tr><td colspan="' + columnCount + '" class="muted">暂无逐笔持仓记录</td></tr>';
      const total = Number(packet.total || 0);
      const pages = Math.max(1, Number(packet.total_pages || 1));
      state.analysisTradePage = Math.min(Math.max(1, Number(packet.page || 1)), pages);
      const syncNote = packet.sync_state === "syncing" ? " · 正在同步" : packet.sync_state === "failed" ? " · 同步失败，显示本地记录" : "";
      const rowNote = state.analysisTradeAggregate ? "（当前页 " + trades.length + " 组）" : "";
      if (status) {
        status.textContent = balanceWindowLabel(packet.pnl_minutes) + " · 共 " + total + " 笔已平仓持仓" + rowNote + syncNote;
        status.title = packet.sync_error || "";
      }
      if (pageInfo) pageInfo.textContent = total ? "第 " + state.analysisTradePage + " / " + pages + " 页" : "-";
      if (prev) prev.disabled = state.analysisTradePage <= 1;
      if (next) next.disabled = state.analysisTradePage >= pages;
    }

    function changeAnalysisTradePage(delta) {
      const totalPages = Math.max(1, Number(state.analysis && state.analysis.total_pages || 1));
      const nextPage = Math.min(Math.max(1, Number(state.analysisTradePage || 1) + delta), totalPages);
      if (nextPage === Number(state.analysisTradePage || 1)) return;
      state.analysisTradePage = nextPage;
      loadAnalysisTradesPage(nextPage, analysisLoadSequence).catch((err) => {
        state.analysisError = err.message;
        renderAnalysisTradeHistory(err.message);
      });
    }

    function handleAnalysisTradeColumnDragStart(event) {
      const th = event.target.closest("th[data-analysis-trade-column]");
      if (!th) return;
      tableColumnDrag = { tableID: "analysis_trades", columnID: th.dataset.analysisTradeColumn };
      th.classList.add("is-dragging");
      if (event.dataTransfer) {
        event.dataTransfer.effectAllowed = "move";
        event.dataTransfer.setData("text/plain", tableColumnDrag.columnID);
      }
    }

    function handleAnalysisTradeColumnDragOver(event) {
      const th = event.target.closest("th[data-analysis-trade-column]");
      if (!th || !tableColumnDrag || tableColumnDrag.tableID !== "analysis_trades") return;
      event.preventDefault();
      th.classList.add("is-drop-target");
      if (event.dataTransfer) event.dataTransfer.dropEffect = "move";
    }

    function handleAnalysisTradeColumnDragLeave(event) {
      const th = event.target.closest("th[data-analysis-trade-column]");
      if (th) th.classList.remove("is-drop-target");
    }

    function handleAnalysisTradeColumnDragEnd() {
      tableColumnDrag = null;
      clearTableColumnDropTargets();
    }

    function handleAnalysisTradeColumnDrop(event) {
      const th = event.target.closest("th[data-analysis-trade-column]");
      if (!th || !tableColumnDrag || tableColumnDrag.tableID !== "analysis_trades") return;
      event.preventDefault();
      const previousOrder = currentAnalysisTradeColumnOrder();
      const fromIndex = previousOrder.indexOf(tableColumnDrag.columnID);
      const toIndex = previousOrder.indexOf(th.dataset.analysisTradeColumn);
      tableColumnDrag = null;
      clearTableColumnDropTargets();
      if (fromIndex < 0 || toIndex < 0 || fromIndex === toIndex) return;
      const nextOrder = previousOrder.slice();
      const moved = nextOrder.splice(fromIndex, 1)[0];
      nextOrder.splice(toIndex, 0, moved);
      setAnalysisTradeColumnOrder(nextOrder);
      renderAnalysisTradeHistory("");
      toast("栏目顺序已保存");
    }

    function initAnalysisTradeColumnDrag() {
      const head = $("analysis-trade-head");
      if (!head) return;
      head.addEventListener("dragstart", handleAnalysisTradeColumnDragStart);
      head.addEventListener("dragover", handleAnalysisTradeColumnDragOver);
      head.addEventListener("dragleave", handleAnalysisTradeColumnDragLeave);
      head.addEventListener("dragend", handleAnalysisTradeColumnDragEnd);
      head.addEventListener("drop", handleAnalysisTradeColumnDrop);
    }

    function renderAnalysisExchangeBalances() {
      const okxItem = analysisBalanceOverviewExchange("okx");
      const okxBalance = okxItem && okxItem.balance ? okxItem.balance : (state.analysis ? state.analysis.balance : null);
      renderAnalysisBalanceAccountSelectors();
      renderAnalysisOKXBalance(okxItem, okxBalance);
      renderAnalysisBinanceBalance(analysisBalanceOverviewExchange("binance"));
      renderAnalysisGateBalance(analysisBalanceOverviewExchange("gate"));
    }

    function renderAnalysisBalanceAccountSelectors() {
      const env = positionEnvironment();
      if (!state.analysisBalanceAPIIDs[env]) state.analysisBalanceAPIIDs[env] = { okx: "", binance: "", gate: "" };
      ["binance", "gate"].forEach((exchange) => {
        const select = $("analysis-" + exchange + "-account");
        if (!select) return;
        const status = apiKeyStatusForEnv(exchange, env);
        const accounts = (Array.isArray(status.credentials) ? status.credentials : []).filter((account) => account && account.id && account.configured !== false);
        const activeID = String(status.active_id || "").trim();
        if (!state.analysisBalanceAPIIDs[env][exchange] || !accounts.some((account) => account.id === state.analysisBalanceAPIIDs[env][exchange])) {
          state.analysisBalanceAPIIDs[env][exchange] = accounts.some((account) => account.id === activeID)
            ? activeID
            : (accounts.length ? accounts[0].id : "");
        }
        const selectedID = state.analysisBalanceAPIIDs[env][exchange];
        if (!accounts.length) {
          select.innerHTML = '<option value="">未配置账户</option>';
          select.disabled = true;
          return;
        }
        select.innerHTML = accounts.map((account) => {
          const label = String(account.name || account.id);
          return '<option value="' + escapeHTML(account.id) + '">' + escapeHTML(label) + '</option>';
        }).join("");
        select.value = selectedID;
        select.disabled = accounts.length < 2;
      });
    }

    function analysisPeakPositionStatusText(peak) {
      if (!peak) return "暂无峰值记录";
      if (peak.position_status === "missing") return "该权益点没有同时刻的持仓快照";
      if (peak.position_status !== "ok") return "该时刻持仓读取失败，盈亏不可用";
      const positions = Array.isArray(peak.positions) ? peak.positions : [];
      return positions.length ? ("持仓 " + positions.length + " 个") : "该时刻无持仓";
    }

    function analysisPeakPnLText(peak) {
      const totals = peak && Array.isArray(peak.pnl_totals) ? peak.pnl_totals : [];
      if (!peak || peak.position_status !== "ok") return "-";
      if (!totals.length) return "0";
      return totals.map((row) => formatUSDTAmount(row.value) + " " + asText(row.currency)).join(" / ");
    }

    function analysisPeakPositionRows(peak) {
      const positions = peak && Array.isArray(peak.positions) ? peak.positions : [];
      if (!positions.length) return "";
      const rows = positions.map((position) => {
        const ratio = Number(position.pnl_ratio);
        const ratioText = Number.isFinite(ratio) ? formatPct(ratio) : "-";
        return "<tr>" +
          "<td>" + escapeHTML(position.symbol || "-") + "</td>" +
          "<td>" + escapeHTML(positionSideText(position.side, position.size)) + "</td>" +
          "<td>" + escapeHTML(position.size || "-") + "</td>" +
          "<td>" + escapeHTML(position.entry_price || "-") + "</td>" +
          "<td>" + escapeHTML(position.mark_price || "-") + "</td>" +
          "<td>" + escapeHTML(formatUSDTAmount(position.unrealized_pnl) + (position.pnl_currency ? " " + position.pnl_currency : "")) + "</td>" +
          "<td>" + escapeHTML(ratioText) + "</td>" +
          "<td>" + escapeHTML(position.leverage || "-") + "</td>" +
          "<td>" + escapeHTML(position.liquidation_price || "-") + "</td>" +
          "</tr>";
      }).join("");
      return '<div class="analysis-peak-table-wrap"><table class="analysis-peak-table"><thead><tr><th>币对</th><th>方向</th><th>数量</th><th>开仓价</th><th>标记价</th><th>浮动盈亏</th><th>盈亏比例</th><th>杠杆</th><th>清算价</th></tr></thead><tbody>' + rows + "</tbody></table></div>";
    }

    function renderAnalysisPeakCard(title, peak) {
      if (!peak) return '<article class="analysis-peak-card"><h4>' + escapeHTML(title) + '</h4><div class="analysis-peak-meta">暂无权益采样</div></article>';
      const timeText = peak.time ? shanghaiTime(peak.time) : "-";
      const equityText = formatUSDTAmount(peak.equity) + " " + asText(peak.currency || "USDT");
      const detail = peak.position_status === "ok"
        ? analysisPeakPositionRows(peak) || '<div class="analysis-peak-meta">该时刻没有开放仓位</div>'
        : '<div class="analysis-peak-meta">' + escapeHTML(analysisPeakPositionStatusText(peak)) + '</div>';
      const count = Array.isArray(peak.positions) ? peak.positions.length : 0;
      return '<article class="analysis-peak-card">' +
        '<h4>' + escapeHTML(title) + '</h4>' +
        '<div class="analysis-peak-value">' + escapeHTML(equityText) + '</div>' +
        '<div class="analysis-peak-meta">' + escapeHTML(timeText) + '</div>' +
        '<div class="analysis-peak-meta">峰值时持仓总浮盈：' + escapeHTML(analysisPeakPnLText(peak)) + '</div>' +
        '<div class="analysis-peak-meta">' + escapeHTML(analysisPeakPositionStatusText(peak)) + '</div>' +
        '<details open><summary>查看当时持仓明细 (' + count + ')</summary>' + detail + '</details>' +
        '</article>';
    }

    function placeAnalysisBalanceWindowToolbar(exchange) {
      const toolbar = $("analysis-balance-window-toolbar");
      const accountSelect = $("analysis-" + exchange + "-account");
      const accountLabel = accountSelect && accountSelect.closest("label");
      const chartCard = accountSelect && accountSelect.closest(".analysis-usdt-chart-card");
      const chartHead = chartCard && chartCard.querySelector(".section-head");
      if (!toolbar || !chartCard || !chartHead || normalizeExchange(exchange) !== activeExchange()) return;
      if (accountLabel && accountLabel.parentElement !== chartHead) chartHead.appendChild(accountLabel);
      chartCard.insertBefore(toolbar, chartHead);
      toolbar.hidden = false;
    }

    function renderAnalysisPeakSnapshots(exchange, item) {
      if (normalizeExchange(exchange) !== activeExchange()) return;
      const container = $("analysis-period-peak-card");
      if (!container) return;
      container.innerHTML = renderAnalysisPeakCard("图表周期最高", item && item.period_peak);
      const status = $("analysis-period-peak-status");
      if (status) status.textContent = exchangeLabel(exchange) + " · " + balanceWindowLabel(state.balanceWindowMinutes);
      placeAnalysisBalanceWindowToolbar(exchange);
    }

    function renderAnalysisOKXBalance(item, balance) {
      const usdt = usdtBalanceDetail(balance);
      renderAnalysisBalanceWindow("analysis-okx", item);
      $("analysis-usdt-eq").textContent = usdt ? formatUSDTAmount(usdt.eq) : "-";
      $("analysis-balance-updated").textContent = balance && balance.updated_at ? shanghaiTime(balance.updated_at) : "-";
      $("analysis-okx-balance-status").textContent = [exchangeBalanceStatusText(item, balance, "OKX"), balanceWindowNotice(item)].filter(Boolean).join(" · ");
      $("analysis-okx-usdt-title").textContent = "USDT 权益图（含资金流） " + balanceWindowLabel(state.balanceWindowMinutes);
      const overviewPoints = item ? (item.balance_points || []) : [];
      const fallbackPoints = state.analysis ? (state.analysis.balance_points || []) : [];
      const points = usdtBalancePoints(overviewPoints.length ? overviewPoints : fallbackPoints, balance);
      drawUSDTChart(points, "usdt-chart", "暂无 OKX USDT 权益数据", "#1f6feb");
      renderAnalysisPeakSnapshots("okx", item);
    }

    function renderAnalysisBinanceBalance(item) {
      const balance = item && item.balance ? item.balance : null;
      const usdt = usdtBalanceDetail(balance);
      const currency = balanceCurrencyLabel(balance);
      renderAnalysisBalanceWindow("analysis-binance", item);
      $("analysis-binance-usdt-eq").textContent = usdt ? formatUSDTAmount(usdt.eq) : "-";
      $("analysis-binance-balance-updated").textContent = balance && balance.updated_at ? shanghaiTime(balance.updated_at) : (item && item.refreshed_at ? shanghaiTime(item.refreshed_at) : "-");
      const sourceNotice = binanceBalanceSourceNotice(item, balance);
      const status = exchangeBalanceStatusText(item, balance, "Binance");
      $("analysis-binance-balance-status").textContent = [status, sourceNotice, balanceWindowNotice(item)].filter(Boolean).join(" · ");
      $("analysis-binance-usdt-title").textContent = (currency === "USD" ? "USD 账户权益图" : "USDT 权益图") + "（含资金流） " + balanceWindowLabel(state.balanceWindowMinutes);
      const points = usdtBalancePoints(item ? (item.balance_points || []) : [], balance);
      drawUSDTChart(points, "analysis-binance-usdt-chart", item && item.configured ? "暂无 Binance " + currency + " 权益数据" : "Binance 未配置", "#138a55");
      renderBinanceEquityReconciliation(item, currency);
      renderAnalysisPeakSnapshots("binance", item);
    }

    function renderBinanceEquityReconciliation(item, currency) {
      const element = $("analysis-binance-equity-reconciliation");
      const analysis = state.analysis;
      const windowStats = item && item.window;
      const snapshots = item && item.balance_points || [];
      element.hidden = !(analysis && analysis.exchange === "binance" && item && item.api_id &&
        item.api_id === analysis.binance_api_id && item.env === analysis.env &&
        state.balanceWindowMinutes > 0 && analysis.pnl_minutes === state.balanceWindowMinutes &&
        windowStats && snapshots.length >= 2);
      if (element.hidden) return;
      const first = snapshots[0];
      const last = snapshots[snapshots.length - 1];
      if (currency !== "USDT" || first.currency !== currency || last.currency !== currency) {
        element.textContent = "权益以 " + currency + " 估值，已平仓净盈亏以 USDT 统计。";
        return;
      }
      const equityChange = Number(windowStats.change);
      const netPnL = Number(analysisExchangeSummary("binance").net_pnl);
      const hasWalletBalances = [first, last].every((point) => point.eq_source === "binance_account_v3" &&
        point.cash_bal != null && String(point.cash_bal).trim() && Number.isFinite(Number(point.cash_bal)));
      const unrealizedChange = hasWalletBalances ? equityChange - (Number(last.cash_bal) - Number(first.cash_bal)) : 0;
      const parts = ["权益变动 " + formatUSDTAmount(equityChange) + " USDT", "已平仓净盈亏 " + formatUSDTAmount(netPnL)];
      if (hasWalletBalances) parts.push("浮盈变动 " + formatUSDTAmount(unrealizedChange));
      parts.push("其余差额 " + formatUSDTAmount(equityChange - netPnL - unrealizedChange));
      element.textContent = parts.join(" · ") + "。差额可含划转、跨周期成交、其他资金流水和采样时间差。";
      const pnlStart = new Date(Date.parse(analysis.refreshed_at) - analysis.pnl_minutes * 60000);
      element.title = "权益采样 " + shanghaiTime(first.observed_at || first.time) + " 至 " +
        shanghaiTime(last.observed_at || last.time) + "，平仓区间 " + shanghaiTime(pnlStart) + " 至 " +
        shanghaiTime(analysis.refreshed_at);
    }

    function renderAnalysisGateBalance(item) {
      const balance = item && item.balance ? item.balance : null;
      const usdt = usdtBalanceDetail(balance);
      renderAnalysisBalanceWindow("analysis-gate", item);
      $("analysis-gate-usdt-eq").textContent = usdt ? formatUSDTAmount(usdt.eq) : "-";
      $("analysis-gate-balance-updated").textContent = balance && balance.updated_at ? shanghaiTime(balance.updated_at) : (item && item.refreshed_at ? shanghaiTime(item.refreshed_at) : "-");
      $("analysis-gate-balance-status").textContent = [exchangeBalanceStatusText(item, balance, "Gate"), balanceWindowNotice(item)].filter(Boolean).join(" · ");
      $("analysis-gate-usdt-title").textContent = "USDT 权益图（含资金流） " + balanceWindowLabel(state.balanceWindowMinutes);
      const points = usdtBalancePoints(item ? (item.balance_points || []) : [], balance);
      drawUSDTChart(points, "analysis-gate-usdt-chart", item && item.configured ? "暂无 Gate USDT 权益数据" : "Gate 未配置", "#1a9b8a");
      renderAnalysisPeakSnapshots("gate", item);
    }

    function renderAnalysisBalanceWindow(prefix, item) {
      const windowStats = item && item.window ? item.window : null;
      const startEl = $(prefix + "-window-start");
      const changeEl = $(prefix + "-window-change");
      const drawdownEl = $(prefix + "-max-drawdown");
      if (!windowStats) {
        if (startEl) startEl.textContent = "-";
        if (changeEl) {
          changeEl.textContent = "-";
          changeEl.className = "value";
        }
        if (drawdownEl) {
          drawdownEl.textContent = "-";
          drawdownEl.className = "value";
        }
        return;
      }
      if (startEl) startEl.textContent = formatUSDTAmount(windowStats.start_value);
      if (changeEl) {
        changeEl.textContent = formatUSDTAmount(windowStats.change) + " / " + formatPct(windowStats.change_pct);
        changeEl.className = ["value", signedToneClass(windowStats.change)].filter(Boolean).join(" ");
      }
      if (drawdownEl) {
        const dd = Number(windowStats.max_drawdown);
        drawdownEl.textContent = formatUSDTAmount(dd) + " / " + formatPct(windowStats.max_drawdown_pct);
        drawdownEl.className = ["value", Number.isFinite(dd) && dd > 0 ? "signed-loss" : ""].filter(Boolean).join(" ");
      }
    }

    function exchangeBalanceStatusText(item, balance, label) {
      if (!item) {
        if (state.analysisBalanceOverviewError) return state.analysisBalanceOverviewError;
        return balance ? "已更新" : "-";
      }
      if (item.status === "non_trading") return item.error || label + " 非交易交易所，已停用";
      if (!item.configured) return label + " 未配置";
      if (item.status === "ok") return "已更新";
      if (item.status === "read_only") return item.balance_points && item.balance_points.length ? "本地采样历史（只读）" : "尚无本地采样历史";
      if (item.status === "stale") return "缓存数据（上游暂不可用）";
      if (balance && usdtBalanceDetail(balance)) return "缓存数据（上游暂不可用）";
      return item.error || item.status || "读取失败";
    }

    function drawUSDTChart(points, svgID, emptyText, strokeColor) {
      const svg = $(svgID || "usdt-chart");
      if (!svg) return;
      const rect = svg.getBoundingClientRect();
      const parentWidth = svg.parentElement ? svg.parentElement.clientWidth : 0;
      const isMini = svg.classList.contains("mini-usdt-chart");
      const isAnalysisChart = !!(svg.closest && svg.closest("#analysis"));
      const miniMinHeight = isAnalysisChart ? 360 : 240;
      const miniFallbackHeight = isAnalysisChart ? 360 : 250;
      const width = Math.max(isMini ? 520 : 900, Math.floor(rect.width || parentWidth || (window.innerWidth - 72) || 900));
      const height = Math.max(isMini ? miniMinHeight : 320, Math.floor(rect.height || svg.clientHeight || (isMini ? miniFallbackHeight : 420)));
      const pad = { left: 64, right: 72, top: 18, bottom: 58 };
      const plotWidth = width - pad.left - pad.right;
      const plotHeight = height - pad.top - pad.bottom;
      const plotBottom = height - pad.bottom;
      svg.setAttribute("viewBox", "0 0 " + width + " " + height);
      svg.innerHTML = "";
      if (!points.length) {
        svg.innerHTML = '<text x="' + (width / 2) + '" y="' + (height / 2) + '" text-anchor="middle" fill="#647089">' + escapeHTML(emptyText || "暂无 USDT 权益数据") + '</text>';
        return;
      }
      let chartPoints = points.map((point, index) => {
        return { point: point, index: index, value: Number(point.value), date: chartPointDate(point) };
      }).filter((point) => Number.isFinite(point.value));
      if (!chartPoints.length) {
        svg.innerHTML = '<text x="' + (width / 2) + '" y="' + (height / 2) + '" text-anchor="middle" fill="#647089">' + escapeHTML(emptyText || "暂无 USDT 权益数据") + '</text>';
        return;
      }
      if (chartPoints.some((point) => point.date)) {
        chartPoints = chartPoints.slice().sort((left, right) => {
          if (!left.date) return 1;
          if (!right.date) return -1;
          const byDate = left.date.getTime() - right.date.getTime();
          return byDate || left.index - right.index;
        });
      }
      chartPoints.forEach((point, index) => { point.index = index; });
      const values = chartPoints.map((point) => point.value);
      const dataMin = Math.min.apply(null, values);
      const dataMax = Math.max.apply(null, values);
      const baselineValue = chartPoints[0].value;
      const symmetricExtent = isAnalysisChart ? Math.max(Math.abs(dataMax - baselineValue), Math.abs(dataMin - baselineValue)) : 0;
      const min = isAnalysisChart ? baselineValue - symmetricExtent : dataMin;
      const max = isAnalysisChart ? baselineValue + symmetricExtent : dataMax;
      const span = isAnalysisChart ? max - min : (max - min || 0.0001);
      const timed = chartPoints.filter((point) => point.date);
      const timeValues = timed.map((point) => point.date.getTime());
      const minTime = timeValues.length ? Math.min.apply(null, timeValues) : 0;
      const maxTime = timeValues.length ? Math.max.apply(null, timeValues) : 0;
      const timeSpan = maxTime - minTime;
      const x = (point) => {
        if (timeSpan > 0 && point.date) return pad.left + (point.date.getTime() - minTime) * plotWidth / timeSpan;
        if (chartPoints.length === 1) return pad.left + plotWidth / 2;
        return pad.left + point.index * plotWidth / Math.max(1, points.length - 1);
      };
      const y = (v) => span > 0 ? pad.top + (max - v) * plotHeight / span : pad.top + plotHeight / 2;
      const positiveColor = "#138a55";
      const negativeColor = "#d64545";
      const colorForDelta = (delta) => Number(delta) < 0 ? negativeColor : positiveColor;
      const pathSegments = [];
      for (let i = 1; i < chartPoints.length; i++) {
        const start = chartPoints[i - 1];
        const end = chartPoints[i];
        const startX = x(start);
        const startY = y(start.value);
        const endX = x(end);
        const endY = y(end.value);
        const startDelta = start.value - baselineValue;
        const endDelta = end.value - baselineValue;
        if (startDelta === 0 || endDelta === 0 || (startDelta < 0) === (endDelta < 0)) {
          const delta = startDelta === 0 ? endDelta : startDelta;
          pathSegments.push({
            color: colorForDelta(delta),
            path: "M" + startX.toFixed(2) + " " + startY.toFixed(2) + " L" + endX.toFixed(2) + " " + endY.toFixed(2)
          });
          continue;
        }
        const crossingRatio = (baselineValue - start.value) / (end.value - start.value);
        const crossingX = startX + (endX - startX) * crossingRatio;
        const crossingY = y(baselineValue);
        pathSegments.push({
          color: colorForDelta(startDelta),
          path: "M" + startX.toFixed(2) + " " + startY.toFixed(2) + " L" + crossingX.toFixed(2) + " " + crossingY.toFixed(2)
        });
        pathSegments.push({
          color: colorForDelta(endDelta),
          path: "M" + crossingX.toFixed(2) + " " + crossingY.toFixed(2) + " L" + endX.toFixed(2) + " " + endY.toFixed(2)
        });
      }
      if (chartPoints.length === 1) {
        pathSegments.push({
          color: positiveColor,
          path: "M" + x(chartPoints[0]).toFixed(2) + " " + y(chartPoints[0].value).toFixed(2)
        });
      }
      const paths = pathSegments.map((segment) => '<path d="' + segment.path + '" fill="none" stroke="' + segment.color + '" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"/>').join("");
      let grid = "";
      const yTickCount = 5;
      const zeroY = y(baselineValue);
      for (let i = 0; i < yTickCount; i++) {
        const ratio = yTickCount === 1 ? 0 : i / (yTickCount - 1);
        const lineY = pad.top + ratio * plotHeight;
        if (Math.abs(lineY - zeroY) < 14) continue;
        const labelValue = max - ratio * span;
        grid += '<line class="chart-grid" x1="' + pad.left + '" y1="' + lineY.toFixed(2) + '" x2="' + (width - pad.right) + '" y2="' + lineY.toFixed(2) + '"/>';
        grid += '<text class="chart-label" x="8" y="' + (lineY + 4).toFixed(2) + '">' + chartAxisPercentValue(labelValue, baselineValue) + '</text>';
        grid += '<text class="chart-label chart-axis-value-right" x="' + (width - 8) + '" y="' + (lineY + 4).toFixed(2) + '" text-anchor="end">' + chartAxisValue(labelValue) + '</text>';
      }
      const halfHourMS = 30 * 60 * 1000;
      const hourMS = 60 * 60 * 1000;
      const timeGridTicks = timeSpan > 0 ? chartTimeGridTicks(minTime, maxTime, halfHourMS) : [];
      const timeLabelStep = timeSpan > 0 ? chartTimeLabelStep(timeSpan, plotWidth) : hourMS;
      const labelTicks = timeGridTicks.filter((tickTime) => tickTime % timeLabelStep === 0);
      const firstLabelTick = labelTicks[0];
      const lastLabelTick = labelTicks[labelTicks.length - 1];
      if (timeGridTicks.length) {
        timeGridTicks.forEach((tickTime) => {
          const lineX = pad.left + (tickTime - minTime) * plotWidth / timeSpan;
          const onHour = tickTime % hourMS === 0;
          grid += '<line class="chart-grid ' + (onHour ? 'chart-time-grid-hour' : 'chart-time-grid-half') + '" x1="' + lineX.toFixed(2) + '" y1="' + pad.top + '" x2="' + lineX.toFixed(2) + '" y2="' + plotBottom + '"/>';
          if (onHour && tickTime % timeLabelStep === 0) {
            const anchor = tickTime === firstLabelTick ? "start" : (tickTime === lastLabelTick ? "end" : "middle");
            grid += '<text class="chart-label" x="' + lineX.toFixed(2) + '" y="' + (height - 22) + '" text-anchor="' + anchor + '">' + escapeHTML(chartTimeLabel(new Date(tickTime))) + '</text>';
          }
        });
      } else {
        const xTicks = chartTickIndexes(chartPoints.length, 6);
        xTicks.forEach((tickIndex) => {
          const point = chartPoints[tickIndex];
          const lineX = x(point);
          const anchor = tickIndex === 0 ? "start" : (tickIndex === chartPoints.length - 1 ? "end" : "middle");
          grid += '<line class="chart-grid" x1="' + lineX.toFixed(2) + '" y1="' + pad.top + '" x2="' + lineX.toFixed(2) + '" y2="' + plotBottom + '"/>';
          grid += '<text class="chart-label" x="' + lineX.toFixed(2) + '" y="' + (height - 22) + '" text-anchor="' + anchor + '">' + escapeHTML(chartTimeLabel(point.date)) + '</text>';
        });
      }
      const last = chartPoints[chartPoints.length - 1];
      svg.innerHTML =
        grid +
        '<line class="chart-zero-line" x1="' + pad.left + '" y1="' + zeroY.toFixed(2) + '" x2="' + (width - pad.right) + '" y2="' + zeroY.toFixed(2) + '"/>' +
        '<text class="chart-label chart-zero-label" x="8" y="' + (zeroY + 4).toFixed(2) + '">0.00%</text>' +
        '<text class="chart-label chart-zero-label chart-axis-value-right" x="' + (width - 8) + '" y="' + (zeroY + 4).toFixed(2) + '" text-anchor="end">' + chartAxisValue(baselineValue) + '</text>' +
        '<line class="chart-axis" x1="' + pad.left + '" y1="' + pad.top + '" x2="' + pad.left + '" y2="' + plotBottom + '"/>' +
        '<line class="chart-axis" x1="' + (width - pad.right) + '" y1="' + pad.top + '" x2="' + (width - pad.right) + '" y2="' + plotBottom + '"/>' +
        '<line class="chart-axis" x1="' + pad.left + '" y1="' + plotBottom + '" x2="' + (width - pad.right) + '" y2="' + plotBottom + '"/>' +
        '<text class="chart-axis-title" x="' + pad.left + '" y="12">权益变化 (%)</text>' +
        '<text class="chart-axis-title" x="' + (width - 8) + '" y="12" text-anchor="end">估值 (USDT)</text>' +
        paths +
        '<circle cx="' + x(last).toFixed(2) + '" cy="' + y(last.value).toFixed(2) + '" r="4" fill="' + colorForDelta(last.value - baselineValue) + '"/>';
    }

    function currentOrderSearchInput() {
      return $("order-search") ? $("order-search").value.trim() : "";
    }

    function currentOrderStatusFilter() {
      return $("order-status-filter") ? String($("order-status-filter").value || "").trim().toLowerCase() : "";
    }

    function currentOrderSignalFilter() {
      return $("order-signal-filter") ? String($("order-signal-filter").value || "").trim().toLowerCase() : "";
    }

    function currentOrderSourceFilter() {
      return $("order-source-filter") ? String($("order-source-filter").value || "").trim().toLowerCase() : "";
    }

    function currentOrderCoinpairFilter() {
      return $("order-coinpair-filter") ? String($("order-coinpair-filter").value || "").trim() : "";
    }

    async function applyOrderStatusFilter() {
      state.ordersStatus = currentOrderStatusFilter();
      await loadOrders(true);
    }

    async function applyOrderSignalFilter() {
      state.ordersSignal = currentOrderSignalFilter();
      await loadOrders(true);
    }

    async function applyOrderSourceFilter() {
      state.ordersSource = currentOrderSourceFilter();
      await loadOrders(true);
    }

    async function applyOrderCoinpairFilter() {
      state.ordersCoinpair = currentOrderCoinpairFilter();
      await loadOrders(true);
    }

    function syncOrderSearchControls() {
      const clearButton = $("clear-order-search");
      if (!clearButton) return;
      clearButton.disabled = !currentOrderSearchInput() && !state.ordersSearch;
    }

    async function applyOrderSearch() {
      state.ordersSearch = currentOrderSearchInput();
      syncOrderSearchControls();
      await loadOrders(true);
    }

    async function clearOrderSearch() {
      state.ordersSearch = "";
      const input = $("order-search");
      if (input) input.value = "";
      syncOrderSearchControls();
      await loadOrders(true);
    }

    function currentIgnoredCoinpairInput() {
      return $("ignored-coinpair") ? $("ignored-coinpair").value.trim() : "";
    }

    function configuredIgnoredCoinpairs() {
      const trading = state.config && state.config.trading ? state.config.trading : {};
      if (Array.isArray(trading.ignored_coinpairs)) {
        return trading.ignored_coinpairs.map((item) => String(item || "").trim()).filter(Boolean);
      }
      const legacy = String(trading.ignored_coinpair || "").trim();
      return legacy ? [legacy] : [];
    }

    function ignoredCoinpairKey(value) {
      return String(value || "").trim().toUpperCase().replace(/[^A-Z0-9]/g, "");
    }

    function lossCooldownConfig() {
      const trading = state.config && state.config.trading ? state.config.trading : {};
      const cooldown = trading.loss_cooldown || {};
      const legacyHours = Number(cooldown.hours);
      const coinpairHours = Number(cooldown.coinpair_hours);
      const globalHours = Number(cooldown.global_hours);
      const fallbackHours = Number.isInteger(legacyHours) && legacyHours >= 1 && legacyHours <= 8760 ? legacyHours : 24;
      return {
        enabled: cooldown.enabled !== false,
        globalEnabled: cooldown.global_enabled === true,
        coinpairHours: Number.isInteger(coinpairHours) && coinpairHours >= 1 && coinpairHours <= 8760 ? coinpairHours : fallbackHours,
        globalHours: Number.isInteger(globalHours) && globalHours >= 1 && globalHours <= 8760 ? globalHours : fallbackHours
      };
    }

    function syncLossCooldownControls() {
      const enabled = $("loss-cooldown-enabled");
      const globalEnabled = $("loss-cooldown-global-enabled");
      const coinpairHours = $("loss-cooldown-coinpair-hours");
      const globalHours = $("loss-cooldown-global-hours");
      const status = $("loss-cooldown-status");
      if (!enabled || !globalEnabled || !coinpairHours || !globalHours || !status) return;
      coinpairHours.disabled = !enabled.checked;
      globalHours.disabled = !globalEnabled.checked;
      const scopes = [];
      if (enabled.checked) scopes.push("确认亏损平仓后阻止同币对新开仓 " + coinpairHours.value + " 小时");
      if (globalEnabled.checked) scopes.push("任意币对亏损平仓后阻止所有币对新开仓 " + globalHours.value + " 小时");
      status.textContent = scopes.length
        ? ("已开启：" + scopes.join("；"))
        : "已关闭：不会创建或执行自动亏损冷静期；手动过滤和手动冷静期不受影响。";
    }

    function renderLossCooldownSettings() {
      const enabled = $("loss-cooldown-enabled");
      const globalEnabled = $("loss-cooldown-global-enabled");
      const coinpairHours = $("loss-cooldown-coinpair-hours");
      const globalHours = $("loss-cooldown-global-hours");
      if (!enabled || !globalEnabled || !coinpairHours || !globalHours) return;
      const cooldown = lossCooldownConfig();
      enabled.checked = cooldown.enabled;
      globalEnabled.checked = cooldown.globalEnabled;
      coinpairHours.value = cooldown.coinpairHours;
      globalHours.value = cooldown.globalHours;
      syncLossCooldownControls();
    }

    let lossCooldownSaveResetTimer = 0;

    function resetLossCooldownSaveButton() {
      const button = $("save-loss-cooldown");
      if (!button) return;
      button.classList.remove("is-saving", "is-saved", "is-error");
      button.disabled = false;
      button.removeAttribute("aria-busy");
      button.textContent = "保存冷静期设置";
    }

    function setLossCooldownSaveButtonState(state) {
      const button = $("save-loss-cooldown");
      if (!button) return;
      if (lossCooldownSaveResetTimer) {
        window.clearTimeout(lossCooldownSaveResetTimer);
        lossCooldownSaveResetTimer = 0;
      }
      resetLossCooldownSaveButton();
      if (state === "saving") {
        button.classList.add("is-saving");
        button.disabled = true;
        button.setAttribute("aria-busy", "true");
        button.textContent = "保存中…";
        return;
      }
      if (state === "saved") {
        button.classList.add("is-saved");
        button.textContent = "保存完成 ✓";
        lossCooldownSaveResetTimer = window.setTimeout(resetLossCooldownSaveButton, 1600);
        return;
      }
      if (state === "error") {
        button.classList.add("is-error");
        button.textContent = "保存失败，重试";
        lossCooldownSaveResetTimer = window.setTimeout(resetLossCooldownSaveButton, 2400);
      }
    }

    async function saveLossCooldownSettings() {
      setLossCooldownSaveButtonState("saving");
      try {
        const enabled = $("loss-cooldown-enabled");
        const globalEnabled = $("loss-cooldown-global-enabled");
        const coinpairHours = $("loss-cooldown-coinpair-hours");
        const globalHours = $("loss-cooldown-global-hours");
        if (!enabled || !globalEnabled || !coinpairHours || !globalHours) return;
        const coinpairValue = Number(coinpairHours.value);
        const globalValue = Number(globalHours.value);
        if (enabled.checked && (!Number.isInteger(coinpairValue) || coinpairValue < 1 || coinpairValue > 8760)) {
          throw new Error("单币对冷静时长必须是 1 到 8760 的整数小时");
        }
        if (globalEnabled.checked && (!Number.isInteger(globalValue) || globalValue < 1 || globalValue > 8760)) {
          throw new Error("全局冷静时长必须是 1 到 8760 的整数小时");
        }
        const lossCooldown = {
          enabled: enabled.checked,
          global_enabled: globalEnabled.checked
        };
        if (enabled.checked) lossCooldown.coinpair_hours = coinpairValue;
        if (globalEnabled.checked) lossCooldown.global_hours = globalValue;
        state.config = await api("/tvbot/config", {
          method: "PUT",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ trading: { loss_cooldown: lossCooldown } })
        });
        renderConfig();
        renderDashboard();
        await loadCoinpairBlocks();
        const scopes = [];
        if (enabled.checked) scopes.push("单币对 " + coinpairValue + " 小时");
        if (globalEnabled.checked) scopes.push("全局 " + globalValue + " 小时");
        toast(scopes.length ? ("亏损冷静期已保存：" + scopes.join("，")) : "亏损冷静期已关闭，自动冷静期已解除");
        setLossCooldownSaveButtonState("saved");
      } catch (err) {
        setLossCooldownSaveButtonState("error");
        throw err;
      }
    }

    function syncIgnoredCoinpairControls() {
      const addButton = $("add-ignored-coinpair");
      if (!addButton) return;
      addButton.disabled = !ignoredCoinpairKey(currentIgnoredCoinpairInput());
    }

    function renderIgnoredCoinpairFilter() {
      const status = $("ignored-coinpair-status");
      const list = $("ignored-coinpair-list");
      if (!status || !list) return;
      const keywords = configuredIgnoredCoinpairs();
      const cooldowns = activeCoinpairBlocks();
      status.textContent = (keywords.length || cooldowns.length)
        ? ("当前生效：" + keywords.length + " 个手动过滤，" + cooldowns.length + " 个动态冷静期")
        : "当前未启用";
      list.innerHTML = keywords.map((keyword, index) => {
        const removeLabel = "删除过滤 " + keyword + "，恢复后续下单";
        return '<div class="coinpair-filter-item"><span>' + escapeHTML(keyword) + '</span>' +
          '<button class="coinpair-filter-remove" type="button" data-ignored-coinpair-index="' + index + '" title="' + escapeHTML(removeLabel) + '" aria-label="' + escapeHTML(removeLabel) + '">×</button></div>';
      }).join("") || '<span class="muted coinpair-filter-empty">暂无已添加的币对过滤</span>';
      renderLossCooldownSettings();
      renderCoinpairCooldownList();
      syncIgnoredCoinpairControls();
    }

    function activeCoinpairBlocks() {
      const now = Date.now();
      return (Array.isArray(state.coinpairBlocks) ? state.coinpairBlocks : []).filter((block) => {
        const expiresAt = Date.parse(block && block.expires_at ? block.expires_at : "");
        return Number.isFinite(expiresAt) && expiresAt > now;
      });
    }

    function coinpairCooldownRemaining(expiresAt) {
      const remaining = Math.max(0, Math.ceil((Date.parse(expiresAt || "") - Date.now()) / 1000));
      const hours = Math.floor(remaining / 3600);
      const minutes = Math.floor((remaining % 3600) / 60);
      const seconds = remaining % 60;
      return String(hours).padStart(2, "0") + ":" + String(minutes).padStart(2, "0") + ":" + String(seconds).padStart(2, "0");
    }

    function coinpairCooldownSource(source) {
      if (source === "stop_loss_webhook") return "止损信号";
      if (source === "take_profit_webhook") return "历史止盈冷静期";
      if (source === "position_monitor") return "持仓监控止损";
      if (source === "exchange_fill") return "亏损平仓";
      if (source === "analysis_manual") return "手动冷静期";
      return source || "止损";
    }

    function coinpairCooldownPriceLabel(source) {
      if (source === "analysis_manual") return "平仓价";
      if (source === "exchange_fill") return "亏损平仓价";
      return "止损触发价";
    }

    function renderCoinpairCooldownList() {
      const list = $("coinpair-cooldown-list");
      if (!list) return;
      const blocks = activeCoinpairBlocks();
      list.innerHTML = blocks.map((block) => {
        const global = String(block.keyword || "").trim().toUpperCase() === "__ALL_COINPAIRS__";
        const keyword = global ? "全部币对" : String(block.keyword || "-");
        const removeKeyword = global ? "__ALL_COINPAIRS__" : keyword;
        const price = String(block.trigger_price || "").trim();
        const expiresAt = String(block.expires_at || "");
        const source = coinpairCooldownSource(block.source);
        const sourceExchange = block.exchange ? (" · " + exchangeLabel(block.exchange)) : "";
        const priceLabel = coinpairCooldownPriceLabel(block.source);
        const removing = !!state.coinpairCooldownRemoving[ignoredCoinpairKey(removeKeyword)];
        const removeLabel = "提前解除 " + keyword + " 的冷静期";
        const title = global ? "冷静期内禁止所有币对新开仓" : "冷静期内禁止该币对新开仓";
        const symbolLabel = global && block.symbol ? '<span class="coinpair-cooldown-meta">触发币对：' + escapeHTML(block.symbol) + '</span>' : '';
        return '<div class="coinpair-filter-item coinpair-cooldown-item" title="' + escapeHTML(title) + '">' +
          '<button class="coinpair-filter-remove" type="button" data-cooldown-keyword="' + escapeHTML(removeKeyword) + '" title="' + escapeHTML(removeLabel) + '" aria-label="' + escapeHTML(removeLabel) + '"' + (removing ? " disabled" : "") + '>×</button>' +
          '<div class="coinpair-cooldown-title"><span aria-hidden="true">&#128274;</span><strong>' + escapeHTML(keyword) + '</strong></div>' +
          symbolLabel +
          '<span class="coinpair-cooldown-meta">' + escapeHTML(priceLabel) + '：' + escapeHTML(price || "价格待确认") + '</span>' +
          '<span class="coinpair-cooldown-meta">来源：' + escapeHTML(source + sourceExchange) + '</span>' +
          '<span class="coinpair-cooldown-meta">剩余：' + escapeHTML(coinpairCooldownRemaining(expiresAt)) + '</span>' +
          '<span class="coinpair-cooldown-meta">到期：' + escapeHTML(shanghaiTime(expiresAt)) + '</span>' +
          '</div>';
      }).join("") || '<span class="muted coinpair-filter-empty">暂无冷静期币对</span>';
      const status = $("ignored-coinpair-status");
      if (status) {
        const manualCount = configuredIgnoredCoinpairs().length;
        status.textContent = (manualCount || blocks.length)
          ? ("当前生效：" + manualCount + " 个手动过滤，" + blocks.length + " 个动态冷静期")
          : "当前未启用";
      }
    }

    async function removeCoinpairCooldown(button) {
      const keyword = String(button && button.dataset.cooldownKeyword || "").trim().toUpperCase();
      const key = ignoredCoinpairKey(keyword);
      if (!keyword || !key || state.coinpairCooldownRemoving[key]) return;
      state.coinpairCooldownRemoving[key] = true;
      renderCoinpairCooldownList();
      try {
        await api("/tvbot/coinpair-blocks/" + encodeURIComponent(keyword), { method: "DELETE" });
        await loadCoinpairBlocks();
        toast((keyword === "__ALL_COINPAIRS__" ? "全局" : keyword) + " 已移出冷静期");
      } finally {
        delete state.coinpairCooldownRemoving[key];
        renderCoinpairCooldownList();
      }
    }

    async function persistIgnoredCoinpairs(keywords) {
      state.config = await api("/tvbot/config", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ trading: { ignored_coinpairs: keywords } })
      });
      renderConfig();
      renderDashboard();
    }

    async function addIgnoredCoinpair() {
      const keyword = currentIgnoredCoinpairInput();
      const key = ignoredCoinpairKey(keyword);
      if (!key) return;
      const keywords = configuredIgnoredCoinpairs();
      if (keywords.some((item) => ignoredCoinpairKey(item) === key)) {
        toast("该币对过滤已存在");
        return;
      }
      await persistIgnoredCoinpairs(keywords.concat([keyword]));
      const input = $("ignored-coinpair");
      if (input) input.value = "";
      syncIgnoredCoinpairControls();
      toast("币对过滤已添加");
    }

    async function removeIgnoredCoinpair(index) {
      const keywords = configuredIgnoredCoinpairs();
      if (!Number.isInteger(index) || index < 0 || index >= keywords.length) return;
      const removed = keywords[index];
      keywords.splice(index, 1);
      await persistIgnoredCoinpairs(keywords);
      toast(removed + " 已恢复后续下单");
    }

    function currentCoinpairWhitelistInput() {
      return $("coinpair-whitelist-keyword") ? $("coinpair-whitelist-keyword").value.trim() : "";
    }

    function configuredCoinpairWhitelist() {
      const trading = state.config && state.config.trading ? state.config.trading : {};
      return Array.isArray(trading.coinpair_whitelist)
        ? trading.coinpair_whitelist.map((item) => String(item || "").trim()).filter(Boolean)
        : [];
    }

    function syncCoinpairWhitelistControls() {
      const addButton = $("add-coinpair-whitelist");
      if (!addButton) return;
      addButton.disabled = !ignoredCoinpairKey(currentCoinpairWhitelistInput());
    }

    function renderCoinpairWhitelist() {
      const status = $("coinpair-whitelist-status");
      const list = $("coinpair-whitelist-list");
      if (!status || !list) return;
      const keywords = configuredCoinpairWhitelist();
      status.textContent = keywords.length ? ("当前生效：" + keywords.length + " 个白名单关键字") : "当前未启用";
      list.innerHTML = keywords.map((keyword, index) => {
        const removeLabel = "删除币对白名单 " + keyword;
        return '<div class="coinpair-filter-item"><span>' + escapeHTML(keyword) + '</span>' +
          '<button class="coinpair-filter-remove" type="button" data-coinpair-whitelist-index="' + index + '" title="' + escapeHTML(removeLabel) + '" aria-label="' + escapeHTML(removeLabel) + '">×</button></div>';
      }).join("") || '<span class="muted coinpair-filter-empty">暂无已添加的币对白名单</span>';
      syncCoinpairWhitelistControls();
    }

    async function persistCoinpairWhitelist(keywords) {
      state.config = await api("/tvbot/config", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ trading: { coinpair_whitelist: keywords } })
      });
      renderConfig();
      renderDashboard();
      renderSystem();
    }

    async function addCoinpairWhitelist() {
      const keyword = currentCoinpairWhitelistInput();
      const key = ignoredCoinpairKey(keyword);
      if (!key) return;
      const keywords = configuredCoinpairWhitelist();
      if (keywords.some((item) => ignoredCoinpairKey(item) === key)) {
        toast("该币对白名单已存在");
        return;
      }
      await persistCoinpairWhitelist(keywords.concat([keyword]));
      const input = $("coinpair-whitelist-keyword");
      if (input) input.value = "";
      syncCoinpairWhitelistControls();
      toast("币对白名单已添加");
    }

    async function removeCoinpairWhitelist(index) {
      const keywords = configuredCoinpairWhitelist();
      if (!Number.isInteger(index) || index < 0 || index >= keywords.length) return;
      const removed = keywords[index];
      keywords.splice(index, 1);
      await persistCoinpairWhitelist(keywords);
      toast(removed + " 已移出币对白名单");
    }

    function orderHistoryStatusText(status) {
      const labels = {
        submitted: "已下单",
        partial: "部分成功",
        ignored: "已忽略",
        failed: "下单失败",
        rejected: "已拒绝",
        duplicate: "重复信号",
        accepted: "处理中"
      };
      return labels[status] || status;
    }

    function orderHistorySignalFilterText(filter) {
      const labels = {
        aggressive: "爆仓策略（激进）",
        steady: "爆仓策略（稳健）",
        alert: "爆仓策略（预警）",
        manual: "爆仓策略（手动）",
        value_area: "价值区策略",
        tradingview: "TradingView策略",
        position_monitor: "持仓监控策略",
        stop_loss: "止损策略",
        take_profit: "止盈策略",
        analysis_manual: "分析手动策略"
      };
      return labels[filter] || filter;
    }

    function orderHistoryMarketScope(errorDetails) {
      const configured = String(errorDetails || "").match(/outside_market_(top5|top10|top20|top50|top100|top200|top500|all)/i);
      if (configured) return configured[1].toLowerCase();
      const legacy = String(errorDetails || "").match(/outside(?: gate [^ ]+)? .*turnover top\s+(5|10|20|50|100|200|500)\b/i);
      return legacy ? "top" + legacy[1] : "";
    }

    function orderHistoryBinanceReturn(order) {
      if (!order) return "";
      const result = order.result || {};
      const targetExchange = normalizeExchange(order.target_exchange || result.target_exchange);
      if (targetExchange !== "binance") return "";
      const code = result.binance_code;
      const message = String(result.binance_msg || "").trim();
      if (code !== undefined && code !== null && String(code).trim() !== "") {
        return "Binance 返回：" + String(code).trim() + (message ? " " + message : "");
      }
      const error = String(order.error || "").trim();
      const returned = error.match(/^binance code\s+(-?\d+):\s*(.+)$/i);
      return returned ? "Binance 返回：" + returned[1] + " " + returned[2].trim() : "";
    }

    function orderHistoryGateReturn(order) {
      if (!order) return "";
      const result = order.result || {};
      const targetExchange = normalizeExchange(order.target_exchange || result.target_exchange);
      if (targetExchange !== "gate") return "";
      const label = String(result.gate_label || "").trim();
      const message = String(result.gate_msg || "").trim();
      if (label || message) {
        return "Gate 返回：" + [label, message].filter(Boolean).join(" / ");
      }
      const error = String(order.error || "").trim();
      const returned = error.match(/^gate api error\s*:\s*(.+)$/i);
      if (!returned) return "";
      return "Gate 返回：" + returned[1].trim().replace(/:\s*/, " / ");
    }

    function orderHistoryErrorText(order) {
      if (!order) return "";
      const result = order.result || {};
      const exchangeReturn = orderHistoryBinanceReturn(order);
      if (exchangeReturn) return exchangeReturn;
      const gateReturn = orderHistoryGateReturn(order);
      if (gateReturn) return gateReturn;
      const code = String(order.error_code || "").trim();
      const error = String(order.error || "").trim();
      const details = (code + " " + error).toLowerCase();
      if (!details) return "";
      const targetExchange = normalizeExchange(order.target_exchange || result.target_exchange);
      const exchangeName = exchangeLabel(targetExchange);
      const tradeEnv = order.trade_env === "live" ? "实盘" : "模拟盘";
      const symbol = asText(order.coinpair || order.ticker || result.inst_id);
      const positionSide = positionSideKind(order.position_side || result.position_side, "");
      const positionSideText = positionSide === "long" ? "多单" : (positionSide === "short" ? "空单" : "");
      const marketScope = orderHistoryMarketScope(details);
      if (marketScope) {
        const scopeLabel = marketScope === "all" ? "全部符合条件" : "成交额" + orderTurnoverScopeLabel(marketScope);
        return "该币对不在 " + exchangeName + " " + tradeEnv + " " + scopeLabel + " 范围内（outside_market_" + marketScope + "）";
      }
      if (code === "position_not_open" || details.includes("position is not open")) {
        const positionText = positionSideText ? symbol + " " + positionSideText : symbol + " 对应方向";
        return "当前没有 " + positionText + " 持仓，无法执行平仓（position_not_open）";
      }
      if (details.includes("decode gate response") || details.includes("cannot unmarshal number") || details.includes("create_time")) {
        return "Gate 返回数据格式异常：订单创建时间字段类型不匹配，无法解析订单结果（Gate response decode）";
      }
      if (details.includes("invalid_param_value") && details.includes("price") && details.includes("digit is greater than 12")) {
        return exchangeName + " 拒绝委托价格：有效数字位数超过 12 位（INVALID_PARAM_VALUE）";
      }
      if (details.includes("invalid_signature")) {
        return exchangeName + " API 签名无效，请检查 API Key、Secret 和系统时间（INVALID_SIGNATURE）";
      }
      if (details.includes("credentials are not configured")) {
        return "未配置 " + exchangeName + " API 凭据（credentials_not_configured）";
      }
      if (details.includes("insufficient") && details.includes("balance")) {
        return exchangeName + " 账户余额不足，无法下单（insufficient balance）";
      }
      if (details.includes("permission") && (details.includes("api") || details.includes("trade"))) {
        return exchangeName + " API 没有交易权限，请检查账户权限设置（permission denied）";
      }
      if (details.includes("rate limit") || details.includes("too many requests")) {
        return exchangeName + " 接口请求过于频繁，请稍后重试（rate limit）";
      }
      if (details.includes("timeout") || details.includes("timed out")) {
        return exchangeName + " 接口请求超时，请稍后重试（timeout）";
      }
      if (details.includes("minimum") && (details.includes("size") || details.includes("quantity") || details.includes("amount"))) {
        return exchangeName + " 拒绝下单数量：低于交易所允许的最小数量（minimum order size）";
      }
      if (/^(gate|binance|okx) api error\s*:/i.test(error)) {
        return exchangeName + " 接口返回错误，请查看原始 JSON（API error）";
      }
      if (code) return "下单失败，原因代码：" + code + "（详细内容请查看原始 JSON）";
      return "交易所返回错误（详细内容请查看原始 JSON）";
    }

    function orderCanRetry(order) {
      return !!(order && order.signal_id && order.can_retry && normalizeExchange(order.target_exchange) !== "okx" && !unsupportedOKXInstrumentMessage(order));
    }

    function isManualValueAreaAdd(order) {
      return !!(order && String(order.error_code || "").trim().toLowerCase() === "value_area_conflicting_strategy");
    }

    function unsupportedOKXInstrumentMessage(order) {
      if (!order) return "";
      const result = order.result || {};
      const targetExchange = normalizeExchange(order.target_exchange || result.target_exchange);
      if (targetExchange !== "okx") return "";
      const details = [order.error_code, order.error, result.okx_code, result.okx_msg].filter(Boolean).join(" ").toLowerCase();
      if (!details.includes("okx_instrument_unsupported") && !/(^|[^0-9])51001([^0-9]|$)/.test(details)) return "";
      const instID = normalizePrecisionInstID("okx", result.inst_id || order.coinpair || order.ticker) || "该币对";
      const tradeEnv = order.trade_env === "live" ? "实盘" : "模拟盘";
      return "OKX " + tradeEnv + "不支持 " + instID + "，无法重试";
    }

    function renderOrders() {
      const total = Number(state.ordersTotal || 0);
      const totalPages = ordersTotalPages();
      state.ordersPage = Math.min(Math.max(1, Number(state.ordersPage || 1)), totalPages);
      const search = String(state.ordersSearch || "").trim();
      const statusFilter = String(state.ordersStatus || "").trim();
      const signalFilter = String(state.ordersSignal || "").trim();
      const sourceFilter = String(state.ordersSource || "").trim();
      const coinpairFilter = String(state.ordersCoinpair || "").trim();
      const filters = [];
      if (statusFilter) filters.push("状态: " + orderHistoryStatusText(statusFilter));
      if (signalFilter) filters.push("信号: " + orderHistorySignalFilterText(signalFilter));
      if (sourceFilter) filters.push("信号来源: " + exchangeLabel(sourceFilter));
      if (coinpairFilter) filters.push("币对: " + coinpairFilter);
      if (search) filters.push("搜索: " + search);
      const rows = (state.orders || []).map((order, index) => {
        const targetExchange = normalizeExchange(order.target_exchange || (order.result && order.result.target_exchange));
        const precisionInstID = order.result && order.result.inst_id ? order.result.inst_id : order.coinpair;
        const okxResult = targetExchange === "okx" && order.result && (order.result.ord_id || order.result.okx_code) ? [order.result.ord_id, order.result.okx_code].filter(Boolean).join(" / ") : "";
        const binanceResult = targetExchange === "binance" && order.result && (order.result.ord_id || order.result.binance_code || order.result.binance_msg) ? [order.result.ord_id, order.result.binance_code, order.result.binance_msg].filter(Boolean).join(" / ") : "";
        const gateResult = targetExchange === "gate" && order.result && (order.result.ord_id || order.result.gate_label || order.result.gate_msg) ? [order.result.ord_id, order.result.gate_label, order.result.gate_msg].filter(Boolean).join(" / ") : "";
        const errorText = orderHistoryErrorText(order);
        const unsupportedMessage = unsupportedOKXInstrumentMessage(order);
        const exchangeResult = unsupportedMessage || okxResult || binanceResult || gateResult || errorText || "-";
        const apiID = order.api_id || (order.result && order.result.api_id);
        const sourceExchange = order.source_exchange ? exchangeLabel(order.source_exchange) : "-";
        const tradeEnvText = order.trade_env === "live" ? "实盘" : "模拟";
        const targetText = exchangeLabel(targetExchange) + " " + tradeEnvText + " / " + apiDisplayName(apiID, targetExchange, order.trade_env);
        const tone = order.status === "submitted" ? "ok" : (order.status === "partial" ? "warn" : (order.status === "failed" || order.status === "rejected" ? "bad" : "warn"));
        const canRetry = orderCanRetry(order);
        const retrying = canRetry && state.retrying[order.signal_id];
        const manualAdd = isManualValueAreaAdd(order);
        const retryButtonClass = retrying ? "btn small is-saving" : "btn small";
        const retryButtonAttrs = retrying ? ' disabled aria-busy="true"' : "";
        const retryButtonLabel = retrying ? (manualAdd ? "加仓中" : "重试中") : (manualAdd ? "手动加仓" : "重试");
        const retryButton = canRetry ? '<button class="' + retryButtonClass + '" type="button" data-retry-id="' + escapeHTML(order.signal_id) + '"' + retryButtonAttrs + (manualAdd ? ' title="按最新市价沿用原金额手动加仓"' : "") + ">" + retryButtonLabel + "</button>" : "";
        const rawJSONButton = orderRawJSONText(order) ? '<button class="btn small order-json-button" type="button" data-order-json-index="' + index + '">JSON</button>' : "";
        const statusCell = '<div class="status-cell order-status-actions">' + pill(orderHistoryStatusText(order.status), tone) + rawJSONButton + "</div>";
        return "<tr>" +
          '<td class="time">' + escapeHTML(shanghaiTime(order.accepted_at)) + "</td>" +
          '<td class="order-status">' + statusCell + "</td>" +
          "<td>" + escapeHTML(sourceExchange) + "</td>" +
          '<td class="order-target">' + escapeHTML(targetText) + "</td>" +
          "<td>" + escapeHTML(orderHistoryDirectionText(order)) + "</td>" +
          '<td class="order-strategy">' + escapeHTML(orderHistoryStrategyText(order)) + "</td>" +
          '<td class="order-signal-route">' + escapeHTML(orderHistorySignalRouteText(order)) + "</td>" +
          '<td class="order-market">' + escapeHTML(orderHistoryMarketText(order)) + "</td>" +
          "<td>" + escapeHTML(asText(order.coinpair)) + "</td>" +
          "<td>" + escapeHTML(formatCachedSymbolPrice(targetExchange, precisionInstID, order.price)) + "</td>" +
          "<td>" + escapeHTML(formatUSDTAmount(order.amount)) + "</td>" +
          '<td class="order-okx"><div class="okx-cell"><span class="okx-text">' + escapeHTML(exchangeResult) + "</span>" + retryButton + "</div></td>" +
          "</tr>";
      });
      $("order-rows").innerHTML = rows.join("") || '<tr><td colspan="12" class="muted">' + (filters.length ? "无匹配订单" : "-") + '</td></tr>';
      const status = $("order-history-status");
      const pageInfo = $("order-page-info");
      const prev = $("order-prev");
      const next = $("order-next");
      if (status) status.textContent = total ? ("共 " + total + " 条" + (filters.length ? " / " + filters.join(" / ") : "")) : (filters.length ? "无匹配 / " + filters.join(" / ") : "-");
      if (pageInfo) pageInfo.textContent = total ? ("第 " + state.ordersPage + " / " + totalPages + " 页") : "-";
      if (prev) prev.disabled = state.ordersPage <= 1;
      if (next) next.disabled = state.ordersPage >= totalPages;
      syncOrderSearchControls();
    }

    function changeOrdersPage(delta) {
      const totalPages = ordersTotalPages();
      const nextPage = Math.min(Math.max(1, Number(state.ordersPage || 1) + delta), totalPages);
      if (nextPage === state.ordersPage) return;
      state.ordersPage = nextPage;
      loadOrders(false).catch((err) => toast(err.message));
    }

    function tradeMonitorTime(value) {
      if (!value) return "-";
      const numeric = Number(value);
      if (Number.isFinite(numeric) && numeric > 0) return shanghaiTime(numeric);
      return shanghaiTime(value);
    }

    function tradeMonitorStatusText(value) {
      const status = String(value || "").toLowerCase();
      if (status === "entry_pending") return "等待入口";
      if (status === "open") return "持仓中";
      if (status === "exited") return "已退出";
      if (status === "sl_hit") return "止损";
      if (status === "tp_hit") return "止盈";
      if (status === "reentry_submitted") return "已补回";
      if (status === "cooldown") return "冷却";
      if (status === "blocked") return "阻止";
      return asText(value);
    }

    function tradeMonitorStatusTone(value) {
      const status = String(value || "").toLowerCase();
      if (status === "open" || status === "tp_hit" || status === "reentry_submitted") return "ok";
      if (status === "sl_hit" || status === "cooldown" || status === "blocked") return "warn";
      return "";
    }

    function tradeMonitorEventText(value) {
      const eventType = String(value || "").toLowerCase();
      if (eventType === "poll_error") return "轮询错误";
      if (eventType === "lifecycle_open") return "入口成交";
      if (eventType === "lifecycle_exit") return "退出成交";
      if (eventType === "auto_reentry_cooldown") return "补回冷却";
      if (eventType === "auto_reentry_blocked") return "补回阻止";
      if (eventType === "auto_reentry_failed") return "补回失败";
      if (eventType === "auto_reentry_submitted") return "补回提交";
      return asText(value);
    }

    function tradeMonitorReconciliationReason(value) {
      const reason = String(value || "").toLowerCase();
      if (reason === "missing_close_order_evidence") return "缺少平仓订单证据";
      if (reason === "ambiguous_exit_lifecycles") return "多个持仓生命周期均可能匹配";
      if (reason === "no_unique_exit_candidate") return "没有唯一可匹配的持仓生命周期";
      return asText(value);
    }

    function tradeMonitorReconciliationStatus(value) {
      const status = String(value || "").toLowerCase();
      if (status === "ambiguous") return "归属不唯一";
      if (status === "unmatched") return "待补充证据";
      return asText(value);
    }

    function tradeMonitorActionText(action) {
      const value = String(action || "").toLowerCase();
      if (value === "buy") return "多";
      if (value === "sell") return "空";
      return asText(action);
    }

    function tradeMonitorListText(values) {
      if (!Array.isArray(values) || values.length === 0) return "-";
      return values.filter((item) => item !== null && item !== undefined && String(item).trim() !== "").join(", ") || "-";
    }

    function renderTradeMonitor() {
      const data = state.tradeMonitor || {};
      const checkpoints = Array.isArray(data.checkpoints) ? data.checkpoints : [];
      const lifecycles = Array.isArray(data.lifecycles) ? data.lifecycles : [];
      const events = Array.isArray(data.events) ? data.events : [];
      const unreconciledFills = Array.isArray(data.unreconciled_fills) ? data.unreconciled_fills : [];
      const fillMonitor = data.fill_monitor || {};
      const autoReentry = data.auto_reentry || {};
      const statusText = state.tradeMonitorError || (data.updated_at ? "更新于 " + shanghaiTime(data.updated_at) : "-");
      $("trade-monitor-status").textContent = statusText;
      $("trade-monitor-running").textContent = data.running ? "running" : (fillMonitor.enabled ? "waiting" : "disabled");
      $("trade-monitor-reentry").textContent = autoReentry.enabled ? ("enabled / " + asText(autoReentry.reentry_amount_pct) + "%") : "disabled";
      $("trade-monitor-lifecycle-count").textContent = asText(lifecycles.length);
      $("trade-monitor-unreconciled-count").textContent = asText(unreconciledFills.length);
      $("trade-monitor-event-count").textContent = asText(events.length);
      $("trade-monitor-checkpoints").innerHTML = checkpoints.map((row) => {
        return "<tr>" +
          "<td>" + escapeHTML(exchangeLabel(row.exchange)) + "</td>" +
          "<td>" + escapeHTML(asText(row.api_id)) + "</td>" +
          "<td>" + escapeHTML(asText(row.symbol)) + "</td>" +
          "<td>" + escapeHTML(tradeMonitorTime(row.last_fill_time)) + "</td>" +
          "<td>" + escapeHTML(tradeMonitorTime(row.last_polled_at)) + "</td>" +
          "<td>" + escapeHTML(asText(row.last_error)) + "</td>" +
          "</tr>";
      }).join("") || '<tr><td colspan="6" class="muted">暂无 checkpoint</td></tr>';
      $("trade-monitor-lifecycles").innerHTML = lifecycles.map((row) => {
        const entryIDs = tradeMonitorListText(row.entry_order_ids);
        const exitID = row.exit_price ? (asText(row.exit_price) + " / " + formatUSDTLabel(row.realized_pnl)) : "-";
        const reentry = row.reentry_signal_id ? asText(row.reentry_signal_id) : ("次数 " + asText(row.reentry_count || 0));
        return "<tr>" +
          '<td class="time">' + escapeHTML(tradeMonitorTime(row.updated_at)) + "</td>" +
          "<td>" + pill(tradeMonitorStatusText(row.status), tradeMonitorStatusTone(row.status)) + "</td>" +
          "<td>" + escapeHTML(asText(row.api_id)) + "</td>" +
          "<td>" + escapeHTML(asText(row.symbol)) + "</td>" +
          "<td>" + escapeHTML(tradeMonitorActionText(row.action)) + "</td>" +
          "<td>" + escapeHTML(entryIDs) + "</td>" +
          "<td>" + escapeHTML(exitID) + "</td>" +
          "<td>" + escapeHTML(reentry) + "</td>" +
          "</tr>";
      }).join("") || '<tr><td colspan="8" class="muted">暂无 lifecycle</td></tr>';
      $("trade-monitor-unreconciled-fills").innerHTML = unreconciledFills.map((row) => {
        const orderTrade = (row.order_id ? asText(row.order_id) : "-") + " / " + asText(row.trade_id);
        const retries = asText(row.attempt_count) + " 次 / " + tradeMonitorTime(row.last_attempted_at);
        return "<tr>" +
          '<td class="time">' + escapeHTML(tradeMonitorTime(row.fill_time)) + "</td>" +
          "<td>" + escapeHTML(asText(row.api_id)) + "</td>" +
          "<td>" + escapeHTML(asText(row.symbol)) + "</td>" +
          "<td>" + escapeHTML(orderTrade) + "</td>" +
          "<td>" + escapeHTML(asText(row.side) + (row.position_side ? " / " + row.position_side : "")) + "</td>" +
          "<td>" + pill(tradeMonitorReconciliationStatus(row.status), "warn") + "</td>" +
          "<td>" + escapeHTML(tradeMonitorReconciliationReason(row.reason)) + "</td>" +
          "<td>" + escapeHTML(asText(row.candidate_lifecycle_count)) + "</td>" +
          "<td>" + escapeHTML(retries) + "</td>" +
          "</tr>";
      }).join("") || '<tr><td colspan="9" class="muted">暂无待核对成交</td></tr>';
      $("trade-monitor-events").innerHTML = events.map((row) => {
        return "<tr>" +
          '<td class="time">' + escapeHTML(tradeMonitorTime(row.event_time)) + "</td>" +
          "<td>" + escapeHTML(tradeMonitorEventText(row.event_type)) + "</td>" +
          "<td>" + escapeHTML(asText(row.api_id)) + "</td>" +
          "<td>" + escapeHTML(asText(row.symbol)) + "</td>" +
          "<td>" + escapeHTML(tradeMonitorStatusText(row.status)) + "</td>" +
          "<td>" + escapeHTML(asText(row.message)) + "</td>" +
          "</tr>";
      }).join("") || '<tr><td colspan="6" class="muted">暂无事件</td></tr>';
    }

    function renderUpgrade() {
      const localRelease = state.upgrade && state.upgrade.can_start === false;
      $("start-upgrade").disabled = !state.upgrade || localRelease;
      $("upgrade-output").textContent = localRelease
        ? "请在发布机运行 deploy/publish-linux.ps1 打包并发布。"
        : formatUpgradeLog(state.upgrade);
    }

    function formatUpgradeLog(upgrade) {
      if (!upgrade || !upgrade.status) return "-";
      const lines = [];
      const status = asText(upgrade.status);
      const runID = asText(upgrade.run_id || "-");
      lines.push("[" + upgradeLogTime(upgrade.started_at) + "] upgrade " + status + " run_id=" + runID);
      if (upgrade.finished_at && !zeroTime(upgrade.finished_at)) {
        lines.push("[" + upgradeLogTime(upgrade.finished_at) + "] finished status=" + status);
      }
      const steps = Array.isArray(upgrade.steps) ? upgrade.steps : [];
      steps.forEach((step, index) => {
        const label = asText(step.name || ("step_" + (index + 1)));
        const started = upgradeLogTime(step.started || upgrade.started_at);
        lines.push("[" + started + "] " + label + " started");
        if (step.command) lines.push("  $ " + asText(step.command));
        appendUpgradeBlock(lines, step.output, "  | ");
        if (step.error) appendUpgradeBlock(lines, step.error, "  ! ");
        if (step.finished && !zeroTime(step.finished)) {
          lines.push("[" + upgradeLogTime(step.finished) + "] " + label + " finished");
        }
      });
      if (upgrade.error) appendUpgradeBlock(lines, upgrade.error, "ERROR ");
      return lines.join("\n");
    }

    function appendUpgradeBlock(lines, text, prefix) {
      const raw = (text === null || text === undefined ? "" : String(text)).replace(/\r\n/g, "\n").replace(/\r/g, "\n").trimEnd();
      if (!raw) return;
      raw.split("\n").forEach((line) => lines.push(prefix + line));
    }

    function upgradeLogTime(value) {
      if (!value || zeroTime(value)) return "-";
      return shanghaiTime(value);
    }

    function zeroTime(value) {
      return !value || String(value).startsWith("0001-01-01");
    }

    async function saveConfig() {
      const patch = {
        server: { addr: $("cfg-addr").value.trim() },
        data_file: $("cfg-data-file").value.trim(),
        database_file: $("cfg-database-file").value.trim(),
        trading: {
          env: $("cfg-env").value,
          allow_live_trading: $("cfg-live").checked,
          binance_base_url: $("cfg-binance-base-url").value.trim(),
          binance_demo_base_url: $("cfg-binance-demo-base-url").value.trim(),
          gate_base_url: $("cfg-gate-base-url").value.trim(),
          gate_demo_base_url: $("cfg-gate-demo-base-url").value.trim(),
          default_margin_mode: $("cfg-margin").value,
          position_mode: $("cfg-position").value,
          signal_ttl_seconds: Number($("cfg-ttl").value)
        }
      };
      state.config = await api("/tvbot/config", { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(patch) });
      applyMenuSettings();
      renderConfig();
      renderDashboard();
      renderMenuSettings();
      updateMetrics();
      toast("订单配置已保存");
    }

    let orderSettingsSaveResetTimer = 0;

    function resetOrderSettingsSaveButton() {
      const button = $("save-order-settings");
      if (!button) return;
      button.classList.remove("is-saving", "is-saved", "is-error");
      button.disabled = false;
      button.removeAttribute("aria-busy");
      button.textContent = "保存下单设置";
    }

    function setOrderSettingsSaveButtonState(state) {
      const button = $("save-order-settings");
      if (!button) return;
      if (orderSettingsSaveResetTimer) {
        window.clearTimeout(orderSettingsSaveResetTimer);
        orderSettingsSaveResetTimer = 0;
      }
      resetOrderSettingsSaveButton();
      if (state === "saving") {
        button.classList.add("is-saving");
        button.disabled = true;
        button.setAttribute("aria-busy", "true");
        button.textContent = "保存中…";
        return;
      }
      if (state === "saved") {
        button.classList.add("is-saved");
        button.textContent = "保存完成 ✓";
        orderSettingsSaveResetTimer = window.setTimeout(resetOrderSettingsSaveButton, 1600);
        return;
      }
      if (state === "error") {
        button.classList.add("is-error");
        button.textContent = "保存失败，重试";
        orderSettingsSaveResetTimer = window.setTimeout(resetOrderSettingsSaveButton, 2400);
      }
    }

    function quantGlassSettingsURL() {
      const base = (document.querySelector('meta[name="app-base"]') || {}).content || "/";
      return new URL("api/v1/alerts/quantglass-settings", new URL(base, window.location.origin)).href;
    }
    async function loadQuantGlassSettings() {
      try {
      const q = await api(quantGlassSettingsURL());
      $("qg-symbol").value = q.symbol || "ETHUSDT";
      $("qg-amount").value = q.notional_usd || 0;
      $("qg-leverage").value = q.leverage || "";
      $("qg-cooldown").value = q.close_cooldown_minutes ?? 60;
      $("qg-mode").value = q.confirmation_mode || "consecutive";
      $("qg-count").value = q.confirmation_count || 1;
      $("qg-close-imbalance").value = q.min_close_imbalance_percent || 15;
      $("qg-close-delay").value = q.close_delay_minutes || 0;
      $("qg-entry-count").value = q.entry_confirmation_count || 1;
      $("qg-interval").value = q.entry_interval_minutes || 0;
      $("qg-long-deviation").value = q.long_add_deviation_pct || 1;
      $("qg-short-deviation").value = q.short_add_deviation_pct || 1;
      $("qg-max").value = q.max_entries || 6;
      $("qg-open").checked = q.open_enabled;
      $("qg-close").checked = q.close_enabled;
      quantGlassSettingsLoaded = true;
      $("qg-status").textContent = "已读取";
      } catch (err) { quantGlassSettingsLoaded = false; throw err; }
    }
    async function saveQuantGlassSettings() {
      if (!quantGlassSettingsLoaded) throw new Error("QuantGlass 设置尚未读取，请刷新页面后重试");
      for (const id of ["qg-amount", "qg-leverage", "qg-cooldown", "qg-count", "qg-close-imbalance", "qg-close-delay", "qg-entry-count", "qg-interval", "qg-long-deviation", "qg-short-deviation", "qg-max"]) if (!$(id).reportValidity()) throw new Error("请检查 QuantGlass 设置");
      $("qg-status").textContent = "正在保存…";
      try {
        await api(quantGlassSettingsURL(), {method: "POST", headers: {"Content-Type":"application/json"}, body: JSON.stringify({symbol: $("qg-symbol").value, notional_usd: Number($("qg-amount").value), leverage: Number($("qg-leverage").value), close_cooldown_minutes: Number($("qg-cooldown").value), confirmation_mode: $("qg-mode").value, confirmation_count: Number($("qg-count").value), min_close_imbalance_percent: Number($("qg-close-imbalance").value), close_delay_minutes: Number($("qg-close-delay").value), entry_confirmation_count: Number($("qg-entry-count").value), entry_interval_minutes: Number($("qg-interval").value), long_add_deviation_pct: Number($("qg-long-deviation").value), short_add_deviation_pct: Number($("qg-short-deviation").value), max_entries: Number($("qg-max").value), open_enabled: $("qg-open").checked, close_enabled: $("qg-close").checked})});
        $("qg-status").textContent = "已保存";
      } catch (err) { $("qg-status").textContent = "保存失败：" + err.message; throw err; }
    }
    async function saveOrderSettings() {
      setOrderSettingsSaveButtonState("saving");
      try {
        const previousScope = marketTurnoverScope();
        await saveQuantGlassSettings();
        const patch = {
          trading: {
            order_amount_usdt: Number($("order-amount").value),
            order_amount_mode: $("order-amount-mode").value,
            order_amount_pct: Number($("order-amount-pct").value),
            max_open_coinpairs: Number($("order-max-open-coinpairs").value),
            leverage: Number($("order-leverage").value),
            order_type: $("order-type").value,
            market_turnover_scope: $("order-turnover-scope").value,
            gamma_negative_policy: selectedGammaNegativePolicy(),
            gamma_flip_guard_enabled: $("gamma-flip-guard-enabled").checked,
            gamma_flip_near_pct: Number($("gamma-flip-near-pct").value),
            gamma_flip_confirm_samples: Number($("gamma-flip-confirm-samples").value),
            risk_type: "none",
            protection_orders_enabled: false,
            take_profit_pct: Number($("order-tp").value),
            stop_loss_pct: Number($("order-sl").value),
            trailing_pct: Number($("order-trailing").value),
            long_limit_price_multiplier: Number($("order-long-multiplier").value),
            short_limit_price_multiplier: Number($("order-short-multiplier").value),
            layered_order: readLayeredOrderConfig(),
            pyramid_order: readPyramidOrderConfig()
          }
        };
        try {
          state.config = await api("/tvbot/config", { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(patch) });
        } catch (err) { throw new Error("QuantGlass 设置已保存，但通用下单设置保存失败：" + err.message); }
        applyMenuSettings();
        renderOrderSettings();
        renderMarketTurnoverScope();
        renderDashboard();
        renderMenuSettings();
        updateMetrics();
        toast("下单设置已保存");
        if (previousScope !== marketTurnoverScope()) {
          await loadSymbols(false).catch((err) => toast("下单设置已保存，币对列表刷新失败：" + err.message));
        }
        setOrderSettingsSaveButtonState("saved");
      } catch (err) {
        setOrderSettingsSaveButtonState("error");
        throw err;
      }
    }

    let positionMonitorSaveResetTimer = 0;

    function resetPositionMonitorSaveButton() {
      const button = $("save-position-monitor");
      if (!button) return;
      button.classList.remove("is-saving", "is-saved", "is-error");
      button.disabled = false;
      button.removeAttribute("aria-busy");
      button.textContent = "保存自动扫描";
    }

    function setPositionMonitorSaveButtonState(state) {
      const button = $("save-position-monitor");
      if (!button) return;
      if (positionMonitorSaveResetTimer) {
        window.clearTimeout(positionMonitorSaveResetTimer);
        positionMonitorSaveResetTimer = 0;
      }
      resetPositionMonitorSaveButton();
      if (state === "saving") {
        button.classList.add("is-saving");
        button.disabled = true;
        button.setAttribute("aria-busy", "true");
        button.textContent = "保存中…";
        return;
      }
      if (state === "saved") {
        button.classList.add("is-saved");
        button.textContent = "保存完成 ✓";
        positionMonitorSaveResetTimer = window.setTimeout(resetPositionMonitorSaveButton, 1600);
        return;
      }
      if (state === "error") {
        button.classList.add("is-error");
        button.textContent = "保存失败，重试";
        positionMonitorSaveResetTimer = window.setTimeout(resetPositionMonitorSaveButton, 2400);
      }
    }

    async function savePositionMonitor() {
      setPositionMonitorSaveButtonState("saving");
      try {
        const patch = {
          trading: {
            position_monitor: {
              enabled: $("position-monitor-enabled").checked,
              poll_interval_seconds: Number($("position-monitor-interval").value),
              take_profit_pct: Number($("position-monitor-tp").value),
              stop_loss_pct: Number($("position-monitor-sl").value),
              min_holding_minutes: Math.max(15, Number($("position-monitor-min-minutes").value || 15)),
              stop_loss_min_holding_minutes: Number($("position-monitor-sl-minutes").value),
              low_margin_close_enabled: $("position-monitor-low-margin-enabled").checked,
              low_margin_threshold_usdt: Number($("position-monitor-low-margin-threshold").value),
              low_margin_holding_hours: Number($("position-monitor-low-margin-hours").value),
              daily_close_enabled: $("position-monitor-daily-enabled").checked,
              daily_close_time: $("position-monitor-daily-time").value || "06:00"
            }
          }
        };
        state.config = await api("/tvbot/config", { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(patch) });
        renderPositionMonitor();
        renderDashboard();
        updateMetrics();
        toast("自动扫描持仓已保存");
        setPositionMonitorSaveButtonState("saved");
      } catch (err) {
        setPositionMonitorSaveButtonState("error");
        throw err;
      }
    }

    async function saveMenuSettings() {
      const patch = { ui: { default_tab: configuredDefaultTab(), menu_items: currentMenuItems() } };
      state.config = await api("/tvbot/config", { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(patch) });
      applyMenuSettings();
      syncActiveTabAfterMenuSettings();
      renderMenuSettings();
      toast("菜单设置已保存");
    }

    function apiKeyTestBody(exchange, env, id, includeCredentials) {
      const body = { exchange: exchange, env: env, id: id };
      if (includeCredentials) {
        body.api_key = $("key-api").value.trim();
        body.secret_key = $("key-secret").value.trim();
        body.passphrase = exchange === "okx" ? $("key-passphrase").value.trim() : "";
      }
      return body;
    }

    function apiKeySaveBody(exchange, env, active) {
      return {
        exchange: exchange,
        env: env,
        id: $("key-id").value.trim(),
        name: $("key-name").value.trim(),
        api_key: $("key-api").value.trim(),
        secret_key: $("key-secret").value.trim(),
        passphrase: exchange === "okx" ? $("key-passphrase").value.trim() : "",
        active: active
      };
    }

    async function requestAPIKeyTest(body) {
      $("okx-output").textContent = "checking...";
      const result = await api("/tvbot/api-keys/test", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
      $("okx-output").textContent = JSON.stringify(result, null, 2);
      return result;
    }

    function applyAPIKeyTestResult(result, exchange, env, requestedID) {
      state.apiKeyTest = result;
      state.apiKeyTestID = result.api_id || requestedID || state.selectedAPIID || "";
      state.apiKeyTestExchange = exchange;
      state.apiKeyTestEnv = env;
      state.apiKeyTestStale = false;
      state.apiKeyTestError = null;
      state.apiKeyTestFingerprint = apiKeyFormFingerprint(exchange, env);
      renderAPIKeyStatus(requestedID || state.selectedAPIID || result.api_id || "");
    }

    function clearAPIKeyTestState(exchange) {
      state.apiKeyTest = null;
      state.apiKeyTestID = "";
      state.apiKeyTestExchange = exchange || state.apiKeyExchange;
      state.apiKeyTestEnv = state.apiKeyEnv === "live" ? "live" : "demo";
      state.apiKeyTestStale = false;
      state.apiKeyTestError = null;
      state.apiKeyTestFingerprint = "";
      updateAPIKeySaveState();
    }

    async function persistAPIKey(body, exchange, env) {
      const saved = await api("/tvbot/api-keys?exchange=" + encodeURIComponent(exchange) + "&env=" + env, { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
      state.apiKeysByEnvironment[env][exchange] = saved;
      state.apiKeysByExchange = state.apiKeysByEnvironment[env];
      state.apiKeys = apiKeyStatus(exchange);
      if (!state.config) state.config = {};
      if (!state.config.trading) state.config.trading = {};
      if (body.active) {
        state.config.trading.target_exchange = exchange;
        state.config.trading.target_api_id = state.apiKeys.active_id || body.id || "";
        state.config.trading.target_trade_env = env;
      } else if (configuredTradeTarget().exchange === exchange) {
        state.config.trading.target_exchange = "";
        state.config.trading.target_api_id = "";
        state.config.trading.target_trade_env = "";
      }
      state.selectedAPIID = body.id || state.apiKeys.active_id || "default";
      state.selectedAPIIDs[exchange] = state.selectedAPIID;
      state.apiKeyTestError = null;
      state.exchangeAvailabilityReady = true;
      renderGlobalExchangeSwitch();
      renderAPIKeys(true);
      renderTemplateAPIs();
      renderPositionAPIs();
      renderOrders();
      updateMetrics();
      return saved;
    }

    async function autoSaveAPIKeyDeactivation() {
      const exchange = normalizeExchange(state.apiKeyExchange);
      const env = state.apiKeyEnv === "live" ? "live" : "demo";
      const id = $("key-id").value.trim();
      const account = selectedAPIAccount(id, exchange, env);
      if (!account || account.configured !== true) return;
      if (state.apiKeyDeactivationSaving) return;
      state.apiKeyDeactivationSaving = true;
      $("key-active").disabled = true;
      try {
        await persistAPIKey(apiKeySaveBody(exchange, env, false), exchange, env);
        toast(exchangeLabel(exchange) + " 已取消交易 API，状态已自动保存");
      } catch (err) {
        $("key-active").checked = true;
        renderAPIKeyStatus(state.selectedAPIID);
        throw err;
      } finally {
        state.apiKeyDeactivationSaving = false;
        $("key-active").disabled = false;
      }
    }

    async function saveAPIKeys() {
      if (!apiKeyTestMatchesCurrentForm()) {
        toast("请先测试 API，并确认返回有效的 USDT 余额");
        updateAPIKeySaveState();
        return;
      }
      const exchange = normalizeExchange(state.apiKeyExchange);
      const env = state.apiKeyEnv === "live" ? "live" : "demo";
      const body = apiKeySaveBody(exchange, env, $("key-active").checked);
      await persistAPIKey(body, exchange, env);
      toast(exchangeLabel(exchange) + " API Key 已保存");
    }

    async function testAPIKeys() {
      const exchange = normalizeExchange(state.apiKeyExchange);
      const env = state.apiKeyEnv === "live" ? "live" : "demo";
      const body = apiKeyTestBody(exchange, env, $("key-id").value.trim(), true);
      const button = $("test-api-keys");
      button.disabled = true;
      button.classList.add("is-saving");
      button.setAttribute("aria-busy", "true");
      button.textContent = "测试中…";
      try {
        clearAPIKeyTestState(exchange);
        const result = await requestAPIKeyTest(body);
        applyAPIKeyTestResult(result, exchange, env, body.id || state.selectedAPIID || result.api_id || "");
        if (!apiKeyTestHasNormalBalance(result)) {
          const message = result && result.ok === true && result.usdt_balance_found !== true
            ? "API 测试成功，但未返回有效的 USDT 余额"
            : "API 测试未返回有效的 USDT 余额";
          state.apiKeyTestError = { exchange: exchange, env: env, api_id: body.id || state.selectedAPIID || "", message: message };
          renderAPIKeyStatus(state.selectedAPIID);
          throw new Error(message);
        }
        toast(exchangeLabel(exchange) + " 连接测试通过，USDT 余额正常");
      } finally {
        button.disabled = false;
        button.classList.remove("is-saving");
        button.removeAttribute("aria-busy");
        button.textContent = "测试 API";
      }
    }

    async function makeTemplate() {
      const req = {
        target_exchange: normalizeExchange($("tpl-target-exchange").value),
        trade_env: templateTradeEnv(),
        api_id: $("tpl-api-id").value,
        coinpair: $("tpl-coinpair").value,
        direction: $("tpl-direction").value,
        price_source: $("tpl-price-source").value
      };
      const resp = await api("/tvbot/templates", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(req) });
      $("template-output").value = resp.json || "";
      renderTemplateTitle(new Date());
      toast("模板已生成");
    }

    function openTemplateFromSymbolButton(button) {
      const symbol = String(button.dataset.templateSymbol || "").trim();
      if (!symbol) return;
      const opened = window.open(templatePageURLFromButton(button), "_blank");
      if (opened) {
        try {
          opened.opener = null;
          opened.focus();
        } catch (err) {}
      } else {
        toast("浏览器拦截了弹出页面");
      }
    }

    async function applyTemplateQueryParams() {
      if (tabFromRoute() !== "template") return;
      const params = new URLSearchParams(location.search);
      const symbol = String(params.get("coinpair") || "").trim();
      if (!symbol) return;
      $("tpl-target-exchange").value = selectableExchange(params.get("target_exchange") || activeExchange());
      $("tpl-trade-env").value = params.get("trade_env") === "live" ? "live" : "demo";
      $("tpl-direction").value = ["both", "long", "short"].includes(params.get("direction")) ? params.get("direction") : "both";
      $("tpl-price-source").value = ["close", "high", "low"].includes(params.get("price_source")) ? params.get("price_source") : "close";
      renderTemplateAPIs();
      const apiID = String(params.get("api_id") || "").trim();
      if (apiID) $("tpl-api-id").value = apiID;
      if (!state.symbols) {
        await loadSymbols(false);
      }
      renderTemplateCoinpairs();
      $("tpl-coinpair").value = symbol;
      await makeTemplate();
    }

    async function retryOrder(signalID) {
      if (!signalID || state.retrying[signalID]) return;
      state.retrying[signalID] = true;
      renderOrders();
      try {
        const result = await api("/tvbot/orders/" + encodeURIComponent(signalID) + "/retry", { method: "POST" });
        const retryPrice = result && result.price ? (" @ " + asText(result.price)) : "";
        if (result && result.manual_add) {
          toast("手动加仓已提交" + retryPrice);
        } else if (result && result.status === "ignored") {
          toast("重试仍被忽略: " + asText(result.reason || "当前安全规则"));
        } else if (result && result.status === "duplicate") {
          toast("重试信号重复: " + asText(result.signal_id));
        } else {
          toast("按现价重试已触发 " + asText(result.signal_id) + retryPrice);
        }
        await loadOrders();
        window.setTimeout(() => loadOrders().catch((err) => toast(err.message)), 1600);
      } catch (err) {
        try { await loadOrders(); } catch (_) {}
        throw err;
      } finally {
        delete state.retrying[signalID];
        renderOrders();
      }
    }

    async function submitPositionClose(body) {
      return api("/tvbot/positions/close", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body)
      });
    }

    async function submitPositionOpen(body) {
      return api("/tvbot/positions/open", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body)
      });
    }

    function positionCloseBody(row, mode) {
      return addRequestedPositionEnvironment({
        exchange: normalizeExchange(row && (row._exchange || row.exchange || "okx")),
        api_id: row && (row._api_id || row.api_id) || "",
        inst_id: row && (row.instId || row.inst_id) || "",
        pos_side: row && (row.posSide || row.pos_side) || "",
        mode: mode || "market"
      });
    }

    function positionOpenBody(button) {
      return addRequestedPositionEnvironment({
        exchange: normalizeExchange(button.dataset.exchange || "okx"),
        api_id: button.dataset.apiId || "",
        inst_id: button.dataset.instId || "",
        pos_side: button.dataset.posSide || "",
        mode: button.dataset.positionOpen || "market",
        ratio: Number(button.dataset.positionRatio || "0")
      });
    }

    async function savePositionOpenMode(input) {
      const key = input.dataset.positionKey || "";
      if (!key || state.positionOpenModeSaving[key]) return;
      const exchange = input.dataset.exchange || "okx";
      const apiID = input.dataset.apiId || "";
      const instID = input.dataset.instId || "";
      const posSide = input.dataset.posSide || "";
      const previous = positionOpenModeForKey(key);
      const mode = input.checked ? "market" : "limit";
      const requestSeq = (Number(state.positionOpenModeRequestSeq[key]) || 0) + 1;
      state.positionOpenModeRequestSeq[key] = requestSeq;
      state.positionOpenModePending[key] = mode;
      state.positionOpenModeSaving[key] = true;
      renderPositions();
      const controller = new AbortController();
      const timeout = window.setTimeout(() => controller.abort(), 10000);
      try {
        const result = await api("/tvbot/positions/open-mode", {
          method: "PUT",
          headers: { "Content-Type": "application/json" },
          signal: controller.signal,
          body: JSON.stringify({
            exchange: exchange,
            api_id: apiID,
            inst_id: instID,
            pos_side: posSide,
            mode: mode
          })
        });
        if (state.positionOpenModeRequestSeq[key] !== requestSeq) return;
        setPositionOpenModeForKey(key, result && result.mode ? result.mode : mode);
        delete state.positionOpenModePending[key];
        toast((mode === "limit" ? "限价" : "市价") + "增仓方式已保存");
      } catch (err) {
        if (state.positionOpenModeRequestSeq[key] !== requestSeq) return;
        delete state.positionOpenModePending[key];
        setPositionOpenModeForKey(key, previous);
        const message = err && err.name === "AbortError" ? "保存超时，请稍后重试" : err.message;
        toast("增仓方式保存失败：" + message);
      } finally {
        window.clearTimeout(timeout);
        if (state.positionOpenModeRequestSeq[key] === requestSeq) {
          delete state.positionOpenModePending[key];
          delete state.positionOpenModeSaving[key];
          renderPositions();
        }
      }
    }

    function positionOpenEstimateText(button) {
      const size = positionNumber(button.dataset.pos || "");
      const ratio = Number(button.dataset.positionRatio || "0");
      if (!Number.isFinite(size) || !Number.isFinite(ratio) || size <= 0 || ratio <= 0) return "数量待实时确认";
      return "约 " + formatNumber(size * ratio) + " 个单位";
    }

    async function openPosition(button) {
      if (state.positionClosingAll) return;
      const body = positionOpenBody(button);
      const exchange = body.exchange;
      const instID = body.inst_id || "";
      const posSide = body.pos_side || "";
      const positionKind = positionSideKind(posSide, button.dataset.pos || "");
      const sideKey = (posSide || "net").toLowerCase();
      const key = [exchange, body.api_id || "", instID.toUpperCase(), sideKey === "both" ? "net" : sideKey].join("|");
      if (!instID || !body.ratio || !positionKind || state.positionOpening[key] || state.positionClosing[key]) return;
      const modeLabel = body.mode === "limit" ? "限价" : "市价";
      if (positionEnvironment() === "live") {
        const direction = positionKind === "long" ? "多单" : "空单";
        const percent = Math.round(Number(body.ratio) * 100) + "%";
        if (!window.confirm("确认提交 " + exchangeLabel(exchange) + " " + instID + " " + direction + " " + modeLabel + "开仓 " + percent + "？\n" + positionOpenEstimateText(button))) return;
      }
      state.positionOpening[key] = true;
      renderPositions();
      try {
        const result = await submitPositionOpen(body);
        const percent = Math.round(Number(body.ratio) * 100) + "%";
        toast(modeLabel + "开仓已提交 " + instID + " " + percent + " " + (positionKind === "long" ? "多单" : "空单"));
        await Promise.all([loadPositionView(true), loadOrders()]);
        if (result && result.signal_id) toast("开仓信号 " + asText(result.signal_id) + " 已记录");
      } finally {
        delete state.positionOpening[key];
        renderPositions();
      }
    }

    async function closeAllPositions() {
      if (state.positionClosingAll) return;
      const rows = state.positions && Array.isArray(state.positions.positions) ? state.positions.positions : [];
      const targets = rows.filter((row) => row && String(row.instId || "").trim());
      if (!targets.length) {
        toast("当前没有可平仓的持仓");
        return;
      }
      const exchange = activeExchange();
      if (!window.confirm("确认一键平掉当前 " + exchangeLabel(exchange) + " 的 " + targets.length + " 个持仓？将提交市价平仓。")) return;

      state.positionClosingAll = true;
      const failures = [];
      let successCount = 0;
      try {
        renderPositions();
        for (const row of targets) {
          const body = positionCloseBody(row, "market");
          const key = positionCloseRowKey(row);
          if (state.positionClosing[key]) continue;
          state.positionClosing[key] = true;
          try {
            await submitPositionClose(body);
            successCount++;
          } catch (err) {
            failures.push(String(row.instId || "持仓") + ": " + (err && err.message ? err.message : String(err)));
          } finally {
            delete state.positionClosing[key];
          }
        }
        await loadPositionView(true);
      } finally {
        state.positionClosingAll = false;
        renderPositions();
      }
      if (failures.length) {
        toast("一键平仓完成：成功 " + successCount + " 个，失败 " + failures.length + " 个；" + failures.slice(0, 2).join(" / "));
      } else {
        toast("一键平仓已提交 " + successCount + " 个持仓");
      }
    }

    async function closePosition(button) {
      if (state.positionClosingAll) return;
      const exchange = normalizeExchange(button.dataset.exchange || "okx");
      const mode = button.dataset.positionClose;
      const instID = button.dataset.instId || "";
      const posSide = button.dataset.posSide || "";
      const pos = button.dataset.pos || "";
      const apiID = button.dataset.apiId || "";
      const ratio = Number(button.dataset.positionRatio || "0");
      const key = [exchange, apiID, instID.toUpperCase(), (posSide || "net").toLowerCase()].join("|");
      if (!instID || !mode || state.positionClosing[key]) return;
      state.positionClosing[key] = true;
      renderPositions();
      try {
        const body = addRequestedPositionEnvironment({
          exchange,
          api_id: apiID,
          inst_id: instID,
          pos_side: posSide,
          mode
        });
        if (Number.isFinite(ratio) && ratio > 0 && ratio < 1) body.ratio = ratio;
        const result = await submitPositionClose(body);
        const limitCloseText = "限价平仓已启动 ";
        const ratioText = body.ratio ? " " + Math.round(body.ratio * 100) + "%" : "";
        if (result && result.status === "market_fallback") {
          toast("Binance 限价平仓被拒，已提交市价 reduceOnly 兜底" + ratioText);
        } else if (result && result.status === "unknown") {
          const clientID = result.cl_ord_id ? " " + asText(result.cl_ord_id) : "";
          toast("Binance 平仓状态同步中" + clientID + "，请刷新确认后再重试");
        } else {
          const marketCloseText = result && result.px
            ? "市价平仓受价格保护，已转限价平仓 " + asText(result.px)
            : "市价平仓已提交";
          toast(mode === "market" ? marketCloseText + ratioText : limitCloseText + asText(result.px) + ratioText);
        }
        rememberLimitClosePendingOrder(result, Object.assign({}, body, { pos: pos }));
        await loadPositionView(true);
        window.setTimeout(() => loadPositionView(true).catch((err) => toast(err.message)), mode === "market" ? 1600 : 5200);
      } finally {
        delete state.positionClosing[key];
        renderPositions();
      }
    }

    function pendingOrderActionKeyFromBody(body) {
      const group = body && body.order_group === "algo" ? "algo" : "normal";
      const orderID = group === "algo"
        ? (body.algo_id || ("algo-cl:" + (body.algo_cl_ord_id || "")))
        : (body.ord_id || ("cl:" + (body.cl_ord_id || "")));
      return [normalizeExchange(body && body.exchange), body && body.api_id || "", String(body && body.inst_id || "").toUpperCase(), group, orderID].join("|");
    }

    function pendingOrderBodyHasID(body) {
      if (!body || !body.inst_id) return false;
      if (body.order_group === "algo") return !!(body.algo_id || body.algo_cl_ord_id);
      return !!(body.ord_id || body.cl_ord_id);
    }

    async function chasePendingOrder(button) {
      const exchange = normalizeExchange(button.dataset.exchange || "okx");
      const mode = button.dataset.pendingChase;
      const priceError = button.dataset.priceError || "";
      if (mode === "start" && priceError) {
        toast(priceError);
        return;
      }
      const apiID = button.dataset.apiId || "";
      const orderGroup = button.dataset.orderGroup === "algo" ? "algo" : "normal";
      const body = addRequestedPositionEnvironment({
        exchange: exchange,
        api_id: apiID,
        order_group: orderGroup,
        inst_id: button.dataset.instId || "",
        ord_id: button.dataset.ordId || "",
        cl_ord_id: button.dataset.clOrdId || "",
        algo_id: button.dataset.algoId || "",
        algo_cl_ord_id: button.dataset.algoClOrdId || ""
      });
      const key = pendingOrderActionKeyFromBody(body);
      if (!pendingOrderBodyHasID(body) || state.pendingOrderActions[key]) return;
      state.pendingOrderActions[key] = true;
      renderPendingOrders();
      try {
        const path = mode === "stop" ? "/tvbot/pending-orders/chase/stop" : "/tvbot/pending-orders/chase";
        const result = await api(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
        const detail = result && result.px ? " " + asText(result.px) : "";
        if (orderGroup === "algo") {
          toast(mode === "stop" ? "算法订单追单已停止" : ("算法订单追单已启动" + detail));
        } else {
          toast(mode === "stop" ? "追单已停止" : ("追单已启动，60秒未成交将转市价 " + asText(result.px)));
        }
        await loadPendingOrders();
      } finally {
        delete state.pendingOrderActions[key];
        renderPendingOrders();
      }
    }

    async function cancelPendingOrder(button) {
      const exchange = normalizeExchange(button.dataset.exchange || "okx");
      const orderGroup = button.dataset.orderGroup === "algo" ? "algo" : "normal";
      const body = addRequestedPositionEnvironment({
        exchange: exchange,
        order_group: orderGroup,
        api_id: button.dataset.apiId || "",
        inst_id: button.dataset.instId || "",
        ord_id: button.dataset.ordId || "",
        cl_ord_id: button.dataset.clOrdId || "",
        algo_id: button.dataset.algoId || "",
        algo_cl_ord_id: button.dataset.algoClOrdId || ""
      });
      const key = pendingOrderActionKeyFromBody(body);
      if (!pendingOrderBodyHasID(body) || state.pendingOrderActions[key]) return;
      state.pendingOrderActions[key] = true;
      renderPendingOrders();
      try {
        const result = await api("/tvbot/pending-orders/cancel", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
        const groupLabel = orderGroup === "algo" ? "算法订单" : "挂单";
        toast(result.status === "finished" ? groupLabel + "已不存在" : exchangeLabel(exchange) + " " + groupLabel + "已取消");
        await loadPendingOrders();
      } finally {
        delete state.pendingOrderActions[key];
        renderPendingOrders();
      }
    }

    async function checkOKX() {
      $("okx-output").textContent = "checking...";
      try {
        const exchange = activeExchange();
        const status = apiKeyStatus(exchange);
        const body = status && status.active_id ? { exchange: exchange, api_id: status.active_id } : { exchange: exchange };
        const result = await api("/tvbot/check-exchange", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
        $("okx-output").textContent = JSON.stringify(result, null, 2);
      } catch (err) {
        $("okx-output").textContent = err.message;
      }
    }

    async function setBalanceWindow(minutes) {
      const parsed = Math.max(0, Number(minutes || 0));
      if (!Number.isFinite(parsed)) return;
      state.balanceWindowMinutes = parsed;
      updateBalanceWindowButtons();
      await loadAnalysis(false);
      toast("周期已切换为 " + balanceWindowLabel(parsed));
    }

    async function setDashboardBalanceWindow(minutes) {
      const parsed = Math.max(0, Number(minutes || 0));
      if (!Number.isFinite(parsed)) return;
      state.dashboardBalanceWindowMinutes = parsed;
      updateDashboardBalanceWindowButtons();
      await Promise.all([loadBalanceOverview(false, parsed), loadDashboardOrderAnalysis(false)]);
      toast("资金回看已切换为 " + balanceWindowLabel(parsed));
    }

    async function resetBalanceBaseline(button) {
      const original = button ? button.textContent : "";
      if (button) {
        button.disabled = true;
        button.textContent = "重置中";
      }
      try {
        state.balanceWindowMinutes = 0;
        updateBalanceWindowButtons();
        await loadAnalysis(false);
        toast("基准已重置为当前余额");
      } finally {
        if (button) {
          button.disabled = false;
          button.textContent = original || "重置基准";
        }
      }
    }

    async function syncBalanceHistory(button) {
      const original = button ? button.textContent : "";
      if (button) {
        button.disabled = true;
        button.textContent = "同步中";
      }
      try {
        await loadAnalysis(false);
        toast("余额历史已同步");
      } finally {
        if (button) {
          button.disabled = false;
          button.textContent = original || "同步历史";
        }
      }
    }

    async function startUpgrade() {
      $("upgrade-output").textContent = "[" + shanghaiTime(new Date().toISOString()) + "] starting upgrade...";
      state.upgrade = await api("/upgrade", { method: "POST" });
      renderUpgrade();
      updateMetrics();
      toast("升级已开始");
      pollUpgrade();
    }

    async function pollUpgrade() {
      for (let i = 0; i < 80; i++) {
        await new Promise((resolve) => setTimeout(resolve, 2000));
        try {
          await loadUpgrade();
          if (state.upgrade && state.upgrade.status && state.upgrade.status !== "running") break;
        } catch (_) {}
      }
    }

    document.querySelectorAll("[data-global-exchange]").forEach((button) => {
      button.addEventListener("click", () => {
        setSelectedExchange(button.dataset.globalExchange);
      });
    });

    $("refresh-all").addEventListener("click", () => loadAll().then(() => toast("已刷新")).catch((err) => toast(err.message)));
    $("check-okx").addEventListener("click", () => checkOKX());
    $("save-config").addEventListener("click", () => saveConfig().catch((err) => toast(err.message)));
    $("refresh-symbols").addEventListener("click", () => syncSymbols(true).then(() => toast("币对已同步")).catch((err) => toast(err.message)));
    $("symbol-search").addEventListener("input", () => renderSymbols());
    $("clear-symbol-search").addEventListener("click", () => clearSymbolSearch());
    $("symbol-exchange").addEventListener("change", () => renderSymbols());
    $("symbol-env").addEventListener("change", () => renderSymbols());
    $("symbol-turnover-scope").addEventListener("change", () => saveMarketTurnoverScope().catch((err) => toast(err.message)));
    $("symbol-head").addEventListener("click", (event) => {
      if (tableColumnDropSuppressClick) return;
      const th = event.target.closest("th[data-symbol-sort]");
      if (!th) return;
      setSymbolSort(th.dataset.symbolSort);
    });
    $("save-order-settings").addEventListener("click", () => saveOrderSettings().catch((err) => toast(err.message)));
    document.querySelectorAll('input[name="gamma-negative-policy"]').forEach((input) => {
      input.addEventListener("change", () => renderOrderSettingsPreview());
    });
    ["order-amount", "order-amount-mode", "order-amount-pct", "order-max-open-coinpairs", "order-leverage", "order-type", "order-turnover-scope", "order-risk-type", "order-tp", "order-sl", "order-trailing", "order-long-multiplier", "order-short-multiplier", "order-layered-market-pct", "order-layered-signal-pct", "order-layered-layer-0-amount", "order-layered-layer-0-offset", "order-layered-layer-1-amount", "order-layered-layer-1-offset", "order-layered-layer-2-amount", "order-layered-layer-2-offset", "order-layered-layer-3-amount", "order-layered-layer-3-offset", "order-pyramid-threshold", "gamma-flip-near-pct", "gamma-flip-confirm-samples"].forEach((id) => {
      $(id).addEventListener("input", () => renderOrderSettingsPreview());
      $(id).addEventListener("change", () => renderOrderSettingsPreview());
    });
    $("gamma-flip-guard-enabled").addEventListener("change", () => renderOrderSettingsPreview());
    $("order-amount-mode").addEventListener("change", () => { updateOrderAmountFields(); renderOrderSettingsPreview(); });
    $("order-type").addEventListener("change", () => { updateLayeredOrderFields(); renderOrderSettingsPreview(); });
    $("order-risk-type").addEventListener("change", () => { updateOrderRiskFields(); renderOrderSettingsPreview(); });
    $("order-pyramid-enabled").addEventListener("change", () => { updatePyramidOrderFields(); renderOrderSettingsPreview(); });
    $("order-pyramid-max-additional").addEventListener("change", () => { updatePyramidOrderFields(); renderOrderSettingsPreview(); });
    $("order-pyramid-levels").addEventListener("input", () => renderOrderSettingsPreview());
    $("save-position-monitor").addEventListener("click", () => savePositionMonitor().catch((err) => toast(err.message)));
    $("save-menu-settings").addEventListener("click", () => saveMenuSettings().catch((err) => toast(err.message)));
    $("menu-settings-rows").addEventListener("input", (event) => {
      const input = event.target.closest("input[data-menu-label]");
      if (!input) return;
      const items = currentMenuItems();
      const item = items.find((entry) => entry.tab === input.dataset.menuLabel);
      if (!item) return;
      item.label = input.value;
      setCurrentMenuItems(items);
      applyMenuSettings();
    });
    $("menu-settings-rows").addEventListener("change", (event) => {
      const homeInput = event.target.closest("input[data-menu-home]");
      if (homeInput) {
        if (!state.config) state.config = {};
        if (!state.config.ui) state.config.ui = {};
        if (menuDefinition(homeInput.dataset.menuHome)) state.config.ui.default_tab = homeInput.dataset.menuHome;
        renderMenuSettings();
        return;
      }
      const input = event.target.closest("input[data-menu-hidden]");
      if (!input) return;
      const items = currentMenuItems();
      const item = items.find((entry) => entry.tab === input.dataset.menuHidden);
      if (!item) return;
      item.hidden = input.checked;
      setCurrentMenuItems(items);
      renderMenuSettings();
      applyMenuSettings();
    });
    $("menu-settings-rows").addEventListener("click", (event) => {
      const button = event.target.closest("button[data-menu-move]");
      if (!button) return;
      moveMenuItem(Number(button.dataset.menuIndex), Number(button.dataset.menuMove));
    });
    $("save-api-keys").addEventListener("click", () => saveAPIKeys().catch((err) => toast(err.message)));
    $("save-api-key-page").addEventListener("click", saveAPIKeyPageState);
    $("test-api-keys").addEventListener("click", () => testAPIKeys().catch((err) => {
      $("okx-output").textContent = err.message;
      toast(err.message);
    }));
    ["key-name", "key-api", "key-secret", "key-passphrase", "key-active"].forEach((id) => {
      const node = $(id);
      if (!node) return;
      node.addEventListener("input", () => {
        clearAPIKeyTestState(state.apiKeyExchange);
        renderAPIKeyStatus(state.selectedAPIID);
      });
      node.addEventListener("change", () => {
        clearAPIKeyTestState(state.apiKeyExchange);
        renderAPIKeyStatus(state.selectedAPIID);
        if (id === "key-active" && !node.checked) {
          autoSaveAPIKeyDeactivation().catch((err) => toast(err.message));
        }
      });
    });
    document.querySelectorAll("[data-api-key-exchange]").forEach((button) => {
      button.addEventListener("click", () => {
        state.apiKeyExchange = normalizeExchange(button.dataset.apiKeyExchange);
        state.apiKeysByExchange = state.apiKeysByEnvironment[state.apiKeyEnv];
        state.apiKeys = apiKeyStatus(state.apiKeyExchange);
        renderGlobalExchangeSwitch();
        clearAPIKeyTestState(state.apiKeyExchange);
        renderAPIKeys();
        renderTemplateAPIs();
        renderPositionAPIs();
        updateMetrics();
        loadAPIKeys(state.apiKeyExchange, state.apiKeyEnv).catch((err) => toast(err.message));
      });
    });
    const apiKeyEnvironment = $("api-key-environment");
    if (apiKeyEnvironment) {
      apiKeyEnvironment.addEventListener("change", (event) => {
        state.apiKeyEnv = event.target.value === "live" ? "live" : "demo";
        state.apiKeysByExchange = state.apiKeysByEnvironment[state.apiKeyEnv];
        state.apiKeys = apiKeyStatus(state.apiKeyExchange);
        renderGlobalExchangeSwitch();
        clearAPIKeyTestState(state.apiKeyExchange);
        renderAPIKeys();
        renderTemplateAPIs();
        renderPositionAPIs();
        updateMetrics();
        loadAPIKeys(state.apiKeyExchange, state.apiKeyEnv).catch((err) => toast(err.message));
      });
    }
    document.querySelectorAll("[data-balance-minutes]").forEach((button) => {
      button.addEventListener("click", () => setBalanceWindow(button.dataset.balanceMinutes).catch((err) => toast(err.message)));
    });
    document.querySelectorAll("[data-dashboard-balance-minutes]").forEach((button) => {
      button.addEventListener("click", () => setDashboardBalanceWindow(button.dataset.dashboardBalanceMinutes).catch((err) => toast(err.message)));
    });
    $("reset-balance-baseline").addEventListener("click", () => resetBalanceBaseline($("reset-balance-baseline")).catch((err) => toast(err.message)));
    $("sync-balance-history").addEventListener("click", () => syncBalanceHistory($("sync-balance-history")).catch((err) => toast(err.message)));
    $("analysis-trade-aggregate-toggle").addEventListener("click", () => {
      state.analysisTradeAggregate = !state.analysisTradeAggregate;
      state.analysisTradePage = 1;
      renderAnalysisTradeHistory("");
    });
    $("analysis-trade-prev").addEventListener("click", () => changeAnalysisTradePage(-1));
    $("analysis-trade-next").addEventListener("click", () => changeAnalysisTradePage(1));
    $("exchange-order-sync").addEventListener("click", () => triggerExchangeOrderSync($("exchange-order-sync"), false).catch((err) => {
      state.exchangeOrdersError = err.message;
      renderExchangeOrders();
      toast(err.message);
    }));
    $("exchange-order-prev").addEventListener("click", () => changeExchangeOrderPage(-1));
    $("exchange-order-next").addEventListener("click", () => changeExchangeOrderPage(1));
    $("exchange-order-status-filter").addEventListener("change", () => {
      state.exchangeOrderStatus = $("exchange-order-status-filter").value;
      loadExchangeOrders(true).catch((err) => { state.exchangeOrdersError = err.message; renderExchangeOrders(); });
    });
    $("exchange-order-search").addEventListener("input", () => {
      state.exchangeOrderSearch = $("exchange-order-search").value.trim();
    });
    $("exchange-order-search").addEventListener("keydown", (event) => {
      if (event.key !== "Enter") return;
      event.preventDefault();
      state.exchangeOrderSearch = $("exchange-order-search").value.trim();
      loadExchangeOrders(true).catch((err) => { state.exchangeOrdersError = err.message; renderExchangeOrders(); });
    });
    const positionEnvironmentSelect = $("position-environment");
    if (positionEnvironmentSelect) {
      positionEnvironmentSelect.addEventListener("change", (event) => {
        setPositionEnvironment(event.target.value).catch((err) => toast(err.message));
      });
    }
    ["binance", "gate"].forEach((exchange) => {
      const select = $("analysis-" + exchange + "-account");
      if (!select) return;
      select.addEventListener("change", () => {
        const env = positionEnvironment();
        if (!state.analysisBalanceAPIIDs[env]) state.analysisBalanceAPIIDs[env] = { okx: "", binance: "", gate: "" };
        state.analysisBalanceAPIIDs[env][exchange] = select.value;
        loadAnalysis(false).catch((err) => toast(err.message));
      });
    });
    $("refresh-positions").addEventListener("click", () => refreshPositionView().catch((err) => toast(err.message)));
    document.querySelectorAll("[data-pending-order-group]").forEach((button) => {
      button.addEventListener("click", () => {
        state.pendingOrderGroup = button.dataset.pendingOrderGroup === "algo" ? "algo" : "normal";
        renderPendingOrders();
      });
    });
    $("tpl-target-exchange").addEventListener("change", () => {
      renderTemplateAPIs();
      renderTemplateCoinpairs();
      renderTemplateTitle(new Date());
    });
    $("tpl-trade-env").addEventListener("change", () => {
      renderTemplateAPIs();
      renderTemplateCoinpairs();
      renderTemplateTitle(new Date());
    });
    $("tpl-coinpair").addEventListener("input", () => renderTemplateTitle(new Date()));
    $("make-template").addEventListener("click", () => makeTemplate().catch((err) => toast(err.message)));
    $("symbol-rows").addEventListener("click", (event) => {
      const button = event.target.closest("button[data-symbol-template]");
      if (!button) return;
      openTemplateFromSymbolButton(button);
    });
    $("copy-webhook-url").addEventListener("click", async () => {
      renderTemplateWebhookURL();
      await navigator.clipboard.writeText($("template-webhook-url").value);
      toast("Webhook URL 已复制");
    });
    $("copy-template-title").addEventListener("click", async () => {
      await navigator.clipboard.writeText(renderTemplateTitle());
      toast("报警标题已复制");
    });
    $("copy-template").addEventListener("click", async () => {
      await navigator.clipboard.writeText($("template-output").value);
      toast("已复制");
    });
    $("close-raw-json").addEventListener("click", () => closeRawJSONDialog());
    $("close-position-symbol-dialog").addEventListener("click", () => closePositionSymbolDetails());
    $("copy-raw-json").addEventListener("click", async () => {
      await navigator.clipboard.writeText($("raw-json-output").textContent || "");
      toast("原始 JSON 已复制");
    });
    $("order-rows").addEventListener("click", (event) => {
      const jsonButton = event.target.closest("button[data-order-json-index]");
      if (jsonButton) {
        const order = state.orders[Number(jsonButton.dataset.orderJsonIndex)];
        showOrderRawJSON(order);
        return;
      }
      const button = event.target.closest("button[data-retry-id]");
      if (!button) return;
      retryOrder(button.dataset.retryId).catch((err) => toast(err.message));
    });
    $("order-prev").addEventListener("click", () => changeOrdersPage(-1));
    $("order-next").addEventListener("click", () => changeOrdersPage(1));
    $("order-status-filter").addEventListener("change", () => applyOrderStatusFilter().catch((err) => toast(err.message)));
    $("order-signal-filter").addEventListener("change", () => applyOrderSignalFilter().catch((err) => toast(err.message)));
    $("order-source-filter").addEventListener("change", () => applyOrderSourceFilter().catch((err) => toast(err.message)));
    $("order-coinpair-filter").addEventListener("change", () => applyOrderCoinpairFilter().catch((err) => toast(err.message)));
    $("order-search").addEventListener("input", () => syncOrderSearchControls());
    $("order-search").addEventListener("keydown", (event) => {
      if (event.key !== "Enter") return;
      event.preventDefault();
      applyOrderSearch().catch((err) => toast(err.message));
    });
    $("search-orders").addEventListener("click", () => applyOrderSearch().catch((err) => toast(err.message)));
    $("clear-order-search").addEventListener("click", () => clearOrderSearch().catch((err) => toast(err.message)));
    $("ignored-coinpair").addEventListener("input", () => syncIgnoredCoinpairControls());
    $("ignored-coinpair").addEventListener("keydown", (event) => {
      if (event.key !== "Enter") return;
      event.preventDefault();
      addIgnoredCoinpair().catch((err) => toast(err.message));
    });
    $("add-ignored-coinpair").addEventListener("click", () => addIgnoredCoinpair().catch((err) => toast(err.message)));
    $("loss-cooldown-enabled").addEventListener("change", () => syncLossCooldownControls());
    $("loss-cooldown-global-enabled").addEventListener("change", () => syncLossCooldownControls());
    $("loss-cooldown-coinpair-hours").addEventListener("input", () => syncLossCooldownControls());
    $("loss-cooldown-global-hours").addEventListener("input", () => syncLossCooldownControls());
    $("save-loss-cooldown").addEventListener("click", () => saveLossCooldownSettings().catch((err) => toast(err.message)));
    $("ignored-coinpair-list").addEventListener("click", (event) => {
      const button = event.target.closest("button[data-ignored-coinpair-index]");
      if (!button) return;
      removeIgnoredCoinpair(Number(button.dataset.ignoredCoinpairIndex)).catch((err) => toast(err.message));
    });
    $("coinpair-whitelist-keyword").addEventListener("input", () => syncCoinpairWhitelistControls());
    $("coinpair-whitelist-keyword").addEventListener("keydown", (event) => {
      if (event.key !== "Enter") return;
      event.preventDefault();
      addCoinpairWhitelist().catch((err) => toast(err.message));
    });
    $("add-coinpair-whitelist").addEventListener("click", () => addCoinpairWhitelist().catch((err) => toast(err.message)));
    $("coinpair-whitelist-list").addEventListener("click", (event) => {
      const button = event.target.closest("button[data-coinpair-whitelist-index]");
      if (!button) return;
      removeCoinpairWhitelist(Number(button.dataset.coinpairWhitelistIndex)).catch((err) => toast(err.message));
    });
    $("coinpair-cooldown-list").addEventListener("click", (event) => {
      const button = event.target.closest("button[data-cooldown-keyword]");
      if (!button) return;
      removeCoinpairCooldown(button).catch((err) => toast(err.message));
    });
    $("refresh-trade-monitor").addEventListener("click", () => loadTradeMonitor().then(() => toast("成交监听已刷新")).catch((err) => toast(err.message)));
    $("close-all-positions").addEventListener("click", () => closeAllPositions().catch((err) => toast(err.message)));
    $("position-rows").addEventListener("change", (event) => {
      const input = event.target.closest("input[data-position-open-mode]");
      if (!input) return;
      savePositionOpenMode(input).catch((err) => toast("增仓方式保存失败：" + err.message));
    });
    $("position-rows").addEventListener("click", (event) => {
      const openButton = event.target.closest("button[data-position-open]");
      if (openButton) {
        openPosition(openButton).catch((err) => toast(err.message));
        return;
      }
      const button = event.target.closest("button[data-position-close]");
      if (!button) return;
      closePosition(button).catch((err) => toast(err.message));
    });
    $("pending-order-rows").addEventListener("click", (event) => {
      const button = event.target.closest("button[data-pending-chase]");
      if (button) {
        chasePendingOrder(button).catch((err) => toast(err.message));
        return;
      }
      const cancelButton = event.target.closest("button[data-pending-cancel]");
      if (!cancelButton) return;
      cancelPendingOrder(cancelButton).catch((err) => toast(err.message));
    });
    $("refresh-orders").addEventListener("click", () => Promise.all([loadOrders(), loadOrderCoinpairOptions(), loadCoinpairBlocks()]).then(() => toast("订单已刷新")).catch((err) => toast(err.message)));
    $("refresh-upgrade").addEventListener("click", () => loadUpgrade().then(() => toast("升级状态已刷新")).catch((err) => toast(err.message)));
    $("start-upgrade").addEventListener("click", () => startUpgrade().catch((err) => toast(err.message)));
    document.addEventListener("visibilitychange", () => {
      if (!document.hidden && dashboardTabActive()) {
        refreshDashboardBalanceOverviewAuto();
      }
      if (!document.hidden && analysisTabActive()) {
        refreshAnalysisBalanceOverviewAuto();
      }
    });

    state.selectedExchange = initialExchangeSelection();
    renderGlobalExchangeSwitch();
    renderTemplateWebhookURL();
    renderTemplateTitle(new Date());
    updateBalanceWindowButtons();
    updateDashboardBalanceWindowButtons();
    initTableColumnDrag();
    initAnalysisTradeColumnDrag();
    renderPositions();
    renderPendingOrders();
    activateTab(initialTab());
    loadAll().then(() => applyTemplateQueryParams()).catch((err) => toast(err.message));
  </script>
</body>
</html>`
