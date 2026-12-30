// Copyright 2026 Yauhen Bichel
// SPDX-License-Identifier: Apache-2.0

package exporter

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync/atomic"
	"time"

	"github.com/YauhenBichel/llm-hops/internal/model"
	"github.com/YauhenBichel/llm-hops/internal/store"
)

const (
	firstBackoff = time.Second
	maxBackoff   = time.Minute
	// backfillTries is how often Backfill sends a batch before it gives up: about half a minute.
	backfillTries = 6
)

// Queue is where the spans wait; *store.Store is one.
type Queue interface {
	QueuedSpans(ctx context.Context, nowMS, settleMS int64, limit int) ([]store.Queued, error)
	Exported(seqs []int64) error
	ExportQueue(ctx context.Context) (waiting, oldestMS int64, err error)
	ExportLost() int64
}

// Exporter empties the queue into the target. It runs beside the server and shares nothing with it but the
// queue: a slow or missing target delays the export, never a sender.
type Exporter struct {
	queue  Queue
	client *Client
	settle time.Duration
	now    func() time.Time

	backoff time.Duration // 0 while the target answers

	sent, rejected, failures atomic.Int64
}

// New makes an exporter that sends a trace once nothing was added to it for settle.
func New(q Queue, c *Client, settle time.Duration) *Exporter {
	return &Exporter{queue: q, client: c, settle: settle, now: time.Now}
}

// Run exports until ctx ends. What is not confirmed by then stays queued for the next start.
func (e *Exporter) Run(ctx context.Context) {
	for {
		wait := e.step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// step sends one batch and says how long to wait before the next.
func (e *Exporter) step(ctx context.Context) time.Duration {
	batch, err := e.queue.QueuedSpans(ctx, e.now().UnixMilli(), e.settle.Milliseconds(), batchSize)
	if err != nil {
		return e.failed(ctx, err)
	}
	if len(batch) == 0 {
		return min(max(e.settle/4, time.Second), 5*time.Second)
	}
	d := e.client.deliver(ctx, batch)
	e.sent.Add(int64(d.sent))
	e.rejected.Add(int64(d.rejected))
	if d.rejected > 0 {
		log.Printf("otlp export: the target rejected %d of %d spans; they are not sent again", d.rejected, len(batch))
	}
	if err := errors.Join(e.queue.Exported(d.done), d.err); err != nil {
		return e.failed(ctx, err)
	}
	if e.backoff > 0 {
		log.Printf("otlp export: working again")
		e.backoff = 0
	}
	return 0 // there may be more
}

func (e *Exporter) failed(ctx context.Context, err error) time.Duration {
	if ctx.Err() != nil { // shutting down, not a failure
		return 0
	}
	e.failures.Add(1)
	if e.backoff == 0 { // once per outage; the metrics count the rest
		log.Printf("otlp export: %v; the spans stay queued and it keeps trying", err)
	}
	e.backoff = nextBackoff(e.backoff)
	return max(e.backoff, retryAfter(err))
}

func nextBackoff(d time.Duration) time.Duration { return min(max(2*d, firstBackoff), maxBackoff) }

func retryAfter(err error) time.Duration {
	var w waitError
	if errors.As(err, &w) {
		return w.after
	}
	return 0
}

// Stats is what the metrics page shows.
type Stats struct {
	Sent, Rejected, Lost, Failures int64 // since the process started
	Queued                         int64
	Lag                            time.Duration // the age of the oldest queued span
}

// Stats reads the counters and the queue.
func (e *Exporter) Stats(ctx context.Context) (Stats, error) {
	s := Stats{Sent: e.sent.Load(), Rejected: e.rejected.Load(), Lost: e.queue.ExportLost(), Failures: e.failures.Load()}
	n, oldest, err := e.queue.ExportQueue(ctx)
	if err != nil {
		return s, err
	}
	s.Queued = n
	if n > 0 {
		s.Lag = max(0, time.Duration(e.now().UnixMilli()-oldest)*time.Millisecond)
	}
	return s, nil
}

// Backfill sends spans that never were on the queue, in batches: Add them, then Flush.
type Backfill struct {
	Client         *Client
	Sent, Rejected int

	batch []store.Queued
	pause func(context.Context, time.Duration) error // for the tests
}

// Add takes one span and sends a batch when one is full.
func (b *Backfill) Add(ctx context.Context, sp model.Span) error {
	b.batch = append(b.batch, store.Queued{Seq: int64(len(b.batch)), Span: sp})
	if len(b.batch) < batchSize {
		return nil
	}
	return b.Flush(ctx)
}

// Flush sends what is left. It retries for about half a minute, then gives up with the reason.
func (b *Backfill) Flush(ctx context.Context) error {
	pause := b.pause
	if pause == nil {
		pause = sleep
	}
	var backoff time.Duration
	for try := 1; len(b.batch) > 0; try++ {
		d := b.Client.deliver(ctx, b.batch)
		b.Sent += d.sent
		b.Rejected += d.rejected
		done := make(map[int64]bool, len(d.done))
		for _, seq := range d.done {
			done[seq] = true
		}
		left := b.batch[:0]
		for _, q := range b.batch {
			if !done[q.Seq] {
				left = append(left, q)
			}
		}
		b.batch = left
		if d.err == nil {
			continue
		}
		var refused refusedError
		if try >= backfillTries || errors.As(d.err, &refused) {
			return fmt.Errorf("after %d spans: %w", b.Sent, d.err)
		}
		backoff = nextBackoff(backoff)
		if err := pause(ctx, max(backoff, retryAfter(d.err))); err != nil {
			return err
		}
	}
	return nil
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
