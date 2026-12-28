const { test } = require('node:test');
const assert = require('node:assert/strict');
const B = require('./bubble-chart.js');
const event = (id, at = 1000, price = 100, side = 'long', symbol = 'ETHUSDT') => ({ id: String(id), exchange: 'binance', symbol, event_time: new Date(at).toISOString(), price, position_side: side, notional_usd: 1, quantity: .01 });

test('individual executions stay on their own price/time even when labels collide', () => {
  const fill = {symbol:'ETHUSDT', exchange:'binance', time:100, price:'0.0000312', effect:'open', side:'long', action:'buy', order_id:'shared'};
  const markers = B.fillMarkers([{...fill,id:'1'}, {...fill,id:'1'}, {...fill,id:'2',effect:'add'}, {...fill,id:'3',time:300}], fill.symbol,
    [{...fill, selected:true}]);
  assert.equal(markers.length,3);
  assert.ok(markers.every(m => m.selected));
  assert.equal(B.fillLabel(markers[1]), '加多');
  const layout = zoom => B.fillLayout(markers,[0,1],{start:0,end:400,x:t=>t*zoom},p=>p*1e6,{left:0,right:700,top:0,bottom:200});
  const dense = layout(0.1);
  assert.equal(dense.length,3);
  assert.equal(dense.filter(p => p.label).length,1);
  assert.equal(dense[0].x,10);
  assert.ok(Math.abs(dense[0].py-31.2)<1e-6);
  assert.equal(layout(2).filter(p=>p.label).length,2);
  assert.match(dense[0].label.text,/0\.0000312/);
});

test('inclusive range measurement is direction independent and exposes missing candles', () => {
  const candles = [0,1,2].map(i=>({time:new Date(i*60000).toISOString(),low:3000+i,high:3148+i}));
  const r = B.measureCandles(candles,0,120000,60000);
  assert.deepEqual(r,B.measureCandles(candles,120000,0,60000));
  assert.equal(r.rise,5);
  assert.equal(r.fall.toFixed(2),'-4.76');
  assert.equal(r.count,3);
  assert.equal(r.span,180000);
  assert.equal(r.gap,false);
  assert.equal(B.measureCandles([candles[0],candles[2]],0,120000,60000).gap,true);
  assert.equal(B.measureCandles(candles,60000,60000,60000).count,1);
  assert.equal(B.measureCandles([],0,0,60000),null);
});

test('candle range uses 10% padding, flat-price minimum span and valid candles only', () => {
  assert.deepEqual(B.candleRange([{ low: 90, high: 110 }]), [88, 112]);
  const flat = B.candleRange([{ low: 100, high: 100 }]);
  assert.ok(Math.abs(flat[0] - 99.94) < 1e-9 && Math.abs(flat[1] - 100.06) < 1e-9);
  assert.deepEqual(B.candleRange([{ low: NaN, high: 1 }, { low: 0, high: 0 }, { low: 2, high: 1 }]), null);
});

test('session volume accepts only the selected symbol and the current half-open time window', () => {
  const start = Date.parse('2026-12-03T00:00:00Z');
  const reset = Date.parse('2026-12-03T14:30:00Z');
  const profile = {
    symbol: 'ETHUSDT', session_start: new Date(start).toISOString(),
    session_end: new Date(reset).toISOString(), next_reset: new Date(reset).toISOString(),
    state: 'backfilling', total_volume_usd: 400
  };
  assert.equal(B.currentSessionVolume(profile, 'ETHUSDT', start), profile);
  assert.equal(B.currentSessionVolume(profile, 'ETHUSDT', reset - 1), profile);
  assert.equal(B.currentSessionVolume(profile, 'ETHUSDT', start - 1), null);
  assert.equal(B.currentSessionVolume(profile, 'ETHUSDT', reset), null);
  assert.equal(B.currentSessionVolume(profile, 'BTCUSDT', start), null);
  assert.equal(B.currentSessionVolume({ ...profile, next_reset: 'invalid' }, 'ETHUSDT', start), null);
  assert.equal(B.currentSessionVolume(null, 'ETHUSDT', start), null);
});

test('tiny events survive, IDs dedupe, symbols and invalid events cannot leak', () => {
  const original = event('a');
  const values = B.mergeEvents([original], [event('a'), event('b'), event('wrong', 1000, 100, 'short', 'BTCUSDT'), { ...event('bad'), price: 0 }, { ...event('other'), exchange: 'okx' }], 'ETHUSDT');
  assert.deepEqual(values.map(e => e.id), ['a', 'b']);
  assert.deepEqual(B.windowEvents(values, 1000, 1001), values);
  assert.equal(B.windowEvents(values, 0, 1000).length, 0);
});

test('Gate contract symbols normalize to Binance USDT symbols', () => {
  assert.equal(B.normalizeMarketSymbol('BTC_USDT'), 'BTCUSDT');
  assert.equal(B.normalizeMarketSymbol('BTC-USDT-SWAP'), 'BTCUSDT');
  assert.equal(B.normalizeMarketSymbol('gate:ETH_USDT'), 'ETHUSDT');
  assert.equal(B.normalizeMarketSymbol('BTCUSDC'), '');
  assert.equal(B.normalizeMarketSymbol('not-a-symbol'), '');
});

test('trade markers map long and short entry/exit actions and keep the selected row', () => {
  const markers = B.normalizeTradeMarkers([
    { row_key: 'long-row', exchange: 'binance', inst_id: 'BTC_USDT', side: 'long', entry_time: '2026-01-01T00:00:00Z', entry_px: '100', exit_time: '2026-01-01T01:00:00Z', exit_px: '110' },
    { row_key: 'short-row', exchange: 'binance', inst_id: 'BTCUSDT', side: 'short', entry_time: '2026-01-01T02:00:00Z', entry_px: 120, exit_time: '2026-01-01T03:00:00Z', exit_px: 105 }
  ], 'BTCUSDT', 'short-row');
  assert.deepEqual(markers.map(item => [item.row_key, item.phase, item.action, item.selected]), [
    ['long-row', 'entry', 'buy', false],
    ['long-row', 'exit', 'sell', false],
    ['short-row', 'entry', 'sell', true],
    ['short-row', 'exit', 'buy', true]
  ]);
  assert.equal(markers[0].price, 100);
  assert.equal(markers[0].time, Date.parse('2026-01-01T00:00:00Z'));
  assert.equal(markers[0].exchange, 'binance');
});

test('historical TVBot signals keep intent distinct from actual trade points', () => {
  const markers = B.normalizeSignalMarkers([
    { signal_id: 'open-long', target_exchange: 'binance', coinpair: 'BTCUSDT', position_side: 'long', position_effect: 'open', action: 'long', accepted_at: '2026-01-01T00:01:00Z', price: '100', status: 'submitted' },
    { signal_id: 'close-short', target_exchange: 'gate', coinpair: 'BTC_USDT', position_side: 'short', position_effect: 'close', action: 'short', accepted_at: '2026-01-01T00:03:00Z', price: 101, status: 'accepted' },
    { signal_id: 'other-symbol', coinpair: 'ETHUSDT', position_side: 'long', accepted_at: '2026-01-01T00:03:00Z', price: 101 },
    { signal_id: 'invalid-price', coinpair: 'BTCUSDT', position_side: 'long', accepted_at: '2026-01-01T00:03:00Z', price: 0 },
    { signal_id: 'invalid-time', coinpair: 'BTCUSDT', position_side: 'long', accepted_at: 'later', price: 101 }
  ], 'BTCUSDT');
  assert.deepEqual(markers.map(item => [item.id, item.phase, item.side, item.operation, item.status]), [
    ['signal:open-long', 'signal', 'long', 'open', 'submitted'],
    ['signal:close-short', 'signal', 'short', 'close', 'accepted']
  ]);
  assert.deepEqual(markers.map(B.tradeMarkerLabel), ['信开多', '信平空']);
  assert.equal(markers[0].actual_order, false);
});

test('Coinglass markers keep all four labels and do not collapse into TVBot markers', () => {
  const rows = [['long', 'open'], ['short', 'open'], ['long', 'close'], ['short', 'close']]
    .map(([side, operation], index) => ({
      signal_id: 'coinglass-' + index, market_strategy: 'quantglass', coinpair: 'ETHUSDT',
      position_side: side, position_effect: operation, accepted_at: '2026-01-01T00:01:00Z', price: 100
    }));
  const markers = B.normalizeSignalMarkers([...rows, { ...rows[0], signal_id: 'tvbot', market_strategy: '' }], 'ETHUSDT');
  const collapsed = B.collapseTradeMarkers(markers, 60000);
  assert.deepEqual(collapsed.map(B.tradeMarkerLabel), ['Coinglass开多', 'Coinglass开空', 'Coinglass平多', 'Coinglass平空', '信开多']);
  assert.deepEqual(B.filterChartMarkers(collapsed, { coinglass_signals: false }).map(B.tradeMarkerLabel), ['信开多']);
  assert.equal(B.filterChartMarkers(collapsed, { tvbot_signals: false }).length, 4);
});

test('stored alert history maps alarms and strategy signals separately from execution', () => {
  const markers = B.normalizeAlertHistoryMarkers([
    { type: 'alert', event_at: '2026-01-01T00:01:00Z', alert: { id: 'alarm-1', symbol: 'BTCUSDT', side: 'long', trade_side: 'long', triggered_at: '2026-01-01T00:01:00Z', reference_price: 100, status: 'aggressive', notional_usd: 1200, event_count: 3 } },
    { type: 'aggressive', event_at: '2026-01-01T00:02:00Z', signal: { id: 'aggressive-1', symbol: 'BTCUSDT', kind: 'aggressive', side: 'short', created_at: '2026-01-01T00:02:00Z', reference_price: 99, alert_notional_usd: 1400, open_allowed: true, notify_status: 'sent' } },
    { type: 'value_area', event_at: '2026-01-01T00:03:00Z', signal: { id: 'value-close', symbol: 'BTCUSDT', kind: 'value_area', side: 'long', position_effect: 'close', created_at: '2026-01-01T00:03:00Z', reference_price: 98, open_allowed: false, close_allowed: true } },
    { type: 'steady', event_at: '2026-01-01T00:03:00Z', signal: { id: 'other-symbol', symbol: 'ETHUSDT', kind: 'steady', side: 'long', created_at: '2026-01-01T00:03:00Z', reference_price: 98 } },
    { type: 'alert', event_at: '2026-01-01T00:03:00Z', alert: { id: 'invalid-price', symbol: 'BTCUSDT', side: 'long', triggered_at: '2026-01-01T00:03:00Z', reference_price: 0 } }
  ], 'BTCUSDT');
  assert.deepEqual(markers.map(item => [item.phase, item.kind, item.side, item.operation]), [
    ['alert', 'alert', 'long', 'open'],
    ['alert_signal', 'aggressive', 'short', 'open'],
    ['alert_signal', 'value_area', 'long', 'close']
  ]);
  assert.deepEqual(markers.map(B.tradeMarkerLabel), ['预警多', '激空', '区平多']);
  assert.ok(markers.every(item => item.actual_order === false));
});

test('chart marker preferences filter each signal and execution group independently', () => {
  const markers = [
    { id: 'tvbot', phase: 'signal' },
    { id: 'warning', phase: 'alert' },
    { id: 'aggressive', phase: 'alert_signal', kind: 'aggressive' },
    { id: 'steady', phase: 'alert_signal', kind: 'steady' },
    { id: 'value-area', phase: 'alert_signal', kind: 'value_area' },
    { id: 'trade', phase: 'entry' }
  ];
  const enabled = {
    tvbot_signals: true,
    warning_signals: true,
    aggressive_signals: true,
    steady_signals: true,
    value_area_signals: true,
    actual_trades: true
  };
  assert.deepEqual(B.filterChartMarkers(markers, enabled), markers);
  for (const [key, markerId] of [
    ['tvbot_signals', 'tvbot'],
    ['warning_signals', 'warning'],
    ['aggressive_signals', 'aggressive'],
    ['steady_signals', 'steady'],
    ['value_area_signals', 'value-area'],
    ['actual_trades', 'trade']
  ]) {
    const filtered = B.filterChartMarkers(markers, { ...enabled, [key]: false });
    assert.equal(filtered.some(marker => marker.id === markerId), false, key);
    assert.equal(filtered.length, markers.length - 1, key);
  }
  assert.equal(B.chartSignalPreferenceKey({ phase: 'alert_signal', kind: 'future_kind' }), 'value_area_signals');
});

test('historical signal markers collapse by direction and open/close intent', () => {
  const collapsed = B.collapseTradeMarkers([
    { id: 'open-1', time: 1000, price: 100, side: 'long', phase: 'signal', operation: 'open', status: 'submitted' },
    { id: 'open-2', time: 2000, price: 101, side: 'long', phase: 'signal', operation: 'open', status: 'accepted' },
    { id: 'close-1', time: 3000, price: 102, side: 'long', phase: 'signal', operation: 'close', status: 'accepted' }
  ], 60000);
  assert.deepEqual(collapsed.map(item => [item.phase, item.operation, item.collapsed_count, item.status]), [
    ['signal', 'open', 2, 'mixed'],
    ['signal', 'close', 1, 'accepted']
  ]);
  assert.equal(B.tradeMarkerLabel(collapsed[0]), '信开多');
  assert.equal(collapsed[0].collapsed_count, 2);
  assert.equal(B.tradeMarkerLabel(collapsed[1]), '信平多');
  const placements = B.tradeMarkerPlacements(collapsed, [0, 20000], { start: 0, end: 20000, x: time => time / 20 }, price => 100 - price, { left: 0, right: 1000, top: 0, bottom: 200 });
  assert.equal(placements.markers[0].labelText, '信开多×2');
});

test('unverified trade markers preserve localized take-profit and stop-loss labels', () => {
  const markers = B.normalizeTradeMarkers([
    { row_key: 'tp', inst_id: 'ETHUSDT', side: 'long', entry_operation: 'open', entry_operation_source: 'auto', exit_operation: 'take_profit', exit_operation_source: 'monitor', entry_time: '', entry_px: '', exit_time: '2026-01-01T01:00:00Z', exit_px: 2100 },
    { row_key: 'sl', inst_id: 'ETHUSDT', side: 'short', entry_operation: 'open', entry_operation_source: 'manual', exit_operation: 'stop_loss', exit_operation_source: 'manual', entry_time: '', entry_px: '', exit_time: '2026-01-01T02:00:00Z', exit_px: 2200 }
  ], 'ETHUSDT');
  const layout = B.tradeMarkerPlacements(markers, [1900, 2300], { start: 0, end: Date.parse('2026-01-01T03:00:00Z'), x: () => 150 }, price => (2300 - price) / 2, { left: 0, right: 300, top: 0, bottom: 300 });
  assert.deepEqual(markers.map(item => [item.operation, item.operation_source]), [['take_profit', 'monitor'], ['stop_loss', 'manual']]);
  assert.equal(layout.markers[0].labelText, '止盈多');
  assert.equal(layout.markers[1].labelText, '止损空');
});

test('actual trade markers show position direction and TP or SL reason', () => {
  const markers = B.normalizeTradeMarkers([
    { row_key: 'long-open', inst_id: 'ETHUSDT', side: 'long', entry_time: '2026-01-01T00:00:00Z', entry_px: 2000, entry_ord_id: 'long-open-order' },
    { row_key: 'short-open', inst_id: 'ETHUSDT', side: 'short', entry_time: '2026-01-01T00:30:00Z', entry_px: 2050, entry_ord_id: 'short-open-order' },
    { row_key: 'tp-long', inst_id: 'ETHUSDT', side: 'long', exit_operation: 'take_profit', exit_time: '2026-01-01T01:00:00Z', exit_px: 2100, exit_ord_id: 'tp-long-order' },
    { row_key: 'tp-short', inst_id: 'ETHUSDT', side: 'short', exit_operation: 'take_profit', exit_time: '2026-01-01T02:00:00Z', exit_px: 2200, exit_ord_id: 'tp-short-order' },
    { row_key: 'sl-long', inst_id: 'ETHUSDT', side: 'long', exit_operation: 'stop_loss', exit_time: '2026-01-01T03:00:00Z', exit_px: 2300, exit_ord_id: 'sl-long-order' },
    { row_key: 'sl-short', inst_id: 'ETHUSDT', side: 'short', exit_operation: 'stop_loss', exit_time: '2026-01-01T04:00:00Z', exit_px: 2400, exit_ord_id: 'sl-short-order' },
    { row_key: 'close-long', inst_id: 'ETHUSDT', side: 'long', exit_operation: 'close', exit_time: '2026-01-01T05:00:00Z', exit_px: 2500, exit_ord_id: 'close-long-order' },
    { row_key: 'close-short', inst_id: 'ETHUSDT', side: 'short', exit_operation: 'close', exit_time: '2026-01-01T06:00:00Z', exit_px: 2400, exit_ord_id: 'close-short-order' }
  ], 'ETHUSDT');
  assert.ok(markers.every(marker => marker.actual_order));
  assert.deepEqual(markers.map(B.tradeMarkerLabel), ['Entry Long', 'Entry Short', 'Close Long TP', 'Close Short TP', 'Close Long SL', 'Close Short SL', 'Close Long', 'Close Short']);
});

test('collapsed actual exits keep combined close reasons with their order direction', () => {
  const markers = B.normalizeTradeMarkers([
    { row_key: 'tp', inst_id: 'ETHUSDT', side: 'long', exit_operation: 'take_profit', exit_time: '2026-01-01T01:01:00Z', exit_px: 2100, exit_ord_id: 'tp-order' },
    { row_key: 'sl', inst_id: 'ETHUSDT', side: 'long', exit_operation: 'stop_loss', exit_time: '2026-01-01T01:04:00Z', exit_px: 2090, exit_ord_id: 'sl-order' },
    { row_key: 'close', inst_id: 'ETHUSDT', side: 'long', exit_operation: 'close', exit_time: '2026-01-01T01:04:00Z', exit_px: 2080, exit_ord_id: 'close-order' }
  ], 'ETHUSDT');
  const collapsed = B.collapseTradeMarkers(markers, 5 * 60 * 1000);
  assert.equal(collapsed.length, 1);
  assert.equal(collapsed[0].operation, 'mixed');
  assert.deepEqual(collapsed[0].collapsed_operations, ['take_profit', 'close', 'stop_loss']);
  const layout = B.tradeMarkerPlacements(collapsed, [1900, 2300], { start: 0, end: Date.parse('2026-01-01T02:00:00Z'), x: () => 150 }, () => 100, { left: 0, right: 300, top: 0, bottom: 300 });
  assert.equal(layout.markers[0].labelText, 'Close Long TP/SL/CLOSE×3');
});

test('collapseTradeMarkers shows one opening or closing action per direction and candle', () => {
  const markers = B.normalizeTradeMarkers([
    { row_key: 'long-1', inst_id: 'ETHUSDT', side: 'long', operation_source: 'auto', entry_time: '2026-01-01T00:01:00Z', entry_px: 2000 },
    { row_key: 'long-2', inst_id: 'ETHUSDT', side: 'long', operation_source: 'auto', entry_time: '2026-01-01T00:04:00Z', entry_px: 2002 },
    { row_key: 'short-1', inst_id: 'ETHUSDT', side: 'short', operation_source: 'manual', entry_time: '2026-01-01T00:04:30Z', entry_px: 2001 },
    { row_key: 'long-3', inst_id: 'ETHUSDT', side: 'long', operation_source: 'auto', entry_time: '2026-01-01T00:06:00Z', entry_px: 2003 },
    { row_key: 'long-exit', inst_id: 'ETHUSDT', side: 'long', operation: 'take_profit', operation_source: 'auto', exit_time: '2026-01-01T00:04:00Z', exit_px: 2010 },
    { row_key: 'long-exit-2', inst_id: 'ETHUSDT', side: 'long', operation: 'close', operation_source: 'exchange', exit_time: '2026-01-01T00:04:30Z', exit_px: 2011 },
    { row_key: 'long-exit-3', inst_id: 'ETHUSDT', side: 'long', operation: 'stop_loss', operation_source: 'exchange', exit_time: '2026-01-01T00:04:45Z', exit_px: 2009 }
  ], 'ETHUSDT', 'long-2');
  const collapsed = B.collapseTradeMarkers(markers, 5 * 60 * 1000);
  assert.deepEqual(collapsed.map(item => [item.row_key, item.phase, item.side, item.collapsed_count]), [
    ['long-1', 'entry', 'long', 2],
    ['long-exit', 'exit', 'long', 3],
    ['short-1', 'entry', 'short', 1],
    ['long-3', 'entry', 'long', 1]
  ]);
  assert.equal(collapsed[0].selected, true);
  assert.equal(collapsed[1].operation, 'mixed');
  assert.equal(collapsed[1].operation_source, 'mixed');
  const layout = B.tradeMarkerPlacements([collapsed[1]], [1900, 2300], { start: 0, end: Date.parse('2026-01-01T01:00:00Z'), x: () => 150 }, () => 100, { left: 0, right: 300, top: 0, bottom: 300 });
  assert.equal(layout.markers[0].labelText, '平多×3');
  const shortLayout = B.tradeMarkerPlacements([{ ...collapsed[1], side: 'short' }], [1900, 2300], { start: 0, end: Date.parse('2026-01-01T01:00:00Z'), x: () => 150 }, () => 100, { left: 0, right: 300, top: 0, bottom: 300 });
  assert.equal(shortLayout.markers[0].labelText, '平空×3');
});

test('only the earliest visible value-area long open is kept, without hiding other signals', () => {
  const markers = [
    { id: 'outside-time', time: 500, price: 100, phase: 'alert_signal', kind: 'value_area', side: 'long', operation: 'open' },
    { id: 'first', time: 1100, price: 100, phase: 'alert_signal', kind: 'value_area', side: 'long', operation: 'open', collapsed_count: 2 },
    { id: 'second', time: 1200, price: 101, phase: 'alert_signal', kind: 'value_area', side: 'long', operation: 'open' },
    { id: 'short', time: 1300, price: 100, phase: 'alert_signal', kind: 'value_area', side: 'short', operation: 'open' },
    { id: 'steady', time: 1400, price: 100, phase: 'alert_signal', kind: 'steady', side: 'long', operation: 'open' },
    { id: 'close', time: 1500, price: 100, phase: 'alert_signal', kind: 'value_area', side: 'long', operation: 'close' },
    { id: 'outside-price', time: 1600, price: 120, phase: 'alert_signal', kind: 'value_area', side: 'long', operation: 'open' }
  ];
  const visible = B.keepFirstVisibleValueAreaLongOpen(markers, [90, 110], { start: 1000, end: 2000 });
  assert.deepEqual(visible.map(marker => marker.id), ['outside-time', 'first', 'short', 'steady', 'close', 'outside-price']);
  assert.equal(visible.find(marker => marker.id === 'first').suppressed_count, 1);
  assert.equal(markers[1].suppressed_count, undefined);
});

test('next interval refresh is scheduled after the next timeframe boundary', () => {
  assert.equal(B.nextIntervalRefreshAt(120000, 60000, 1500), 181500);
  assert.equal(B.nextIntervalRefreshAt(120001, 60000, 1500), 181500);
  assert.ok(Number.isNaN(B.nextIntervalRefreshAt(120000, 0)));
});

test('opening markers use direction labels below long and above short candles', () => {
  const firstAt = Date.parse('2026-01-01T00:00:00Z');
  const markers = B.normalizeTradeMarkers([
    { row_key: 'long-entry', inst_id: 'ETHUSDT', side: 'long', entry_time: firstAt, entry_px: 2000, entry_ord_id: 'long-entry-order' },
    { row_key: 'short-entry', inst_id: 'ETHUSDT', side: 'short', entry_time: '2026-01-01T01:00:00Z', entry_px: 2100, entry_ord_id: 'short-entry-order' }
  ], 'ETHUSDT');
  const layout = B.tradeMarkerPlacements(markers, [1900, 2200], { start: 0, end: Date.parse('2026-01-01T02:00:00Z'), x: at => 50 + (at - firstAt) / 3600000 * 100 }, price => (2200 - price) / 2, { left: 0, right: 300, top: 0, bottom: 300 });
  assert.deepEqual(layout.markers.map(item => [item.labelText, item.labelBelow]), [['Entry Long', true], ['Entry Short', false]]);
});

test('collapseTradeMarkers does not merge actual and unverified fills', () => {
  const markers = B.normalizeTradeMarkers([
    { row_key: 'actual-entry', inst_id: 'ETHUSDT', side: 'long', entry_time: '2026-01-01T00:01:00Z', entry_px: 2000, entry_ord_id: 'actual-entry-order' },
    { row_key: 'unverified-entry', inst_id: 'ETHUSDT', side: 'long', entry_time: '2026-01-01T00:02:00Z', entry_px: 2001 }
  ], 'ETHUSDT');
  const collapsed = B.collapseTradeMarkers(markers, 5 * 60 * 1000);
  assert.deepEqual(collapsed.map(marker => [marker.actual_order, marker.collapsed_count, B.tradeMarkerLabel(marker)]), [
    [true, 1, 'Entry Long'],
    [false, 1, '开多']
  ]);
});

test('open position markers keep the entry operation and holding state', () => {
  const markers = B.normalizeTradeMarkers([
    { row_key: 'open-long', inst_id: 'ETHUSDT', side: 'long', entry_operation: 'open', entry_operation_source: 'exchange', open_position: true, entry_time: '2026-01-01T00:00:00Z', entry_px: 2000 }
  ], 'ETHUSDT');
  const layout = B.tradeMarkerPlacements(markers, [1900, 2100], { start: 0, end: Date.parse('2026-01-01T01:00:00Z'), x: () => 150 }, price => (2100 - price) / 2, { left: 0, right: 300, top: 0, bottom: 300 });
  assert.equal(markers.length, 1);
  assert.equal(markers[0].open_position, true);
  assert.equal(layout.markers[0].labelText, '开多');
});

test('tradeMarkerPlacements separates labels that share one candle and price', () => {
  const markers = [
    { id: 'long-entry', time: 1000, price: 100, side: 'long', phase: 'entry' },
    { id: 'short-exit', time: 1000, price: 100, side: 'short', phase: 'exit' },
    { id: 'short-entry', time: 1000, price: 100, side: 'short', phase: 'entry' },
    { id: 'long-exit', time: 1000, price: 100, side: 'long', phase: 'exit' }
  ];
  const layout = B.tradeMarkerPlacements(markers, [90, 110], { start: 0, end: 2000, x: () => 150 }, () => 150, { left: 0, right: 300, top: 0, bottom: 300 });
  assert.equal(layout.visible, 4);
  assert.equal(layout.outside, 0);
  assert.deepEqual(Object.fromEntries(layout.markers.map(item => [item.marker.id, item.labelBelow])), {
    'long-entry': true,
    'short-exit': true,
    'short-entry': false,
    'long-exit': false
  });
  for (let i = 0; i < layout.markers.length; i++) {
    for (let j = i + 1; j < layout.markers.length; j++) {
      const a = layout.markers[i].box;
      const b = layout.markers[j].box;
      assert.ok(a.right <= b.left || b.right <= a.left || a.bottom <= b.top || b.bottom <= a.top, `${layout.markers[i].marker.id} overlaps ${layout.markers[j].marker.id}`);
    }
  }
});

test('trade marker normalization omits incomplete or invalid values without dropping valid points', () => {
  const markers = B.normalizeTradeMarkers([
    { row_key: 'valid', inst_id: 'ETH_USDT', side: 'long', entry_time: '1704067200000', entry_px: '2000', exit_time: '', exit_px: 2100 },
    { row_key: 'bad-time', inst_id: 'ETH_USDT', side: 'long', entry_time: 'later', entry_px: 2000, exit_time: '2026-01-01T00:00:00Z', exit_px: 2100 },
    { row_key: 'zero-time', inst_id: 'ETH_USDT', side: 'long', entry_time: '0001-01-01T00:00:00Z', entry_px: 2000, exit_time: '', exit_px: 2100 },
    { row_key: 'bad-price', inst_id: 'ETH_USDT', side: 'short', entry_time: '2026-01-01T00:00:00Z', entry_px: 0, exit_time: '2026-01-01T01:00:00Z', exit_px: 'bad' },
    { row_key: 'wrong-symbol', inst_id: 'BTC_USDT', side: 'long', entry_time: '2026-01-01T00:00:00Z', entry_px: 1, exit_time: '2026-01-01T01:00:00Z', exit_px: 2 },
    { row_key: 'wrong-side', inst_id: 'ETH_USDT', side: 'buy', entry_time: '2026-01-01T00:00:00Z', entry_px: 1, exit_time: '2026-01-01T01:00:00Z', exit_px: 2 }
  ], 'ETHUSDT');
  assert.deepEqual(markers.map(item => [item.row_key, item.phase]), [['valid', 'entry'], ['bad-time', 'exit']]);
});

test('trade marker normalization identifies order-backed fills per phase', () => {
  const markers = B.normalizeTradeMarkers([
    { row_key: 'actual', inst_id: 'ETH_USDT', side: 'long', entry_time: '2026-01-01T00:00:00Z', entry_px: 2000, entry_ord_id: 'entry-1', exit_time: '2026-01-01T01:00:00Z', exit_px: 2010, exit_ord_id: 'exit-1' },
    { row_key: 'invalid', inst_id: 'ETH_USDT', side: 'short', entry_time: '2026-01-01T02:00:00Z', entry_px: 2020, exit_time: '2026-01-01T03:00:00Z', exit_px: 2015 }
  ], 'ETHUSDT');
  assert.deepEqual(markers.map(item => [item.row_key, item.phase, item.actual_order, item.order_id]), [
    ['actual', 'entry', true, 'entry-1'],
    ['actual', 'exit', true, 'exit-1'],
    ['invalid', 'entry', false, ''],
    ['invalid', 'exit', false, '']
  ]);
});

test('trade markers retain order and fill details for K-line tooltips', () => {
  const markers = B.normalizeTradeMarkers([
    {
      row_key: 'doge-open',
      inst_id: 'DOGE_USDT',
      side: 'long',
      position_effect: 'open',
      entry_time: '2026-10-22T09:38:52Z',
      entry_px: '0.08076',
      ord_id: 'gate-order-1',
      trade_id: 'gate-trade-1',
      fill_sz: '963',
      turnover: '77.77',
      margin: '7.777',
      fee: '-0.0777',
      fee_ccy: 'USDT'
    }
  ], 'DOGEUSDT');
  assert.equal(markers.length, 1);
  assert.equal(markers[0].order_id, 'gate-order-1');
  assert.equal(markers[0].trade_id, 'gate-trade-1');
  assert.equal(markers[0].quantity, '963');
  assert.equal(markers[0].turnover, '77.77');
  assert.equal(markers[0].notional_usdt, '77.77');
  assert.equal(markers[0].margin_usdt, '7.777');
  assert.equal(markers[0].fee, '-0.0777');
});

test('timestamp placements apply independent long-down and short-up offsets', () => {
  const events = [event('long', 2000), event('short', 2000, 100, 'short'), event('edge', 0, 90), event('outside', 1000, 120), event('same', 2000)];
  const result = B.placements(events, [90, 110], { left: 0, right: 100, top: 0, bottom: 100 }, at => at / 40, price => (110 - price) * 5, { long: 20, short: 20 });
  assert.equal(result.points.length, 4);
  assert.equal(result.outside, 1);
  assert.equal(result.points.find(p => p.event.id === 'long').y, 70);
  assert.equal(result.points.find(p => p.event.id === 'short').y, 30);
  const edge = result.points.find(p => p.event.id === 'edge');
  assert.ok(edge.x - edge.radius >= 0 && edge.y + edge.radius <= 100);
  assert.deepEqual(B.hitIndex(result.points)(50, 70).map(e => e.id).sort(), ['long', 'same']);
});

test('time and price grids always divide the visible range into ten equal cells', () => {
  for (const [start, end] of [
    [Date.parse('2026-01-01T00:07:00Z'), Date.parse('2026-01-01T02:00:00Z')],
    [Date.parse('2026-01-01T00:00:00Z'), Date.parse('2026-01-31T00:00:00Z')],
    [1380.87, 1640.86], [0.000012, 0.000013]
  ]) {
    const ticks = B.gridTicks(start, end);
    const step = (end - start) / 10;
    assert.equal(ticks.length, 11);
    assert.equal(ticks[0], start);
    assert.equal(ticks[10], end);
    for (let i = 1; i < ticks.length; i++) {
      assert.ok(Math.abs(ticks[i] - ticks[i - 1] - step) <= Math.max(Math.abs(start), Math.abs(end)) * Number.EPSILON * 2);
    }
  }
  for (const [start, end] of [[2, 1], [1, 1], [NaN, 1], [0, Infinity]]) {
    assert.deepEqual(B.gridTicks(start, end), []);
  }
});

test('capped snapshot supplements more than 5000 events with fixed cutoff, page duplicates dedupe and completed coverage is reused', async () => {
  const all = Array.from({ length: 6003 }, (_, i) => event(i, 1000 + i));
  let merged = B.mergeEvents([], all.slice(-5000), 'ETHUSDT');
  const queries = [], states = [];
  const loader = new B.WindowLoader(async path => {
    const q = new URLSearchParams(path.split('?')[1]); queries.push(q);
    const index = Number(q.get('cursor') || 0);
    return { data: { rows: all.slice(index === 0 ? 0 : index - 1, index + 500), next_cursor: index + 500 < all.length ? String(index + 500) : '' } };
  }, rows => { merged = B.mergeEvents(merged, rows, 'ETHUSDT'); }, state => states.push(state), () => 9000);
  await loader.ensure('ETHUSDT', 1000, 10000);
  assert.equal(merged.length, 6003);
  assert.equal(states.at(-1).status, 'complete');
  assert.equal(states.at(-1).loaded, 6003);
  for (const q of queries) {
    assert.equal(q.get('to'), new Date(9000).toISOString());
    assert.equal(q.get('minimum'), '0'); assert.equal(q.get('limit'), '500');
    assert.equal(q.get('side'), 'all'); assert.equal(q.get('field'), 'notional_usd');
  }
  const count = queries.length;
  await loader.ensure('ETHUSDT', 1000, 10000);
  assert.equal(queries.length, count);
});

test('partial failure keeps rows, waits for retry and never marks incomplete range covered', async () => {
  let fail = true, requests = 0, rows = [];
  const loader = new B.WindowLoader(async path => {
    requests++;
    const q = new URLSearchParams(path.split('?')[1]);
    if (!q.has('cursor')) return { data: { rows: [event('first')], next_cursor: 'second' } };
    if (fail) throw new Error('offline');
    return { data: { rows: [event('last', 2000)], next_cursor: '' } };
  }, page => { rows = B.mergeEvents(rows, page, 'ETHUSDT'); }, () => {}, () => 3000);
  await loader.ensure('ETHUSDT', 0, 3000);
  assert.equal(loader.state.status, 'error'); assert.equal(rows.length, 1);
  await loader.ensure('ETHUSDT', 0, 3000);
  assert.equal(requests, 2);
  fail = false;
  await loader.ensure('ETHUSDT', 0, 3000, true);
  assert.equal(rows.length, 2); assert.equal(loader.state.status, 'complete');
});

test('switch/reset aborts old requests, late responses and states cannot leak into a new symbol', async () => {
  let resolveOld, oldSignal;
  const rows = [], states = [];
  const loader = new B.WindowLoader((path, options) => {
    if (path.includes('ETHUSDT')) { oldSignal = options.signal; return new Promise(resolve => { resolveOld = resolve; }); }
    return Promise.resolve({ data: { rows: [event('btc', 1000, 100, 'long', 'BTCUSDT')] } });
  }, page => rows.push(...page), state => states.push(state), () => 3000);
  const old = loader.ensure('ETHUSDT', 0, 3000);
  loader.reset();
  await loader.ensure('BTCUSDT', 0, 3000);
  resolveOld({ data: { rows: [event('old')], next_cursor: '' } });
  await old;
  assert.equal(oldSignal.aborted, true);
  assert.deepEqual(rows.map(e => e.id), ['btc']);
  assert.ok(states.at(-1).key.startsWith('BTCUSDT'));
});

test('coverage only fetches gaps, concurrent same-window calls share request, cursor cycles fail explicitly', async () => {
  let requests = 0;
  const loader = new B.WindowLoader(async path => {
    requests++;
    const q = new URLSearchParams(path.split('?')[1]);
    assert.equal(q.get('from'), new Date(1000).toISOString());
    assert.equal(q.get('to'), new Date(2000).toISOString());
    return { data: { rows: [], next_cursor: 'loop' } };
  }, () => {}, () => {}, () => 3000);
  loader.cover(0, 1000); loader.cover(2000, 3000);
  await Promise.all([loader.ensure('ETHUSDT', 0, 3000), loader.ensure('ETHUSDT', 0, 3000)]);
  assert.equal(requests, 2);
  assert.equal(loader.state.status, 'error');
  assert.match(loader.state.error, /游标/);
});
