"""Optional real-browser options check; --production checks authenticated live data."""
import copy
import datetime
import json
import os
import pathlib
import sys
from urllib.parse import parse_qs, urlsplit

sys.stdout.reconfigure(encoding="utf-8")
if os.getenv("TEMP"):
    sys.path.insert(0, os.path.join(os.environ["TEMP"], "codex-browser-validation-deps"))
from playwright.sync_api import Error, expect, sync_playwright

base = sys.argv[1].rstrip("/")
production = "--production" in sys.argv
root = pathlib.Path(__file__).resolve().parents[2]
artifacts = root / "build"
artifacts.mkdir(exist_ok=True)
errors, records, held = [], [], []

with sync_playwright() as playwright:
    launch = {"headless": True}
    chrome = pathlib.Path(r"C:\Program Files\Google\Chrome\Application\chrome.exe")
    if chrome.exists():
        launch["executable_path"] = str(chrome)
    browser = playwright.chromium.launch(**launch)
    context = browser.new_context(viewport={"width": 1440, "height": 1100})
    context.add_init_script("""
      window.__testIntervals = [];
      window.setInterval = (fn, ms) => { window.__testIntervals.push({fn, ms}); return window.__testIntervals.length; };
      window.__testActiveRequests = 0;
      const originalFetch = window.fetch;
      window.fetch = async (...args) => {
        if (!String(args[0]).includes('/api/v1/options?')) return originalFetch(...args);
        window.__testActiveRequests++;
        try {
          const response = await originalFetch(...args);
          const json = response.json.bind(response);
          response.json = async () => { try { return await json(); } finally { window.__testActiveRequests--; } };
          return response;
        } catch (error) { window.__testActiveRequests--; throw error; }
      };
    """)
    page = context.new_page()
    page.on("pageerror", lambda error: errors.append(str(error)))
    if production:
        if base != "https://tvbot.lmitis.com/liquidation":
            raise ValueError("Unexpected production URL")
        credentials = root / "pem" / "admin_login.json"
        if not credentials.is_file():
            # Deployments may keep a single login list instead of a named file.
            candidates = list((root / "pem").glob("*.json"))
            if len(candidates) != 1:
                raise RuntimeError("Expected one login file in pem")
            credentials = candidates[0]
        entry = json.loads(credentials.read_text(encoding="utf-8-sig"))
        if isinstance(entry, list):
            entry = entry[0]
        login = context.request.post(base + "/auth/login", max_redirects=0,
                                     form={key: entry[key] for key in ("username", "password")})
        assert login.status in (302, 303)
        page.route("**/api/v1/user/theme", lambda route: route.fulfill(json={"theme": "light"}))

    if production:
        # A second request can straddle a minute boundary. Compare the chart
        # with the exact response it consumed, including during collection.
        with page.expect_response(base + "/api/v1/options?hours=24&btc_price=1", timeout=180000) as request:
            page.goto(base + "/options", wait_until="domcontentloaded")
        response = request.value
    else:
        response = context.request.get(base + "/api/v1/options?btc_price=1")
    assert response.status == 200
    baseline = response.json()
    assert baseline["data"]["hours"] == 24
    assert baseline["data"]["refresh_seconds"] == 60
    assert baseline["data"]["retention_days"] == 365
    assert baseline["data"]["dense_hours"] == 8760
    assert baseline["data"]["archive_minutes"] == 1
    assert [s["symbol"] for s in baseline["data"]["series"]] == ["BTCUSDT", "ETHUSDT"]
    state = {"failure": False, "custom": None, "hold": False}

    def fixture(route):
        query = parse_qs(urlsplit(route.request.url).query)
        hours = int(query["hours"][0])
        records.append(query)
        if state["hold"]:
            held.append(route)
            state["hold"] = False
            return
        if state["failure"]:
            route.fulfill(status=503, json={"detail": "fixture unavailable"})
            return
        packet = copy.deepcopy(state["custom"] or baseline)
        packet["data"]["hours"] = hours
        route.fulfill(status=200, json=packet)

    if not production:
        page.route(lambda url: urlsplit(url).path.endswith("/api/v1/options"), fixture)

    def loaded():
        expect(page.locator("#options-status")).to_contain_text("已加载", timeout=180000 if production else 30000)
        page.wait_for_function("() => window.__testActiveRequests === 0")
        expect(page.locator("#options-rows tr")).to_have_count(2)

    def refresh():
        page.locator("#options-refresh").click()
        loaded()

    if not production:
        page.goto(base + "/options", wait_until="domcontentloaded")
    loaded()
    expect(page.locator('.app-links a[aria-current=page]')).to_have_text("期权")
    assert page.locator("#options-hours").input_value() == "24"
    expect(page.locator("#options-window")).to_contain_text("窗口 24 小时")
    rendered = int(page.locator("#options-chart").get_attribute("data-points"))
    expected = sum(len(s["points"]) for s in baseline["data"]["series"])
    assert rendered == expected, (rendered, expected)
    assert page.evaluate("() => window.__testIntervals.some(item => item.ms === 60000)")
    assert page.locator("#options-hours").get_attribute("max") == "8760"
    expect(page.locator("#options-window")).to_contain_text("分钟数据保留 365 天")
    expect(page.locator("#options-status")).to_contain_text("每 1 分钟更新")
    assert baseline["data"]["btc_opens"]
    canvas = page.locator("#options-chart")
    start_cn = datetime.datetime.fromisoformat(canvas.get_attribute("data-range-start").replace("Z", "+00:00")).astimezone(datetime.timezone(datetime.timedelta(hours=8)))
    assert start_cn.hour == start_cn.minute == start_cn.second == 0
    page.locator("#options-today").click()
    expect(page.locator("#options-today")).to_have_attribute("aria-pressed", "false")
    eth = page.get_by_role("button", name="ETHUSDT Deribit")
    expect(eth).to_have_attribute("aria-pressed", "false")
    canvas.hover(position={"x": 400, "y": 390})
    expect(page.locator("#options-tooltip")).to_contain_text("USDT ·")
    expect(page.locator("#options-tooltip")).not_to_contain_text("ETHUSDT")
    if production:
        canvas.screenshot(path=str(artifacts / "options-btc-comparison.png"))
        print("BTC opens", len(baseline["data"]["btc_opens"]), page.locator("#options-up").inner_text(), page.locator("#options-down").inner_text())
    if production:
        now = datetime.datetime.now(datetime.timezone.utc)
        expect(page.locator(".option-card")).to_have_count(2)
        for series in baseline["data"]["series"]:
            card = page.locator("#options-" + series["underlying"].lower())
            insights = series["insights"]
            for label in ("Gamma Flip", "Gamma Wall", "24h 预期波幅", "上次交割", "下次交割", "操作参考"):
                expect(card).to_contain_text(label)
            plan = insights["plan"]
            panel = card.locator(".option-plan")
            expect(panel).to_contain_text("15 分钟收盘")
            expect(panel).to_contain_text("Deribit Gamma")
            if plan["price"].get("close"):
                expect(panel).to_contain_text(f"{plan['price']['close']:,.2f}")
                expect(panel).to_contain_text("回测确认")
            if plan["state"] == "confirmed":
                assert plan["deribit"] == "aligned" and plan["price"]["volume_ok"]
                assert plan["price"]["state"] == "held" and insights["confirmed"]
                expect(panel).to_contain_text("看多" if plan["price"]["direction"] == "up" else "看空")
            else:
                expect(panel).to_contain_text("观望")
            if insights["state"] == "ok" and insights["mark"] is not None:
                expect(card.locator(".option-price")).to_have_text(f"{insights['mark']:,.2f}")
                if insights["expiring"] is not None:
                    assert abs(insights["net"] - insights["expiring"] - insights["projected"]) < 1e-6
            point = series["latest"]
            assert series["state"] == "ok", series["state"]
            assert point and point["contracts"] == point["selected_contracts"]
            assert point["contracts"] == min(80, point["eligible_contracts"])
            assert not point.get("usdc_contracts")
            assert abs((point["call_gamma"] - point["put_gamma"]) / (point["call_gamma"] + point["put_gamma"]) - point["gamma"]) < 1e-12
            at = datetime.datetime.fromisoformat(point["time"].replace("Z", "+00:00"))
            assert (now - at).total_seconds() < 11 * 60
        print(json.dumps({"live": [{"symbol": s["symbol"], "gamma": s["latest"]["gamma"], "contracts": s["latest"]["contracts"], "time": s["latest"]["time"], "points": len(s["points"])} for s in baseline["data"]["series"]]}, ensure_ascii=False))
    else:
        expect(page.locator("#options-rows tr").nth(0)).to_contain_text("0.396667")
        expect(page.locator("#options-rows tr").nth(1)).to_contain_text("-0.396667")
        sample = copy.deepcopy(baseline)
        d = sample["data"]
        start = datetime.datetime(2026, 12, 24, tzinfo=datetime.timezone.utc)
        def slot(i):
            return start + datetime.timedelta(minutes=i)
        d.update({"from": slot(0).isoformat(), "to": slot(70).isoformat()})
        d["series"][1]["points"] = []
        pts = [{"time": slot(i).isoformat(), "gamma": v}
               for i, v in enumerate([-.1, 0, -.1, 0, .2, .3, -.2, .1, .1, -.2, None, .2]) if v is not None]
        pts[7]["state"] = "partial"
        pts[9]["usdc_contracts"] = 1
        d["series"][0]["points"] = pts
        d["btc_opens"] = [[int(slot(i).timestamp()*1000), v] for i,v in [(4, 100), (19, 102), (64, 99)]]
        state["custom"] = sample
        refresh()
        expect(page.locator("#options-up")).to_have_text("▲ 上穿 1 次")
        expect(page.locator("#options-down")).to_have_text("▼ 下穿 1 次")
        page.locator("#options-crossings summary").click()
        rows = page.locator("#options-cross-rows tr")
        expect(rows).to_have_count(2)
        expect(rows.first).to_contain_text("下穿")
        expect(rows.first.locator("td").nth(3)).to_have_text("—")
        expect(rows.last).to_contain_text("+2.00%")
        expect(rows.last).to_contain_text("-1.00%")
        canvas.hover(position={"x": 66 + (canvas.bounding_box()["width"]-84)*4/70, "y": 390})
        expect(page.locator("#options-tooltip")).to_contain_text("▲ 上穿")
        expect(page.locator("#options-tooltip")).to_contain_text("100.00 USDT")
        page.locator("#options-crossings summary").click()
        # Count coloured dash runs on each crossing column. With a missing
        # candle there must be a zero marker but no price connector.
        runs = """canvas => [4,6].map((m,k)=>{
          const ctx=canvas.getContext('2d'), x=Math.round(66+(canvas.width-84)*m/70);
          const pixels=ctx.getImageData(x-2,0,5,canvas.height).data;
          const hex=getComputedStyle(canvas).getPropertyValue(k?'--cross-down':'--cross-up').trim();
          const rgb=hex.slice(1).match(/../g).map(v=>parseInt(v,16));
          let last=false, n=0;
          for(let y=0;y<canvas.height;y++){
            const hit=[0,1,2,3,4].some(dx=>{
              const i=(y*5+dx)*4;
              return pixels[i+3]>55 && rgb.every((v,c)=>Math.abs(pixels[i+c]-v)<6);
            });
            if(hit && !last)n++;
            last=hit;
          }
          return n;
        })"""
        up, down = canvas.evaluate(runs)
        assert up > 10 and down == 1, (up, down)
        for point in pts:
            point["observed_at"] = point["time"]
        d["btc_opens"] = [[int(slot(i).timestamp()*1000), v] for i,v in [(4, 95), (5, 100), (6, 99), (7, 102)]]
        page.locator("#options-fortnight").click()
        loaded()
        assert records[-1]["hours"] == ["336"]
        expect(page.locator("#options-coverage")).to_contain_text("覆盖不完整")
        result = page.locator("#options-replay-rows tr").first.locator("td")
        expect(result.nth(1)).to_have_text("1 / 1")
        expect(result.nth(2)).to_have_text("1 / 1")
        expect(result.nth(4)).to_have_text("+1.86%")
        assert min(canvas.evaluate(runs)) > 10
        assert not page.locator("#options-fortnight").get_attribute("aria-busy")
        state["custom"] = None
        page.locator("#options-today").click()
        loaded()
        expect(page.locator("#options-replay")).to_be_hidden()
        page.locator("#options-today").click()
        eth.click()
        canvas.hover(position={"x": 400, "y": 120})
        expect(page.locator("#options-tooltip")).to_contain_text("BTCUSDT")
        expect(page.locator("#options-tooltip")).to_contain_text("ETHUSDT")
        btc = page.get_by_role("button", name="BTCUSDT Deribit")
        tooltip = page.locator("#options-tooltip")
        before = len(records)
        btc.locator("i").click()
        expect(btc).to_have_attribute("aria-pressed", "false")
        canvas.hover(position={"x": 400, "y": 120})
        expect(tooltip).to_contain_text("ETHUSDT")
        expect(tooltip).not_to_contain_text("BTCUSDT")
        eth.press("Space")
        canvas.hover(position={"x": 400, "y": 120})
        expect(tooltip).to_contain_text("BTC 永续")
        expect(tooltip).not_to_contain_text("ETHUSDT")
        expect(page.locator(".options-zero")).to_be_visible()
        btc.click()
        assert len(records) == before
        refresh()
        expect(eth).to_have_attribute("aria-pressed", "false")
        canvas.hover(position={"x": 400, "y": 120})
        expect(tooltip).to_contain_text("BTCUSDT")
        expect(tooltip).not_to_contain_text("ETHUSDT")
        eth.press("Enter")
        expect(eth).to_have_attribute("aria-pressed", "true")
        for hours in (1, 72, 336, 8760):
            page.locator("#options-hours").fill(str(hours))
            page.locator("#options-hours").dispatch_event("change")
            loaded()
            expect(page.locator("#options-window")).to_contain_text(f"窗口 {hours} 小时")
        assert records[-1] == {"hours": ["8760"], "btc_price": ["1"], "compact": ["1"]}
        # A long gap connects both observations, without increasing the point count.
        sparse = copy.deepcopy(baseline)
        sparse["data"].update({"from": "2026-12-24T16:00:00Z", "to": "2026-12-25T20:30:00Z"})
        for series, sign in zip(sparse["data"]["series"], (1, -1)):
            series["points"] = [{"time": "2026-12-25T00:00:00Z", "gamma": sign * 0.125},
                                {"time": "2026-12-25T12:30:00Z", "gamma": sign * 0.375}]
        state["custom"] = sparse
        refresh()
        expect(canvas).to_have_attribute("data-points", "4")
        expect(page.locator("#options-gap-note")).to_be_visible()
        width = canvas.bounding_box()["width"]
        middle = 66 + (width - 84) * 375 / 1230
        canvas.hover(position={"x": middle, "y": 120})
        for value in ("BTCUSDT 0.250000", "ETHUSDT -0.250000"):
            expect(page.locator("#options-tooltip")).to_contain_text(value + "（线性估算）")
        # Inspect both lines between endpoints, away from the grid.
        line_pixels = """(canvas, x) => {
          const ctx = canvas.getContext('2d');
          const pixels = ctx.getImageData(Math.floor(x)-2, 28, 5, Math.round(canvas.height*.56)-28).data;
          return [1,-1].map(dir => pixels.some((v,i) => i%4===0 && pixels[i+3]>60 &&
            pixels[i+1]-v>28 && (pixels[i+2]-v)*dir>18));
        }"""
        assert canvas.evaluate(line_pixels, middle) == [True, True]
        # Only the enabled line should remain after a zoom and legend click.
        original = canvas.get_attribute("data-range-start")
        canvas.dispatch_event("wheel", {"deltaY": -100, "clientX": canvas.bounding_box()["x"] + middle})
        zoomed = canvas.get_attribute("data-range-start")
        assert zoomed != original
        btc.click()
        assert canvas.get_attribute("data-range-start") == zoomed
        assert canvas.evaluate(line_pixels, middle) == [False, True]
        btc.click()
        canvas.dblclick()
        # Gaps contain no synthetic points, including in the oldest history.
        gap = copy.deepcopy(baseline)
        gap["data"].update({"from": "2026-01-01T00:00:00Z", "to": "2027-01-01T00:00:00Z"})
        for series, sign in zip(gap["data"]["series"], (1, -1)):
            series["points"] = [{"time": "2026-01-01T00:00:00Z", "gamma": 0},
                                {"time": "2026-01-01T00:01:00Z", "gamma": sign * 0.125},
                                {"time": "2026-12-31T23:57:00Z", "gamma": sign * 0.25}]
        state["custom"] = gap
        refresh()
        assert "since" not in records[-1]
        expect(canvas).to_have_attribute("data-points", "6")
        expect(page.locator("#options-status")).to_contain_text("已加载 6 个点")
        expect(page.locator("#options-gap-note")).to_be_visible()
        # Shift one minute. Drop expired data, replace the overlapping sample
        # and keep the older measurement outside the response.
        gap["data"].update({"from": "2026-01-01T00:01:00Z", "to": "2027-01-01T00:01:00Z"})
        for series, sign in zip(gap["data"]["series"], (1, -1)):
            series["points"] = [{"time": "2026-12-31T23:57:00Z", "gamma": sign * 0.375},
                                {"time": "2027-01-01T00:00:00Z", "gamma": sign * 0.5}]
        page.evaluate("() => window.__testIntervals.find(item => item.ms === 60000).fn()")
        loaded()
        assert records[-1]["since"] == [str(int(datetime.datetime(
            2026, 12, 31, 23, 55, tzinfo=datetime.timezone.utc).timestamp() * 1000))]
        expect(canvas).to_have_attribute("data-points", "6")
        canvas.hover(position={"x": 66, "y": 120})
        expect(page.locator("#options-tooltip")).to_contain_text("BTCUSDT 0.125000")
        expect(page.locator("#options-tooltip")).to_contain_text("ETHUSDT -0.125000")
        state["custom"] = None
        refresh()
        assert "since" not in records[-1]
        # Failed updates preserve both the chart and table; the button retries.
        before = page.locator("#options-rows").inner_text()
        state["failure"] = True
        page.locator("#options-refresh").click()
        expect(page.locator("#options-error")).to_contain_text("fixture unavailable")
        expect(page.locator("#options-status")).to_contain_text("保留上次")
        assert page.locator("#options-rows").inner_text() == before
        state["failure"] = False
        refresh()
        expect(page.locator("#options-error")).to_be_hidden()
        # An old, delayed window must not replace the latest selection.
        state["hold"] = True
        page.locator("#options-hours").fill("2")
        page.locator("#options-hours").dispatch_event("change")
        page.wait_for_function("() => document.querySelector('#options-status').textContent.includes('正在读取')")
        page.wait_for_timeout(100)
        assert held
        page.locator("#options-hours").fill("24")
        page.locator("#options-hours").dispatch_event("change")
        loaded()
        try:
            held.pop().fulfill(status=200, json=baseline)
        except Error:
            pass  # Aborted requests may already have been discarded by Chrome.
        expect(page.locator("#options-window")).to_contain_text("窗口 24 小时")
        custom = copy.deepcopy(baseline)
        custom["data"]["series"][0]["latest"]["gamma"] = 0
        custom["data"]["series"][0]["state"] = "partial"
        custom["data"]["series"][0]["last_error"] = "Deribit upstream unavailable"
        custom["data"]["series"][1]["latest"] = None
        custom["data"]["series"][1]["state"] = "unavailable"
        custom["data"]["series"][1]["points"] = []
        custom["data"]["series"][0]["points"][0]["gamma"] = 1
        custom["data"]["series"][0]["points"][1]["gamma"] = -1
        state["custom"] = custom
        refresh()
        expect(page.locator("#options-rows tr").nth(0)).to_contain_text("0.000000")
        expect(page.locator("#options-rows tr").nth(0)).to_contain_text("保留上次成功数据")
        expect(page.locator("#options-rows tr").nth(1)).to_contain_text("等待采集")
        expect(page.locator("#options-rows tr").nth(1).locator("td").nth(2)).to_have_text("—")
        assert "NaN" not in page.locator("main").inner_text()
        for series in custom["data"]["series"]:
            series["latest"] = None
            series["state"] = "unavailable"
            series["points"] = []
            series.pop("last_error", None)
        state["custom"] = custom
        refresh()
        expect(page.locator("#options-status")).to_contain_text("已加载 0 个点")
        expect(page.locator("#options-chart")).to_have_attribute("data-points", "0")
        expect(page.locator("#options-gap-note")).to_be_hidden()
        expect(page.locator("#options-rows tr").nth(0).locator("td").nth(2)).to_have_text("—")
        state["custom"] = None
        refresh()

    # Both themes and narrow viewports must retain the legend, readable text, and contained table.
    if production:
        page.locator("#options-hours").fill("8760")
        with page.expect_response(base + "/api/v1/options?hours=8760&btc_price=1&compact=1", timeout=180000) as request:
            page.locator("#options-hours").dispatch_event("change")
        loaded()
        expect(page.locator("#options-window")).to_contain_text("窗口 8760 小时")
        annual = request.value.json()["data"]
        assert annual["hours"] == 8760
        annual_count = sum(len(s["points"]) for s in annual["series"])
        expect(page.locator("#options-chart")).to_have_attribute("data-points", str(annual_count))
        print(page.locator("#options-status").inner_text())
    mode = "live" if production else "fixture"
    for width in (1440, 390):
        page.set_viewport_size({"width": width, "height": 1100})
        for theme in ("dark", "light"):
            page.evaluate("theme => window.LiquidationTheme.set(theme)", theme)
            assert page.evaluate("() => document.documentElement.scrollWidth <= window.innerWidth")
            assert page.locator("#options-chart").bounding_box()["width"] <= width
            for name in ("BTCUSDT Deribit", "ETHUSDT Deribit", "0 轴"):
                expect(page.locator(".options-legend")).to_contain_text(name)
            page.locator("main").screenshot(path=str(artifacts / f"options-{mode}-{width}-{theme}.png"))
    assert not errors, errors
    print(json.dumps({"status": "passed", "mode": mode, "screenshots": 4, "requests": records}, ensure_ascii=False))
    if production:
        context.request.post(base + "/auth/logout", max_redirects=0)
    browser.close()
