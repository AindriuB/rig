package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"sync"
	"syscall"
	"time"
)

// followQueueLimit is how much --follow keeps for a stderr that takes nothing.
var followQueueLimit = 1 << 20

// outputGrace is how long an ending run waits for output.
var outputGrace = 2 * time.Second

// outputQueue stands in for a runner's stderr: Write only queues, and one
// goroutine passes the messages on in order, so no caller waits for output.
type outputQueue struct {
	stderr io.Writer
	limit  int    // bytes queued before messages are dropped; 0 is no limit
	onGone func() // called once, when stderr's reader is gone

	mu      sync.Mutex
	more    *sync.Cond
	items   []queuedOutput
	size    int // bytes queued, the one being written included
	dropped int
	closed  bool // nothing more is coming: end when all is written
	gone    bool // stderr's reader is gone
	quit    bool // the wait is over: write nothing more
	done    chan struct{}
}

type queuedOutput struct {
	to io.Writer // nil is stderr
	b  []byte
}

func newOutputQueue(stderr io.Writer, limit int, onGone func()) *outputQueue {
	q := &outputQueue{stderr: stderr, limit: limit, onGone: onGone, done: make(chan struct{})}
	q.more = sync.NewCond(&q.mu)
	go q.passOn()
	return q
}

// Write queues p, one message, for stderr. When the queue is full, messages
// are dropped until all that is queued has been taken.
func (q *outputQueue) Write(p []byte) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	switch {
	case q.gone || q.quit:
	case q.dropped > 0 || q.limit > 0 && q.size+len(p) > q.limit:
		q.dropped++
		q.more.Signal()
	default:
		q.enqueue(queuedOutput{b: append([]byte(nil), p...)})
	}
	return len(p), nil
}

// print queues b for another stream, after all that is queued.
func (q *outputQueue) print(to io.Writer, b []byte) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.enqueue(queuedOutput{to: to, b: b})
}

func (q *outputQueue) enqueue(it queuedOutput) {
	q.items = append(q.items, it)
	q.size += len(it.b)
	q.more.Signal()
}

func (q *outputQueue) passOn() {
	defer close(q.done)
	q.mu.Lock()
	defer q.mu.Unlock()
	for {
		for len(q.items) == 0 && q.dropped == 0 && !q.closed && !q.quit {
			q.more.Wait()
		}
		if q.quit || len(q.items) == 0 && q.dropped == 0 {
			return
		}
		if len(q.items) == 0 {
			// The gap: all before it is written, all after it queues behind.
			q.enqueue(queuedOutput{b: fmt.Appendf(nil,
				"rig hooks deliver: %d messages were dropped because standard error was not being read\n", q.dropped)})
			q.dropped = 0
		}
		it := q.items[0]
		q.items = q.items[1:]
		if it.to != nil || !q.gone {
			q.mu.Unlock()
			q.send(it)
			q.mu.Lock()
		}
		q.size -= len(it.b)
	}
}

// send writes one item. Only a broken stderr matters; other errors are ignored.
func (q *outputQueue) send(it queuedOutput) {
	if it.to != nil {
		_, _ = it.to.Write(it.b)
		return
	}
	if _, err := q.stderr.Write(it.b); err != nil && readerGone(err) {
		q.mu.Lock()
		q.gone, q.dropped = true, 0
		q.mu.Unlock()
		q.onGone()
	}
}

// readerGone reports whether err means a broken pipe.
func readerGone(err error) bool {
	if errors.Is(err, syscall.EPIPE) {
		return true
	}
	var no syscall.Errno
	// ERROR_BROKEN_PIPE and ERROR_NO_DATA.
	return runtime.GOOS == "windows" && errors.As(err, &no) && (no == 109 || no == 232)
}

// finish waits for the queued output: for as long as it takes, or with bounded
// set or once ctx ends, for outputGrace and no more. It reports whether stderr
// may still be written to.
func (q *outputQueue) finish(ctx context.Context, bounded bool) bool {
	q.mu.Lock()
	q.closed = true
	q.more.Signal()
	q.mu.Unlock()
	if !bounded {
		select {
		case <-q.done:
			return q.usable()
		case <-ctx.Done():
		}
	}
	t := time.NewTimer(outputGrace)
	defer t.Stop()
	select {
	case <-q.done:
		return q.usable()
	case <-t.C:
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.quit, q.items = true, nil
	q.more.Signal()
	return false
}

func (q *outputQueue) usable() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return !q.gone
}
