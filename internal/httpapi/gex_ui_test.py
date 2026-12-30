"""Run a local chart fixture, or pass --production for the authenticated smoke test."""
import datetime
import json
import math
import os
import pathlib
import sys
import time
from urllib.parse import parse_qs, urlsplit

sys.stdout.reconfigure(encoding="utf-8")
if os.getenv("TEMP"):
    sys.path.insert(0, os.path.join(os.environ["TEMP"], "codex-browser-validation-deps"))
from playwright.sync_api import expect, sync_playwright

production = "--production" in sys.argv
base = "https://tvbot.lmitis.com/liquidation/" if production else "http://localhost/"
here = pathlib.Path(__file__).resolve().parent
root = here.parents[1]
now = int(time.time()) // 60 * 60000
symbols = ["BTCUSDT", "ETHUSDT"]


def iso(ms):
    return datetime.datetime.fromtimestamp(ms / 1000, datetime.timezone.utc).isoformat()


def fixture(route):
    url = urlsplit(route.request.url)
    params = parse_qs(url.query)
    if url.path == "/options":
        html = (here / "options.html").read_text("utf8").replace("{{BASE}}", "/").replace("{{NAV}}", "")
        route.fulfill(body=html, content_type="text/html; charset=utf-8")
    elif url.path.startswith("/assets/"):
        path = here / pathlib.Path(url.path).name
        if path.name in ("options.js", "gex.js", "options.css", "pages.css", "theme.css"):
            route.fulfill(path=path)
        else:
            route.fulfill(body="", content_type="text/javascript")
    elif url.path.endswith("binance-gex"):
        step = {"1m": 1, "5m": 5, "15m": 15, "30m": 30, "1h": 60}[params["interval"][0]] * 60000
        series = []
        for j, sym in enumerate(symbols):
            pts = [dict(start_ms=t, end_ms=t+step, value=math.sin(t/step/3 + j)*10000/(j+1),
                        state="ok", valid=step//60000, expected=step//60000)
                   for t in range((now-86400000)//step*step, now, step)]
            series.append(dict(symbol=sym, points=pts, latest_ms=now-60000))
        route.fulfill(json={"data": {"series": series}})
    elif url.path.endswith("/options"):
        hours = int(params["hours"][0])
        series = [dict(symbol=s, underlying=s[:3], state="ok", points=[
            dict(time=iso(now - i*60000), gamma=math.sin(i/39+j)*0.1)
            for i in range(hours*60, -1, -1)]) for j, s in enumerate(symbols)]
        route.fulfill(json={"data": {"from": iso(now-hours*3600000), "to": iso(now), "hours": hours,
                                     "refresh_seconds": 60, "retention_days": 365, "series": series}})
    else:
        route.fulfill(json={"results": [], "from": iso(now), "to": iso(now)})


with sync_playwright() as pw:
    chrome = pathlib.Path(r"C:\Program Files\Google\Chrome\Application\chrome.exe")
    browser = pw.chromium.launch(executable_path=str(chrome) if chrome.exists() else None)
    context = browser.new_context(viewport={"width": 1350, "height": 980})
    page = context.new_page()
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    if production:
        entry = json.loads((root / "pem/admin_login.json").read_text("utf-8-sig"))
        if isinstance(entry, list):
            entry = entry[0]
        assert context.request.post(base+"auth/login", max_redirects=0,
                                    form={k: entry[k] for k in ("username", "password")}).status in (302, 303)
    else:
        page.route("**/*", fixture)
    page.goto(base+"options", wait_until="domcontentloaded")
    expect(page.locator("#options-status")).to_contain_text("已加载", timeout=60000)
    upper, top = page.locator("#options-chart"), page.locator("#gex-top")
    expect(page.locator("#gex-status")).to_contain_text("最近结算", timeout=30000)
    def check():
        assert upper.get_attribute("data-range-start") == top.get_attribute("data-range-start")
        assert upper.get_attribute("data-range-end") == top.get_attribute("data-range-end")

    check()
    assert int(top.get_attribute("data-points")) > 0
    first = top.get_attribute("data-range-start")
    top.hover(position={"x": 400, "y": 100})
    expect(page.locator(".gex-hair:visible")).to_have_count(3)
    top.dispatch_event("wheel", {"deltaY": -100, "clientX": top.bounding_box()["x"]+400})
    check()
    assert first != top.get_attribute("data-range-start")
    page.locator("#gex-linked").uncheck()
    top.dblclick()
    assert first == top.get_attribute("data-range-start") != upper.get_attribute("data-range-start")
    page.locator("#gex-linked").check()
    check()
    upper.dblclick()
    check()
    top.press("ArrowLeft")
    expect(page.locator(".gex-plot .options-tooltip").first).to_be_visible()
    for layout in ("one", "pair", "split"):
        page.select_option("#gex-layout", layout)
        expect(page.locator(".gex-plot:visible")).to_have_count(2 if layout == "split" else 1)
        if layout == "one":
            page.click("#gex-symbol [value=ETHUSDT]")
            assert "ETH" in top.get_attribute("aria-label")
    for group, value in (("metric", "trade"), ("sign", "call_put"), ("sign", "taker"), ("metric", "net"),
                         ("period", "1m"), ("period", "15m"), ("period", "30m"), ("period", "1h"),
                         ("period", "5m"), ("metric", "oi")):
        with page.expect_response(lambda r: "binance-gex?" in r.url and
                                  parse_qs(urlsplit(r.url).query).get("interval" if group == "period" else group) == [value]) as result:
            page.click(f"#gex-{group} button[value='{value}']")
        assert result.value.status == 200
        expect(page.locator("#gex-status")).to_contain_text("最近结算")
        check()
    if not production:
        (root / "build").mkdir(exist_ok=True)
        page.locator("#gex").screenshot(path=root/"build/gex_test.png")
    page.set_viewport_size({"width": 375, "height": 812})
    page.wait_for_timeout(250)
    assert page.locator("#gex").evaluate("e => e.scrollWidth <= e.clientWidth+1")
    assert not errors, errors
    print("GEX UI passed", "live" if production else "fixture", top.get_attribute("aria-label"))
    browser.close()
