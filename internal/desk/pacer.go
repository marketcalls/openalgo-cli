package desk

import (
	"context"
	"time"
)

// Pacer shares one budget of requests between everything in this program that
// talks to the server, so that several panels together stay under the server's
// limits and leave room for other programs of the same user. NewPacer makes one.
// All methods are safe to call from any goroutine.
type Pacer interface {
	// Wait returns when a read may be sent, or with the error of ctx. Those of a
	// lower lane go first; inside a lane the first to ask goes first. After a nil
	// error the caller sends exactly one request and then calls Done.
	Wait(ctx context.Context, lane Lane) error
	// Done says how that request ended. When err is a trade.FailureRateLimited, the
	// other reads of this lane wait: one second the first time and one more each time
	// after, up to MaxPause. The other lanes go on, so that a refused chain never
	// holds up the position of the trader. A good answer in the lane ends that. The
	// server counts each kind of request by itself, so whoever repeats the same one
	// waits longer than this before the next try.
	Done(lane Lane, err error)
	// Order says that an order request is being sent now. It never waits and never
	// refuses, but it uses up budget, so that reads make room for it.
	Order()
	// SlowedUntil is when reads go on after the server said that there were too
	// many, or zero.
	SlowedUntil() time.Time
}

// Lane is how urgent a read is.
type Lane uint8

const (
	// LaneAccount: positions, the mode, the reads that find out what became of an
	// order, and what an open review waits for.
	LaneAccount Lane = iota
	// LaneChart: the first history of a chart on screen, which is empty until then. At
	// most two a second, for a trader who goes through many charts.
	LaneChart
	// LaneScreen: books, quotes, depth, and the details of what is held.
	LaneScreen
	// LaneSlow: option chains, and all other history. At most two at a time and two a
	// second.
	LaneSlow
	// LaneIdle: what is only nice to have, such as the details of a watchlist. One at
	// a time, and at most one a second.
	LaneIdle
)

// The budget. The server's own default is 10 requests a second for each kind of
// request, and it does not tell its limits.
const (
	// ReadsPerSecond is for all reads together.
	ReadsPerSecond = 5
	// ReadBurst is how many may go out at once after a quiet moment, such as when a
	// workspace is opened.
	ReadBurst = 8
	// MaxPause is the longest that a refusal holds up a lane. An order may be sent
	// only when the mode is known from the last seconds, so it has to be short.
	MaxPause = 3 * time.Second
)
