# OpenAlgo CLI

A single-binary CLI for the API of a self-hosted OpenAlgo server: orders, positions, market data, options, strategies, backtests and notifications from the command line, and two full-screen programs for a person: the trading terminal (`openalgo tui`), where every order is reviewed, and the keyboard scalper (`openalgo scalp`), where one key sends an order without a question. It needs Go 1.26 or newer to build.

## Core Principle: Generate Everything

The CLI is driven by an OpenAPI spec. Maximize what's generated, minimize what's hand-written. **Do not edit generated files directly** (`internal/api/*.gen.go`, `internal/cmd/commands.gen.go`). Change the spec or the generator (`cmd/generate/`), then `make generate`.

Every `operationId` in the spec must appear in either `cmdRegistry` or `cmdSkip` in the generator, and every registry entry must carry examples. The generator fails loudly otherwise. `cmdSkip` is for operations no CLI user can call, each with its reason; no code is generated for them. A new command group must also be attached in `internal/cmd/root.go`; `TestEveryOperationIsReachable` fails otherwise.

## The spec

`api/specs/openalgo-api.json` is an OpenAPI 3.1 document **curated by hand** from the OpenAlgo server: the API docs under `docs/api/` and the request schemas under `restx_api/` in [marketcalls/openalgo](https://github.com/marketcalls/openalgo). There is no upstream spec to download.

- The spec must match what the server actually accepts. When a field, enum, or endpoint changes upstream, update the spec from the server's `restx_api` schema (the docs can lag), then `make spec-check && make generate`.
- `apikey` is omitted from every operation - the CLI injects it.
- Operations with side effects carry `"x-mutating": true`. This drives `--dry-run` and the retry policy (mutating requests are never retried on 5xx). Get it right.
- Shared enums live in `components/schemas` (`Exchange`, `Product`, `PriceType`, `Action`); reference them instead of repeating values.

Spec extensions the generator reads:

| Extension | Where | Effect |
|---|---|---|
| `"x-mutating": true` | operation | Adds `--dry-run`, repeats only after a 429 of OpenAlgo's own limiter with a wait of at most 2 seconds, takes only a JSON reply with status `success` for an answer, treats 5xx and 408 as "outcome unknown", ends with exit code 3 or 1 when entries in `results` failed, and prints a note when the reply says the order was queued for approval (Semi-Auto mode). |
| `"x-notification": true` | operation, together with `x-mutating` | Sends with `DoNotify`: a 5xx that carries an OpenAlgo error body is a definite failure. Orders never get this; for them every 5xx and 408 is "outcome unknown", except the refusals listed in `internal/client/client.go`. |
| `"x-timeout-seconds": 180` | operation | Request timeout for a slow operation. An explicit `--timeout` always wins. |
| `"x-open-enum": true` | schema with an `enum` | The values are known examples, not the full list: they complete in the shell and are corrected for letter case, and any other value is sent to the server. |

**Every exchange field is an open list.** An exchange the CLI has never heard of must work on the day the server supports it, so never close an exchange list and never branch on exchange names. Lists that OpenAlgo itself defines, such as action, product and price type, stay closed.

## Design Philosophy

- **Agent-first**: the primary consumer is an AI agent. Two commands are for a person: `openalgo tui` and `openalgo scalp`. All parameters are explicit `--flag value` - no positional arguments. Exceptions: `openalgo api [METHOD] <path>` (raw escape hatch) and the `profile` helpers.
- **Flag names are the OAS property names in kebab-case** (`trigger_price` -> `--trigger-price`). Names that collide with global flags must be aliased in the registry.
- **No backward compatibility**: pre-1.0. No aliases, shims, or deprecation wrappers. Just make the change.

## After every change

```
make check     # lint + test + build
```

Fix any failures you introduce before moving on.

When a refactor changes command names, flags, or output shape, review `test/integration/` and update any affected tests so they stay in sync.

## Output contract

Commands fall into four categories with different output rules:

**API commands** (order, position, account, data, option, strategy, portfolio, etc.) - call OpenAlgo endpoints and return the OpenAlgo JSON response on stdout. These are the agent pipeline. They support `--csv`, `--jq`, `--quiet`, `--schema`, and `--timeout`; mutating ones also support `--dry-run`. A reply that is not JSON (CSV, text, or the HTML of `portfolio tearsheet`) is written as it is. Errors go to stderr as JSON: `{"error","status","hint","method","path"}`.

**Operational commands** (`version`, `doctor`, `profile *`, `skill *`, `chart open`, `update`, `completion`, `--help`, `--help-all`, `--schema`) - manage the CLI itself, or open something for a person. These emit human-readable text on stdout. The machine-readable signal is the **exit code** (0 = success, non-zero = failure), not the output format. Do not convert these to JSON - an agent that needs to verify connectivity runs `openalgo ping --quiet`, not `openalgo doctor`.

The one exception is `update --check`, which emits JSON because agents need to programmatically decide whether to upgrade.

A command that needs no API key sets `Annotations["no-auth"] = "true"`, which also covers its subcommands. `skill` and `chart open` do.

**Streaming commands** (`stream *`) emit NDJSON: one JSON object per line on stdout.

**Full-screen programs** (`tui`, `scalp`) are for a person. They need a real terminal: without one they exit 1 at once and say what to use instead, so that an agent or a script never hangs in them. They print no data and take no `--schema`, `--csv` or `--jq`. The skill tells agents never to start them. Their designs are in [terminal-design.md](docs/specs/2026-12-24-terminal-design.md) and [scalper-design.md](docs/specs/2026-12-24-scalper-design.md).

**Rule of thumb:** if a command hits the OpenAlgo API and returns API data, it emits JSON. If it manages the CLI's own state or helps a human troubleshoot, it emits text.

Exit codes: 0 ok, 1 API or general error (also when all orders of a list failed), 2 refused (HTTP 401 or 403) or no API key, 3 some orders of a list failed. The server answers a wrong key and an ended broker session alike, so never tell a user that exit code 2 means a wrong key; `doctor` finds out which it is. OpenAlgo sometimes returns HTTP 200 with `{"status":"error"}` - that is an error, not a success.

## Vocabulary and style

- Say **sandbox mode** or **analyzer mode**. Never "paper trading" or "virtual trading".
- No emojis or icon glyphs anywhere - output, docs, comments, commit messages. Use plain words like `ok` and `FAIL`.
- No third-party brand names (brokers, trading platforms, comparable products) anywhere in the repo, including tests, examples and commit messages. Use neutral placeholders such as `broker1`. The few exceptions are listed in [CLAUDE.md](CLAUDE.md).
- Symbols use the OpenAlgo format: `RELIANCE`, `BANKNIFTY24APR24FUT`, `NIFTY28MAR2420800CE`.
- Never print, log, or persist the API key outside a profile file. It must be scrubbed from `--debug`, `--verbose`, `--dry-run`, and error output.

## Design Notes

- **`FlagDef.OASName` must stay**: flag names are kebab-case (`trigger-price`), OAS names are snake_case (`trigger_price`). The mapping `_ -> -` is lossy, so keep both fields.
- **Credentials are an atomic bundle**: the API key and host always come from the same source (env or one profile). Never mix a profile key with an env host - that would leak the key to another server.
- **Success is not proof of an order.** In Semi-Auto mode OpenAlgo queues an order and still answers with success. Only an `orderid` (`trigger_id` for GTT) means it was placed. Never write docs, help or code that suggest otherwise, or that it is safe to resend.
- **The agent skill is part of the binary.** `skill.go` in the module root embeds `.agents/skills/openalgo-cli/SKILL.md`, and `openalgo skill install` writes it. An agent may have nothing else to read, so the file must stand on its own. Its `name` must be `openalgo-cli` and its `description` at most 1024 characters (tested).
- **No request that carries the key follows a redirect** (`internal/client/redirect.go`). Every new `http.Client` needs the same.
- **`--strategy` defaults to `openalgo-cli`** on order ops through the registry `defaults`, so CLI orders are identifiable in the order book.

## The trading terminal (`openalgo tui`)

The design is in [docs/specs/2026-12-24-terminal-design.md](docs/specs/2026-12-24-terminal-design.md). It runs no stops, can cancel all open orders and close all positions, and shares one lock with the scalper, so that one window per account trades.

- **Only the review sends.** Every order, change, cancel and strategy start goes through `internal/ticket`: a review, one Enter, at most one request (for a cancel all or a close all at most one for each order and one for each position that the review lists), never a retry. One thing leaves again: the close of a position that has lost its stop, when no connection was made, because nothing has reached OpenAlgo then. No panel calls the server, and only the review has an action with `Sends`; `TestNothingButTheReviewSends` presses every key to prove it.
- **A close all never says more than the books do** (`internal/ticket/closeall.go`, `sweep.go`). A stop is cancelled last, and only when the orders before it have ended. Once it is cancelled the close has to leave: only the other mode, the end of its time or an order that was seen in the last seconds keeps it back. "Kept its stop" needs an order book from the last seconds, unless nothing was done to the stop or OpenAlgo refused to cancel it, and "closed" a position book from after the close. The desk of the tests loses the mode as the real one does; keep it so.
- **The scalper is another program, and never runs at the same time.** `K` ends the terminal, and `internal/cmd` then opens the scalper in the same process and the terminal after it (`tui.go`, `tui_scalp.go`). `internal/handover` ignores the keys that were meant for the one before. What one of them still looks for or has to warn about must be handed to the other.
- **`internal/desk` is the only reader.** A panel says what it needs in `Needs` and draws from a snapshot. It never waits and never asks the server itself, so that everything stays inside one request budget.
- **State reaches the screen through `redacted()`** in `internal/terminal/frame.go`. A new field in a snapshot must be marked as private or not, or a test fails.
- **Keys come from the actions of the panels.** The help, the command menu and the key line are made from them; do not write a key anywhere else.
- **Prices, quantities and money are decimals, never `float64`.** Only indicators, the drawing of charts and Greeks may use `float64`, because they never feed an order.
- To try it without a broker: `go run ./internal/fakeoa/cmd -listen 127.0.0.1:5999` prints the variables to set. After a change to a drawing: `go test ./internal/terminal -update-panels`, then read the difference.

## The keyboard scalper (`openalgo scalp`)

The design is in [docs/specs/2026-12-24-scalper-design.md](docs/specs/2026-12-24-scalper-design.md). It places real orders and runs stops by itself, so a mistake here costs someone money. Entries are market orders, or limit orders with a cap when the trader chose that with `n`: [docs/specs/2026-12-27-limit-entry-design.md](docs/specs/2026-12-27-limit-entry-design.md). The trader can set a loss limit of the day with `l`: [docs/specs/2026-12-27-loss-limit-design.md](docs/specs/2026-12-27-loss-limit-design.md).

| Package | What it holds |
|---|---|
| `internal/market` | Instruments, exchanges, prices and quantities. No I/O. **The only package that may compare exchange names.** |
| `internal/wire` | Reads the numbers and texts that servers and brokers write in different ways |
| `internal/trade` | Typed calls to the OpenAlgo API. Says of every order whether it was placed, refused, not sent, queued or unknown |
| `internal/stream` | The live connection, shared with the `stream` commands |
| `internal/store` | Saved stops, orders and settings, and the lock that allows one window per account |
| `internal/engine` | All trading decisions: positions, orders, stops, alarms. No terminal code |
| `internal/chart` | Builds candles and draws them as text |
| `internal/tui` | Screens and keys. No trading rules |
| `internal/handover` | Keeps a key that is held while the trading terminal and the scalper change from working in the next one |
| `internal/look` | Styles of the color themes in `internal/prefs`, for both full-screen programs |
| `internal/vt` | Writes control sequences after a screen has closed, also to a Windows console |
| `internal/fakeoa` | An OpenAlgo server in memory for tests, with faults to switch on. `internal/fakeoa/cmd` runs it alone, to try the terminal by hand |
| `internal/engine/e2e` | The real engine, server link and stream against `fakeoa` |

Rules:

- **The property that must always hold:** the account never ends up with a position the trader did not ask for, and an open protected position always has a working stop or an alarm on the screen. The random tests check it against the true ledger of the fake server.
- **Never send an order again when its outcome is unknown.** Only a full close may be repeated, because the server works out its size, and by itself only while no row of the order book can be the first one. It is always the smart order with quantity 0 and position size 0.
- **Of what the keys and the stops send, only an entry can be a limit order**, and MARKET is the default. Closing, halving, stops, targets, F6 and an arrow against the position go to the market. The only thing that may delay a close for a limit entry is its cancel: until that has any answer, 500 ms at most.
- **The screen says MARKET or LIMIT in its second line in every state in which an entry key works**, and a limit is worked out from a fresh bid or ask or the press is refused. Nothing falls back to MARKET without a word.
- **The loss limit stops entries and nothing else.** Whatever opens a position asks `limitWhy` first; what closes one never does. It closes nothing by itself. Every change of a position goes through the count in `tally.go`, and the net of each row is always `contract.here`.
- **Prices and quantities are decimals**, never `float64`.
- **All decisions are in `core`, which one goroutine runs** and which does no I/O. Time comes in from outside, so tests use a simulated clock and never sleep.
- **A failure found by the random test becomes a named test** before it is fixed. Run more sessions with `ENGINE_SESSIONS=20000 go test ./internal/engine -run Random`, and repeat one with `ENGINE_SEED=<seed> ENGINE_SESSIONS=1`.
- **Look at the screens after changing them:** `go test ./internal/tui -run Golden -update` rewrites them in `internal/tui/testdata`. Read the difference.
- **No test contacts a real server.**

## User docs

`README.md` is short and for a trader first. `docs/openalgo-cli.md` is the full reference, with every key of both programs; a test reads its themes section. `SKILL.md` is for coding agents. When a key, a flag or a rule changes, change all three and the changelog. Pictures in `docs/images` are made from the finished program.

## Releasing

1. Put the date in the heading of the version in `CHANGELOG.md`, and merge it to `main`.
2. `make release VERSION=v0.1.0` tags that commit. It refuses a version that is not above the last tag, a dirty tree, and a HEAD that is not `origin/main`.
3. The release workflow runs the whole CI on the tag and then makes a **draft**. A person puts in the notes, checks the archives and publishes it. Running the workflow again for the same tag makes a second draft: delete the older one.
4. Publishing starts the install smoke test, which installs and updates on every system.

A tag such as `v0.1.0-rc.1` is published as a pre-release and never becomes the latest version. The install scripts are read from `main` by every install and by `openalgo update`, so a change to them reaches users at once, without a release.

## Integration tests (`test/integration/`)

Gated by `//go:build integration` and require `OPENALGO_TEST_API_KEY` (plus optional `OPENALGO_TEST_HOST`, default `http://127.0.0.1:5000`, and `OPENALGO_TEST_WS_URL`). Without the key the suite prints a notice and exits 0. They run against a real OpenAlgo server that **must be in analyzer (sandbox) mode**. CI skips the job when the secret is absent, because OpenAlgo is self-hosted.

Rules:
- **Always run `make test-integration` after editing** when a server is available - `make check` only runs unit tests.
- **Sandbox mode only** - check `analyzer status` at the start and skip if the server is live. Never place orders against a live server.
- **Never toggle analyzer mode off** - never call `analyzer toggle --mode=false`, in tests or anywhere else.
- **Never use `MIS` in tests** - in analyzer (sandbox) mode `MIS` orders are refused after the square-off time (15:15 IST by default for NSE and BSE) until the next session. Use `CNC` for equity and `NRML` for futures and options.
- **Write tests must clean up** - use `t.Cleanup()` to cancel orders placed by the test. Never leave open orders behind. Prefer far-from-market `LIMIT` orders so nothing fills.
- **Never call `position close-all` or `order cancel-all` in tests** - they act on the whole account regardless of `--strategy`. Cancel test orders one by one by `--orderid`. Never call `strategy close-all` on a strategy the test did not create.
- **Read-only tests must call `t.Parallel()`**.
- **Flat tests for independent calls, sub-tests for sequential chains** - use `t.Run` only when steps depend on prior state (place -> status -> modify -> cancel).
- **Never hardcode the API key** in tests, fixtures, or docs.
- **Some endpoints depend on the broker or server setup** (Telegram, WhatsApp, Slack, Discord, strategies, Greeks, price history for backtests). Tests for these must accept either a valid response or a structured JSON error.
- **One file per feature area** - `order_test.go`, `data_test.go`, `option_test.go`, etc. Cross-cutting flows go in `e2e_test.go`.

## Keep docs in sync

When a change affects CLI behavior, update any stale docs:

- `README.md` - user-facing documentation
- `docs/openalgo-cli.md` - the same as a documentation page
- `.agents/skills/openalgo-cli/SKILL.md` - agent-facing skill, built into the binary
- `.agents/skills/openalgo-cli-regenerate/SKILL.md` - spec and generator workflow

Code is the source of truth. If a doc contradicts the code, update the doc.
