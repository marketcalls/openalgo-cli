# Limit entries for the scalper

Status: built. Written on 2026-12-26, brought in line with what was built on 2026-12-27. It adds to [the design of the scalper](2026-12-24-scalper-design.md).

## Intent

In a thin option a market order can fill far from the price on screen. With this, the trader can choose that an entry goes out as a LIMIT order: at most a cap worse than the best opposite price at the key press. What has not filled after 2 seconds is cancelled, and the trader is told what filled.

MARKET stays the default. Closing, halving, stops, targets, F6 and an arrow against an open position stay market orders. Nothing changes for a trader who never opens the new window.

**A coin of a spot market has no limit entries yet.** Every one is refused, and no market order goes out in its place (`entryLimit`). What a cancelled order filled can often be read there only from the wallet, and long random sessions still find rare cases, about 1 in 4000, in which a late wallet makes it too much or too little. What is written below about coins is built, and tested with the switch `coinLimits` that only the tests set.

## What the trader sees

### The choice: key `n`

```
+- ENTRY ORDERS -----------------------------------------------+
|                                                              |
|   MARKET  fills at once, at whatever price there is          |
| > LIMIT   at most [2%         ] worse than the best price    |
|                                                              |
| Call now  buy up to 114.60, sell down to 110.10              |
| Put now   buy up to 100.60, sell down to 96.60               |
|                                                              |
| What has not filled after 2 seconds is cancelled, so you can |
| get a part or nothing. The cap counts from the ask for a buy |
| and the bid for a sell: it does not limit the spread itself. |
| x, h, F6, stops and targets stay market orders.              |
+- Enter save   Esc cancel ------------------------------------+
```

| Key | Does |
|---|---|
| `n` on the main screen, scalping off | opens the window; changes nothing |
| `n` in the turn-on window | opens it too, as `m` does the measuring. Enter and Esc then go back to the turn-on window |
| `n` while scalping is on | refused: "scalping is on, press Esc first to change the entry orders" |
| `N` | refused as Caps Lock, like the other letters |
| Up, Down | choose MARKET, LIMIT |
| digits, `.`, `%`, Backspace, paste | the cap; typing moves to LIMIT. The field is the one of the stop window: the first key replaces the value, a paste is taken whole or not at all, 10 characters |
| Enter | saves, not in the first moment after the window has opened, and not while it is held |
| Esc | changes nothing |
| `x` `h` F6 F7 | work, as in the stop window |

The window opens with what is active. There is **no prefilled cap**: LIMIT with an empty field is refused with "type a cap first, such as 2%". A cap is a percentage from 0.1% to 20%. Points are refused: 5 points are little on an option at 200 and more than the whole price on one at 3.

### The screen always says which one is active

The second line names the kind in every layout, on and off:

```
 SCALPING ON   LIVE, real orders         LIMIT 2%  lots 2 (130)       Esc = off
 KEYBOARD SCALPING OFF   turned off by you    MARKET  lots 2 (130)       a = on
```

When it gets tight it is shortened in this order, and the kind never goes:

1. on: "KEYBOARD "; the gap before "Esc = off"; ", real orders" or ", no real orders".
2. off: the lots; "KEYBOARD "; then the reason is cut.

NOT WORKING, WATCHING ONLY and the switch of the mode replace all of it: no entry key works then. Before the settings have been read no kind is named.

The panels say what each key does now:

| Text | When |
|---|---|
| `BUY  max 114.60`, `SELL min 110.10` | an entry, and how far it can fill. From 30 cells also the quantity: `BUY  130 max 114.60` |
| `SELL MARKET` | the arrow is against the open position, or against what an open entry may have filled by now: it closes or reduces that, at the market |
| `BUY  no ask`, `SELL no bid` | nobody offers a price, so nothing would be sent |
| `BUY  not now` | there is a price, but it is more than 5 seconds old, or it has just jumped |
| `BUY  LIMIT` | the price has no room. A number is never cut |

With MARKET the panels are as before. In the layout with the chart alone the limits show when there is room for them.

The turn-on window has the row "Entries": `MARKET, n changes it`, or `LIMIT, at most 2% beyond the best price`. For LIMIT its text is:

> The arrow keys send limit orders at once, with no further question. What has not filled after 2 seconds is cancelled. Closing and stops go at the market. Esc turns them off.

and in sandbox mode also "The sandbox goes by the last price: all at the limit or none." All of it fits at 80 by 24, with one row to spare.

When the saved cap could not be read, the entries are market orders. A message says so at every start, and the turn-on window too, until the trader has chosen again: "Entries are MARKET orders: the saved cap could not be read".

### What happened to an order

LAST ORDERS keeps its columns. QTY stays the quantity that was sent. STATE says of a limit entry that was cancelled:

| State | When |
|---|---|
| `65 FILLED` | a part filled |
| `NOT FILLED` | nothing filled |
| `CANCELLED ?` | not known yet how much filled |
| `65 FILLED ?`, `NOT FILLED ?` | for up to a minute, while only the books say so and more can still show up |

Below or beside it stands `limit 114.60`, with the reason after it when there is one.

| Event | Message |
|---|---|
| saved | entries are limit orders now, at most 2% beyond the best price / entries are market orders now |
| a part filled | BUY 24500 CE: 65 of 130 filled, the rest was cancelled |
| nothing filled | BUY 24500 CE: nothing filled up to 114.60, the order was cancelled |
| the same, when only the books say so | ... nothing filled up to 114.60 as far as the books show, the order was cancelled |
| it filled after all | 24500 CE: the limit order that was cancelled has filled after all, its stop is back |
| press refused | BUY 24500 CE not sent: there is no fresh ask, so no limit can be worked out |

## Rules

### 1. The limit price

- BUY: ask plus the cap, rounded **down** to the tick. SELL: bid less the cap, rounded **up**. So the cap is never exceeded. A cap below one tick means "at the ask" or "at the bid".
- It is one cap for every symbol.
- The limit is worked out in the engine when the press arrives, from the newest price it has, and **then fixed**. A press that waits for its turn keeps its limit.
- The press is refused, with the reason, and nothing is sent when there is no ask (for a sell: no bid) or it is more than 5 seconds old (one that was asked for is as old as the question), when that price has just jumped by more than 50% and waits to be confirmed, when the tick size is not known, or when the limit is not above 0.
- There is no fallback to the last price and none to MARKET.
- **An arrow against an open position closes or reduces it, at the market. It is never refused for want of a limit.**

**Asking for the price.** A quiet option is what this is for, and many price connections send nothing while nothing changes; quotes often have no bid and ask. So while a cap is set, the live connection is up and the market is not closed, the order book is read for a contract on screen whose bid or ask is older than 3 seconds: one request a second for all contracts together, one at a time, and a pause of 5 seconds after an error. After a failed read of quotes no order book is read for 10 seconds, because stops can need the quotes. An empty side stays "no ask". A window that only watches does not ask.

### 2. Before it is sent

As for every entry: whole lots, within `--max-lots` and within one freeze quantity, everything open counted as filled, and saved to disk first. **An entry is never cut into slices**, so there is only ever one limit order to follow in a contract. The call and the put can each have one.

### 3. The life of the order

- It is cancelled 2 seconds after it was sent, but not before 0.5 seconds after it was accepted, so that one status call can show that it has filled. The server has no "immediate or cancel".
- It is **called off**, which means cancelled at once or as soon as it has an id, by everything that turns scalping off (Esc, focus, feed, sleep, mode, symbol, quit), by `x`, F6, F7, a stop or a target in that contract, by a press that needs it gone, and at the next start of the program.
- The cancel is repeated every 2 seconds, and **only the status of the order says whether it worked**. A reply "cannot be cancelled" usually means that it has filled. It proves nothing.
- The entry itself is never sent again, whatever happens. One with an unknown outcome is looked for, and cancelled when it is found.

### 4. How much filled

Many brokers do not name the filled quantity of a cancelled order, and some put 0 there. A wrong "nothing filled" takes the stop away from a real position. So:

- A filled quantity above 0 is believed. What is known to have filled is never forgotten when the order ends without saying how much.
- In live mode a 0 of a cancelled limit entry counts as "not said". In sandbox mode it is the truth.
- When it was not said, the trade book decides, tried at 0, 0.5 and 1.5 seconds, then two equal reads of the position book. Until then the order stays open in the account of the program: its stop stays, and all of it counts against the position limit.
- **The books can be late too.** So the quantity that was not seen, and its stop, are kept for 60 seconds, and the position book is read on (for a coin, the wallet). What shows up in that time counts as opened here and gets its stop back. This also holds when the trader said in the meantime that the position is closed.
- **For a coin only the wallet can show what nobody names, and it is late at times.** What an order filled is read from it no sooner than 5 seconds after the other orders for that coin have ended. Coins that were sold are not taken for new ones before the wallet has shown the sale; when it has not by the end of the 60 seconds, the trader is told. When an order that was given up can have bought coins that no order explains, they are not counted for another one, since that order would name them again when it is found. The alarm `COINS MAY HAVE NO STOP` comes after 5 seconds and stays until the order is found or the coins are gone. It comes also while a sale is not seen in the wallet for 5 seconds, and after the 60 seconds when orders were under way for so long that the wallet could never be compared with them. A restart forgets this, and the 60 seconds as well. A wallet that is more than 5 seconds late can still be read wrongly when neither the order nor the trade book names what filled.
- The server names an average price only for complete orders. Until the trade book has the price of a part, the entry and the stop worked out from it are approximate.

### 5. The stop

It is there from the moment the order is accepted, and closes whatever is open. A part, a late fill and a fill after the cancel are covered as soon as they exist. When a stop or target is reached while nothing is known to have filled, the order is called off and whatever it has filled is closed.

### 6. Other keys while a limit entry is open

| Press | Rule |
|---|---|
| the same arrow | waits up to 750 ms while the order has not ended, then is refused: "the limit order before it is still open". The same while the request of the one before it has not been answered, when another row of the order book was taken for it: "the answer to the limit order before it has not come yet" |
| `x`, F6, a stop, a target | **the cancel goes first. The close follows as soon as the cancel has any answer, or after 0.5 seconds at most.** The status of the order is not waited for. When it has no id yet, the close goes at once. What fills later is closed too |
| `h`, `r`, the opposite arrow | the order is called off, and the press waits until it is known what filled, at most 5 seconds, then acts on that. With nothing held: "there is no position". It never opens the other side |
| F7 | called off; the stop stays for what filled |

The cancel goes first because the rest of our own BUY lies at the ask plus the cap, above every ask it has just used up. It would be the best bid, and our own close would trade with it, or be refused by an exchange that prevents that. Market entries never rest, so for them nothing waits.

**Reverse** is a close at the market and then an entry of the kind that is active. Its limit is worked out when `r` is pressed. Without a price for it `r` is refused before the close, with the hint to press `x`. If the entry does not fill: "24500 CE is closed, but not reversed: nothing filled up to 110.10".

### 7. Quitting

- `q` turns scalping off, which calls the order off. The program waits until it is known what it filled, and says "a limit order is being cancelled. Press q again to leave now". Only then does it ask what to do with the position.
- An order that has not ended when the program ends is named, with how far it can fill and that it has to be cancelled at the broker. So is one that was cancelled in the last minute and can still turn out to have filled more.
- When the window is closed or the program gets a signal, one cancel is still sent. It is the only request that may leave while the program ends. An order whose id arrives in the last 2 seconds is cancelled then.

### 8. Crash, restart, sleep, lost connection

| What happens | What the program does |
|---|---|
| crash or power cut | **the order can stay at the broker and fill, without a stop, until someone cancels it or starts the scalper again.** Nothing here can prevent that. The help and the docs say it |
| next start | the order was saved with its limit before it was sent. It is followed, called off at once in its own mode, and a filled part has the saved stop, or the standard one when there was none yet |
| next start within a minute of a cancelled entry | a position that shows up now may be its own: the alarm A POSITION HAS NO STOP. The stop does not come back by itself |
| sleep, server or feed lost | scalping turns off, the order is called off, everything is read again |

### 9. A cancel that does not work

After 5 seconds without the end of the order the alarm comes, and stays until it has ended:

```
 A LIMIT ORDER COULD NOT BE CANCELLED
 The BUY order 1234 of 24500 CE can still fill up to 114.60. It is cancelled again every
 2 seconds. A stop here covers what fills. Cancel it at your broker.
```

It names a stop only when there is one. `x` works during the alarm. When the server is in the other mode, a live order cannot be cancelled through it: the same alarm says so at once. Semi-Auto mode refuses every cancel, so the alarm comes then too.

An order whose answer was lost, or is still to come, has no id, so it cannot be cancelled until the order book shows it. 10 seconds after it was sent the alarm `A LIMIT ORDER MAY BE OPEN AT YOUR BROKER` says so in two cases: the order book was not read since, or is blank; or it has an open order like it that can be of another program. That one is never cancelled on a guess. The second case also counts for an order whose wait the trader has ended, unless the question had already named the one in the order book. After a restart the alarm also comes for an order with an id, when the server has not answered for 10 seconds.

### 10. Sandbox

Read from the server: a limit order there is judged by the **last price**, never by bid and ask. It fills in full or not at all, and **at the limit price itself**, not at a better one. A buy fills when the last price is at or below the limit. So in a thin option the sandbox can fill where the real market would not, and the other way round, and its entry prices are worse than real ones by up to the cap. A partial fill cannot be tried there.

## What is saved

- `<config>/scalp/<account>-settings.json`: `entry_cap`, for live and sandbox alike. Empty is MARKET. `cap_unread` is there while a cap could not be read and the trader has not chosen again.
- `<config>/scalp/<account>-live.json` and `-sandbox.json`: `limit` of an order, which tells the next start to cancel it, and until when a position that shows up may be of an own order.

The version of the files stays 1. An older program ignores these fields: it sends market orders, and follows an open limit order without cancelling it.

## Decisions

1. Percent only, 0.1 to 20. MARKET is the default.
2. The close waits for the answer to the cancel, 0.5 seconds at most. It is the only place where a limit entry delays an exit.
3. What the books do not show is kept for 60 seconds. After that a position that appears is treated as one from elsewhere.
4. No setting for the 2 seconds, and no order that stays longer: for that there is `openalgo tui`.
5. The program does nothing special for the sandbox. It says how fills differ.
