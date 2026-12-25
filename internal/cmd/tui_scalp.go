package cmd

import (
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/engine"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/store"
	"github.com/marketcalls/openalgo-cli/internal/terminal"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"golang.org/x/term"
)

// This file has what lies between the trading terminal and the scalper when openalgo tui
// changes from one to the other.

// scalpSelected says what the scalper opens for what was selected in the terminal, and
// tells the trader when that is something else. Without a symbol it opens its last one.
// The exchange is always that of the selection. Lots and stops stay those that the
// scalper has saved, and so does the product where the exchange has it.
func scalpSelected(left terminal.Leaving, last store.Choice) (start engine.Start, note string) {
	ref, expiry := left.Symbol, left.Expiry
	exchange := market.Lookup(ref.Exchange)
	contract, dated := market.ParseContract(ref.Symbol)
	switch {
	case ref.Symbol == "" || ref.Exchange == "":
		note = "Nothing was selected in the terminal"
	case exchange.Trading == market.No:
		note = ref.Symbol + " is an index and cannot be traded"
	case dated && contract.Kind == market.KindOption: // the scalper has the whole chain
		ref.Symbol, expiry = contract.Underlying, contract.Expiry
	}
	if note != "" {
		if last.Symbol == "" {
			return engine.Start{}, note + ". Search for a symbol with /."
		}
		return engine.Start{}, note + ", so this is the last symbol of the scalper."
	}
	start = engine.Start{Symbol: ref.Symbol, Exchange: ref.Exchange, Expiry: expiry}
	if last.Exchange == ref.Exchange || exchange.Known && slices.Contains(exchange.Products, last.Product) {
		start.Product = last.Product
	}
	return start, ""
}

// setApart tells the scalper which orders are of the terminal. It looks for its own orders
// without a certain outcome by what they look like, and would otherwise take one of those
// for them: it would then give it a stop, and F7 would cancel it.
func setApart(state store.Store, placed map[trade.Mode][]string, log *slog.Logger) {
	if state.HeldBy() != nil {
		return
	}
	for mode, ids := range placed {
		saved, err := state.Load(mode)
		if err != nil {
			continue // the engine says so
		}
		sought := false
		for i := range saved.Orders {
			if order := &saved.Orders[i]; order.OrderID == "" {
				order.SeenIDs, sought = slices.Concat(order.SeenIDs, ids), true
			}
		}
		if !sought {
			continue
		}
		if err := state.Save(saved); err != nil {
			log.Warn("the orders of the terminal could not be written down", "mode", mode, "error", err)
		}
	}
}

// openState opens the saved stops and the lock of the account. Right after the other
// screen of this program has closed, the system can need a moment to free the lock.
func openState(dir string) (store.Store, error) {
	account := store.AccountID(cfg.Host, cfg.APIKey)
	for try := 0; ; try++ {
		state, err := store.Open(dir, account)
		if err != nil {
			return nil, err //nolint:wrapcheck // the caller says what it was for
		}
		if held := state.HeldBy(); held == nil || held.PID != os.Getpid() || try == 10 {
			return state, nil
		}
		_ = state.Close()
		time.Sleep(50 * time.Millisecond)
	}
}

// pause is the terminal device while neither screen has it. What is typed then is for
// neither of them: it is not shown, and it is gone when the pause ends. Ctrl+C stays a
// signal. A nil pause does nothing.
type pause struct {
	file   *os.File
	mu     sync.Mutex
	was    *term.State // nil while a screen has the device
	closed bool
}

func (p *pause) begin() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.was != nil || p.closed {
		return
	}
	fd := int(p.file.Fd())
	was, err := term.GetState(fd)
	if err != nil {
		return // the window is gone
	}
	p.was = was
	_ = quietInput(fd)
}

func (p *pause) end() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.restore()
}

// close ends the pause, and there is no other one after it: the program ends.
func (p *pause) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.restore()
}

func (p *pause) restore() {
	if p.was == nil {
		return
	}
	fd := int(p.file.Fd())
	_ = dropInput(fd)
	_ = term.Restore(fd, p.was)
	p.was = nil
}
