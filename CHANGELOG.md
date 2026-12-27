# Changelog

All notable changes to the OpenAlgo CLI. This is a 0.x version: commands, flags and output can change between releases, and this file names each change.

## v0.2.0 - 2026-12-28

### Added

- **The terminal can cancel all open orders at once.** `X` in the Orders pane lists them, up to 50 and those of other programs too, and Enter cancels them one after the other, with one request for each. Enter works only after 1.5 seconds and once you have seen the whole list. When stops of open positions are in it, the review names them and needs `y`.
- **The terminal can close all positions at once.** `C` in the Positions pane lists them, up to 25 and those of other programs too, with the orders on each. For one position after the other, Enter cancels its orders, the stop last and only when the others are gone, waits until they have ended, and closes it at the market. A position that cannot be closed safely together with others stays as it is, and the review says why. What has not begun 90 seconds after Enter is not sent.
- **A position is only called closed when the position book shows it.** Until then the line is being checked, and what is still open after its close is named with its size.
- **A position that is left without its stop is an alarm.** If the orders on a position were cancelled and its close then fails, or nobody knows whether the stop is still there, the first notice on the screen names it until you dismiss it. An outage of OpenAlgo right after the cancel does not keep the close back: it leaves when the server answers again in the same mode, for at most 30 seconds. The alarm is there during that time too, and says whether OpenAlgo takes no connection or may have the close already. Look at the position before you close it by hand then.
- **"Sent from here" says what became of each order and each position:** cancelled, closed, filled before, still open, not sent or unknown. `x` there sends nothing more. After a restart nothing goes on by itself.
- **The scalper can enter with limit orders that have a cap.** Press `n` while scalping is off and choose `0.1%` to `20%`: a buy then fills at most that much above the ask, and a sell at most that much below the bid. What has not filled after 2 seconds is cancelled. The second line of the screen always says `MARKET` or `LIMIT`, and each arrow key shows how far it can fill. Market orders stay the default, and exits are always market orders. Coins of a spot market have no limit entries yet: they are refused, and no market order goes out in their place. If the program is killed in the 2 seconds before the cancel, the order stays at the broker and can fill without a stop; the next start cancels it.
- **The scalper has a loss limit of the day.** Press `l` and type an amount. When you have lost that much in the scalper, scalping turns off and no position is opened until the next trading day of the exchange. It closes nothing: your stops, `x`, `h`, F6 and F7 go on working. Live and sandbox mode have a limit each. Raising it needs scalping off and a wait of 60 seconds. An older version of the program drops the limit when it saves.
- **New alarms in the scalper:** a limit order that could not be cancelled, one that may be open at your broker, and `COINS MAY HAVE NO STOP` when the wallet has more of a coin than your orders here explain.

### Changed

- **The option chain shows how many strikes it has, and how to change that.** Its title says `10 each side`, and the line of keys names `[ ] strikes`. From 5 to 50 on each side they change by 5, and one more `]` shows every strike of the expiry.
- **All strikes of an expiry in the option chain.** The title says how many there are, such as `all 214 strikes`, or `maybe not all` when the server may have more. Prices are read for the rows on screen. Greeks are read for at most 50 strikes on each side of the money. A line under the strikes says both, also in a small window.
- **The strikes near the money are there first.** With more than 10 on each side the chain reads 10 first and the others right after them. The title says `10 of 50 each side` until then.
- **An order goes before a big chain.** While a ticket or a review is open, or an order has no answer, no more than 10 strikes on each side are read. With a higher setting the open interest and Greeks keep their age, which is shown as a warning after 2 minutes. While you change the number of strikes, the server never has two big reads at once.
- **The option chain opens with the money in the middle,** and `m` puts it back there. The selected strike stays on its line when strikes come or go.
- **The strike at the money has a color of its own** in the option chain, in every theme that has colors. The `*` beside it stays.
- **The option chain marks the strikes you hold** with the number of lots, such as `+2` or `-1`, or with a letter where there is no room. Private mode hides the number.
- **Exit code 3: some orders of a list failed.** `order basket`, `order split`, `option multi-order` and split option orders print the reply as before, and say on stderr how many of how many orders failed and why. The exit code is 3 when some failed and 1 when all did. It was 0. Scripts that check only for 0 now see the failure.

### Fixed in the commands

- **The API key never follows a redirect,** at login or in any command. Before, an order and the key could reach another address, and its answer was taken for a success.
- **A web page, an empty or a cut reply is no longer taken for a placed order.** The command fails with `outcome unknown`. Reads that get a web page or an empty reply fail too.
- **A server error after an order is an unknown outcome.** Every answer with a status of 500 or higher, or 408, to a request that changes something starts with `outcome unknown` and says where to look before you send it again.
- **No long wait after a rate limit.** The CLI waits at most 2 seconds before it repeats a write and 10 seconds for a read, and otherwise says how long the server asked to wait.
- **A stop without a trigger is refused in a basket or a multi-leg order,** before anything is sent.
- **Notes before a mistake:** `gtt place` and `gtt modify` with `--pricetype MARKET` say that such a stop may not trade behind some brokers, and `order modify` says when it sends disclosed quantity 0.
- **A damaged `config.yaml` no longer sends an order to the wrong server.** When it is not known which of several profiles is active, commands that need the key stop and ask for `openalgo profile switch <name>`. A full disk or a crash cannot empty the files any more.
- **The API key is never saved in the current folder** when there is no home folder, and `profile login` and `doctor` warn when the connection is not encrypted.
- **Text from the server cannot control the terminal.** Output to files and pipes is unchanged.
- **`install.sh` stops before the download when a folder has the name of the program,** and names it.

### Fixed in the trading terminal

- **No order leaves long after Enter.** When the disk fails or does not answer within a second, a new order or a change is not sent and the report says so. Cancels and closes still go out.
- **A change is refused when the order is no longer what you opened.** The review says what it was and what it is now. The review of a changed standing order shows what it was before.
- **The two sides of a standing order are never made alike without a word.** A pair with different quantities, sides, products or price types shows both, and can only be cancelled.
- **Two more warnings that you accept with `y`:** a standing MARKET order, which some brokers turn into a limit order near the price of now, and an `SL` order whose limit is on the side of its trigger where it does not trade at once.
- **The first chart no longer waits** for the details of every row of a long watchlist, and the candles are read again at once when live prices are back after a break.
- **Old figures look old.** The first line says so when the figures have stopped, a price that has not moved shows its age, and the title of a daily or longer chart says that it is not live and when it was read.
- **The high and the low of the day move with the live price.**
- **An old price no longer looks live when its row comes back on screen.** It is dim and shows its age until a new price or a quote confirms it, and a review warns about it. This also holds for the bid and ask of a contract without a last price, and for a quote that was asked for before the row came back.
- **A click in the option chain selects the strike under the mouse,** also when the chain got other rows in the same moment.
- **Rows on screen no longer wait for the prices of rows that have gone** while you scroll through a long option chain.
- **`b` and `s` open no ticket for the contract of another expiry** while the option chain is still being read, and a click on an old bid or ask leaves the price of the ticket empty.
- **Market hours:** the terminal knows that a market is closed on a long weekend, and an index follows the hours of its exchange, so an evening is not taken for a silent connection.
- **Lot and tick sizes are read again** before the market opens and after a new login to the broker, not only at midnight.

### Fixed in the scalper

- **Coins of an order that is found late are not counted twice,** which could sell coins you had before, and coins of an order that the broker reports as cancelled with nothing filled are not forgotten when they did fill.
- **After a restart** an entry of the last session gets its stop also when there had been no price for one yet, a position in doubt can still be recognized as your own, and the first press is not refused for a contract with nothing open.
- **Pressing `x` again no longer sends another piece** when the position shows that the last one was sold.
- **An order whose reply comes after its position was closed** is followed again and gets its stop, and an alarm says when an order may be open in the other mode.
- **No entry that is late.** When the computer sleeps or stands still while an entry is being saved, the entry is dropped and the scalper says to press again. Exits and stops are not held back.
- **A paste whose end gets lost no longer leaves the scalper deaf.** After one second without text, Esc, Ctrl+C or F6 works again, and nothing of the paste is used.
- **A pasted value can no longer remove a stop,** and a stop distance larger than the price no longer replaces a stop that works. The old one stays, and the scalper says why.
- **No false "stops are not working" alarm on Sundays, holidays and long weekends.** Hours that are not known still raise the alarm.
- **The chart draws no candles after the close,** and does not follow a server clock that is more than two minutes off.
- **Lot size, tick size and freeze quantity are read again every 10 minutes,** so a scalper that is left open overnight takes up the server's new list of contracts. A new lot size on screen turns scalping off, because the same number of lots is then another quantity.

## v0.1.0 - 2026-12-25

Two full-screen programs for trading by hand: `openalgo tui`, a trading terminal where you review every order, and `openalgo scalp`, a keyboard scalper that sends a market order with one key and runs stops. For scripts and agents, every OpenAlgo operation that a caller can use now has a command (76, up from 65), and failures give their real reason.

**Before you update:** macOS 11 is no longer supported. The CLI needs macOS 12, Windows 10 or Linux.

### Added for traders

- **`openalgo tui`, a trading terminal on a full screen.** Watchlists, live charts with indicators, option chains with Greeks, market depth, orders, positions, holdings, funds, baskets, standing orders, price alerts and strategies, with live prices and one key to hide private figures.
  - **Every order is reviewed before it is sent,** with its value, margin, estimated charges and warnings, and nothing is ever sent twice.
  - **It runs no stops,** and has no key that closes or cancels everything. In Semi-Auto mode its orders wait for your approval in OpenAlgo.
- **`openalgo scalp`, a keyboard scalper.** Options with the call and the put side by side, or one future, stock or coin with its order book, live prices and a live chart.
  - **Keys:** once scalping is turned on, the arrows buy and sell at the market. Esc or another symbol turns it off. `x` closes, `h` halves and `r` reverses the selected position, F6 closes everything opened here. One key press sends at most one order.
  - **Stops, targets and trailing stops** in points or percent, checked on every price. **They run inside the program, only while it is open, awake and connected.** A target or a trailing stop alone does not limit a loss. When you quit, it offers to leave a stop order at the broker. After a crash the saved stops come back when you start it with the same server address and API key.
  - **A stop does not go to another position without a word.** When the average price of a position changed while the scalper was closed, it asks whether it is still the same one.
  - **Alarms** cover the screen when a stop cannot work or an exit is rejected, late or not answered.
- **From one to the other:** `K` in the terminal opens the scalper with the selected symbol, with scalping off, and `q` in the scalper comes back to where you were. Price alerts do not ring meanwhile.
- **The switch between live and sandbox:** `LIVE` or `SANDBOX` is always on the screen of both programs. `M` or F8 switches the whole server, after a window that says what this changes. Going to live takes `y` and then Enter.
- **Color themes:** `T` opens nineteen of them in both programs, which share the one you choose. Ten have a background of their own, one is for those who cannot tell red from green, one has no colors, and you can write your own. `LIVE` and `SANDBOX` look the same in all.
- **One window per account trades** on a computer, whichever of the two programs it is. A second one only watches.

### Added for scripts and agents

- **Charges:** `account charges` estimates brokerage and statutory charges for one order from the plan saved on the server.
- **Portfolio analysis:** `portfolio backtest`, `tearsheet` (an HTML report), `holdings` and `benchmarks`.
- **SIP and sectors:** `sip backtest`, `sip frequencies`, `sector rotation` and `sector options`.
- **Messages:** `slack notify` and `discord notify`.
- **`openalgo chart open`** opens a symbol's chart in the browser. `--no-browser` only prints the URL. It needs no API key.
- **`openalgo skill install`, `status`, `uninstall` and `show`:** the agent skill is part of the binary, for `claude`, `codex` and other agents that read the shared `.agents` folder. A skill you edited is never replaced without `--force`.
- **A note on stderr when an order is queued, not placed.** In Semi-Auto mode the server answers with success while the order waits for approval. `--quiet` hides the note.
- **The help of `option chain` says on which exchange its legs are,** because the reply does not.

### Changed

- **macOS 12 or newer is needed.** `install.sh` stops on an older one, changes nothing, and names v0.0.3, the last version for macOS 11.
- **Go 1.26 or newer** is needed for `go install` and to build from source. The install scripts need no Go.
- **The install scripts write the agent skill** into the folders of the coding agents they find. Set `OPENALGO_NO_SKILL=1` to skip this. `openalgo update` refreshes the copies in the user folders.
- **`LIMIT` and `SL` orders without a price above 0 are refused before they are sent**, on every order command, including items of a basket or a multi-leg order. Before, price 0 went to the server.
- **An exchange the CLI does not know is sent to the server**, which decides. Known exchanges still complete in the shell and are corrected for letter case.
- **Slow commands wait 180 seconds instead of 30:** portfolio and SIP backtests, `portfolio holdings` and `sector rotation`. `--timeout` still wins. They are not repeated after a 504.

### Fixed

- **Exit code 2 no longer blames the API key alone.** The server refuses a wrong key and an ended broker session alike, so the hint names both, and `openalgo doctor` finds out which it is.
- **Failed messages report the server's reason.** A message that OpenAlgo says it could not deliver is no longer reported as `outcome unknown`. Orders keep the strict wording.
- **A slow server is no longer reported as unreachable.** A read that times out after the connection was made says `no complete reply` and names `--timeout`.
- **Install on macOS and Linux:**
  - When the install folder is not on `PATH`, `install.sh` prints the line for your shell's settings file, and the next step with its full path, so that it works at once.
  - A terminal that runs translated on Apple silicon now gets the program for Apple silicon.
  - The program is replaced in one step: a window that is open goes on, and a full disk leaves the old version in place.
- **`openalgo update` leads from a release candidate to its release.** To somebody with `v0.1.0-rc.1` it said that v0.1.0 is not newer.
- **Install and update on Windows:**
  - An update no longer stops when a window still runs the version before the last one, and the old program comes back when the new one cannot be copied.
  - `install.ps1` no longer changes the settings of your PowerShell window, and keeps variables such as `%USERPROFILE%` in your `Path` as they are.
  - A profile named like a device of Windows, such as `con` or `nul`, is refused. Windows would write the key to that device and not into a file.

## v0.0.3 - 2026-09-26

Install and update reliability, found by the new release smoke test minutes after v0.0.2 shipped.

### Fixed

- **Install on shared or NAT'd networks.** `install.sh` and `install.ps1` looked up the latest release through the GitHub API, which allows 60 anonymous requests per hour per IP; on busy networks the install failed with "could not determine the latest release". They now read the `github.com/.../releases/latest` redirect and fall back to the API. `openalgo update --check` uses the same fallback when the API answers 403 or 429.
- **`openalgo update` from PowerShell 7 on Windows.** The upgrade runs `install.ps1` in Windows PowerShell 5.1. Started from PowerShell 7, 5.1 inherits PowerShell 7's module path and cannot load script-module cmdlets, so the install stopped at "Get-FileHash is not recognized". The script now hashes and unzips with .NET directly, and the CLI clears `PSModulePath` for the child process. Because installs and updates always fetch the script from `main`, v0.0.1 and v0.0.2 binaries upgrade correctly too.
- **Windows PowerShell 5.1 installs** enable TLS 1.2 explicitly (older defaults can exclude it) and hide the download progress bar, which made downloads several times slower.

## v0.0.2 - 2026-09-26

Windows hardening. If you use the CLI on macOS or Linux nothing changes, but upgrading is still recommended.

### Fixed

- **`openalgo update` on Windows.** The update copied the new `openalgo.exe` over the running one. Windows does not allow a running executable to be overwritten, so the copy step would fail. `install.ps1` now moves the running binary aside (`openalgo.exe.old`) before copying the new one, and removes the leftover on the next install. The fix lives in the install script on `main`, so updating from v0.0.1 also works.
- **Install method detection on Windows.** A binary installed with `go install` (for example `C:\Users\you\go\bin\openalgo.exe`) was treated as a script install because paths were compared with forward slashes only. `openalgo update` now suggests `go install ...@latest` for those binaries, as it already did on macOS and Linux.
- **JSON files written by Windows tools.** `--orders @file.json` (and every other JSON-valued flag, stdin with `-`, and `openalgo api --body`) now accepts files with a UTF-8 byte order mark or UTF-16 encoding, which Windows PowerShell 5.1 produces with `Out-File`, `>` and `Set-Content -Encoding utf8`. Before, these failed with "invalid JSON".

### Added

- **Windows shells section in the README** with tested quoting for PowerShell 7.3+, Windows PowerShell 5.1 and Command Prompt, and guidance to prefer `@file` or stdin for JSON flags.
- **CI on Linux, macOS and Windows.** Unit tests (with the race detector) and a binary smoke test run on all three on every commit, `go vet` covers all six release targets, and a `windows-shells` job runs every documented Windows quoting form in PowerShell 7, Windows PowerShell 5.1, Command Prompt and Git Bash.
- **Install smoke test workflow.** On every release, `install.sh` (Linux amd64, Linux arm64, macOS) and `install.ps1` (PowerShell 7 and 5.1) install the new version, then install v0.0.1 and run `openalgo update --yes` to prove an in-place upgrade works.

### Not changed

- Profiles are written with mode 0600 on macOS and Linux. Windows has no equivalent permission bits; the profile file inherits your user folder's access rules.
- Homebrew is still not available (`marketcalls/tap` is not published yet). Use the install scripts or `go install`.

## v0.0.1 - 2026-09-26

First public release.

### Added

- **65 OpenAlgo REST operations** generated from a curated OpenAPI spec: orders (regular, smart, basket, split, options, multi-leg options, GTT), positions, funds, holdings, margin, quotes, depth, history, ticker, symbol search and expiry, instruments, option chain, Greeks and synthetic futures, market holidays and timings, analyzer (sandbox) mode, the Strategy Module, Telegram and WhatsApp.
- **WebSocket streaming:** `openalgo stream ltp|quote|depth|orders`, newline-delimited JSON, with `--count` and `--duration`.
- **Profiles** per OpenAlgo instance (`openalgo profile login --name ... --host ...`, `-p name`). The API key and host always resolve together, so a key is only ever sent to the server it belongs to. The WebSocket URL follows the instance's port offset (5001 maps to 8766).
- **Agent-first output:** JSON on stdout, `--csv`, built-in `--jq`, `--schema` (response shape without an API call), `--dry-run` on every order-changing command, and structured JSON errors on stderr with exit codes 0, 1 and 2.
- **Safe retries:** rate-limited requests (429) are retried; order-changing requests are never replayed after a server error, because OpenAlgo has no idempotency key.
- **Diagnostics:** `openalgo doctor`, `--verbose`, `--debug` and `--trace`, with the API key always redacted.
- **Install scripts** for macOS and Linux (`install.sh`) and Windows (`install.ps1`) that verify release checksums, plus `openalgo update` for self-update.
- **Agent skill** at `.agents/skills/openalgo-cli/SKILL.md`, installable with `npx skills add marketcalls/openalgo-cli --skill openalgo-cli`.

### Known limitations

- `openalgo update` fails on Windows (fixed in v0.0.2).
- Windows was cross-compiled but not tested in this release.
