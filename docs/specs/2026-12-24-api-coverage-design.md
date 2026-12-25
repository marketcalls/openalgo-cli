# Release 1: full API coverage and agent skill

Status: built for v0.1.0. Written on 2026-12-24.

## Intent

The OpenAlgo server exposes 77 API operations and the CLI covers 65. This release adds the 11 that a caller can use, fixes places where the CLI misleads a trader about an operation it already has, and makes an installed CLI usable by coding agents without any extra setup.

**Goals**

- Every caller-facing API operation has a command.
- A trader is never told the wrong reason for a failure, or that an order was placed when it was queued.
- After installing the CLI, coding agents on the machine know how to use it.
- An exchange the CLI has never heard of works on the day the server supports it.

**Non-goals:** any terminal UI, streaming changes, request cancellation (release 2).

**Anti-goals:** breaking an existing command, flag, exit code or output shape; telling an agent it is safe to retry an order when it is not.

## Approaches

1. **Generate from the spec, hand-write only what the spec cannot express (picked).** Matches how the other 65 operations work.
2. Hand-write the 11 commands. Faster once, then drifts from the spec.
3. Point users at `openalgo api POST /charges`. No flags, no schema, no help.

## 1. New commands

| Operation | Command | CSV rows | Side effects |
|---|---|---|---|
| POST /charges | `account charges` | derived (`data`) | no |
| GET /portfolio/benchmarks | `portfolio benchmarks` | check the response | no |
| POST /portfolio/backtest | `portfolio backtest` | `items` | no |
| POST /portfolio/tearsheet | `portfolio tearsheet` | none, HTML | no |
| POST /portfolio/holdings | `portfolio holdings` | `summary.holdings` | no |
| GET /sip/frequencies | `sip frequencies` | derived (`data`) | no |
| POST /sip/backtest | `sip backtest` | `yearly` | no |
| GET /sectorrotation/options | `sector options` | `data.sectors` | no |
| POST /sectorrotation | `sector rotation` | `data.instruments` | no |
| POST /slack/notify | `slack notify` | none | yes |
| POST /discord/notify | `discord notify` | none | yes |

`POST /telegram/webhook` is called by Telegram with a secret token. It is left out on purpose; record that where the generator records skipped operations.

The request schemas in the server's `restx_api/` are the source of truth, not its docs. Points that are easy to get wrong:

- **charges**: symbol, exchange, action, product, quantity, price are all required; quantity and price are above 0. A MARKET order still needs an expected price. The result is an estimate from the brokerage plan saved on the server, not the broker's own figure. Say so in the help.
- **portfolio backtest / tearsheet** share one schema. `brokerage_pct` is a fraction (0 to 0.05).
- **sip backtest**: `brokerage_percent` is a percent (0 to 5). State the unit in both descriptions. `include_grids` defaults to true, so show `--include-grids=false` in an example.
- **charges** object on both backtests: unknown keys are ignored silently by the server, so list the valid keys in the description.
- **portfolio holdings** always reads the live broker account, even when analyzer mode is on. Say so in the help. A failed analysis still returns success with `analysis` null and `analysis_error` set.
- **portfolio tearsheet** returns HTML. Example: `openalgo portfolio tearsheet ... > report.html`.
- **sector rotation** replaces every validation error with one generic sentence, so describe allowed values in the flags.
- **slack / discord**: message limits 4000 and 2000 characters. Without `--wait-for-delivery=true`, success only means queued.

Slow operations: portfolio backtest, tearsheet and holdings, SIP backtest and sector rotation can run longer than the CLI's 30 second timeout. Add a spec extension `x-timeout-seconds` (180 for these) and an `Op.TimeoutSeconds` field. It applies only when the user did not pass `--timeout`. An explicit `--timeout 30` must be honoured.

## 2. Exchanges are data

Every exchange flag becomes an **open list**: known codes are still offered for shell completion and still corrected for letter case, but an unknown code is sent to the server, which decides. Add `FlagDef.Open` (spec extension `x-open-enum: true` on the shared exchange schema and on every other exchange field). Closed lists such as action, product and price type stay closed.

## 3. Telling the truth about failures

- **403/401.** The server answers a wrong API key and an ended broker session with the same status and often the same message. The hint must name both causes: check the broker login in OpenAlgo first (sessions end daily), then the key. Exit code stays 2.
- **`openalgo doctor`** tells the two apart: when `/ping` is refused, call a read-only operation that needs a valid key but no broker session. Accepted means "API key is valid, broker is not logged in". Refused means the key is wrong. Anything else means unknown, and says so.
- **Notifications.** For operations marked `x-notification: true` (Slack, Discord, Telegram and WhatsApp sends), a 5xx that carries an OpenAlgo error body is a definite failure. Report it as it is. A timeout is still "outcome unknown", with a hint about checking the channel, not the order book. Order operations keep today's strict behaviour unchanged.
- **Semi-Auto mode.** A successful reply with `mode: "semi_auto"` or a `pending_order_id` is an order that was queued, not placed. Print one line on stderr saying so (suppressed by `--quiet`, like all notes). stdout and the exit code do not change. The agent skill tells agents that an order was placed only if the reply has an `orderid`.
- **Limit price.** `--pricetype LIMIT` or `SL` without a `--price` above 0 is refused before sending, on every order command, including each item of a basket or multi-leg order (name the item in the error).

## 4. `openalgo chart open`

Hand-written, in the existing `chart` group. `openalgo chart open --symbol SBIN --exchange NSE` opens `<server>/trading?symbol=SBIN&exchange=NSE` in the default browser and prints the URL as one line of text. `--no-browser` only prints the URL. The server root is the configured host without `/api/v1`. It needs no API key and never puts the key in the URL. If no browser can be started, it still prints the URL, notes the reason on stderr and exits 0. It is an operational command: text output, no `--dry-run`.

## 5. Agent skill, installed with the CLI

The skill at `.agents/skills/openalgo-cli/SKILL.md` is embedded in the binary, so it always matches the installed version.

| Agent | User folder | Project folder |
|---|---|---|
| `claude` | `~/.claude/skills/openalgo-cli/` (or under `CLAUDE_CONFIG_DIR`) | `.claude/skills/openalgo-cli/` |
| `codex`, and any agent that reads the shared folder | `~/.agents/skills/openalgo-cli/` | `.agents/skills/openalgo-cli/` |

- `openalgo skill install` writes the skill for each agent it detects (its settings folder exists or its command is on `PATH`). `--agent claude|codex|all` chooses; `--project` writes to the current folder instead. With nothing detected it writes nothing, says so and names `--agent all`.
- `openalgo skill status` lists each location as `current`, `outdated`, `modified` or `missing`.
- `openalgo skill uninstall` removes only files it wrote.
- `openalgo skill show` prints the skill, so any other agent can be given it.
- These are operational commands (see the output contract in `AGENTS.md`): plain text and an exit code, one line per location. No API key is needed.
- **Never overwrite a person's edits.** Record a SHA-256 of what was written in a small file beside it. If the skill on disk does not match the record, or there is no record, leave it and report `modified`, unless `--force`. A skill whose text is the one in the binary has no edits to protect: `install` then writes only the record and reports `current`. Never write through a symlink.
- Both install scripts run `skill install` after installing. `OPENALGO_NO_SKILL=1` skips it. A failure there must not fail the install, and an older release without the command must stay quiet.
- `openalgo doctor` reports the skill state. Not having it is not a failure.
- Skill front matter follows the open specification: `name` equals the folder name, `description` at most 1024 characters.

## 6. Names

No third-party brand names (see `CLAUDE.md`). Remove the existing mentions listed by a case-insensitive search. Use `broker1`. The NOTICE attribution stays.

## Who owns which files

Agents share one working tree. Edit only files you own. If the package does not compile because of a file you do not own, wait briefly and retry.

| Owner | Files |
|---|---|
| **api** | `api/specs/`, `cmd/generate/`, `internal/api/`, `internal/cmdutil/`, `internal/cmd/{commands.gen,root,factory,schema,help_all}.go` and their tests, `internal/cmd/{generate,smoke,spec}_test.go`, `internal/cmd/testdata/ops.golden`, `test/integration/` |
| **client** | `internal/client/`, `internal/config/`, `internal/stream/` (brand names only) |
| **skill** | `skill.go` at the module root, `internal/cmd/{skill,chart_open,doctor,profile,update,update_check}*.go`, `install.sh`, `install.ps1`, `.goreleaser.yaml`, `.github/workflows/install-smoke.yml` |
| **docs** (after the others) | `README.md`, `docs/openalgo-cli.md`, `AGENTS.md`, `.agents/skills/`, `internal/cmd/testdata/command_tree.golden` |

**Agreed between owners**

- `client` adds `func (c *Client) DoNotify(method, path string, params url.Values, body any) (json.RawMessage, error)`. `api` makes the generator call it for `x-notification` operations.
- `client` adds `func QueuedForApproval(raw json.RawMessage) (pendingID string, queued bool)`. `api` calls it after a mutating operation.
- `api` makes `needsAuth` return false for a command, or any parent, with `Annotations["no-auth"] == "true"`. `skill` sets that annotation and attaches its own commands from `init`, as `stream.go` does.

## Testing

Test-first, table-driven, against `httptest` servers as the existing tests do. No test may reach a real server, open a browser, or write to the real home folder. Required cases: each new command's request body; unknown exchange passes through; explicit `--timeout 30`; notification 502 with and without an error body; order 502 unchanged; queued order note with and without `--quiet`; limit price rules including basket items; every skill state, including modified, symlink and uninstall.

Finish with `make check`, both golden files refreshed, and a brand-name search that finds only the NOTICE file.
