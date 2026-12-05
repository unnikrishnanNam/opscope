package store

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// When the writer flushes: whichever comes first.
const (
	flushRows  = 500
	flushEvery = time.Second
)

// Writer batches writes into one transaction a second (or per 500 rows), on
// one goroutine, so the engines never wait on the disk. It never blocks:
// when its queue is full, Add says so, and the caller records a gap instead
// of slowing the collector down.
type Writer struct {
	store  Store
	logger *slog.Logger
	in     chan Batch
	failed atomic.Int64 // batches that couldn't be written
	// OnWritten, when set before Run, is called with each batch once it's
	// written: the ledger tells the pages then. It runs on the writer's
	// goroutine, so it must be quick.
	OnWritten func(Batch)
	done      chan struct{}
	once      sync.Once
}

// NewWriter returns a writer for s with room for queue batches.
func NewWriter(s Store, queue int, logger *slog.Logger) *Writer {
	return &Writer{store: s, logger: logger, in: make(chan Batch, queue), done: make(chan struct{})}
}

// Add queues b. It returns false, and drops b, when the queue is full.
func (w *Writer) Add(b Batch) bool {
	if b.Len() == 0 {
		return true
	}
	select {
	case w.in <- b:
		return true
	default:
		return false
	}
}

// Failed is how many batches couldn't be written.
func (w *Writer) Failed() int64 { return w.failed.Load() }

// Done is closed when Run has written what was queued and returned.
func (w *Writer) Done() <-chan struct{} { return w.done }

// Run writes until ctx is cancelled, then writes what is still queued and
// returns.
func (w *Writer) Run(ctx context.Context) {
	defer w.once.Do(func() { close(w.done) })
	tick := time.NewTicker(flushEvery)
	defer tick.Stop()
	var pending Batch
	flush := func() {
		if pending.Len() == 0 {
			return
		}
		// A write in progress finishes even when ctx is cancelled, so a
		// stop never leaves half a second's changes unwritten.
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := w.store.Write(wctx, pending); err != nil {
			w.failed.Add(1)
			w.logger.Warn("couldn't write history", "rows", pending.Len(), "error", err)
		} else if w.OnWritten != nil {
			w.OnWritten(pending)
		}
		pending = Batch{}
	}
	for {
		select {
		case b := <-w.in:
			pending = merge(pending, b)
			if pending.Len() >= flushRows {
				flush()
			}
		case <-tick.C:
			flush()
		case <-ctx.Done():
			for {
				select {
				case b := <-w.in:
					pending = merge(pending, b)
				default:
					flush()
					return
				}
			}
		}
	}
}

func merge(a, b Batch) Batch {
	a.Changes = append(a.Changes, b.Changes...)
	a.Versions = append(a.Versions, b.Versions...)
	a.Gaps = append(a.Gaps, b.Gaps...)
	a.Transitions = append(a.Transitions, b.Transitions...)
	a.Occurrences = append(a.Occurrences, b.Occurrences...)
	return a
}
