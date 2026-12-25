package alert

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/trade"
)

// Test implements Alerts.
func (a *alerts) Test(channel trade.Channel) {
	if !slices.Contains(trade.Channels(), channel) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if slices.ContainsFunc(a.queues[channel], func(j job) bool { return j.id == "" }) {
		return // one is on its way
	}
	delivery := Delivery{Channel: channel, Problem: problemMuted}
	if a.cfg.Deliver {
		delivery.Problem = a.push(channel, job{text: "Test from OpenAlgo"})
	}
	a.tests[channel] = delivery
	a.publish()
}

// queue puts the messages of an alert that rang on their way. A window that sends
// none leaves the deliveries to the one that does. The lock is held.
func (a *alerts) queue(alert *Alert) {
	alert.Deliveries = nil
	if !a.cfg.Deliver {
		return
	}
	for _, channel := range alert.Channels {
		problem := a.push(channel, job{alert.ID, alert.Rings, alert.message()})
		alert.Deliveries = append(alert.Deliveries, Delivery{Channel: channel, Problem: problem})
	}
}

// push returns why there is no room for a message, or "". The lock is held.
func (a *alerts) push(channel trade.Channel, j job) (problem string) {
	if len(a.queues[channel]) >= MaxQueued {
		return problemFull
	}
	a.queues[channel] = append(a.queues[channel], j)
	select {
	case a.wake[channel] <- struct{}{}:
	default:
	}
	return ""
}

// deliver sends the messages of one channel, one after the other, until ctx ends.
func (a *alerts) deliver(ctx context.Context, channel trade.Channel) {
	for ctx.Err() == nil {
		a.mu.Lock()
		queue := a.queues[channel]
		a.mu.Unlock()
		if len(queue) == 0 {
			select {
			case <-a.wake[channel]:
			case <-ctx.Done():
			}
			continue
		}
		problem := problemPanic
		a.protect("sending a message", func() { problem = a.send(ctx, channel, queue[0].text) })
		a.finish(channel, queue[0], problem)
		select {
		case <-time.After(SendEvery):
		case <-ctx.Done():
		}
	}
}

// send sends one message once and returns why it was not delivered, or "".
func (a *alerts) send(ctx context.Context, channel trade.Channel, text string) (problem string) {
	note := trade.Note{Text: text}
	if channel == trade.Telegram {
		if a.cfg.Username != nil {
			note.Username = a.cfg.Username()
		}
		if note.Username == "" {
			return problemUser
		}
	}
	// A message must not wait until reads may go on, and has a limit of its own at
	// the server, which SendEvery keeps.
	a.cfg.Pace.Order()
	err := a.cfg.Notifier.Notify(ctx, channel, note)
	switch {
	case err == nil:
		return ""
	case ctx.Err() != nil:
		return problemCut
	}
	a.cfg.Log.Warn("message not delivered", "channel", channel, "error", err)
	return cmp.Or(err.Error(), "it was not delivered")
}

// finish takes a message out of its queue and writes down what became of it.
func (a *alerts) finish(channel trade.Channel, j job, problem string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.queues[channel] = slices.Clone(a.queues[channel][1:])
	delivery := Delivery{Channel: channel, Done: problem == "", Problem: problem}
	if j.id == "" {
		a.tests[channel] = delivery
		a.publish()
		return
	}
	alert := a.find(j.id)
	if alert == nil || alert.Rings != j.ring {
		return // it was removed, or rang again
	}
	alert.Deliveries = slices.Clone(alert.Deliveries)
	for i := range alert.Deliveries {
		if alert.Deliveries[i].Channel == channel {
			alert.Deliveries[i] = delivery
		}
	}
	a.touch()
}

// stop writes down that what still waits is not sent.
func (a *alerts) stop() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.retryAt = time.Time{} // there is no later
	clear(a.queues)
	if a.cfg.Deliver {
		for _, alert := range a.list {
			a.unsent(alert, problemClosed)
		}
	}
	a.publish()
}

// unsent gives the deliveries that have no outcome this one. The lock is held.
func (a *alerts) unsent(alert *Alert, problem string) {
	alert.Deliveries = slices.Clone(alert.Deliveries)
	for i := range alert.Deliveries {
		if d := &alert.Deliveries[i]; !d.Done && d.Problem == "" {
			d.Problem, a.changed = problem, true
		}
	}
}
