# OpenAlgo CLI

Read and follow the contributor and agent guidance in AGENTS.md:

@AGENTS.md

## No third-party brand names

Never mention a broker, a trading platform, a competing or comparable product, or any other third-party brand anywhere in this repository. This covers code, comments, identifiers, command help, examples, test fixtures, docs, images, the changelog, specs and plans, branch names and commit messages.

- **Do not name the source of an idea.** Describe the feature itself. Never write "like X", "inspired by X" or "better than X".
- **Use neutral placeholders** in examples and tests: `broker1`, `broker2`, `mybroker`, `https://openalgo.example.com`.
- **Say what a thing is**, not who makes it: "your broker", "a crypto exchange", "a charting platform", "an AI agent".
- **Do not hard-code broker names or per-broker behaviour.** Show the broker name the server returns at runtime, and drive differences from what the server reports.

Names are allowed only where the software or a license needs them:

- `NOTICE` and license attributions, which the license requires to stay.
- Messaging services that are part of the OpenAlgo API, as command names and their help: `telegram`, `whatsapp`, `slack`, `discord`.
- Exchange codes (`NSE`, `NFO`, `MCX`), and the operating systems, shells, package managers and libraries needed to install, build or run the CLI.
- Coding agents that `openalgo skill install` supports, where a user has to pick one: `claude`, `codex`, and the folders those agents read.
- File names that tools require, such as this one.

Before finishing a change, search the diff for brand names and remove any that are not on this list.

## Design for global markets

OpenAlgo serves Indian exchanges and crypto today and will expand to exchanges worldwide. New code must not assume one country's market.

- **Exchanges are data, not a fixed list.** Adding one must not need changes across the code. Do not branch on exchange names outside a single market-metadata package.
- **Session hours, time zone and holidays belong to the exchange.** Handle markets that never close, sessions that cross midnight, and daylight saving. Never assume IST or a 15:15 square-off.
- **Currency belongs to the instrument.** Never add amounts in different currencies into one total without converting them, and never hard-code a currency symbol.
- **Quantities can be fractional.** Take lot size, tick size and price precision from the instrument, and use decimal arithmetic for order prices and quantities.
- **Number grouping, products, order types and expiry styles vary by market.** Keep them in market metadata, not in the screens.
- **When the server does not report something, say it is unknown.** Do not fall back to an Indian default for another market.
