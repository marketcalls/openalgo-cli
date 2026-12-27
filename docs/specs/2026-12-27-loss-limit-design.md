# A loss limit of the day for the scalper

Status: built. Written on 2026-12-26, brought in line with what was built on 2026-12-27. It adds to [the design of the scalper](2026-12-24-scalper-design.md).

## Intent

The trader sets an amount. When what was lost in this scalper today reaches it, scalping turns off and no entry is sent until the next day. Closing, halving, stops, targets, F6 and F7 always go on working. There is no limit until the trader sets one.

It closes nothing by itself. A forced close at a bad moment can cost more than it saves, and the stops are there for this. So the loss can become larger than the amount.

## Which loss is counted

The limit counts the fills of this scalper, worked out by this scalper. The figure of the server is shown and never used to lock, because brokers mean different things by it: some leave closed positions out, some send only the realised part or only the open part, some send none, none names a currency, and trades made elsewhere are in it.

- Counted: everything bought and sold by this scalper today, closed or still open.
- Not counted: charges and taxes; orders of the terminal, the web page, strategies and other programs; positions opened elsewhere, also when they are closed here.
- A position opened here on an earlier day counts from the last price before today began.

### The count

One row for each contract, in each mode (`internal/engine/tally.go`):

```
net    = what is open here, with a sign
cash   = - sum of (signed quantity x price) of what was booked today
result = (cash + net x price now) x value of a point
loss   = - sum of the results of all rows that count
```

`net` always equals `contract.here`. This proves the count, and it is checked after every step of every test of the engine.

**Booking an order.** The change of `contract.here` is booked at the price of the order, not its fill: a close can also sell what was opened elsewhere. When a close has filled more than was known to be open here while an entry was still on its way, the rest is kept: the entry, when it is counted, was closed at that price. The price is the first of these that is known:

1. the average that an order update has brought or that the trades add up to;
2. the average of the order status call or, when the position is that order alone, the one of the position book (`averageOf`). Not in a contract whose tick is below 0.01 (`coarse`), because the server rounds these to two decimals. Some brokers give the average of all trades of the day there. When the contract was traded before on that day, the earlier trades are taken out of it, and of the two prices the one nearer to the price that was on the screen when the order was sent counts;
3. the price on the side it filled at, when it was known to have filled.

2 and 3 are marked approximate. An average that comes later corrects the row and takes the mark away, also when the contract is forgotten by then. While a limit is set, closes without an average are looked up in the trade book too, except where the server rounds prices away (`coarse`). Without a limit no request is added.

An order whose answer was lost can count at a guess until the order book names it. For 10 seconds after its end closed trades do not lock because of it alone; entries wait as they do for any loss that is being checked. A part of a cancelled limit entry that appears late counts at the price of its order.

**Booking without an order.** `contract.here` also changes when a position is closed elsewhere, or comes back in the position book. Once a step the difference between the row and `contract.here` is booked at the price now, marked approximate. What comes back within 5 minutes is booked at the price it left at, so a book that is wrong for a moment changes nothing.

**The price now** of an open row is the one its stop uses: the last traded price, or the bid or ask where the exchange has its stops on the order book. In a contract that trades rarely the last price can be old, and the loss is then larger than shown.

### One amount, one currency

- The currency is that of the contract on screen when the limit is set. It does not change until the limit is removed.
- It is the one the exchange names, or the one in the symbol of a perpetual or coin (`Instrument.MoneyIn`). Different currencies are never added.
- A contract in another currency, without a known currency, or whose value of a point is not known (`Instrument.PointValue`) is not counted, and named on screen. It is locked like all others when the limit is reached. A limit cannot be set while such a contract is the one on screen.
- Where the server reports the value of a point only with a position, the row counts from that report on, backwards as well. It has 10 seconds before the contract is named as not counted. A coin bought outright has the value 1.

## The day

- The day is the date at the exchange that was on screen when the limit was set, in the time zone of that exchange (`market.DayOf`). Without a limit it is the exchange of the first trade.
- While a session of that exchange is running, it is the date on which the session opened. A session across midnight is one day.
- A market that never closes begins its day at 00:00 in the zone of the exchange. The window names the zone when it is not that of the computer.
- The day only goes forward, and never before the end that was known. For an exchange that closes, the market hours must have been read since the start, or 2 minutes have passed without them: otherwise a restart in a session across midnight would lift the lock.
- A saved day that is later than today, because the clock was set back, becomes today after ten minutes. A computer often starts with a wrong clock and puts it right a moment later, and that must not begin a new day. Everything else in it stays, also a lock.

On a new day the rows without a position are dropped, an open row counts from its last price, the lock and the 80% mark are cleared, and a limit that was to end is removed. Scalping is not turned on. The amount stays for every following day.

## Reaching it

Checked in every step for the mode of the server, also while scalping is off, and not while the mode is in doubt (`internal/engine/loss_limit.go`).

| State | Rule | What happens |
|---|---|---|
| counting | the loss is below 80% | nothing |
| near | 80% or more, for a second | a message, once a day |
| checking | the amount or more, not yet certain | entries are refused at once, with the reason; scalping stays on |
| locked | the amount or more, for certain | scalping turns off, and no entry is sent until the next day |
| not working | an open position has no current price | after 30 seconds no entry is sent in any contract |

**Certain** means that the loss stayed at or above the amount for 10 seconds with prices that are current, at most 5 seconds old or from a market that is closed. Nothing locks while a price is older than that; the ten seconds begin again only when it is older than 10 seconds, because an order book that stands still is confirmed by a read just after 5. One wrong price never locks. A loss of closed trades alone locks at once, as soon as their prices are known, for which the trade book has 5 seconds.

**Locked stays locked** when the price recovers or a late fill price makes the loss smaller. While a position opened here is open, a full-screen alarm says that the limit closes nothing.

**Exits never ask the limit.** `limitWhy` is asked for entries, for the entry of a reverse, and when scalping is turned on. `x`, `h`, F6, F7, the opposite arrow, every stop, target and trail and the stop at the broker do not use it. `r` closes and does not reverse, with the words "will be closed but not reversed": refusing it would cost most just then. It also works while the entries are locked.

An order that is on its way when the entries are locked is followed and gets its stop as always.

## Changing it

| Change | Rule |
|---|---|
| set, or lower | at once, also with scalping on |
| to an amount that is lost already | wants `y`, then Enter; it ends the entries of the day at once |
| the same amount | the limit stays as it is, and one that was to end does not |
| raise, also while locked | scalping must be off. Enter starts a wait of 60 seconds that the engine keeps, and Enter after it raises. The amount must be above the loss at that moment, and that loss must be known. Scalping stays off until `a`. |
| remove | the empty field, `y`, then Enter. At once when nothing was traded here today and the entries are not locked, else when the next day begins |

An amount of 0 is refused. The wait starts over when the window closes, scalping is turned on, the mode changes, the computer slept, a new day begins or the program restarts. A command carries the mode and the currency the trader saw, and does nothing when they have changed.

Messages have no amounts in them. The log has them, and a raise is a warning there with from, to and loss.

## What the trader sees

The cell in the rule above the messages. Without a limit nothing is there.

| Cell | When |
|---|---|
| `LOSS LIMIT 3,120 of 5,000 INR` | counting; a profit is shown as 0 |
| `LOSS LIMIT ~3,120 of 5,000 INR` | a price in it is approximate |
| `LOSS LIMIT 4,050 of 5,000 INR, OVER 80% USED` | near |
| `LOSS LIMIT 5,010 of 5,000 INR, CHECKING` | checking |
| `LOSS LIMIT REACHED, LOCKED to 28 Dec 00:00` | locked |
| `LOSS LIMIT NOT WORKING, no price for NIFTY29DEC2624500CE` | not working |
| `..., GOLD05FEB27FUT NOT COUNTED` | added when such a contract is on screen or was traded today |

When the chart has the screen at 80 by 24 there is no rule above the messages, and the cell is in the last rule. Amounts are cut and never rounded, so a loss does not look like the limit before it is there. A text that has no room is cut at its end, where the least important part stands.

The key `l` opens the window on the main screen, scalping on or off, and in the turn-on window. It changes nothing by itself. The field for the amount is the one of the stop window: the first key replaces the value, and a paste is taken whole or not at all. `x`, `h`, F6 and F7 work in it, and Esc turns scalping off before it closes the window. When the mode of the server or the currency on screen changes, the window has ended and sends nothing.

Enter does not count for 0.3 seconds after a question has appeared in the window. A question that goes away, as while 4000 is typed over a loss of 3,120, does not start this again.

The turn-on window has a row for the limit: the amount with what is used, what does not count, or `none, l sets one`. Another amount there asks for a new Enter, a loss that moves does not.

## When something fails

| What happens | What the trader gets |
|---|---|
| restart or crash while locked | still locked |
| crash after a fill, before the position book shows it | the order was saved before it was sent; it is followed and counted again, once |
| the state file is damaged | scalping cannot be turned on, as before. A lock can never be lifted this way |
| the lock cannot be saved | locked in this run; the alarm about the disk is there and blocks as well |
| the price of a fill is never reported | the bid or ask at the moment the fill was noticed, marked `~`. In a fast market it can be some percent off |
| a wrong price that lasts longer than 10 seconds | locks. It cannot be told from a real one. Raising is the way out |
| `h` or an arrow against the position waits for the position book when the limit locks | it still goes out. An arrow that would open something, and the second half of a reverse, do not |
| the count itself fails | without a limit it is only logged. With one: scalping off, no entries, the fault alarm. Orders and stops go on |
| two windows on one computer | only the one that trades counts and locks. The other sends no orders at all |
| another computer, or a new API key | a separate state file, so no limit there |
| the clock of the computer is set forward | the day ends early. Not defended against |

## What is saved

One optional field `day` in the state file of each mode, written together with the orders, so the two always fit: the date, the exchange whose date it is, the rows and the limit. An order that is booked but not yet seen in the position book is saved as an order and counted again after a start, so the saved row is without it. The last price of an open row is saved at most once a minute. An older version of the program drops the field when it saves.

## Tests

`tally_test.go` (the count), `loss_limit_test.go` (reaching, changing and keeping it), `internal/engine/e2e/loss_limit_test.go` (the same against the server in memory, for each kind of contract), `internal/market/session_test.go` (the day) and the random sessions, a third of which set, lower, raise and remove a limit. Those check after every step that no entry left when the limit was or might be reached, and at the end that every result the program calls exact is that of the simulated broker's trades. `ENGINE_LOSS=1` gives every session a limit.

## Left out

- Closing positions when it is reached, also as an option.
- A limit in percent, per trade or per week; a lock after a profit.
- Counting or locking the terminal, the web page and strategies. That belongs in the server, which alone sees every order.
- Charges. The server has them only afterwards, and only at some brokers.
- More than one amount at a time, and changing one currency into another. Amounts without a known currency, such as dated crypto contracts.
