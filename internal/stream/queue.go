package stream

import "sync"

// queue passes values on to a reader that may be slow. Putting something in
// never waits.
type queue[T any] struct {
	out  chan T
	wake chan struct{} // holds one token while there may be something to take
	// limit is how many values may wait, or 0 for any number. When there are more,
	// the oldest is dropped.
	limit int

	mu      sync.Mutex
	items   []T
	dropped uint64
}

func newQueue[T any](limit int) *queue[T] {
	return &queue[T]{out: make(chan T), wake: make(chan struct{}, 1), limit: limit}
}

func (q *queue[T]) put(item T) {
	q.mu.Lock()
	if q.limit > 0 && len(q.items) == q.limit {
		q.items = q.items[1:]
		q.dropped++
	}
	q.items = append(q.items, item)
	q.mu.Unlock()
	signal(q.wake)
}

func (q *queue[T]) take() (item T, ok bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) == 0 {
		return item, false
	}
	item, q.items = q.items[0], q.items[1:]
	return item, true
}

func (q *queue[T]) droppedSoFar() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.dropped
}

// deliver hands everything to out until stop is closed, and then closes out.
func (q *queue[T]) deliver(stop <-chan struct{}) {
	defer close(q.out)
	for {
		item, ok := q.take()
		if !ok {
			select {
			case <-q.wake:
				continue
			case <-stop:
				return
			}
		}
		select {
		case q.out <- item:
		case <-stop:
			return
		}
	}
}

// signal leaves a token in a channel that holds one, if there is none yet.
func signal(wake chan struct{}) {
	select {
	case wake <- struct{}{}:
	default:
	}
}
