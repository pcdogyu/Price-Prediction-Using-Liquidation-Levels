package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRenderTVBotHTMLUsesOneUnifiedHeader(t *testing.T) {
	req := httptest.NewRequest("GET", "/tvbot", nil)
	req.Header.Set("X-Forwarded-Prefix", "/liquidation")
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, req)

	if strings.Contains(page, "{{UNIFIED_NAV}}") || strings.Contains(page, "{{TVBOT_TOP_MENU}}") || strings.Contains(page, "{{LIQUIDATION_LINKS}}") || strings.Contains(page, "merged-liquidation-nav") {
		t.Fatalf("tvbot page contains an unrendered or legacy second navigation")
	}
	nav := strings.Index(page, `<nav class="app-nav" aria-label="主菜单" data-unified-menu="true">`)
	links := strings.Index(page, `<div class="app-links">`)
	systemMenu := strings.Index(page, `<div class="nav-system-menu"`)
	if nav < 0 || links < 0 || links < nav || systemMenu < 0 || systemMenu < links {
		t.Fatalf("unified navigation is missing or out of order: nav=%d links=%d", nav, links)
	}
	if strings.Contains(page, "tvbot-sections") || strings.Contains(page, "liquidation-links") {
		t.Fatal("tvbot page contains stale navigation layout selectors")
	}
	main := strings.Index(page, "<main>")
	pageToolbar := strings.Index(page, `class="tvbot-page-toolbar"`)
	exchangeSwitch := strings.Index(page, `role="group" aria-label="全局交易所"`)
	if main < 0 || pageToolbar < main || exchangeSwitch < pageToolbar {
		t.Fatalf("exchange switch should be inside the page content: main=%d toolbar=%d switch=%d", main, pageToolbar, exchangeSwitch)
	}
	for _, want := range []string{
		`<nav class="app-nav" aria-label="主菜单" data-unified-menu="true">`,
		`<div class="app-links">`,
		`data-system-menu="true"`,
		`class="nav-system-trigger header-action"`,
		`交易所信息`,
		`href="/liquidation/alerts"`,
		`href="/liquidation/admin">用户管理`,
		`href="/liquidation/admin"`,
		`id="nav-theme"`,
		`data-theme-toggle="true"`,
		`id="nav-logs" data-log-popup="true" type="button">程序日志</button>`,
		`method="post" action="/liquidation/auth/logout"><button type="submit">退出</button></form>`,
		`data-global-exchange="binance" aria-selected="true"`,
		`data-global-exchange="binance"`,
		`id="position-environment" aria-label="持仓交易环境"`,
		`<option value="demo">模拟盘</option>`,
		`<option value="live">实盘</option>`,
		`id="positions-balance"`,
		`id="positions-available"`,
		`id="close-all-positions"`,
		`const closeBusy = closing || state.positionClosingAll;`,
		`closeAllButton.classList.toggle("is-saving", closeAllBusy);`,
		`closeAllButton.setAttribute("aria-busy", "true")`,
		`position-percent-close-btn' + closeBusyClass`,
		`button.setAttribute("aria-busy", "true")`,
		`button.removeAttribute("aria-busy")`,
		`async function closeAllPositions()`,
		`await submitPositionClose(body);`,
		`const error = new Error(localizeErrorMessage(msg));`,
		`平仓数量低于最小步长，请提高平仓比例或选择全部平仓`,
		`平仓数量 " + minimum[1] + " 低于最小数量 " + minimum[2]`,
		`id="position-monitor-enabled"`,
		`id="position-monitor-tp" type="number" min="0.01" step="0.01">`,
		`id="position-monitor-sl" type="number" min="0.01" step="0.01">`,
		`enabled: $("position-monitor-enabled").checked`,
		`take_profit_pct: Number($("position-monitor-tp").value)`,
		`stop_loss_pct: Number($("position-monitor-sl").value)`,
		`id="position-monitor-sl-minutes"`,
		`stop_loss_min_holding_minutes: Number($("position-monitor-sl-minutes").value)`,
		`id="position-monitor-low-margin-enabled"`,
		`low_margin_threshold_usdt: Number($("position-monitor-low-margin-threshold").value)`,
		`id="position-monitor-active-exchanges"`,
		`自动扫描止盈/止损只处理持仓超过15分钟的币对`,
		`原生保护单禁用`,
		`formatAveragePriceAmount(row, row.avgPx)`,
		`function rawDecimalPrecision(value)`,
		`const markPrecision = normalizedPrecision(row && row.price_precision)`,
		`const rawMarkPrecision = rawDecimalPrecision(row && row.markPx)`,
		`if (markPrecision !== null) return formatFixedPrecision(value, markPrecision, formatNumber)`,
		`window.confirm("确认一键平掉当前 "`,
		`return !!$(tabID) && (!button || !button.hidden);`,
		`if ((!button || button.hidden || !section) && routeTab !== target)`,
		`new URL(routes[tab] || "tvbot", new URL(appBase, window.location.origin))`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("unified header missing %q", want)
		}
	}
	for _, removed := range []string{
		`position-monitor-okx-enabled`,
		`position-monitor-binance-enabled`,
		`position-monitor-gate-enabled`,
		`okx_enabled:`,
		`binance_enabled:`,
		`gate_enabled:`,
	} {
		if strings.Contains(page, removed) {
			t.Fatalf("legacy position monitor exchange control should be absent: %q", removed)
		}
	}
	if strings.Contains(page, "shared-logs") || strings.Contains(page, "shared-log-content") {
		t.Fatal("tvbot page should not contain the legacy log dialog")
	}
	if strings.Contains(page, `href="/liquidation/tvbot/view/dashboard"`) {
		t.Fatal("funding dashboard should not be exposed in the top navigation")
	}
	if strings.Contains(page, `/liquidation/tvbot/view/`) {
		t.Fatal("retired TVBot view routes should not be exposed in the top navigation")
	}
	saveButton := strings.Index(page, `id="save-api-keys"`)
	testButton := strings.Index(page, `id="test-api-keys"`)
	environmentSelect := strings.Index(page, `id="api-key-environment"`)
	accountName := strings.Index(page, `<label>账户名称<input id="key-name"`)
	if saveButton < 0 || testButton < 0 || strings.Contains(page, `id="add-api-key"`) || strings.Contains(page, `id="key-selected"`) || strings.Contains(page, `id="api-key-accounts"`) || strings.Contains(page, `data-delete-api-id=`) || strings.Contains(page, `data-rename-active-api-id=`) || strings.Contains(page, `id="api-key-environment-tabs"`) || strings.Contains(page, `data-api-key-env=`) || environmentSelect < 0 || accountName < 0 || !(environmentSelect < accountName) || !(testButton < saveButton) || !strings.Contains(page, `id="save-api-keys" disabled`) {
		t.Fatalf("API key page should expose one account form with environment select before account name: env=%d name=%d save=%d test=%d", environmentSelect, accountName, saveButton, testButton)
	}
	for _, want := range []string{
		`data-api-key-exchange="gate">Gate.io</button>`,
		`function fillAPIForm(id, preserveCredentials)`,
		`renderAPIKeys(true);`,
		`function apiKeySaveBody(exchange, env, active)`,
		`async function autoSaveAPIKeyDeactivation()`,
		`active: active`,
		`已取消交易 API，状态已自动保存`,
		`const apiKey = preserveCredentials ? $("key-api").value : "";`,
		`const secretKey = preserveCredentials ? $("key-secret").value : "";`,
		`apiKeyTestEnv`,
		`apiKeyTestStale`,
		`apiKeyTestError`,
		`rows.push(["连接测试", "已通过"]);`,
		`apiKeyTestFingerprint`,
		`apiKeyTestHasNormalBalance`,
		`apiKeyTestMatchesCurrentForm`,
		`updateAPIKeySaveState`,
		`zeroTime(status.updated_at) ? "-" : status.updated_at`,
		`function allExchangesUnconfiguredForCurrentEnvironment()`,
		`const allowUnconfigured = allExchangesUnconfiguredForCurrentEnvironment();`,
		`const disabled = state.exchangeAvailabilityReady && !configured && !allowUnconfigured;`,
		`function exchangeSelectionAllowed(exchange)`,
		`if (!exchangeSelectionAllowed(selected))`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("API key form is missing single-account test gate marker %q", want)
		}
	}
	saveStart := strings.Index(page, "async function saveAPIKeys()")
	testStart := strings.Index(page, "async function testAPIKeys()")
	if saveStart < 0 || testStart <= saveStart {
		t.Fatalf("API key save/test functions are missing or out of order: save=%d test=%d", saveStart, testStart)
	}
	saveFunction := page[saveStart:testStart]
	for _, want := range []string{
		`if (!apiKeyTestMatchesCurrentForm())`,
		`请先测试 API，并确认返回有效的 USDT 余额`,
	} {
		if !strings.Contains(saveFunction, want) {
			t.Fatalf("API key save flow missing %q", want)
		}
	}
	if !strings.Contains(page, `if (id === "key-active" && !node.checked)`) || !strings.Contains(page, `autoSaveAPIKeyDeactivation().catch`) {
		t.Fatal("unchecking the trading API checkbox should trigger an automatic save")
	}
	if strings.Contains(page, "清算墙雷达") || strings.Contains(page, `class="brand"`) || strings.Contains(page, `class="liquidation-links"`) || strings.Contains(page, `class="app-logo"`) {
		t.Fatal("tvbot header still contains the removed product name or legacy navigation classes")
	}
	for _, removed := range []string{"tvbot#", "location.hash", "history.replaceState", "url.hash ="} {
		if strings.Contains(page, removed) {
			t.Fatalf("tvbot page still contains hash navigation marker %q", removed)
		}
	}
}

func TestPositionMonitorUsesCompactUnifiedGrid(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot?tab=positions", nil))
	for _, want := range []string{
		`grid-template-columns: repeat(6, minmax(150px, 1fr));`,
		`@media (max-width: 1200px)`,
		`grid-template-columns: repeat(4, minmax(150px, 1fr));`,
		`class="position-monitor-grid position-monitor-primary-grid"`,
		`class="position-monitor-grid position-monitor-secondary-grid"`,
		`class="muted position-monitor-daily-note"`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("compact position monitor layout is missing %q", want)
		}
	}
	for _, removed := range []string{
		`class="position-monitor-timeout"`,
		`class="position-monitor-daily"`,
	} {
		if strings.Contains(page, removed) {
			t.Fatalf("position monitor should use one unified grid; found %q", removed)
		}
	}
	primaryStart := strings.Index(page, `<div class="position-monitor-grid position-monitor-primary-grid">`)
	secondaryStart := strings.Index(page, `<div class="position-monitor-grid position-monitor-secondary-grid">`)
	if primaryStart < 0 || secondaryStart < 0 || primaryStart >= secondaryStart {
		t.Fatalf("position monitor rows are missing or out of order: primary=%d secondary=%d", primaryStart, secondaryStart)
	}
	for _, field := range []string{
		`id="position-monitor-enabled"`,
	} {
		if strings.Index(page[primaryStart:secondaryStart], field) < 0 {
			t.Fatalf("position monitor field %q is not inside the unified grid", field)
		}
	}
	for _, field := range []string{
		`id="position-monitor-low-margin-enabled"`,
		`id="position-monitor-daily-enabled"`,
		`id="position-monitor-daily-time"`,
		`class="muted position-monitor-daily-note"`,
	} {
		if strings.Index(page[secondaryStart:], field) < 0 {
			t.Fatalf("position monitor field %q is not inside the second row", field)
		}
	}
	for _, removed := range []string{
		`position-monitor-holding-enabled`,
		`position-monitor-holding-hours`,
		`持仓超时自动平仓`,
		`最长持仓时间`,
		`holding_time_close_enabled`,
		`holding_time_close_hours`,
	} {
		if strings.Contains(page, removed) {
			t.Fatalf("position monitor should not expose holding-time close controls; found %q", removed)
		}
	}
}

func TestRenderTVBotPositionSyncIndicator(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot?tab=positions", nil))
	summary := strings.Index(page, `<span class="exchange-summary" id="position-exchange-summary">`)
	indicator := strings.Index(page, `<span class="position-sync-indicator" id="position-sync-indicator"`)
	if summary < 0 || indicator < 0 || indicator <= summary {
		t.Fatalf("position sync indicator should follow the exchange summary: summary=%d indicator=%d", summary, indicator)
	}
	for _, want := range []string{
		`data-status="syncing"`,
		`role="status"`,
		`aria-label="持仓同步中"`,
		`const positionViewPollIntervalMs = 15 * 1000;`,
		`width: 16px;`,
		`height: 16px;`,
		`flex: 0 0 16px;`,
		`align-self: center;`,
		`.analysis-controls {`,
		`align-items: center;`,
		`.position-sync-indicator[data-status="synced"]`,
		`.position-sync-indicator[data-status="syncing"]`,
		`.position-sync-indicator[data-status="stale"]`,
		`.position-sync-indicator[data-status="failed"]`,
		`@keyframes position-sync-indicator-blink`,
		`const positionSyncStaleAfterMs = 60 * 1000;`,
		`function setPositionSyncStatus(status, message)`,
		`function positionSyncStatusForResult(result)`,
		`const positionSyncFailureThreshold = 3;`,
		`positionSyncFailureCount: 0,`,
		`positionSyncStableStatus: "syncing",`,
		`setPositionSyncStatus("syncing");`,
		`const status = positionSyncStatusForResult(remoteResult);`,
		`setPositionSyncStatus(status.status, status.message);`,
		`state.positionSyncFailureCount = Number(state.positionSyncFailureCount || 0) + 1;`,
		`if (failureCount > positionSyncFailureThreshold)`,
		`state.positionSyncFailureCount = 0;`,
		`state.positionSyncStableStatus = "stale";`,
		`state.positionSyncStableStatus = "synced";`,
		`result.stale || Date.now() - refreshedAt > positionSyncStaleAfterMs`,
		`Date.now() - refreshedAt > positionSyncStaleAfterMs`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("position sync indicator is missing %q", want)
		}
	}
	loadStart := strings.Index(page, "async function loadPositions(forceRefresh, syncMessageOverride)")
	if loadStart < 0 {
		t.Fatalf("position load function start is missing: start=%d", loadStart)
	}
	loadEnd := strings.Index(page[loadStart:], "\n    function positionSnapshot")
	if loadEnd < 0 {
		t.Fatalf("position load function boundary is missing: start=%d end=%d", loadStart, loadEnd)
	}
	loadFunction := page[loadStart : loadStart+loadEnd]
	if strings.Index(loadFunction, `setPositionSyncStatus("syncing", syncMessage);`) >= strings.Index(loadFunction, `const status = positionSyncStatusForResult(remoteResult);`) {
		t.Fatal("position loading should enter syncing state before applying the response state")
	}
}

func TestRenderTVBotExchangeOrderHistoryIsLocalFirstAndReadOnly(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot?tab=historyOrders", nil))
	for _, want := range []string{
		`交易所历史订单`,
		`id="exchange-order-sync"`,
		`type="button" id="exchange-order-sync"`,
		`id="exchange-order-status-filter"`,
		`id="exchange-order-search"`,
		`id="exchange-order-rows"`,
		`id="exchange-order-prev"`,
		`id="exchange-order-next"`,
		`/tvbot/exchange-orders?`,
		`/tvbot/exchange-orders/sync`,
		`formatCachedSymbolQuantity(exchange, instID, value)`,
		`cell(formatCachedSymbolPrice(row.exchange, row.inst_id, row.price))`,
		`cell(formatCachedSymbolQuantity(row.exchange, row.inst_id, row.original_qty))`,
		`setAttribute("aria-busy", "true")`,
		`classList.add("is-saving")`,
		`td.order-id`,
		`min-width: 1720px;`,
		`<col class="exchange-order-created-col">`,
		`<col class="exchange-order-client-id-col">`,
		`exchange-order-client-id-col`,
		`width: 250px;`,
		`grid-template-columns: minmax(140px, .28fr) minmax(240px, 1fr) auto minmax(240px, 1fr);`,
		`grid-template-columns: 1fr;`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("exchange order history is missing %q", want)
		}
	}
	historyStart := strings.Index(page, `<section id="historyOrders"`)
	if historyStart < 0 {
		t.Fatal("history orders section is missing")
	}
	historyEnd := strings.Index(page[historyStart:], `<section id="apiKeys"`)
	if historyEnd < 0 {
		t.Fatal("history orders section boundary is missing")
	}
	historySection := page[historyStart : historyStart+historyEnd]
	for _, unwanted := range []string{`<th>API</th>`, `<th>详情</th>`, `data-exchange-order-json-index`, `colspan="16"`} {
		if strings.Contains(historySection, unwanted) {
			t.Fatalf("history orders should not render %q", unwanted)
		}
	}
	if strings.Contains(page, `data-exchange-order-retry`) || strings.Contains(page, `/exchange-orders/" +`) {
		t.Fatal("exchange order history should not expose remote retry actions")
	}
	analysisStart := strings.Index(page, `<section id="analysis"`)
	if analysisStart < 0 || historyStart < 0 || historyStart <= analysisStart {
		t.Fatalf("history orders should be rendered in a separate page section: analysis=%d history=%d", analysisStart, historyStart)
	}
	if strings.Contains(page[analysisStart:historyStart], `id="exchange-order-rows"`) {
		t.Fatal("analysis page should no longer contain the exchange order history table")
	}
	if strings.Contains(page, `return openRows.concat(closedRows)`) || strings.Contains(page, `含未平仓开仓成交`) {
		t.Fatal("analysis trade history should not expose open position trades")
	}
	if strings.Contains(page, `td.order-id {
      max-width: 0;`) || strings.Contains(page, `td.order-id {
      overflow: hidden;`) {
		t.Fatal("exchange order IDs should not be visually truncated")
	}
	if !strings.Contains(page, `.filter((row) => !zeroTime(row && row.exit_time))`) {
		t.Fatal("analysis trade history should only render closed trades")
	}
	loadStart := strings.Index(page, "async function loadExchangeOrders")
	syncStart := strings.Index(page, "function queueExchangeOrderSync")
	if loadStart < 0 || syncStart < 0 || syncStart < loadStart {
		t.Fatalf("local exchange order load and asynchronous sync flow are missing: load=%d sync=%d", loadStart, syncStart)
	}
	for _, want := range []string{
		`function exchangeOrderSyncIsDue(sync)`,
		`const exchangeOrderSyncIntervalMs = 15 * 60 * 1000`,
		`const exchangeOrderSyncRetryIntervalMs = 5 * 60 * 1000`,
		`status === "failed"`,
		`sync.last_attempted_at || sync.last_success_at`,
		`自动每 15 分钟`,
		`5 分钟后重试`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("history order auto-sync freshness guard is missing %q", want)
		}
	}
}

func TestRenderTVBotHTMLRedirectsUnauthorizedAPICallsToLogin(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot?tab=positions", nil))
	for _, want := range []string{
		`if (res.status === 401)`,
		`meta[name="app-base"]`,
		`loginURL.searchParams.set("next", window.location.pathname + window.location.search)`,
		`window.location.assign(loginURL.href)`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("TVBot API auth expiry redirect is missing %q", want)
		}
	}
}

func TestRenderTVBotOrderStatusActionsAreInsetFromTimeColumn(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot?tab=orders", nil))
	if !strings.Contains(page, ".order-status-actions {\n      padding-left: 12px;\n    }") {
		t.Fatal("order status and JSON buttons should be shifted right to clear the timestamp")
	}
	if !strings.Contains(page, `class="status-cell order-status-actions"`) {
		t.Fatal("order status actions should use the timestamp clearance spacing")
	}
}

func TestRenderTVBotOrderSettingsSaveButtonHasAnimatedStates(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot?tab=orderSettings", nil))
	for _, want := range []string{
		`id="save-order-settings"`,
		`class="grid order-settings-grid"`,
		`id="order-amount-mode"`,
		`id="order-amount-pct"`,
		`id="order-max-open-coinpairs"`,
		`id="order-pyramid-enabled"`,
		`id="order-pyramid-max-additional"`,
		`id="order-pyramid-threshold"`,
		`function readPyramidOrderConfig()`,
		`order_amount_mode: $("order-amount-mode").value`,
		`order_amount_pct: Number($("order-amount-pct").value)`,
		`max_open_coinpairs: Number($("order-max-open-coinpairs").value)`,
		`pyramid_order: readPyramidOrderConfig()`,
		`grid-template-columns: repeat(4, minmax(0, 1fr));`,
		`#save-order-settings.is-saving`,
		`#save-order-settings.is-saved`,
		`#save-order-settings.is-error`,
		`order-settings-save-spin`,
		`order-settings-save-pulse`,
		`prefers-reduced-motion: reduce`,
		`aria-busy`,
		`保存中…`,
		`保存完成 ✓`,
		`保存失败，重试`,
		`.toast {`,
		`top: 50%;`,
		`left: 50%;`,
		`transform: translate(-50%, -50%);`,
		`font-size: 16px;`,
		`function updateOrderRiskFields()`,
		`function configuredAPIExchangeSummary()`,
		`if (loaded.length < exchanges.length) return "读取中…";`,
		`return failed.length ? "API 状态读取失败" : "无已配置交易所";`,
		`$("metric-api-keys").title =`,
		`$("metric-api-keys").textContent = configuredAPIExchangeSummary();`,
		`$("order-tp").disabled = !fixedEnabled`,
		`$("order-sl").disabled = !fixedEnabled`,
		`$("order-trailing").disabled = !trailingEnabled`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("order settings save button is missing state marker %q", want)
		}
	}
	saveStart := strings.Index(page, "async function saveOrderSettings()")
	if saveStart < 0 || !strings.Contains(page[saveStart:], `setOrderSettingsSaveButtonState("saving")`) || !strings.Contains(page[saveStart:], `setOrderSettingsSaveButtonState("saved")`) || !strings.Contains(page[saveStart:], `setOrderSettingsSaveButtonState("error")`) {
		t.Fatal("order settings save flow should expose saving, saved, and error button states")
	}
	if !strings.Contains(page, `$("order-risk-type").addEventListener("change", () => { updateOrderRiskFields(); renderOrderSettingsPreview(); });`) {
		t.Fatal("changing the risk type should refresh disabled risk controls")
	}
}

func TestRenderTVBotTradingModesAndOrderAmountMetricUseChineseLabels(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot?tab=orderSettings", nil))
	for _, want := range []string{
		`<select id="cfg-env"><option value="demo">模拟盘</option><option value="live">实盘</option></select>`,
		`<select id="cfg-margin"><option value="isolated">逐仓</option><option value="cross">全仓</option></select>`,
		`<select id="cfg-position"><option value="net">单向持仓</option><option value="long_short">双向持仓</option></select>`,
		`id="metric-amount-label"`,
		`function tradeEnvironmentLabel(value)`,
		`function marginModeLabel(value)`,
		`function positionModeLabel(value)`,
		`metricAmountLabel.textContent = "权益" + pctLabel;`,
		`const equity = Number(balanceItem && balanceItem.balance && balanceItem.balance.total_eq);`,
		`"估算 " + formatUSDTLabel(equity * pct / 100)`,
		`metricAmountLabel.textContent = "固定下单金额";`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("Chinese trading mode or order amount metric is missing %q", want)
		}
	}
}

func TestRenderTVBotLoginHTMLUsesUnifiedButtonMotion(t *testing.T) {
	page := renderTVBotLoginHTML("", "/tvbot", BuildInfo{CommitHash: "test"})
	for _, want := range []string{
		`transition: transform .18s ease`,
		`button:hover`,
		`button:active`,
		`button:focus-visible`,
		`@media (prefers-reduced-motion: reduce)`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("tvbot login button motion is missing %q", want)
		}
	}
}

func TestRenderTVBotAnalysisAddsTradeTimeColumns(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot", nil))
	entryColumn := strings.Index(page, `{ id: "entry_time", title: "开仓时间"`)
	exitColumn := strings.Index(page, `{ id: "exit_time", title: "平仓时间"`)
	holdingColumn := strings.Index(page, `{ id: "holding_time", title: "单笔持仓时长"`)
	if entryColumn < 0 || exitColumn < 0 || holdingColumn < 0 || entryColumn >= exitColumn || exitColumn >= holdingColumn {
		t.Fatalf("analysis columns should put holding time after exit time: entry=%d exit=%d holding=%d", entryColumn, exitColumn, holdingColumn)
	}
	sideColumn := strings.Index(page, `{ id: "side", title: "方向"`)
	gammaColumn := strings.Index(page, `{ id: "gamma", title: "Gamma"`)
	strategyColumn := strings.Index(page, `{ id: "strategy", title: "策略"`)
	exitSourceColumn := strings.Index(page, `{ id: "exit_source", title: "平仓来源"`)
	entryPriceColumn := strings.Index(page, `{ id: "entry_px", title: "开仓价"`)
	if sideColumn < 0 || gammaColumn < 0 || strategyColumn < 0 || exitSourceColumn < 0 || entryPriceColumn < 0 || sideColumn >= gammaColumn || gammaColumn >= strategyColumn || strategyColumn >= exitSourceColumn || exitSourceColumn >= entryPriceColumn {
		t.Fatalf("analysis Gamma/strategy/exit-source columns should follow direction: side=%d gamma=%d strategy=%d exit source=%d entry price=%d", sideColumn, gammaColumn, strategyColumn, exitSourceColumn, entryPriceColumn)
	}
	for _, want := range []string{
		`function analysisGammaDirectionText(row)`,
		`if (value === "forward") return "正向开仓"`,
		`if (value === "reverse") return "反向开仓"`,
		`function analysisStrategyText(row)`,
		`if (value === "trend") return "趋势策略"`,
		`if (value === "value_area") return "价值区策略"`,
		`function analysisExitSourceText(row)`,
		`else if (source === "monitor") label = "成交监听"`,
		`if (source === "exchange") label = "交易所/外部"`,
		`return violation ? label + " · <15分钟" : label`,
		`sideIndex >= 0 ? sideIndex + 1 : 0`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("analysis Gamma column marker missing %q", want)
		}
	}
	for _, want := range []string{
		`function analysisGateChartSymbol(instID)`,
		`function analysisTradeSymbolHTML(row)`,
		`exchange !== "gate" && exchange !== "binance"`,
		`bubbles?symbol=`,
		`target="_blank"`,
		`rel="noopener"`,
		`encodeURIComponent(symbol)`,
		`气泡图`,
		`tvbot.analysisChart.`,
		`url.searchParams.set("trade_ref", token)`,
		`url.searchParams.set("exchange", normalizedExchange)`,
		`function buildPositionChartURL(symbol, exchange, trades, selectedRow)`,
		`function analysisTimeText(v)`,
		`function analysisTradeHoldingTimeText(row)`,
		`function analysisTradeHoldingSeconds(row, nowMs)`,
		`return open ? "持仓中 · " + text : text;`,
		`const previous = defaultColumnIDs.slice(0, defaultIndex).reverse().find`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("Gate trade chart integration marker missing %q", want)
		}
	}
	analysisSymbol := strings.Index(page, "function analysisTradeSymbolHTML(row)")
	if analysisSymbol < 0 || !strings.Contains(page[analysisSymbol:], `class="analysis-symbol-link" target="_blank" rel="noopener"`) {
		t.Fatal("analysis symbol links must open the corresponding bubble chart in a new tab")
	}
	if strings.Contains(page, `data-analysis-chart-key=`) {
		t.Fatal("analysis symbols should no longer use the standalone position K-line handler")
	}
}

func TestRenderTVBotAnalysisShowsIndividualPositionTrades(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot", nil))
	for _, want := range []string{
		`api("/tvbot/analysis/trades?" + qs.toString())`,
		`id="analysis-trade-aggregate-toggle" hidden`,
		`逐笔持仓盈亏`,
		`{ id: "entry_time", title: "开仓时间"`,
		`{ id: "holding_time", title: "单笔持仓时长"`,
		`{ id: "exit_source", title: "平仓来源"`,
		`analysisTradeCellHTML(col, row)`,
		`return violation ? label + " · <15分钟" : label`,
		`return hours + "小时" + minutes + "分";`,
		`return days + "天" + hours + "小时" + minutes + "分";`,
		`if (section) section.hidden = false;`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("analysis position trade history missing %q", want)
		}
	}
}

func TestRenderTVBotAnalysisAddsPerSymbolPnLTable(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot", nil))
	for _, want := range []string{
		`id="analysis-symbol-stats-section"`,
		`class="symbol-table analysis-symbol-stats-table"`,
		`<th>币对</th><th>仓位数</th><th>方向</th><th>策略</th><th>平均持仓时间</th><th>平均杠杆</th><th>胜 / 负</th><th>胜率</th><th>盈利合计</th><th>亏损合计</th><th>手续费</th><th>净盈亏</th><th>成交额</th>`,
		`id="analysis-symbol-stats-rows"`,
		`function renderAnalysisSymbolStats(errorText)`,
		`Array.isArray(state.analysis.symbols) ? state.analysis.symbols : []`,
		`normalizeExchange(row && row.exchange) === exchange`,
		`row && row.net_pnl`,
		`balanceWindowLabel(analysisPNLWindowMinutes()) + " · 已平仓 · "`,
		`"<td>" + analysisTradeSymbolHTML(row) + "</td>" +`,
		`row && row.avg_holding_seconds`,
		`row && row.avg_leverage`,
		`所选周期内暂无已平仓币对盈亏`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("analysis per-symbol PnL table is missing %q", want)
		}
	}
}

func TestRenderTVBotPeakSnapshotsOnlyShowChartPeriodPeak(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot", nil))
	if !strings.Contains(page, `'<details open><summary>查看当时持仓明细 (' + count + ')</summary>' + detail + '</details>' +`) {
		t.Fatal("chart-period peak position details should be expanded by default")
	}
	if !strings.Contains(page, `id="stopLossAnalysis" aria-label="止盈止损分析"`) || !strings.Contains(page, `id="analysis-period-peak-card"`) {
		t.Fatal("chart-period peak card should be on the dedicated analysis page")
	}
	if !strings.Contains(page, `container.innerHTML = renderAnalysisPeakCard("图表周期最高", item && item.period_peak);`) {
		t.Fatal("analysis peak snapshots should render the chart-period peak card")
	}
	if strings.Contains(page, `id="analysis-okx-peak-snapshots"`) || strings.Contains(page, `id="analysis-binance-peak-snapshots"`) || strings.Contains(page, `id="analysis-gate-peak-snapshots"`) {
		t.Fatal("chart-period peak card should no longer render inside the order analysis page")
	}
	if strings.Contains(page, `renderAnalysisPeakCard("账户历史最高"`) || strings.Contains(page, `item && item.all_time_peak`) {
		t.Fatal("analysis peak snapshots should not render the account-history peak card")
	}
}

func TestRenderTVBotPositionsSymbolsOpenBubbleChartInBlankTab(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot", nil))
	for _, want := range []string{
		`cell: (row) => positionSymbolCell(row)`,
		`function positionSymbolCell(row)`,
		`const bubbleURL = new URL(base + "bubbles", window.location.origin);`,
		`bubbleURL.searchParams.set("symbol", symbol);`,
		`target="_blank" rel="noopener noreferrer"`,
		`在新标签页打开 `,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("position symbol new-tab link marker missing %q", want)
		}
	}
	positionsStart := strings.Index(page, "const positionTableColumnDefs = [")
	positionsEnd := strings.Index(page, "const pendingOrderTableColumnDefs = [")
	if positionsStart < 0 || positionsEnd <= positionsStart {
		t.Fatal("position table column definitions are missing")
	}
	if strings.Contains(page[positionsStart:positionsEnd], `cell: (row) => textTableCell(displayInstID(row.instId))`) {
		t.Fatal("position symbol column should no longer render as plain text")
	}
	positionColumns := page[positionsStart:positionsEnd]
	directionIndex := strings.Index(positionColumns, `id: "side", title: "方向"`)
	strategyIndex := strings.Index(positionColumns, `id: "strategy", title: "策略"`)
	sizeIndex := strings.Index(positionColumns, `id: "size", title: "持仓量"`)
	if directionIndex < 0 || strategyIndex < 0 || sizeIndex < 0 || strategyIndex <= directionIndex || sizeIndex <= strategyIndex {
		t.Fatalf("position strategy column should follow direction before size: direction=%d strategy=%d size=%d", directionIndex, strategyIndex, sizeIndex)
	}
	positionCellStart := strings.Index(page, "function positionSymbolCell(row)")
	if positionCellStart < 0 {
		t.Fatal("position symbol link renderer is missing")
	}
	positionCellEnd := strings.Index(page[positionCellStart:], "\n    function positionSideCell(row)")
	if positionCellEnd < 0 {
		t.Fatal("position symbol link renderer end is missing")
	}
	positionCell := page[positionCellStart : positionCellStart+positionCellEnd]
	if !strings.Contains(positionCell, `href="' + escapeHTML(bubbleURL.toString()) + '" target="_blank"`) || strings.Contains(positionCell, `data-position-symbol-bubble`) {
		t.Fatal("position symbol must link to its bubble chart in a normal new tab")
	}
	positionsClickStart := strings.Index(page, `$("position-rows").addEventListener("click"`)
	if positionsClickStart < 0 {
		t.Fatal("position rows click handler is missing")
	}
	positionsClickEnd := strings.Index(page[positionsClickStart:], `$("pending-order-rows").addEventListener("click"`)
	if positionsClickEnd < 0 {
		t.Fatal("position rows click handler end is missing")
	}
	if strings.Contains(page[positionsClickStart:positionsClickStart+positionsClickEnd], "position-symbol-bubble") {
		t.Fatal("position symbol links should use native target=_blank navigation")
	}
	if strings.Contains(page, `function buildTradeChartURL(`) || strings.Contains(page, `function buildTradeChartPayloadURL(`) || strings.Contains(page, `function analysisBubblesURL(`) {
		t.Fatal("analysis and positions must use one shared K-line builder instead of the legacy second chart path")
	}
}

func TestRenderTVBotPositionsFormatsFractionalEpochSeconds(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot", nil))
	for _, want := range []string{
		`const epoch = Number(raw);`,
		`Math.abs(epoch) < 1e12 ? epoch * 1000 : epoch`,
		`timeZone: "Asia/Shanghai"`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("pending-order timestamps should format fractional epoch seconds, missing %q", want)
		}
	}
}

func TestRenderTVBotPendingOrderPricesUseSeparateReadableCells(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot?tab=positions", nil))
	for _, want := range []string{
		".pending-price-cell",
		".pending-mid-cell",
		".pending-price-lines",
		"min-width: 1500px",
		".pending-order-table .pending-price-col { width: 12%; }",
		".pending-order-table .pending-mid-col { width: 10%; }",
		".pending-order-table th:last-child",
		"position: sticky",
		"min-width: 120px",
		"function pendingOrderPriceParts(row)",
		"function pendingOrderPriceCell(row)",
		"function pendingOrderMidPriceCell(row)",
		`cell: (row) => pendingOrderPriceCell(row)`,
		`cell: (row) => pendingOrderMidPriceCell(row)`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("pending-order table layout marker missing %q", want)
		}
	}
}

func TestRenderTVBotPositionsShowsOverallReturn(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot", nil))
	metricsStart := strings.Index(page, `<div class="analysis-metrics position-metrics">`)
	if metricsStart < 0 {
		t.Fatalf("position summary metrics are missing: start=%d", metricsStart)
	}
	metricsEnd := strings.Index(page[metricsStart:], `</div>
      <div class="symbol-table-wrap">`)
	if metricsStart < 0 || metricsEnd < 0 {
		t.Fatalf("position summary metrics are missing: start=%d end=%d", metricsStart, metricsEnd)
	}
	metrics := page[metricsStart : metricsStart+metricsEnd]
	labels := []string{"持仓数", "名义价值", "未实现盈亏", "收益率", "USDT权益", "可用USDT", "更新时间"}
	previous := -1
	for _, label := range labels {
		index := strings.Index(metrics, `<div class="label">`+label+`</div>`)
		if index < 0 || index <= previous {
			t.Fatalf("position summary labels should be ordered %v: label=%q index=%d previous=%d", labels, label, index, previous)
		}
		previous = index
	}
	for _, want := range []string{
		".position-metrics {",
		"grid-template-columns: repeat(7, minmax(0, 1fr));",
		`id="positions-return"`,
		`id="positions-balance"`,
		`id="positions-available"`,
		`function positionOverallReturnRatio(rows)`,
		`if (margin === null || margin === 0 || upl === null) return;`,
		`return totalUpl / totalMargin;`,
		`return ratio === null ? "-" : formatPct(ratio);`,
		`$("positions-return").className = ["value", signedToneClass(overallReturn)]`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("position overall return marker missing %q", want)
		}
	}
}

func TestRenderTVBotHTMLShowsCurrentUserBeforeLogout(t *testing.T) {
	req := httptest.NewRequest("GET", "/tvbot", nil)
	req.Header.Set("X-Forwarded-Prefix", "/liquidation")
	page := (&Server{
		BuildInfo: BuildInfo{CommitHash: "test"},
		CurrentUser: func(*http.Request) (string, bool) {
			return `operator<>`, true
		},
	}).renderTVBotHTML(req)

	want := `<span class="nav-user" aria-label="当前登录用户">operator&lt;&gt;</span>`
	if !strings.Contains(page, want) {
		t.Fatalf("tvbot page should show the escaped current user: %q", want)
	}
	userIndex := strings.Index(page, want)
	logoutIndex := strings.Index(page, `method="post" action="/liquidation/auth/logout"`)
	if userIndex < 0 || logoutIndex <= userIndex {
		t.Fatalf("current user should appear immediately before logout: user=%d logout=%d", userIndex, logoutIndex)
	}
}

func TestTVBotThemeStylesUseSemanticSurfaceColors(t *testing.T) {
	for _, forbidden := range []string{
		"background: #fff;",
		"background: #f8fafc;",
		"background: #f7faff;",
		"background: #fff8eb;",
		"background: #111827;",
	} {
		if strings.Contains(tvbotHTML, forbidden) {
			t.Fatalf("tvbot inline styles contain a fixed light/dark surface %q", forbidden)
		}
	}
	for _, want := range []string{
		"background: var(--control-bg);",
		"background: var(--panel);",
		"background: var(--chart-bg);",
		"background: var(--warning-bg);",
	} {
		if !strings.Contains(tvbotHTML, want) {
			t.Fatalf("tvbot inline styles missing theme-aware surface %q", want)
		}
	}
}

func TestRenderTVBotHTMLAppliesThemeAssetsToRemainingEntryRoutes(t *testing.T) {
	for _, path := range []string{"/tvbot", "/system"} {
		page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", path, nil))
		if !strings.Contains(page, `src="/assets/theme.js"`) || !strings.Contains(page, `href="/assets/theme.css"`) {
			t.Fatalf("route %s is missing shared theme assets", path)
		}
	}
}

func TestRenderTVBotHTMLUsesConfiguredTopMenu(t *testing.T) {
	req := httptest.NewRequest("GET", "/tvbot", nil)
	req.Header.Set("X-Forwarded-Prefix", "/liquidation")
	page := renderTVBotHTMLWithMenu(BuildInfo{CommitHash: "test"}, req, []TopMenuItem{
		{Key: "overview", Title: "资金", Href: "/tvbot/view/dashboard"},
		{Key: "system-info", Title: "系统信息", Href: "/system"},
		{Key: "menu", Title: "菜单管理", Href: "/menu"},
	})
	if strings.Count(page, `aria-label="主菜单"`) != 1 {
		t.Fatalf("configured tvbot page should have one top menu: %s", page)
	}
	for _, want := range []string{
		`data-tab="system" href="/liquidation/system">交易所信息`,
		`href="/liquidation/menu">菜单管理`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("configured top menu missing %q", want)
		}
	}
	if strings.Contains(page, `href="/liquidation/tvbot/view/dashboard"`) {
		t.Fatal("funding dashboard should not be exposed in the configured top navigation")
	}
	if strings.Contains(page, `data-tab="menuSettings"`) || strings.Contains(page, `href="/liquidation/tvbot/view/menu-settings"`) {
		t.Fatal("configured top menu should not expose the legacy tvbot menu settings entry")
	}
}

func TestRenderTVBotOrderHistoryLocalizesExchangeErrors(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot", nil))
	for _, want := range []string{
		`const ordersPromise = loadOrders();`,
		`const configPromise = loadConfig();`,
		`const apiKeysPromise = configPromise.then(() => loadInitialAPIKeys(), () => loadInitialAPIKeys());`,
		`async function loadAPIKeyStatus(exchange, env)`,
		`async function loadInitialAPIKeys()`,
		`loadAPIKeys(state.apiKeyExchange, state.apiKeyEnv).catch((err) => toast(err.message));`,
		`await Promise.allSettled([ordersPromise, bootstrapPromise]);`,
		`function orderHistoryMarketScope(errorDetails)`,
		`function orderHistoryBinanceReturn(order)`,
		`function orderHistoryGateReturn(order)`,
		`function orderHistoryErrorText(order)`,
		`Binance 返回：`,
		`Gate 返回：`,
		`/^binance code\s+(-?\d+):\s*(.+)$/i`,
		`outside_market_(top5|top10|top20|top50|top100|top200|top500|all)`,
		`const scopeLabel = marketScope === "all" ? "全部符合条件" : "成交额" + orderTurnoverScopeLabel(marketScope)`,
		`范围内（outside_market_" + marketScope + "）`,
		`当前没有 " + positionText + " 持仓，无法执行平仓（position_not_open）`,
		`Gate 返回数据格式异常：订单创建时间字段类型不匹配`,
		`有效数字位数超过 12 位（INVALID_PARAM_VALUE）`,
		`const sourceExchange = order.source_exchange ? exchangeLabel(order.source_exchange) : "-";`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("order history localization marker missing %q", want)
		}
	}
	if strings.Contains(page, `const exchanges = ["okx", "binance", "gate"]`) || strings.Contains(page, `const environments = ["demo", "live"]`) {
		t.Fatal("initial API-key loading should not request every exchange and environment")
	}
}

func TestRenderTVBotDashboardUsesFundingPeriods(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot", nil))
	for _, want := range []string{
		`<h2>资金</h2>`,
		`后台每 5 分钟采集一次三家交易所余额并生成权益数据点（Gate 含持仓浮盈浮亏）`,
		`历史订单统计`,
		`<div class="label">已平仓净盈亏</div>`,
		`id="overview-okx-net-pnl"`,
		`id="overview-binance-net-pnl"`,
		`id="overview-gate-net-pnl"`,
		`id="overview-gate-win-rate"`,
		`id="overview-gate-profit-factor"`,
		`id="overview-gate-payoff-ratio"`,
		`id="overview-gate-trades"`,
		`id="overview-gate-turnover"`,
		`id="overview-gate-fees"`,
		`id="overview-gate-position-count"`,
		`id="overview-gate-position-upl"`,
		`dashboardAnalysis: null`,
		`function loadDashboardOrderAnalysis(refresh)`,
		`function renderDashboardOrderStats()`,
		`const positionSummary = analysisPositionSummary(exchange);`,
		`positionSummary.ready ? formatUSDTAmount(positionSummary.upl) : "-"`,
		`const exchangeResult = response && Array.isArray(response.exchanges)`,
		`pnl_minutes: String(pnlMinutes)`,
		`id="dashboard-balance-window-label">24h</div>`,
		`aria-label="资金回看周期"`,
		`data-dashboard-balance-minutes="60">1h</button>`,
		`data-dashboard-balance-minutes="240">4h</button>`,
		`data-dashboard-balance-minutes="480">8h</button>`,
		`data-dashboard-balance-minutes="720">12h</button>`,
		`data-dashboard-balance-minutes="1440">24h</button>`,
		`data-dashboard-balance-minutes="2880">2d</button>`,
		`data-dashboard-balance-minutes="4320">3d</button>`,
		`data-dashboard-balance-minutes="10080">7d</button>`,
		`dashboardBalanceWindowMinutes: 1440`,
		`const dashboardBalanceRefreshIntervalMs = 5 * 60 * 1000`,
		`function startDashboardBalanceAutoRefresh()`,
		`function refreshDashboardBalanceOverviewAuto()`,
		`function setDashboardBalanceWindow(minutes)`,
		`qs.set("env", positionEnvironment());`,
		`function setPositionEnvironment(value)`,
		`await loadPositionView(true);`,
		`loadBalanceOverview(false, parsed)`,
		`loadDashboardOrderAnalysis(false)`,
		`.dashboard-balance-grid .mini-usdt-chart`,
		`height: 358px`,
		`height: 343px`,
		`chart-axis-title`,
		`权益变化 (%)`,
		`估值 (USDT)`,
		`const pad = { left: 64, right: 72, top: 18, bottom: 58 }`,
		`chart-axis-value-right`,
		`function chartAxisPercentValue(value, baseline)`,
		`const baselineValue = chartPoints[0].value`,
		`chart-zero-line`,
		`0.00%`,
		`const positiveColor = "#138a55"`,
		`const negativeColor = "#d64545"`,
		`.dashboard-balance-grid .analysis-metrics.symbol-metrics`,
		`.dashboard-balance-period-row .balance-window-toolbar`,
		`flex: 0 0 auto`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("dashboard funding period marker missing %q", want)
		}
	}
}

func TestRenderTVBotSharesLivePositionSnapshotAcrossTabs(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot", nil))
	for _, want := range []string{
		`function positionSnapshot(results)`,
		`const snapshot = positionSnapshot(results);`,
		`const positionSnapshotStorageKey = "tvbot.positionSnapshot.v1";`,
		`const positionSnapshotMaxAgeMs = positionSyncStaleAfterMs;`,
		`function readLocalPositionSnapshot(exchange)`,
		`function saveLocalPositionSnapshot(result)`,
		`if (!forceRefresh && loadLocalPositionSnapshot()) return { source: "local" };`,
		`const refreshRemote = !!forceRefresh || state.positionSnapshotExpired;`,
		`loadPositionExchange(exchange, refreshRemote)`,
		`window.localStorage.removeItem(storageKey);`,
		`local_snapshot: true`,
		`持仓本地快照（未满1分钟）`,
		`持仓信息超过1分钟，正在重新同步`,
		`持仓远端同步失败，显示已过期数据`,
		`syncActivePositionSnapshot(snapshot);`,
		`syncAnalysisPositionSnapshot(snapshot);`,
		`state.positions = positionSnapshot([result]);`,
		`state.analysisPositions = positionSnapshot(exchanges);`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("positions and order analysis should share one live snapshot, missing %q", want)
		}
	}
}

func TestRenderTVBotUsesSnapshotForManualRefreshAndRemoteRefreshAfterTrades(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot?tab=positions", nil))
	refreshStart := strings.Index(page, "async function refreshPositionView()")
	if refreshStart < 0 {
		t.Fatal("manual position refresh function is missing")
	}
	refreshEnd := strings.Index(page[refreshStart:], "\n    async function ")
	if refreshEnd < 0 {
		t.Fatal("manual position refresh function boundary is missing")
	}
	refreshFunction := page[refreshStart : refreshStart+refreshEnd]
	if !strings.Contains(refreshFunction, "await loadPositionView(true);") {
		t.Fatal("manual refresh should force a remote position read")
	}
	if strings.Contains(refreshFunction, "await loadPositionView(false);") {
		t.Fatal("manual refresh should not use the one-minute snapshot")
	}
	if !strings.Contains(page, "await Promise.all([loadPositionView(true), loadOrders()]);") {
		t.Fatal("opening a position should force a remote position refresh")
	}
	if !strings.Contains(page, "await loadPositionView(true);\n        window.setTimeout(() => loadPositionView(true)") {
		t.Fatal("closing a position should force remote position refreshes")
	}
}

func TestRenderTVBotRevalidatesCachedPositionsImmediately(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot?tab=positions", nil))
	for _, want := range []string{
		`let positionRemoteLoadPromise = null;`,
		`let positionRemoteLoadForce = false;`,
		`let positionRemoteLoadController = null;`,
		`let positionSnapshotRevalidationStarted = false;`,
		`let positionLoadSequence = 0;`,
		`const positionPageRequestTimeoutMs = 25 * 1000;`,
		`const result = await positionTask;`,
		`if (!forceRefresh || positionRemoteLoadForce) return positionRemoteLoadPromise;`,
		`if (positionRemoteLoadController) positionRemoteLoadController.abort();`,
		`return { source: "local" };`,
		`const positionTask = loadPositions(!!forceRefresh);`,
		`result && result.source === "local"`,
		`loadPendingOrders(!!forceRefresh).catch`,
		`loadBalanceOverview(!!forceRefresh, 0).catch`,
		`持仓已刷新；余额和挂单在后台更新`,
		`请求超过 " + Math.round(timeoutMs / 1000) + " 秒，已停止等待`,
		`balanceOverviewError = err.message;`,
		`positions-balance-status`,
		`挂单同步中`,
		`response.stale && response.warning`,
		`revalidatePositionSnapshotInBackground();`,
		`loadPositions(true, "本地快照，正在后台同步")`,
		`positionRemoteLoadPromise = task;`,
		`if (positionRemoteLoadPromise === task) {`,
		`positionRemoteLoadPromise = null;`,
		`positionRemoteLoadForce = false;`,
		`本地快照为空，正在同步交易所`,
		`正在后台同步`,
		`positionLoadSequence++;`,
		`positionSnapshotRevalidationStarted = false;`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("cached position revalidation marker is missing %q", want)
		}
	}
}

func TestRenderTVBotScopesPositionSnapshotStorageToTenant(t *testing.T) {
	page := renderTVBotHTMLWithTenantMenuAndUser(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot?tab=positions", nil), defaultTopMenu(), "tenant-a", "alice")
	if !strings.Contains(page, `const positionSnapshotStorageKey = "tvbot.positionSnapshot.v1.tenant.tenant-a";`) {
		t.Fatal("position snapshot localStorage key should be tenant-scoped")
	}
}

func TestRenderTVBotLimitsExchangeViewsToConfiguredAPIKeys(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/tvbot", nil))
	for _, want := range []string{
		`await Promise.all(positionExchanges.map((exchange) => loadAPIKeyStatus(exchange, target.env)));`,
		`function configuredExchangesForCurrentEnvironment()`,
		`const exchanges = configuredExchangesForCurrentEnvironment();`,
		`option.disabled = !allowed;`,
		`if (!exchangeSelectionAllowed(exchangeFilter)) return [];`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("tvbot exchange API-key availability marker missing %q", want)
		}
	}
}

func TestTVBotSystemInfoSeparatesDashboardBalance(t *testing.T) {
	page := renderTVBotHTML(BuildInfo{CommitHash: "test"}, httptest.NewRequest("GET", "/system", nil))
	dashboardStart := strings.Index(page, `<section id="dashboard"`)
	systemStart := strings.Index(page, `<section id="system"`)
	if dashboardStart < 0 || systemStart < 0 || dashboardStart >= systemStart {
		t.Fatalf("dashboard and system sections are missing or out of order: dashboard=%d system=%d", dashboardStart, systemStart)
	}
	dashboard := page[dashboardStart:systemStart]
	for _, removed := range []string{`id="dashboard-config"`, `id="system-config"`, `id="check-okx"`, `id="okx-output"`} {
		if strings.Contains(dashboard, removed) {
			t.Fatalf("dashboard should not contain system information marker %s", removed)
		}
	}
	for _, want := range []string{`id="overview-okx-eq"`, `id="overview-binance-eq"`, `id="system-config"`, `id="check-okx"`, `id="okx-output"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("tvbot page missing %s", want)
		}
	}
}

func TestBuildInfoFooterUsesShanghaiTimeAndShortHash(t *testing.T) {
	footer := (BuildInfo{
		CommitTime:   "2026-10-19T05:25:53Z",
		CommitHash:   "13b939e48a0992717f7f82356692136b4c815650",
		CommitBranch: "binance",
	}).FooterText()
	const want = "Code by Yuhao@jiansutech.com - 2026-10-19 13:25:53 - 4c815650 - binance"
	if footer != want {
		t.Fatalf("unexpected footer: got %q, want %q", footer, want)
	}
}

func TestAPIKeyPageStateButtonAndTenantStorage(t *testing.T) {
	page := renderTVBotHTMLWithTenantMenuAndUser(BuildInfo{}, httptest.NewRequest("GET", "/apiKeys", nil), defaultTopMenu(), "tenant-a", "alice")
	saveKey := strings.Index(page, `id="save-api-keys"`)
	savePage := strings.Index(page, `id="save-api-key-page"`)
	if saveKey < 0 || savePage <= saveKey || !strings.Contains(page, `const apiKeyPageStorageKey = "tvbot.apiKeyPage.v1.tenant.tenant-a";`) {
		t.Fatal("page state button must follow the API Key save button and use tenant-scoped storage")
	}
}
