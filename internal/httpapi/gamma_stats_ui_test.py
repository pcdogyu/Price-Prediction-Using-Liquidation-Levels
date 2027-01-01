"""Run with Python and Playwright Chromium. No server or login needed."""
from datetime import date, timedelta
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect, sync_playwright


root = Path(__file__).resolve().parent
queries = []
saved = []
maker = dict(State="ok", Time=1798703700000, NetGEXUSD=-1109021.16)


def volatility_grid(step):
    levels = ([-.6, -.4, -.2, 0, .2, .4, .6] if step == 200 else
              [-.4, -.3] + [i / 1000 for i in range(-200, 201, step)] + [.3, .4])
    counts = [0, 9, 10, 29, 30, 99, 100]
    rows = [dict(N=n, Range=10 if n == 9 else n / 100, RV=n / 200, Above=[n, n / 2, 0])
            for n in counts + [0] * (len(levels) + 1 - len(counts))]
    return dict(Levels=levels, Rows=rows)


def probability_grid(vol, step):
    levels = vol["Levels"]
    current = sum(x <= .2313 for x in levels)
    empty = dict(N=0, Up=0)
    heat = [[empty] for _ in vol["Rows"]]
    changes = [i / 1000 for i in range(-200, 201, step)]
    matrix = [[empty] * (len(changes) + 1) for _ in vol["Rows"]]
    heat[current][0] = dict(N=len(heat), Up=50, Days=4, Mean=1)
    matrix[current][sum(x <= .05 for x in changes)] = dict(N=8, Up=75, Days=3, Mean=2)
    matrix[current - 1][changes.index(0)] = dict(N=3, Up=0, Days=2, Mean=-1)
    return dict(Levels=levels, Changes=changes, CurrentBin=current, Heat=heat, Matrix=matrix)


def fixture(route):
    url = urlsplit(route.request.url)
    if url.path == "/gamma-stats":
        html = (root / "gamma-stats.html").read_text(encoding="utf-8")
        route.fulfill(content_type="text/html; charset=utf-8", body=html.replace("{{BASE}}", "/").replace("{{NAV}}", ""))
    elif url.path == "/api/v1/user/gamma-preferences":
        if route.request.method == "PUT":
            saved.append(route.request.post_data_json)
        route.fulfill(json=saved[-1] if saved else dict(mode="ETH", direction="BTC", period="24h"))
    elif url.path == "/api/v1/gamma-stats":
        queries.append(parse_qs(url.query))
        end = 1798704000000
        q = queries[-1]
        if "hours" in q:
            start = end - int(q["hours"][0]) * 3600000
        else:
            days = int(q["days"][0]) if "days" in q else (date.fromisoformat(q["to"][0]) - date.fromisoformat(q["from"][0])).days + 1
            start = end - days * 86400000
        points = [dict(Time=start + (end - start) * i // 100, Price=1500 + i,
                       Gamma=-.2 if i < 50 else .2, Crossing=1 if i == 50 else 0) for i in range(101)]
        empty = dict(N=0, Up=0, Above=[0, 0, 0])
        vol = {label: volatility_grid(step) for label, step in
               [("0.025", 25), ("0.05", 50), ("0.10", 100), ("0.20", 200)]}
        grids = {label: probability_grid(grid, round(float(label) * 1000)) for label, grid in vol.items()}
        default = grids.pop("0.05")
        route.fulfill(json=dict(Source=q["source"][0], Target=q["target"][0], From=start, To=end, First=start, Last=end,
                                Current=.2313, Delta=.05, MarketMaker=maker,
                                Horizon=60, Horizons=[60],
                                Count=len(points), Line=points, Base=dict(N=277), Cross=[empty, empty],
                                Volatility=vol, OtherGrids=grids, Lags=[], **default))
    elif url.path in ("/assets/gamma-stats.js", "/assets/gamma-stats.css", "/assets/pages.css", "/assets/theme.css"):
        route.fulfill(path=root / Path(url.path).name)
    else:
        route.fulfill(body="")


def time_labels(svg):
    return [s for s in svg.locator("text").all_text_contents() if ":" in s or s.count("-") == 2]


with sync_playwright() as pw:
    browser = pw.chromium.launch()
    page = browser.new_page(viewport={"width": 1440, "height": 1100})
    page.route("**/*", fixture)
    page.goto("https://chart.invalid/gamma-stats")
    gamma, price = page.locator("#line svg"), page.locator("#priceLine svg")
    link = page.locator("#crossLinks")
    toggle = page.get_by_role("button", name="连线", exact=True)
    expect(price).to_be_visible()
    precision = page.get_by_role("group", name="网格精度", exact=True)
    rows = page.locator("#vol tbody tr")
    expect(precision.locator('[aria-pressed=true]')).to_have_text("0.05")
    expect(rows).to_have_count(14)
    expect(rows.nth(6)).to_contain_text("0 ～ 0.05")
    expect(rows.last).to_contain_text("—")
    for i, hint in enumerate(["仅观察", "谨慎参考", "谨慎参考", "常规", "常规", "重点关注"], 1):
        expect(rows.nth(-i-1).locator("small")).to_have_text(hint)
    intensities = rows.evaluate_all("""rs => rs.reverse().map(r =>
        Array.from(r.cells).slice(2).map(c => c.style.getPropertyValue('--intensity')))""")
    assert not any(intensities[0] + intensities[1])
    assert intensities[6] == ["32%"] * 4 + [""] and intensities[2][0] == "3.2%"
    for step, count in [("0.025", 22), ("0.20", 8), ("0.10", 10)]:
        button = precision.get_by_role("button", name=step, exact=True)
        button.press("Space")
        expect(button).to_have_attribute("aria-pressed", "true")
        expect(button).to_be_focused()
        expect(rows).to_have_count(count)
    for table in ("heat", "matrix"):
        rail = page.locator("#" + table + "Precision")
        grid = page.locator("#" + table)
        expect(rail.locator('[aria-pressed=true]')).to_have_text("0.05")
        expect(grid.locator("tbody tr")).to_have_count(14)
        expect(grid.locator("tbody tr").nth(6)).to_contain_text("0 ～ 0.05")
        for step, count in [("0.05", 14), ("0.10", 10), ("0.025", 22), ("0.20", 8)]:
            button = rail.get_by_role("button", name=step, exact=True)
            button.press("Space")
            expect(button).to_be_focused()
            expect(button).to_have_attribute("aria-pressed", "true")
            expect(grid.locator("tbody tr")).to_have_count(count)
            label = "0.2 ～ 0.4" if step == "0.20" else "0.2 ～ 0.3"
            expect(grid.locator(".detail b")).to_contain_text(label)
            expect(rows).to_have_count(10)
            if table == "heat":
                expect(page.locator("#pair")).to_contain_text(label)
                expect(page.locator("#summary .metric").last).to_contain_text(f"{count} / 277")
                expect(page.locator("#matrix tbody tr")).to_have_count(14)
            else:
                expect(page.locator("#heat tbody tr")).to_have_count(8)
                cols = {"0.025": 18, "0.05": 10, "0.10": 6, "0.20": 4}[step]
                expect(grid.locator("thead th")).to_have_count(cols + 1)
                expect(grid.locator("thead th").nth(1)).to_have_text("< -0.2")
                expect(grid.locator("thead th").last).to_have_text("≥ 0.2")
                expected = {"0.025": "0.05 ～ 0.075", "0.05": "0.05 ～ 0.1",
                            "0.10": "0 ～ 0.1", "0.20": "0 ～ 0.2"}[step]
                expect(grid.locator(".detail b")).to_contain_text(expected)
                grid.locator(f'button[data-col="{cols // 2 - 1}"]:enabled').click()
                expect(grid.locator(".detail")).to_contain_text("3 / 2 天")
                expect(grid.locator(".detail b")).to_contain_text(f"-{float(step)} ～ 0")
    assert len(queries) == 1
    metrics = page.locator("#summary .metric")
    expect(metrics).to_have_count(5)
    index = metrics.nth(1)
    expect(metrics.first).to_contain_text("+0.2313")
    expect(index).to_contain_text("做市商指数")
    expect(index.locator("strong")).to_have_text("追涨杀跌")
    expect(index.locator("small")).to_contain_text("-110.90 万美元")
    for width in (1440, 1024, 390, 320):
        page.set_viewport_size({"width": width, "height": 1000})
        left, right = metrics.first.bounding_box(), index.bounding_box()
        assert left["x"] + left["width"] < right["x"] and left["y"] == right["y"]
        assert metrics.evaluate_all("items => items.every(m => m.scrollWidth <= m.clientWidth)")
        assert page.locator(".gs-head .rail").evaluate_all("rails => rails.every(r => r.scrollWidth <= r.clientWidth)")
        for step in ("0.025", "0.05", "0.10", "0.20"):
            page.locator("#matrixPrecision").get_by_role("button", name=step, exact=True).click()
            assert page.locator("#matrix th").evaluate_all("ths => ths.every(t => t.scrollWidth <= t.clientWidth)")
            selected = page.locator("#matrix button[aria-pressed=true]").bounding_box()
            scroll = page.locator("#matrix .scroll").bounding_box()
            sticky = page.locator("#matrix th").first.bounding_box()
            assert sticky["x"] + sticky["width"] <= selected["x"]
            assert selected["x"] + selected["width"] <= scroll["x"] + scroll["width"]
    page.set_viewport_size({"width": 1440, "height": 1100})
    expect(link).to_be_visible()
    expect(link.locator("line")).to_have_count(1)
    toggle.click()
    expect(link).to_be_hidden()
    expect(page.locator(".cross-dot")).to_have_count(2)
    page.get_by_role("button", name="合并").click()
    expect(price).to_be_hidden()
    expect(link).to_be_hidden()
    toggle.press("Space")
    expect(link).to_be_visible()
    page.get_by_role("button", name="分拆").click()
    expect(toggle).to_have_attribute("aria-pressed", "false")
    toggle.click()
    assert not saved and queries[0] == dict(source=["ETH"], target=["ETH"], hours=["24"])
    expect(page.locator("#modes > button[aria-pressed=true]")).to_have_text("ETH")
    expect(page.locator("#ranges [aria-pressed=true]")).to_have_text("24小时")
    for label, days in [("2周", "14"), ("3周", "21"), ("180天", "180"), ("1年", "365")]:
        button = page.get_by_role("button", name=label, exact=True)
        button.click()
        expect(link).to_be_visible()
        expect(button).to_have_attribute("aria-pressed", "true")
        expect(button).not_to_have_attribute("aria-busy", "true")
        assert queries[-1]["days"] == [days]

    full = time_labels(gamma)
    assert full[0] == "2025-12-31" and full[-1] == "2026-12-31"
    gamma.hover()
    page.mouse.wheel(0, -100)
    expect(price).to_have_class("zoomed")
    zoomed = time_labels(gamma)
    assert zoomed != full and zoomed == time_labels(price)
    price.hover()
    page.mouse.down()
    box = price.bounding_box()
    page.mouse.move(box["x"] + box["width"] * .56, box["y"] + box["height"] / 2, steps=5)
    page.mouse.up()
    expect(gamma.locator("text").filter(has_text=zoomed[0])).to_have_count(0)
    assert time_labels(gamma) == time_labels(price)
    expect(link).to_be_visible()
    link_x = link.locator("line").evaluate("line => line.getBoundingClientRect().x")
    for dot in page.locator(".cross-dot").all():
        circle = dot.bounding_box()
        assert abs(circle["x"] + circle["width"] / 2 - link_x) < 1
    price.dblclick()
    expect(gamma.locator("text").filter(has_text=full[0])).to_have_count(1)
    assert time_labels(gamma) == time_labels(price) == full
    assert len(queries) == 5
    expect(page.locator("#heat tbody tr")).to_have_count(8)
    expect(page.locator("#matrix tbody tr")).to_have_count(8)
    expect(precision.locator('[aria-pressed=true]')).to_have_text("0.10")
    expect(rows).to_have_count(10)

    page.get_by_role("button", name="自定义").click()
    expect(link).to_be_visible()
    start, end = page.locator("#from"), page.locator("#to")
    today = date.fromisoformat(end.get_attribute("max"))
    earliest = (today - timedelta(days=365)).isoformat()
    assert start.get_attribute("min") == end.get_attribute("min") == earliest
    start.fill(earliest)
    submit = page.get_by_role("button", name="查询", exact=True)
    submit.click()
    expect(page.locator("#status")).to_contain_text("最多 365 天")
    assert len(queries) == 6
    assert len(saved) == 5
    yesterday = (today - timedelta(days=1)).isoformat()
    end.fill(yesterday)
    submit.click()
    expect(link).to_be_visible()
    assert queries[-1]["from"] == [earliest] and queries[-1]["to"] == [yesterday]
    assert "days" not in queries[-1]
    for status, net, mode, hint in [
        ("ok", 876368.67, "高抛低吸", "+87.64 万美元"),
        ("ok", 0, "中性", "0.00 美元"),
        ("ok", -.0001, "追涨杀跌", "-1.00e-4 美元"),
        ("partial", 100, "—", "合约覆盖不全"),
        ("stale", -1, "—", "数据已过期"),
        ("unavailable", None, "—", "暂无数据"),
    ]:
        maker.update(State=status, NetGEXUSD=net)
        page.get_by_role("button", name="刷新数据").click()
        expect(metrics.first).to_contain_text("期末 ETH Gamma")
        expect(index.locator("strong")).to_have_text(mode)
        expect(index.locator("small")).to_contain_text(hint)
    assert len(saved) == 6
    page.reload()
    expect(price).to_be_visible()
    expect(start).to_have_value(earliest)
    expect(end).to_have_value(yesterday)
    assert queries[-1]["from"] == [earliest] and queries[-1]["to"] == [yesterday]
    page.get_by_role("button", name="BTC", exact=True).click()
    page.get_by_role("button", name="4小时", exact=True).click()
    expect(price).to_be_visible()
    page.reload()
    expect(price).to_be_visible()
    expect(page.locator("#modes > button[aria-pressed=true]")).to_have_text("BTC")
    expect(page.locator("#ranges [aria-pressed=true]")).to_have_text("4小时")
    assert queries[-1] == dict(source=["BTC"], target=["BTC"], hours=["4"])
    page.get_by_role("button", name="双币关联", exact=True).click()
    page.locator("#directions button").last.click()
    expect(price).to_be_visible()
    page.reload()
    expect(price).to_be_visible()
    assert queries[-1] == dict(source=["ETH"], target=["BTC"], hours=["4"])
    page.route("**/user/gamma-preferences", lambda route: route.fulfill(status=503), times=1)
    retry = page.get_by_role("button", name="12小时", exact=True)
    retry.click()
    expect(page.locator("#preferenceError")).to_be_visible()
    expect(retry).not_to_have_attribute("aria-busy", "true")
    retry.click()
    expect(page.locator("#preferenceError")).to_be_hidden()
    assert saved[-1]["period"] == "12h"
    browser.close()
