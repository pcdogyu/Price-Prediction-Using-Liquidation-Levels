"""Run with Python and Playwright Chromium. No server or login needed."""
from datetime import date, timedelta
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect, sync_playwright


root = Path(__file__).resolve().parent
queries = []


def fixture(route):
    url = urlsplit(route.request.url)
    if url.path == "/gamma-stats":
        html = (root / "gamma-stats.html").read_text(encoding="utf-8")
        route.fulfill(content_type="text/html; charset=utf-8", body=html.replace("{{BASE}}", "/").replace("{{NAV}}", ""))
    elif url.path == "/api/v1/gamma-stats":
        queries.append(parse_qs(url.query))
        end = 1798704000000
        q = queries[-1]
        days = int(q["days"][0]) if "days" in q else (date.fromisoformat(q["to"][0]) - date.fromisoformat(q["from"][0])).days + 1
        start = end - days * 86400000
        points = [dict(Time=start + (end - start) * i // 100, Price=1500 + i,
                       Gamma=-.2 if i < 50 else .2, Crossing=1 if i == 50 else 0) for i in range(101)]
        empty = dict(N=0, Up=0, Above=[0, 0, 0])
        route.fulfill(json=dict(Source="BTC", Target="BTC", From=start, To=end, First=start, Last=end,
                                Horizon=60, Horizons=[60], Levels=[0], Changes=[0], CurrentBin=1,
                                Count=len(points), Line=points, Base=empty, Cross=[empty, empty],
                                Heat=[[empty], [empty]], Matrix=[[empty, empty]] * 2, Lags=[]))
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
    assert queries[0]["days"] == ["30"]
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
    yesterday = (today - timedelta(days=1)).isoformat()
    end.fill(yesterday)
    submit.click()
    expect(link).to_be_visible()
    assert queries[-1]["from"] == [earliest] and queries[-1]["to"] == [yesterday]
    assert "days" not in queries[-1]
    browser.close()
