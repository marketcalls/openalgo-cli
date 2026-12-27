# OpenAlgo CLI

![OpenAlgo CLI](docs/images/00-cover.png)

Trade from your terminal window, by hand or with a script, through your own [OpenAlgo](https://github.com/marketcalls/openalgo) server. One program has a full trading terminal, a keyboard scalper, and a command for every operation: orders, positions, quotes, history, option chains and Greeks, strategies, backtests and live streams.

[Install](#install) | [Trading terminal](#trading-terminal) | [Keyboard scalper](#keyboard-scalper) | [Commands](#commands) | [Reference](docs/openalgo-cli.md) | [Tutorial](https://blog.openalgo.in/openalgo-cli-trade-stream-and-automate-your-broker-from-the-terminal-39b780228004) | [What is new](CHANGELOG.md)

<p align="center">
  <img src="docs/images/terminal.gif" width="900" alt="The OpenAlgo terminal: chart and depth, the option chain, an order with its margin and charges, positions, the switch from LIVE to SANDBOX, and a scalp with entry, stop and target lines.">
  <br>
  <em><code>openalgo tui</code> and <code>openalgo scalp</code>. Prices are recorded, the accounts are examples.</em>
</p>

| You want to | Use | How orders go out |
|---|---|---|
| look at the market and your account, and place orders of every kind | [`openalgo tui`](#trading-terminal) | after a review, with Enter |
| trade fast in one contract, with stops | [`openalgo scalp`](#keyboard-scalper) | at once, one key is one order |
| let a script, a schedule or an AI agent work | [the other commands](#commands), such as `openalgo order place` | at once, when the command runs |

OpenAlgo is a self-hosted, broker-agnostic trading platform. One OpenAlgo server connects to one broker and gives every program the same API and the same symbol format, for every exchange it supports, today NSE, BSE, NFO, BFO, CDS, BCD, MCX, crypto and more. This CLI talks only to your own server.

> [!WARNING]
> This is a 0.x version: commands, flags and output can change between releases, and the [changelog](CHANGELOG.md) names each change. Orders are real when your server is in live mode. Learn the program in [sandbox mode](#sandbox-mode-analyzer-mode) first.

## What You Need

- **A running OpenAlgo server** (default `http://127.0.0.1:5000`), logged in to your broker. See the [OpenAlgo installation guide](https://docs.openalgo.in).
- **An OpenAlgo API key**, from the API Key page of that server. Your broker login never touches the CLI.
- **macOS 12 or newer, Windows 10 or newer, or Linux,** on amd64 or arm64. On macOS 11 the last version is v0.0.3.
- **For the two full-screen programs, a terminal window** of at least 80 columns by 24 rows that shows UTF-8 text and at least 256 colors. On Windows, use Windows Terminal.

Go is needed only for `go install` or to build from source, in version 1.26 or newer.

## Install

**macOS and Linux:**

```bash
curl -fsSL https://raw.githubusercontent.com/marketcalls/openalgo-cli/main/install.sh | sh
```

**Windows (PowerShell):**

```powershell
irm https://raw.githubusercontent.com/marketcalls/openalgo-cli/main/install.ps1 | iex
```

Then save the server address and the API key once, and look at the account:

```bash
openalgo profile login
openalgo doctor
openalgo tui
```

If the shell does not find `openalgo`, the install script has printed the line that adds its folder to your `PATH`.

**Homebrew:** coming soon (`brew install marketcalls/tap/openalgo-cli` once the tap is published).

**Go (1.26 or newer):**

```bash
go install github.com/marketcalls/openalgo-cli/cmd/openalgo@latest
```

Make sure `$(go env GOPATH)/bin` (usually `~/go/bin`) is on your `PATH`.

**From source:**

```bash
git clone https://github.com/marketcalls/openalgo-cli.git
cd openalgo-cli
make build            # binary at bin/openalgo
make install          # or install into $GOPATH/bin
```

The programs carry no publisher signature. The install scripts verify the release checksum, install the [agent skill](#agent-skill) for the coding agents they find, and accept these variables:

| Variable | Meaning |
|---|---|
| `OPENALGO_CLI_VERSION` | Release tag to install. Defaults to the latest. |
| `OPENALGO_INSTALL_DIR` | Install location. Defaults to `/usr/local/bin` when you may write there, otherwise `~/.local/bin`; on Windows `%LOCALAPPDATA%\Programs\openalgo`. |
| `OPENALGO_NO_SKILL` | Set to `1` to skip the agent skill. |

To update, see [Self-Update](#self-update). To remove it, see [Uninstall](#uninstall).

## Trading Terminal

```bash
openalgo tui
```

`openalgo tui` fills the terminal window with live prices, charts and your account. You work with the keyboard and see every order in full before it is sent.

<p align="center">
  <img src="docs/images/tui-market.png" width="900" alt="Market workspace with a watchlist, a one-minute candle chart with a moving average, and the market depth of an option.">
  <br>
  <em>Market: watchlist, chart and depth. Prices are recorded.</em>
</p>

Press a number for a workspace:

| Key | Workspace |
|---|---|
| `1` | Market: watchlists, a live chart with indicators, and market depth |
| `2` | Options: the option chain with bid and ask or Greeks, up to every strike of an expiry, and two charts |
| `3` | Portfolio: positions with live P&L, holdings and funds |
| `4` | Orders: the order book, the trade book, and what became of every order sent from here |
| `5` | Basket: several legs that are reviewed and sent together |
| `6` | Standing: good-till-triggered orders and price alerts |
| `7` | Strategies: the strategies on the server, to start and stop them |

<p align="center">
  <img src="docs/images/tui-options.png" width="900" alt="Options workspace with calls and puts for each strike, next to a chart of the underlying and one of the selected contract.">
  <br>
  <em>Options: the chain with two charts. Prices are recorded.</em>
</p>

These keys are enough to begin. `?` shows all of them, `:` searches every command by a few letters, and the [reference](docs/openalgo-cli.md#keys-of-the-terminal) lists them.

| Key | What it does |
|---|---|
| `/` | find a symbol |
| `b` / `s` | a buy or a sell ticket for the selected symbol |
| `a` / `w` | set a price alert / put the symbol in the watchlist |
| Tab / `z` | the next pane / give it the whole screen |
| `h` | hide funds, P&L and quantities, for when somebody looks at the screen |
| `K` | open the [keyboard scalper](#keyboard-scalper) with the selected symbol |
| `M` | switch the server between live and sandbox |
| `T` | choose one of 19 [color themes](docs/openalgo-cli.md#color-themes), or write your own |
| `q` | quit |

An order is sent only from the review, with Enter:

<p align="center">
  <img src="docs/images/tui-order-review.png" width="900" alt="Review of a buy order in sandbox mode with price, bid and ask, margin and estimated charges.">
  <br>
  <em>In the terminal an order is sent only after this review. Prices are recorded.</em>
</p>

Know this before you trade in it:

- **No stops run in it.** A position has no stop unless you send one yourself: an `SL` or `SL-M` order, or a good-till-triggered order. Stops of the scalper run only while the scalper is open.
- **`X` in Orders cancels all open orders, and `C` in Positions closes all positions,** those of other programs too. Each has one review that lists everything first. Closing all cancels the orders on each position before it closes it, so a position has no stop for a few seconds. It is called closed when the position book shows it. If its close fails, or something is left open without its stop, the terminal raises an alarm that names it.
- **Only one window on a computer trades an account,** and the scalper counts too. A second window only watches. The [reference](docs/openalgo-cli.md#know-before-you-trade) says what this does not cover.
- **In Semi-Auto mode nothing is placed at once.** Orders wait for your approval in OpenAlgo. They then run in the mode the server is in at that moment, live included. A strategy run started as live is the exception: it sends real orders at once.
- **Alerts ring only while the terminal is open,** and not while the scalper is open in its place. They never send an order.
- **An order is never sent twice.** When the reply to one is lost, the terminal says `UNKNOWN`, looks for it in the order book and does not repeat it.

## Keyboard Scalper

```bash
openalgo scalp --symbol NIFTY --exchange NFO --lots 1 --sl 10 --target 20
openalgo scalp --symbol RELIANCE --exchange NSE --sl 0.5%
```

`openalgo scalp` is for fast trades with single keys: options with the call and the put side by side, or one future, stock or coin with its order book, plus a live chart and stops, targets and trailing stops.

> [!WARNING]
> **One key press sends an order, without a question.** It is a market order, unless you chose limit entries with `n`. Orders are real when the first line says `LIVE`. Learn the keys while it says `SANDBOX`.

<p align="center">
  <img src="docs/images/scalp-options.png" width="900" alt="Scalper on options with an open call position and lines for entry, stop and target in the chart.">
  <br>
  <em><code>openalgo scalp</code> on options in sandbox mode. Prices are recorded.</em>
</p>

It starts with scalping off. Press `a`, read the mode, the symbol and the quantity, and press Enter to turn it on. The first time you may be asked to hold the Up key for two seconds, because many terminals do not say when a key is held. That sends no order.

| Key | What it does |
|---|---|
| Up / Down | buy / sell the call, or the single symbol |
| Right / Left | buy / sell the put, or the single symbol |
| `x` / `h` / `r` | close, halve or reverse the selected position |
| F6 / F7 | close every position opened here / cancel every order placed here |
| `s` | stop, target and trailing stop |
| `[` `]` / `+` `-` | strike / lots |
| Esc | turn scalping off. Choosing another symbol does that too |
| `n` | entries as market orders, or as limit orders with a cap, while scalping is off |
| `l` | loss limit of the day: once you have lost that much here, no position is opened until the next trading day |
| `M` / `T` | switch between live and sandbox / choose a color theme, both only while scalping is off |
| `q` | quit, or back to the terminal when you came from there with `K` |

`x`, `h`, F6 and F7 work while scalping is off too. Take care with `h`: in the trading terminal it hides figures, here it sends an order at once. For a position opened elsewhere, `x` asks first, and `h` and `r` are refused.

`?` shows every key, and the [reference](docs/openalgo-cli.md#keys-of-the-scalper) explains them, with all flags.

<p align="center">
  <img src="docs/images/scalp-single.png" width="900" alt="Scalper on one future with an open position and lines for entry, stop and target in the chart.">
  <br>
  <em><code>openalgo scalp</code> on one symbol in sandbox mode. Prices are recorded.</em>
</p>

Know this before you trade with it:

- **The stops run inside this program, not at your broker.** They work only while its window is open, the computer is awake, and OpenAlgo and the price feed are connected. A crash or a power cut leaves the position open without a stop. The stop is saved and runs again when you start `openalgo scalp` with the same server address and API key.
- **A new position has no stop unless you set one,** with `--sl`, which counts until you quit, or with `s`. A target is no stop, and a trailing stop alone does nothing until the price has moved in your favor. Set a stop as well.
- **Every exit is a market order.** The price you get can be worse than the stop, most of all in a fast or thin market.
- **Do not use it in Semi-Auto mode.** Its exits would wait for your approval too.
- **Entries are market orders, or limit orders with a cap that you choose with `n`,** in the one underlying or symbol on the screen. What has not filled after 2 seconds is cancelled. If the program is killed in that time, the order stays at the broker and can fill without a stop. For baskets and orders that stay, use the trading terminal.
- **The loss limit closes nothing.** Your loss can grow past it until your stop, or you, close the position.

The [reference](docs/openalgo-cli.md#stops-targets-and-trailing-stops) says what happens to the stops in every other case.

## Sandbox Mode (Analyzer Mode)

OpenAlgo has a server-side **analyzer mode**, also called **sandbox mode**. While it is on, orders are simulated by the server against live market data instead of being sent to the broker, and positions, funds and the order book reflect the sandbox. The mode belongs to the server, not to the CLI: the same order is a sandbox order or a live order depending on the server's current state, and a switch counts for every program that uses the server. A strategy run is the exception: it goes by its own `--mode`, so one started with `--mode live` sends real orders while the server is in sandbox mode.

In the two full-screen programs `M` switches it, after a window that says what changes. Open orders and positions stay in the mode they were made in.

<p align="center">
  <img src="docs/images/tui-mode-switch.png" width="900" alt="Window that asks whether to switch the server from LIVE to SANDBOX and says what that changes.">
  <br>
  <em>The switch between LIVE and SANDBOX. Prices are recorded.</em>
</p>

The commands for it:

```bash
openalgo analyzer status                 # is the server in analyzer mode?
openalgo analyzer toggle --mode=true     # switch to analyzer (sandbox) mode
openalgo analyzer toggle --mode=false    # switch to live trading - real orders
```

Check `openalgo analyzer status` before trading when you are not sure which mode the server is in. In analyzer (sandbox) mode, `MIS` orders are refused after the exchange's square-off time (15:15 IST for NSE and BSE by default) until the next session; use `CNC` for equity and `NRML` for futures and options.

`openalgo portfolio holdings` always reads the live broker account, in sandbox mode too.

## Semi-Auto Mode

When the order mode on the server's API Key page is **Semi-Auto**, OpenAlgo does not place orders that arrive through the API. It queues them until a person approves them in the Action Center. The command still succeeds, so the CLI says so on stderr:

```
Order queued, not placed: approve it in the OpenAlgo Action Center (pending order 42).
```

`--quiet` hides this line. In scripts, look at the reply: a placed order has an `orderid` (`trigger_id` for `gtt place`), a queued one has `"mode": "semi_auto"` and a `pending_order_id`. Do not send a queued order again, as that queues a second one.

Semi-Auto mode also refuses some actions with exit code 2: changing the analyzer mode, and, in live trading, modifying or cancelling orders and closing positions. Do these in the OpenAlgo dashboard, or switch the order mode to Auto.

## Built for Scripts and Agents

Two commands are made for a person, `openalgo tui` and `openalgo scalp`. All others are designed for AI agents, scripts, and automation pipelines: there are no confirmation prompts, "are you sure?" dialogs, or interactive guardrails. Every command executes immediately against whatever your OpenAlgo server is connected to.

Destructive commands are truly destructive:

- `openalgo position close-all` squares off every open position in the account, across all exchanges. `--strategy` is only a tag, not a filter.
- `openalgo order cancel-all` cancels every open order in the account without listing them first.
- `openalgo strategy close-all` exits every open leg of a running strategy.
- `openalgo analyzer toggle --mode=false` switches the server out of analyzer mode, so every subsequent order goes to your broker as a live order.

### What It Is Used For

1. **AI agent harnesses.** Give any AI agent that can run shell commands this CLI, and it can read positions, funds and quotes, reason about them, and place or manage orders. API commands return JSON, errors are structured JSON with exit codes, `--help-all` and `--schema` let the agent discover the surface at runtime, and the built-in [agent skill](#agent-skill) teaches it the tool.
2. **Human-in-the-loop execution.** An agent or script proposes an order with `--dry-run`, a human or policy layer approves the exact request body, and the same body is sent.
3. **Scheduled automation.** Cron jobs, CI or task schedulers square off positions, snapshot P&L, or alert on rejected orders with a few lines of shell: `openalgo position list --jq '...'`.
4. **Research and data pipelines.** Historical candles, the instrument master, option chains, Greeks and backtest results go straight into data frames, databases or spreadsheets with `--csv`.
5. **Live monitoring.** `openalgo stream ltp|quote|depth|orders` emits NDJSON for alerting scripts, dashboards or an agent watching order updates.
6. **Strategy Module operations.** Start, stop and audit strategies (runs, orders, risk events) from scripts or chat-ops.
7. **Ops and debugging.** `openalgo doctor` checks connectivity, the broker session and sandbox mode. `--debug` and `--trace` show the exact request with the API key redacted, which is useful for reproducing a problem in a charting platform or webhook integration.
8. **A universal adapter.** Anything that can run a process (a spreadsheet macro, a workflow tool, a program in any language) can drive OpenAlgo without an SDK.

Where it is not the right tool: tick-by-tick, latency-sensitive strategies (each command is a new process; use the Python SDK or the WebSocket directly), and long-running conversational sessions, where OpenAlgo's MCP server fits better.

## Agent Skill

The skill is a text file that teaches a coding agent how to use this CLI. It is built into the binary, so it always matches the installed version.

```bash
openalgo skill install                    # for the coding agents found on this machine
openalgo skill install --agent all        # for every supported agent
openalgo skill install --agent claude --project   # in the current project folder
openalgo skill status                     # current, outdated, modified or missing
openalgo skill uninstall                  # remove the files openalgo wrote
openalgo skill show                       # print it, for any other agent
```

| `--agent` | User folder | Project folder (`--project`) |
|---|---|---|
| `claude` | `~/.claude/skills/openalgo-cli` (or under `CLAUDE_CONFIG_DIR`) | `.claude/skills/openalgo-cli` |
| `codex`, and other agents that read the shared folder | `~/.agents/skills/openalgo-cli` | `.agents/skills/openalgo-cli` |

- `install.sh` and `install.ps1` run `skill install` for you. If you used `go install`, or ran `install.sh` with `sudo`, run it once yourself.
- `openalgo update` refreshes the copies in the user folders. Refresh a project copy with `openalgo skill install --project`.
- A skill you edited is never replaced: it is reported as `modified` until you pass `--force`. Nothing is written through a symbolic link, even with `--force`.

## Quick Start

```bash
# Save the server address and API key in a profile
openalgo profile login

# Check connectivity and the trading mode
openalgo ping
openalgo analyzer status

# Account
openalgo account funds
openalgo position list

# Market data
openalgo data quote --symbol RELIANCE --exchange NSE
openalgo data history --symbol SBIN --exchange NSE --interval 5m --start-date 2026-09-01 --end-date 2026-09-25

# Place a limit order for equity delivery
openalgo order place --symbol SBIN --exchange NSE --action BUY --quantity 1 --pricetype LIMIT --price 800 --product CNC

# Open orders and trades
openalgo order list
openalgo order trades
```

## Authentication

OpenAlgo authenticates every request with a single API key issued by your OpenAlgo server. The key is only valid for the server that issued it, so the CLI always stores and resolves the key together with that server's host.

`openalgo profile login` prompts for the host (default `http://127.0.0.1:5000`) and the API key, and stores a profile in `~/.config/openalgo/profiles/<name>.yaml` with restricted file permissions.

```bash
openalgo profile login                     # default profile
openalgo profile login --name vps          # named profile for another server
openalgo profile list                      # list profiles
openalgo profile switch vps                # switch active profile
openalgo profile logout vps                # remove a profile
openalgo --profile vps position list       # one-off profile override
```

### Profiles for more than one server

One OpenAlgo server connects to one broker, so most people need one profile. A second one is for a second server, such as one at home and one for tests. Select it with `-p`:

```bash
openalgo profile login --name home --host http://127.0.0.1:5000
openalgo profile login --name test --host https://openalgo.example.com

openalgo -p home position list
openalgo -p test stream ltp --symbols NSE:SBIN
```

Each profile keeps its own host and API key, and a key is only ever sent to the host it belongs to.

### Environment variables

For scripts, CI, and agents, prefer environment variables so the key does not touch disk:

```bash
export OPENALGO_API_KEY=...
export OPENALGO_HOST=http://127.0.0.1:5000   # optional, this is the default
openalgo account funds --quiet
```

Credential lookup uses the first complete bundle, and never mixes fields across sources:

1. `OPENALGO_API_KEY` (with `OPENALGO_HOST`, default `http://127.0.0.1:5000`)
2. Profile `api_key` (with profile `host`, default `http://127.0.0.1:5000`)

`OPENALGO_HOST` on its own is ignored, so a stray host variable can never send a stored profile key to a different server. The one exception is `chart open`, which sends no key: when no key is stored either, it uses `OPENALGO_HOST`. The API key is never printed, including in `--dry-run` and `--debug` output.

## Commands

The CLI is generated from a curated OpenAPI spec of the OpenAlgo v1 API (`api/specs/openalgo-api.json`), so the installed binary is the source of truth for commands, flags, enum completions, validation, and response schemas.

```bash
openalgo --help-all              # Full command reference
openalgo order place --help      # Flags for one command
openalgo order place --schema    # Response fields without an API call
```

Every parameter is an explicit `--flag`. Flag names are the API field names in kebab-case: `trigger_price` becomes `--trigger-price`, `position_size` becomes `--position-size`, `expiry_date` becomes `--expiry-date`, `strategy_id` becomes `--strategy-id`.

### Trading

| Command | API endpoint | Description |
|---|---|---|
| `order place` | `/placeorder` | Place an order |
| `order smart` | `/placesmartorder` | Place an order sized against the current position (`--position-size`) |
| `order basket` | `/basketorder` | Place several orders at once (`--orders` JSON array) |
| `order split` | `/splitorder` | Split a large order into chunks (`--splitsize`) |
| `order modify` | `/modifyorder` | Modify an open order |
| `order cancel` | `/cancelorder` | Cancel one order (`--orderid`) |
| `order cancel-all` | `/cancelallorder` | Cancel every open order in the account |
| `order status` | `/orderstatus` | Status of one order |
| `order list` | `/orderbook` | Order book |
| `order trades` | `/tradebook` | Trade book |
| `gtt place` / `modify` / `cancel` / `list` | `/placegttorder` ... | Good-till-triggered orders (CNC or NRML only) |
| `position list` | `/positionbook` | Position book |
| `position get` | `/openposition` | Open quantity for one symbol |
| `position close-all` | `/closeposition` | Square off every open position in the account |
| `option order` | `/optionsorder` | Place an option order by ATM offset (`--offset ATM --option-type CE`) |
| `option multi-order` | `/optionsmultiorder` | Multi-leg option order (`--legs` JSON array) |
| `option symbol` | `/optionsymbol` | Resolve an option symbol from an offset |
| `option chain` | `/optionchain` | Option chain, optionally with Greeks. Its legs name no exchange: [where they are listed](docs/openalgo-cli.md#symbol-format-and-order-constants) |
| `option synthetic-future` | `/syntheticfuture` | Synthetic future price |
| `option greeks` / `multi-greeks` | `/optiongreeks` ... | Implied volatility and Greeks |
| `strategy list` / `status` | `/strategy/...` | Strategies and their state |
| `strategy start` / `stop` | `/strategy/...` | Start (`--mode sandbox` or `--mode live`) or stop a strategy run |
| `strategy close-all` / `close-leg` | `/strategy/...` | Exit all legs or one leg of a strategy |
| `strategy runs` / `orders` / `events` | `/strategy/...` | Run history, orders and event log |
| `tui` | several | The [trading terminal](#trading-terminal), for a person at the keyboard |
| `scalp` | several | The [keyboard scalper](#keyboard-scalper), for a person at the keyboard |

To flatten one symbol with `order smart`, pass both `--quantity 0` and `--position-size 0`, and the `--product` of the open position:

```bash
openalgo order smart --symbol SBIN --exchange NSE --action SELL --quantity 0 --position-size 0 --product CNC
```

With `--position-size 0` and a quantity above 0, a symbol that is already flat gets a **new trade** of that quantity. With quantity 0 nothing is placed when the symbol is flat; the reply has no `orderid`, or the command fails with `No OpenPosition Found. Not placing Exit order.`

`LIMIT` and `SL` orders need a `--price` above 0, and `SL` and `SL-M` orders a `--trigger-price` above 0. The CLI refuses them otherwise, before anything is sent. The price rule also covers each item of `--orders` and `--legs`; the trigger price of those items is not checked.

### Account and Market Data

| Command | API endpoint | Description |
|---|---|---|
| `account funds` | `/funds` | Available cash and margin used |
| `account holdings` | `/holdings` | Demat holdings |
| `account margin` | `/margin` | Margin required for a set of positions (`--positions` JSON array) |
| `account charges` | `/charges` | Estimated brokerage and statutory charges for one order |
| `data quote` / `quotes` | `/quotes`, `/multiquotes` | Quotes for one symbol or many (`--symbols` JSON array) |
| `data depth` | `/depth` | Market depth |
| `data history` | `/history` | Historical candles |
| `data intervals` | `/intervals` | Intervals the broker supports |
| `data ticker` | `/ticker/{symbol}` | Candles by ticker, JSON or text (`--format`) |
| `symbol get` / `search` | `/symbol`, `/search` | Symbol details and search |
| `symbol expiry` | `/expiry` | Expiry dates for futures or options |
| `symbol instruments` | `/instruments` | Instrument master download (JSON or `--format csv`) |
| `market holidays` / `timings` | `/market/...` | Exchange holidays and trading sessions |
| `analyzer status` / `toggle` | `/analyzer`, `/analyzer/toggle` | Analyzer (sandbox) mode |
| `analyzer pnl` | `/pnl/symbols` | Per-symbol P&L |
| `portfolio backtest` | `/portfolio/backtest` | Backtest a weighted portfolio (`--holdings` JSON array) |
| `portfolio tearsheet` | `/portfolio/tearsheet` | The same backtest as an HTML report |
| `portfolio holdings` | `/portfolio/holdings` | Analyze the holdings in the live broker account |
| `portfolio benchmarks` | `/portfolio/benchmarks` | Index symbols usable as `--benchmark` |
| `sip backtest` | `/sip/backtest` | Backtest a systematic investment plan (SIP) in one symbol |
| `sip frequencies` | `/sip/frequencies` | Installment frequencies a SIP backtest supports |
| `sector rotation` | `/sectorrotation` | Relative strength of sectors or symbols against a benchmark |
| `sector options` | `/sectorrotation/options` | Values that `sector rotation` accepts |

`account charges` uses the brokerage plan saved on the OpenAlgo server. It is an estimate, not your broker's own figure. A market order needs a `--price` too: pass the price you expect.

```bash
openalgo account charges --symbol RELIANCE --exchange NSE --action BUY --product CNC --quantity 50 --price 1350
```

### Backtests and Analysis

None of these commands places an order.

```bash
openalgo portfolio backtest --holdings '[{"symbol":"RELIANCE","weight":60},{"symbol":"INFY","weight":40}]' \
  --start-date 2023-01-01 --end-date 2025-12-31 --benchmark NIFTY --jq '.metrics'
openalgo portfolio tearsheet --holdings @holdings.json --start-date 2023-01-01 --end-date 2025-12-31 > report.html
openalgo portfolio holdings --lookback-days 730 --csv
openalgo sip backtest --symbol INFY --start-date 2020-01-01 --end-date 2025-12-31 --amount 5000 --include-grids=false --jq '.headline'
openalgo sector rotation --benchmark NIFTY500 --timeframe weekly --csv
```

- **Live account.** `portfolio holdings` always reads the live broker account, even in sandbox mode, and needs a broker login. When its analysis fails, the command still succeeds with `analysis` set to null and the reason in `analysis_error`. If both are null, no holding could be analyzed: see `skipped`.
- **Units.** `--brokerage-pct` (portfolio) is a fraction: `0.001` is 0.1 percent. `--brokerage-percent` (SIP) is a percent: `0.1` is 0.1 percent. Rates in the replies, such as `cagr` and `xirr`, are fractions.
- **Prices.** `--source db`, the default, reads the price history stored in Historify on the server. `--source api` asks the broker and needs a broker login. Portfolio returns exclude dividends.
- **Time.** These requests can be slow, so their timeout is 180 seconds unless you pass `--timeout`. The error `no complete reply` means the server was reached but did not finish in time. `--include-grids=false` leaves out the slowest part of a SIP backtest.

### Notifications

| Command | Description |
|---|---|
| `telegram config get` / `set` | Telegram bot configuration |
| `telegram start` / `stop` | Start or stop the Telegram bot |
| `telegram users` / `stats` | Linked users and bot statistics |
| `telegram broadcast` / `notify` | Send a message to all users or one user |
| `telegram preferences get` / `set` | Per-user notification preferences |
| `whatsapp notify` | Send a WhatsApp notification |
| `slack notify` | Post a message to the Slack channel saved in OpenAlgo (up to 4000 characters) |
| `discord notify` | Post a message to the Discord channel saved in OpenAlgo (up to 2000 characters) |

For Telegram, Slack and Discord, success only means the message was queued. Add `--wait-for-delivery=true` to send it now: Slack and Discord sends then fail if the service did not accept the message. Telegram still reports success, so read `message` in the reply: `Notification sent successfully` means delivered, `Notification queued for delivery` means the attempt failed. WhatsApp waits by default. HTTP 409 means the channel is turned off or not set up on the server.

### Utilities

| Command | Description |
|---|---|
| `ping` | Check the API key and server reachability |
| `chart open` | Open a symbol's chart in the browser and print its URL (`--no-browser` only prints it); needs no API key |
| `chart get` / `set` | Chart preferences (`set --preferences '{"key":"value"}'`) |
| `stream ltp` / `quote` / `depth` / `orders` | Live WebSocket feeds as NDJSON |
| `profile login` / `logout` / `list` / `switch` | Manage stored profiles |
| `api [METHOD] <path>` | Raw API request escape hatch |
| `doctor` | Check configuration, connectivity and the agent skill |
| `skill install` / `status` / `uninstall` / `show` | The [agent skill](#agent-skill) for coding agents |
| `update` | Check for and install CLI updates |
| `version` | Print the CLI version |
| `completion` | Shell completion scripts |

### Strategy name default

Order commands that take a `strategy` field (`order *`, `gtt *`, `position get`, `position close-all`, `option order`, `option multi-order`) default `--strategy` to `openalgo-cli`, so orders placed from the CLI are easy to find in the OpenAlgo order book. Pass `--strategy` to use your own tag. Orders from the [trading terminal](#trading-terminal) carry the tag `openalgo-tui`, and those of the [keyboard scalper](#keyboard-scalper) `openalgo-scalp`.

### JSON-valued flags

Flags that carry arrays or objects (`--orders`, `--legs`, `--positions`, `--symbols`, `--holdings`, `--instruments`, `--charges`, `--preferences`, `--filters`, `--phones`) take literal JSON, `@path/to/file.json`, or `-` for stdin. Array flags must be JSON arrays, and `--help` lists the item fields each needs. `--help` also marks required flags and lists the allowed values of flags such as `--product` and `--pricetype`; other values are rejected before a request is sent. `--exchange` is different: see [Symbols and Order Constants](#symbols-and-order-constants). `--expiry-date` accepts `DDMMMYY` (`27OCT26`) or the `DD-MMM-YY` form `symbol expiry` prints (`27-OCT-26`).

```bash
openalgo data quotes --symbols '[{"symbol":"RELIANCE","exchange":"NSE"},{"symbol":"INFY","exchange":"NSE"}]'
openalgo order basket --orders @basket.json
cat legs.json | openalgo option multi-order --underlying NIFTY --exchange NSE_INDEX --expiry-date 27OCT26 --legs -
```

### Windows shells

The examples in this README use POSIX shell quoting, which works as-is in Git Bash and WSL. PowerShell and Command Prompt pass quotes differently. Every form below is exercised on each commit by the `windows-shells` CI job.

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

## Symbols and Order Constants

OpenAlgo uses one symbol format across all brokers:

| Instrument | Format | Example |
|---|---|---|
| Equity | `[Base]` | `RELIANCE`, `SBIN` |
| Future | `[Base][DDMMMYY]FUT` | `BANKNIFTY24APR24FUT` |
| Option | `[Base][DDMMMYY][Strike][CE/PE]` | `NIFTY28MAR2420800CE` |

| Constant | Values |
|---|---|
| Exchange | `NSE` `BSE` `NFO` `BFO` `CDS` `BCD` `MCX` `NCDEX` `NCO` `NSE_INDEX` `BSE_INDEX` `MCX_INDEX` `GLOBAL_INDEX` `CRYPTO` |
| Product | `CNC` (equity delivery), `NRML` (futures and options), `MIS` (intraday) |
| Price type | `MARKET`, `LIMIT`, `SL` (stop-loss limit), `SL-M` (stop-loss market) |
| Action | `BUY`, `SELL` |

The exchange codes above are the ones this version knows. They complete in the shell and are corrected for letter case. Any other code is sent as you typed it and the server decides, so a new exchange on the server needs no CLI update. Quantities are whole numbers, except on `CRYPTO`, where fractions are allowed.

Index exchanges (`NSE_INDEX`, `BSE_INDEX`, `MCX_INDEX`, `GLOBAL_INDEX`) are quote-only. Expiry dates for option commands use `DDMMMYY`, for example `27OCT26`. Use `openalgo symbol search --query NIFTY --exchange NFO` to find exact symbols.

## Output

API commands return the OpenAlgo JSON response on stdout by default. They also support CSV output, inline jq filtering, quiet mode, response schemas, and request timeouts.

```bash
openalgo position list
openalgo position list --csv
openalgo order list --jq '.data.orders[] | {orderid, symbol, order_status}'
openalgo account funds --quiet
openalgo data history --symbol NIFTY --exchange NSE_INDEX --interval D --start-date 2025-01-01 --end-date 2026-09-25 --timeout 120
openalgo order list --schema
```

- `--csv` renders the list inside the response (for example the orders in the order book, basket and split results, multi-quote results, or option chain strikes) as CSV. Nested objects become dotted columns (`data.ltp`, `ce.ltp`), arrays are written as JSON text, numbers keep the exact text the server sent, and a list of plain values (expiry dates) becomes one column.
- `--jq` applies a jq expression without requiring an external `jq` install.
- `--schema` prints the response fields without calling the API.
- `--dry-run` on any command that changes state prints the request body without sending it. The API key is never included.

```bash
openalgo order place --symbol SBIN --exchange NSE --action BUY --quantity 1 --pricetype LIMIT --price 800 --product CNC --dry-run
```

Non-JSON responses, such as `symbol instruments --format csv`, `data ticker --format txt` and `portfolio tearsheet` (HTML), are written to stdout verbatim; `--jq` on them is an error.

`openalgo tui` and `openalgo scalp` draw on the screen and print no data. They have no `--csv`, `--jq` or `--schema` output.

Operational commands such as `version`, `doctor`, `profile`, `skill`, `chart open`, `update`, `completion`, and help emit human-readable text. The exception is `openalgo update --check`, which emits JSON for automation.

Use `openalgo api [METHOD] <path>` for endpoints or fields the generated commands do not cover. Paths are relative to `/api/v1` and the API key is injected for you:

```bash
openalgo api POST /funds
echo '{"symbol":"RELIANCE","exchange":"NSE"}' | openalgo api POST /quotes
openalgo api POST /quotes --body @quote.json --csv
```

The body comes from `--body` (JSON, `@file`, or `-` for stdin) or from piped or redirected stdin; piped stdin that stays silent for 2 seconds counts as no body, so an inherited open pipe never hangs the command. With `--csv`, the response's `data` field is rendered as rows. Raw calls skip the checks of the named commands, such as the limit price rule.

## Streaming

`stream` commands connect to the OpenAlgo WebSocket server and print one JSON object per line (NDJSON) until Ctrl-C, `--count N` messages, or `--duration 30s`. `--jq` applies to each message. `--verbose` prints the WebSocket URL and connect time, `--debug` every frame sent and received (API key redacted), and `--schema` the message shape.

```bash
openalgo stream ltp --help
openalgo stream quote --symbols NSE:RELIANCE --count 10
openalgo stream orders --duration 5m
```

The WebSocket URL is derived from the host: `http://host:5000` becomes `ws://host:8765`, additional instances keep the same offset (`http://host:5001` becomes `ws://host:8766`), and `https://domain` becomes `wss://domain/ws`. Override it with a profile `ws_url` field (`openalgo profile login --ws-url ...`), or with `OPENALGO_WS_URL` when the credentials come from `OPENALGO_API_KEY`. With profile credentials `OPENALGO_WS_URL` is ignored, so an environment variable can never redirect a stored key.

## Errors and Exit Codes

Errors are JSON on stderr:

```json
{"error":"Invalid openalgo apikey","status":403,"hint":"Either the broker session has ended or the API key is wrong; OpenAlgo reports both the same way. First check the broker login in the OpenAlgo dashboard, because sessions usually end daily. If the broker is logged in, copy the key from API Key in the dashboard and run `openalgo profile login`. `openalgo doctor` tells the two apart.","method":"POST","path":"/api/v1/funds"}
```

OpenAlgo can return HTTP 200 with `{"status":"error"}`; the CLI treats that as an error too.

| Code | Meaning |
|------|---------|
| `0` | Success |
| `1` | API or general error, also when every order of a list failed |
| `2` | Refused (401 or 403), or no API key configured |
| `3` | Some orders of a basket, split or multi-leg order failed, and the others were placed |

Exit code 2 does not always mean a wrong key. The server gives the same answer when the broker session has ended, which usually happens daily, so check the broker login in the OpenAlgo dashboard first. `openalgo doctor` tells the two apart. Actions that Semi-Auto mode refuses also exit with 2; the hint then says that the key is fine.

Read-only requests are retried on 429 and 5xx with exponential backoff. The slow commands (backtests, `portfolio holdings` and `sector rotation`) are not repeated after a 504, because the server may still be working on the first request. The CLI waits at most 10 seconds before it repeats a read. A request that changes state (orders, cancels, toggles) is repeated only when OpenAlgo's own rate limiter refused it and the wait is at most 2 seconds, so the CLI never causes a duplicate order.

The error of such a request starts with `outcome unknown` when it timed out or lost its connection after it was sent, when the server answered with a status of 500 or higher or 408, or when the reply is a redirect, a web page, empty or cut. The order may have been placed: look at the list that the hint names (`openalgo order list`, or `openalgo gtt list` for a standing order) before you send it again. The server's own words follow and often say that the broker refused it. A few refusals that OpenAlgo gives before it calls the broker stay plain errors.

Redirects are never followed, because they would carry the API key to another address. The error names the new address; set it as the host if it is yours.

`order basket`, `order split`, `option multi-order` and split option orders send several orders, and some can fail while others are placed. The reply is printed in any case; stderr says how many failed, and the exit code is 3 when some failed and 1 when all did. Check every entry in `results`. If the `message` of a failed entry says that the order may have been placed, its outcome is unknown as well: check the order book before you place that one again, and never resend the whole list.

Messages (`telegram`, `whatsapp`, `slack` and `discord` sends) are also repeated only after a 429 with a short wait. If OpenAlgo itself reports the failure, the error says why. The message was not delivered, with one exception: if the service `did not answer in time`, it can still have arrived, so check the channel before sending again. After a timeout, or a server error without an OpenAlgo reply, the error starts with `outcome unknown`: check the channel before sending again.

## Configuration

| Variable | Description |
|----------|-------------|
| `OPENALGO_API_KEY` | API key from your OpenAlgo server. |
| `OPENALGO_HOST` | Server address used with `OPENALGO_API_KEY`. Defaults to `http://127.0.0.1:5000`. |
| `OPENALGO_WS_URL` | WebSocket URL for `stream`, `tui` and `scalp`. Applies only together with `OPENALGO_API_KEY`; profiles use their `ws_url` field. Defaults to one derived from the host. |
| `OPENALGO_PROFILE` | Profile name to use. |
| `OPENALGO_OUTPUT` | Default output format: `json` or `csv`. |
| `OPENALGO_CONFIG_DIR` | Config directory. Defaults to `~/.config/openalgo`. `profile login` needs it when there is no home folder. |
| `OPENALGO_QUIET` | Suppress non-data output such as warnings, hints, and color. |
| `OPENALGO_VERBOSE` | Show HTTP request summaries on stderr. |
| `OPENALGO_DEBUG` | Show HTTP request and response headers and bodies on stderr. |
| `OPENALGO_TRACE` | Show HTTP timing breakdown on stderr. |

The config folder holds your API key (`profiles/`), the saved stops and settings of the scalper (`scalp/`), and the watchlists, alerts and settings of the trading terminal (`terminal/`).

Global flags: `--csv`, `--jq`, `--profile`/`-p`, `--verbose`/`-v`, `--debug`, `--trace`, `--quiet`/`-q`, `--schema`, `--timeout` (seconds; default 30, or 180 for portfolio and SIP backtests, `portfolio holdings` and `sector rotation`).

## Automation Notes

For AI agents, install the [agent skill](#agent-skill). It covers installation, authentication and safe use of the trading commands. Agents must not start `openalgo tui` or `openalgo scalp`, which are for a person at a terminal.

- Run `openalgo analyzer status --quiet` before placing orders so you know whether they are sandbox or live.
- Use `--dry-run` to preview any state-changing request.
- Use `--quiet` and check exit codes rather than parsing stderr.
- Treat an order as placed only if the reply has an `orderid`. A `pending_order_id` means it waits for approval ([Semi-Auto Mode](#semi-auto-mode)). For baskets, splits and multi-leg orders, check every entry in `results`.
- Keep `--strategy` consistent per workflow so its orders are easy to find in the order book. It is a tag only: `position close-all` and `order cancel-all` act on the whole account.

## Diagnostics

```bash
openalgo doctor                    # Check config, server reachability and the API key
openalgo account funds --verbose   # Request summary on stderr
openalgo account funds --trace     # DNS, TLS, TTFB, and total timing on stderr
openalgo account funds --debug     # Headers and bodies on stderr
```

When the server refuses the key, `doctor` checks the key on its own and says which it is: `API key is valid, broker is not logged in`, `API key is wrong`, or `Unknown cause`. It also shows whether the agent skill is installed and up to date; a missing skill does not fail the check.

The API key is always scrubbed from diagnostic output.

## Shell Completions

```bash
openalgo completion bash
openalgo completion zsh
openalgo completion fish
openalgo completion powershell
```

Save the generated completion script where your shell expects it, then open a new shell. Flags such as `--exchange`, `--product`, `--pricetype` and `--action` complete with the values the CLI knows.

## Self-Update

```bash
openalgo update          # Check for updates and prompt to install
openalgo update --yes    # Check and install without prompting
openalgo update --check  # Machine-readable update check
```

| Install method | Upgrade command |
|---|---|
| Go | `go install github.com/marketcalls/openalgo-cli/cmd/openalgo@latest` |
| Homebrew | `brew upgrade marketcalls/tap/openalgo-cli` |
| Install script (`install.sh` / `install.ps1`) | Re-runs the install script with `OPENALGO_INSTALL_DIR` set to the current binary's directory |

End `openalgo tui` and `openalgo scalp` first: an open window goes on with the old version. After an upgrade, the CLI also refreshes the [agent skill](#agent-skill) in the user folders. It does not add one you removed or replace one you edited.

## Uninstall

1. If a position still has a stop in `openalgo scalp`, close it or leave a stop order at the broker first. Without the program nothing watches it.
2. `openalgo skill uninstall` removes the skill for coding agents.
3. Delete the program. On macOS and Linux `command -v openalgo` prints where it is. On Windows delete the folder `%LOCALAPPDATA%\Programs\openalgo` and its entry in your user `Path`.
4. The config folder `~/.config/openalgo` stays, with your **API key** and saved stops. Delete it too if you do not come back.

Nothing changes on the OpenAlgo server. The [reference](docs/openalgo-cli.md#remove-the-cli) has the commands.

## Development

The CLI is driven by the OpenAPI spec in `api/specs/openalgo-api.json`, curated from the OpenAlgo API docs and the server's request schemas. Do not edit generated files directly. Change the spec or generator, then run `make generate`. See [AGENTS.md](AGENTS.md) for contributor rules.

```bash
make build            # Build binary to bin/openalgo
make test             # Run unit tests
make lint             # Run linter
make check            # Lint, test, and build
make generate         # Regenerate API client and command metadata
make spec-check       # Validate the spec
make test-integration # Run integration tests against an OpenAlgo server
```

Integration tests need an OpenAlgo server in analyzer (sandbox) mode:

```bash
export OPENALGO_TEST_API_KEY=...
export OPENALGO_TEST_HOST=http://127.0.0.1:5000   # optional
make test-integration
```

## Support

- **CLI issues:** Bugs, feature requests, or questions specific to this CLI: [GitHub Issues](https://github.com/marketcalls/openalgo-cli/issues).
- **OpenAlgo server:** Installation, brokers and platform questions: [OpenAlgo repository](https://github.com/marketcalls/openalgo) and [docs.openalgo.in](https://docs.openalgo.in).

## Openflare Technologies Ecosystem

This project is part of the **Openflare Technologies Ecosystem**, created by **Rajandran R** and developed and maintained by **Openflare Technologies**.

Website: [openflare.in](https://openflare.in)

## License

Apache 2.0. See [LICENSE](LICENSE).

Parts of this CLI (the command architecture, code generator, output pipeline, and build tooling) are adapted from another Apache 2.0 project. See [NOTICE](NOTICE) for the attribution.

The OpenAlgo server itself is licensed under AGPL-3.0. This CLI is a separate program that talks to an OpenAlgo server over its HTTP and WebSocket APIs; it does not include or link any OpenAlgo server code.
