# Switching between live and sandbox

The trader can switch the server between LIVE and SANDBOX from `openalgo tui` and
from `openalgo scalp`. The command line has the same thing as `openalgo analyzer toggle`.

## What the switch is

The mode belongs to the server, not to this program. One switch changes it for
everything that uses the server: strategies, webhooks, other windows, scripts.

| | going to sandbox | going to live |
|---|---|---|
| new orders of every program | simulated | real, with real money |
| what is open in the mode that is left | stays at the broker, not watched here | stays in the sandbox; its open orders may not fill and its positions may not be squared off while the server is live |
| what the screen shows | the sandbox account | the broker account |

A strategy that is already running keeps the mode it was started with.

## Key and window

- `M` (shift and m) or `f8`, in both programs, and "Switch to sandbox" or "Switch to live"
  in the command menu of the terminal. The key only opens a window. It changes nothing by itself.
- The window names the mode now and the mode after in the same blocks and words as the
  status line, readable without colour, and says in plain words:
  - that it is for the whole server;
  - what stays open in the mode that is left: positions, open orders, standing orders,
    and for the scalper its stops. Unknown or old figures are called unknown. With the
    privacy switch on, the numbers are hidden and the sentence stays.
- To sandbox: `enter` switches.
- To live: `y`, then `enter`. The line for enter appears only after `y`.
- `esc` closes and changes nothing.
- The confirming keys follow the rules of the order review: a single deliberate press,
  not in the first moment after the window opened or its content changed, not held or
  repeated, not together with other keys, not pasted, not by mouse, not from the menu.
  Where the terminal does not report held keys, the same key counts again only after two
  seconds or after another key, and the screen says so. `enter` after `y` counts at once.
- When the mode changes while the window is open, or becomes unknown, the window ends with
  the reason. It never turns into a question about the opposite switch.
- Scalper: every key and question about something open carries the mode the trader saw,
  F6 and F7 as well. When the server is in the other mode by then, nothing is done, with a
  word. The same contract can be open in both.

## When it is refused

The window says why, and offers no confirming key:

- the mode of the server is unknown, or older than a few seconds. After 6 seconds it is
  unknown. One that seems to be from later than now, because the clock of the computer was
  set back, counts as old;
- an order, change or cancel of this program is on its way;
- another terminal trades this account (it may run stops), so this one only watches;
- a switch is already running;
- scalper: scalping is on. Say "press esc first". The switch never doubles as "off";
- scalper, leaving LIVE: this program still has a position of its own with a stop that it
  runs, an order of its own still open, or an exit without a certain outcome. A stop is
  frozen while the server is in the other mode, so the position would be without one. Say
  which contract, and that f6 closes it.

Only a warning, not a refusal:

- terminal: orders of this program without a certain outcome. Name them. They belong to the
  mode that is left;
- scalper, leaving SANDBOX with sandbox positions: they stay, and their stops wait until the
  server is back in sandbox mode.

## The request

- `POST /analyzer/toggle` with `mode` true for sandbox and false for live. It sets the mode,
  it does not flip it. One attempt, never repeated by the program or its HTTP client.
- The server may wait up to 30 seconds for another change, so wait up to 40 seconds.
- From the moment of sending until the mode is confirmed, the program sends nothing that
  changes something: no order, no change, no cancel, no strategy start. The status line says
  SWITCHING, neither LIVE nor SANDBOX.
- The mode is believed only from the server's own status call (`/analyzer`) made after the
  reply, also after success.

| reply | what the program does |
|---|---|
| success | asks for the mode, then says LIVE or SANDBOX |
| 403, the account needs approval for orders | nothing changed. Shows the server's text: switch it in the top bar of OpenAlgo in the browser |
| 403, "Invalid openalgo apikey" | nothing changed. Says that the key is wrong or the broker login has ended, since the server uses these words for both |
| 409, another change is running | asks for the mode, says that another change was running |
| 503, 429, 400 | nothing changed. Shows the server's text |
| 500, no answer, lost reply, anything else | not certain, the server may have switched or may still do so. Asks for the mode and shows what it says, with that warning. Nothing can be sent until the same mode was read twice, at least 5 seconds apart |

A request that surely never left the machine changed nothing, and is called so.

The clock of the computer does not matter for this. When it is set back meanwhile, the
switch goes on, the screen still says SWITCHING, and the mode is asked for anew. The 5
seconds are measured without that clock.

A small correction of the clock does not matter for the mode either. Which of two answers is
the newer one, and how old the mode is, go by the time that the program has been running:
otherwise a mode could stay on screen, and be good for an order, for longer than 6 seconds.

## An order whose outcome is not known

Somebody else can change the mode while an order is on its way, and the answer can be lost
at the same moment. The order can then be in the other account, and the books of its own one
say nothing about that. So when the server was seen in the other mode before the outcome was
known:

- the report begins with "It may be a real order in LIVE", or the same for SANDBOX. That is
  shown with hidden figures too, before the program ends, and after the next start.
- the order is never called "most probably not placed".

## After the switch

- Scalping is off and must be turned on again by the trader.
- An open ticket or review ends. A basket that was not sent stays, and must be reviewed again.
- Everything that was read in the other mode is dropped at once and read again. No figure of
  the other account is ever shown under the new name.
- Orders that were left open after a close are named with the mode they are in. No key is
  offered for them, since the panes show the other account.
- Price alerts and watchlists do not depend on the mode and go on.
- One notice: "The server is now LIVE. Orders are real." or "The server is now in SANDBOX.
  Orders are simulated."
- The program never switches the mode by itself, not at the start, not at the end, not by a
  flag or a saved setting.
