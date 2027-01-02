'use strict';
(() => {
  const $ = id => document.getElementById(id);
  const base = document.querySelector('meta[name="app-base"]').content;
  const page = document.body.dataset.page || 'alerts';
  const escape = value => String(value ?? '').replace(/[&<>"']/g, char => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[char]));
  const when = value => value ? new Date(value).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false }) : '—';
  const minuteText = value => {
    const minute = Number(value);
    if (!Number.isInteger(minute) || minute < 0 || minute > 1440) return '—';
    if (minute === 1440) return '24:00';
    return String(Math.floor(minute / 60)).padStart(2, '0') + ':' + String(minute % 60).padStart(2, '0');
  };
  const parseMinuteText = (value, allowEndOfDay = false) => {
    const text = String(value || '').trim();
    if (allowEndOfDay && text === '24:00') return 1440;
    const match = /^(?:([01]\d|2[0-3]):([0-5]\d))$/.exec(text);
    return match ? Number(match[1]) * 60 + Number(match[2]) : NaN;
  };
  const money = value => Number.isFinite(value) ? (value >= 1e6 ? '$' + (value / 1e6).toFixed(2) + 'M' : value >= 1e3 ? '$' + (value / 1e3).toFixed(0) + 'K' : '$' + value.toFixed(0)) : '—';
  const price = value => Number.isFinite(value) && value > 0 ? (value >= 1000 ? '$' + value.toFixed(2) : value >= 1 ? '$' + value.toFixed(4) : '$' + value.toFixed(6)) : '—';
  const span = seconds => {
    if (!Number.isFinite(seconds) || seconds < 0) return '—';
    const minutes = Math.floor(seconds / 60), rest = Math.round(seconds % 60);
    return minutes >= 60 ? Math.floor(minutes / 60) + ' 小时 ' + (minutes % 60) + ' 分' : minutes > 0 ? minutes + ' 分 ' + String(rest).padStart(2, '0') + ' 秒' : rest + ' 秒';
  };
  const sideLabel = side => side === 'long' ? '做多' : side === 'short' ? '做空' : '—';
  const liqLabel = side => side === 'long' ? '多单爆仓' : side === 'short' ? '空单爆仓' : '—';
  const cycleStates = { idle: '空闲', watching: '预警观察中', aggressive: '激进 · 等待反向确认', steady: '稳健 · 已确认', expired: '已过期' };
  const monitorStates = { idle: '监控中', watching: '预警观察中', aggressive: '激进 · 等待确认' };
  const notifyLabels = { queued: '已入队', sent: '已发送', suppressed: '已抑制', muted: '类别关闭', filtered: 'VAL/VAH过滤', restored: '重启回放', disabled: '通知关闭' };
  const stateClass = state => state === 'watching' ? 'warning' : state === 'aggressive' || state === 'steady' ? 'buy' : 'muted';
  let alertWatchScopeLabel = '';
  const gammaValue = gamma => gamma && typeof gamma.gamma === 'number' && Number.isFinite(gamma.gamma) ? gamma.gamma : null;
  const historicalGammaIgnored = row => !!(row && row.gamma_ignored);
  const directionLabel = (side, ignored) => {
    if (ignored) return side === 'long' ? '做多 gamma忽略' : side === 'short' ? '做空 gamma 忽略' : '—';
    return sideLabel(side);
  };
  const directionClass = (side, ignored) => ignored && (side === 'long' || side === 'short') ? ' class="gamma-ignored"' : '';
  const filterReasonLabels = {
    peak_decay_armed: 'ARMED，等待爆仓脉冲衰竭',
    peak_decay_not_confirmed: '爆仓速率尚未降至峰值 40% 以下',
    price_absorption_not_confirmed: '价格尚未止跌吸收',
    market_context_unavailable: '市场 K 线数据未就绪',
    vwap_zscore_unavailable: 'VWAP Z-Score 不可用',
    value_area_unavailable: 'VAL/VAH 价值区数据不可用，禁止开仓',
    value_area_unavailable_long_liquidation_blocked: 'VAL/VAH 不可用：禁止多单开仓',
    value_area_unavailable_short_liquidation_blocked: 'VAL/VAH 不可用：禁止空单开仓',
    value_area_unavailable_bypassed: 'VAL/VAH 不可用：本次跳过边界过滤',
    price_not_below_val_long_liquidation_blocked: '价格未严格低于 VAL：禁止多单开仓',
    price_not_above_vah_short_liquidation_blocked: '价格未严格高于 VAH：禁止空单开仓',
    vwap_zone_unavailable_long_liquidation_close_only: 'VWAP 分区不可用：多单爆仓仅允许平仓',
    vwap_zone_unavailable_short_liquidation_close_only: 'VWAP 分区不可用：空单爆仓仅允许平仓',
    donchian_range_unavailable_long_liquidation_close_only: 'Donchian 大周期数据不足：多单爆仓仅允许平仓',
    donchian_range_unavailable_short_liquidation_close_only: 'Donchian 大周期数据不足：空单爆仓仅允许平仓',
    vwap_donchian_zone_overlap_long_liquidation_close_only: 'VWAP/Donchian 区域重叠：多单爆仓仅允许平仓',
    vwap_donchian_zone_overlap_short_liquidation_close_only: 'VWAP/Donchian 区域重叠：空单爆仓仅允许平仓',
    high_zscore_long_liquidation_close_only: '高位区：多单爆仓仅允许平空',
    low_zscore_long_liquidation_open_long: '低位区：允许接多',
    neutral_zscore_long_liquidation_close_only: '中性区：多单爆仓仅允许平空',
    high_zscore_short_liquidation_open_short: '高位区：允许开空',
    low_zscore_short_liquidation_close_only: '低位区：空单爆仓仅允许平多',
    neutral_zscore_short_liquidation_close_only: '中性区：空单爆仓仅允许平多',
    deep_liquidation_quota_not_ready: '深度爆仓配额未达标',
    exponential_long_grid_not_ready: '多单指数网格间距未达标',
    unsupported_liquidation_side: '不支持的爆仓方向'
  };
  const filterTagLabels = { vwap: 'VWAP过滤', donchian: 'Donchian过滤', value_area: 'VAL/VAH过滤' };
  const canonicalFilterTags = tags => ['vwap', 'donchian', 'value_area'].filter(tag => Array.isArray(tags) && tags.includes(tag));
  const legacyFilterTags = () => {
    // Legacy rows have no per-component provenance. Their old z-score and zone
    // reasons describe the radar decision, not which server-side switches were
    // enabled, so guessing VWAP/Donchian here creates false history labels.
    return [];
  };
  const rowFilterTags = row => {
    if (!row) return [];
    if (Array.isArray(row.filter_tags)) return canonicalFilterTags(row.filter_tags);
    return legacyFilterTags(row);
  };
  const radarFilterStatus = row => {
    if (!row || !row.filter_applied) return '';
    const raw = String(row.filter_reason || '').trim();
    const reasons = raw.split(';').map(value => value.trim()).filter(Boolean)
      .map(value => filterReasonLabels[value] || value);
    const phase = String(row.phase || '').trim();
    const permission = row.open_allowed && row.close_allowed ? '开仓+平仓' : row.open_allowed ? '开仓' : row.close_allowed ? '仅平仓' : '未放行';
    const summary = ['雷达', phase, permission, ...reasons].filter(Boolean).join(' · ');
    const title = raw || summary;
    return '<span class="muted alerts-radar-filter" title="' + escape(title) + '"> · ' + escape(summary) + '</span>';
  };
  // Gamma-negative value-area signals are close-only decisions too, even though
  // they do not pass through the radar filter and therefore have filter_applied=false.
  const closeOnlyIgnored = row => !!(row && (row.filter_applied || row.gamma_ignored) && row.close_allowed && !row.open_allowed);
  const closeOnlyFilterLabel = label => label === '预警' ? '平仓区域预警信号过滤' : label === '稳健' ? '稳健信号过滤' : label === '交易所刷单' ? '交易所刷单策略过滤' : '激进信号过滤';
  const recordTypeLabel = (row, label) => {
    const tags = rowFilterTags(row).map(tag => '<span class="alerts-filter-tag alerts-filter-tag-' + tag + '">' + escape(filterTagLabels[tag]) + '</span>');
    const closeOnly = closeOnlyIgnored(row) ? '<span class="alerts-close-only-prefix">' + escape(closeOnlyFilterLabel(label)) + '</span>' : '';
    const prefix = tags.concat(closeOnly ? [closeOnly] : []).join(' · ');
    return (prefix ? prefix + ' · ' : '') + escape(label);
  };
  // Every pair name links to its own bubble chart in a new tab, so the alert
  // page keeps its scroll position and filters while the chart opens beside it.
  const bubbleLink = symbol => '<a class="alerts-symbol-link" target="_blank" rel="noopener" href="' + base + 'bubbles?symbol=' + encodeURIComponent(symbol) + '" title="在新标签页打开 ' + escape(symbol) + ' 气泡图">' + escape(symbol) + '</a>';

  const triggerLink = (recordType, recordID, symbol, side, referencePrice, manualAdd = false) => {
    if (!recordID || !Number.isFinite(referencePrice) || referencePrice <= 0) return '<span class="muted">不可触发</span>';
    const label = manualAdd ? '手动加仓' : '触发下单';
    const title = manualAdd ? '按该价值区信号手动加仓' : '按该信号触发下单';
    return '<button type="button" class="alerts-trigger alerts-action alerts-order-trigger" data-action="order" data-trigger-type="' + escape(recordType) + '" data-trigger-id="' + escape(recordID) + '" data-trigger-symbol="' + escape(symbol) + '" data-trigger-side="' + escape(sideLabel(side)) + '" title="' + escape(title) + '">' + label + '</button>';
  };

  const notifyLink = (recordType, recordID) => {
    if (!recordID) return '<span class="muted">不可触发</span>';
    return '<button type="button" class="alerts-action alerts-notify-trigger" data-action="notify" data-trigger-type="' + escape(recordType) + '" data-trigger-id="' + escape(recordID) + '">触发报价</button>';
  };

  const SIGNAL_RECALCULATE_STORAGE = 'liquidation.alerts.signal-recalculate';
  const ALERT_HISTORY_KIND_STORAGE = 'liquidation.alerts.history-kind:' + base;
  let overviewBusy = false, historySequence = 0, historyRows = [], historyBusy = false, historyPage = 0, historyCursors = [''], historyNextCursor = '', historyReplayed = (() => { try { return !!localStorage.getItem(SIGNAL_RECALCULATE_STORAGE); } catch (_) { return false; } })(), settingsLoaded = false, orderSignalSettingsLoaded = false, strategyLoaded = false, strategySaveBusy = false, strategySavePending = false, strategySavePendingAuto = false, strategyRecalculatePending = false, signalRecalculateBusy = false, signalProgressTimer = 0, signalProgressValue = 1, orderSignalSaveBusy = false, toastTimer = 0, backtestBusy = false, backtestRows = [], backtestSortKey = '', backtestSortDirection = 'asc';

  function error(message) { const node = $('alerts-error'); if (!node) return; node.classList.remove('success'); node.textContent = message; node.hidden = false; }
  function success(message) { const node = $('alerts-error'); if (!node) return; node.classList.add('success'); node.innerHTML = message; node.hidden = false; }
  function clearError() { const node = $('alerts-error'); if (!node) return; node.classList.remove('success'); node.hidden = true; }

  function restoreAlertHistoryKind() {
    if (!$('alerts-kind')) return;
    try {
      const kind = localStorage.getItem(ALERT_HISTORY_KIND_STORAGE);
      if (['all', 'alert', 'aggressive', 'steady', 'value_area'].includes(kind)) $('alerts-kind').value = kind;
    } catch (_) { /* storage may be unavailable in private browsing */ }
  }

  function saveAlertHistoryKind() {
    if (!$('alerts-kind')) return;
    try { localStorage.setItem(ALERT_HISTORY_KIND_STORAGE, $('alerts-kind').value); }
    catch (_) { /* filtering still works when storage is unavailable */ }
  }

  function showToast(message, type = 'success', duration = 2600) {
    const node = $('alerts-toast');
    if (!node) return;
    if (toastTimer) window.clearTimeout(toastTimer);
    node.textContent = message;
    node.classList.toggle('is-error', type === 'error');
    node.hidden = false;
    window.requestAnimationFrame(() => node.classList.add('is-visible'));
    toastTimer = window.setTimeout(() => {
      node.classList.remove('is-visible');
      window.setTimeout(() => { if (!node.classList.contains('is-visible')) node.hidden = true; }, 180);
    }, duration);
  }

  // Reverse proxies can return an HTML error page when the service is busy or
  // temporarily unavailable. Never feed that page directly to JSON.parse:
  // report the HTTP failure and response shape so the user sees the real cause.
  async function readJSON(response) {
    const text = await response.text();
    if (!text.trim()) return {};
    try {
      return JSON.parse(text);
    } catch (_) {
      const contentType = String(response.headers.get('content-type') || '').toLowerCase();
      const html = contentType.includes('text/html') || /^\s*<!doctype\s+html|^\s*<html[\s>]/i.test(text);
      throw new Error('HTTP ' + response.status + '：服务器返回了' + (html ? ' HTML 错误页' : '非 JSON 响应'));
    }
  }

  // The recalculation endpoint currently returns one response after all pairs
  // finish. Animate the client-side waiting state to 99%, then reserve 100%
  // for the confirmed successful response.
  function setSignalProgress(value, label) {
    signalProgressValue = Math.max(1, Math.min(100, Math.round(value)));
    const panel = $('alerts-signal-progress');
    const fill = $('alerts-signal-progress-fill');
    const output = $('alerts-signal-progress-value');
    const track = $('alerts-signal-progress-track');
    const button = $('alerts-signal-recalculate');
    panel.hidden = false;
    panel.classList.toggle('is-complete', signalProgressValue === 100);
    panel.classList.toggle('is-error', false);
    fill.style.width = signalProgressValue + '%';
    output.textContent = signalProgressValue + '%';
    track.setAttribute('aria-valuenow', String(signalProgressValue));
    if (label) $('alerts-signal-progress-label').textContent = label;
    if (signalRecalculateBusy) button.textContent = '重算中 ' + signalProgressValue + '%';
  }

  function startSignalProgress() {
    if (signalProgressTimer) window.clearInterval(signalProgressTimer);
    const startedAt = performance.now();
    setSignalProgress(1, '正在准备过去 7 天信号…');
    signalProgressTimer = window.setInterval(() => {
      const elapsed = performance.now() - startedAt;
      const progress = Math.min(99, 1 + Math.floor(98 * (1 - Math.exp(-elapsed / 9000))));
      const label = progress < 35 ? '正在读取爆仓脉冲…' : progress < 75 ? '正在按当前过滤条件重算…' : '正在整理历史信号…';
      setSignalProgress(progress, label);
      if (progress >= 99) {
        window.clearInterval(signalProgressTimer);
        signalProgressTimer = 0;
      }
    }, 180);
  }

  function finishSignalProgress(successful) {
    if (signalProgressTimer) window.clearInterval(signalProgressTimer);
    signalProgressTimer = 0;
    if (successful) {
      setSignalProgress(100, '过去 7 天信号重算完成');
      return;
    }
    const panel = $('alerts-signal-progress');
    panel.hidden = false;
    panel.classList.remove('is-complete');
    panel.classList.add('is-error');
    $('alerts-signal-progress-label').textContent = '信号重算失败';
  }

  const backtestSignalLabels = { alert: '预警', aggressive: '激进', steady: '稳健', value_area: '交易所刷单' };
  const backtestFilterLabels = {
    none: '无', vwap: 'VWAP', donchian: 'Donchian', vwap_donchian: 'VWAP + Donchian',
    value_area: 'VAL/VAH', vwap_value_area: 'VWAP + VAL/VAH', donchian_value_area: 'Donchian + VAL/VAH',
    vwap_donchian_value_area: 'VWAP + Donchian + VAL/VAH'
  };
  const BACKTEST_HOLDING_OPTIONS = [15, 60, 240, 480, 720, 1440];
  let backtestHoldingOptions = BACKTEST_HOLDING_OPTIONS.slice(), backtestHoldingDefault = BACKTEST_HOLDING_OPTIONS[0];
  const backtestSignalOrder = { alert: 0, aggressive: 1, steady: 2, value_area: 3 };
  const backtestFilterOrder = {
    none: 0, vwap: 1, donchian: 2, vwap_donchian: 3, value_area: 4,
    vwap_value_area: 5, donchian_value_area: 6, vwap_donchian_value_area: 7
  };
  const backtestNumericSortKeys = new Set(['holding_minutes', 'trades', 'additions', 'win_rate', 'profit_factor', 'max_drawdown_pct', 'net_pnl', 'final_equity']);
  const backtestPercent = value => Number.isFinite(Number(value)) ? Number(value).toFixed(2) + '%' : '—';
  const backtestFactor = value => Number(value) > 0 ? Number(value).toFixed(2) : '—';
  const backtestEquity = value => Number.isFinite(Number(value)) ? '$' + Number(value).toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 }) : '—';
  const backtestHoldingMinutes = row => {
    const value = Number(row && row.holding_minutes);
    return Number.isFinite(value) && value > 0 ? value : backtestHoldingDefault;
  };
  const backtestHoldingLabel = value => {
    const minutes = Number(value);
    if (!Number.isFinite(minutes) || minutes <= 0) return '—';
    return minutes < 60 ? minutes + 'm' : (minutes / 60) + 'h';
  };

  function updateBacktestSortControls() {
    document.querySelectorAll('.alerts-backtest-sort').forEach(button => {
      const active = backtestSortKey === button.dataset.sortKey;
      const direction = active ? backtestSortDirection : '';
      const header = button.closest('th');
      const indicator = button.querySelector('.alerts-sort-indicator');
      const label = button.dataset.sortLabel || '';
      if (header) header.setAttribute('aria-sort', active ? (direction === 'asc' ? 'ascending' : 'descending') : 'none');
      if (indicator) indicator.textContent = active ? (direction === 'asc' ? '↑' : '↓') : '↕';
      button.setAttribute('aria-label', active ? '按' + label + (direction === 'asc' ? '升序排列' : '降序排列') : '点击按' + label + '排序');
    });
  }

  function backtestSortValue(row, key) {
    if (key === 'signal') return backtestSignalOrder[row.signal] ?? 99;
    if (key === 'filter') return backtestFilterOrder[row.filter] ?? 99;
    if (backtestNumericSortKeys.has(key)) {
      const value = Number(row[key]);
      return Number.isFinite(value) ? value : null;
    }
    return String(row[key] ?? '');
  }

  function renderBacktestRows() {
    const indexed = backtestRows.map((row, index) => ({ row, index }));
    if (backtestSortKey) {
      indexed.sort((left, right) => {
        const leftValue = backtestSortValue(left.row, backtestSortKey);
        const rightValue = backtestSortValue(right.row, backtestSortKey);
        const leftMissing = leftValue === null;
        const rightMissing = rightValue === null;
        let result = leftMissing === rightMissing ? 0 : (leftMissing ? 1 : -1);
        if (!result) {
          result = typeof leftValue === 'number' && typeof rightValue === 'number'
            ? leftValue - rightValue
            : String(leftValue).localeCompare(String(rightValue), 'zh-CN');
        }
        if (!result) result = left.index - right.index;
        return backtestSortDirection === 'asc' ? result : -result;
      });
    }
    const rows = indexed.map(item => item.row);
    $('alerts-backtest-rows').innerHTML = rows.length ? rows.map(row => '<tr>' +
      '<td>' + escape(backtestSignalLabels[row.signal] || row.signal || '—') + '</td>' +
      '<td>' + escape(backtestFilterLabels[row.filter] || row.filter || '—') + '</td>' +
      '<td>' + escape(backtestHoldingLabel(backtestHoldingMinutes(row))) + '</td>' +
      '<td>' + escape(String(row.trades ?? 0)) + '</td>' +
      '<td>' + escape(String(row.additions ?? 0)) + '</td>' +
      '<td>' + escape(backtestPercent(row.win_rate)) + '</td>' +
      '<td>' + escape(backtestFactor(row.profit_factor)) + '</td>' +
      '<td>' + escape(backtestPercent(row.max_drawdown_pct)) + '</td>' +
      '<td>' + escape(backtestEquity(row.gross_pnl)) + '</td>' +
      '<td>' + escape(backtestEquity(row.fees)) + '</td>' +
      '<td>' + escape(backtestEquity(row.slippage)) + '</td>' +
      '<td>' + escape(backtestEquity(row.net_pnl)) + '</td>' +
      '<td>' + escape(backtestEquity(row.final_equity)) + '</td>' +
      '</tr>').join('') : '<tr><td colspan="13">没有可评分的历史信号</td></tr>';
    updateBacktestSortControls();
  }

  function sortBacktest(key) {
    if (backtestSortKey === key) {
      backtestSortDirection = backtestSortDirection === 'asc' ? 'desc' : 'asc';
    } else {
      backtestSortKey = key;
      backtestSortDirection = 'asc';
    }
    renderBacktestRows();
  }

  function renderBacktest(report) {
    backtestRows = Array.isArray(report && report.rows) ? report.rows.slice() : [];
    const reportedOptions = Array.isArray(report && report.holding_minutes_options)
      ? report.holding_minutes_options.map(Number).filter(value => Number.isFinite(value) && value > 0)
      : [];
    backtestHoldingOptions = reportedOptions.length ? reportedOptions : [Number(report && report.holding_minutes) || BACKTEST_HOLDING_OPTIONS[0]];
    backtestHoldingDefault = backtestHoldingOptions[0];
    renderBacktestRows();
    const directionRows = Array.isArray(report && report.direction_rows) ? report.direction_rows : [];
    const directionFilter = report && report.direction_filter;
    $('alerts-backtest-direction-filter').textContent = '开仓过滤：' + (backtestFilterLabels[directionFilter] || '—');
    $('alerts-backtest-direction-rows').innerHTML = directionRows.length ? directionRows.map(row => '<tr>' +
      '<td>' + escape(row.symbol || '—') + '</td>' +
      '<td>' + escape(row.signal_side === 'long' ? '多' : '空') + '</td>' +
      '<td>' + escape(row.period === 'recent' ? '最近 7 天' : '较早 7 天') + '</td>' +
      '<td>' + escape(backtestHoldingLabel(backtestHoldingMinutes(row))) + '</td>' +
      '<td>' + escape(String(row.trades ?? 0) + ' / ' + String(row.candidates ?? 0)) + '</td>' +
      '<td>' + escape(row.trades ? backtestEquity(row.forward_net_pnl) : '—') + '</td>' +
      '<td>' + escape(row.trades ? backtestEquity(row.reverse_net_pnl) : '—') + '</td>' +
      '<td>' + escape(row.trades ? backtestEquity(0) : '—') + '</td>' +
      '</tr>').join('') : '<tr><td colspan="8">没有符合当前开仓过滤的激进信号</td></tr>';
    const gammaRows = Array.isArray(report && report.gamma_rows) ? report.gamma_rows : [];
    const gammaScenarioLabels = { baseline: '全部样本', skip_near_flip: '翻转区观望', confirmed_regime: '连续确认后开仓' };
    const gammaRegimeLabels = { positive: '正 Gamma', negative: '负 Gamma', near_flip: '翻转区', unknown: '数据不足' };
    $('alerts-backtest-gamma-rows').innerHTML = gammaRows.length ? gammaRows.map(row => '<tr>' +
      '<td>' + escape(backtestSignalLabels[row.signal] || row.signal || '—') + '</td>' +
      '<td>' + escape(row.symbol || '—') + '</td>' +
      '<td>' + escape(row.side === 'long' ? '多' : row.side === 'short' ? '空' : '—') + '</td>' +
      '<td>' + escape(gammaRegimeLabels[row.regime] || row.regime || '—') + '</td>' +
      '<td>' + escape(gammaScenarioLabels[row.scenario] || row.scenario || '—') + '</td>' +
      '<td>' + escape(String(row.trades ?? 0)) + '</td>' +
      '<td>' + escape(backtestPercent(row.win_rate)) + '</td>' +
      '<td>' + escape(backtestFactor(row.profit_factor)) + '</td>' +
      '<td>' + escape(backtestEquity(row.gross_pnl)) + '</td>' +
      '<td>' + escape(backtestEquity(row.fees)) + '</td>' +
      '<td>' + escape(backtestEquity(row.slippage)) + '</td>' +
      '<td>' + escape(backtestEquity(row.net_pnl)) + '</td>' +
      '</tr>').join('') : '<tr><td colspan="12">没有可用的 Gamma 分层交易</td></tr>';
    const symbols = Number(report && report.symbol_count) || 0;
    const days = Number(report && report.window_days) || 14;
    const holdingText = backtestHoldingOptions.map(backtestHoldingLabel).join('、');
    const initial = Number(report && report.initial_equity) || 10000;
    const leverage = Number(report && report.leverage) || 1;
    const takeProfit = Number(report && report.take_profit_pct) || 1.2;
    const stopLoss = Number(report && report.stop_loss_pct) || 1.5;
    const orderSize = Number(report && report.entry_notional_usd) || 1000;
    const maxAddOns = Number.isFinite(Number(report && report.max_add_ons)) ? Number(report.max_add_ons) : 1;
    const vwapRangeHours = Number(report && report.vwap_range_hours) || 24;
    const vwapMinDrawdown = Number(report && report.vwap_min_drawdown_pct) || 2;
    const vwapDonchian = Number(report && report.vwap_donchian_pct) || 35;
    const feeBps = Number(report && report.fee_bps_per_side) || 0;
    const slippageBps = Number(report && report.slippage_bps_per_side) || 0;
    const gammaNearPct = Number(report && report.gamma_flip_near_pct) || 1;
    const gammaConfirmSamples = Number(report && report.gamma_flip_confirm_samples) || 2;
    const moneyValue = value => Number(value).toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 });
    $('alerts-backtest-status').textContent = '过去 ' + days + ' 天回测完成 · ' + symbols + ' 个币对 · 持有 ' + holdingText + ' · 生成 ' + when(report && report.generated_at);
    const covered = Number(report && report.gamma_flip_coverage_signals) || 0;
    const total = Number(report && report.gamma_flip_total_signals) || 0;
    $('alerts-backtest-gamma-coverage').textContent = 'Gamma 覆盖 ' + covered + ' / ' + total + ' 个候选信号';
    const valueAreaCovered = Number(report && report.value_area_covered_events) || 0;
    const valueAreaTotal = Number(report && report.value_area_total_events) || 0;
    $('alerts-backtest-value-area-coverage').textContent = 'VAL/VAH 快照覆盖 ' + valueAreaCovered + ' / ' + valueAreaTotal + ' 个爆仓事件';
    $('alerts-backtest-note').textContent = '本次回测参数：持有时间 ' + holdingText + '（最长持有期限，止盈或止损先触发则提前退出）· 本金 $' + moneyValue(initial) + ' · 杠杆 ' + leverage + 'x · 止盈 ' + takeProfit + '% · 止损 ' + stopLoss + '% · 每次下单保证金 $' + moneyValue(orderSize) + ' · 最多加仓 ' + maxAddOns + ' 次 · VWAP Donchian 窗口 ' + vwapRangeHours + ' 小时 · 最小回撤 ' + vwapMinDrawdown + '% · 分位 ' + vwapDonchian + '% · 手续费 ' + feeBps + ' bps/单边 · 滑点 ' + slippageBps + ' bps/单边 · 翻转观望区 ±' + gammaNearPct + '% · 连续确认 ' + gammaConfirmSamples + ' 个样本。VAL/VAH 使用同一时段内不晚于爆仓时刻的完整快照；快照缺失时不计入对应开仓；VAL/VAH 覆盖 ' + valueAreaCovered + ' / ' + valueAreaTotal + ' 个爆仓事件。手续费和滑点按开平仓成交额扣除，资金费未计入；Gamma 覆盖 ' + covered + ' / ' + total + ' 个候选信号；没有下一根完整 K 线的末端信号不计入交易数。';
  }

  function backtestParamsBody() {
    return {
      initial_equity: Number($('alerts-backtest-initial-equity').value),
      leverage: Number($('alerts-backtest-leverage').value),
      take_profit_pct: Number($('alerts-backtest-take-profit').value),
      stop_loss_pct: Number($('alerts-backtest-stop-loss').value),
      entry_notional_usd: Number($('alerts-backtest-order-size').value),
      max_add_ons: Number($('alerts-backtest-max-add-ons').value),
      vwap_range_hours: Number($('alerts-backtest-vwap-range-hours').value),
      vwap_min_drawdown_pct: Number($('alerts-backtest-vwap-min-drawdown').value),
      vwap_donchian_pct: Number($('alerts-backtest-vwap-donchian').value),
      fee_bps_per_side: Number($('alerts-backtest-fee-bps').value),
      slippage_bps_per_side: Number($('alerts-backtest-slippage-bps').value),
      gamma_flip_near_pct: Number($('alerts-backtest-gamma-near-pct').value),
      gamma_flip_confirm_samples: Number($('alerts-backtest-gamma-confirm-samples').value)
    };
  }

  async function runBacktest() {
    if (backtestBusy) return;
    const button = $('alerts-backtest-run');
    backtestBusy = true;
    button.disabled = true;
    button.classList.add('is-saving');
    button.setAttribute('aria-busy', 'true');
    button.textContent = '回测中…';
    $('alerts-backtest-status').textContent = '正在读取过去 2 周报警并计算…';
    try {
      const response = await fetch(base + 'api/v1/alerts/backtest', { method: 'POST', cache: 'no-store', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(backtestParamsBody()) });
      const packet = await readJSON(response);
      if (!response.ok && response.status !== 202) throw new Error(packet.detail || 'HTTP ' + response.status);
      let result = packet;
      if (packet.status === 'running') {
        $('alerts-backtest-status').textContent = '回测已在后台运行，等待计算完成…';
        for (let attempt = 0; attempt < 600; attempt++) {
          await new Promise(resolve => setTimeout(resolve, 2000));
          const poll = await fetch(base + 'api/v1/alerts/backtest?job_id=' + encodeURIComponent(packet.job_id), { cache: 'no-store', credentials: 'same-origin' });
          const update = await readJSON(poll);
          if (!poll.ok && poll.status !== 202) throw new Error(update.detail || 'HTTP ' + poll.status);
          if (update.status === 'running') {
            $('alerts-backtest-status').textContent = '回测计算中… 已完成后台读取，等待信号评分';
            continue;
          }
          result = update;
          break;
        }
        if (result.status === 'running') throw new Error('后台回测等待超时');
      }
      if (result.status === 'failed') throw new Error(result.error || '后台回测失败');
      renderBacktest(result.report || result);
      clearError();
    } catch (caught) {
      $('alerts-backtest-status').textContent = '回测失败';
      error('报警回测失败：' + caught.message);
    } finally {
      backtestBusy = false;
      button.disabled = false;
      button.classList.remove('is-saving');
      button.removeAttribute('aria-busy');
      button.textContent = '回测 2 周';
    }
  }

  function metrics(data) {
    const target = $('alerts-metrics');
    if (!target) return;
    const watchScope = data.watch_scope_label || ('前 ' + (data.thresholds.top_symbols || 50));
    const watchExceptions = Math.max(0, Number(data.watch_exception_count) || 0);
    const watchCount = data.monitor.length + ' / ' + watchScope + (watchExceptions ? ' + ' + watchExceptions + ' 例外' : '');
    const cells = [
      ['监控币对', watchCount, ''],
      ['预警总数', data.alert_total, ''],
      ['激进信号', data.aggressive_total, 'buy'],
      ['稳健信号', data.steady_total, 'buy'],
      ['交易所刷单', data.value_area_total, 'buy'],
      ['预警窗口', data.thresholds.window_minutes + ' 分钟', ''],
      ['安静期 / 确认窗口', data.thresholds.quiet_minutes + ' 分 / ' + data.thresholds.confirm_minutes + ' 分', '']
    ];
    target.innerHTML = cells.map(cell => '<div class="info-metric"><div class="label">' + escape(cell[0]) + '</div><div class="number ' + cell[2] + '">' + escape(String(cell[1])) + '</div></div>').join('');
  }

  function monitorRows(rows) {
    const target = $('alerts-monitor-rows');
    if (!target) return;
    if (!rows.length) { target.innerHTML = '<tr><td colspan="9">等待监控数据</td></tr>'; return; }
    target.innerHTML = rows.map(row => '<tr' + (row.state === 'idle' ? '' : ' class="alerts-row-active"') + '>' +
      '<td>' + escape(row.rank || '例外') + '</td><td>' + bubbleLink(row.symbol) + '</td>' +
      '<td>' + money(row.quote_volume_usd) + '</td><td>' + money(row.threshold_usd) + '</td>' +
      '<td>' + escape(row.window_minutes || '—') + ' 分钟</td>' +
      '<td' + (row.long_usd >= row.threshold_usd ? ' class="buy"' : '') + '>' + money(row.long_usd) + (row.long_count ? '<span class="muted"> · ' + row.long_count + ' 笔</span>' : '') + '</td>' +
      '<td' + (row.short_usd >= row.threshold_usd ? ' class="sell"' : '') + '>' + money(row.short_usd) + (row.short_count ? '<span class="muted"> · ' + row.short_count + ' 笔</span>' : '') + '</td>' +
      '<td class="' + stateClass(row.state) + '">' + escape(monitorStates[row.state] || row.state) + (row.active_side ? '<span class="muted"> · ' + escape(liqLabel(row.active_side)) + '</span>' : '') + '</td>' +
      '<td>' + when(row.quiet_until) + '</td></tr>').join('');
  }

  function signalCells(signal) {
    const valueArea = signal.kind === 'value_area';
    const shadow = valueArea && signal.value_area_shadow;
    const shadowLabel = { watch: '越界观察', continuation: '确认延续', reentry: '确认收回', mean_reversion: '回归价值区' }[shadow];
    const detail = valueArea
      ? escape(String(signal.boundary || '').toUpperCase()) + ' ' + price(signal.boundary_price) + ' · ' + (shadow ? escape(shadowLabel || '影子验证') : signal.position_effect === 'close' ? '只平反向仓' : '平反向仓后开仓') + ' · VAL ' + price(signal.val) + ' / VAH ' + price(signal.vah)
      : signal.kind === 'steady'
        ? '反向爆仓 ' + money(signal.opposite_usd) + ' · ' + (signal.opposite_count || 0) + ' 笔 · ' + span(signal.opposite_elapsed_seconds)
        : '安静 ' + span(signal.quiet_elapsed_seconds) + ' · 顺延 ' + (signal.follow_ups || 0) + ' 次';
    const label = valueArea ? '交易所刷单' : signal.kind === 'steady' ? '稳健' : '激进';
    const valueDirection = shadow ? shadow === 'watch' ? '待确认' : signal.side === 'long' ? '看多' : '看空'
      : signal.side === 'long' ? 'VAL 买入' + (signal.position_effect === 'close' ? ' / 平空' : '') : 'VAH 卖出' + (signal.position_effect === 'close' ? ' / 平多' : '');
    return '<td>' + when(signal.created_at) + '</td><td>' + bubbleLink(signal.symbol) + '</td>' +
      '<td class="' + (valueArea ? (signal.side === 'short' ? 'sell' : 'buy') : signal.kind === 'steady' ? 'buy' : 'warning') + '">' + recordTypeLabel(signal, label) + '</td>' +
      '<td' + directionClass(signal.side, historicalGammaIgnored(signal)) + '>' + escape(valueArea ? valueDirection : directionLabel(signal.side, historicalGammaIgnored(signal))) + (valueArea ? '' : '<span class="muted"> · ' + escape(liqLabel(signal.liquidation_side)) + '</span>') + '</td>' +
      '<td>' + money(signal.alert_notional_usd) + '<span class="muted"> / ' + money(signal.threshold_usd) + '</span></td>' +
      '<td>' + detail + radarFilterStatus(signal) + '</td><td>' + price(signal.reference_price) + '</td><td>' + (shadow ? '—' : triggerLink(signal.kind, signal.id, signal.symbol, signal.side, signal.reference_price, valueArea && signal.position_effect !== 'close')) + '</td><td>' + (shadow ? '—' : notifyLink(signal.kind, signal.id)) + '</td>' +
      '<td>' + escape(shadow ? '影子记录' : notifyLabels[signal.notify_status] || signal.notify_status || '未记录') + (signal.notify_error ? '<span class="muted" title="' + escape(signal.notify_error) + '"> ⓘ</span>' : '') + '</td>';
  }

  function alertCells(row) {
    const detail = escape(row.event_count || 0) + ' 笔 · 顺延 ' + escape(row.follow_ups || 0) + ' 次 · ' +
      '<span class="' + stateClass(row.status) + '">' + escape(cycleStates[row.status] || row.status) + '</span>' +
      (row.quiet_until ? '<span class="muted">安静至 ' + when(row.quiet_until) + '</span>' : '');
    return '<td>' + when(row.triggered_at) + '</td><td>' + bubbleLink(row.symbol) + '</td>' +
      '<td class="warning">' + recordTypeLabel(row, '预警') + '</td>' +
      '<td' + directionClass(row.trade_side, historicalGammaIgnored(row)) + '>' + escape(directionLabel(row.trade_side, historicalGammaIgnored(row))) + '<span class="muted"> · ' + escape(liqLabel(row.side)) + '</span></td>' +
      '<td>' + money(row.notional_usd) + '<span class="muted"> / ' + money(row.threshold_usd) + '</span></td>' +
      '<td>' + detail + radarFilterStatus(row) + '</td><td>' + price(row.reference_price) + '</td><td>' + triggerLink('alert', row.id, row.symbol, row.trade_side, row.reference_price) + '</td><td>' + notifyLink('alert', row.id) + '</td><td>' + escape(notifyLabels[row.notify_status] || row.notify_status || '未记录') + (row.notify_error ? '<span class="muted" title="' + escape(row.notify_error) + '"> ⓘ</span>' : '') + '</td>';
  }

  function timelineRows(rows) {
    const target = $('alerts-history-rows');
    if (!rows.length) { target.innerHTML = '<tr><td colspan="10">尚无历史记录</td></tr>'; return; }
    target.innerHTML = rows.map(row => '<tr>' + (row.type === 'alert' ? alertCells(row.alert) : signalCells(row.signal)) + '</tr>').join('');
  }

  function renderGammaStatus(gamma) {
    const target = $('alerts-gamma-status');
    if (!target) return;
    if (!gamma || !gamma.anchor_symbol) {
      target.textContent = '各币对使用自身 Gamma · 筛选币对可查看数据状态';
      return;
    }
    const value = gammaValue(gamma);
    const valueText = value === null ? '值不可用' : value.toFixed(6);
    let text = gamma.anchor_symbol + ' Gamma：' + valueText;
    if (gamma.state === 'stale') text += ' · 数据已过期，按无 Gamma 数据处理';
    else if (gamma.ignored) text += ' · 负 Gamma，按下单设置处理';
    else if (value === null || (gamma.state !== 'ok' && gamma.state !== 'partial')) text += ' · 按无 Gamma 数据处理';
    target.textContent = text;
  }

  function renderSettings(settings) {
    if (!settings) return;
    const chat = $('alerts-chat');
    if (chat && document.activeElement !== chat) chat.value = settings.telegram_chat_id || '';
    if (!settingsLoaded && $('alerts-enabled')) {
      $('alerts-enabled').checked = !!settings.telegram_enabled;
      $('alerts-notify-alerts').checked = !!settings.notify_alerts;
      $('alerts-notify-aggressive').checked = !!settings.notify_aggressive;
      $('alerts-notify-steady').checked = !!settings.notify_steady;
      $('alerts-extra-btc').checked = !!settings.notify_extra_btc;
      $('alerts-notify-value-area').checked = settings.notify_value_area !== false;
      settingsLoaded = true;
    }
    renderOrderSignalSettings(settings);
    const source = ({ database: '数据库', environment: '环境变量', unset: '未设置' })[settings.token_source] || settings.token_source;
    const tokenState = $('alerts-token-state');
    if (tokenState) tokenState.textContent = 'Token：' + (settings.has_token ? settings.token_mask : '未配置') + ' · 来源 ' + source + ' · 保持留空即沿用现有 Token' + (settings.updated_at ? ' · 更新 ' + when(settings.updated_at) : '');
  }

  function renderOrderSignalSummary() {
    if (!$('alerts-order-alert-close') || !$('alerts-order-alert') || !$('alerts-order-aggressive-close') || !$('alerts-order-aggressive') || !$('alerts-order-steady-close') || !$('alerts-order-steady') || !$('alerts-order-value-area-close') || !$('alerts-order-value-area')) return;
    const selected = [
      [$('alerts-order-alert-close').checked, '预警平仓'],
      [$('alerts-order-alert').checked, '预警开仓'],
      [$('alerts-order-aggressive-close').checked, '激进平仓'],
      [$('alerts-order-aggressive').checked, '激进开仓'],
      [$('alerts-order-steady-close').checked, '稳健平仓'],
      [$('alerts-order-steady').checked, '稳健开仓'],
      [$('alerts-order-value-area-close').checked, '交易所刷单平仓'],
      [$('alerts-order-value-area').checked, '交易所刷单开仓']
    ].filter(item => item[0]).map(item => item[1]);
    $('alerts-order-signal-summary').textContent = selected.length ? '已开启：' + selected.join('、') : '当前不自动发送下单信号';
  }

  function renderOrderSignalSettings(settings) {
    if (!settings || !$('alerts-order-alert')) return;
    if (!orderSignalSettingsLoaded) {
      $('alerts-order-alert-close').checked = !!settings.order_alerts_close;
      $('alerts-order-alert').checked = !!settings.order_alerts;
      $('alerts-order-aggressive-close').checked = !!settings.order_aggressive_close;
      $('alerts-order-aggressive').checked = !!settings.order_aggressive;
      $('alerts-order-steady-close').checked = !!settings.order_steady_close;
      $('alerts-order-steady').checked = !!settings.order_steady;
      $('alerts-order-value-area-close').checked = settings.order_value_area_close !== false;
      $('alerts-order-value-area').checked = settings.order_value_area !== false;
      orderSignalSettingsLoaded = true;
    }
    renderOrderSignalSummary();
  }

  function renderNotifyStatus(notifications) {
    const target = $('alerts-notify-status');
    if (!notifications || !target) return;
    const parts = [notifications.enabled ? '推送已启用' : '推送已关闭', notifications.configured ? '凭据就绪' : '缺少 Token 或 Chat ID'];
    parts.push('队列 ' + (notifications.queue_depth || 0), '已发送 ' + (notifications.sent || 0), '已抑制 ' + (notifications.suppressed || 0));
    if (notifications.extra_btc_active) parts.push('BTCUSDT 仅通知');
    if (notifications.failed) parts.push('失败 ' + notifications.failed);
    if (notifications.last_error) parts.push('最近错误：' + notifications.last_error);
    if (notifications.last_success_at) parts.push('最近成功 ' + when(notifications.last_success_at));
    target.textContent = parts.join(' · ');
  }

  function renderWebhookStatus(webhook) {
    if (!webhook) return;
    // Keep the overview refresh usable while a reverse proxy or a rolling
    // upgrade briefly serves an older alerts.html without the optional
    // webhook status element.
    const status = $('alerts-webhook-status');
    if (!status) return;
    const age = Number(webhook.oldest_task_age_seconds || 0);
    const queueWait = Number(webhook.last_queue_wait_ms || 0);
    const sendLatency = Number(webhook.last_send_latency_ms || 0);
    const parts = [webhook.configured ? '已配置' : '未配置', '队列 ' + (webhook.queue_depth || 0), '最老任务 ' + age.toFixed(1) + ' 秒', '最近排队 ' + queueWait + ' ms', '最近发送 ' + sendLatency + ' ms', '已发送 ' + (webhook.sent || 0), '已过期 ' + (webhook.expired || 0)];
    if (webhook.failed) parts.push('失败 ' + webhook.failed);
    if (webhook.last_error) parts.push('最近错误：' + webhook.last_error);
    status.textContent = parts.join(' · ');
  }

  function renderUSMarketOpenBlockLabel(now = new Date()) {
    const label = $('alerts-block-open-2130-2230-label');
    if (!label) return;
    let daylight = false;
    try {
      const parts = new Intl.DateTimeFormat('en-US', { timeZone: 'America/New_York', timeZoneName: 'short' }).formatToParts(now);
      const zone = parts.find(part => part.type === 'timeZoneName');
      daylight = !!zone && zone.value.includes('DT');
    } catch (_) {
      // Keep the summer-time markup fallback if the browser lacks IANA zones.
      return;
    }
    label.textContent = daylight ? '21:30–22:30' : '22:30–23:30';
  }

  function renderStrategySettings(settings) {
    if (!settings) return;
    renderUSMarketOpenBlockLabel();
    const fields = [['alerts-threshold-btc', settings.btc_usd], ['alerts-threshold-eth', settings.eth_usd], ['alerts-threshold-other', settings.other_usd], ['alerts-window-minutes', settings.window_minutes], ['alerts-vwap-range-hours', settings.vwap_range_hours], ['alerts-vwap-min-drawdown', settings.vwap_min_drawdown_pct], ['alerts-vwap-donchian', settings.vwap_donchian_pct]];
    for (const [id, value] of fields) {
      const input = $(id);
      if (input && document.activeElement !== input && Number.isFinite(Number(value))) input.value = value;
    }
    const vwapFilter = $('alerts-vwap-filter');
    const donchianFilter = $('alerts-donchian-filter');
    const valueAreaFilter = $('alerts-value-area-filter');
    if (vwapFilter && document.activeElement !== vwapFilter) vwapFilter.checked = settings.vwap_filter_enabled !== false;
    if (donchianFilter && document.activeElement !== donchianFilter) donchianFilter.checked = settings.donchian_filter_enabled !== false;
    if (valueAreaFilter && document.activeElement !== valueAreaFilter) valueAreaFilter.checked = settings.value_area_filter_enabled !== false;
    const blockOpen0800 = $('alerts-block-open-0800-0900');
    const blockOpen1600 = $('alerts-block-open-1600-1700');
    const blockOpen2130 = $('alerts-block-open-2130-2230');
    if (blockOpen0800 && document.activeElement !== blockOpen0800) blockOpen0800.checked = settings.block_open_0800_0900 !== false;
    if (blockOpen1600 && document.activeElement !== blockOpen1600) blockOpen1600.checked = settings.block_open_1600_1700 !== false;
    if (blockOpen2130 && document.activeElement !== blockOpen2130) blockOpen2130.checked = settings.block_open_2130_2230 !== false;
    const valueAreaStart = $('alerts-value-area-start');
    const valueAreaEnd = $('alerts-value-area-end');
    if (valueAreaStart && document.activeElement !== valueAreaStart) valueAreaStart.value = minuteText(settings.value_area_start_minute);
    if (valueAreaEnd && document.activeElement !== valueAreaEnd) valueAreaEnd.value = minuteText(settings.value_area_end_minute);
    const monitorWindow = $('alerts-monitor-window');
    if (monitorWindow) monitorWindow.textContent = settings.window_minutes || 10;
    const subtitle = $('alerts-subtitle');
    if (subtitle) subtitle.textContent = '成交额' + (alertWatchScopeLabel || ('前 ' + (settings.top_symbols || 50))) + ' 币对 · ' + (settings.window_minutes || 10) + ' 分钟爆仓预警 · 激进 / 稳健 / 交易所刷单下单信号';
    if (!strategyLoaded) strategyLoaded = true;
  }

  async function loadOverview() {
    if (overviewBusy) return;
    overviewBusy = true;
    try {
      const response = await fetch(base + 'api/v1/alerts' + (page === 'alerts-notifications' ? '?view=notifications' : ''), { cache: 'no-store', credentials: 'same-origin' });
      if (response.status === 401) { location.assign(base); return; }
      const packet = await readJSON(response);
      if (!response.ok) throw new Error(packet.detail || 'HTTP ' + response.status);
      const data = packet.data;
      clearError();
      if (page === 'alerts-notifications') {
        renderSettings(packet.settings);
        renderNotifyStatus(data.notifications);
        renderWebhookStatus(data.webhook);
        return;
      }
      alertWatchScopeLabel = data.watch_scope_label || '';
      metrics(data);
      monitorRows(data.monitor);
      renderStrategySettings(data.thresholds);
      if (!$('alerts-symbol')?.value.trim()) renderGammaStatus(data.gamma);
      const method = $('alerts-method');
      if (method) method.textContent = data.method;
      const states = data.monitor.filter(row => row.state !== 'idle').length;
      const monitorStatus = $('alerts-monitor-status');
      if (monitorStatus) monitorStatus.textContent = ({ waiting_watch_list: '等待成交额排行', stale: '成交额排名已过期', watch_error: '成交额排名刷新失败，保留当前监控' })[data.state] || ('已加载 ' + data.monitor.length + ' 个币对 · ' + states + ' 个处于预警流程 · 每 5 秒更新');
      const monitorNote = $('alerts-monitor-note');
      if (monitorNote) monitorNote.textContent = '排名更新 ' + when(data.watch_updated_at) + (data.watch_error ? ' · 最近刷新失败：' + data.watch_error : '') + ' · 预警与信号自 ' + when(data.available_from) + ' 起可查询';
      renderSettings(packet.settings);
      renderNotifyStatus(data.notifications);
      renderWebhookStatus(data.webhook);
    } catch (caught) {
      error('报警更新失败：' + caught.message);
      const monitorStatus = $('alerts-monitor-status');
      if (monitorStatus) monitorStatus.textContent = '更新失败 · 保留上次数据';
    } finally {
      overviewBusy = false;
    }
  }


  async function loadHistory(cursor, page, replay = historyReplayed) {
    historySequence++;
    const current = historySequence;
    historyBusy = true;
    const notification = $('alerts-notification-filter').value;
    const params = new URLSearchParams({ symbol: $('alerts-symbol').value.trim(), kind: $('alerts-kind').value, filter: $('alerts-filter').value, notification });
    if (cursor) params.set('cursor', cursor);
    if (replay && !notification) params.set('replay', '1');
    else params.set('stored', '1');
    $('alerts-history-status').textContent = '正在读取…';
    $('alerts-prev').disabled = true;
    $('alerts-next').disabled = true;
    try {
      const response = await fetch(base + 'api/v1/alerts/timeline?' + params, { cache: 'no-store', credentials: 'same-origin' });
      if (response.status === 401) { location.assign(base); return; }
      const packet = await readJSON(response);
      if (!response.ok) throw new Error(packet.detail || 'HTTP ' + response.status);
      if (current !== historySequence) return;
      historyRows = packet.rows || [];
      historyReplayed = !!packet.replayed;
      renderGammaStatus(packet.gamma);
      historyPage = page;
      historyNextCursor = packet.next_cursor || '';
      timelineRows(historyRows);
      const sourceLabel = packet.replayed ? '过去 7 天按当前参数重算 · ' : '';
      $('alerts-history-status').textContent = sourceLabel + '预警 ' + packet.alert_count + ' · 激进 ' + packet.aggressive_count + ' · 稳健 ' + packet.steady_count + ' · 交易所刷单 ' + packet.value_area_count + ' · 共 ' + packet.total_count + ' 条';
      $('alerts-count').textContent = '第 ' + (historyPage + 1) + ' 页 · 本页 ' + historyRows.length + ' 条';
      $('alerts-prev').disabled = historyPage === 0;
      $('alerts-next').disabled = !historyNextCursor;
      clearError();
    } catch (caught) {
      if (current !== historySequence) return;
      error('预警与信号历史读取失败：' + caught.message);
      $('alerts-history-status').textContent = '读取失败';
    } finally {
      if (current === historySequence) historyBusy = false;
    }
  }

  function settingsBody() {
    const body = {
      telegram_enabled: $('alerts-enabled').checked,
      notify_alerts: $('alerts-notify-alerts').checked,
      notify_aggressive: $('alerts-notify-aggressive').checked,
      notify_steady: $('alerts-notify-steady').checked,
      notify_extra_btc: $('alerts-extra-btc').checked,
      notify_value_area: $('alerts-notify-value-area').checked,
      telegram_chat_id: $('alerts-chat').value.trim()
    };
    if ($('alerts-order-alert')) Object.assign(body, orderSignalSettingsBody());
    const token = $('alerts-token').value.trim();
    if (token) body.telegram_token = token;
    return body;
  }

  function strategySettingsBody() {
    return {
      btc_usd: Number($('alerts-threshold-btc').value),
      eth_usd: Number($('alerts-threshold-eth').value),
      other_usd: Number($('alerts-threshold-other').value),
      window_minutes: Number($('alerts-window-minutes').value),
      vwap_range_hours: Number($('alerts-vwap-range-hours').value),
      vwap_min_drawdown_pct: Number($('alerts-vwap-min-drawdown').value),
      vwap_donchian_pct: Number($('alerts-vwap-donchian').value),
      vwap_filter_enabled: $('alerts-vwap-filter').checked,
      donchian_filter_enabled: $('alerts-donchian-filter').checked,
      value_area_filter_enabled: $('alerts-value-area-filter').checked,
      block_open_0800_0900: $('alerts-block-open-0800-0900').checked,
      block_open_1600_1700: $('alerts-block-open-1600-1700').checked,
      block_open_2130_2230: $('alerts-block-open-2130-2230').checked,
      value_area_start_minute: parseMinuteText($('alerts-value-area-start').value),
      value_area_end_minute: parseMinuteText($('alerts-value-area-end').value, true)
    };
  }

  function orderSignalSettingsBody() {
    return {
      order_alerts: $('alerts-order-alert').checked,
      order_aggressive: $('alerts-order-aggressive').checked,
      order_steady: $('alerts-order-steady').checked,
      order_value_area: $('alerts-order-value-area').checked,
      order_alerts_close: $('alerts-order-alert-close').checked,
      order_aggressive_close: $('alerts-order-aggressive-close').checked,
      order_steady_close: $('alerts-order-steady-close').checked,
      order_value_area_close: $('alerts-order-value-area-close').checked
    };
  }

  async function saveStrategySettings(event, automatic = false) {
    if (event) event.preventDefault();
    if (automatic && !strategyLoaded) return;
    if (strategySaveBusy) {
      strategySavePending = true;
      strategySavePendingAuto = strategySavePendingAuto || automatic;
      return;
    }
    strategySaveBusy = true;
    const strategySaveButton = $('alerts-strategy-save');
    strategySaveButton.disabled = true;
    strategySaveButton.classList.add('is-saving');
    strategySaveButton.setAttribute('aria-busy', 'true');
    $('alerts-strategy-status').textContent = automatic ? '正在自动保存报警参数…' : '正在保存报警参数…';
    try {
      const response = await fetch(base + 'api/v1/alerts/strategy-settings', { method: 'POST', cache: 'no-store', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(strategySettingsBody()) });
      const packet = await readJSON(response);
      if (!response.ok) throw new Error(packet.detail || 'HTTP ' + response.status);
      renderStrategySettings(packet);
      $('alerts-strategy-status').textContent = automatic ? '报警参数已自动保存并立即生效' : '报警参数已保存并立即生效';
      clearError();
      loadOverview();
    } catch (caught) {
      error('保存报警参数失败：' + caught.message);
      $('alerts-strategy-status').textContent = '保存失败';
    } finally {
      strategySaveBusy = false;
      strategySaveButton.disabled = false;
      strategySaveButton.classList.remove('is-saving');
      strategySaveButton.removeAttribute('aria-busy');
      if (strategySavePending) {
        const pendingAutomatic = strategySavePendingAuto;
        strategySavePending = false;
        strategySavePendingAuto = false;
        void saveStrategySettings(null, pendingAutomatic);
      } else if (strategyRecalculatePending) {
        strategyRecalculatePending = false;
        void recalculateSignals();
      }
    }
  }

  async function recalculateSignals() {
    if (strategySaveBusy) {
      strategyRecalculatePending = true;
      $('alerts-strategy-status').textContent = '等待报警参数保存完成后重算…';
      return;
    }
    if (signalRecalculateBusy) return;
    const button = $('alerts-signal-recalculate');
    signalRecalculateBusy = true;
    button.disabled = true;
    button.classList.add('is-saving');
    button.setAttribute('aria-busy', 'true');
    startSignalProgress();
    $('alerts-strategy-status').textContent = '正在重算过去 7 天信号…';
    try {
      const response = await fetch(base + 'api/v1/alerts/recalculate', { method: 'POST', cache: 'no-store', credentials: 'same-origin' });
      const packet = await readJSON(response);
      if (!response.ok) throw new Error(packet.detail || 'HTTP ' + response.status);
      const recalculatedAt = packet.recalculated_at || new Date().toISOString();
      try { localStorage.setItem(SIGNAL_RECALCULATE_STORAGE, recalculatedAt); } catch (_) { /* private mode still refreshes this page */ }
      const symbols = Number(packet.symbol_count) || 0;
      const alerts = Number(packet.alert_count) || 0;
      const signals = Number(packet.signal_count) || 0;
      $('alerts-strategy-status').textContent = '过去 7 天已重算 · ' + symbols + ' 个币对 · 预警 ' + alerts + ' · 信号 ' + signals;
      finishSignalProgress(true);
      clearError();
      loadOverview();
      if ($('alerts-history-rows')) {
        historyCursors = [''];
        void loadHistory('', 0, true);
      }
    } catch (caught) {
      error('信号重算失败：' + caught.message);
      finishSignalProgress(false);
      $('alerts-strategy-status').textContent = '信号重算失败';
    } finally {
      signalRecalculateBusy = false;
      button.disabled = false;
      button.classList.remove('is-saving');
      button.removeAttribute('aria-busy');
      button.textContent = '信号重算';
    }
  }

  async function saveOrderSignalSettings(event) {
    event.preventDefault();
    if (orderSignalSaveBusy) return;
    const button = $('alerts-order-signal-save');
    const original = button.textContent;
    orderSignalSaveBusy = true;
    button.disabled = true;
    button.classList.add('is-saving');
    button.setAttribute('aria-busy', 'true');
    button.textContent = '保存中…';
    $('alerts-order-signal-status').textContent = '正在保存下单信号设置…';
    try {
      const response = await fetch(base + 'api/v1/alerts/order-settings', { method: 'POST', cache: 'no-store', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(orderSignalSettingsBody()) });
      const packet = await readJSON(response);
      if (!response.ok) throw new Error(packet.detail || 'HTTP ' + response.status);
      renderOrderSignalSettings(packet);
      $('alerts-order-signal-status').textContent = '下单信号设置已保存并立即生效';
      showToast('策略开关已保存并立即生效');
      clearError();
    } catch (caught) {
      error('保存下单信号设置失败：' + caught.message);
      $('alerts-order-signal-status').textContent = '保存失败';
      showToast('保存策略开关失败：' + caught.message, 'error', 4200);
    } finally {
      orderSignalSaveBusy = false;
      button.disabled = false;
      button.classList.remove('is-saving');
      button.removeAttribute('aria-busy');
      button.textContent = original;
    }
  }

  async function saveSettings(event) {
    event.preventDefault();
    const button = $('alerts-save');
    button.disabled = true;
    button.classList.add('is-saving');
    button.setAttribute('aria-busy', 'true');
    $('alerts-notify-status').textContent = '正在保存设置…';
    try {
      const response = await fetch(base + 'api/v1/alerts/settings', { method: 'POST', cache: 'no-store', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(settingsBody()) });
      const packet = await readJSON(response);
      if (!response.ok) throw new Error(packet.detail || 'HTTP ' + response.status);
      $('alerts-token').value = '';
      renderSettings(packet);
      $('alerts-notify-status').textContent = '设置已保存';
      clearError();
      loadOverview();
    } catch (caught) {
      error('保存通知设置失败：' + caught.message);
      $('alerts-notify-status').textContent = '保存失败';
    } finally {
      button.disabled = false;
      button.classList.remove('is-saving');
      button.removeAttribute('aria-busy');
    }
  }

  async function testSettings() {
    const button = $('alerts-test');
    button.disabled = true;
    button.classList.add('is-saving');
    button.setAttribute('aria-busy', 'true');
    $('alerts-notify-status').textContent = '正在发送测试消息…';
    try {
      const response = await fetch(base + 'api/v1/alerts/settings/test', { method: 'POST', cache: 'no-store', credentials: 'same-origin' });
      const packet = await readJSON(response);
      if (!response.ok) throw new Error(packet.detail || 'HTTP ' + response.status);
      $('alerts-notify-status').textContent = '测试消息已送达，请在 Telegram 查看';
      clearError();
    } catch (caught) {
      error('Telegram 测试失败：' + caught.message);
      $('alerts-notify-status').textContent = '测试失败';
    } finally {
      button.disabled = false;
      button.classList.remove('is-saving');
      button.removeAttribute('aria-busy');
    }
  }

  async function triggerOrder(button) {
    button.disabled = true;
    button.classList.add('is-saving');
    button.setAttribute('aria-busy', 'true');
    const original = button.textContent;
    button.textContent = '下单中';
    try {
      const response = await fetch(base + 'api/v1/alerts/trigger', { method: 'POST', cache: 'no-store', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ record_type: button.dataset.triggerType, record_id: button.dataset.triggerId }) });
      const packet = await readJSON(response);
      if (!response.ok) throw new Error(packet.detail || 'HTTP ' + response.status);
      button.textContent = original;
      button.disabled = false;
      const exchange = String(packet.target_exchange || '').toLowerCase();
      const exchangeLabel = exchange === 'gate' ? 'Gate' : exchange === 'okx' ? 'OKX' : exchange === 'binance' ? 'Binance' : '配置目标交易所';
      const envLabel = packet.trade_env === 'live' ? '实盘' : '模拟盘';
      const ordersURL = base + 'orders' + (exchange ? '?exchange=' + encodeURIComponent(exchange) : '');
      const actionLabel = packet.manual_add ? '手动加仓信号已发送' : '下单信号已发送';
      success(actionLabel + '到 ' + escape(exchangeLabel) + ' ' + escape(envLabel) + '。订单历史按交易所分开，请刷新对应页面查看。 <a href="' + escape(ordersURL) + '">打开订单历史</a>');
    } catch (caught) {
      button.disabled = false;
      button.textContent = original;
      error('手动下单信号发送失败：' + caught.message);
    } finally {
      button.disabled = false;
      button.classList.remove('is-saving');
      button.removeAttribute('aria-busy');
    }
  }

  async function triggerNotify(button) {
    button.disabled = true;
    button.classList.add('is-saving');
    button.setAttribute('aria-busy', 'true');
    const original = button.textContent;
    button.textContent = '发送中';
    try {
      const response = await fetch(base + 'api/v1/alerts/notify', { method: 'POST', cache: 'no-store', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ record_type: button.dataset.triggerType, record_id: button.dataset.triggerId }) });
      const packet = await readJSON(response);
      if (!response.ok) throw new Error(packet.detail || 'HTTP ' + response.status);
      button.textContent = '已发送';
      clearError();
      setTimeout(() => { button.textContent = original; button.disabled = false; }, 2200);
    } catch (caught) {
      button.disabled = false;
      button.textContent = original;
      error('手动报警发送失败：' + caught.message);
    } finally {
      button.disabled = false;
      button.classList.remove('is-saving');
      button.removeAttribute('aria-busy');
    }
  }

  if (page === 'alerts') {
    loadOverview();
    window.setInterval(() => { if (!document.hidden) loadOverview(); }, 5000);
  }

  if (page === 'alerts-history') {
    $('alerts-kind').addEventListener('change', saveAlertHistoryKind);
    $('alerts-filters').addEventListener('submit', event => { event.preventDefault(); saveAlertHistoryKind(); historyCursors = ['']; loadHistory('', 0, historyReplayed); });
    $('alerts-prev').addEventListener('click', () => { if (historyPage > 0) loadHistory(historyCursors[historyPage - 1], historyPage - 1, historyReplayed); });
    $('alerts-next').addEventListener('click', () => { if (!historyNextCursor) return; historyCursors[historyPage + 1] = historyNextCursor; loadHistory(historyNextCursor, historyPage + 1, historyReplayed); });
    $('alerts-history-rows').addEventListener('click', event => {
      const button = event.target.closest('.alerts-action');
      if (!button) return;
      if (button.dataset.action === 'notify') triggerNotify(button);
      else triggerOrder(button);
    });
    restoreAlertHistoryKind();
    loadHistory('', 0, historyReplayed);
    window.setInterval(() => { if (!document.hidden && historyPage === 0 && !historyBusy) loadHistory('', 0, historyReplayed); }, 5000);
  }

  if (page === 'alerts-backtest') {
    $('alerts-backtest-run').addEventListener('click', runBacktest);
    document.querySelectorAll('.alerts-backtest-sort').forEach(button => button.addEventListener('click', () => sortBacktest(button.dataset.sortKey)));
    loadOverview();
  }

  function setupQuantGlassSettings() {
    const symbol = $('alerts-quantglass-symbol');
    const amount = $('alerts-quantglass-amount');
    const open = $('alerts-quantglass-open');
    const close = $('alerts-quantglass-close');
    const button = $('alerts-quantglass-save');
    const status = $('alerts-quantglass-status');
    const inputs = [symbol, amount, open, close];
    let loaded = false;
    async function update(save) {
      if (save && !amount.reportValidity()) return;
      const request = save ? {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ symbol: symbol.value, notional_usd: amount.value === '' ? 0 : amount.valueAsNumber, open_enabled: open.checked, close_enabled: close.checked })
      } : {};
      button.disabled = true;
      button.classList.add('is-saving');
      button.setAttribute('aria-busy', 'true');
      inputs.forEach(input => { input.disabled = true; });
      status.textContent = save ? '正在保存…' : '正在读取…';
      try {
        const response = await fetch(base + 'api/v1/alerts/quantglass-settings', { ...request, cache: 'no-store', credentials: 'same-origin' });
        const settings = await readJSON(response);
        if (!response.ok) throw new Error(settings.detail || 'HTTP ' + response.status);
        symbol.value = settings.symbol;
        amount.value = settings.notional_usd;
        open.checked = settings.open_enabled;
        close.checked = settings.close_enabled;
        loaded = true;
        status.textContent = save ? '已保存，下一个周期生效' : (open.checked || close.checked ? '已启用' : '未启用');
      } catch (err) {
        status.textContent = (save ? '保存失败：' : '读取失败：') + err.message;
      } finally {
        button.disabled = false;
        button.textContent = loaded ? '保存 QuantGlass' : '重试读取';
        button.classList.remove('is-saving');
        button.removeAttribute('aria-busy');
        inputs.forEach(input => { input.disabled = !loaded; });
      }
    }
    button.addEventListener('click', () => { void update(loaded); });
    void update(false);
  }

  if (page === 'alerts-strategy') {
    $('alerts-strategy-settings').addEventListener('submit', saveStrategySettings);
    ['alerts-threshold-btc', 'alerts-threshold-eth', 'alerts-threshold-other', 'alerts-window-minutes', 'alerts-vwap-range-hours', 'alerts-vwap-min-drawdown', 'alerts-vwap-donchian', 'alerts-value-area-start', 'alerts-value-area-end'].forEach(id => $(id).addEventListener('blur', () => { void saveStrategySettings(null, true); }));
    ['alerts-vwap-filter', 'alerts-donchian-filter', 'alerts-value-area-filter', 'alerts-block-open-0800-0900', 'alerts-block-open-1600-1700', 'alerts-block-open-2130-2230'].forEach(id => $(id).addEventListener('change', () => { void saveStrategySettings(null, true); }));
    $('alerts-signal-recalculate').addEventListener('click', recalculateSignals);
    $('alerts-order-signal-settings').addEventListener('submit', saveOrderSignalSettings);
    setupQuantGlassSettings();
    ['alerts-order-alert-close', 'alerts-order-alert', 'alerts-order-aggressive-close', 'alerts-order-aggressive', 'alerts-order-steady-close', 'alerts-order-steady', 'alerts-order-value-area-close', 'alerts-order-value-area'].forEach(id => $(id).addEventListener('change', renderOrderSignalSummary));
    loadOverview();
  }

  if (page === 'alerts-notifications') {
    $('alerts-settings').addEventListener('submit', saveSettings);
    $('alerts-test').addEventListener('click', testSettings);
    loadOverview();
    window.setInterval(() => { if (!document.hidden) loadOverview(); }, 5000);
  }
})();

