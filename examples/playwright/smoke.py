"""Run an offline Chromium smoke test through the HaaS REST API."""

import json
import os
from pathlib import Path
from urllib.request import Request, urlopen

BASE = os.getenv("HAAS_URL", "http://127.0.0.1:8080").rstrip("/") + "/v1/environments/"
KEY = os.environ["HAAS_API_KEY"]
SCRIPT = """
from playwright.sync_api import sync_playwright

with sync_playwright() as p:
    browser = p.chromium.launch()
    page = browser.new_page()
    page.set_content('<button onclick="this.textContent=42">Calculate</button>')
    page.get_by_role('button').click()
    assert page.get_by_text('42').is_visible()
    page.screenshot(path='/tmp/result.png')
    browser.close()
"""


def request(method, path, payload=None):
    headers = {"Authorization": f"Bearer {KEY}", "Content-Type": "application/json"}
    data = json.dumps(payload).encode() if payload is not None else None
    with urlopen(Request(BASE + path, data, headers, method=method), timeout=90) as response:
        return response.read()


spec = {"image": "haas-playwright:local", "network_policy": "none", "cpu": 1, "memory_mb": 1024}
env = json.loads(request("POST", "", spec))["id"]
try:
    output = request("POST", env + "/exec", {"command": ["python", "-c", SCRIPT]})
    events = [json.loads(line) for line in output.splitlines()]
    if not events or events[-1].get("stream") != "exit" or events[-1].get("data") != "0":
        raise RuntimeError(output.decode())
    png = request("GET", env + "/files/content?path=/tmp/result.png")
    if not png.startswith(b"\x89PNG\r\n\x1a\n"):
        raise ValueError("Expected a PNG screenshot")
    with Path("result.png").open("xb") as artifact:
        artifact.write(png)
    print(f"Downloaded result.png ({len(png)} bytes)")
finally:
    request("DELETE", env)
