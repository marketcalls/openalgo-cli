# OpenAlgo CLI

The OpenAlgo CLI brings the [OpenAlgo](https://github.com/marketcalls/openalgo) trading platform to your terminal. Place and manage orders, pull quotes, depth and historical candles, work with option chains and Greeks, run strategies, backtest portfolios, and stream live market data, with any broker and exchange OpenAlgo supports, from a single binary.

It is built for AI agents, scripts and automation first: every parameter is an explicit `--flag`, API commands return JSON, and errors are structured JSON with meaningful exit codes. Two commands are made for a person: `openalgo tui`, a [trading terminal](#trading-terminal) where you review every order, and `openalgo scalp`, a [keyboard scalper](#keyboard-scalper) that sends an order with one key.

## What You Can Do

- Place, modify and cancel regular, smart, basket, split, options and GTT orders
- Read the order book, trade book, position book, holdings and funds
- Get quotes, multi-quotes, market depth, historical candles and ticker data
- Search symbols, resolve expiries and option symbols, download the instrument master
- Build option chains, compute Greeks and synthetic futures
- Start, stop and inspect strategies from the Strategy Module
- Stream LTP, quotes, depth and order updates over WebSocket
- Estimate the charges of an order before you place it
- Backtest a portfolio or a SIP, analyze your holdings, and see sector rotation
- Trade by hand in the [trading terminal](#trading-terminal), with watchlists, charts, the option chain and a review of every order
- Trade fast with single keys in the [keyboard scalper](#keyboard-scalper), with a chart, stops, targets and trailing stops
- Open a symbol's chart in the browser
- Check sandbox (analyzer) mode, market holidays and timings
- Send Telegram, WhatsApp, Slack and Discord notifications
- Teach coding agents on your machine to use the CLI

## Installation

**macOS and Linux (one line):**

```bash
curl -fsSL https://raw.githubusercontent.com/marketcalls/openalgo-cli/main/install.sh | sh
```

**Windows (PowerShell):**

```powershell
irm https://raw.githubusercontent.com/marketcalls/openalgo-cli/main/install.ps1 | iex
```

**Homebrew:** coming soon (`brew install marketcalls/tap/openalgo-cli` once the tap is published).

**Go (1.26 or newer):**

```bash
go install github.com/marketcalls/openalgo-cli/cmd/openalgo@latest
```

Ensure `$GOPATH/bin` (usually `~/go/bin`) is on your `PATH`.

**From source:**

```bash
git clone https://github.com/marketcalls/openalgo-cli
cd openalgo-cli
make build        # binary at bin/openalgo
```

The install scripts also install the [agent skill](#ai-agent-integration) for the coding agents they find. Set `OPENALGO_NO_SKILL=1` to skip that.

**Verify the installation:**

```bash
openalgo version
openalgo doctor
```

## Prerequisites

The CLI talks to your own OpenAlgo server. You need:

1. A running OpenAlgo instance (default `http://127.0.0.1:5000`), logged in to your broker.
2. An OpenAlgo API key, generated in the OpenAlgo dashboard under **API Key**.

Your broker credentials never touch the CLI. The OpenAlgo API key resolves the broker session on the server.

The CLI runs on macOS 12 or newer, Windows 10 or newer, and Linux, each on amd64 and arm64. On macOS 11 the last version is v0.0.3; to install it, set `OPENALGO_CLI_VERSION=v0.0.3` for the install script.

## Authentication

**Interactive login** (prompts for host and API key, validates it, stores a profile):

```bash
openalgo profile login
```

**Non-interactive:**

```bash
openalgo profile login --host http://127.0.0.1:5000 --key <your_api_key>
openalgo profile login --host https://openalgo.example.com --key <your_api_key> --name prod
```

Profiles are stored in `~/.config/openalgo/profiles/` with `0600` permissions.

**Multiple profiles:**

```bash
openalgo profile list
openalgo profile switch <name>
openalgo profile logout <name>
openalgo --profile prod account funds
```

**Profiles for more than one server.** One OpenAlgo server connects to one broker, and most people need one profile. A second one is for a second server, such as one at home and one for tests. Choose it with `--profile` (`-p`):

```bash
openalgo profile login --name home --host http://127.0.0.1:5000 --key <key_of_the_home_server>
openalgo profile login --name test --host https://openalgo.example.com --key <key_of_the_test_server>

openalgo -p home position list
openalgo -p test stream ltp --symbols NSE:SBIN
```

Each profile keeps its own host and API key, and a key is only ever sent to the host it belongs to. The WebSocket URL is derived per profile: `http://127.0.0.1:5001` maps to `ws://127.0.0.1:8766` (the same offset as the REST port), and `https://domain` maps to `wss://domain/ws`. You can override it with `--ws-url` at login (stored as `ws_url` in the profile). `OPENALGO_WS_URL` applies only when the credentials come from `OPENALGO_API_KEY`; it is ignored with profile credentials.

**Environment variables** (CI, scripts and agents; nothing is written to disk):

```bash
export OPENALGO_API_KEY=<your_api_key>
export OPENALGO_HOST=http://127.0.0.1:5000
openalgo account funds
```

The API key and host always resolve together as one bundle. `OPENALGO_HOST` is only used with `OPENALGO_API_KEY`, so a stray host variable can never send a stored profile key to a different server. `chart open` sends no key, so it uses `OPENALGO_HOST` when no key is stored either.

## Configuration Variables

| Variable | Purpose |
|----------|---------|
| `OPENALGO_API_KEY` | OpenAlgo API key |
| `OPENALGO_HOST` | OpenAlgo server URL (default `http://127.0.0.1:5000`) |
| `OPENALGO_WS_URL` | WebSocket URL override for `stream`, `tui` and `scalp`, only with `OPENALGO_API_KEY` (default derived from host) |
| `OPENALGO_PROFILE` | Active profile |
| `OPENALGO_OUTPUT` | Default format (`json` or `csv`) |
| `OPENALGO_CONFIG_DIR` | Config directory override (default `~/.config/openalgo`). `profile login` needs it when there is no home folder |
| `OPENALGO_QUIET` | Suppress non-data output |
| `OPENALGO_VERBOSE` | Show HTTP request summaries on stderr |
| `OPENALGO_DEBUG` | Show HTTP headers and bodies on stderr (API key redacted) |
| `OPENALGO_TRACE` | Show HTTP timing breakdown on stderr |

### When the Settings Are Damaged or the Address Is Not Encrypted

When `config.yaml` is damaged and there is another profile besides `default`, commands that need the key send nothing and ask for `openalgo profile switch <name>`, so that no order goes to the wrong server. `profile login` and `doctor` warn when the server has an `http` address outside this computer and private networks: the key and the orders then travel unencrypted.

### What Is in the Config Folder

`~/.config/openalgo`, on Windows the same folder in your user folder, or the one in `OPENALGO_CONFIG_DIR`:

| Name | What it holds |
|---|---|
| `profiles/`, `config.yaml` | the server address and **API key** of each profile, and which one is active |
| `scalp/` | the **saved stops** of the keyboard scalper, its settings and its log. Do not delete it while a position with a stop is open |
| `terminal/` | watchlists, alerts, the color theme, reports of sent orders, settings and the log of the trading terminal |

## Output Formats

```bash
openalgo position list                                   # JSON (default)
openalgo position list --csv                             # CSV
openalgo order list --jq '.data.orders[] | {symbol, action, order_status}'
openalgo account funds --quiet                           # no warnings, hints or color
openalgo data history --symbol SBIN --exchange NSE --interval D \
  --start-date 2026-01-01 --end-date 2026-03-31 --timeout 120
```

## Command Categories

**Account:**

```bash
openalgo account funds
openalgo account holdings
openalgo account margin --positions '[{"symbol":"SBIN","exchange":"NSE","action":"BUY","quantity":"10","product":"CNC","pricetype":"MARKET"}]'
openalgo account charges --symbol SBIN --exchange NSE --action BUY --product CNC --quantity 10 --price 800
```

`account charges` is an estimate from the brokerage plan saved on the OpenAlgo server, not your broker's own figure. Pass the price you expect for a market order too.

**Orders:**

```bash
openalgo order place --symbol SBIN --exchange NSE --action BUY --quantity 1 --product CNC --pricetype MARKET
openalgo order place --symbol SBIN --exchange NSE --action BUY --quantity 1 --product CNC --pricetype LIMIT --price 700
openalgo order smart --symbol SBIN --exchange NSE --action BUY --quantity 1 --position-size 5 --product CNC
openalgo order smart --symbol SBIN --exchange NSE --action SELL --quantity 0 --position-size 0 --product CNC  # flatten SBIN
openalgo order basket --orders @basket.json
openalgo order split --symbol YESBANK --exchange NSE --action BUY --quantity 100 --splitsize 20 --product CNC
openalgo order modify --orderid <id> --symbol SBIN --exchange NSE --action BUY --product CNC \
  --pricetype LIMIT --price 705 --quantity 1
openalgo order cancel --orderid <id>
openalgo order cancel-all
openalgo order status --orderid <id>
openalgo order list
openalgo order trades
openalgo order place --symbol SBIN --exchange NSE --action BUY --quantity 1 --product CNC --dry-run
```

- To flatten one symbol, pass both `--quantity 0` and `--position-size 0`. With a quantity above 0, a symbol that is already flat gets a new trade.
- `LIMIT` and `SL` orders need a `--price` above 0; the CLI refuses them otherwise, including items of a basket or a multi-leg order. The same holds for the `trigger_price` of `SL` and `SL-M` items.
- `order modify` without `--disclosed-quantity` sends 0, so the whole order can become visible to the market. The CLI says so.
- An order was placed only if the reply has an `orderid` (`trigger_id` for `gtt place`). In Semi-Auto mode the reply has a `pending_order_id` instead: the order waits for approval in the OpenAlgo Action Center, and the CLI says so on stderr. Do not send it again.
- When some orders of a basket, split or multi-leg order fail, the command prints the reply and ends with exit code 3, or 1 when all failed: check every entry in `results`. If the `message` of a failed entry says that the order may have been placed, check the order book before you place that one again. Never resend the whole list.

**GTT orders:**

```bash
openalgo gtt place --trigger-type SINGLE --symbol SBIN --exchange NSE --action BUY --product CNC \
  --quantity 1 --price 700 --triggerprice-sl 700
openalgo gtt list
openalgo gtt modify --trigger-id <id> ...
openalgo gtt cancel --trigger-id <id>
```

For a stop use `--pricetype LIMIT` with a price a little beyond the trigger. With `MARKET` and a single trigger the CLI warns: some brokers turn it into a limit order around today's price, so the stop may not trade.

**Positions:**

```bash
openalgo position list
openalgo position get --symbol SBIN --exchange NSE --product CNC
openalgo position close-all
```

**Market data:**

```bash
openalgo data quote --symbol RELIANCE --exchange NSE
openalgo data quotes --symbols '[{"symbol":"RELIANCE","exchange":"NSE"},{"symbol":"NIFTY","exchange":"NSE_INDEX"}]'
openalgo data depth --symbol SBIN --exchange NSE
openalgo data history --symbol SBIN --exchange NSE --interval 5m --start-date 2026-09-01 --end-date 2026-09-25
openalgo data intervals
openalgo data ticker --symbol NSE:RELIANCE --interval D --from 2026-01-01 --to 2026-09-25
openalgo data ticker --symbol NSE:RELIANCE --interval D --from 2026-01-01 --to 2026-09-25 --format txt
```

**Symbols:**

```bash
openalgo symbol get --symbol NIFTY27OCT2626000CE --exchange NFO
openalgo symbol search --query RELIANCE --exchange NSE
openalgo symbol expiry --symbol NIFTY --exchange NFO --instrumenttype options
openalgo symbol instruments --exchange NSE_INDEX
openalgo symbol instruments --exchange NSE --format csv > nse.csv
```

**Options:**

```bash
openalgo option chain --underlying NIFTY --exchange NSE_INDEX --expiry-date 27OCT26 --strike-count 10
openalgo option symbol --underlying NIFTY --exchange NSE_INDEX --expiry-date 27OCT26 --offset ATM --option-type CE
openalgo option greeks --symbol NIFTY27OCT2626000CE --exchange NFO
openalgo option synthetic-future --underlying NIFTY --exchange NSE_INDEX --expiry-date 27OCT26
openalgo option order --underlying NIFTY --exchange NSE_INDEX --expiry-date 27OCT26 --offset ATM \
  --option-type CE --action BUY --quantity 65 --product NRML
openalgo option multi-order --underlying NIFTY --exchange NSE_INDEX --expiry-date 27OCT26 --legs @iron_condor.json
```

**Strategies:**

```bash
openalgo strategy list
openalgo strategy status --strategy-id 7
openalgo strategy start --strategy-id 7 --mode sandbox
openalgo strategy stop --strategy-id 7
openalgo strategy runs --strategy-id 7
openalgo strategy events --strategy-id 7 --severity critical
```

**Backtests and analysis** (none of these places an order):

```bash
openalgo portfolio benchmarks
openalgo portfolio backtest --holdings @holdings.json --start-date 2023-01-01 --end-date 2025-12-31 --benchmark NIFTY
openalgo portfolio tearsheet --holdings @holdings.json --start-date 2023-01-01 --end-date 2025-12-31 > report.html
openalgo portfolio holdings
openalgo sip frequencies
openalgo sip backtest --symbol INFY --start-date 2020-01-01 --end-date 2025-12-31 --amount 5000 --include-grids=false
openalgo sector options
openalgo sector rotation --benchmark NIFTY --timeframe weekly --csv
```

- `portfolio holdings` always reads the live broker account, even in sandbox mode. If `analysis` is null, `analysis_error` has the reason; if both are null, no holding could be analyzed (see `skipped`).
- `portfolio tearsheet` prints HTML, so redirect it to a file.
- `--brokerage-pct` of the portfolio commands is a fraction (`0.001` is 0.1 percent). `--brokerage-percent` of `sip backtest` is a percent.
- The slow commands (both backtests, `tearsheet`, `portfolio holdings` and `sector rotation`) have a timeout of 180 seconds instead of 30. `--timeout` overrides it.

**Charts:**

```bash
openalgo chart open --symbol SBIN --exchange NSE                # open in the browser and print the URL
openalgo chart open --symbol SBIN --exchange NSE --no-browser   # only print the URL
```

**Streaming (WebSocket):**

```bash
openalgo stream ltp --symbols NSE:RELIANCE,NSE:SBIN
openalgo stream quote --symbols NSE:RELIANCE --count 10
openalgo stream depth --symbols NSE:SBIN --depth 5 --duration 30s
openalgo stream orders
```

Streams print one JSON object per line (NDJSON) and stop on Ctrl-C, after `--count` messages or after `--duration`.

**Market calendar and analyzer:**

```bash
openalgo market holidays --year 2026
openalgo market timings --date 2026-09-25
openalgo analyzer status
openalgo analyzer pnl
openalgo ping
```

**Notifications:**

```bash
openalgo telegram notify --username trader1 --message "Order filled"
openalgo whatsapp notify --self --message "Stop loss hit"
openalgo slack notify --message "Order filled"
openalgo discord notify --message "Order filled" --wait-for-delivery=true
```

For Telegram, Slack and Discord, success only means the message was queued, unless you pass `--wait-for-delivery=true`. For Telegram also read `message` in the reply: only `Notification sent successfully` means delivered, `Notification queued for delivery` means the attempt failed. If a send fails because the service `did not answer in time`, check the channel before sending again.

**Raw API access:**

```bash
openalgo api POST /funds
openalgo api POST /quotes --body '{"symbol":"SBIN","exchange":"NSE"}'
echo '{"symbol":"SBIN","exchange":"NSE"}' | openalgo api POST /depth
openalgo api GET /instruments --query "exchange=NSE_INDEX"
```

Paths are relative to `/api/v1`, and the API key is added for you.

## Trading by Hand

Two commands fill the terminal window and are made for a person at the keyboard. Scripts and agents use all the others.

| | [`openalgo tui`](#trading-terminal) | [`openalgo scalp`](#keyboard-scalper) |
|---|---|---|
| Made for | looking at the market and the account, and orders of every kind | fast trades in one contract |
| An order goes out | after a review, with Enter | at once, with one key, as a market order, or an entry as a [limit order with a cap](#entries-as-limit-orders) |
| Stops and targets | none run in it | run in it while it is open |
| Orders are marked | `openalgo-tui` | `openalgo-scalp` |

Both connect to one OpenAlgo server with one broker, and share one lock: **only one window on a computer trades an account**, whichever of the two it is. A second one only watches. Another computer is not covered, and neither is the same server under another address, so always use the same address for the same server.

**The window.** Both need a real terminal of at least 80 columns by 24 rows, and [one of the systems the CLI runs on](#prerequisites). In a script, a pipe or a terminal with `TERM=dumb` they end with exit code 1. Use a terminal that shows UTF-8 text and at least 256 colors; on Windows, use Windows Terminal. Without UTF-8 the lines are drawn with plain signs. `NO_COLOR` turns the colors off.

**The mode.** The first line says `LIVE` or `SANDBOX`, or that the mode is not known; then no order is sent. In live mode orders are real. `M` (Shift+m) or F8 switches the whole server, so it counts for every program that uses it: strategies, webhooks, scripts and other windows. A window asks first. Enter switches to sandbox mode; going to live takes `y` and then Enter. Open orders and positions stay in the mode they were made in. While the server is in Semi-Auto mode the switch is refused: change it in OpenAlgo in the browser.

## Trading Terminal

```bash
openalgo tui
```

Press a number for a workspace, `?` for all keys, and `:` to search every command by a few letters of its name.

| Key | Workspace |
|---|---|
| `1` | Market: watchlists, a live chart with volume and indicators (SMA, EMA, Bollinger bands, RSI, MACD), and market depth |
| `2` | Options: the chain of any underlying with bid and ask or Greeks, and charts of the underlying and of a contract |
| `3` | Portfolio: positions with live P&L, holdings and funds |
| `4` | Orders: the order book, the trade book, and what became of every order sent from here |
| `5` | Basket: several legs that are reviewed and sent together |
| `6` | Standing: good-till-triggered orders and price alerts |
| `7` | Strategies: the strategies on the server and their runs, to start and stop them |

### Know Before You Trade

- **Every order is reviewed first.** The review shows `LIVE` or `SANDBOX`, the exact order, its value, margin, estimated charges and warnings. Only Enter sends it, and only once; some warnings need `y` first. Clicks and pasted text never send.
- **No stops run in it.** A position opened here has no stop unless you send one yourself: an `SL` or `SL-M` order, or a good-till-triggered order in workspace `6`. For a good-till-triggered stop choose LIMIT, with a price a little beyond the trigger: some brokers turn MARKET into a limit order near the price of now, which may not trade when the trigger is reached. Stops saved by `openalgo scalp` run only while that program is open. The terminal says at the start when there are any.
- **All open orders can be cancelled at once.** `X` in Orders lists up to 50 open orders, those of other programs too. Enter then cancels them one after the other, which takes 15 seconds or more for 50. It works 1.5 seconds after the list is there and once you have seen all of it. What has not begun 90 seconds after Enter is not sent. When the list has stops of open positions, the review names them and needs `y`, because those positions have no stop afterwards. An order that comes later is not cancelled, and good-till-triggered orders stay. "Sent from here" says what became of each order, and `x` there sends nothing more.
- **All positions can be closed at once.** `C` in Positions lists up to 25 open positions, those of other programs too, short ones first. Enter works like the one for the orders. For one position after the other it cancels the open orders on it, the stop last and only when the others are gone, waits until the order book shows that they have ended, and closes it at the market. So each has no stop for a few seconds. 25 of them take half a minute or more, and over a minute when the server is slow or your broker does not say how much of a cancelled order was filled. A position that has not begun 90 seconds after Enter is not sent, and keeps its orders. It is only called closed when the position book shows that nothing is left. If the close is refused, or something is still open after it, the position may have no stop any more: that is an alarm which names it. When OpenAlgo cannot be reached just after a stop was cancelled, the close waits for it, for at most 30 seconds, and the alarm is on the screen during that time. When it says `MAY BE OPEN WITHOUT ITS STOP` and that there is no answer to the close yet, OpenAlgo may have the close already: look at the position before you close it by hand, because a second close would open a new one. Some positions stay as they are, with their orders, and the review says why: the market is closed, the position is above the freeze limit, it has a good-till-triggered order, it is a coin or was sold from your holdings, or an earlier order on it is not over. Where it is possible, `c` closes such a one by itself. `x` in "Sent from here" and quitting finish the position that has begun, and begin no other.
- `openalgo order cancel-all` and `openalgo position close-all` are the fast way: one request each for the whole account, without a question and without a list. They have two faults. `position close-all` leaves the orders on each position open, and one of them can then open a new position. And some brokers answer success when a part has failed. Look at your orders and positions afterwards.
- **One window trades.** The lock is shared with `openalgo scalp`. A window that only watches shows everything and sends nothing; close the other one and start it again to trade. The lock knows an account by the server address and the API key, and lies in the [config folder](#what-is-in-the-config-folder). It does not stop a window with another key, another address of the same server or another config folder, another user of the computer, another computer, or the OpenAlgo web pages.
- **In Semi-Auto mode nothing is placed at once.** New orders, closes and baskets wait for your approval in the OpenAlgo Action Center, and the terminal reports them as `NOT PLACED`. They run in the mode the server is in when you approve them, live included. In live mode the server also refuses to change or cancel orders. A strategy run is different: started as live, it sends real orders at once, also when the server is in sandbox or Semi-Auto mode.
- **Nothing is ever sent twice.** When the reply to an order is lost, the terminal says `UNKNOWN`, looks for the order in the order book, and never repeats it.
- **A change starts from what is there now.** If another program changed the order after you opened it, the review says so and nothing is sent; open it again.
- **An order is written down on your computer before it leaves.** When the disk is full or does not answer within a second, a new order or a change is not sent and the report says so. Cancels and closes go out in any case.
- **Old figures say that they are old.** A price that has not moved for 15 seconds in an open market shows its age; the contract may just not trade. A daily or longer chart is not live, and its title says when it was read. When the first line says `the figures have stopped`, do not trade by what is on the screen: close the terminal and start it again.
- **A change of mode cancels an open review.** If the server switches between live and sandbox mode or stops answering, the order cannot be sent any more.
- **Price alerts work only while the terminal is open,** and not while the scalper is open in its place. They ring, and can also go out through Telegram, WhatsApp, Slack or Discord as set up in OpenAlgo. An alert never sends an order.

### Keys of the Terminal

These work in every workspace:

| Key | What it does |
|---|---|
| `1` to `7` | open a workspace |
| Tab / Shift+Tab | the next pane, the one before |
| `z` | give the pane the whole screen, or put it back |
| `?` / `:` or Ctrl+p | all keys / search every command |
| `/` | find a symbol |
| `b` / `s` | a buy or a sell ticket for the selected symbol |
| `a` / `w` | set a price alert / put the symbol in the watchlist |
| `K` (Shift+k) | open the [keyboard scalper](#keyboard-scalper) with the selected symbol |
| `h` or F2 | hide or show funds, P&L, quantities held and account details, for when somebody looks at the screen |
| `r` | read everything again |
| `T` | [color themes](#color-themes) |
| `M` or F8 | switch the server between live and sandbox mode |
| Esc / `q` | close a window or a notice / quit |

In a list, Up, Down, Page Up, Page Down, Home and End move, and Enter shows the symbol in chart and depth. These keys work in one pane:

| Pane | Keys |
|---|---|
| Watchlist | `+` add a symbol, `x` remove it, `o` sort by name, change, volume or your own order, Shift+Up and Shift+Down move it. `[` `]` list before and next, `n` new list, `e` rename it, `X` remove it. Up to 20 lists of 100 symbols |
| Chart | `i` / `I` longer or shorter candles, `n` add an indicator (up to 4), `x` remove one, `v` volume, Left and Right step through the candles, Page Up and Page Down by 20, Home oldest, End newest, `+` / `-` spacing |
| Option chain | `u` underlying, `e` / `E` next and previous expiry, `g` Greeks or bid and ask, `m` back to the money, Left and Right call or put, `[` `]` fewer or more strikes, by 5 (10 on each side of the money at first, from 5 to 50, and one more `]` shows every strike of the expiry; your choice is kept). Greeks are read for up to 50 strikes on each side. With all strikes, a line under them says how far the Greeks go, and `maybe not all` when the server may have more. `l` / `L` add a buy or a sell leg to the basket |
| Orders | `m` change, `x` cancel, `X` cancel all open orders, `f` only the open ones or all |
| Sent from here | `d` dismiss a report, `x` send nothing more of a cancel all or a close all |
| Positions | `c` close the whole position, `C` close all positions |
| Standing orders | `n` new, `m` change, `x` cancel |
| Alerts | `e` arm again, `x` remove, `t` send a test message |
| Basket | Enter review all, `+` / `-` lots, `t` buy or sell, `n` next product, `e` edit, `x` remove a leg, `X` remove all. Up to 20 legs |
| Strategies | `S` start a run, `X` stop a run and close what it holds at the market |

The option chain marks the strikes you hold, calls at the left and puts at the right: `+2` is two lots long and `-1` one lot short, all products together. Where there is no room, it says `L` (long), `S` (short), `0` (positions that add up to zero) or `?` (held, but the number is not known or is hidden).

In a ticket, Tab and Shift+Tab go through the fields, Left and Right change a choice, and Enter goes to the review.

### From the Terminal to the Scalper

`K`, or "Keyboard scalper" in the command menu, closes the screen of the terminal and opens `openalgo scalp` with the selected symbol, and for an option with the chain it belongs to. When nothing or an index is selected, it opens the last symbol you had there. The lots, stops and product are those you used there last, the product only where the exchange has it. Scalping is off then: the arrow keys send no order until you turn it on.

`q` in the scalper comes back to the terminal, with its workspace and your basket as you left them. Ctrl+C ends both. In the first second after each change no key but Ctrl+C counts.

While the scalper is open, the price alerts of the terminal do not ring, and it does not look for an order whose outcome is unknown. When there is one or the other, `K` asks before it leaves.

### Color Themes

`T` opens the list, and so does "Choose a color theme" in the command menu of the terminal. Moving through the list shows each theme on the whole screen; Enter keeps it and Esc goes back to the one before. Both programs use the theme you chose last. `LIVE` and `SANDBOX` look the same in all of them.

In the terminal, type a few letters to search by name or by what a theme looks like, such as `light ground`. In the keyboard scalper the list opens only while scalping is off and no alarm is up. This is the one window there in which `x`, `h`, F6 and F7 do nothing: press Esc first.

| Themes | Background |
|---|---|
| `standard`, `contrast`, `blue-orange`, `ocean`, `forest`, `dusk`, `ember`, `slate` | that of your terminal, light or dark |
| `midnight`, `graphite`, `coal`, `moss`, `plum`, `walnut`, `lagoon` | their own, dark |
| `paper`, `porcelain`, `mist` | their own, light |
| `plain` | that of your terminal, and no colors at all |

`blue-orange` is for those who cannot tell red from green. A theme with a background of its own changes the background and the text color of the terminal window while the program runs. This needs a terminal that tells its background color when it is asked and that shows at least 256 colors. On any other the theme keeps your background and uses the colors that suit it, and the window says so. A terminal with only 16 colors shows its own green, red and so on, so most themes look the same there. With `NO_COLOR` set, no theme has colors.

**Your own themes** go into `terminal/prefs.json` in the config directory, in the list `themes`:

```json
{
  "themes": [
    {
      "name": "my desk",
      "base": "midnight",
      "ground": "#101418",
      "gain": "#66DD88",
      "lines": ["#FFCC66", "#77BBFF"]
    },
    {
      "name": "my terminal",
      "key": {"light": "#1F5596", "dark": "#8CB4FD"}
    }
  ]
}
```

Only `name` is needed. Whatever is left out comes from the base. Colors are written as `#RRGGBB`.

| Field | What it is |
|---|---|
| `name` | 1 to 20 letters or signs, not the name of another theme |
| `base` | the theme to begin with: one of the program except `plain`, or one of yours further up in the list. Without it, `standard` |
| `ground` | the background of the whole screen. Without it, that of the base, or of your terminal |
| `text` | ordinary text, only together with a background |
| `dim` | captions, and what is old or matters less |
| `key` | names of keys, and the border of the pane with the keyboard |
| `gain`, `loss` | profits and rising prices, losses and falling prices |
| `warn` | warnings |
| `border` | borders of the other panes |
| `pick`, `mark` | the background of the selected row, in the pane with the keyboard and in the others |
| `lines` | a list of up to 4 colors for the indicators of a chart |

Except for `ground` and `text`, a color can also be a pair for light and dark backgrounds, `{"light": "#1F5596", "dark": "#8CB4FD"}`. A single color is for the background of the theme. When that is the one of your terminal, it is used on light or dark ones, wherever it can be read.

The program reads your themes when it starts. A color that is written wrong or could not be read on its background is not used, and the color of the base takes its place. So is a background that would hide the `LIVE`, `SANDBOX` or `ALARM` block, and a gain and a loss that look the same. The list of themes says what is wrong, and the terminal says it at the start too. Your text in the file stays as you wrote it. The colors of `LIVE` and `SANDBOX` cannot be changed.

## Keyboard Scalper

`openalgo scalp` is a full screen for fast trading by hand: options with the call and the put side by side, or one future, stock or coin with its order book, a live chart, and stops, targets and trailing stops that run by themselves.

```bash
openalgo scalp                                      # open the last symbol again, or search for one
openalgo scalp --symbol NIFTY --exchange NFO --lots 2 --sl 10 --target 20 --trail 5
openalgo scalp --symbol RELIANCE --exchange NSE --product MIS --sl 0.5%
openalgo scalp --symbol BTCUSDFUT --exchange CRYPTO --no-chart
```

**One key press sends an order,** which is real when OpenAlgo is in live mode. It is a market order, unless you choose [limit orders for entries](#entries-as-limit-orders). Learn the keys in sandbox mode first.

It starts with scalping off. Press `a` and then Enter to turn it on, after reading the mode, symbol, product, quantity and kind of entry on the screen. Esc turns it off. It also turns itself off, and says why, when the mode changes, the feed or the server is lost, you choose another symbol, or the window loses the focus (in terminals that report it). Another strike, expiry, or call or put keeps it on. Turning it off never stops an exit or a stop.

| Flag | Meaning |
|---|---|
| `--symbol`, `--exchange` | An underlying with options (`NIFTY` on `NFO`) or an exact symbol. Use them together. |
| `--expiry` | Option expiry such as `29DEC26` (default: the nearest) |
| `--lots` | Lots for each key press (default: as last set with `+` and `-`, or 1) |
| `--max-lots` | Largest position in one contract, in lots (default 20) |
| `--product` | `MIS`, `NRML` or `CNC`. By default stocks use `MIS` (intraday), and derivatives and crypto `NRML`. On an exchange the CLI does not know, choose one yourself. |
| `--sl`, `--target`, `--trail` | Stop, target and trailing stop for new positions: `10` for points, `5%` for percent. When you give any of them, the ones you leave out are off. They count until you quit: only what you set with `s` is used at the next start. |
| `--no-chart` | Start without the chart |

### Keys of the Scalper

| Key | Scalping on | Scalping off |
|---|---|---|
| Up / Down | buy / sell the call, or the single symbol | move the strike |
| Right / Left | buy / sell the put, or the single symbol | choose call or put |
| `a`, Enter | | turn scalping on |
| Esc | turn it off | close a window on the screen |
| `n` | | [entries](#entries-as-limit-orders) as market orders, or as limit orders with a cap |
| `r` | reverse the selected position: close it, then enter the other way | |
| `M` (Shift+m) or F8 | | switch the server between live and sandbox, after a question |
| `T` (Shift+t) | | [color themes](#color-themes), the same ones as in the terminal |

| Key | Always |
|---|---|
| `x` / `h` | close / halve the selected position |
| F6 | close every position opened here |
| F7 | cancel every order placed here |
| Tab | select the next position |
| `s` | stop, target and trail, for new positions and for the selected one |
| `l` | [loss limit of the day](#loss-limit-of-the-day) |
| `[` `]`, `+` `-` | strike, lots |
| `/`, `1` to `9` | find a symbol, open a recent one |
| `e` / `p` / `t` | next expiry, product, chart interval. Another symbol keeps the product when its exchange has it, so options can open in `MIS` after a stock |
| `c` / `o` | chart on or off, open it in the browser |
| `?` / `q` | help, quit |

`x`, `h`, F6 and F7 act at once, with two exceptions: `x` asks first when the position was opened elsewhere, and F7 before it cancels a stop order that the broker holds. `h` never asks: it closes half the lots, rounded down. It is refused for a single lot, and `h` and `r` are refused for a position opened elsewhere. In the trading terminal the same key only hides figures.

When the selected position ends by itself, as by its stop, another one is selected. For one second `x`, `h` and `r` then do nothing and say so, because they were meant for the one that ended.

An arrow against an open position reduces or closes it and never turns it around; that is what `r` is for. Holding a key sends one order. Most terminals do not tell a program that a key is held, so it asks you once per terminal to hold Up for two seconds and measures it. Over ssh it asks again for every new connection, because you can be at another keyboard. Until then each key sends at most one order every two seconds. A second press of the same key within a second goes out 0.3 seconds later, once it is clear that the key is not held. If a third one comes before that, both are dropped, and the key sends nothing until you leave it alone for a second. If a key keeps repeating evenly in another way than was measured, scalping turns off and you are asked to measure again; up to four orders can have gone out by then, or a few more when the computer is busy. Several quick taps at a very even beat can look like that at first: one of them is then dropped with a message, and you press again.

The switch between live and sandbox mode is refused, and says why, while an order is on its way or waits for approval, and in live mode also while an order placed here is open or a position has a stop that runs here.

The first line names the exchange beside the symbol, and a position, an order or a chart on another exchange says which one. When a symbol you choose cannot be opened, the entry keys send nothing until you choose again: `1` opens the last one.

### Entries as Limit Orders

In a thin option a market order can fill far from the price on the screen. Press `n` while scalping is off, or in the window that turns it on, to send entries as limit orders with a cap: a buy fills at most that much above the ask, and a sell at most that much below the bid, as they are at the key press. Up chooses MARKET, Down LIMIT, and Enter saves the choice for all symbols and for the next start. The cap is a percentage from `0.1%` to `20%`. Market orders stay the default.

The second line of the screen always says `MARKET`, or `LIMIT` with the cap. Beside each arrow key stands how far it can fill now, such as `BUY  max 114.60`.

- **You can get a part or nothing.** What has not filled after 2 seconds is cancelled, and a message says what filled. `LAST ORDERS` shows `65 FILLED`, `NOT FILLED`, or `CANCELLED ?` as long as it is not known. A `?` behind the first two means that your broker has not named the quantity and more can still show up, for up to a minute. Your stop covers it when it does.
- **Only entries are limit orders.** `x`, `h`, F6, stops, targets and an arrow against an open position always go to the market. Such an arrow shows `MARKET`.
- **Not in a coin yet.** In a coin of a spot market the scalper refuses every entry while LIMIT is chosen, sends no market order in its place, and shows `not for coins` beside the key. Choose MARKET to trade one. Perpetual futures work.
- **The cap does not limit the spread.** It counts from the ask for a buy and from the bid for a sell, however far apart the two are.
- **Without a fresh price nothing is sent.** `no ask` or `no bid` means that nobody offers one, `not now` that the one on the screen is older than 5 seconds or has just jumped.
- **A close waits a moment for the cancel.** When you press `x` or F6, or a stop is reached, while such an order is open, its cancel goes out first and the close follows after the answer, or after half a second at most. Otherwise your own order could be the one your close trades with.
- **`r` closes at the market and enters with a limit order.** When that does not fill, the position is closed but not reversed, and a message says so. When there is no price for the limit, `r` is refused and closes nothing: press `x`.
- **When this program is killed or the computer fails within the 2 seconds, the order stays at the broker** and can fill without a stop, until you cancel it there or start `openalgo scalp` again, which cancels it. `q` waits until the order has ended; press it again to leave at once. An order that can still fill then is named when the program ends.
- **When the cancel does not work,** the alarm `A LIMIT ORDER COULD NOT BE CANCELLED` comes after 5 seconds, and the program goes on trying. When the answer to the order was lost and the order book does not settle whether it was placed, `A LIMIT ORDER MAY BE OPEN AT YOUR BROKER` comes after 10 seconds: look there, and cancel it yourself if it is open.
- **The sandbox fills differently.** It goes by the last price, fills all or nothing, and always at the limit itself. So it can fill where the market would not, or the other way round, and your entry price there is worse than a real one by up to the cap.
- **When the saved cap cannot be read,** entries are market orders again. A message and the turn-on window say so until you press `n` and choose.

### Stops, Targets and Trailing Stops

A new position has no stop unless you set one, with the flags or with `s`. Know what the stops can and cannot do:

- **A target or a trailing stop alone does not limit a loss.** A trailing stop begins once the price is 1 point ahead of your entry, or the trail distance when that is smaller. Before that only the stop (`--sl`) protects you, and no alarm says that there is none.
- **They run inside this program, not at your broker.** They work only while it is open, the computer is awake, and both OpenAlgo and the price feed are connected. When only the live feed is lost, scalping turns off and prices are read about once a second, so a stop can act late. When no price arrives for 10 seconds in an open market, or the server does not answer, the alarm `STOPS ARE NOT WORKING` comes and the stops cannot work until that is over.
- **Closing the window, a crash or a power cut ends them.** They are saved, and come back when you open `openalgo scalp` again with the same server address, API key and config folder. When one of the three has changed, the program does not find them and does not say so: close such positions before the change, or set their stops again after it. If the price passed a stop in the meantime, or while the computer slept, it asks you before it closes the position.
- **It asks whether it is still the same position** when the average price at your broker changed while the program was closed, the computer slept or the server was in the other mode. If you closed the position elsewhere and opened it again, choose "a new one": stop and target are then worked out again from the new average price. Until you answer, the old stop stays in force. Some brokers work the average price out anew each day; then choose "the same". It cannot notice a position that was opened again at the same price, or when the server names no average price.
- **`q` asks what to do with an open position that has a stop:** close it, leave a stop order at the broker, or leave it unprotected. Only the stop goes to the broker; the target and the trail do not run then, also after you start again, until you press `s` to take the stop over. It is not offered for coins of a spot market or when there is no stop price yet. An order at the broker normally ends with the trading day. An order that is still unfinished then, or waits for approval, is named when the program ends: what it opens has no stop while the program is not running.
- **Exits are market orders.** The price you get can be worse than the stop, most of all in a fast or thin market.
- **A wrong price can set off a stop.** A price more than 50% away from the last one is held back until the next price or a quote confirms it, or for one second. A smaller error cannot be told apart from a real move.
- **A stop in the web scalper runs as well.** Two stops on the same contract can both close it, so use only one of the two.
- **A stop belongs to the mode it was set in.** When OpenAlgo changes between live and sandbox mode, the stops of the other mode wait and are shown as frozen until the mode returns.
- **In Semi-Auto mode exits wait for your approval,** so this program cannot protect a position. Use Auto mode.

When something needs you, an alarm covers the screen until you press Enter, and stays marked until it is solved. Examples are `STOPS ARE NOT WORKING` when there is no price, `NO ANSWER TO YOUR EXIT`, and `A POSITION HAS NO STOP`. Read it, and check the position at your broker if it says so. `x` closes the selected position while an alarm is up. Enter counts once each time you press it: holding it, or pressing it twice within a second, does not also answer what lies behind the alarm. Pressing `x` again while the first close is still unknown can send a second one, so look at your broker first when you can.

### Loss Limit of the Day

Press `l` to set the amount you are ready to lose in a day, such as `5000`. When what you lost in the scalper reaches it, scalping turns off and no order that opens a position is sent until the next day. There is no limit until you set one. The amount stays for every day after that, until you change it.

**It closes nothing.** An open position stays open, and your loss can become larger than the limit. Only your stops, or you, close a position: `x`, `h`, F6, F7, stops and targets go on working. `r` closes the position then and does not open the other side.

- **What counts** is what this scalper bought and sold today, with open positions at the price now. Charges do not count, and nothing you traded in the terminal, on the web page, with a strategy or at your broker. The window also shows what your broker reports for the whole account.
- **The screen shows how far it is used,** in the line above the messages: `LOSS LIMIT 3,120 of 5,000 INR`, from 80% on with `OVER 80% USED`. A `~` means that a price in it is not certain yet.
- **At the amount, entries are refused at once** and the line says `CHECKING`. When the loss stays there for 10 seconds they are locked, so that one wrong price does not end your day. A loss of closed trades alone locks as soon as their prices are known.
- **It stays locked** when the price comes back, and when you quit and start again.
- **Lower it at any time.** An amount that you have lost already, or an empty field to remove the limit, asks for `y` and then Enter. Once you have traded, a removed limit still holds until the day ends.
- **Raising it takes a minute.** Turn scalping off, type the higher amount, press Enter, wait 60 seconds, and press Enter again. Scalping then stays off until you turn it on.
- **Without a price for an open position the loss is not known.** After 30 seconds no entry is sent in any contract, and the line says `LOSS LIMIT NOT WORKING`.
- **A limit is in one currency,** that of the contract on the screen when you set it. A contract in another currency, or whose loss cannot be worked out in money, does not count, and the line says so: `GOLD05FEB27FUT NOT COUNTED`.
- **The day is that of the exchange** on the screen when you set the limit, and the window says when it ends. An evening session that goes on after midnight is one day. For crypto, a day begins at 00:00 in the time zone of the exchange.
- **Each mode has its own limit,** live and sandbox. It holds on this computer and for this API key: another computer, or a new key, knows nothing of it.

### Good to Know

- **It watches the positions it opened.** Positions from elsewhere are listed, but get a stop only if you set one, and `h`, `r` and F6 leave them alone. If a contract also holds quantity from elsewhere, closing it closes all of it.
- **A second window cannot see the stops of the first one.** It raises an alarm when the first one has ended, because no stop runs then: quit it and start again.
- **The order book and the position book can be late.** If the server answers a close seconds after it was sent, or shows an old position, the program waits and reads again rather than send a second order, and raises an alarm when it cannot be sure. While the order book cannot be read, no new position is opened; closing goes on.
- **Profit is in points** for commodity and currency contracts, and for crypto until the server reports what a point is worth. The `day` figure is the profit your broker reports, and shows `--` when it does not report one.
- **Coins bought on a spot market** are counted from the orders placed here, not from the wallet. `x`, `h` and F6 sell at most what was bought here, and `r` is refused. When your broker does not say how much an order has filled, the wallet decides, so it must show a purchase or a sale within about 5 seconds. When the wallet has more than the orders here explain, `COINS MAY HAVE NO STOP` says so: look at your broker.
- **Sandbox mode takes whole quantities only,** so contracts that trade in fractions are refused there.
- **Chart:** narrow candle bodies rise, solid ones fall. The lines are the stop (`=`), the entry (`-`) and the target (`.`). `^` or `v` before a price on the axis means that it is above or below the chart. `Vol unknown` means that the volume of that candle cannot be known. The times on the chart are those of the exchange, and all others are those of your computer. When the two differ, the zone is written at the end of the time axis, such as `UTC`.

Stops, settings and the key measurement are kept in the `scalp` folder of the [config folder](#what-is-in-the-config-folder), together with `scalp.log`. The API key is never written there.

## Windows Shells

The examples on this page use POSIX shell quoting, which works as-is in Git Bash and WSL. PowerShell and Command Prompt pass quotes differently. Every form below is exercised on each commit by the `windows-shells` CI job.

The most portable option in any shell is a file or stdin, which needs no quote escaping:

```powershell
Set-Content orders.json '[{"symbol":"SBIN","exchange":"NSE","action":"BUY","quantity":1,"product":"CNC"}]'
openalgo order basket --orders "@orders.json" --dry-run
'[{"symbol":"SBIN","exchange":"NSE","action":"BUY","quantity":1,"product":"CNC"}]' | openalgo order basket --orders - --dry-run
```

In PowerShell, quote `"@orders.json"`: an unquoted `@name` is PowerShell's splatting syntax. Files written by Windows tools with a byte order mark (UTF-8 BOM, or UTF-16 from `Out-File` and `>` in Windows PowerShell 5.1) are read correctly.

**PowerShell 7.3+** passes single-quoted strings through unchanged, so the POSIX examples work:

```powershell
openalgo data quote --symbol SBIN --exchange NSE --jq '.data.ltp'
openalgo order basket --orders '[{"symbol":"SBIN","exchange":"NSE","action":"BUY","quantity":1,"product":"CNC"}]' --dry-run
```

**Windows PowerShell 5.1** (the built-in `powershell.exe`) strips double quotes inside arguments passed to programs. Escape each inner double quote with a backslash, or use a file or stdin:

```powershell
openalgo order basket --orders '[{\"symbol\":\"SBIN\",\"exchange\":\"NSE\",\"action\":\"BUY\",\"quantity\":1,\"product\":\"CNC\"}]' --dry-run
openalgo order list --jq '.data.orders[] | select(.action==\"BUY\")'
```

**Command Prompt (`cmd.exe`)** has no single quotes. Wrap arguments in double quotes and escape inner double quotes with a backslash:

```bat
openalgo data quote --symbol SBIN --exchange NSE --jq ".data.ltp"
openalgo order basket --orders "[{\"symbol\":\"SBIN\",\"exchange\":\"NSE\",\"action\":\"BUY\",\"quantity\":1,\"product\":\"CNC\"}]" --dry-run
openalgo order basket --orders @orders.json --dry-run
```

## Discoverability

```bash
openalgo --help               # command groups
openalgo --help-all           # full tree with every flag
openalgo order place --help   # one command
openalgo order list --schema  # response schema, no API call
```

## Sandbox Mode (Analyzer Mode)

OpenAlgo's analyzer mode sends orders to the sandbox engine instead of the broker, so you can test with no real money. A strategy run is the exception: it goes by its own mode, so `strategy start --mode live` sends real orders in sandbox mode too. The CLI does not change modes on its own:

```bash
openalgo analyzer status             # is sandbox mode on?
openalgo analyzer toggle --mode=true # switch to sandbox mode
```

In analyzer (sandbox) mode, `MIS` orders are refused after the exchange's square-off time (15:15 IST for NSE and BSE by default) until the next session; use `CNC` for equity and `NRML` for futures and options.

## Symbol Format and Order Constants

| Instrument | Format | Example |
|---|---|---|
| Equity | base symbol | `RELIANCE`, `SBIN` |
| Futures | `[Base][Expiry]FUT` | `BANKNIFTY24APR24FUT` |
| Options | `[Base][Expiry][Strike][CE/PE]` | `NIFTY28MAR2420800CE` |

| Constant | Values |
|---|---|
| Exchange | `NSE` `BSE` `NFO` `BFO` `CDS` `BCD` `MCX` `NCDEX` `NCO` `NSE_INDEX` `BSE_INDEX` `MCX_INDEX` `GLOBAL_INDEX` `CRYPTO` |
| Product | `CNC` (delivery), `NRML` (F&O carry), `MIS` (intraday) |
| Price type | `MARKET` `LIMIT` `SL` `SL-M` |
| Action | `BUY` `SELL` |

These values tab-complete in your shell. The exchange list is the one this version knows: any other code is sent as typed and the server decides.

**A symbol alone does not name a contract.** Two exchanges can list the same symbol with another price, lot size and list of expiries: `GOLD` futures and options are on both `MCX` and `NCO`. Keep the exchange beside the symbol in everything you store, compare or order. Every row of `symbol search` has its exchange, and so has the reply of `option symbol`. The legs of `option chain` have none, and with `--csv` nothing else says it: they are on the exchange you asked for when it lists the options itself, such as `NFO`, `MCX`, `NCO` or `CRYPTO`, on `NFO` when you asked for `NSE` or `NSE_INDEX`, and on `BFO` when you asked for `BSE` or `BSE_INDEX`. `underlying_exchange` in that reply is where the price of the underlying comes from, not where the legs are.

## AI Agent Integration

- No confirmation prompts: every command runs immediately
- Structured JSON errors on stderr with exit codes (`0` success, `1` API or general error, also when every order of a list failed, `3` some orders of a basket, split or multi-leg order failed and the others were placed, `2` refused: the API key is wrong or missing, the broker is logged out, or Semi-Auto mode does not allow the action). `openalgo doctor` tells a wrong key from a logged-out broker
- `--dry-run` on every state-changing command prints the request body without sending it
- `--schema` shows the response shape without calling the API
- `--quiet` suppresses secondary output
- Rate-limited reads (HTTP 429) are repeated after at most 10 seconds. A request that changes orders is repeated only when OpenAlgo's own rate limiter refused it and the wait is at most 2 seconds, never after a server error, because OpenAlgo has no idempotency key and a retry could place a duplicate order. After an error that starts with `outcome unknown`, look in the order book before you send an order again
- Redirects are never followed, because they would carry the API key to another address. The error names the new address

The CLI carries a skill that teaches coding agents to use it:

```bash
openalgo skill install                 # for the coding agents found on this machine
openalgo skill install --agent all     # or choose: claude, codex, all
openalgo skill install --project       # in the current project folder
openalgo skill status                  # current, outdated, modified or missing
openalgo skill uninstall
openalgo skill show                    # print it, for any other agent
```

The install scripts run `skill install` for you. After `go install`, run it once yourself. A skill you edited is never replaced unless you pass `--force`.

## Self-Update

```bash
openalgo update           # check and prompt to install
openalgo update --yes     # install without prompting
openalgo update --check   # machine-readable JSON
```

End `openalgo tui` and `openalgo scalp` first: an open window goes on with the old version. An upgrade also refreshes the agent skill in the user folders, unless you edited or removed it.

## Remove the CLI

1. End your open windows. If a position still has a stop in `openalgo scalp`, close it or leave a stop order at the broker first: without the program nothing watches it.
2. Remove the skill for coding agents: `openalgo skill uninstall`. A skill you edited stays.
3. Delete the program. On macOS and Linux `command -v openalgo` prints where it is. On Windows delete the folder `%LOCALAPPDATA%\Programs\openalgo` and its entry in your user `Path` (Settings, "Edit environment variables for your account").
4. The [config folder](#what-is-in-the-config-folder) stays, with your **API key** and saved stops. Delete it too if you do not come back: `rm -r ~/.config/openalgo`, or in PowerShell `Remove-Item -Recurse $HOME\.config\openalgo`. The key itself stays valid until you make a new one in OpenAlgo, and stops saved with the old key are not found with the new one.

Nothing changes on the OpenAlgo server: open orders, positions and strategies go on.

## Shell Completions

```bash
openalgo completion bash
openalgo completion zsh
openalgo completion fish
openalgo completion powershell
```

## Important Considerations

- Stops set in `openalgo scalp` run only while it is open, awake and connected. They are not orders at your broker, and `openalgo tui` does not run them.
- The CLI never switches between live and sandbox mode on its own. Check `openalgo analyzer status` before trading.
- Commands run immediately, with no confirmation, and so do the trading keys of `openalgo scalp`. Only `openalgo tui` asks before it sends an order. `position close-all`, `order cancel-all` and `strategy close-all` act on every position, order or leg.
- Treat your OpenAlgo API key like a password. Prefer environment variables in automation. The CLI redacts the key in `--debug` output.
- Orders go straight to your broker through OpenAlgo. Review them before you send.
- OpenAlgo rate limits apply (defaults: 10 order requests and 50 other requests per second).

## Resources

- CLI source: [github.com/marketcalls/openalgo-cli](https://github.com/marketcalls/openalgo-cli) (Apache 2.0)
- OpenAlgo platform: [github.com/marketcalls/openalgo](https://github.com/marketcalls/openalgo)
- OpenAlgo documentation: [docs.openalgo.in](https://docs.openalgo.in)

## Disclosure

The OpenAlgo CLI is a tool for talking to your own OpenAlgo server. Nothing it outputs is investment advice. Trading involves risk; test in sandbox mode first.
