---
name: openalgo-cli
description: >-
  Use the OpenAlgo CLI (`openalgo`), the command line for a self-hosted
  OpenAlgo server that trades through the user's own broker. Use when the user
  wants to place, modify or cancel orders, square off or flatten positions,
  check positions, holdings, funds, P&L, margin or brokerage charges, get
  quotes, historical candles, option chains or Greeks, stream live prices, open
  a chart, backtest a portfolio or SIP, see sector rotation, run strategies, or
  send Telegram, WhatsApp, Slack or Discord alerts from a terminal, script, CI
  job or AI agent. Also use it to install or update the CLI, set up the API key
  and profiles, or check sandbox (analyzer) mode. Works with stocks, futures
  and options (F&O), commodities, currency and crypto on every exchange the
  server supports, for example NSE, BSE, NFO and MCX. Keywords: openalgo, algo
  trading, stock market, intraday, broker API, market data.
compatibility: Requires a running OpenAlgo server and its API key. Prebuilt binaries for macOS 12+, Windows 10+ and Linux; Go 1.26+ only for go install.
---

# OpenAlgo CLI

`openalgo` talks to the user's own OpenAlgo server (default `http://127.0.0.1:5000`), which connects to their broker. The CLI never talks to the broker directly.

## Rules for trading

Commands act at once. There are **no confirmation prompts**.

1. **Know the mode before any order.** Run `openalgo analyzer status --quiet`. `analyze_mode: true` is **sandbox mode** (also called analyzer mode): the server simulates orders. `false` is live: orders go to the broker with real money. The mode belongs to the server, not the CLI. **Strategy runs do not follow it:** `strategy start --mode live` sends real orders even in sandbox mode.
2. **Never go live on your own.** Run `openalgo analyzer toggle --mode=false` or `openalgo strategy start --mode live` only when the user explicitly asks for it.
3. **An order was placed only if the reply has an `orderid`** (`trigger_id` for `gtt place`). Exit code 0 alone does not prove it. For `order basket`, `order split`, `option multi-order` and split option orders, check `status`, `orderid` and `message` of every entry in `results`: exit code 3 means that some failed and the others were placed, and 1 that all failed. Never resend the whole list; place only the entries that surely failed (rule 5).
4. **`pending_order_id` or `"mode": "semi_auto"` means queued, not placed.** The server is in Semi-Auto mode and a person must approve the order in the OpenAlgo Action Center. Tell the user, and never resend it: each resend queues another order.
5. **Never repeat an order after an error that starts with `outcome unknown`, after a timeout, or after a status of 500 or higher.** It may have reached the broker. A redirect, a web page and an empty or cut reply to an order count the same. Follow the hint: it names the list to look at, `openalgo gtt list` for standing orders. The same holds for a failed entry in `results` whose `message` says the order may have been placed. Look in `openalgo order list` and `openalgo order trades` first.
6. **Whole-account commands need an explicit request from the user:** `position close-all` (squares off every position), `order cancel-all` (cancels every open order). `strategy close-all --strategy-id N` exits every leg of that strategy. `--strategy` is only a tag for the order book and does not limit the first two.
7. **Never guess a symbol, expiry or lot size.** Look it up (see Symbols).
8. **Never start `openalgo tui` or `openalgo scalp`.** They are full-screen programs for a person and give you nothing to read, and in `scalp` single key presses send orders without a question. Use `order`, `position`, `data` and `stream` instead. When the user wants to trade by hand, watch prices or see charts in the terminal, tell them to run one of the two themselves.
9. **Preview when unsure:** `--dry-run` on any state-changing command prints the request body and sends nothing.

## Install and update

```bash
openalgo version       # already installed?

# macOS / Linux
curl -fsSL https://raw.githubusercontent.com/marketcalls/openalgo-cli/main/install.sh | sh
# Windows PowerShell
irm https://raw.githubusercontent.com/marketcalls/openalgo-cli/main/install.ps1 | iex
# or with Go 1.26+
go install github.com/marketcalls/openalgo-cli/cmd/openalgo@latest

openalgo update --check --quiet    # JSON with update_available and update_command
openalgo update --yes              # upgrade without a prompt
```

### Refresh this skill

This text is built into the binary, so the installed binary always has the matching version. If a command here does not exist, or `--help` disagrees, trust the binary and refresh the skill:

```bash
openalgo skill status              # current, outdated, modified or missing, per location
openalgo skill install             # write or update it in the user folders
openalgo skill install --project   # the copy in the current project folder
openalgo skill show                # print the version that matches the binary
```

`openalgo update` refreshes the copies in the user folders by itself. `modified` means someone edited the file or it is a symbolic link. It is left alone; `--force` replaces an edited file, so ask the user first.

## Authentication

One API key, from the API Key page of the OpenAlgo dashboard. It works only with the server that issued it.

```bash
# Scripts, CI and agents: nothing is written to disk
export OPENALGO_API_KEY=...
export OPENALGO_HOST=http://127.0.0.1:5000   # optional, this is the default

# Or a stored profile. This prompts, so let the user run it.
openalgo profile login
openalgo profile login --name test           # a second server, such as one for tests
openalgo profile list
openalgo profile switch test
openalgo -p test position list               # one command with another profile
```

One OpenAlgo server connects to one broker. Most users have one server and need one profile.

When `OPENALGO_API_KEY` is set, profiles are ignored. `OPENALGO_HOST` without `OPENALGO_API_KEY` is ignored (only `chart open` uses it, when no key is stored). Never put the key on the command line or in a committed file.

Check the connection with `openalgo ping --quiet`: exit code `0` means the key works and the broker is logged in.

## Find the command

| Task | Command |
|---|---|
| Orders | `order place`, `smart`, `basket`, `split`, `modify`, `cancel`, `cancel-all`, `status`, `list`, `trades` |
| Good-till-triggered orders | `gtt place`, `modify`, `cancel`, `list` (CNC or NRML only) |
| Positions | `position list`, `get`, `close-all` |
| Options | `option order`, `multi-order`, `symbol`, `chain`, `greeks`, `multi-greeks`, `synthetic-future` |
| Strategies on the server | `strategy list`, `status`, `start`, `stop`, `close-leg`, `close-all`, `runs`, `orders`, `events` |
| Account | `account funds`, `holdings`, `margin`, `charges` |
| Market data | `data quote`, `quotes`, `depth`, `history`, `intervals`, `ticker` |
| Symbols | `symbol search`, `get`, `expiry`, `instruments` |
| Calendar | `market holidays`, `timings` |
| Sandbox mode | `analyzer status`, `toggle`, `pnl` |
| Portfolio analysis | `portfolio backtest`, `tearsheet`, `holdings`, `benchmarks` |
| SIP | `sip backtest`, `frequencies` |
| Sectors | `sector rotation`, `options` |
| Alerts | `telegram notify`, `whatsapp notify`, `slack notify`, `discord notify` |
| Live feeds | `stream ltp`, `quote`, `depth`, `orders` |
| Charts | `chart open` (browser), `chart get`, `set` (preferences) |
| Any other endpoint | `api [METHOD] <path>` |

```bash
openalgo --help-all               # every command and flag
openalgo option chain --help      # flags, allowed values, examples
openalgo option chain --schema    # response fields, no API call
```

## Output

API commands print the server's JSON on stdout and errors as JSON on stderr. Always pass `--quiet` (or set `OPENALGO_QUIET=1`) so that no notes or hints are mixed in.

```bash
openalgo order list --quiet --jq '.data.orders[] | {orderid, symbol, order_status}'
openalgo position list --quiet --csv
```

`--jq` needs no external `jq`. `--csv` renders the list inside the reply. `version`, `doctor`, `profile`, `skill`, `chart open` and `update` print plain text; use their exit code (`update --check` prints JSON).

| Exit code | Meaning |
|---|---|
| `0` | Success |
| `1` | API or general error, also when every order of a list failed |
| `2` | Refused (401 or 403), or no API key configured |
| `3` | Some orders of a list failed and the others were placed: never resend the list |

### Exit code 2

Do not retry. The `error` and `hint` fields carry the server's reason, usually one of these:

- **The broker is logged out.** The most common cause, because broker sessions usually end daily. Only the user can fix it, by logging in to the broker in the OpenAlgo dashboard. Ask them to.
- **The API key is missing or wrong.** The user copies it from the API Key page into `OPENALGO_API_KEY` or `openalgo profile login`.
- **Semi-Auto mode.** In live trading the server refuses to modify or cancel orders and to close positions through the API, and it always refuses to switch analyzer mode. The key is fine. The user does it in the dashboard or switches the order mode to Auto.

The server answers the first two with the same `Invalid openalgo apikey`. Run `openalgo doctor` to tell them apart: it prints `API key is valid, broker is not logged in` or `API key is wrong`.

### Retries

Reads are retried on 429 (after at most 10 seconds) and 5xx, except that the slow commands (see Backtests) are not repeated after a 504. Orders and other changes are repeated only when OpenAlgo's own rate limiter refused them and the wait is at most 2 seconds, so the CLI never places a duplicate by itself.

## Orders

Every parameter is a `--flag` named after the API field in kebab-case.

```bash
# Limit order for equity delivery
openalgo order place --symbol SBIN --exchange NSE --action BUY --quantity 1 \
  --pricetype LIMIT --price 800 --product CNC --quiet

# Stop-loss limit on a future
openalgo order place --symbol BANKNIFTY27OCT26FUT --exchange NFO --action SELL --quantity 30 \
  --pricetype SL --price 51000 --trigger-price 51050 --product NRML --quiet

# At-the-money call by offset
openalgo option order --underlying NIFTY --exchange NSE_INDEX --expiry-date 27OCT26 \
  --offset ATM --option-type CE --action BUY --quantity 65 --product NRML --quiet

openalgo order modify --orderid 250926000012345 --symbol SBIN --exchange NSE --action BUY \
  --product CNC --pricetype LIMIT --price 795 --quantity 1 --quiet
openalgo order cancel --orderid 250926000012345 --quiet
openalgo order status --orderid 250926000012345 --quiet
```

- **Always pass `--product` and `--pricetype`.** The server otherwise uses `MIS` (intraday) and `MARKET`.
- `LIMIT` and `SL` need `--price` above 0, also for each basket item and option leg. `SL` and `SL-M` need `--trigger-price` above 0; for basket items and option legs the CLI does not check this, so check it yourself.
- Futures and options quantities are units, not lots, and must be a multiple of the lot size: `openalgo symbol get --symbol <symbol> --exchange NFO --jq .data.lotsize`.
- In sandbox mode, `MIS` orders are refused after the exchange's square-off time (15:15 IST for NSE and BSE by default) until the next session. Use `CNC` for equity or `NRML` for futures and options.
- `order modify` replaces the whole order: pass every field, including the ones that stay the same. Without `--disclosed-quantity` it sends 0, so pass it when the order has one.
- For a stop as a standing order use `gtt place` with `--pricetype LIMIT` and a price a little beyond the trigger. With `MARKET` it may not trade behind some brokers.
- `--strategy` defaults to `openalgo-cli`, a tag that makes these orders easy to find in the order book.

### Set or flatten the position in one symbol

`order smart` moves the open position to `--position-size` (positive long, negative short) and works out the side and quantity itself.

```bash
# Go to 5 shares long
openalgo order smart --symbol SBIN --exchange NSE --action BUY --quantity 1 --position-size 5 \
  --product CNC --pricetype MARKET --quiet

# Flatten: close whatever is open in this symbol
openalgo order smart --symbol SBIN --exchange NSE --action SELL --quantity 0 --position-size 0 \
  --product CNC --pricetype MARKET --quiet
```

To flatten, always pass **both** `--quantity 0` and `--position-size 0`. With a quantity above 0, a symbol that is already flat gets a **new trade**. `--product` must match the open position; read it from `openalgo position list`.

A reply without an `orderid`, or the error `No OpenPosition Found. Not placing Exit order.`, means the symbol was already flat and nothing was placed.

### Charges before an order

```bash
openalgo account charges --symbol SBIN --exchange NSE --action BUY --product CNC \
  --quantity 10 --price 800 --quiet --jq .data.charges.total
```

All six flags are required; for a market order, pass the expected price. The result is an **estimate** from the brokerage plan saved on the OpenAlgo server, not the broker's own figure. Say so when you report it.

## Symbols

| Instrument | Format | Example |
|---|---|---|
| Equity | base symbol | `RELIANCE` |
| Future | base, `DDMMMYY`, `FUT` | `BANKNIFTY27OCT26FUT` |
| Option | base, `DDMMMYY`, strike, `CE` or `PE` | `NIFTY27OCT2626000CE` |

```bash
openalgo symbol search --query "NIFTY 27OCT26" --exchange NFO --quiet
openalgo symbol expiry --symbol NIFTY --exchange NFO --instrumenttype options --quiet
```

- **Exchange:** the server decides which codes it supports. `--help` lists the known ones; any other code is sent as typed. Codes ending in `_INDEX` are quote-only.
- **Product:** `CNC` (delivery), `NRML` (futures and options), `MIS` (intraday). **Price type:** `MARKET`, `LIMIT`, `SL`, `SL-M`. **Action:** `BUY`, `SELL`. Other values are rejected before anything is sent.
- `--expiry-date` takes `27OCT26` or the `27-OCT-26` form that `symbol expiry` prints.
- Quantities are whole numbers, except on `CRYPTO`, where fractions are allowed.

**A symbol alone does not name a contract:** two exchanges can list the same symbol with another price and lot size, such as `GOLD` on `MCX` and `NCO`. Keep the exchange beside it. **The legs of `option chain` name no exchange,** in JSON and in CSV. They are on `--exchange` when it lists options itself (such as `NFO`, `BFO`, `MCX`, `NCO`, `CRYPTO`), on `NFO` for `NSE` and `NSE_INDEX`, and on `BFO` for `BSE` and `BSE_INDEX`. `underlying_exchange` in the reply is where the price of the underlying comes from: never send an order for a leg there.

## JSON flags

`--orders`, `--legs`, `--positions`, `--symbols` (`data quotes`, `option multi-greeks`), `--holdings`, `--instruments`, `--charges`, `--preferences`, `--filters` and `--phones` take literal JSON, `@file.json`, or `-` for stdin. `--help` lists the fields of each item.

```bash
openalgo data quotes --symbols '[{"symbol":"RELIANCE","exchange":"NSE"},{"symbol":"INFY","exchange":"NSE"}]' --quiet
openalgo order basket --orders @basket.json --quiet
```

On Windows, use a file or stdin. In PowerShell, quote it: `--orders "@basket.json"`. Windows PowerShell 5.1 strips inner double quotes from literal JSON, and Command Prompt has no single quotes.

## Backtests and analysis

Nothing here places an order. These calls can take minutes, so their timeout is 180 seconds instead of 30; `--timeout` overrides it.

```bash
openalgo portfolio backtest --holdings '[{"symbol":"RELIANCE","weight":60},{"symbol":"INFY","weight":40}]' \
  --start-date 2023-01-01 --end-date 2025-12-31 --benchmark NIFTY --quiet --jq .metrics
openalgo portfolio tearsheet --holdings @holdings.json \
  --start-date 2023-01-01 --end-date 2025-12-31 --quiet > report.html
openalgo portfolio holdings --quiet --jq '{analysis_error, metrics: .analysis.metrics}'
openalgo sip backtest --symbol INFY --exchange NSE --start-date 2020-01-01 --end-date 2025-12-31 \
  --amount 5000 --include-grids=false --quiet --jq .headline
openalgo sector rotation --benchmark NIFTY --timeframe weekly --quiet --csv
```

- **`portfolio holdings` always reads the live broker account, even in sandbox mode.** It needs a broker login. If `analysis` is null, `analysis_error` has the reason although the command succeeds. If both are null, no holding could be analyzed: see `skipped`.
- `portfolio tearsheet` prints HTML, so redirect it to a file. `--jq` does not work on it.
- **Units differ:** `portfolio ... --brokerage-pct` is a fraction (`0.001` is 0.1 percent), `sip backtest --brokerage-percent` is a percent (`0.1` is 0.1 percent). Returned rates such as `cagr` and `xirr` are fractions.
- Backtest returns exclude dividends.
- `--source db` (default) uses price history stored on the OpenAlgo server. `--source api` asks the broker and needs a broker login.
- `sector rotation` puts each symbol in a quadrant: leading, weakening, lagging or improving. Symbols without enough history are in `.data.unavailable`. `openalgo sector options` lists the accepted values.

## Alerts

```bash
openalgo telegram notify --username <openalgo-user> --message "Order filled" --quiet
openalgo whatsapp notify --self --message "Order filled" --quiet
openalgo slack notify --message "Order filled" --wait-for-delivery=true --quiet
openalgo discord notify --message "Order filled" --wait-for-delivery=true --quiet
```

For Telegram, Slack and Discord, success means only **queued** unless you pass `--wait-for-delivery=true`. WhatsApp waits by default.

- **Telegram reports success even when that attempt failed.** Read `message` in the reply: only `Notification sent successfully` means delivered; `Notification queued for delivery` does not.
- After `outcome unknown`, or an error saying that the service `did not answer in time`, the message may have arrived. Check the channel before sending again.
- HTTP 409 means the channel is off or not set up on the server, which the user fixes in the dashboard.

## Charts, streams and raw calls

```bash
openalgo chart open --symbol SBIN --exchange NSE                # opens the user's browser, prints the URL
openalgo chart open --symbol SBIN --exchange NSE --no-browser   # only prints the URL

openalgo stream quote --symbols NSE:RELIANCE,NSE:SBIN --count 5
openalgo stream orders --duration 10m

openalgo api POST /funds
openalgo api POST /quotes --body '{"symbol":"RELIANCE","exchange":"NSE"}'
```

- Streams print one JSON object per line. Always set `--count` or `--duration`, or the command never ends.
- `api` paths are relative to `/api/v1` and the key is added for you. It does not check values, so prefer the named commands for orders.

## The two programs for the user

`openalgo tui` and `openalgo scalp` are for the user, never for you (rule 8). Both need a terminal of at least 80 by 24 and end with exit code 1 in a pipe or a script. `?` inside shows every key. When the user asks about them:

| | `openalgo tui`, the trading terminal | `openalgo scalp`, the keyboard scalper |
|---|---|---|
| For | market, account, orders of every kind | fast trades in one contract |
| Orders | each one is reviewed, Enter sends it | one key sends an order at once: a market order, or for entries a limit order with a cap when the user chose that with `n`. The arrow keys only after `a` and Enter; Esc or another symbol turns them off |
| From one to the other | `K` opens the scalper with the selected symbol | `q` comes back, when `K` opened it |
| Stops | runs none; only `SL`, `SL-M` or good-till-triggered orders protect a position | run inside it, only while it is open, awake and connected. A target or a trailing stop alone does not limit a loss |
| Tag in the order book | `openalgo-tui` | `openalgo-scalp` |

- **The stops of the scalper are not orders at the broker** and do not appear in `order list`. On quitting it offers to leave a stop order at the broker.
- **A limit entry of the scalper is cancelled after 2 seconds** by the scalper itself. When it was killed in that time, the order can still be open in `order list` with the tag `openalgo-scalp`, and fill without a stop. Tell the user; starting `openalgo scalp` again cancels it.
- **The loss limit of the scalper (`l`) is only for the scalper.** It refuses new positions there for the rest of the day, closes nothing, and does not stop your `order` commands. When the user has reached it, do not trade on for them unless they ask for exactly that.
- **One window on a computer trades an account,** whichever of the two it is. A second one only watches. This lock does not cover you: `order` and `position` commands act on the same account at the same time.
- **Do not close or change a position the user is trading there unless they ask**, and never close one again because a reply was slow.
- `X` in the Orders pane of the terminal cancels all open orders of the account after a review, and `C` in its Positions pane closes all positions and cancels the orders on them first. Both also take what you have placed. The commands `order cancel-all` and `position close-all` act at once and without a list; `position close-all` leaves the orders on each position open, and some brokers answer success when a part failed, so read the order book and the position book afterwards. In Semi-Auto mode its orders wait for approval, and so do the exits of the scalper, which then protects nothing.
- Do not delete the config folder while a position is open: the saved stops are in `scalp/`, and the API key in `profiles/`. The scalper finds saved stops only with the same server address and API key.

## Environment variables

| Variable | Meaning |
|---|---|
| `OPENALGO_API_KEY`, `OPENALGO_HOST` | Credentials, always used together |
| `OPENALGO_WS_URL` | WebSocket URL for `stream`, `tui` and `scalp`, only with `OPENALGO_API_KEY` (default derived from the host) |
| `OPENALGO_PROFILE` | Profile to use |
| `OPENALGO_CONFIG_DIR` | Config folder (default `~/.config/openalgo`) |
| `OPENALGO_OUTPUT` | `json` (default) or `csv` |
| `OPENALGO_QUIET`, `OPENALGO_VERBOSE`, `OPENALGO_DEBUG`, `OPENALGO_TRACE` | Set to 1 for the same effect as the flag |

## Troubleshooting

- **`command not found: openalgo`**: the install folder is not on `PATH`. It is `/usr/local/bin` or `~/.local/bin` for the install script, `%LOCALAPPDATA%\Programs\openalgo` on Windows, and `~/go/bin` for `go install`.
- **`could not reach`**: the server is not running or the host is wrong. Run `openalgo doctor`.
- **`no complete reply`**: the server was reached but was too slow. Raise `--timeout`, or ask for less, such as a shorter date range.
- **5xx on data or orders**: often an ended broker session. Run `openalgo doctor`.
- **To see the exact request**: add `--debug`. The API key is always removed from the output.

Say sandbox mode or analyzer mode, the names OpenAlgo uses for simulated trading.
