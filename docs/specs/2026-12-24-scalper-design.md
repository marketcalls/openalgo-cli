# Release 2: keyboard scalper with live charts

Status: built for v0.1.0. Written on 2026-12-24.

## Intent

Options scalpers want to enter and leave trades from the keyboard faster than a browser allows, and traders want the same for any symbol. `openalgo scalp` is a full-screen terminal for that: live prices, one-key orders, stops that run by themselves, and a live chart.

**Goals**

- A key press reaches the server with no confirmation step once scalping is on, and the screen shows what happened to it.
- No accidental orders. The trader always knows whether keys are live, and on which account and mode.
- A stop never disappears silently, never fires on a bad price, and never reverses a position.
- Options, futures, stocks and crypto, and exchanges that do not exist in OpenAlgo yet.

**Non-goals:** watchlists, option chain with Greeks, indicators, order tickets for limit orders and GTT, which `openalgo tui` has (an entry can be a [limit order with a cap](2026-12-27-limit-entry-design.md)); more than one account.

**Anti-goals:** a fast screen that lies about a fill; protection that looks active when it is not; more than one order from one key press.

## Approaches

1. **Scalper first, sharing its core with the later terminal.** `openalgo tui` uses the same feed, market data and chart packages. The engine is only here.
2. Whole terminal at once. Longer before anyone can trade with it.
3. Drive the web scalper's own endpoints. They need a browser login and do not support crypto.

Decided: same keys as the web scalper; two-step activation; Esc turns scalping off; the terminal itself runs the stops; no server changes. More decisions are listed at the end.

## The screen

```
 broker1 | LIVE | NIFTY NFO 24,512.40 | 29DEC26 | NRML | feed ok | day +1,840
 KEYBOARD SCALPING ON              MARKET  lots 2 (130)       Esc = off
+-- CALL 24500 -------+-- STRIKES ---------------+-- PUT 24500 --------+
| 112.35              |  172.10   24400    58.20 | 98.60               |
| bid 112.30          |  140.25   24450    76.40 | bid 98.55           |
| ask 112.40          | >112.35   24500    98.60<| ask 98.65           |
| Up    BUY           |   88.10   24550   124.30 | Right BUY           |
| Down  SELL          |   67.40   24600   153.70 | Left  SELL          |
+---------------------+--------------------------+---------------------+
| 24500 CE  +130 @ 108.20   P&L +539.50   SL 102.35 trail 10  TGT 128.20 |
| last order: BUY 130 FILLED 112.35                                      |
+------------------------------------------------------------------------+
 [ ] strike   + - lots   x close   h half   r reverse   F6 close all   F7 cancel
```

For any other symbol the call and put panels are replaced by one instrument panel with depth, and the chart. The chart sits beside or below the panels when there is room, and `c` shows it full width when there is not. Minimum size 80 by 24; below that, show a message, keep stops running.

Two exchanges can list the same symbol. So the first line and the question before scalping turns on name the exchange, a position, an order or a chart on another exchange than the one on screen says which, and a message, an alarm or a question does when the program knows the symbol on two. When the trader chooses something that cannot be opened, what was open before is still there, but no entry can be made in it until something is opened again. A date without options that the server lists among the expiries is skipped.

LIVE and SANDBOX must be impossible to confuse: different words, different colours, and readable without colour. Nothing on screen relies on colour alone. Respect `NO_COLOR`.

When the chart has the screen, what can be traded is in two lines above it: the call and the put, or one instrument with its keys below it. The name of a single instrument is always whole. The numbers are too, and of an option the name gives way.

### Keys

| Key | Scalping on | Scalping off |
|---|---|---|
| Up / Down | Options: buy / sell call. Single symbol: buy / sell | move strike |
| Right / Left | Options: buy / sell put. Single symbol: buy / sell | choose call or put |
| `a` then Enter | | turn on, after showing mode, broker, product, symbol and quantity |
| Esc | **turn off**, always first, even with a popup open | close popup |
| `x` `h` | close / halve the selected position | same |
| `r` | reverse the selected position: close, then enter the other way | refused |
| F6 | close every position opened here | same |
| F7 | cancel every working order placed here | same |
| `[` `]`, `+` `-` | strike, lots | same |
| Tab | select next position | same |
| `s` | stop, target and trail settings | same |
| `l` | the [loss limit of the day](2026-12-27-loss-limit-design.md): set, lower, remove | the same, and raise it |
| `n` | refused: press Esc first | entries as market orders, or as [limit orders with a cap](2026-12-27-limit-entry-design.md) |
| `/`, `1`-`9` | symbol search, recent symbols | same |
| `e` `p` `t` | next expiry, product, chart interval | same |
| `c` `o` | chart on or off, open in the web chart | same |
| `M` or F8 | refused: press Esc first | switch the server between live and sandbox, see [the design of the switch](2026-12-24-mode-switch-design.md) |
| `T` | refused: press Esc first | choose a color theme, shown on the whole screen while its window is open |
| `?` `q` | help, quit; back to the trading terminal when its `K` opened the scalper | same |

Scalping turns itself off when: the live/sandbox mode changes, the price feed or the server is lost, the terminal loses focus (when it reports that), an order comes back queued for approval or lands in the wrong mode, a key goes on like one that is held, the [loss limit of the day](2026-12-27-loss-limit-design.md) is reached, or the trader chooses another symbol. Each time, say why on screen. Turning off never stops protection or exits.

### Color themes

The themes, the choice and the trader's own themes are those of `openalgo tui`, see "Color themes" in [its design](2026-12-24-terminal-design.md). `internal/prefs` has the colors and the file, `internal/look` makes the styles for both programs, and neither program knows the other.

- **The standard theme looks as the scalper always has.** Captions, keys, gain, loss, warnings, the selected row and thin frames have slightly other colors than in `openalgo tui`, and with 256 colors the library picks the nearest ones, as it always has here. With 16 colors it goes by name like every other theme: the nearest ones gave white on cyan for the chosen strike, dark blue captions, and warnings in the red of a loss. All other themes are the same in both programs. An own theme without a base starts from the standard colors of `openalgo tui`.
- **What carries safety is not in a palette.** The LIVE, SANDBOX and ALARM blocks come from `prefs`, and the thick frame that means "keys are orders" has the same two colors in every theme, one for light grounds and one for dark. So has the frame of an alarm: it is always red, because the loss of a theme can be orange, and an orange frame would look like that of LIVE. The frame of LIVE and SANDBOX is thick, colored and at least as strong as the thin frame, which is nearly gray. The tests check that for every theme on every ground, and read each cell of the main screens for its contrast.
- **`T` opens the list only when nothing else can need the keyboard:** scalping is off and there is no alarm, no question and no other window. An alarm of any kind, a question, a window that is too small or scalping that turns on closes it. What it showed ends with it, because the theme on screen is worked out for each frame and stored nowhere.
- **Keys that were meant for the list do nothing on what came up instead.** When it has closed by itself, the arrows and Enter are refused for 1.5 seconds with the reason on screen, and so is Esc on an alarm or a question. Without that a Down in the list would move the strike, or sell when scalping has just turned on, Down and Enter would answer a question, and Esc would put away an alarm that nobody has read. Esc always turns scalping off, and `x`, `h`, F6 and F7 work at once.
- **No key gets past the list to the engine**, except Ctrl+C, which asks it to quit. Here `x`, `h`, F6 and F7 are refused too, with the reason on screen, and the line that says what `x` closes is not shown. This is the only window where they are: someone who looks at colors does not look at positions. Esc and then the key works. When both arrive as one, Esc counts and the message says that the other key did not.
- **The LIVE or SANDBOX block and the second line are never covered** by the list.
- **The scalper only reads the settings file when it starts, and later writes the theme into it, nothing else.** It does so under the lock that both programs use, on top of what is in the file at that moment, and it changes no other byte: people edit this file by hand, and it can hold fields that this program does not know. It never repairs or moves the file. When something in it cannot be read, the scalper starts in the standard theme if need be, says so in a message, and does not write: watchlists are worth more than a color. An open `openalgo tui` keeps its own theme until it starts again.
- **The background of the terminal** is changed and given back as in `openalgo tui`: only after the terminal has answered the question for it, and with 256 colors or more. It comes back at the end, after a signal or Ctrl+C, after a crash of the screen, and when a screen that hangs is ended by force.

### Keyboard safety

Entry keys are the arrows and `r`. Exit keys are `x`, `h` and F6.

- One key press sends at most one order. If the terminal reports repeats and releases, ignore repeats.
- If it does not, ask once per terminal, with scalping off, to hold Up for two seconds. Measure the delay before the first repeat and the gap between repeats, and save them. A measurement counts for this computer, or for the one remote connection it was made over, because the next one can come from another keyboard. A press fires at once when that key has been silent for 1.5 times the delay (at least 1 second). Otherwise it waits 1.5 times the gap (at least 300 ms); if another arrives in that time, drop both and ignore the key until it has been silent for the first period. Without the measurement, allow one order per key every 2 seconds. Say "too fast or held: N presses ignored". This covers the arrows, `r` and `h`. `x` and F6 always act on the first press.
- When an order key keeps coming at even gaps that the measurement does not explain, it is held and the measurement is wrong. Three even gaps (within 10 ms, or 20 ms on Windows, whose clock moves in steps) drop the press with the reason. Five mean that the key is held, and so do eight that differ by up to 20 ms more, because a busy computer delays repeats a little: turn scalping off, forget the measurement and ask for a new one. Up to four orders can have gone out by then when the repeats are even. In a simulation it was at most 11 with repeats that come late by 5 ms (one standard deviation), and 30 with 8 ms. A hand that taps quickly seldom keeps such a beat: simulated taps whose gaps vary by 5% lost one press in about 5 of 100 series of four, or 20 of 100 on the coarse clock of Windows. A series of four cannot turn scalping off. A series of eight did in 1 of 200, or in 8 of 100 on that clock.
- A press that is not sent is always reported on screen with the reason. Never drop one silently. The reason stands in whatever is on top: a window, the alarm page, or the page of a window that is too small. A capital `X`, `H`, `R` or `Q` is named as Caps Lock everywhere except where text is typed.
- During a paste, and for 100 ms after an unrecognised key sequence, ignore every letter and digit key as well as the entry keys. Ignore entry keys in a burst of printable keys arriving together, and when the program itself was blocked for more than 250 ms ("input was delayed, press again"). Exit keys still work in the last case.
- When the end of a paste gets lost, Esc, Ctrl+C or F6 ends it once no text has come for one second. Nothing of that paste is used, and the scalper says so.
- The mouse wheel must never trade. Many terminals turn it into Up and Down on a full-screen page: turn on mouse reporting, turn off the terminal's "wheel sends arrows" mode, and ignore wheel events.
- Enter does not confirm anything in the first 300 ms after a popup opens, nor within the silence time (1 second, or 2 without a measurement) of an Enter that was for another window. So holding Enter on an alarm confirms nothing behind it.
- Match lower-case letters exactly. Never bind an order to a key release, a modifier or an upper-case letter. Never suspend the process on Ctrl+Z. Ctrl+C behaves like `q`, except that no trading terminal comes back after it.
- Until the first mode, broker and position checks have finished, scalping cannot be turned on.
- When the selected position ends by itself, as by its stop, another one is selected. For one second `x`, `h` and `r` then do nothing and say so: they were meant for the one that ended. After `x` has closed a position, the next `x` is for the next one.
- Choosing another symbol turns scalping off, also one of the same kind. The same lots and stop distance are another amount of money there, and the confirming window shows them. Strikes, expiries and call or put can be changed while scalping is on. A new lot size from the server for a contract on screen turns it off as well.
- While scalping is on, the strike on screen never moves by itself. Show how far it is from the money instead. The contract just traded becomes the selected position.

## Architecture

```
internal/market   instruments, exchanges, decimal prices and quantities (no I/O)
internal/trade    typed calls to the OpenAlgo API; classifies every outcome
internal/stream   one live connection that can change subscriptions (extends today's package)
internal/engine   positions, orders, stops, activation; no terminal code
internal/chart    candle building from history and ticks; drawing to text
internal/tui      Bubble Tea screens; no trading rules
internal/cmd      the scalp command
internal/fakeoa   test-only in-memory OpenAlgo server (REST and WebSocket)
```

The engine owns all trading decisions and runs in its own goroutines. It never waits for the screen: the terminal library can block on a stalled terminal, and its shutdown can hang. The screen reads the latest engine snapshot and sends commands without blocking. Every goroutine we start recovers from a panic, logs it, and fails safe. Signal handling, including a closed window (SIGHUP), belongs to the engine, not to the screen.

Libraries: `charm.land/bubbletea/v2` and `charm.land/lipgloss/v2` (Go 1.26), `github.com/shopspring/decimal`. Candles are drawn by our own code.

### Market data rules

- Exchange facts live only in `internal/market`: kind (equity, derivative, index, crypto), time zone, default product, whether it can be traded, which price drives stops. An unknown exchange is usable with everything marked unknown.
- Prices and quantities are decimals. Lot size, tick size, freeze quantity and contract multiplier come from the server per contract. Freeze quantity 0 means unknown. A missing lot size means the contract cannot be traded here. They are read again every 10 minutes for what is on screen or held, because the server loads a new list on every trading day and does not say when. They never change while an order is on its way, and an answer with a part missing changes nothing.
- Session hours come from the server's market timings call: today, yesterday, and up to 10 days further back until every exchange in use had a session. The server lists neither an exchange that is closed all day nor one it has no hours for, and the last trading day tells them apart. A day without any hours at all is asked for again a few times, 30 seconds apart, because the server answers the same when it fails to read its calendar. When the hours of today cannot be read, those of other days are not used, and the hours count as unknown.
- Money is shown in the instrument's currency, or without a symbol when the server does not say. Never add P&L across currencies. When the multiplier is not known, show price points, not money.

### Prices

- One connection carries prices and order updates. Subscribe the traded contracts for depth and for quotes, the ladder for last price: the quotes of many brokers have no bid and ask, and the order book of some has no last price.
- A tick without a last price, or with one at or below zero, is ignored. Never default it to zero.
- Accept timestamps in seconds or milliseconds. Use the local receive time for freshness.
- The price is stale when no usable price for that contract has arrived for 5 seconds while its market is open or its hours are unknown. When stale, read quotes over REST every second, show it, and run stops from those. If those also give no usable price for 5 seconds and a position is open, raise the full-screen alarm "stops are not working" until prices return.
- Reconnect with backoff and restore every subscription. Treat close code 1012 as "reconnect". After an authentication failure say so, keep the REST quotes, and try again every 30 seconds.

## Orders

`internal/trade` never retries an order, and returns exactly one of:

| Outcome | When |
|---|---|
| accepted | JSON reply with status success, a non-empty `orderid`, and the expected mode |
| queued | `mode: semi_auto` or a `pending_order_id` |
| wrong mode | accepted, but in the other mode |
| nothing to close | a full close answered with success and no `orderid`, or with an error while the position reads flat |
| not sent | failed before reaching the server, or OpenAlgo's own validation, key, rate-limit or mode-unreadable error; in sandbox, any 4xx |
| unknown | everything else, including HTTP 500, 502, 503, 504, a broker's own error code, a timeout, a success without an order id, or a reply that is not JSON |

When it is unclear whether an error came from OpenAlgo or the broker, it is unknown. A successful reply without a mode is live; `analyze` is sandbox. An order request stays open for up to 35 seconds, because the server can hold it that long and still place it.

**Entry.** MARKET, with explicit product and price type, or a LIMIT order when the trader has set a cap with `n`: see [limit entries](2026-12-27-limit-entry-design.md). Before sending: whole lots; the position, counting entries in flight as filled, must stay within `--max-lots` (default 20) and within one freeze quantity when that is known. A second and third press wait their turn; one that has waited more than 750 ms is dropped with a message.

**A press against the position held** sends at most the quantity held, follows the rules for Half, and says so. Only `r` changes direction.

**Orders in flight, per contract** (exchange, symbol, product; for crypto exchange and symbol). An order is in flight until it is complete, rejected or cancelled, or its unknown outcome is explained.

- An entry may follow an earlier entry in the same direction once that one is accepted. A half, a reverse or an order in the other direction waits for an empty list or is refused with a message.
- A close or a fired stop first discards every press still waiting on that contract, and says so. Turning scalping off does the same.
- If the orders in flight only add to an open position, send the close at once, keep the stop, and close again whatever fills later.
- If any order in flight reduces the position, or the position reads flat, cancel the working orders, wait for each to end, read the position, then close.
- A flat reading never removes a stop while an entry on that contract is in flight or unknown.
- Only one close is in flight at a time.

**Fill.** Accepted is not filled. Use order updates when they arrive, match them by order id and mode, and hold frames that arrive before the reply. Poll order status as well, from 300 ms after acceptance with backoff: many brokers never push updates. Unrecognised statuses mean "still working". Terminal states never go back. After cancelled or rejected, re-read the position, because part may have filled. The entry price is the average from the order update, else the weighted average of the order's trades, else the position's average. Zero means not known yet.

**Unknown outcome of an entry.** Turn new entries off for that contract and never resend. If the position grows, protect it at once with the standard stop from the last price. The entry is explained when its order is found, or as "not placed" when three good reads of the order book and position over 10 seconds show no new order and no change after an error reply. After a timeout or a 502, look for 2 minutes. The trader can end the wait sooner with Enter after seeing both. Then allow entries again and show the reason the server gave.

**An entry accepted in the wrong mode is a real order in that mode.** Turn scalping off, raise a full-screen alarm naming the account it reached, follow it to its fill there, and give it the standard stop in that mode. Status, cancel, trade and position replies from another mode are ignored, never read as "not found" or "flat". An exit in flight when the mode changes stays in flight, frozen, until the mode returns.

**Finding our own order.** Live order rows carry no tag of ours. An order is ours when its id was returned to us, or when the order book shows an id we had not seen before sending, with the same contract, side, product and quantity.

- An entry with a limit is told from another one by its limit, when the row names a price. Some brokers put the average price of what has filled there. That is never worse than the limit, so a worse price always means another order. A better one does so only when the row says that nothing has filled, or when it is the limit of another order that is looked for.
- To know which orders are old, read the order book every 30 seconds while scalping is on or a position is open. When the last read is more than 40 seconds old, or from before a sleep, send no entry. A press made while that read is on its way, as after a quiet time, waits for it like one that waits for the order before it. A close goes out, but a row that only looks like it is not taken for it: ask the trader.
- An order found by its looks while its own request is still open can be another program's. An entry goes on counting against the limit until the request is answered. When the answer names another id, follow that order too.
- Some brokers send a blank order book when they could not read it, and others when there is no order yet. It is not a list of orders with one blank order. For an hour after an order was seen, a blank book is a failed read. Later it can be the empty book of a new day, but a close is still not sent again because of it. An entry sent before the order book was ever read cannot be told from an old one like it. The position book settles that; for a coin the wallet does, once it holds more by what was bought.
- Some servers leave a closed position out of the book, so a missing row counts as closed after our own close. Not at once when the book has gone on listing the position for 5 seconds after it: then it takes 10 seconds without the row, since a single book can be empty by mistake.
- An order that only the position book explained gets its id from the order book later. A row that still waits is not that order: it is a newer one, and must be followed as such, or the newer one would be sent twice. In one order book, entries are matched before orders that reduce, so that a sale does not explain a purchase the same book lists.
- A close can turn out to have closed nothing and opened a position, for example after an order was called never placed and was placed. It has no stop, so it raises the alarm for a position without one. Nothing is sent for it.

## Closing a position

The only call that cannot open a new position by accident is the smart order with target size 0 **and quantity 0**: the server reads the position and sends exactly the opposite. With any other target or quantity it can open a trade when already flat. Use it for every full close, with exchange, symbol and product copied from the position row. **No other target size is ever sent.**

- **After an order that reduced or closed a position ends**, work out the expected size: the size before, less the quantity that order shows as filled. Send nothing more on the contract until the position reads that size. If it still reads the old size after a completed order, the book is late, not the position open: keep reading for 5 seconds, then raise the alarm and let the trader decide. If the filled quantity is not reported, wait for two equal reads more than 1.1 seconds apart.
- **Flat is believed** when our own close completed and the next settled read shows no quantity, or when two reads more than 1.1 seconds apart show the contract's row with quantity 0. A missing row or an empty book without a completed close of ours is "not reported": keep the stop, keep reading, and after 10 seconds ask the trader whether to drop it.
- **Nothing to close, but the position reads open** (the server's book was behind): send the close again 1.1 seconds after that reply. After three such replies, alarm.
- **The server may reuse a position book for one second**, across all contracts, and other tools can cause this. After a plain order that reduced a position ends, wait 1.1 seconds before a smart close on that contract, and show it. After a plain entry no wait is needed, since an old book can only close too little. Measure from replies, never from sends.

**When an exit does not work**

- Not sent: try again after 0.5 seconds if the position still reads open.
- Rejected: read the position, try again after 3 seconds.
- Accepted but not filled in 3 seconds: cancel it, confirm the cancel, read the position, send a new close. If the cancel is not confirmed in 5 seconds, alarm and send nothing.
- Unknown: only a full close is ever sent again by the program. A half, a size-limited piece, a spot sale and the entry of a reverse are never resent. At 3 seconds without an answer raise the alarm. When the request has ended, no order of ours has appeared for 5 seconds and the position still reads its old size, send the full close again, at most 3 times, then keep the alarm up. The trader may press `x` again at any time during the alarm.
- Queued for approval: never send another. Scalping off, full-screen alarm: "your exit is waiting for approval in OpenAlgo; this terminal cannot protect you in this mode".
- Wrong mode: freeze, as above.

After 3 failed attempts raise the full-screen alarm, and for "not sent" and "rejected" go on trying every 10 seconds while the position is open. The alarm stays until the position is flat. Treat a rejection as "too large" only when the position is above the freeze quantity, or above `--max-lots` when that is unknown. Then send plain whole-lot pieces of at most that size, one at a time, each only after the previous one has ended and the position reads as expected.

**Other exits**

- **Half:** a plain opposite order for half the lots, rounded down, sized from a fresh read. While an order that was given up could still close the position, that read must be less than a second old. With one lot, say so and do nothing: a stop at the broker then stays there.
- **Reverse** is two orders, never one. First the full close. When that order has completed and the position reads flat, send one ordinary entry in the opposite direction for the quantity that was held, under all entry rules. If the close finds nothing to close, is rejected, is unknown, or takes longer than 3 seconds, stop there and say so. The new position gets the standard stop.
- **Close all (F6)** repeats the single close for each position opened here. The API's own close-all is never used: it closes the whole account and can report success when it failed.
- **Cancel all (F7)** cancels orders placed here one by one, by id. A broker stop is named and asks for Enter.
- **Crypto spot:** the position book is never used, because wallet balances look like positions. The holding is what this program bought and has not sold, from its own fills, saved to disk. SELL, close, half and F6 sell at most that amount, and never more than the wallet shows, rounded down to the quantity step. Reverse is refused. It is flat when our own fills net to less than one step. An unknown sale is never resent; alarm instead.
- Positions opened elsewhere are listed and marked. Closing one asks for Enter. `h` and `r` are refused for it. If a contract also holds quantity from elsewhere, say so when its stop is set: closing closes all of it, and the stop follows the account's net side and size.

## Stops, targets and trailing

- Settings: stop, target and trail, each in points or percent, each optional. They are applied to every entry and can be changed for an open position. Trailing follows `services/risk/position.py` on the server in its continuous mode, not the older function in the scalping monitor. A stop, target or trail that is not set does not exist. Trailing starts once the best price since entry is ahead of entry by 1.0 or by the trail distance, whichever is smaller. The stop only ever moves in the trader's favour. In the window a pasted value goes in whole or not at all, and says why not. A new distance that is larger than the price does not replace a stop that works.
- After an entry is accepted and before its fill price is known, set a provisional stop from the last price, then recompute.
- Adding to a position never moves its stop further away. Tighten it if the new average gives a tighter one.
- Check on **every** tick, before any thinning for display.
- For crypto the last price can really be a mark price. Subscribe traded contracts for depth and use the best bid (long) or ask (short). If depth has not changed for 5 seconds, read a REST quote. Do not switch between bid and last price from tick to tick; when only the last price is available, say so beside the stop.
- A stop belongs to a mode. If the server switches between live and sandbox, freeze it, alarm, and never send its exit to the other side. Resume when the mode returns. Read the mode from every position reply, and confirm a change with the analyzer status call.
- Prices from candles or indicators never trigger anything.
- Hold back a price more than 50% from the last accepted one until any of these: the next price is also more than 50% away on the same side, a REST quote agrees within 10%, or 1 second has passed with no price near the old one. Many servers send one price at two subscription levels, so the next price must be of the same level as the one held back, or it would confirm itself. Smaller bad prices cannot be detected; say so in the docs.

**Saved to disk** in `<config>/scalp/`, one file per account and mode, permissions 0600, written to a temporary file, synced and renamed. Save each order before it is sent, its id when known, the quantity bought here, the stop, and any broker stop id: at once when they change, and at most once a second while trailing. No API key, only a short hash of host and key.

**On start**, first follow every saved order until it has ended or is explained; until then do not close or enter on that contract. Restore each stop whose position still exists with the same side. Drop a stop only when the position is believed flat in that stop's own mode. Keep stops of the other mode frozen and listed. A failed read keeps the stop. Say what was restored or dropped. If the price is already past the stop, ask before closing; the same after a sleep.

**The same position or a new one.** Side and size do not tell whether a position was closed and opened again by another program while nobody here watched: before a start, during a sleep, or in the other mode. So the average price of the position book is saved with the stop and compared with the next one, book against book, because fills and book round differently. When it differs by more than 0.01 and no order from here explains it, the trader is asked. It is never decided for them: some brokers work the average out anew for each trading day. Until the answer the old stop works, because a wrong stop loses less than none; if its level is already passed, the usual question about that waits for this one. "A new one" works all levels out again from the new average and counts the position as opened elsewhere.

**One window per account.** A lock file with an operating-system lock. It covers one computer only; say so in the docs. A second window opens with trading and stops disabled and says which process holds the lock. It does not know the stops of the other window, so it never says that a position has none. It looks every second whether the other one still holds the lock, and raises an alarm when it does not. It never takes over by itself: the trader starts the program again.

**Quitting** with an open protected position asks: close it, leave a stop order at the broker, or leave it unprotected. A question belongs to the mode it was asked in, and names it. While the mode is in doubt every question is taken back, and quitting waits until the mode and the positions are known; `q` again leaves at once.

- **Stop order at the broker:** SL-M for the quantity from a fresh read. If that is confirmed rejected or not in the order book, a stop-limit with its limit 5% (at least 10 ticks) beyond the trigger. Quit only when its status shows it resting. Save its id. It normally ends with the trading day; say so.
- **On reopening with that order still working**, the broker's stop is the only stop: show "stop held by broker". Before any close, half, reverse or new stop on that contract, cancel it, confirm it is cancelled, and read the position. If it cannot be confirmed cancelled, send nothing and alarm. If the position is flat, cancel it.
- SIGTERM and a closed window cannot ask: save, log and exit, also when the terminal takes no more output. Give up the lock before the last lines are written. Reopening restores.

State plainly in help and docs that stops run only while the terminal is open, that a sleeping laptop stops them, and that a stop set on the web scalper for the same contract would also fire. Detect sleep by comparing wall-clock time every second; a jump over 5 seconds is a gap. Any request open during a gap is unknown. After a gap, treat prices as stale and re-read positions before acting.

## Live chart

- Load history for the interval, sort and de-duplicate, drop bad rows, and accept seconds, milliseconds or text times. Ask for enough calendar days to cover weekends and holidays. Intervals come from the server; an empty list means a chart built from live prices only.
- One slot per candle, so nights and holidays leave no gap. Align candles to the last history bar, or to the session open when there is no history.
- Update on each tick. The current candle takes the highest high and lowest low of history and ticks. Volume is the difference in the day's running total, never a sum of trade sizes. Show unknown volume as unknown. A price that comes while the exchange is closed is not drawn. The server's time stamp decides the candle, unless it is more than two minutes from the time of arrival.
- Refresh completed candles 1 to 2 seconds after each close and after a reconnect, and otherwise every 20 to 30 seconds. History never runs on the order path, one request at a time. Back off on 429.
- If the newest history bar is in the future by a whole number of half hours, the server's time zone is off: do not merge live prices, say so.
- Draw entry, stop and target lines with their prices, the last price on the axis, and times in the exchange's time zone. A line that shares its row with another moves together with its label. Name the zone on the time axis when it is not that of the computer, since messages and orders have the time of the computer.
- Ask for candles up to today, never up to a later day: some brokers then return none for today.

## What each order shows

Side, quantity, state, average fill price, difference from the price on screen when the key was pressed, and time from key press to acceptance. Keep a list of this session's orders with the reason for each rejection.

## Command

`openalgo scalp [--symbol NIFTY --exchange NFO] [--expiry 29DEC26] [--lots 1] [--product NRML] [--sl 10] [--target 20] [--trail 5] [--max-lots 20] [--no-chart]`. Stop values take `10` for points or `5%`. With no symbol it reopens the last one, or the search box. It needs a terminal: otherwise exit 1 with an explanation, so an agent never hangs in it. Bare `openalgo` still prints help.

## Global markets and crypto

- No code outside `internal/market` compares an exchange name.
- Option panels appear for any exchange where the server returns expiries and an option chain. The underlying's own symbol and exchange come from the chain reply.
- The chain call is slow. Call it once per underlying and expiry, work out the at-the-money strike locally afterwards, and never call it from a key press.
- Send orders for the exact contract on screen. Never let the server choose the strike when the key is pressed.
- Crypto: product NRML, contracts found by type (perpetuals have no expiry), decimal quantities. The sandbox works only in whole quantities, so refuse contracts whose quantity step is below 1 there, with a clear message. When the tick is below 0.01, prices from the position book are too coarse for a stop: use the fill price from the order update or the quote at the fill, marked approximate.

## Testing

- Test-first. The engine runs against `internal/fakeoa` and a fake clock (`testing/synctest`), with the race detector on.
- The fake server can: delay or drop replies, return 500 after placing, return success without an id, queue orders, switch mode, report an empty position book, fill late or partly, reject, send updates early or out of order, drop the feed, send bad prices, and answer "already flat" with an error.
- **Property that must hold in every test, including random sequences of keys, ticks and faults: the account never ends up with a position the trader did not ask for, and an open protected position always has a working stop or an alarm on screen.**
- Keyboard rules are tested with real byte sequences, including split ones, held keys and pastes.
- The program is run in a real pseudo-terminal against the fake server, with screens checked at 80x24, 120x40 and 200x60, with and without colour.
- No test contacts a real server.

## Left to the builder

Package internals, colours, exact spacing, wording of messages (plain, short, no jargon), snapshot rate (10 to 20 a second), log format (`<config>/scalp/scalp.log`, never the key).

Position reads: every second with a position open or an order in flight, every 3 seconds otherwise. The LIVE or SANDBOX label can be that old.

## Decisions

1. Reverse closes first, then enters: slower and briefly flat, but it cannot open a trade by accident.
2. An arrow against the position closes at most what is held. The web scalper would flip.
3. When adding at a worse price, the stop stays where it was.
4. When the window is closed, state is saved and stops end. No broker order is placed without asking.
5. If the price passed the stop during sleep or while closed, ask before closing.
6. Terminals that cannot report a held key need the one-time measurement, or are limited to one order per key every 2 seconds.
7. `--max-lots` limits the position in one contract, not only one press.
