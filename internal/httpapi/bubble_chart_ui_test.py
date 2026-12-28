"""Optional isolated Playwright regression, or live read-only verification with --production."""
import copy
import datetime as dt
import json
import os
import pathlib
import re
import sys
import time
from urllib.parse import parse_qs, urlsplit
from zoneinfo import ZoneInfo

sys.stdout.reconfigure(encoding="utf-8")
if os.getenv("TEMP"):
    sys.path.insert(0, os.path.join(os.environ["TEMP"], "codex-browser-validation-deps"))
from playwright.sync_api import expect, sync_playwright

base = sys.argv[1].rstrip("/")
production = "--production" in sys.argv
signal_preferences_only = "--signal-preferences-only" in sys.argv
session_volume_only = "--session-volume-only" in sys.argv
root = pathlib.Path(__file__).resolve().parents[2]
artifacts = root / "build"
artifacts.mkdir(exist_ok=True)
chart_preference_keys = ["tvbot_signals", "coinglass_signals", "warning_signals", "aggressive_signals", "steady_signals", "value_area_signals", "actual_trades", "up_candles", "down_candles", "long_liquidations", "short_liquidations", "volume_profile", "top_volume_bins", "leverage_10x", "leverage_25x", "leverage_50x", "leverage_100x", "val_line", "vah_line", "model_signals"]
chart_button_keys = [key for key in chart_preference_keys if key not in {"up_candles", "down_candles"}]
intervals = {"1m": 60000, "2m": 120000, "3m": 180000, "5m": 300000, "15m": 900000, "30m": 1800000, "1h": 3600000, "4h": 14400000, "8h": 28800000, "12h": 43200000, "24h": 86400000}
errors, requests, evidence = [], [], []
iso = lambda ms: dt.datetime.fromtimestamp(ms / 1000, dt.timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z")
ms = lambda text: dt.datetime.fromisoformat(text.replace("Z", "+00:00")).timestamp() * 1000

with sync_playwright() as playwright:
    options = {"headless": True}
    chrome = pathlib.Path(r"C:\Program Files\Google\Chrome\Application\chrome.exe")
    if chrome.exists():
        options["executable_path"] = str(chrome)
    browser = playwright.chromium.launch(**options)
    context = browser.new_context(bypass_csp=True, viewport={"width": 1740, "height": 1150}, timezone_id="Asia/Shanghai")
    context.add_init_script("""
      localStorage.setItem('liquidation.interval', '1m');
      localStorage.setItem('liquidation.longOffset', '20');
      localStorage.setItem('liquidation.shortOffset', '20');
      localStorage.setItem('liquidation.chartHeight', '672');
      window.__testIntervals = [];
      window.setInterval = (fn, ms) => { window.__testIntervals.push({fn, ms}); return window.__testIntervals.length; };
      window.__testActiveRequests = 0;
      const originalFetch = window.fetch;
      window.fetch = async (...args) => {
        const requestLabel = String(args[0]);
        if (requestLabel.includes('/api/v1/user/theme') || requestLabel.includes('/tvbot/position-target')) return originalFetch(...args);
        window.__testActiveRequests++;
        try {
          const response = await originalFetch(...args);
          const json = response.json.bind(response);
          response.json = async () => { try { return await json(); } finally { window.__testActiveRequests--; } };
          return response;
        } catch (error) { window.__testActiveRequests--; throw error; }
      };
      // Deterministic SSE delivery; the live pass checks persisted data without a moving window.
      window.EventSource = class {
        constructor(url) { this.listeners = {}; window.__testStream = this; }
        addEventListener(name, fn) { this.listeners[name] = fn; }
        emit(name, value) { this.listeners[name]?.({data: JSON.stringify(value)}); }
      };
    """)
    page = context.new_page()
    page.on("pageerror", lambda error: errors.append(str(error)))
    if production:
        entries = json.loads((root / "pem" / "password.json").read_text(encoding="utf-8"))
        entry = next((e for e in entries if e.get("username") == "admin"), entries[0])
        page.goto(base + "/", wait_until="domcontentloaded")
        page.locator("input[name=username]").fill(entry["username"])
        page.locator("input[name=password]").fill(entry["password"])
        page.get_by_role("button", name="登录", exact=True).click()
        expect(page).to_have_url(re.compile(re.escape(base) + r"/(?:alerts|bubbles)$"))
        if session_volume_only:
            page.goto(base + "/bubbles", wait_until="domcontentloaded")
            expect(page.locator('[data-volume-title]')).to_contain_text("当前时段成交量", timeout=30000)
            page.wait_for_function("() => Boolean(BubbleChart.currentSessionVolume(cache.volume, symbol, Date.now()))", timeout=45000)
            profile = page.evaluate("() => cache.volume")
            now = dt.datetime.fromisoformat(profile["updated_at"])
            china = dt.timezone(dt.timedelta(hours=8))
            day = now.astimezone(china).date()
            boundaries = sorted(
                dt.datetime.combine(day + dt.timedelta(days=offset), clock, zone)
                for offset in (-1, 0, 1)
                for clock, zone in ((dt.time(8), china), (dt.time(9, 30), ZoneInfo("America/New_York")))
            )
            assert dt.datetime.fromisoformat(profile["session_start"]) == max(at for at in boundaries if at <= now)
            assert dt.datetime.fromisoformat(profile["next_reset"]) == min(at for at in boundaries if at > now)
            expect(page.locator("[data-volume-session]")).to_have_text(re.compile(r"\d{2}:\d{2}–.*\d{2}:\d{2}.*"))
            assert not errors, errors
            print(json.dumps({key: profile[key] for key in ("symbol", "session_start", "next_reset", "state", "total_volume_usd", "data_through")}))
            sys.exit(0)
        if not signal_preferences_only:
            page.goto(base + "/tvbot?tab=analysis", wait_until="domcontentloaded")
            pair_link = page.locator('.analysis-symbol-stats-table a.analysis-symbol-link[href*="symbol=BTCUSDT"]').first
            expect(pair_link).to_be_visible(timeout=45000)
            pair_href = pair_link.get_attribute("href")
            with context.expect_page(timeout=15000) as popup_info:
                pair_link.click()
            pair_page = popup_info.value
            pair_page.on("pageerror", lambda error: errors.append(str(error)))
            pair_timeline_page_sizes = []
            pair_page.on("request", lambda request: pair_timeline_page_sizes.append(parse_qs(urlsplit(request.url).query).get("limit", [""])[0]) if urlsplit(request.url).path.endswith("/api/v1/alerts/timeline") else None)
            expect(pair_page).to_have_url(re.compile(re.escape(base) + r"/bubbles\?symbol=BTCUSDT(?:&|$)"))
            pair_page.wait_for_load_state("domcontentloaded")
            pair_page.wait_for_function("() => document.getElementById('chart-context')?.textContent.includes('最近30天历史预警 ') || document.getElementById('api-errors')?.textContent.includes('历史报警信号 ·')", timeout=60000)
            pair_page.wait_for_function("() => historicalAlertView.loaded && !historicalAlertView.loading", timeout=120000)
            pair_popup_status = pair_page.evaluate("""() => ({
              url: location.href,
              context: document.getElementById('chart-context').textContent,
              error: document.getElementById('api-errors').textContent,
              alerts: Number(document.getElementById('market-chart').dataset.alertMarkerCount || 0),
              signals: Number(document.getElementById('market-chart').dataset.alertSignalMarkerCount || 0),
              actual: Number(document.getElementById('market-chart').dataset.tradeMarkerCount || 0),
              historyRows: historicalAlertView.rows.length,
              historyTotal: historicalAlertView.total,
              historyTruncated: historicalAlertView.truncated
            })""")
            assert "最近30天历史预警 " in pair_popup_status["context"], {"href": pair_href, **pair_popup_status}
            assert "历史报警信号 ·" not in pair_popup_status["error"], pair_popup_status
            assert pair_popup_status["url"].startswith(base + "/bubbles?symbol=BTCUSDT"), pair_popup_status
            assert pair_popup_status["historyRows"] <= 100, pair_popup_status
            if pair_popup_status["historyTotal"] > 100:
                assert pair_popup_status["historyRows"] == 100 and pair_popup_status["historyTruncated"], pair_popup_status
            assert pair_timeline_page_sizes and len(pair_timeline_page_sizes) == 1 and set(pair_timeline_page_sizes) == {"100"}, pair_timeline_page_sizes
            evidence.append({"analysis_pair_popup": pair_popup_status})
            pair_page.close()
        page.goto(base + "/bubbles", wait_until="domcontentloaded")
        expect(page.locator("button[data-chart-preference-toggle]").nth(0)).to_be_visible(timeout=30000)
        page.wait_for_function("() => document.getElementById('chart-signal-preference-status')?.textContent.startsWith('设置已同步')", timeout=30000)
        assert page.locator("button[data-chart-preference-toggle]").count() == len(chart_button_keys)
        assert page.locator("#alternate-symbol-shortcuts button[data-symbol]").all_text_contents() == ["SOL", "XRP", "ZEC", "BNB", "HYPE"]
        assert page.locator("#alternate-symbol-shortcuts").evaluate("node => getComputedStyle(node).gridTemplateColumns.split(' ').length") == 3
        if signal_preferences_only:
            preference_button = page.locator('button[data-chart-preference-toggle="coinglass_signals"]')
            original_preference = preference_button.get_attribute("aria-pressed")
            synchronized_page = context.new_page()
            try:
                synchronized_page.goto(base + "/bubbles", wait_until="domcontentloaded")
                synchronized_button = synchronized_page.locator('button[data-chart-preference-toggle="coinglass_signals"]')
                expect(synchronized_button).to_be_visible(timeout=30000)
                synchronized_page.wait_for_function("() => document.getElementById('chart-signal-preference-status')?.textContent.startsWith('设置已同步')", timeout=30000)
                expect(synchronized_button).to_have_attribute("aria-pressed", original_preference)
                preference_button.click()
                toggled_preference = "false" if original_preference == "true" else "true"
                expect(preference_button).to_have_attribute("aria-pressed", toggled_preference)
                expect(preference_button).to_have_attribute("aria-busy", "false", timeout=12000)
                synchronized_page.evaluate("() => syncChartSignalPreferences()")
                expect(synchronized_button).to_have_attribute("aria-pressed", toggled_preference, timeout=12000)
            finally:
                if preference_button.is_visible() and preference_button.get_attribute("aria-pressed") != original_preference:
                    preference_button.click()
                    expect(preference_button).to_have_attribute("aria-pressed", original_preference, timeout=12000)
                    expect(preference_button).to_have_attribute("aria-busy", "false", timeout=12000)
                    synchronized_page.evaluate("() => syncChartSignalPreferences()")
                    expect(synchronized_button).to_have_attribute("aria-pressed", original_preference, timeout=12000)
                synchronized_page.close()
            if errors:
                raise AssertionError({"page_errors": errors})
            print(json.dumps({"production_signal_preferences_ui": "passed", "preference_count": len(chart_button_keys), "shortcuts": ["SOL", "XRP", "ZEC", "BNB", "HYPE"], "cross_page_sync": "passed"}, ensure_ascii=False))
            browser.close()
            sys.exit(0)
        preference_button = page.locator('button[data-chart-preference-toggle="aggressive_signals"]')
        original_preference = preference_button.get_attribute("aria-pressed")
        synchronized_page = context.new_page()
        try:
            synchronized_page.goto(base + "/bubbles", wait_until="domcontentloaded")
            synchronized_button = synchronized_page.locator('button[data-chart-preference-toggle="aggressive_signals"]')
            expect(synchronized_button).to_be_visible(timeout=30000)
            synchronized_page.wait_for_function("() => document.getElementById('chart-signal-preference-status')?.textContent.startsWith('设置已同步')", timeout=30000)
            expect(synchronized_button).to_have_attribute("aria-pressed", original_preference)
            preference_button.click()
            toggled_preference = "false" if original_preference == "true" else "true"
            expect(preference_button).to_have_attribute("aria-pressed", toggled_preference)
            expect(preference_button).to_have_attribute("aria-busy", "false", timeout=12000)
            synchronized_page.evaluate("() => syncChartSignalPreferences()")
            expect(synchronized_button).to_have_attribute("aria-pressed", toggled_preference, timeout=12000)
            preference_button.click()
            expect(preference_button).to_have_attribute("aria-pressed", original_preference)
            expect(preference_button).to_have_attribute("aria-busy", "false", timeout=12000)
            synchronized_page.evaluate("() => syncChartSignalPreferences()")
            expect(synchronized_button).to_have_attribute("aria-pressed", original_preference, timeout=12000)
        finally:
            if preference_button.is_visible() and preference_button.get_attribute("aria-pressed") != original_preference:
                preference_button.click()
                expect(preference_button).to_have_attribute("aria-pressed", original_preference, timeout=12000)
            synchronized_page.close()

    baseline = context.request.get(base + "/api/v1/market?symbol=ETHUSDT&interval=1m").json()
    history_base = context.request.get(base + "/api/v1/liquidations?symbol=ETHUSDT&limit=1").json()
    state = {"fail": False, "history_fail": False, "empty": False, "wall_factor": 1, "datasets": {}, "market_fail_once": set(), "market_history_fail_once": set(), "history_active": 0, "history_max_active": 0, "market_active": 0, "market_max_active": 0, "history_delay_once": True, "backfill_delay_once": True, "chart_preferences": {key: True for key in chart_preference_keys}, "chart_preferences_updated_at": 1, "chart_preferences_fail_next": False, "anchor": int(dt.datetime.now(dt.timezone.utc).timestamp() * 1000)}
    def fill(key, exchange, minutes, price, side, effect, source="", operation="", symbol="ETHUSDT"):
        return {"id": key, "trade_id": key, "order_id": key.split("-")[0], "symbol": symbol, "exchange": exchange,
                "time": state["anchor"] - minutes * 60000, "price": str(price), "quantity": "0.5",
                "effect": effect, "side": side, "source": source, "operation": operation,
                "action": "buy" if (side == "long") == (effect in ("open", "add")) else "sell"}

    history_rows = [
        fill("a-1", "binance", 20, 2490, "long", "open", "auto"),
        fill("a-2", "binance", 20, 2490, "long", "add", "auto"),
        fill("b", "binance", 10, 2498, "long", "reduce", "monitor", "take_profit"),
        fill("c", "gate", 18, 2498, "short", "open", "manual"),
        fill("d", "gate", 8, 2492, "short", "close", "", "stop_loss"),
        fill("e", "binance", 5, 2494, "long", "close"),
        fill("f", "binance", 80, 2490, "long", "open", symbol="BTCUSDT"),
        fill("g", "binance", 40, 2500, "long", "close", symbol="BTCUSDT"),
        fill("h", "okx", 40, 2500, "long", "close", symbol="BTCUSDT"),
        fill("old", "binance", 45*1440, 2490, "long", "open"),
    ]
    signal_rows = [
        {"signal_id": "signal-eth-open-long", "market_strategy": "quantglass", "target_exchange": "binance", "coinpair": "ETHUSDT", "action": "long", "position_effect": "open", "position_side": "long", "accepted_at": iso(state["anchor"] - 30 * intervals["1m"]), "price": "2490", "status": "submitted"},
        {"signal_id": "signal-eth-close-short", "target_exchange": "gate", "coinpair": "ETH_USDT", "action": "short", "position_effect": "close", "position_side": "short", "accepted_at": iso(state["anchor"] - 28 * intervals["1m"]), "price": "2498", "status": "accepted"},
        {"signal_id": "signal-eth-open-short", "target_exchange": "binance", "coinpair": "ETHUSDT", "action": "short", "position_effect": "open", "position_side": "short", "accepted_at": iso(state["anchor"] - 26 * intervals["1m"]), "price": "2496", "status": "partial"},
        {"signal_id": "signal-btc-open-long", "target_exchange": "binance", "coinpair": "BTCUSDT", "action": "long", "position_effect": "open", "position_side": "long", "accepted_at": iso(state["anchor"] - 20 * intervals["1m"]), "price": "2492", "status": "submitted"},
    ]
    alert_timeline_rows = [
        {"type": "alert", "event_at": iso(state["anchor"] - 22 * intervals["1m"]), "alert": {"id": "alert-eth-long", "symbol": "ETHUSDT", "side": "short", "trade_side": "long", "triggered_at": iso(state["anchor"] - 22 * intervals["1m"]), "reference_price": "2491", "status": "watching", "notional_usd": 300000, "threshold_usd": 200000, "event_count": 2}},
        {"type": "aggressive", "event_at": iso(state["anchor"] - 21 * intervals["1m"]), "signal": {"id": "signal-eth-aggressive", "symbol": "ETHUSDT", "kind": "aggressive", "side": "short", "created_at": iso(state["anchor"] - 21 * intervals["1m"]), "reference_price": "2493", "alert_notional_usd": 320000, "filter_applied": True, "open_allowed": True, "notify_status": "sent"}},
        {"type": "steady", "event_at": iso(state["anchor"] - 20 * intervals["1m"]), "signal": {"id": "signal-eth-steady", "symbol": "ETHUSDT", "kind": "steady", "side": "long", "created_at": iso(state["anchor"] - 20 * intervals["1m"]), "reference_price": "2494", "alert_notional_usd": 330000, "open_allowed": True, "notify_status": "sent"}},
        {"type": "value_area", "event_at": iso(state["anchor"] - 19 * intervals["1m"]), "signal": {"id": "signal-eth-value-close", "symbol": "ETHUSDT", "kind": "value_area", "side": "long", "position_effect": "close", "created_at": iso(state["anchor"] - 19 * intervals["1m"]), "reference_price": "2497", "open_allowed": False, "close_allowed": True, "notify_status": "sent"}},
        {"type": "alert", "event_at": iso(state["anchor"] - 18 * intervals["1m"]), "alert": {"id": "alert-btc-long", "symbol": "BTCUSDT", "side": "short", "trade_side": "long", "triggered_at": iso(state["anchor"] - 18 * intervals["1m"]), "reference_price": "2492", "status": "watching"}},
    ]

    def dataset(symbol, interval, before=None):
        duration = intervals[interval]
        end = int(ms(before)) if before else state["anchor"] // duration * duration
        start = end - 120 * duration
        key = (symbol, interval, end)
        if key not in state["datasets"]:
            candles = [{"time": iso(start + i * duration), "open": 2490, "close": 2495 if i % 2 else 2488, "low": 2484.59, "high": 2501.49, "volume_usd": 1000, "patterns": ([{"name": "hammer", "bias": "bullish"}] if i == 20 else []), "complete": True} for i in range(120) if i != 10]
            rows = [{"id": f"{symbol}-{interval}-{end}-{i}", "exchange": "binance", "symbol": symbol, "position_side": "short" if i % 2 else "long", "price": 2490 + i % 5, "quantity": .001, "notional_usd": 2.49, "event_time": iso(start + int(i / 6003 * (119 * duration))), "coverage": "sampled"} for i in range(6003)]
            rows[0]["price"] = 2482.9  # At the padded lower border.
            rows[1]["price"] = 2800  # Counted as outside the price viewport.
            for i in (5999, 6000):
                rows[i].update(event_time=iso(start + 50 * duration + 20000), price=2492, position_side="long")
            rows.sort(key=lambda row: (row["event_time"], row["id"]))
            state["datasets"][key] = (candles, rows)
        return state["datasets"][key]

    def fixture(route):
        parsed = urlsplit(route.request.url)
        query = {k: v[0] for k, v in parse_qs(parsed.query).items()}
        requests.append((parsed.path, query))
        if parsed.path.endswith("/api/v1/user/chart-signal-preferences"):
            if route.request.method == "PATCH":
                if state["chart_preferences_fail_next"]:
                    state["chart_preferences_fail_next"] = False
                    route.fulfill(status=503, json={"detail": "fixture preference save unavailable"})
                    return
                update = json.loads(route.request.post_data or "{}")
                state["chart_preferences"][update["key"]] = update["enabled"]
                state["chart_preferences_updated_at"] += 1
            route.fulfill(json={**state["chart_preferences"], "updated_at": state["chart_preferences_updated_at"]})
        elif parsed.path.endswith("/market"):
            state["market_active"] += 1
            state["market_max_active"] = max(state["market_max_active"], state["market_active"])
            symbol, interval = query["symbol"], query["interval"]
            state["interval"] = interval
            candles, rows = dataset(symbol, interval, query.get("before"))
            anchor_bucket = state["anchor"] // intervals[interval] * intervals[interval]
            page_number = 0 if not query.get("before") else max(1, round((anchor_bucket - int(ms(query["before"]))) / (120 * intervals[interval])))
            fail_key = (symbol, interval, page_number)
            if fail_key in state["market_fail_once"]:
                state["market_fail_once"].remove(fail_key)
                state["market_active"] -= 1
                route.fulfill(status=503, json={"detail": "fixture market page unavailable"})
                return
            has_more = page_number < 3
            view = copy.deepcopy(baseline)
            view.update(symbol=symbol, candles=[] if state["empty"] else candles, liquidations=rows[-5000:], liquidation_minimum_usd=0, liquidations_truncated=True, realtime_price=None, model_signals=[{"candle_time": candles[20]["time"], "time": candles[20]["time"], "side": "long", "price": 2490, "probability": .72, "model_version": "fixture"}], has_more=has_more, next_before=candles[0]["time"] if has_more else None)
            view["summary"].update(last_price=2495, change_24h=0, change_pct_24h=0, updated_at=iso(state["anchor"]))
            route.fulfill(json=view)
            state["market_active"] -= 1
        elif parsed.path.endswith("/market-history"):
            symbol, interval = query["symbol"], query["interval"]
            if (symbol, interval) in state["market_history_fail_once"]:
                state["market_history_fail_once"].remove((symbol, interval))
                route.fulfill(status=503, json={"detail": "fixture market snapshot unavailable"})
                return
            state["history_active"] += 1
            state["history_max_active"] = max(state["history_max_active"], state["history_active"])
            try:
                if state["history_delay_once"]:
                    state["history_delay_once"] = False
                    time.sleep(0.2)
                duration = intervals[interval]
                anchor_bucket = state["anchor"] // duration * duration
                candles = []
                for page_number in range(3, -1, -1):
                    end = anchor_bucket - page_number * 120 * duration
                    page_candles, _ = dataset(symbol, interval, iso(end))
                    candles.extend(page_candles)
                view = copy.deepcopy(baseline)
                view.update(symbol=symbol, interval=interval, source="binance_usdm_shared_snapshot", candles=candles, liquidations=[], liquidation_minimum_usd=0, liquidations_truncated=False, realtime_price=None, model_signals=[], has_more=False, next_before=None, backfill_complete=True)
                view["summary"].update(last_price=2495, change_24h=0, change_pct_24h=0, updated_at=iso(state["anchor"]))
                route.fulfill(json=view)
            finally:
                state["history_active"] -= 1
        elif parsed.path.endswith("/liquidations"):
            if state["fail"]:
                route.fulfill(status=503, json={"detail": "fixture page unavailable"})
                return
            from_at, to_at = ms(query["from"]), ms(query["to"])
            rows_by_id = {}
            for (symbol, interval, _), (_, rows) in state["datasets"].items():
                if symbol == query["symbol"] and interval == state["interval"]:
                    for row in rows:
                        if from_at <= ms(row["event_time"]) < to_at:
                            rows_by_id[row["id"]] = row
            rows = sorted(rows_by_id.values(), key=lambda row: (row["event_time"], row["id"]), reverse=True)
            offset = int(query.get("cursor", 0))
            packet = copy.deepcopy(history_base)
            packet["data"].update(rows=rows[max(0, offset - 1):offset + 500], next_cursor=str(offset + 500) if offset + 500 < len(rows) else "")
            if not packet["data"]["next_cursor"]:
                packet["data"].pop("next_cursor")
            route.fulfill(json=packet)
        elif parsed.path.endswith("/map"):
            factor = state["wall_factor"]
            route.fulfill(json={"data_source": "coinglass_binance_liqmap", "bins": [{"price": 2232.9 / factor, "total_usd": 10000, "long_usd": 10000, "leverage_usd": {"10": 2500, "25": 2500, "50": 2500, "100": 2500}}, {"price": 2492, "total_usd": 20000, "long_usd": 20000, "leverage_usd": {"10": 5000, "25": 5000, "50": 5000, "100": 5000}}, {"price": 2749.5 * factor, "total_usd": 30000, "short_usd": 30000, "leverage_usd": {"10": 7500, "25": 7500, "50": 7500, "100": 7500}}], "bin_width": 1, "mark_price": 2495, "captured_at": iso(state["anchor"]), "top_long_liquidations": [{"price": 2492, "amount_usd": 20000}, {"price": 2232.9, "amount_usd": 10000}], "top_short_liquidations": [{"price": 2498, "amount_usd": 25000}, {"price": 2749.5, "amount_usd": 30000}]})
        elif parsed.path.endswith(("/volume-profile", "/volume-profile/backfill")):
            if parsed.path.endswith("/backfill") and state["backfill_delay_once"]:
                state["backfill_delay_once"] = False
                time.sleep(0.2)
            reset = state.get("volume_reset", state["anchor"] + 3_600_000)
            route.fulfill(json={
                "symbol": parse_qs(parsed.query)["symbol"][0], "state": "ok",
                "session_start": iso(state["anchor"] - 3_600_000), "session_end": iso(reset), "next_reset": iso(reset),
                "total_volume_usd": 19000, "val": 2490, "vah": 2500,
                "bins": [{"price_low": 2489, "price_high": 2490, "volume_usd": 10000, "volume_rank": 1},
                         {"price_low": 2499, "price_high": 2500, "volume_usd": 9000, "volume_rank": 2}]
            })
        elif parsed.path.endswith("/signals/latest"):
            route.fulfill(json={
                "state": "data_insufficient", "mark_price": 2495, "atr": 10, "reason": "模型尚未完成首次训练",
                "upper_trigger": {"status": "reference", "target_price": 2510, "current_price": 2495, "distance_price": 15, "distance_percent": 0.6, "distance_atr": 1.5, "probability": 0, "probability_available": False},
                "lower_trigger": {"status": "reference", "target_price": 2480, "current_price": 2495, "distance_price": 15, "distance_percent": 0.6, "distance_atr": 1.5, "probability": 0, "probability_available": False}
            })
        elif parsed.path.endswith("/tvbot/analysis/chart-fills"):
            if state["history_fail"]:
                route.fulfill(status=503, json={"detail": "fixture TVBot history unavailable"})
            else:
                since = state["anchor"] - int(query["pnl_days"]) * 86400000
                until = int(query.get("before_ms", state["anchor"]))
                rows = [r for r in history_rows if r["symbol"] == query["symbol"] and since <= r["time"] < until
                        and (not query.get("exchange") or r["exchange"] == query["exchange"])]
                route.fulfill(json={"fills": rows, "total_pages": 1, "since_ms": since, "until_ms": until})
        elif parsed.path.endswith("/tvbot/orders"):
            if state["history_fail"]:
                route.fulfill(status=503, json={"detail": "fixture TVBot history unavailable"})
            else:
                symbol = query.get("coinpair", "").upper().replace("_", "").replace("-", "")
                orders = [row for row in signal_rows if row["coinpair"].upper().replace("_", "").replace("-", "") == symbol]
                limit = max(1, int(query.get("limit", 500)))
                offset = max(0, int(query.get("offset", 0)))
                route.fulfill(json={"orders": copy.deepcopy(orders[offset:offset + limit]), "total": len(orders), "limit": limit, "offset": offset, "total_pages": (len(orders) + limit - 1) // limit})
        elif parsed.path.endswith("/api/v1/alerts/timeline"):
            symbol = query.get("symbol", "").upper().replace("_", "").replace("-", "")
            rows = [row for row in alert_timeline_rows if (row.get("alert") or row.get("signal") or {}).get("symbol", "").upper().replace("_", "").replace("-", "") == symbol]
            route.fulfill(json={"rows": copy.deepcopy(rows), "total_count": len(rows), "next_cursor": ""})
        else:
            route.continue_()

    if not production:
        page.route("**/api/v1/market?**", fixture)
        page.route("**/api/v1/market-history?**", fixture)
        page.route("**/api/v1/liquidations?**", fixture)
        page.route("**/api/v1/map?**", fixture)
        page.route("**/api/v1/volume-profile?**", fixture)
        page.route("**/api/v1/volume-profile/backfill?**", fixture)
        page.route("**/api/v1/signals/latest?**", fixture)
        page.route("**/tvbot/analysis/chart-fills?**", fixture)
        page.route("**/tvbot/orders?**", fixture)
        page.route("**/api/v1/alerts/timeline?**", fixture)
        page.route("**/api/v1/user/chart-signal-preferences", fixture)
        context.route("**/api/v1/user/chart-signal-preferences", fixture)
        state["market_history_fail_once"].add(("ETHUSDT", "30m"))
        state["market_fail_once"].add(("ETHUSDT", "30m", 1))

    def idle():
        page.wait_for_function("() => window.__testActiveRequests === 0")
        page.wait_for_function("() => document.getElementById('chart-context').textContent.includes('窗口已补齐') || document.getElementById('chart-context').textContent.includes('补齐失败') || document.getElementById('chart-context').textContent.includes('等待有效K线')")

    if session_volume_only:
        reset = state["anchor"] + 60_000
        state["volume_reset"] = reset
        page.clock.install(time=dt.datetime.fromtimestamp(state["anchor"] / 1000, dt.timezone.utc))
        page.goto(base + "/bubbles", wait_until="domcontentloaded")
        expect(page.locator("[data-volume-bar]").first).to_be_visible(timeout=30000)
        read_profile = "() => [cache.volume.total_volume_usd, cache.volume.bins, cache.volume.val, cache.volume.vah]"
        profile = page.evaluate(read_profile)
        assert profile[0] == 19000 and profile[2:] == [2490, 2500]
        svg = page.locator("#market-chart").bounding_box()
        x, y = svg["x"] + svg["width"] * .4, svg["y"] + svg["height"] * .4
        page.mouse.move(x, y)
        page.mouse.down()
        page.mouse.move(x + 140, y, steps=4)
        page.mouse.up()
        assert page.evaluate("() => !chart.atLatest")
        page.mouse.wheel(0, -220)
        expect(page.locator("[data-volume-title]")).to_contain_text("当前时段成交量")
        assert page.evaluate(read_profile) == profile
        for target in ("3m", "1h", "1m"):
            with page.expect_response("**/api/v1/volume-profile?**"):
                page.locator(f'button[data-interval="{target}"]').click()
            idle()
            assert page.evaluate(read_profile) == profile
        with page.expect_response("**/api/v1/volume-profile?**"):
            page.clock.fast_forward(max(0, reset - page.evaluate("Date.now()")) + 5)
        expect(page.locator("[data-volume-session]")).to_have_text("等待数据")
        expect(page.locator("[data-volume-bar], [data-value-area-line]")).to_have_count(0)
        assert not errors, errors
        print("Session volume is stable across intervals and expired responses cannot redraw the profile.")
        sys.exit(0)

    def verify_chart_signal_preferences():
        toggles = page.locator("button[data-chart-preference-toggle]")
        assert toggles.count() == len(chart_button_keys)
        assert all(button.get_attribute("type") == "button" for button in toggles.all())
        for key in chart_button_keys:
            button = page.locator(f'button[data-chart-preference-toggle="{key}"]')
            expect(button).to_have_attribute("aria-pressed", "true")
            assert button.get_attribute("aria-busy") == "false"
            liquidation_sample = None
            if key in ("long_liquidations", "short_liquidations"):
                side = "long" if key == "long_liquidations" else "short"
                liquidation_sample = page.evaluate("selector => { const c = document.querySelector(selector); return c ? [Number(c.getAttribute('cx')), Number(c.getAttribute('cy'))] : null; }", f'[data-liquidation-side="{side}"]')
                assert liquidation_sample is not None
            button.click()
            expect(button).to_have_attribute("aria-pressed", "false")
            expect(button).to_be_enabled()
            if key == "tvbot_signals":
                assert page.locator('[data-signal-marker] text').all_text_contents() == ["Coinglass开多"]
            elif key == "coinglass_signals":
                assert set(page.locator('[data-signal-marker] text').all_text_contents()) == {"信平空", "信开空"}
            elif key == "warning_signals":
                assert page.locator("[data-alert-marker]").count() == 0
            elif key == "aggressive_signals":
                assert not page.locator('[data-alert-signal-marker] text').filter(has_text="激空").count()
            elif key == "steady_signals":
                assert not page.locator('[data-alert-signal-marker] text').filter(has_text="稳多").count()
            elif key == "value_area_signals":
                assert not page.locator('[data-alert-signal-marker] text').filter(has_text="区平多").count()
            elif key == "actual_trades":
                assert page.locator("[data-trade-marker]").count() == 0
            elif key in ("long_liquidations", "short_liquidations"):
                side = "long" if key == "long_liquidations" else "short"
                assert page.locator(f'[data-liquidation-side="{side}"]').count() == 0
                assert page.evaluate("() => Number(document.getElementById('market-chart').dataset.bubbleCount)") == page.locator("[data-liquidation-side]").count()
                assert page.evaluate("([point, side]) => bubbleHits(point[0], point[1]).every(event => event.position_side !== side)", [liquidation_sample, side])
                assert page.locator(f'[data-liquidation-rank^="{"多" if side == "long" else "空"}"]').count() == 0
                assert page.locator(f"#liquidation-top3 .{side}").count() == 0
            elif key == "volume_profile":
                assert page.locator("[data-volume-bar]").count() == 0
                assert page.locator("[data-volume-title]").count() == 0
            elif key == "top_volume_bins":
                assert page.locator("[data-volume-bar]").count() > 0
                assert page.locator('[data-volume-highlight="true"]').count() == 0
            elif key.startswith("leverage_"):
                leverage = key.split("_")[1][:-1]
                assert page.locator(f'[data-wall="segment"][data-leverage="{leverage}"]').count() == 0
                assert page.locator('[data-wall="segment"]').count() > 0
            elif key in ("val_line", "vah_line"):
                name = "VAL" if key == "val_line" else "VAH"
                assert page.locator(f'[data-value-area-line="{name}"]').count() == 0
            elif key == "model_signals":
                assert page.locator("[data-model-signal]").count() == 0
            button.click()
            expect(button).to_have_attribute("aria-pressed", "true")
            expect(button).to_be_enabled()

        state["chart_preferences_fail_next"] = True
        warning_toggle = page.locator('button[data-chart-preference-toggle="warning_signals"]')
        warning_toggle.click()
        expect(warning_toggle).to_have_attribute("aria-pressed", "true")
        expect(page.locator("#chart-signal-preference-status")).to_contain_text("保存失败")

        state["chart_preferences"]["steady_signals"] = False
        state["chart_preferences_updated_at"] += 1
        page.evaluate("() => window.__testIntervals.find(item => item.ms === 5000).fn()")
        steady_toggle = page.locator('button[data-chart-preference-toggle="steady_signals"]')
        expect(steady_toggle).to_have_attribute("aria-pressed", "false")
        assert not page.locator('[data-alert-signal-marker] text').filter(has_text="稳多").count()
        state["chart_preferences"]["steady_signals"] = True
        state["chart_preferences_updated_at"] += 1
        page.evaluate("() => window.__testIntervals.find(item => item.ms === 5000).fn()")
        expect(steady_toggle).to_have_attribute("aria-pressed", "true")

        steady_marker = page.locator('[data-alert-signal-marker][data-marker-kind="steady"] rect').first
        aggressive_marker = page.locator('[data-alert-signal-marker][data-marker-kind="aggressive"] rect').first
        assert steady_marker.get_attribute("fill") == "#1d4ed8"
        assert aggressive_marker.get_attribute("fill") == "#38bdf8"
        steady_text_fill = page.locator('[data-alert-signal-marker][data-marker-kind="steady"] text').first.get_attribute("fill")
        assert steady_text_fill not in (None, "#07141d"), {"steady_text_fill": steady_text_fill, "steady_markers": page.locator('[data-alert-signal-marker][data-marker-kind="steady"]').count()}

        alternate = page.locator('#alternate-symbol-shortcuts button[data-symbol="SOLUSDT"]')
        assert page.locator("#alternate-symbol-shortcuts").evaluate("node => getComputedStyle(node).gridTemplateColumns.split(' ').length") == 3
        alternate.click()
        expect(page.locator("#ticker-symbol")).to_contain_text("SOLUSDT")
        primary = page.locator('#primary-symbol-shortcuts button[data-symbol="ETHUSDT"]')
        primary.click()
        expect(page.locator("#ticker-symbol")).to_contain_text("ETHUSDT")

    def refresh():
        page.evaluate("() => window.__testIntervals.find(item => item.ms === 10000).fn()")
        idle()

    def snapshot():
        return page.evaluate("() => ({low: Number(document.getElementById('market-chart').dataset.priceLow), high: Number(document.getElementById('market-chart').dataset.priceHigh), start: document.getElementById('market-chart').dataset.windowStart, end: document.getElementById('market-chart').dataset.windowEnd, context: document.getElementById('chart-context').textContent, ids: Array.from(document.querySelectorAll('[data-event-id]'), e => e.dataset.eventId), candles: visibleCandles().map(c => ({low:c.low, high:c.high}))})")

    def check_axis():
        grid = page.evaluate("""() => {
          const chart = document.getElementById('market-chart');
          const coords = (selector, attr) => Array.from(chart.querySelectorAll(selector), node => Number(node.getAttribute(attr)));
          return {
            x: coords('[data-time-grid]', 'x1'),
            y: coords('[data-price-grid]', 'y1'),
            timeLabels: chart.querySelectorAll('[data-time-grid-label]').length,
            leftLabels: chart.querySelectorAll('[data-price-grid-label="left"]').length,
            rightLabels: chart.querySelectorAll('[data-price-grid-label="right"]').length
          };
        }""")
        for positions in (grid["x"], grid["y"]):
            assert len(positions) == 11, grid
            step = (positions[-1] - positions[0]) / 10
            assert step > 0 and all(abs(b - a - step) < 1e-6 for a, b in zip(positions, positions[1:])), grid
        assert grid["timeLabels"] == grid["leftLabels"] == grid["rightLabels"] == 11, grid
        view = snapshot()
        low, high = min(c["low"] for c in view["candles"]), max(c["high"] for c in view["candles"])
        if low == high:
            low, high = low - low * .0005, high + high * .0005
        padding = (high - low) * .1
        assert abs(view["low"] - (low - padding)) < 1e-6, view
        assert abs(view["high"] - (high + padding)) < 1e-6, view
        return view

    def drag(dx, dy=0):
        box = page.locator("#market-chart").bounding_box()
        x, y = box["x"] + box["width"] * .32, box["y"] + box["height"] * .5
        page.mouse.move(x, y)
        page.mouse.down()
        page.mouse.move(x + dx, y + dy, steps=4)
        page.mouse.up()
        idle()

    page.goto(base + "/bubbles", wait_until="domcontentloaded")
    idle()
    if not production and os.getenv("BUBBLE_FILLS_CHECK"):
        page.wait_for_function("() => tradeView.historyComplete && measure.view && !chart.loadingOlder", timeout=15000)
        assert page.locator("[data-trade-marker]").count() == 6
        assert page.locator("[data-trade-marker] text").count() < 6
        assert page.evaluate("() => tradeView.days") == 30
        coin_long = page.locator('[data-signal-marker][data-marker-kind="coinglass"]').filter(has_text="Coinglass开多")
        expect(coin_long.locator("rect")).to_have_attribute("fill", "#22c55e")
        expect(coin_long.locator("line")).to_have_attribute("stroke", "#22c55e")
        expect(page.locator('[data-signal-marker][data-marker-kind="tvbot"] rect').first).to_have_attribute("fill", "#a78bfa")
        expect(page.locator("#market-chart")).to_be_visible()
        page.locator("[data-trade-marker='a-2'] circle").hover()
        expect(page.locator("#tooltip")).to_contain_text("附近 2 笔成交")
        expect(page.locator("#tooltip")).to_contain_text("加多")
        page.mouse.move(0,0)
        page.locator("[data-measure=manual]").click()
        def chart_points():
            page.locator("#market-chart").evaluate("e => e.scrollIntoView({block:'center',behavior:'instant'})")
            return page.evaluate("""() => {
          const v=measure.view, r=document.getElementById('market-chart').getBoundingClientRect();
          const p=(i,field) => {
            const c=v.candles.at(i);
            return [r.x+v.scale.x(Date.parse(c.time)+v.scale.duration/2)*r.width/dims.width,
                    r.y+v.y(c[field])*r.height/dims.height];
          };
          return [p(-35,'low'),p(-31,'high'),p(-35,'high')];
        }""")
        for i,j,expected in [(0,1,'+0.68%'), (2,0,'-0.68%')]:
            page.locator("[data-measure=manual]").click()
            points = chart_points()
            page.mouse.click(*points[i])
            page.mouse.click(*points[j])
            expect(page.locator('#measure-result')).to_contain_text(expected)
            expect(page.locator('[data-measure=pan]')).to_have_attribute('aria-pressed','true')
        for i,j in [(0,1),(1,0),(0,2)]:
            page.locator("[data-measure=range]").click()
            points = chart_points()
            page.mouse.move(*points[i])
            page.mouse.down()
            page.mouse.move(*points[j],steps=4)
            page.mouse.up()
            for value in ['低→高 +0.68%', '高→低 -0.68%', '1 根 · 1分钟' if j==2 else '5 根 · 5分钟']:
                expect(page.locator('#measure-result')).to_contain_text(value)
        page.locator('#measure-clear').click()
        assert not page.locator('#measure-overlay').count()
        page.locator('[data-measure=manual]').click()
        page.mouse.click(*chart_points()[0])
        page.keyboard.press("Escape")
        assert not page.locator('#measure-overlay').count()
        page.evaluate("() => requestOlderFills(Date.now()-45*86400000)")
        page.wait_for_function("() => tradeView.days===90")
        assert page.evaluate("() => tradeView.historyRows.length") == 7
        page.evaluate("() => requestOlderFills(Date.now()-95*86400000)")
        assert [q["pnl_days"] for path,q in requests if path.endswith("/analysis/chart-fills")] == ["30","90"]
        page.set_viewport_size({"width":390,"height":844})
        for mode in ("manual","range","pan"):
            page.locator("[data-measure="+mode+"]").click()
            expect(page.locator("[data-measure="+mode+"]")).to_have_attribute("aria-pressed","true")
        assert not errors, errors
        assert page.evaluate("""() => {
          const plot = svgNode('g', {});
          const rows = Array.from({length:5001}, (_, i) => ({
            id:String(i), event_time:'2026-01-01T00:00:00Z', price:100, notional_usd:100, position_side:'long'
          }));
          const result = drawLiquidationBubbles(plot,rows,[90,110],{x:()=>200},()=>150,50,950,24,500);
          const p = result.points[0];
          const canvas = plot.querySelector('canvas');
          return !!canvas && !plot.querySelector('circle') && bubbleHits(p.x,p.y).length===5001 &&
            canvas.getContext('2d').getImageData(p.x,p.y,1,1).data[3]>0;
        }""")
        print("fills and measurement browser checks passed")
        browser.close()
        sys.exit(0)
    if signal_preferences_only and not production:
        page.wait_for_function("() => historicalSignalView.loaded && historicalAlertView.loaded && tradeView.historyLoaded", timeout=60000)
        verify_chart_signal_preferences()
        if errors:
            raise AssertionError({"page_errors": errors})
        print(json.dumps({"signal_preferences_ui": "passed", "request_count": len(requests)}, ensure_ascii=False))
        browser.close()
        sys.exit(0)
    watermark = page.locator("[data-chart-watermark]")
    assert watermark.count() == 1
    assert watermark.get_attribute("pointer-events") == "none"
    assert "scale(4)" in watermark.get_attribute("transform")
    initial_watermark = page.evaluate("() => { const group = document.querySelector('[data-chart-watermark]'); const texts = Array.from(group.querySelectorAll('text')); return {labels: texts.map(item => item.textContent), x: Number(texts[0].getAttribute('x')), center: (dims.left + dims.candleRight) / 2}; }")
    assert initial_watermark["labels"] == ["ETHUSDT", "1分钟"]
    assert abs(initial_watermark["x"] - initial_watermark["center"]) < 0.001, initial_watermark
    if not production:
        page.wait_for_function("() => chart.candles.length > 0 && automaticMarketBackfill.active")
        assert not page.locator("#market-backfill").is_disabled()
        queue_before_manual = page.evaluate("() => ({current: automaticMarketBackfill.current, queue: automaticMarketBackfill.queue.slice(), paused: automaticMarketBackfill.paused})")
        state["market_fail_once"].add(("ETHUSDT", "1m", 0))
        page.locator("#market-backfill").click()
        page.wait_for_function("() => manualMarketBackfill.active && automaticMarketBackfill.paused")
        assert page.locator("#market-backfill").is_disabled()
        assert "后台队列已暂停" in page.locator("#market-backfill-state").inner_text()
        page.wait_for_function("() => !manualMarketBackfill.active")
        page.wait_for_function("() => !automaticMarketBackfill.paused")
        assert not page.locator("#market-backfill").is_disabled()
        assert "当前K线回补" in page.locator("#api-errors").inner_text()
        queue_after_manual = page.evaluate("() => ({current: automaticMarketBackfill.current, queue: automaticMarketBackfill.queue.slice(), paused: automaticMarketBackfill.paused})")
        assert queue_after_manual["queue"] == queue_before_manual["queue"], (queue_before_manual, queue_after_manual)
        assert state["market_max_active"] == 1, state
    page.wait_for_function("() => !automaticMarketBackfill.active && !chart.loadingOlder")
    if not production:
        snapshot_requests = [(query.get("symbol"), query.get("interval"), query.get("before")) for path, query in requests if path.endswith("/market-history")]
        assert set(interval for _, interval, _ in snapshot_requests) == {"1m"}, snapshot_requests
        assert all(not before for _, _, before in snapshot_requests), snapshot_requests
        assert any(path.startswith("/liquidation/api/v1/market") for path, _ in requests), requests
        assert any(path.startswith("/liquidation/tvbot/analysis/chart-fills") for path, _ in requests), requests
        assert not any(path.startswith("/api/v1/market") or path.startswith("/tvbot/analysis/chart-fills") for path, _ in requests), requests
        assert state["history_max_active"] == 1, state
        assert page.locator("#market-backfill-state").inner_text() == "后台回补完成：1 个周期"
        cached_counts = page.evaluate("() => ({one: chart.candles.length, states: marketIntervals.map(interval => marketHistoryState(symbol, interval).candles.length)})")
        assert cached_counts["one"] >= 470 and cached_counts["states"][0] >= 470 and not any(cached_counts["states"][1:]), cached_counts
        page.locator('button[data-interval="15m"]').click()
        page.wait_for_function("() => chart.interval === '15m' && chart.candles.length >= 480")
        page.evaluate("() => { window.dispatchEvent(new Event('resize')); window.dispatchEvent(new Event('pageshow')); window.dispatchEvent(new Event('focus')); document.dispatchEvent(new Event('visibilitychange')); }")
        page.wait_for_function("() => !automaticMarketBackfill.active && chart.interval === '15m'")
        assert any(query.get("interval") == "15m" for path, query in requests if path.endswith("/market-history")), requests
        page.locator('button[data-interval="1m"]').click()
        page.wait_for_function("() => chart.interval === '1m' && chart.candles.length >= 480")
    if not production:
        assert page.locator("#upper-status").count() == 0
        assert page.locator("#lower-status").count() == 0
        assert page.locator("#classic-pivot-title").count() == 0
    initial = check_axis()
    backfill_before = page.evaluate("""() => {
      chart.yManual = true;
      chart.yLow += 1;
      chart.yHigh -= 1;
      chart.autoSpan = chart.yHigh - chart.yLow;
      draw(cache.market, cache.map, cache.signal, cache.volume);
      const svg = document.getElementById('market-chart');
      return {start: svg.dataset.windowStart, end: svg.dataset.windowEnd, low: chart.yLow, high: chart.yHigh, manual: chart.yManual};
    }""")
    assert not page.locator("#market-backfill").is_disabled()
    page.locator("#market-backfill").click()
    idle()
    backfill_after = page.evaluate("""() => {
      const svg = document.getElementById('market-chart');
      const button = document.getElementById('market-backfill');
      return {start: svg.dataset.windowStart, end: svg.dataset.windowEnd, low: chart.yLow, high: chart.yHigh, manual: chart.yManual, text: button.textContent, disabled: button.disabled, busy: button.getAttribute('aria-busy')};
    }""")
    assert backfill_after["start"] == backfill_before["start"] and backfill_after["end"] == backfill_before["end"], (backfill_before, backfill_after)
    assert backfill_after["low"] == backfill_before["low"] and backfill_after["high"] == backfill_before["high"] and backfill_after["manual"] is True, (backfill_before, backfill_after)
    assert backfill_after["text"] == "回补K线" and backfill_after["disabled"] is False and backfill_after["busy"] == "false", backfill_after
    repair_requests = [query for path, query in requests if path.endswith("/market") and query.get("repair") == "1"]
    assert repair_requests, requests
    page.locator("#chart-reset").click()
    check_axis()
    pattern_view = page.evaluate("""() => ({
      tips: Array.from(document.querySelectorAll('[data-tip*="K线形态"]'), e => e.getAttribute('data-tip')),
      legend: document.querySelector('.legend').textContent,
      statusRow: document.querySelector('.status-row')
    })""")
    assert not pattern_view["tips"], pattern_view
    assert "形态" not in pattern_view["legend"] and pattern_view["statusRow"] is None, pattern_view
    page.wait_for_function("() => historicalSignalView.loaded && historicalAlertView.loaded && tradeView.historyLoaded", timeout=60000)
    trade_view_status = page.evaluate("""() => ({
      count: Number(document.getElementById('market-chart').dataset.tradeMarkerCount || 0),
      signalCount: Number(document.getElementById('market-chart').dataset.signalMarkerCount || 0),
      context: document.getElementById('chart-context').textContent,
      labels: Array.from(document.querySelectorAll('[data-trade-marker] text'), e => e.textContent),
      signalLabels: Array.from(document.querySelectorAll('[data-signal-marker] text'), e => e.textContent),
      signalTips: Array.from(document.querySelectorAll('[data-signal-marker]'), e => e.dataset.tip),
      alertCount: Number(document.getElementById('market-chart').dataset.alertMarkerCount || 0),
      alertSignalCount: Number(document.getElementById('market-chart').dataset.alertSignalMarkerCount || 0),
      alertLabels: Array.from(document.querySelectorAll('[data-alert-marker] text'), e => e.textContent),
      alertSignalLabels: Array.from(document.querySelectorAll('[data-alert-signal-marker] text'), e => e.textContent),
      alertTips: Array.from(document.querySelectorAll('[data-alert-marker], [data-alert-signal-marker]'), e => e.dataset.tip),
      alertLegendHidden: document.getElementById('historical-alert-legend').classList.contains('hidden'),
      alertSignalLegendHidden: document.getElementById('aggressive-signal-legend').classList.contains('hidden'),
      legendHidden: document.getElementById('trade-marker-legend').classList.contains('hidden'),
      signalLegendHidden: document.getElementById('historical-signal-legend').classList.contains('hidden'),
      error: document.getElementById('api-errors').textContent
    })""")
    assert all(
        re.fullmatch(r"(?:[开加减平][多空]|减/平[多空]|平[多空]开[多空]|成交) [0-9.]+", label)
        for label in trade_view_status["labels"]
    ), trade_view_status
    assert "历史开平点" in trade_view_status["context"] or "历史交易点" in trade_view_status["error"], trade_view_status
    if trade_view_status["count"]:
        assert not trade_view_status["legendHidden"], trade_view_status
    if not production:
        assert trade_view_status["signalCount"] == 3, trade_view_status
        assert set(trade_view_status["signalLabels"]) == {"Coinglass开多", "信平空", "信开空"}, trade_view_status
        assert any("不代表实际成交" in tip for tip in trade_view_status["signalTips"]), trade_view_status
        assert "历史信号 3条" in trade_view_status["context"], trade_view_status
        signal_order_limits = [query.get("limit") for path, query in requests if path.endswith("/tvbot/orders")]
        assert signal_order_limits and signal_order_limits == ["100"], signal_order_limits
        assert not trade_view_status["signalLegendHidden"], trade_view_status
        assert trade_view_status["alertCount"] == 1 and trade_view_status["alertSignalCount"] == 3, trade_view_status
        assert trade_view_status["alertLabels"] == ["预警多"], trade_view_status
        assert set(trade_view_status["alertSignalLabels"]) == {"激空", "稳多", "区平多"}, trade_view_status
        assert all("来源：报警历史记录" in tip for tip in trade_view_status["alertTips"]), trade_view_status
        assert not trade_view_status["alertLegendHidden"] and not trade_view_status["alertSignalLegendHidden"], trade_view_status
        assert "最近30天历史预警 1条" in trade_view_status["context"] and "策略信号 3条" in trade_view_status["context"], trade_view_status
        assert any(query.get("limit") == "100" and query.get("stored") == "1" for path, query in requests if path.endswith("/api/v1/alerts/timeline")), requests
    if not production:
        default_trade_view = page.evaluate("""() => ({
          count: Number(document.getElementById('market-chart').dataset.tradeMarkerCount),
          context: document.getElementById('chart-context').textContent,
          labels: Array.from(document.querySelectorAll('[data-trade-marker] text'), e => e.textContent),
          tips: Array.from(document.querySelectorAll('[data-trade-marker]'), e => e.dataset.tip),
          legend: document.getElementById('trade-marker-legend').textContent,
          legendHidden: document.getElementById('trade-marker-legend').classList.contains('hidden')
        })""")
        assert default_trade_view["count"] == 6 and "历史开平点" in default_trade_view["context"], default_trade_view
        assert len(default_trade_view["labels"]) < 6
        assert all(label in default_trade_view["legend"] for label in ("开仓", "加仓", "减仓", "平仓"))
        assert any("Binance 实际成交" in tip for tip in default_trade_view["tips"]) and any("Gate 实际成交" in tip for tip in default_trade_view["tips"])
        assert any("来源未确认" in tip for tip in default_trade_view["tips"])
        assert any("成交监听" in tip for tip in default_trade_view["tips"]), default_trade_view
        assert not default_trade_view["legendHidden"], default_trade_view
        verify_chart_signal_preferences()

        assert len(initial["ids"]) == 6002 and "窗口已加载 6003笔" in initial["context"] and "价格视野外 1笔" in initial["context"], initial["context"]
        all_rows = dataset("ETHUSDT", "1m")[1]
        assert set(initial["ids"]) == {r["id"] for r in all_rows if r["price"] != 2800}
        assert "视野外" in page.locator("#liquidation-top3").inner_text()
        assert "上方视野外" in page.locator("#market-chart").text_content() and "下方视野外" in page.locator("#market-chart").text_content()
        liquidation_layout = page.evaluate("""() => {
          const svg = document.getElementById('market-chart');
          const number = (element, name) => Number(element.getAttribute(name));
          return {
            overlay: [dims.liquidationOverlayLeft, dims.liquidationOverlayRight],
            wall: [dims.liquidationLeft, dims.liquidationRight],
            candle: [dims.left, dims.candleRight],
            volume: [dims.volumeLeft, dims.volumeRight],
            profile: dims.profileRight,
            rightPriceLabelWidth: dims.rightPriceLabelWidth,
            volumeToPriceLabelGap: dims.profileRight - dims.volumeRight - dims.rightPriceLabelWidth,
            candleToVolumeGap: dims.volumeLeft - dims.candleRight,
            rightPriceAxisWidthScale: rightPriceAxisWidthScale,
            walls: Array.from(svg.querySelectorAll('[data-wall]')).map(e => ({
              x: number(e, 'x'), width: number(e, 'width')
            })),
            ranks: Array.from(svg.querySelectorAll('[data-liquidation-rank] rect')).map(e => ({
              x: number(e, 'x'), width: number(e, 'width')
            })),
            volumeBars: Array.from(svg.querySelectorAll('[data-volume-bar]')).map(e => ({
              x: number(e, 'x'), width: number(e, 'width')
            })),
            title: number(svg.querySelector('[data-liquidation-title]'), 'x')
          };
        }""")
        overlay_left, overlay_right = liquidation_layout["overlay"]
        wall_left, wall_right = liquidation_layout["wall"]
        assert liquidation_layout["walls"] and all(
            wall_left <= item["x"] and item["x"] + item["width"] <= wall_right + 0.01
            for item in liquidation_layout["walls"]
        ), liquidation_layout
        assert liquidation_layout["ranks"] and all(
            wall_right <= item["x"] and item["x"] + item["width"] <= overlay_right + 0.01
            for item in liquidation_layout["ranks"]
        ), liquidation_layout
        assert overlay_left <= liquidation_layout["title"] <= overlay_right, liquidation_layout
        assert wall_left <= liquidation_layout["title"] <= wall_right, liquidation_layout
        assert overlay_right < liquidation_layout["candle"][1] < liquidation_layout["volume"][0], liquidation_layout
        assert liquidation_layout["volume"][1] < liquidation_layout["profile"], liquidation_layout
        assert liquidation_layout["rightPriceAxisWidthScale"] == .5, liquidation_layout
        assert liquidation_layout["rightPriceLabelWidth"] == 56, liquidation_layout
        assert liquidation_layout["volumeToPriceLabelGap"] == 4, liquidation_layout
        assert liquidation_layout["candleToVolumeGap"] == 8, liquidation_layout
        assert liquidation_layout["volume"][1] == 1565 and liquidation_layout["profile"] == 1625, liquidation_layout
        assert liquidation_layout["volumeBars"] and all(
            liquidation_layout["volume"][0] <= item["x"] and item["x"] + item["width"] <= liquidation_layout["volume"][1] + 0.01
            for item in liquidation_layout["volumeBars"]
        ), liquidation_layout
        rank_text = page.locator('[data-liquidation-rank] text').first
        rank_box = rank_text.bounding_box()
        page.mouse.move(rank_box["x"] + rank_box["width"] / 2, rank_box["y"] + rank_box["height"] / 2)
        expect(page.locator("#tooltip")).to_contain_text("Top")
        expect(page.locator("#tooltip")).to_contain_text("清算强度")
        page.mouse.move(5, 5)
        wall = page.locator('[data-wall]').first
        wall_box = wall.bounding_box()
        page.mouse.move(wall_box["x"] + wall_box["width"] / 2, wall_box["y"] + .2)
        expect(page.locator("#tooltip")).to_contain_text("清算墙")
        page.mouse.move(5, 5)
        volume_bars = page.locator('[data-volume-bar]')
        volume_box = next((volume_bars.nth(index).bounding_box() for index in range(volume_bars.count()) if volume_bars.nth(index).bounding_box()), None)
        assert volume_box, "no visible volume profile bar"
        page.mouse.move(volume_box["x"] + volume_box["width"] / 2, volume_box["y"] + .2)
        expect(page.locator("#tooltip")).to_contain_text("成交额")
        page.mouse.move(5, 5)
        # Bubbles clamp to the candle plot, whose right edge follows dims.candleRight after the
        # chart enlargement, so read the live geometry instead of hardcoding pixel bounds.
        outside = page.evaluate("""() => {
          const box = {left: dims.left, right: dims.candleRight, top: dims.top, bottom: dims.height - dims.bottom};
          const clipped = Array.from(document.querySelectorAll('[data-event-id]')).filter(e => {
            const x = Number(e.getAttribute('cx')), y = Number(e.getAttribute('cy')), r = Number(e.getAttribute('r'));
            return x - r < box.left - .01 || x + r > box.right + .01 || y - r < box.top - .01 || y + r > box.bottom + .01;
          });
          return {count: clipped.length, sample: clipped.slice(0, 3).map(e => e.dataset.eventId), box};
        }""")
        assert outside["count"] == 0, outside
        overlap_id = next(r["id"] for r in all_rows if r["id"].endswith("-6000"))
        circle = page.locator(f'[data-event-id="{overlap_id}"]')
        box = circle.bounding_box()
        page.mouse.move(box["x"] + box["width"] / 2, box["y"] + box["height"] / 2)
        expect(page.locator("#tooltip")).to_contain_text("重叠")
        page.mouse.move(5, 5)
        history_requests = sum(path.endswith("/liquidations") for path, _ in requests)
        state["wall_factor"] = 10
        refresh()
        assert check_axis()["low"] == initial["low"]
        # Only a tiny new tail may be calibrated, never repeat the full completed window.
        new_pages = [q for path, q in requests if path.endswith("/liquidations")][history_requests:]
        assert all(ms(q["from"]) > ms(initial["end"]) - 60000 for q in new_pages)
        tiny = copy.deepcopy(all_rows[50]); tiny["id"] = "sse-tiny"; tiny["notional_usd"] = .01
        page.evaluate("row => window.__testStream.emit('liquidation', row)", tiny)
        assert "sse-tiny" in snapshot()["ids"]
        page.evaluate("row => window.__testStream.emit('liquidation', row)", tiny)
        assert snapshot()["ids"].count("sse-tiny") == 1
        # A reconnect forces REST calibration while retaining the view.
        count = sum(path.endswith("/market") for path, _ in requests)
        page.evaluate("() => { window.__testStream.onerror(); window.__testStream.emit('health', {}); }")
        idle()
        assert sum(path.endswith("/market") for path, _ in requests) == count + 1
        tick = {"symbol": "ETHUSDT", "trade_id": 999999, "time": iso(ms(initial["end"]) - 1000), "price": 2505}
        page.evaluate("tick => window.__testStream.emit('price', tick)", tick)
        assert check_axis()["high"] > initial["high"]

    zoom_state = """() => ({
      visible: chart.visibleCount, volume: chart.volumeZoom, liquidation: chart.liquidationZoom,
      price_low: chart.yLow, price_high: chart.yHigh, window_end: chart.windowEnd,
      total: chart.candles.length, at_latest: chart.atLatest, manual: chart.yManual
    })"""

    def chart_point(column):
        """Client point in the middle of one chart column, the inverse of the page's svgPoint."""
        return page.evaluate("""(which) => {
          const rect = document.getElementById('market-chart').getBoundingClientRect();
          const edges = { candle: [dims.left, dims.candleRight], volume: [dims.volumeLeft, dims.volumeRight],
          wall: [dims.liquidationLeft, dims.liquidationRight], gutter: [4, dims.left - 24] };
          const x = (edges[which][0] + edges[which][1]) / 2, y = (dims.top + dims.height - dims.bottom) / 2;
          return [rect.left + x * rect.width / dims.width, rect.top + y * rect.height / dims.height];
        }""", column)

    def wheel(column, direction, steps=1):
        x, y = chart_point(column)
        page.mouse.move(x, y)
        for _ in range(steps):
            page.mouse.wheel(0, direction * 240)
        idle()
        return page.evaluate(zoom_state)

    def shift_wheel(column, direction):
        """Wheel over one column with shift held; the flag rides on a dispatched WheelEvent."""
        page.evaluate("""([which, deltaY, x, y]) => document.getElementById('market-chart').dispatchEvent(
          new WheelEvent('wheel', { deltaY, shiftKey: true, bubbles: true, cancelable: true, clientX: x, clientY: y }))""",
                     [column, direction * 240, *chart_point(column)])
        idle()
        return page.evaluate(zoom_state)

    # A plain wheel over the candles now scales the candle count, so the manual price axis
    # gesture is exercised with the modifier that still routes the wheel to the vertical axis.
    auto_axis = snapshot()
    assert shift_wheel("candle", -1)["manual"] is True, auto_axis
    manual = snapshot()
    assert manual["high"] - manual["low"] < auto_axis["high"] - auto_axis["low"], (auto_axis, manual)
    refresh()
    assert snapshot()["low"] == manual["low"] and snapshot()["high"] == manual["high"]
    page.locator("#chart-reset").click()
    check_axis()
    if not production:
        drag(0, 320)
        assert not snapshot()["ids"] and "价格视野外" in snapshot()["context"]
        page.locator("#chart-reset").click()
        check_axis()
    drag(140)
    if page.evaluate("() => chart.atLatest"):
        drag(140)
    historical = snapshot()
    assert "历史K线" in historical["context"]
    refresh()
    assert snapshot()["start"] == historical["start"] and snapshot()["end"] == historical["end"]
    if production:
        for symbol in ("ETHUSDT", "BTCUSDT"):
            page.locator(f'button[data-symbol="{symbol}"]').click()
            idle()
            check_axis()
            drag(140)
            if page.evaluate("() => chart.atLatest"):
                drag(140)
            view = snapshot()
            params = {"symbol": symbol, "side": "all", "field": "notional_usd", "minimum": "0", "limit": "500", "from": view["start"], "to": view["end"]}
            rows = {}
            while True:
                packet = context.request.get(base + "/api/v1/liquidations", params=params).json()["data"]
                rows.update((row["id"], row) for row in packet["rows"])
                if not packet.get("next_cursor"):
                    break
                params["cursor"] = packet["next_cursor"]
            drawn = {id for id, row in rows.items() if view["low"] <= row["price"] <= view["high"]}
            assert set(view["ids"]) == drawn, {"symbol": symbol, "missing": list(drawn - set(view["ids"])), "extra": list(set(view["ids"]) - drawn)}
            assert f"窗口已加载 {len(rows)}笔" in view["context"]
            evidence.append({"symbol": symbol, "start": view["start"], "end": view["end"], "history": len(rows), "bubbles": len(view["ids"]), "range": [view["low"], view["high"]]})
    if not production:
        trade_focus = state["anchor"] - 40 * intervals["1m"]
        trade_payload = {
            "version": 1,
            "created_at": int(dt.datetime.now(dt.timezone.utc).timestamp() * 1000),
            "exchange": "binance",
            "symbol": "BTCUSDT",
            "focus_at": iso(trade_focus),
            "selected_key": "gate-selected",
            "rows": [
                {"inst_id": "BTC_USDT", "side": "long", "entry_time": iso(state["anchor"] - 80 * intervals["1m"]), "entry_px": 2490, "exit_time": iso(trade_focus), "exit_px": 2500, "row_key": "gate-selected"},
                {"inst_id": "BTC_USDT", "side": "short", "entry_time": iso(trade_focus - 30 * intervals["1m"]), "entry_px": 2500, "exit_time": iso(trade_focus - 10 * intervals["1m"]), "exit_px": 2490, "row_key": "gate-other"},
            ],
        }
        page.evaluate("([key, payload]) => localStorage.setItem('tvbot.analysisChart.' + key, JSON.stringify(payload))", ["gate-ui-test", trade_payload])
        page.goto(base + "/bubbles?exchange=binance&symbol=BTC_USDT&trade_ref=gate-ui-test&focus_at=" + iso(trade_focus), wait_until="domcontentloaded")
        idle()
        assert parse_qs(urlsplit(page.url).query)["symbol"] == ["BTC_USDT"], page.url
        trade_view = page.evaluate("""() => ({
          count: Number(document.getElementById('market-chart').dataset.tradeMarkerCount),
          context: document.getElementById('chart-context').textContent,
          markers: Array.from(document.querySelectorAll('[data-trade-marker]'), e => ({id: e.dataset.tradeMarker, tip: e.dataset.tip})),
          legendHidden: document.getElementById('trade-marker-legend').classList.contains('hidden'),
          windowStart: document.getElementById('market-chart').dataset.windowStart,
          windowEnd: document.getElementById('market-chart').dataset.windowEnd
        })""")
        page.wait_for_function("() => tradeView.historyComplete")
        trade_view["markers"] = page.locator("[data-trade-marker]").evaluate_all("nodes => nodes.map(e => ({tip:e.dataset.tip}))")
        assert len(trade_view["markers"]) == 2 and not trade_view["legendHidden"], trade_view
        tips = "\n".join(item["tip"] for item in trade_view["markers"])
        assert "买入" in tips and "卖出" in tips and "当前点击记录" in tips and "OKX" not in tips, tips
        assert ms(trade_view["windowStart"]) <= trade_focus <= ms(trade_view["windowEnd"]), trade_view
        page.locator("[data-trade-marker] circle").first.hover()
        expect(page.locator("#tooltip")).to_contain_text("Binance 实际成交")
        expect(page.locator("#tooltip")).to_contain_text("买入")
    page.locator("#chart-latest").click()
    idle()
    check_axis()
    for symbol in ("BTCUSDT", "ETHUSDT"):
        page.locator(f'button[data-symbol="{symbol}"]').click()
        idle()
        for interval in intervals:
            page.locator(f'button[data-interval="{interval}"]').click()
            idle()
            assert watermark.count() == 1
            assert page.locator("[data-chart-watermark] text").all_text_contents() == [symbol, {"1m": "1分钟", "2m": "2分钟", "3m": "3分钟", "5m": "5分钟", "15m": "15分钟", "30m": "30分钟", "1h": "1小时", "4h": "4小时", "8h": "8小时", "12h": "12小时", "24h": "24小时"}[interval]]
            view = check_axis()
            assert page.locator(f'button[data-interval="{interval}"]').evaluate("e => e.classList.contains('active')")
            if not production:
                assert len(view["ids"]) >= 6002, (symbol, interval, view["context"], len(view["ids"]))
                assert all(id.startswith(symbol + "-" + interval + "-") for id in view["ids"])
            (artifacts / "bubble-ui-progress.json").write_text(json.dumps({"production": production, "symbol": symbol, "interval": interval, "bubbles": len(view["ids"])}), encoding="utf-8")
    if not production:
        state["fail"] = True
        page.locator('button[data-interval="1m"]').click()
        idle()
        expect(page.locator("#bubble-retry")).to_be_visible()
        expect(page.locator("#chart-context")).to_contain_text("补齐失败")
        state["fail"] = False
        page.locator("#bubble-retry").click()
        idle()
        assert len(snapshot()["ids"]) == 6002
        state["empty"] = True
        page.locator('button[data-interval="2m"]').click()
        idle()
        expect(page.locator("#market-chart")).to_contain_text("等待有效 K 线")
        state["empty"] = False
    page.locator('button[data-symbol="ETHUSDT"]').click()
    idle()
    page.locator('button[data-interval="1m"]').click()
    idle()
    profile_title_before_pan = page.locator("[data-volume-title]").inner_text()
    assert profile_title_before_pan.startswith("当前时段成交量"), profile_title_before_pan
    drag(12)
    assert page.evaluate("() => chart.atLatest") is False
    profile_title_after_pan = page.locator("[data-volume-title]").inner_text()
    assert profile_title_after_pan == profile_title_before_pan, (profile_title_before_pan, profile_title_after_pan)
    page.locator("#chart-latest").click()
    idle()
    # The wheel is region dependent: the K-line strip changes how many candles are visible,
    # each profile column scales only its own bars, and the price axis keeps the previous
    # behaviour for shift + wheel or a wheel over a gutter.
    initial_zoom = page.evaluate(zoom_state)
    assert initial_zoom["visible"] == 120 and initial_zoom["volume"] == 1 and initial_zoom["liquidation"] == 1, initial_zoom
    assert initial_zoom["manual"] is False, initial_zoom

    volume_zoomed = wheel("volume", -1, 2)
    assert 1 < volume_zoomed["volume"] <= 12, volume_zoomed
    assert volume_zoomed["visible"] == 120 and volume_zoomed["liquidation"] == 1, volume_zoomed

    wall_zoomed = wheel("wall", -1, 2)
    assert wall_zoomed["liquidation"] > 1 and wall_zoomed["volume"] == volume_zoomed["volume"], wall_zoomed
    assert wall_zoomed["visible"] == 120, wall_zoomed
    chart_titles = page.evaluate("() => Array.from(document.querySelectorAll('#market-chart text')).map(item => item.textContent)")
    # Panel titles carry the live multiplier through zoomSuffix, which renders "×1.25".
    zoom_text = lambda value: "×" + (str(int(round(value * 100) / 100)) if round(value * 100) % 100 == 0 else str(round(value * 100) / 100))
    assert any(title == "当前时段成交量 " + zoom_text(volume_zoomed["volume"]) for title in chart_titles), (chart_titles, volume_zoomed)
    assert any("清算" in title and title.endswith(" " + zoom_text(wall_zoomed["liquidation"])) for title in chart_titles), (chart_titles, wall_zoomed)

    candle_zoomed = wheel("candle", -1, 2)
    assert 24 <= candle_zoomed["visible"] < 120, candle_zoomed
    assert candle_zoomed["volume"] == volume_zoomed["volume"] and candle_zoomed["liquidation"] == wall_zoomed["liquidation"], candle_zoomed

    zoomed_out = wheel("candle", 1, 16)
    assert zoomed_out["visible"] == 500, zoomed_out
    assert zoomed_out["window_end"] <= zoomed_out["total"], zoomed_out
    assert zoomed_out["volume"] == volume_zoomed["volume"] and zoomed_out["liquidation"] == wall_zoomed["liquidation"], zoomed_out
    candle_clamped = wheel("candle", -1, 40)
    assert candle_clamped["visible"] == 24, candle_clamped

    axis_zoomed = wheel("gutter", -1)
    assert (axis_zoomed["price_low"], axis_zoomed["price_high"]) != (candle_clamped["price_low"], candle_clamped["price_high"]), axis_zoomed
    assert axis_zoomed["visible"] == 24 and axis_zoomed["manual"] is True, axis_zoomed
    assert axis_zoomed["volume"] == volume_zoomed["volume"] and axis_zoomed["liquidation"] == wall_zoomed["liquidation"], axis_zoomed

    shifted = shift_wheel("volume", -1)
    assert shifted["volume"] == volume_zoomed["volume"], shifted
    assert (shifted["price_low"], shifted["price_high"]) != (axis_zoomed["price_low"], axis_zoomed["price_high"]), shifted

    assert wheel("volume", -1, 24)["volume"] == 12, "volume profile must clamp at its widest scale"
    assert wheel("wall", 1, 16)["liquidation"] == .25, "liquidation profile must clamp at its narrowest scale"
    print("[UI] region wheel zoom: candle strip, volume column, liquidation column and price axis verified")

    # 重置缩放 restores the default zoom of all three regions and keeps the browsed window.
    window_before_reset = page.evaluate("() => chart.windowEnd")
    page.locator("#chart-reset").click()
    idle()
    after_reset = page.evaluate(zoom_state)
    assert after_reset["visible"] == 120, after_reset
    assert after_reset["volume"] == 1 and after_reset["liquidation"] == 1, after_reset
    assert after_reset["manual"] is False and after_reset["window_end"] == window_before_reset, after_reset
    assert after_reset["at_latest"] == (after_reset["window_end"] == after_reset["total"]), after_reset
    print("[UI] chart zoom reset verified")


    for width in (1740, 390):
        page.set_viewport_size({"width": width, "height": 1100})
        for theme in ("light", "dark"):
            page.evaluate("theme => window.LiquidationTheme.set(theme)", theme)
            assert page.evaluate("() => document.documentElement.scrollWidth <= innerWidth + 1"), (width, theme)
            # Away from the edge clamp, actual screen displacement remains twenty pixels.
            assert page.evaluate("""() => {
              const svg = document.getElementById('market-chart'), rect = svg.getBoundingClientRect();
              const low = Number(svg.dataset.priceLow), high = Number(svg.dataset.priceHigh);
              const circles = Array.from(svg.querySelectorAll('[data-event-id]'));
              return circles.filter(e => { const y = 24 + (high-Number(e.dataset.eventPrice))/(high-low)*494; return y>50 && y<490; }).every(e => {
                const anchor = 24 + (high-Number(e.dataset.eventPrice))/(high-low)*494;
                return Math.abs(Math.abs(Number(e.getAttribute('cy'))-anchor)*rect.height/560 - 20) < .001;
              });
            }"""), (width, theme)
            assert page.evaluate("() => Array.from(document.querySelectorAll('[data-event-id]')).every(e => [getComputedStyle(document.documentElement).getPropertyValue('--buy').trim(),getComputedStyle(document.documentElement).getPropertyValue('--sell').trim()].includes(e.getAttribute('stroke')))")
            page.screenshot(path=str(artifacts / f"bubbles-{'production' if production else 'fixture'}-{width}-{theme}.png"), full_page=True)
            assert page.locator("#chart-context").is_visible()
    page.evaluate("() => window.LiquidationTheme.set('light')")
    page.reload(wait_until="domcontentloaded")
    idle()
    assert page.evaluate("() => document.documentElement.dataset.theme") == "light"
    assert page.evaluate("() => localStorage.getItem('liquidation.theme')") == "light"
    if not production:
        progressive_setup = page.evaluate("""() => {
          const rows = tradeView.historyRows.slice();
          resetTradeHistory();
          const packet = {since_ms:Date.now()-30*86400000, until_ms:Date.now(), total_pages:2};
          let releasePageTwo;
          const pendingPageTwo = new Promise(resolve => { releasePageTwo = resolve; });
          window.__releaseHistoryPageTwo = () => releasePageTwo({...packet,fills:rows.slice(1)});
          tvbotJSON = async path => {
            if (path.startsWith('analysis/chart-fills?')) {
              const pageNumber = Number(new URLSearchParams(path.split('?')[1]).get('page'));
              if (pageNumber === 1) return {...packet,fills:rows.slice(0,1)};
              if (pageNumber === 2) return pendingPageTwo;
            }
            throw new Error('unexpected fixture request: ' + path);
          };
          void loadHistoricalTradeView();
          return rows.length;
        }""")
        assert progressive_setup >= 2
        page.wait_for_function("""() => tradeView.historyLoaded && tradeView.historyLoading && !tradeView.historyComplete &&
          Number(document.getElementById('market-chart').dataset.tradeMarkerCount) > 0 &&
          document.getElementById('chart-context').textContent.includes('其余记录加载中')""", timeout=15000)
        progressive_view = page.evaluate("""() => ({
          labels: Array.from(document.querySelectorAll('[data-trade-marker] text'), node => node.textContent),
          count: Number(document.getElementById('market-chart').dataset.tradeMarkerCount),
          context: document.getElementById('chart-context').textContent
        })""")
        assert progressive_view["count"] == 1, progressive_view
        assert progressive_view["count"] > 0 and "其余记录加载中" in progressive_view["context"], progressive_view
        page.evaluate("() => window.__releaseHistoryPageTwo()")
        page.wait_for_function("() => tradeView.historyComplete && !tradeView.historyLoading", timeout=15000)
        page.evaluate("""() => {
          tvbotJSON = async path => { throw new Error('unexpected fixture request: ' + path); };
        }""")

        state["history_fail"] = True
        page.goto(base + "/bubbles", wait_until="domcontentloaded")
        idle()
        assert int(page.locator("#market-chart").get_attribute("data-bubble-count")) > 0
        expect(page.locator("#api-errors")).to_contain_text("历史交易点")
    assert not errors, errors
    browser.close()
print(json.dumps({"production": production, "checked_symbols": 2, "checked_intervals": len(intervals), "fixture_events": 6003 if not production else None, "live_windows": evidence, "page_errors": errors}, ensure_ascii=False))
