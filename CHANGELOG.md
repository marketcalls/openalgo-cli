# Changelog

All notable changes to the OpenAlgo CLI. This is a 0.x version: commands, flags and output can change between releases, and this file names each change.

## Unreleased

### Changed

- **The option chain shows how many strikes it has, and how to change that.** Its title says `10 each side`, and the line of keys names `[ ] strikes`. At 5 and at 50 on each side the keys say that this is the end.
- **The strike at the money has a color of its own** in the option chain, in every theme that has colors. The `*` beside it stays.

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
