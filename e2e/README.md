# E2E: provider checks and symbol lists

One Playwright test drives the deployed app the way a user does: GitHub login,
the quote-provider settings panel, every connection check, and the symbol
catalog behind hyperliquid, bybit and finam.

## Run

```bash
cd e2e
npm ci
npx playwright install --with-deps chromium   # first run on a fresh machine
E2E_GITHUB_USER=… E2E_GITHUB_PASS=… npx playwright test
```

`E2E_BASE_URL` overrides the target and defaults to `https://backtestthis.app/`.

Both credentials are required and are read from the environment only; no
username, password, session cookie or storage state is written to the
repository. `test-results/`, traces and reports are git-ignored.

## What it asserts

- GitHub login returns to the app and `GET /api/AuthMe` answers 200 for the
  signed-in login.
- The panel lists the finam, t-invest, hyperliquid and bybit cards.
- Every card's check button is pressed. A provider that answers the probe must
  report `ok` with `200`; a provider the panel declines to probe because it has
  no service token must say so and must not show a latency.
- The symbol catalog behind each of hyperliquid, bybit and finam is non-empty,
  both in the panel's own instrument count and in the Day-mode instrument
  picker the user browses.

Nothing is mocked. A failing check or an empty catalog fails the test with the
panel text, exchange codes, symbol counts and picker output printed.

## Backtest UI suite (mocked API)

The backtest redesign has its own credential-free suite. It drives the
development server with an in-memory API and clicks every button on every
backtest screen: bank tabs, filters, details dialog, new-strategy pipeline,
launch rail pickers, presets, params, history, progress, errors, results,
action log, trade breakdown, batch summary and the mobile rail toggle.

```bash
cd e2e
npm ci
npm run test:backtest
```

Playwright starts `dashboard` on port `5199` when it is not already running.
The suite lives in `backtest/`; `mock-api.mjs` holds the fixtures and the
request recorder. Every scenario runs across four projects: `monitor`
(1920×1080), `macbook13` (1440×900), `ipad` (820×1180, touch) and `iphone`
(390×844, touch). One test audits that no element escapes the viewport and
another checks long author handles at laptop widths.
