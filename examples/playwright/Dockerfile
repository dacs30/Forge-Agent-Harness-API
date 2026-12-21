FROM python:3.12-slim-bookworm

# Install the browser revision matched to the Python package at build time.
ENV PLAYWRIGHT_BROWSERS_PATH=/opt/playwright
# The bundled Node driver needs libatomic before it can install browser deps on arm64.
RUN apt-get update && apt-get install -y --no-install-recommends libatomic1 \
    && pip install --no-cache-dir playwright==1.66.1 \
    && python -m playwright install --with-deps --only-shell chromium \
    && rm -rf /var/lib/apt/lists/*
