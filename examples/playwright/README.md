# Offline Playwright environment

Build on the Docker host used by HaaS. The build downloads Python Playwright,
its matching Chromium headless shell and system libraries. If the server uses
`HAAS_ALLOWED_IMAGES`, include `haas-playwright:local` in the list.

```sh
docker build -t haas-playwright:local examples/playwright
```

Run from the repository root with Python 3 and `HAAS_API_KEY` set to a test
user's key. `HAAS_URL` defaults to `http://127.0.0.1:8080`; use HTTPS for a
remote server. Choose a directory without an existing `result.png`.

```sh
python3 examples/playwright/smoke.py
```

The example requests 1 CPU, 1024 MB RAM and no network. It clicks a button
on a local page, checks the result, downloads `result.png` via the files API
and deletes the environment. No browser installation is needed on the client.
These resources are for a single page, not parallel sessions. Use trusted
content only: the container runs as root without Chromium sandboxing.
