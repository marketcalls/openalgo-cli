# The trading terminal: design

`openalgo tui` is a full-screen trading terminal inside the OpenAlgo CLI. It shows
watchlists, charts, option chains, depth, the portfolio, standing orders, alerts and
strategies, and sends orders after a review. It connects to one OpenAlgo server with
one broker, because OpenAlgo itself is a single-user program. Nothing here is built
for several brokers or accounts.

This document says what the terminal does and why. The exact rules for each part are
in the comments of the type files. Where the two differ, the type files are right.

## Which part does what

| Package | Its job | It never |
|---|---|---|
| `internal/trade` (new files) | one typed request for each server call | retries, or decides |
| `internal/desk` | reads, subscribes, merges live prices, publishes snapshots | sends an order |
| `internal/ticket` | checks, reviews and sends orders, and finds out what became of them | draws, or repeats a request |
| `internal/indicator` | the arithmetic of SMA, EMA, Bollinger, RSI and MACD | touches an order |
| `internal/chart` (new files) | draws a chart with volume and indicators as text | does I/O |
| `internal/alert` | watches prices, rings, delivers messages | trades |
| `internal/prefs` | watchlists, themes and settings on disk, and the colors of every theme | holds account figures, or knows how a terminal shows a color |
| `internal/look` | makes styles of those colors for what the terminal can show, for this program and for the scalper | reads or writes a file |
| `internal/savefile` | writes one small file that several windows may share, always as a whole | knows what is inside |
| `internal/vt` | writes control sequences after a screen has closed, also to a Windows console, for this program and for the scalper | knows what they do |
| `internal/terminal` | draws, and turns keys into calls to the others | uses the network, or waits |
| `internal/handover` | keeps a key that was pressed for the terminal from working in the scalper, and the other way round | does I/O, or knows what a key does |

Dependencies go one way: `terminal` uses all others, `ticket` and `alert` use `desk`,
`desk` uses `trade`, `stream`, `chart` and `market`, and `prefs`, `alert` and `ticket`
write their files with `savefile`. The command in
`internal/cmd/tui.go` creates them, starts their goroutines and ends them. It also opens the
keyboard scalper and then the terminal again, see [The way to the scalper](#the-way-to-the-scalper).

## Screens

Every screen has four parts: a status line, the workspaces, the panes, and at the
bottom one line for notices and one for keys. The status line always begins with a
block that says LIVE, SANDBOX or MODE UNKNOWN, or SWITCHING while the trader changes the
mode from here. It is amber for live and blue for
sandbox in every theme, and the word is always there.

The screens below come from the program itself, connected to the server in memory with
made-up prices. They are 120 columns wide; most empty rows are left out. The clock is in
the time zone of the computer.

**1 Market**

```text
  LIVE    broker1   prices live   P&L +559.50 INR                                                          17:17:32 IST
[1 Market]   2 Options    3 Portfolio    4 Orders    5 Basket    6 Standing    7 Strategies
┌─ Watchlist ──────────────────────────────────┐┏━ Chart  NFO:NIFTY26DEC2624500CE  5m ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓
│   SYMBOL                      LAST   CHG%    │┃ 24 Dec 17:15  O 112.45  H 115.20  L 110.85  C 114.35  V 1,160        ┃
│ > ABC                     1,500.80  +0.69    │┃               +1.69%                                                 ┃
│   NIFTY                  24,516.64  +2.06    │┃ ⠒⠒ SMA 20 112.88                                                     ┃
│   GOLDM05JAN27FUT         1,30,505  +1.93    │┃                                                         ││    115.00 ┃
│   BTCUSDFUT               94,991.0  +0.51    │┃                                                         ╽│LTP 114.35 ┃
│   BTCINR               8,100,004.0  -0.84    │┃                                                         ┃│           ┃
│   NIFTY26DEC2624500CE       114.35  +3.16    │┃ ▄⠤▄⠤▄⠤▄⠤⠤⠤⠤⠤⣀⣀⣀⣀⣀⣀⣀⣀⣀⣀⣀⣀⣀⣀╷⣀╻⣀╻ ─ ▄ ▄ ╷                 ┃│           ┃
│                                              │┃       ▀ ▀ ▀ ▀ ┬ ╹ ─ ╹ ─ ╹ ╹ ╹ ⠈⠉⠉⠉⠉⠉▀⠉▀⠉▀⠉▀⠉█⠑▄⠒▄⠒▄⠒▄⠒╻⠒┃│           ┃
│                                              │┃                                                     ▀ ╹ ││           ┃
│                                              │┃                                                         ││           ┃
│                                              │┃ ▃ ▃ ▃ ▃ ▃ ▄ ▄ ▄ ▄ ▄ ▄ ▄ ▄ ▄ ▄ ▄ ▅ ▅ ▅ ▅ ▅ ▅ ▅ ▅ ▅ ▅ ▆ ▆ ▆│      1.2k ┃
│                                              │┃ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █│           ┃
│                                              │┃ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █│VOL        ┃
│                                              │┃ RSI 14 78.6                                                          ┃
│                                              │┃                                                         ⡀│           ┃
│                                              │┃ ····························⢀⣀⣀⣀⣀⣀·····················⡰⠁│        70 ┃
│                                              │┃ ⠒⠒⠒⠢⠤⠤⠤⠤⢄⣀⣀⣀⣀⣀⣀⣀⣀⣀⡠⠤⠒⠒⠒⠒⠊⠉⠉⠉⠁·····⠉⠉⠉⠒⠒⠢⠤⠤⠤⢄⣀⣀⣀⣀⡀····⢀⡰⠁·│        30 ┃
│                                              │┃                                                 ⠈⠉⠉⠉⠉⠁   │           ┃
│                                              │┃ 24 Dec        15:30       16:00       16:30       17:00              ┃
│                                              │┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛
│                                              │┌─ Depth  NFO:NIFTY26DEC2624500CE ─────────────────────────────────────┐
│                                              ││          BID QTY             BID |              ASK         ASK QTY  │
│                                              ││            1,000          114.30 |           114.40           1,000  │
│                                              ││                                                                      │
│                                              ││ spread 0.10  total bids 1,000  total asks 1,000                      │
│                                              ││ open 110.85  high 112.00  low 110.85  close before 110.85            │
│                                              ││ volume 130  open interest 65,845                                     │
│                                              ││                                                                      │
└──────────────────────────────────────────────┘└──────────────────────────────────────────────────────────────────────┘

 b buy   s sell   i interval   n indicator   v volume   / find   a alert   h hide   : commands   ? keys   q quit
```

**2 Options.** The underlying can be anything the server has options for. It is found
by search, never typed into a list in the program. When the whole open interest does not
fit, it is written short. `g` shows Greeks and implied volatility in place of bid and ask.

```text
  LIVE    broker1   prices live   P&L -114.50 INR                                                          17:17:34 IST
 1 Market   [2 Options]   3 Portfolio    4 Orders    5 Basket    6 Standing    7 Strategies
┏━ Chain  NFO:NIFTY  26DEC26  2 days ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓┌─ Underlying  NSE_INDEX:NIFTY  5m ────────────┐
┃                        CALLS            PUTS                         ┃│ 24 Dec 17:15  O 24,511.90  H 24,514.35       │
┃      OI    ASK    BID   LAST | STRIKE |   LAST    BID    ASK    OI   ┃│               L 24,508.93  C 24,508.93       │
┃   80.1k 610.55 610.45 610.50 | 24,000 |  51.15  51.10  51.20 87.9k   ┃│ ⠒⠒ SMA 20 24,585.65                          │
┃   95.6k 560.55 560.45 560.50 | 24,050 |  56.15  56.10  56.20  103k   ┃│    ╻ ┃ █                      │              │
┃    111k 510.55 510.45 510.50 | 24,100 |  61.15  61.10  61.20  119k   ┃│  ┃⠉╹⠒⠒⠤▀⣀█ ▄                  │              │
┃    127k 460.55 460.45 460.50 | 24,150 |  66.15  66.10  66.20  134k   ┃│           ⠉█⠑▄⠢⠤⢄⣀⣀           │              │
┃    142k 410.55 410.45 410.50 | 24,200 |  71.15  71.10  71.20  150k   ┃│              █ ▄   ⠉⠉⠒⠒⠤⠤⢄⣀⣀  │    24,600.00 │
┃    157k 360.55 360.45 360.50 | 24,250 |  76.15  76.10  76.20  165k   ┃│                █ ▄          ⠉⠁│              │
┃    173k 310.55 310.45 310.50 | 24,300 |  81.15  81.10  81.20  181k   ┃│                  █ ▄          │              │
┃    188k 260.55 260.45 260.50 | 24,350 |  86.15  86.10  86.20 27.2k   ┃│                    ▀ █        │              │
┃   34.9k 210.55 210.45 210.50 | 24,400 |  91.15  91.10  91.20 42.6k   ┃│                      ▀ █      │              │
┃   50.4k 160.55 160.45 160.50 | 24,450 |  96.15  96.10  96.20 58.1k   ┃│                        ▀ █ ┃ ▀│LTP 24,508.93 │
┃ > 65.8k 110.55 110.45 110.50 | 24,500*| 101.15 101.10 101.20 73.6k   ┃│  ▅ ▅ ▅ ▅ ▅ ▅ ▅ ▅ ▅ ▅ ▅ ▆ ▆ ▆ ▆│         1.2k │
┃   81.3k  95.55  95.45  95.50 | 24,550 | 140.15 140.10 140.20 89.1k   ┃│  █ █ █ █ █ █ █ █ █ █ █ █ █ █ █│              │
┃   96.8k  90.55  90.45  90.50 | 24,600 | 190.15 190.10 190.20  105k   ┃│  █ █ █ █ █ █ █ █ █ █ █ █ █ █ █│VOL           │
┃    112k  85.55  85.45  85.50 | 24,650 | 240.15 240.10 240.20  120k   ┃│  24 Dec    16:30       17:00         +1 pane │
┃    128k  80.55  80.45  80.50 | 24,700 | 290.15 290.10 290.20  135k   ┃└──────────────────────────────────────────────┘
┃    143k  75.55  75.45  75.50 | 24,750 | 340.15 340.10 340.20  151k   ┃┌─ Contract  NFO:NIFTY26DEC2624500CE  5m ──────┐
┃    159k  70.55  70.45  70.50 | 24,800 | 390.15 390.10 390.20  166k   ┃│ 24 Dec 17:15  O 112.45  H 115.20  L 110.50   │
┃    174k  65.55  65.45  65.50 | 24,850 | 440.15 440.10 440.20  182k   ┃│               C 110.50  V 1,170  -1.73%      │
┃    190k  60.55  60.45  60.50 | 24,900 | 490.15 490.10 490.20 28.3k   ┃│ ⠒⠒ SMA 20 112.69                             │
┃   36.1k  55.55  55.45  55.50 | 24,950 | 540.15 540.10 540.20 43.8k   ┃│                                 ││           │
┃   51.5k  50.55  50.45  50.50 | 25,000 | 590.15 590.10 590.20 59.3k   ┃│                                 ││           │
┃                                                                      ┃│                                 ││    114.00 │
┃                                                                      ┃│       ╷ ╷ ╷                     ││           │
┃                                                                      ┃│ ╹⠉╹⠉╹⠉╹⠉┴⠉▀⠒▀⠒▀⠒█⠒▄⠒▄⠒▄⠒▄⠤⠤⠤⠤⠤⠤⠤││           │
┃                                                                      ┃│                         ▀ ▀ ▀ ╹ █│           │
┃                                                                      ┃│                                 █│    112.00 │
┃                                                                      ┃│                                 █│           │
┃                                                                      ┃│                                 █│LTP 110.50 │
┃                                                                      ┃│ ▄ ▄ ▄ ▄ ▄ ▄ ▅ ▅ ▅ ▅ ▅ ▅ ▅ ▅ ▅ ▅ ▆│      1.2k │
┃                                                                      ┃│ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █│           │
┃   NIFTY26DEC2624500CE  bid 110.45  ask 110.55                        ┃│ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █ █│VOL        │
┃   * at the money, NIFTY 24,508.93                     OI from 2s ago ┃│ 24 Dec        16:30       17:00      +1 pane │
┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛└──────────────────────────────────────────────┘

 b buy   s sell   l buy leg   L sell leg   e expiry   g Greeks   u underlying   h hide   : commands   ? keys   q quit
```

**3 Portfolio**

```text
  LIVE    broker1   prices live   P&L -1,220.25 INR                                                        17:17:37 IST
 1 Market    2 Options   [3 Portfolio]   4 Orders    5 Basket    6 Standing    7 Strategies
┏━ Positions  1s ago ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓
┃   CONTRACT             PRODUCT   QTY       AVG       LAST      P&L       EXCHANGE                                    ┃
┃ > NIFTY26DEC2624500CE  NRML     +130    112.05     105.00  -916.50  INR  NFO                                         ┃
┃   NIFTY26DEC2624500PE  NRML      -65     98.95     106.70  -503.75  INR  NFO                                         ┃
┃   ABC                  MIS      +200  1,500.05   1,501.05  +200.00  INR  NSE                                         ┃
┃   BTCUSDFUT            NRML       -5  94,999.5   94,989.0    +0.06       CRYPTO                                      ┃
┃   NIFTY26DEC26FUT      NRML        0        --  24,551.00     0.00  INR  NFO                                         ┃
┃                                                                                                                      ┃
┃   total P&L  -1,220.25 INR                                                                                           ┃
┃   not in the total, because the server does not say in what currency: 1 position                                     ┃
┃                                                                                                                      ┃
┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛
┌─ Holdings  2s ago ───────────────────────────────────────────────────┐┌─ Funds  2s ago ──────────────────────────────┐
│   CONTRACT  QTY       AVG      LAST        P&L    P&L%  EXCHANGE     ││ Available               215,300.50           │
│ > ABC        40  1,310.00  1,500.00  +7,600.00  +14.50  NSE          ││ Used                     84,120.00           │
│                                                                      ││ Collateral               50,000.00           │
│   value 60,000.00   invested 52,400.00   P&L +7,600.00               ││ Realized P&L              1,020.00           │
│   The server names no currency.                                      ││ Unrealized P&L            1,249.00           │
│                                                                      ││                                              │
│                                                                      ││ The server names no currency.                │
│                                                                      ││                                              │
└──────────────────────────────────────────────────────────────────────┘└──────────────────────────────────────────────┘
 Alert: NFO:NIFTY26DEC2624500CE fell 5% from 112.55, to 106.92. The price was 106.30 at 17:17:35. (esc to dismiss)
 b buy   s sell   c close   enter chart   / find   a alert   z zoom   h hide   : commands   ? keys   q quit
```

**4 Orders**

```text
  LIVE    broker1   prices live   P&L -1,371.50 INR                                                        17:17:39 IST
 1 Market    2 Options    3 Portfolio   [4 Orders]   5 Basket    6 Standing    7 Strategies
┏━ Orders  all  2s ago ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓
┃   TIME      CONTRACT             SIDE  QTY  FILLED  TYPE    PRICE  TRIGGER  AVG  PRODUCT  STATUS                     ┃
┃ > 17:16:59  NIFTY26DEC2624500CE  BUY   130     130  MARKET     --       --   --  NRML     complete                   ┃
┃   17:16:59  NIFTY26DEC2624500PE  SELL   65      65  MARKET     --       --   --  NRML     complete                   ┃
┃   17:16:59  ABC                  BUY   200     200  MARKET     --       --   --  MIS      complete                   ┃
┃   17:16:59  BTCUSDFUT            SELL    5       5  MARKET     --       --   --  NRML     complete                   ┃
┃   17:16:59  NIFTY26DEC26FUT      BUY    65      65  MARKET     --       --   --  NRML     complete                   ┃
┃   17:16:59  NIFTY26DEC26FUT      SELL   65      65  MARKET     --       --   --  NRML     complete                   ┃
┃                                                                                                                      ┃
┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛
┌─ Trades  2s ago ─────────────────────────────────────────┐┌─ Sent from here ─────────────────────────────────────────┐
│   TIME      CONTRACT             SIDE  QTY      PRICE    ││ Nothing was sent since this terminal opened.             │
│ > 17:16:59  NIFTY26DEC2624500CE  BUY   130     112.05    ││                                                          │
│   17:16:59  NIFTY26DEC2624500PE  SELL   65      98.95    ││                                                          │
│   17:16:59  ABC                  BUY   200   1,500.05    ││                                                          │
│   17:16:59  BTCUSDFUT            SELL    5   94,999.5    ││                                                          │
│   17:16:59  NIFTY26DEC26FUT      BUY    65  24,550.10    ││                                                          │
│   17:16:59  NIFTY26DEC26FUT      SELL   65  24,549.90    ││                                                          │
│                                                          ││                                                          │
└──────────────────────────────────────────────────────────┘└──────────────────────────────────────────────────────────┘
 Alert: NFO:NIFTY26DEC2624500CE fell 5% from 112.55, to 106.92. The price was 106.30 at 17:17:35. (esc to dismiss)
 b buy   s sell   m change   x cancel   f open or all   enter chart   / find   h hide   : commands   ? keys   q quit
```

**5 Basket.** Legs come from the chain (`l` buys, `L` sells) or from a ticket. Here one
leg was refused after it was sent: the notice begins with what became of the basket, and
"Sent from here" in workspace 4 names each leg.

```text
  LIVE    broker1   prices live   P&L -304.50 INR                                                          17:20:49 IST
 1 Market    2 Options    3 Portfolio    4 Orders   [5 Basket]   6 Standing    7 Strategies
┌─ Chain  NFO:NIFTY  26DEC26  2 days ──────────────────────┐┏━ Basket  2 legs ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓
│                  CALLS            PUTS                   │┃   SIDE  LOTS  QTY  CONTRACT             TYPE    PRICE    ┃
│      ASK    BID   LAST | STRIKE |   LAST    BID    ASK   │┃   SELL     1   65  NIFTY26DEC2624500CE  MARKET     --    ┃
│   613.00 612.90 612.95 | 24,000 |  48.95  48.90  49.00   │┃ > SELL     1   65  NIFTY26DEC2624500PE  MARKET     --    ┃
│   563.00 562.90 562.95 | 24,050 |  53.95  53.90  54.00   │┃                                                          ┃
│   513.00 512.90 512.95 | 24,100 |  58.95  58.90  59.00   │┃   This basket was sent. See what became of it in the     ┃
│   463.00 462.90 462.95 | 24,150 |  63.95  63.90  64.00   │┃   order book. Change a leg, or empty it with X.          ┃
│   413.00 412.90 412.95 | 24,200 |  68.95  68.90  69.00   │┃   Worth now: sells 13,767.00 INR                         ┃
│   363.00 362.90 362.95 | 24,250 |  73.95  73.90  74.00   │┃                                                          ┃
│   313.00 312.90 312.95 | 24,300 |  78.95  78.90  79.00   │┃                                                          ┃
│   263.00 262.90 262.95 | 24,350 |  83.95  83.90  84.00   │┃                                                          ┃
│   213.00 212.90 212.95 | 24,400 |  88.95  88.90  89.00   │┃                                                          ┃
│   163.00 162.90 162.95 | 24,450 |  93.95  93.90  94.00   │┃                                                          ┃
│   113.00 112.90 112.95 | 24,500*|  98.95  98.90  99.00 < │┃                                                          ┃
│    98.00  97.90  97.95 | 24,550 | 137.95 137.90 138.00   │┃                                                          ┃
│    93.00  92.90  92.95 | 24,600 | 187.95 187.90 188.00   │┃                                                          ┃
│    88.00  87.90  87.95 | 24,650 | 237.95 237.90 238.00   │┃                                                          ┃
│    83.00  82.90  82.95 | 24,700 | 287.95 287.90 288.00   │┃                                                          ┃
│    78.00  77.90  77.95 | 24,750 | 337.95 337.90 338.00   │┃                                                          ┃
│    73.00  72.90  72.95 | 24,800 | 387.95 387.90 388.00   │┃                                                          ┃
│    68.00  67.90  67.95 | 24,850 | 437.95 437.90 438.00   │┃                                                          ┃
│    63.00  62.90  62.95 | 24,900 | 487.95 487.90 488.00   │┃                                                          ┃
│    58.00  57.90  57.95 | 24,950 | 537.95 537.90 538.00   │┃                                                          ┃
│    53.00  52.90  52.95 | 25,000 | 587.95 587.90 588.00   │┃                                                          ┃
│                                                          │┃                                                          ┃
│   NIFTY26DEC2624500PE  bid 98.90  ask 99.00              │┃                                                          ┃
│   * at the money, NIFTY 24,513.21         OI from 5s ago │┃                                                          ┃
└──────────────────────────────────────────────────────────┘┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛
 PARTLY PLACED  LIVE basket of 2: SELL 65 NFO:NIFTY26DEC2624500CE at market, SELL 65 NFO:NIFTY26DEC2… (esc to dismiss)
 b buy   s sell   enter review all   + add a lot   - less   t buy or sell   h hide   : commands   ? keys   q quit
```

**6 Standing**

```text
  LIVE    broker1   prices live   P&L -164.75 INR                                                          17:17:45 IST
 1 Market    2 Options    3 Portfolio    4 Orders    5 Basket   [6 Standing]   7 Strategies
┏━ Standing orders  2s ago ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓
┃   CONTRACT             KIND    SIDE  QTY         TRIGGER           LIMIT  PRODUCT  STATUS  EXPIRES                   ┃
┃ > ABC                  single  BUY    40        1,400.00        1,401.00  CNC      active  --                        ┃
┃   NIFTY26DEC2624500CE  pair    SELL  130  70.00 | 140.00  69.50 | 139.50  NRML     active  --                        ┃
┃                                                                                                                      ┃
┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛
┌─ Alerts  only while this terminal is open ───────────────────────────────────────────────────────────────────────────┐
│   CONTRACT             WHEN THE PRICE                                NOW  STATE              SENT TO  NOTE           │
│ > NIFTY26DEC2624500CE  moves 5% from 112.55, to 106.92 or 118.18  111.95  rang 24 Dec 17:17  --                      │
│                                                                                                                      │
└──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────┘
 Alert: NFO:NIFTY26DEC2624500CE fell 5% from 112.55, to 106.92. The price was 106.30 at 17:17:35. (esc to dismiss)
 b buy   s sell   m change   x cancel   n new   enter chart   / find   a alert   h hide   : commands   ? keys   q quit
```

**7 Strategies**

```text
  LIVE    broker1   prices live   P&L +54.75 INR                                                           17:17:48 IST
 1 Market    2 Options    3 Portfolio    4 Orders    5 Basket    6 Standing   [7 Strategies]
┏━ Strategies  2s ago ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓┌─ Runs  of Morning straddle  2s ago ──────────────────────┐
┃   NAME              STATE    KIND         LIVE RUNS      ┃│   RUN  MODE     STARTED       ENDED          P&L  REASON │
┃   Breakout          stopped  on a signal  not allowed    ┃│     2  SANDBOX  24 Dec 17:17  running         --         │
┃ > Morning straddle  running  by hand      allowed        ┃│     1  SANDBOX  24 Dec 17:17  24 Dec 17:17  0.00  manual │
┃                                                          ┃│                                                          │
┃                                                          ┃│ 17:17:20 Run started                                     │
┃                                                          ┃│                                                          │
┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛└──────────────────────────────────────────────────────────┘
 Alert: NFO:NIFTY26DEC2624500CE fell 5% from 112.55, to 106.92. The price was 106.30 at 17:17:35. (esc to dismiss)
 b buy   s sell   S start   X stop   / find   a alert   z zoom   h hide   : commands   ? keys   q quit
```

**The ticket and its review** open above any workspace.

```text
┏━ Ticket ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓
┃  LIVE   New BUY order                                                      ┃
┃ NIFTY26DEC2624500CE   NFO   position +130                                  ┃
┃ last 120.90   bid 120.85   ask 120.95                                      ┃
┃ lot 65   tick 0.05   one order takes at most 1,800                         ┃
┃                                                                            ┃
┃   Side         [BUY]  SELL                                                 ┃
┃   Type          MARKET  [LIMIT]  SL   SL-M                                 ┃
┃ > Lots         1   = 65                                                    ┃
┃   Price        115.90                                                      ┃
┃   Product      [NRML]  MIS                                                 ┃
┃   Show only    --   all of the quantity is shown to the market             ┃
┃   Send as      [one order]  in pieces   standing order   basket leg        ┃
┃                                                                            ┃
┗━ enter review   tab next field   right choose   esc close ━━━━━━━━━━━━━━━━━┛
┏━ Review ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓
┃  LIVE   real orders with real money                                        ┃
┃                                                                            ┃
┃ Send this order?                                                           ┃
┃                                                                            ┃
┃  BUY   65  NIFTY26DEC2624500CE                                             ┃
┃        LIMIT at 115.90                                                     ┃
┃        1 lot of 65   NFO   NRML                                            ┃
┃        now 120.75   bid 120.70   ask 120.80                                ┃
┃                                                                            ┃
┃ Buys for   7,533.50 INR                                                    ┃
┃ Margin     1,506.70   available 215,300.50                                 ┃
┃ Charges    about 34.04, estimated from the plan saved in OpenAlgo          ┃
┃                                                                            ┃
┃ enter send, LIVE     esc go back                                           ┃
┗━ esc close ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛
```

**At 80x24**, and whenever the window is below 110 columns or 32 rows, the focused pane
has the whole screen and its border names the others. `tab` goes through them. Tables
drop their least important columns in a fixed order; a number is written in full or
as `#####`, never cut. The exchange goes early, but stays when two rows on screen have the
same contract on different exchanges. In a low pane the first five levels of the depth come
before the figures below them. The review always fits: a basket with more legs than fit scrolls,
and Enter works only after the last leg was on screen. Below 80x24 the screen shows the
mode and asks for a larger window.

```text
  LIVE    broker1   prices live   P&L +675.00 INR                  17:18:19 IST
[1 Market] 2  3  4  5  6  7
┏━ Watchlist  Chart  [Depth]  NFO:NIFTY26DEC2624500CE ━━━━━━━━━━━━━━━━━━━━━━━━━┓
┃            BID QTY               BID |                ASK           ASK QTY  ┃
┃              1,000            116.20 |             116.30             1,000  ┃
┃                                                                              ┃
┃ spread 0.10  total bids 1,000  total asks 1,000                              ┃
┃ open 110.85  high 112.00  low 110.85  close before 110.85                    ┃
┃ volume 318  open interest 65,845                                             ┃
┃                                                                              ┃
┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛
 Alert: NFO:NIFTY26DEC2624500CE fell 5% from 112.55, to 106.92… (esc to dismiss)
 b buy   s sell   / find   a alert   tab pane   h hide   : commands   ? keys
```

### Color themes

`internal/prefs` has the palettes as plain text. A color comes as a pair, for light and for
dark grounds. `internal/look` makes styles of them. The scalper uses both packages, and the
theme that is chosen in one program is the one that the other starts with.

- **The list of themes shows the selected one on the whole screen.** Nothing stores what is
  only looked at: the theme on screen is worked out for each frame, from the open window or
  else from the settings. So the preview ends with the window, however that closes, and only
  `enter` writes to the settings. No key reaches a pane behind the window.
- **Ten themes have a ground of their own**, which is the background of the whole screen.
  The program sets the default background and text color of the terminal and does not paint
  the cells, so that nothing is left unpainted. It does so only when the terminal has
  answered the question for its background and knows 256 colors or more. Anywhere else the
  theme uses its colors for the ground that is there. That is why each has both kinds.
- **The terminal gets its own colors back** at the end, after a signal, after a crash of the
  screen, and when a screen that hangs is ended by force. It goes back to the colors in the
  settings of the terminal. A theme without a ground never touches them. Only a program that
  is killed outright cannot do this, just as it cannot leave the full screen.
- **LIVE, SANDBOX, MODE UNKNOWN and ALARM are not in a palette**, so no theme can change
  them. A ground on which one of the colored blocks would not stand out is refused.
- **Contrast is tested.** Every color of every theme is readable on the usual grounds, on
  its own ground, on the selected row and on the marked one. Gain and loss must differ by
  more than their brightness, also with 256 colors, where the program picks the nearest
  color by how it looks. The nearest one by numbers made some of them the same gray.
- **With 16 colors a theme takes them by name**: green or blue for a gain, red for a loss.
  How they look is the choice of each user, so no contrast can be promised, and a ground
  could hide a word on it. The selected row is therefore drawn in reverse.
- **The trader's own themes** are in the settings file, each with a name and any of the
  colors. The rest comes from a base. What cannot be used is named at the start and in the
  list, and the base takes its place. The text stays in the file word for word, right or
  wrong, and two windows that save do not lose each other's. The limit for a color is lower
  than for the program's own: only what nobody could read is refused.

### What is written when something is missing

- `--` means not known. It is never written as 0.
- `***` means hidden by the privacy switch.
- A price that is no longer live is dimmed and has its age beside it. In a chart its mark
  says OLD in place of LTP.
- The status line says "prices live" only while prices arrive. When none has come for 5
  seconds although a market is open, it says "live prices silent".
- A position whose currency is not known is left out of the P&L in the status line, which
  then ends with "+ 1 not added".
- A section whose last read failed keeps its rows, and its title says why and how old
  they are. An empty table says "no orders today" only after a good answer.
- Amounts in different currencies are never added. The server names no currency for
  funds, so none is shown there.

## Keys

The help, the command menu and the key handling are made from one list in the program,
so they cannot differ. A test fails when two actions in one pane share a key.

| Everywhere | |
|---|---|
| `1` to `7` | workspaces |
| `tab`, `shift+tab` | next pane, pane before |
| `z` | give the pane the whole screen, or put it back |
| `:` or `ctrl+p` | search every command |
| `?` | all keys |
| `/` | find a symbol |
| `h` or `f2` | hide or show private figures; `f2` also works while typing |
| `b`, `s`, `a`, `w` | buy ticket, sell ticket, price alert, watchlist: for the selected symbol |
| `K` | the keyboard scalper with the selected symbol, see [One window trades](#one-window-trades) |
| `r` | read everything on screen again |
| `T` | choose a color theme, shown on the whole screen while its window is open |
| `M` or `f8` | switch the server between live and sandbox, after a window that asks |
| `K` | open the keyboard scalper for the selected symbol |
| `esc` | close what is open, or dismiss the notice |
| `q`, `ctrl+c` | quit; `ctrl+c` works from anywhere |

| Pane | Keys |
|---|---|
| every table | `up` `down` `pgup` `pgdown` `home` `end` move, `enter` selects the symbol for all panes |
| Watchlist | `+` add, `x` remove, `shift+up` `shift+down` move, `o` sort, `[` `]` other list, `n` new list, `e` rename, `X` remove the list |
| Chart | `left` `right` step one candle, `pgup` `pgdown` twenty, `home` oldest, `end` follow the newest, `+` `-` further apart or closer, `i` `I` interval, `v` volume, `n` add an indicator, `x` remove one |
| Chain | `up` `down` strike, `m` back to the money, `left` `right` call or put, `e` `E` expiry, `u` underlying, `[` `]` fewer or more strikes, from 5 on each side to 50 and then all, `g` Greeks or bid and ask, `l` `L` add a leg |
| Positions | `c` close the whole position, in pieces when it is above the freeze limit, `C` close all positions |
| Orders | `m` change, `x` cancel, `X` cancel all open orders, `f` open or all |
| Sent from here | `d` dismiss, `x` send nothing more of a cancel all or a close all |
| Standing orders | `n` new, `m` change, `x` cancel |
| Alerts | `x` remove, `e` arm again, `t` test the messages |
| Basket | `+` `-` lots, `t` buy or sell, `e` change, `n` product, `x` remove, `X` remove all, `enter` review |
| Strategies | `S` start a run, `X` stop it |
| Ticket | `tab` `up` `down` fields, `left` `right` choose, `enter` review |
| Review | `enter` send, `y` accept a warning, `esc` go back to the form |
| Mode of the server | `enter` switch, to live only after `y`, `esc` go back |

The line at the bottom shows the keys that work now, orders first. After a search the
chart has the keyboard, so that `b`, `s` and `a` are about the symbol that was found and
not about a row of a table. A search offers only what fits: a watchlist takes no option
chain, and a chain takes no contract.

The command menu (`:`) finds any action of the panes on screen, any workspace, theme
and setting by the letters of its name in order. An action that is not possible now is
shown dimmed with the reason. It never sends: choosing an order action opens its review.

The mouse selects, focuses and scrolls. A click on a price in the depth, or on the bid or
ask of the selected contract in the chain, opens a ticket at that price. In the review a
click does nothing. A setting in the command menu leaves the mouse to the terminal, so
that text can be selected.

The chain opens with the money in the middle of its pane, and `m` puts it back there. After
the first move the selected strike stays on its line when strikes come or go above or below
it. A click is about the strike that was drawn under the mouse, also when the chain has other
rows by then.

## Where the data comes from

One goroutine in `desk` owns the price connection and all sections of the snapshot.
Requests run in goroutines of their own and hand their answer back to it. It publishes
a finished snapshot that never changes, at most ten times a second; screens draw the
newest one and never wait. A frame that is not needed is not drawn.

Each pane says what it needs for the rows it shows. The shell merges these lists and
passes one to `desk`, which subscribes and reads exactly that. Two seconds after
something left the screen it is unsubscribed. Two things are kept although they may not
be on screen: the prices of waiting alerts (`Needs.Alerts`), which are never cut off by a
long list, and the position book, which also tells the mode.

Rules that come from how the server and its brokers behave:

- **Profit** is the server's own figure, moved on by the difference between the live
  price and the price in the position row, times quantity and multiplier. It is never
  worked out from the average price: the server's figure can hold a realized part, and
  some brokers restate the average overnight. Without a multiplier, or without a price in
  the row, the figure stays as the server sent it and is marked.
- **Order updates** change the order table at once. Many brokers send none, so the book
  is read by a timer as well.
- **Option chain**: a read can take over 20 seconds, because the server may ask the broker
  for each contract. So the first read of an expiry asks for 10 strikes on each side of the
  money, and the next one, right after it, for all the trader wants, up to 50. The title
  says `10 of 50 each side` until then. When the broker refuses the big read, which the
  server can also answer with success and prices of 0, the 10 near the money are read as
  before and the big one is tried again after 5 minutes. When the trader turns through the
  expiries quickly, only the first and the last are read, because the server finishes every
  read that has begun and a close can wait behind it. While a chain is read, `b` and `s`
  open no ticket for the contract of the one before. Between reads, prices are live, and open interest,
  volatility and Greeks are from the last read, with their age. What is at the money
  follows the live price of the instrument the server names as the reference.
- **All strikes** come from three places, because a whole chain is never asked for. Which
  strikes the expiry has, with lot and tick, is one `/search` for the name and the expiry,
  such as `NIFTY29DEC26`, which the server answers from its memory. Greeks and open interest
  are from the chain, up to 50 on each side. The prices of the others, and their open
  interest, are live prices and quotes for the rows on screen only. So beyond 50 strikes from
  the money there are no Greeks: they show `--`, the foot says why, and with Greeks on screen
  the title says `all 214 strikes, Greeks for 50 each side`. A row of the search counts only
  when underlying, expiry and exchange are exactly those asked for. The server sends at most
  500 rows, those that begin with the text first. The title says `maybe not all` when there
  are 500 and no other name follows after them, and when the chain has a contract that the
  list lacks. A small window cuts the end of a title, so a line under the strikes says the
  same: in the color of a warning when some may be missing or there is no list, and always
  while Greeks are on screen. The list is shown once the first read of the chain has ended,
  also when that failed. It is read again after an hour, when the server has a new list of
  contracts, and after a minute when it is empty or lacks a contract.
- **A big chain never comes before an order.** The queue at the broker can be the one that a
  close waits in. So the whole chain is never asked for, and no read above 10 strikes begins
  while `Needs.Closely` is set: during a ticket, a review, and while an order has no answer.
  One that still waits for its turn when that begins does not leave.
  With a setting above 10 that means no read at all, since 10 would take the others off the
  screen. The age in the foot becomes a warning after 2 minutes. When a big read fails,
  those near the money are read as before, and the big one is tried again after 5 minutes,
  or when the trader changes the number. Another number is read once it has stood for a
  second, and after a read that is on its way: the server would finish that one too when it
  is given up, and a close could wait behind both.
- **A row that comes back on screen** can have a price from minutes ago. That price is dimmed,
  has its age, and makes a review warn, until a tick or a quote has confirmed it. The same
  holds for the bid and the ask of a contract that has no last price. A quote that was asked
  for before the row came back does not confirm it: at a slow broker it can be half a minute
  old. Rows of the
  chain are subscribed together once they have stood still for 250 ms, or after a second
  while they keep moving, and never late when they are in a ticket, have an alert, a chart
  or an order book, or are held. Quotes are asked for only for what is on screen at that
  moment, so no row waits for those the trader has scrolled past.
- **Charts** use history once and then build candles from live prices. History is asked for
  up to today, since some brokers leave out the candles of today when the range ends later;
  only for a market that never closes is it a day more. Daily and longer
  intervals are history only. Indicators need whole windows, so 1,000 candles are kept.
  Their formulas are those of the OpenAlgo web chart, so both show the same value.
- **Change in percent** needs yesterday's close, which only a quote has. It is read once
  for each symbol and then every five minutes.
- **Open interest** of 0 means "not sent" at many brokers, and is shown as `--`.

## The request budget

The server allows 10 requests a second for each kind of request by default, does not
tell its limits, and counts every program on this computer together. The broker behind
it often allows less. So all reads share one budget: five a second, with a burst of
eight when a workspace opens. Within it, reads about the account come first, then the
screen, then history and chains, at most two at a time, and last what is only nice to
have, such as the details of a long list, one a second.

| Read | Every | Only while |
|---|---|---|
| positions, and with them the mode | 3 s, or 1 s during a ticket, a review, a cancel all, a close all or an open question | always |
| orders | 3 s, or 2 s while a cancel all runs and 1 s after its last answer; a close all asks when it needs one | on screen, one of these runs, or a notice says that some are left after a close |
| trades | 5 s | on screen; a close all asks when an order does not say how much of it was filled |
| funds | 10 s | on screen |
| standing orders | 15 s | on screen, or a notice says that some are left after a close |
| holdings | 60 s | on screen |
| strategies and their runs | 5 s | on screen |
| option chain | 10 s, or five times its last duration; after the first 10 strikes of an expiry the rest at once | on screen, and above 10 strikes on each side only without a ticket or an open question |
| list of all strikes | 1 hour for each expiry | all strikes are wanted |
| history for each chart | 30 s | on screen |
| quotes for prices that stopped, or that nothing has confirmed yet | 2 s, up to 50 in one request | needed, and on screen |
| margin and charges | once for each review | a review is open |

Once a workspace is filled, all together stays below two requests a second. An order never
waits for the budget. After "too many requests" the read that was refused waits 5 seconds,
then 10, up to a minute. The others of its kind pause for at most 3 seconds, because an
order needs a mode from the last seconds, and the status line says that figures are older
than usual. A key press only
sends a request when nothing else can answer it: a search, a review, or `r`.

## Order safety

1. **Nothing without a review.** Placing, changing, cancelling, closing, a basket, a
   split, a standing order, and starting or stopping a strategy all go through the same
   review in `ticket`. It shows the block with the mode, the exact order, value, margin,
   charges and warnings.
2. **What was reviewed is what is sent.** The request is copied when the review begins
   and cannot be changed. Only cost and warnings arrive later.
3. **One Enter sends at most one request, once.** No request is ever repeated, by any
   part of the program. Cancelling all open orders and closing all positions are the two
   exceptions to the first half: there one Enter sends at most one cancel for each order and
   at most one close for each position that the review has listed.
4. **Enter has to be deliberate.** It does nothing in the first 300 ms, and again for
   300 ms after a new warning appears. For cancelling or closing all it is 1.5 seconds. A held key, a
   key that arrives together with others, and pasted text never confirm. Many terminals do
   not say whether a key is held. There a second Enter confirms only after a pause of 2
   seconds, or after another key, because a slow repeat looks the same; the screen says so.
   The shell checks this, and `ticket` checks the time again on its own.
5. **The mode is part of the review.** If the server changes its mode, or stops
   answering for 5 seconds, the review can no longer be confirmed, even if the mode comes
   back. Should an order still land in the other mode, that is an alarm that stays.
6. **Unknown is said as unknown.** A timeout, a server error, or a success without an
   order number may still be a real order. The order book is then searched: every 2
   seconds for 2 minutes after a request without a reply, and after an error reply until
   three good reads over 10 seconds do not have it. An order found this way is called
   "looks like this one", since another program could have placed it, and stays unknown.
   Brokers list a standing order with another limit than the one that was sent, or a pair as
   two, so there the contract, the side, the quantity and one trigger count. While the list
   has any other new one on that side, it is not said that nothing was placed. A new order for the
   same contract and side then needs an extra key, because it could double the first.
7. **An order that waits for approval** in OpenAlgo is shown as not placed, with a line
   that it may be placed later and cannot be withdrawn from here. In that setting the
   server refuses changes and cancels, and the terminal shows its reason.

**The cost can be missing, and the order can still go.** Margin and charges are not
available for every broker. After 3 seconds, or an error, the review says that the cost
is not known and Enter works. Nobody should be kept in a position by an estimate. The
server asks the live broker for margin in sandbox mode too, and works out charges from a
plan saved in OpenAlgo; both are said in the review.

**The ticket keeps the product of the row.** `b` or `s` on a position, holding, order,
trade, standing order or leg opens the ticket in the product of that row, and otherwise in
the usual one of the exchange. When the exchange does not list the product of the row, none
is chosen and the trader has to. The ticket names what is held in other products, and the
review warns when an order would leave that as it is and open a second position.

**A quantity means what it meant when it was typed.** One that was typed before the lot
size was known stays in units, and the lots are shown beside it. An index cannot be traded,
so no ticket opens for it.

**Pasted numbers** are taken as a whole or not at all, and the ticket says why. `1,500.50`
is fine; `-5`, `1e5` and `1.500,50` are refused, since leaving out what does not fit would
make another number of them. Should the end of a paste get lost, `esc` or `ctrl+c` ends it
after a second without input, and nothing is pasted.

**Baskets and multi-leg options** go out as one basket request that names exact
contracts. The server also has a call that picks strikes by itself at the moment of
sending. It is not used, because the review could then not show what is bought. The
server sends buys first, but up to ten at a time, so a leg can fail while others are
placed; the review says so, the result is PARTLY PLACED, and it is shown leg by leg with
the reason. Many reasons come only with the order updates, and are kept from there. A basket has at most 20
legs and names no contract twice, because the reply could not be told apart. For the same
reason a leg is refused when another exchange's contract of that symbol is in the basket:
it never takes its place. A basket that
was sent stays on screen but cannot be sent again, whatever became of its report. The next
leg starts a new one.

**A split** has at most 20 pieces and whole quantities only. The ticket offers it at any
quantity, and refuses a single order above the freeze limit.

**A change** keeps contract, side and product. The quantity cannot be changed once part
of the order is filled, since brokers disagree on what it then means. It is judged by an
order book that was read during the review: without one the quantity cannot be changed, and
another price gets a warning. The review says how much is filled already, and that value and
cost are those of the whole order. The order book does
not report a hidden quantity, so a change shows all of it, and the review says that. It
also rounds prices to two decimals. When the tick of a contract is finer than that, or not
known, prices from the order book are marked with `~`, and the form for a change leaves them
empty: sending the rounded one back would move the order. A change sends every value again,
so it is refused when the type, the quantity or a price of the order is no longer what the
trader opened: the review says what it was and what it is now, and the trader opens it
again. The same holds for a standing order, whose list has to be read during the review.

**A stop with a limit** (`SL`) whose limit is below the trigger of a BUY or above that of a
SELL needs an extra key. It can be meant, but when the trigger is reached the price is
already beyond such a limit, so the order waits and protects nothing.

**Closing** a position uses the server's own full close, which reads the position and
sends its opposite. A prepared opposite order could open a new position if the old one
were gone by then. Only a position above the freeze limit is closed with a prepared order
in pieces, because the server would send it as one; the position is read once more
directly before it is sent, and the order is not sent if it has changed. After a close, the
next one waits until the position book shows what the last one did, or until the order book
explains why the size is the same again. If neither comes, the review says so and names the
order to send from the ticket instead. Orders and
standing orders for the same contract that are still open afterwards can open a new
position. A notice then says how many there are and which keys show them. It stays until
it is dismissed or none is left. Nothing is cancelled by itself: each cancel is a decision
of the trader with a review. Closing all positions is one that says so: it cancels the
orders on each position first.

**Cancelling all open orders** (`X` in Orders) is one review for up to 50 orders. The call of
the server for this is not used: it also cancels what came after the review, and some brokers
answer success when a part failed. So each order gets one ordinary cancel by its number.

- **The list is made once**, from an order book that was asked for after the key was pressed,
  and nothing is added to it afterwards. Orders that come later are counted in a warning. One
  that ends meanwhile stays in the list and is told as ended. An empty order book is not
  believed when orders were open a moment ago, because many brokers answer that when the read
  has failed.
- **What reduces a position comes last**, so that the stops are what is left if it ends in
  the middle. When the positions are not known, every stop counts as one of these. The review
  names the stops of open positions, and that needs `y`. It also says when strategies are
  running, how many standing orders stay, and which of these could not be read.
- **Enter works after 1.5 seconds and after every order was on screen**, and the question has
  the word ALL and the number in it. `X` is one shift away from `x`, so the habit of `x` and
  Enter must not cancel everything.
- **One cancel after the other**, at least 250 ms apart, and 1 second once the server has
  refused one. One that has no answer after 3 seconds does not hold back the next, but there
  are never more than three of these. The rest is not sent after three refusals in a row, 90
  seconds after Enter, when the mode changes or is not known, after `x` in "Sent from here", and
  when the program ends.
- **The order book decides what became of each order**, not the answer to the cancel. It is
  read while this goes on, and for at most 10 seconds after the last answer. An order that was
  filled before its cancel is always told, and so is one that is still open. A book that is more
  than 5 seconds old does not show that an order is still open: its cancel may have arrived
  since. What nobody knows is UNKNOWN, and stays in the journal like any cancel without a
  certain answer.
- **It is one report and one notice**, which change in place. It never goes on by itself after a
  restart, and then its notice comes before that of a single cancel that was sent for it. Until it is over there is no second one, no switch of the mode and no way to the
  scalper. Quitting says how many will not be sent.
- **`Needs.Closely` is set** during the review and until it is over, and has to stay so. It is the
  sign for heavy reads, such as a wide option chain, to keep out of the way of the cancels.

**Closing all positions** (`C` in Positions) is one review for up to 25 positions. The call of
the server for this is not used either: it leaves the orders on each position open, and some
brokers answer success when a part failed. The rules of cancelling all hold here too: one list,
a question with the number in it, 1.5 seconds, everything on screen before Enter, one report
and one notice, nothing after a restart. What is different:

- **The order book is read before the position book** for the list, so that a fill between the
  two makes the program wait and not send too much. An empty position book is not believed when
  positions were open a moment ago.
- **Short positions come first**, so that no hedge is sold while the option that it covers is
  still open. Among those of one side, the ones without orders of their own come first: they
  show whether the market takes a close at all, before a stop is given up.
- **Some positions stay as they are**, with their orders, and the review lists each with the
  reason: its market is closed; it is above the freeze limit; it has a standing order; an earlier
  order from here on it is not over; it is a coin, whose close sells the whole balance; it was
  sold from the holdings, and closing would buy it back; it has open orders, and its details are
  not known; an order was added since. `c` still closes one by itself where that is possible.
  When a position moves to this list or back, or turns around, that line has to be on screen
  again before Enter works.
- **One position after the other, and one that has begun is finished**, also when the program
  ends. First its orders are cancelled, each one when the order before is known to have ended,
  and the stops last. The close leaves when the order book shows that all of them have ended.
  When one of them was filled, it also waits until the position book shows that, and 1.1 seconds
  more, because the server works out the close from a book that can be a second older. Two closes
  are at least 600 ms apart.
- **An order that cannot be cancelled keeps its position open**, and the orders after it are not
  touched. The close would leave a stop that opens a new position. The line says so. It says that
  the stop is still there only when nothing was done to it, when OpenAlgo has refused to cancel
  it, or when an order book from the last 5 seconds shows it. Such a line is looked at once more when the run is over. With two stops it
  has kept its stop only when both are there. When one is gone, the line says that only a part of
  its stops is left.
- **When every cancel was accepted and no order book has shown the order for some seconds, the
  close leaves all the same**, 10 seconds after the cancel. The stop is most probably gone then,
  and a position without one is the greater risk. The server works out the size from its own
  position book. If the order was filled at the same moment, the report says that the position has
  to be looked at.
- **An outage after a cancel does not keep the close back.** The desk does not know the mode after
  6 seconds without an answer, and counts that as a change. The close of a position whose orders
  were cancelled does not go by this count: it waits until the server names its mode, for at most
  30 seconds after the last cancel, and leaves when that is still the mode of the run. In the other
  mode it is never sent. The books of that position are waited for just as long, so that what they
  say after the outage still decides. No single read is waited for longer than 5 seconds, because
  one that hangs may never be answered although the next one is. It goes on for 10 seconds, and a
  late answer still counts: a slow broker is no outage. When the close itself gets no
  connection, nothing has reached OpenAlgo, so it leaves again every second within the same time,
  600 ms or more after any other close. OpenAlgo can have started again in the other mode
  meanwhile, so before each of these attempts it has to name its mode anew. The alarm about the
  stop is there from the first attempt on, and no other position gives up its stop until then.
  When it got a connection and no answer, it may have arrived: it is not repeated, and the line is
  UNKNOWN. Positions that have not begun are not sent after such an
  outage.
- **The alarm tells "takes no connection" from "no answer yet".** An attempt that is not back
  after half a second has got a connection, so OpenAlgo may have the close already. From then on
  the alarm says `MAY BE OPEN WITHOUT ITS STOP`, that there is no answer yet, and to look at the
  position before closing it by hand: a second close would open a new position. The next position
  waits for this one 6 seconds at most, as for any other close.
- **After a part of an order was filled, a slow order book gets more time.** The first one can show
  only the fill, and the next one the end of the order. It is waited for before the position is
  given up.
- **Many brokers do not say how much of a cancelled order was filled.** The trade book says it. It
  is read once for the list, before the position book, and once when the order has ended. When it
  cannot be read, or is empty, the position book has to show the same size twice, at least 1.1
  seconds apart.
- **Time is measured by the clock on the wall and by the one that only runs**, and the longer time
  counts: the first can be set back, and the second stands still while the computer sleeps.
- **A refused close stops the positions on the same exchange and product that have orders of
  their own**: they keep them. A position with orders waits up to 5 seconds for the close before
  it on the same exchange and product. The rest is not sent for the same reasons as with
  cancelling all, and when a close waits for approval.
- **A position that is left without its stop is an alarm.** Its notice comes before all others,
  each one is named, and the report says why. It stays until it is dismissed, and comes back when
  another position loses its stop. It goes along to the
  scalper and back, and is printed when the program has ended meanwhile. When nobody knows
  whether the stop is gone, it says that it may be.
- **Only the position book says that a position is closed.** The size of a close can be wrong,
  since the server works it out from a book that can be old. So the position book is read 1.1
  seconds or more after the close has filled, and until then the line is being checked. It is
  closed when that book shows nothing. An empty book, or one that shows nothing although the fills
  do not add up to that, has to say it twice. An empty book does not count at all while another
  position of the list is open, or after a size that is no part of what was held. After any other
  size it counts when nothing else was seen for 5 seconds. A size that cannot be from before the
  close and is there twice is told as open, with the size. Any other size after 10 seconds, or no
  book at all, is UNKNOWN. The next position does not wait for this. When the run is over the line can still
  turn to closed, and to nothing else.

**Standing orders with two triggers** need an extra key in live mode. Depending on the
broker, they open a position at once, or leave the second side in place after the first
has traded, and the server does not say which. When a broker has no standing orders, the
pane says so and is not asked again. The server takes one side, quantity, product and price
type for both triggers. A pair whose sides differ is therefore shown with both and cannot be
changed from here, only cancelled.

**A standing order at the market** needs an extra key in both modes: some brokers turn it
into a limit order near the price of now, so a stop may not trade when its trigger is
reached. The review promises no price for it and names LIMIT as the way to set the limit
oneself.

**A strategy run has its own mode**, chosen at its start, whatever the mode of the server.
Its review therefore shows the block of the run. There is no default, a live run needs an
extra key, and stopping one says that every open leg is closed at the market.

**Switching between live and sandbox** is the second thing that changes something at the
server. Its rules are in [the design of the switch](2026-12-24-mode-switch-design.md).
`ticket` makes the one request and refuses every order meanwhile, `desk` names no mode
until the server has confirmed it, and the window in `terminal` is held to the same rules
for its keys as the review.

## The privacy switch

`h` or `f2` hides funds, profits, quantities held, prices paid, order numbers, the broker,
and every text that came from the server, since a refusal can contain any of these.

Panels are not asked to be careful. While the switch is on, the shell gives them a copy
of the snapshot in which these fields are empty, so there is nothing to show. Two tests
guard this: one fails when a field is added to the snapshot and nobody has said whether
it is private, and one draws every panel from a sample full of marked figures and
searches the text for them.

The review is the one exception. It shows the new order with its quantity, value and
margin, because no order may be sent unseen. It leaves out the money available and the
size of a position that is being closed. A basket shows its quantities, prices and value
until it is sent; from then on they are what the account holds, and are hidden. The
question before quitting names no order. The switch is saved, so a restart during a
recording does not show what was hidden, and when the settings cannot be read the figures
are hidden until the trader shows them. That a file was lost is said with the switch on
too, without the reason. The window title never holds a figure.

## Alerts

An alert rings when the last price is at or beyond its level, once, with a sound and a
notice that stays until it is dismissed. It sees every price from the connection, not
only those drawn. An alert that had no price for 90 seconds while its market is open is
marked, because it cannot ring. It works only while the terminal is open, and the pane
says so. While the scalper is open the terminal is not, so no alert rings. The form begins empty each time, and the confirmation names the level.

An alert can also go out through telegram, whatsapp, slack or discord, using what is set
up in OpenAlgo. The message has the symbol, the level, the price and the trader's note,
and nothing about the account. Telegram needs the OpenAlgo user name, which is asked for
once. Each message is sent once; a failure is shown at the alert with the server's reason.

## Files on disk

| File in the configuration folder | Content |
|---|---|
| `terminal/prefs.json` | watchlists, theme, the trader's own themes, workspace, chart and chain settings with the chosen expiry, privacy switch |
| `terminal/alerts.json` | alerts |
| `terminal/<account>-orders.json` | requests without a certain outcome, and how far a cancel all or a close all is that is not over |
| `terminal/tui.log` | problems, without the API key; of a failed read only the kind and the HTTP status, since the text of the server can hold figures; a new one starts at 10 MB |
| `scalp/<account>.lock` | the lock shared with the scalper |

Files are readable by the user only and are written to a temporary file that is then
renamed. A file that cannot be read is moved aside and named on screen, and the terminal
starts with defaults and hidden figures. An expiry that has passed gives way to the nearest one. `<account>` is the short hash that `internal/store` already uses.
Preferences and alerts do not depend on it, so that a new API key does not lose them. A
request is written down before it leaves. If that fails or takes longer than a second, a
new order or a change is not sent and the report says why: it must not leave at a price
that nobody has seen. What only takes away an order or a position still goes, so a cancel,
a close, its pieces and the stop of a strategy run, because a position that nobody can
close is the greater risk. Once a write has taken that long, these do not wait for the
next one either, so that a slow disk does not hold back each cancel of a cancel all. The
screen then says that an order without an answer would be forgotten if the program ended.
Nothing leaves later than 5 seconds after `enter`.

## One window trades

The scalper already holds a lock for each account, so that two windows on one computer do
not trade against each other. The terminal takes the same lock with `store.Open` in the
scalper's folder. Whoever starts first holds it; the operating system frees it when that
program ends, even after a crash.

A terminal without the lock shows everything, says who holds it, and blocks every review.
It rings alerts on its own screen but does not send their messages, which would otherwise
arrive twice. The terminal reads the scalper's saved state but never writes it. If it
holds stops, a notice at the start says that they do not run while the scalper is closed.
The web page and other computers are outside this lock.

## The way to the scalper

`K`, and "Keyboard scalper" in the command menu, close the terminal and open the scalper in
the same process. `q` in the scalper brings the terminal back.

They are two programs, one after the other, and never both at once. The scalper sends an
order for one key press, and the terminal reviews each one. In one screen the trader would
have to know which rule holds at the moment, and two parts of one program would trade the
same account. So each of them ends completely, with its goroutines, its price connection, its
files and the lock, before the other begins. If another window takes the lock in between, the
one that begins only watches.

**What is handed over** is the selected symbol with its exchange, never one that was guessed.
A contract of an option chain opens the chain of its underlying at that expiry, and so do the
panes of a chain in which no contract is selected. A future, a share or a coin opens as it is.
An index cannot be traded: for that, and when nothing is selected, the scalper opens its last
symbol and says why. Lots and stops are those the scalper has saved, and so is the product
where the exchange has it. Scalping is off, as at each start of the scalper. The keys that
close and cancel, `x`, `h`, F6 and F7, work there all the same and without a review, while `h`
hides the figures in the terminal. The first message of the scalper says so.

**Before it closes** the terminal asks for one Enter if something stops meanwhile: alerts
that are on do not ring, and an order without a certain outcome is not looked for until the
terminal is back. The message of an alert that is on its way is cut off. It also asks while
the figures are hidden, because the scalper has no such switch. While an order is on its
way, a cancel all or a close all is not over, or the server is changing its mode, the scalper
does not open, because the answer has to be seen. Without any of these it opens at once.

**Keys that were meant for the other program do nothing.** What is typed between the two
screens is not shown and is thrown away, and only Ctrl+C is a signal there. For one second
after a change no key counts, and a key that was held down over the change counts again only
after a pause: two seconds for the key that closed the program before, half a second for any
other. Where the terminal window reports held keys, a new press counts at once after the
first second. Ctrl+C always works, and Esc always turns scalping off.

**When the terminal comes back** it has the workspace, the panes with their selected rows,
the basket, the symbol, the chain and the privacy switch as they were, whatever another
window has changed in the settings. What the scalper has to say at its end becomes notices:
first a stop that does not run any more, then what else is open or not finished. While
figures are hidden these notices have no quantities. Reports of the terminal that nothing
else remembers, such as an order that waits for approval or a change of the mode that can
still happen, come back as notices that begin with "Earlier". Each of the two looks for its
own lost orders by what they look like, so it is told which orders the other has placed:
none of those is one of them. Settings or alerts that could not be saved are told as well,
and do not keep the scalper closed. The notice about saved stops appears as at every start.
If the scalper did not start or has failed, the first notice says why. If no terminal can
open any more, all of this is printed to the window.

**The terminal does not come back** after Ctrl+C in the scalper, a signal, a closed window, or
when the engine of the scalper may still be at work. The scalper then ends with the same care
for orders and stops as when it was started by itself.

## When something changes

| What happens | What the terminal does |
|---|---|
| the server does not answer | figures stay with their age; after 6 seconds the mode is unknown and nothing can be sent |
| it answers with errors only, or something in front of it does | the same; a page that is not from OpenAlgo is no answer |
| it answers again | everything on screen is read again; reviews from before stay invalid |
| the API key is refused, or the broker is logged out | the status line says so with the server's reason; it is tried again after 10 seconds, then more and more slowly up to every 5 minutes, because the server can shut out an address that sends too many wrong keys |
| live prices stop | after 5 seconds prices are dimmed and read as quotes; the connection is tried again with growing pauses |
| the mode changes | the block changes, the books of the other mode are dropped at once, an open review ends with the reason |
| an exchange closes | prices are not called stale; reviews warn |
| the clock of the computer is set back | everything is forgotten and read again, and an open review ends |
| the computer slept | the price connection is opened again, and nothing that was pressed before counts |
| a panel fails | its pane says so; the others go on, and orders are not affected |
| the scalper opens | everything of the terminal ends first, and begins anew when it comes back |
| the window is closed | requests on their way get their answer and are written down before the program ends; a cancel all sends nothing more, a close all finishes the position that has begun, and what became of them is printed |
| the program ends or the server is gone while a theme is only looked at | the one in use stays |
| quit with an open question | it asks first, and names the orders, or says how many a cancel all or a close all will not send |

## Testing

- Tests come first. Arithmetic and rules are tested with tables; time with
  `testing/synctest`; everything with goroutines under the race detector.
- Indicators are checked against values worked out by hand from the stated formulas.
- `desk` and `ticket` run against the server in memory (`internal/fakeoa`), which gets the
  missing calls in new files. Each of its faults is tried on each kind of order. The test
  counts the requests: one confirmation, at most one, for a cancel all at most one for
  each order, and for a close all at most one more for each position. Random books, faults, late
  fills and lost answers are compared with the true account: no position may grow, one that is
  called closed holds nothing, no stop is cancelled before its target has ended, nothing outside
  the review may be touched, and a position that is left without its stop is named.
- One test runs a busy session for ten minutes of simulated time and checks that no
  second had more reads than the budget.
- Every panel is drawn in several sizes, with and without data, and must fill its
  rectangle exactly. Finished screens are compared with saved ones, with and without color.
- A frame of 200x60 is drawn in under 5 ms.
- No test uses the network, a real server or the real home folder.

## Decisions

1. The cost may be missing when an order is sent, after 3 seconds and with a clear line.
2. Multi-leg options name exact contracts; the server never picks the strike.
3. Two-trigger standing orders and live strategy runs need an extra key.
4. A basket has at most 20 legs, a split at most 20 pieces.
5. A click never confirms, even inside the review.
6. The review shows the new order while the privacy switch is on.
7. Only one window for each account can trade, and the scalper counts as one.
8. Watchlists start empty, since no symbol exists on every server.
9. The quantity of a partly filled order cannot be changed; cancel and place again.
10. All open orders can be cancelled at once, from a review that lists each of them, with one
    request for each. The server's own call is not used: it also acts on what was not in the
    review, and some brokers answer success when a part failed. All positions can be closed in
    the same way. Each keeps its stop until its own turn, and what cannot be closed safely
    together with others stays as it is and is listed.
11. Alerts work only while the terminal is open. A message is not sent twice.
12. Open interest and Greeks are as old as the last chain read, and say so. They can be
    minutes old while a ticket is open, because an order goes before a big read. Beyond 50
    strikes from the money there are no Greeks, and open interest is that of the last quote.
13. Where the terminal does not report held keys, a second Enter needs a pause of 2 seconds.
14. A price that OpenAlgo rounded is never sent back; the trader types it again.
15. Orders that are left after a close are named, and never cancelled by the program itself.
    Closing all positions cancels the orders on them first, and its review lists each.
16. A theme can change the background of the terminal window, but only when the trader has
    chosen it. The one at the first start leaves the window as it is.
17. The scalper is a program of its own that the terminal opens and that comes back to it. It
    is no workspace, because its keys send orders without a review.
