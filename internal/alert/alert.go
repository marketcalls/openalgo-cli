// Package alert watches prices for the trader. An alert rings when the last price
// reaches its level, once or again and again, on screen and, when asked for,
// through a messaging service that is set up in OpenAlgo.
//
// It gets every price from desk.Config.OnPrice, keeps the alerts in one file, and
// sends messages through trade.Notifier. It may not send an order or cause one:
// alerts tell, they never trade. It runs only while the terminal is open, and the
// alert panel says so with OnlyWhileOpen.
//
// Only a live price can ring. These do not count:
//
//   - a price that is not above zero, that is older than desk.StaleAfter, or that
//     arrived before one that is known already;
//   - the first price of an instrument after the start or after a time without any
//     prices. Many brokers begin with an old price, or with the close of the day
//     before. It counts when no other price follows for a moment. The same price once
//     more says nothing: many servers send each one at two subscription levels;
//   - a price that does not change while the exchange is known to be closed.
//
// Two terminals may be open at once and share the file. Each one rings on its own
// screen, and only the one that holds the account sends messages.
package alert

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/desk"
	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/trade"
	"github.com/shopspring/decimal"
)

// Alerts is what the terminal may do. Open makes one. All methods are safe to call
// from any goroutine, and none but Run waits for the disk or the network.
type Alerts interface {
	// Run saves changes and delivers messages until ctx ends. It then saves once
	// more and drops messages that have not been sent. Call it once, in its own
	// goroutine.
	Run(ctx context.Context) error
	// Snapshot returns the newest state. It is never nil.
	Snapshot() *Snapshot
	// Listen is like desk.Desk.Listen.
	Listen() (changed <-chan struct{}, stop func())

	// Price takes one last price, in the order they arrive, from the price connection
	// and from quotes. It is called for every price of every instrument, so it must
	// take no more than a microsecond when no alert is reached.
	Price(ref market.Ref, last decimal.Decimal, at time.Time)

	// Add starts an alert and returns its id. The error is one of those below.
	Add(draft Draft) (id string, err error)
	Remove(id string)
	// Rearm makes an alert that rang wait again. Its direction is chosen anew from
	// this last price, and an alert in percent counts from it. It may be zero to
	// keep both.
	Rearm(id string, last decimal.Decimal) error
	// Dismiss stops the notice of an alert that rang. DismissAll stops all.
	Dismiss(id string)
	DismissAll()
	// Test sends "Test from OpenAlgo" to a channel. The result is
	// Snapshot.Tests[channel].
	Test(channel trade.Channel)
}

// Config is what Open needs.
type Config struct {
	// File holds the alerts. It is written with a temporary file and a rename, and
	// only the user can read it.
	File     string
	Notifier trade.Notifier
	Pace     desk.Pacer
	// Username returns the name telegram needs at the moment of sending, or "".
	Username func() string
	// Deliver is false in a window that does not hold the account, so that two
	// windows do not send every message twice. Alerts still ring on its screen.
	Deliver bool
	// Market says whether an exchange is open now, from desk.Snapshot.Markets. It is
	// asked by Run and never inside Price. Nil means that it is not known.
	Market func(exchange string) market.MarketState
	Log    *slog.Logger
}

// OnlyWhileOpen is what the alert panel says above its list.
const OnlyWhileOpen = "Alerts work only while this terminal is open."

// Why Add and Rearm refuse. Their texts are for the trader.
var (
	ErrNoContract  = errors.New("choose a symbol first")
	ErrNoDirection = errors.New("choose what the price has to do")
	ErrNoLevel     = errors.New("the price must be above zero")
	ErrPercent     = errors.New("the change must be above 0% and below 100%")
	ErrNoBase      = errors.New("the price to count the change from is not known")
	ErrAgain       = errors.New("the price cannot come back that far; choose a shorter way back")
	ErrNote        = errors.New("the note has more than 100 characters")
	ErrChannel     = errors.New("OpenAlgo has no such messaging service")
	ErrReached     = errors.New("the price is already there")
	ErrTooMany     = errors.New("there are 100 alerts already; remove some first")
	ErrGone        = errors.New("this alert is not there any more")
)

const (
	// MaxAlerts is how many there can be, since each needs a live price.
	MaxAlerts = 100
	// SendEvery is the least time between two messages on one channel. The server
	// takes 30 a minute.
	SendEvery = 3 * time.Second
	// MaxQueued is how many messages may wait on one channel. Further ones fail
	// with a reason and are not sent late.
	MaxQueued = 20
	// MaxNote is how many characters a note may have.
	MaxNote = 100
	// SilentAfter is how long there may be no price before Alert.Silent. Quiet
	// instruments get a quote about once a minute.
	SilentAfter = 90 * time.Second
)

// Direction is how the price reaches the level.
type Direction string

const (
	// Rises rings when the last price is at or above the level.
	Rises Direction = "rises"
	// Falls rings when it is at or below.
	Falls Direction = "falls"
	// Crosses rings when it gets to the level from either side. The side is where
	// the price is when the alert begins to wait.
	Crosses Direction = "crosses"
	// Moves rings when it is Percent away from Base, up or down.
	Moves Direction = "moves"
)

// DirectionFrom returns the direction for a level seen from the last price. ok is
// false when they are equal or the price is not known; the trader then chooses.
func DirectionFrom(last, level decimal.Decimal) (direction Direction, ok bool) {
	switch {
	case !last.IsPositive() || last.Equal(level):
		return "", false
	case level.GreaterThan(last):
		return Rises, true
	}
	return Falls, true
}

// Draft is a new alert.
type Draft struct {
	market.Ref
	Direction Direction
	Level     decimal.Decimal
	// Percent, from 0 to 100, sets the level as a change from Base instead: above
	// Base for Rises, below it for Falls, and both for Moves, which always needs it.
	Percent decimal.Decimal
	// Base is a price the trader sees when choosing Percent, such as the last one or
	// the close before. It stays the same on later days, and Condition shows it.
	Base decimal.Decimal
	// Again, when it is set, makes the alert repeat: after it rang it waits until the
	// price has gone back from the level by this much, and can then ring again.
	// Without it an alert rings once.
	Again    market.Offset
	Note     string // the trader's own words, at most MaxNote characters
	Channels []trade.Channel
}

// State is where an alert is.
type State string

const (
	Waiting State = "waiting"
	// Rang: the level was reached. It does not ring again before Rearm or, with
	// Again, before the price has gone back.
	Rang State = "rang"
)

// Alert is one alert as it is now and as it is saved.
type Alert struct {
	ID string `json:"id"`
	market.Ref
	Direction Direction `json:"direction"`
	// Level is worked out from Percent when that is set. It is zero for Moves, which
	// has two; use Condition to write any alert.
	Level     decimal.Decimal `json:"level"`
	Percent   decimal.Decimal `json:"percent,omitzero"`
	Base      decimal.Decimal `json:"base,omitzero"`
	Again     market.Offset   `json:"again,omitzero"`
	Note      string          `json:"note,omitempty"`
	Channels  []trade.Channel `json:"channels,omitempty"`
	State     State           `json:"state"`
	CreatedAt time.Time       `json:"created_at"`
	// Heading is only for Crosses: Rises while the price is below the level, Falls
	// while it is above, and "" until that is known.
	Heading Direction `json:"heading,omitempty"`
	// Silent is true while the alert should wait but no price has arrived for
	// SilentAfter, although the exchange is not known to be closed. Show it as not
	// watched, and never as waiting.
	Silent bool `json:"-"`
	// Rings is how often it rang. RangAt and RangPrice are of the last time and stay
	// while an alert with Again waits for the next. After a gap RangPrice can be far
	// beyond the level, and the notice shows both.
	Rings     int             `json:"rings,omitempty"`
	RangAt    time.Time       `json:"rang_at,omitzero"`
	RangPrice decimal.Decimal `json:"rang_price,omitzero"`
	// Seen is true once the notice was dismissed.
	Seen bool `json:"seen,omitempty"`
	// Deliveries has the outcome for each channel.
	Deliveries []Delivery `json:"deliveries,omitempty"`
}

// Delivery is what became of one message.
type Delivery struct {
	Channel trade.Channel `json:"channel"`
	// Done is true only when the server says that the service took the message.
	Done bool `json:"done"`
	// Problem is why it was not delivered, or why that is not certain. It is "" while
	// the message waits or is done.
	Problem string `json:"problem,omitempty"`
}

// Snapshot is all alerts at one moment. It never changes.
type Snapshot struct {
	Seq uint64
	// Since is when this terminal began to watch. What a price did before is not
	// known.
	Since time.Time
	// Alerts has the newest first.
	Alerts []Alert
	Tests  map[trade.Channel]Delivery
	// Muted is true when this window rings and sends no messages, because another
	// one holds the account.
	Muted bool
	// Problem is why the file cannot be read or written, or "".
	Problem string
}

// Waiting lists the instruments that need a live price although they may not be on
// screen. The terminal gives them to desk.Needs.Alerts.
func (s *Snapshot) Waiting() []market.Ref {
	var refs []market.Ref
	for _, a := range s.Alerts {
		if a.watches() {
			refs = append(refs, a.Ref)
		}
	}
	return refs
}

// Ringing lists the alerts that rang and were not dismissed, the newest first.
func (s *Snapshot) Ringing() []Alert {
	var ringing []Alert
	for _, a := range s.Alerts {
		if (a.State == Rang || !a.RangAt.IsZero()) && !a.Seen {
			ringing = append(ringing, a)
		}
	}
	return ringing
}

// Redacted returns a copy to draw from while the privacy switch is on. It has no
// notes, since the trader may have written anything there, and no texts of the
// server.
func (s *Snapshot) Redacted() *Snapshot {
	out := *s
	out.Problem = hidden(s.Problem)
	out.Alerts = slices.Clone(s.Alerts)
	for i := range out.Alerts {
		a := &out.Alerts[i]
		a.Note = hidden(a.Note)
		a.Deliveries = slices.Clone(a.Deliveries)
		for j := range a.Deliveries {
			a.Deliveries[j].Problem = hidden(a.Deliveries[j].Problem)
		}
	}
	out.Tests = maps.Clone(s.Tests)
	for channel, delivery := range out.Tests {
		delivery.Problem = hidden(delivery.Problem)
		out.Tests[channel] = delivery
	}
	return &out
}

func hidden(text string) string {
	if text == "" {
		return ""
	}
	return desk.Hidden
}
