// Copyright 2026 Yauhen Bichel
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"testing"

	"github.com/YauhenBichel/llm-hops/internal/model"
)

func queueing(t *testing.T) *Store {
	s := open(t)
	s.QueueExport = true
	return s
}

func span(trace, id string, start int64) model.Span {
	return model.Span{TraceID: trace, SpanID: id, Service: "g", Name: id, StartMS: start, EndMS: start + 1, Status: "ok"}
}

func add(t *testing.T, s *Store, spans ...model.Span) {
	t.Helper()
	if _, err := s.Add(spans); err != nil {
		t.Fatal(err)
	}
}

func queued(t *testing.T, s *Store, now, settle int64) []Queued {
	t.Helper()
	q, err := s.QueuedSpans(context.Background(), now, settle, 100)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func waiting(t *testing.T, s *Store) int64 {
	t.Helper()
	n, _, err := s.ExportQueue(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestNothingIsQueuedWhileExportingIsOff(t *testing.T) {
	s := open(t)
	add(t, s, span("t", "a", 1000))
	if n := waiting(t, s); n != 0 {
		t.Fatalf("%d spans queued for nobody", n)
	}
}

func TestASpanReplacedWhileItIsSentStaysQueued(t *testing.T) {
	s := queueing(t)
	add(t, s, span("t", "a", 1000))
	first := queued(t, s, model.NowMS()+1, 0)
	newer := span("t", "a", 1000)
	newer.EndMS = 5000
	add(t, s, newer)
	if err := s.Exported([]int64{first[0].Seq}); err != nil {
		t.Fatal(err)
	}
	again := queued(t, s, model.NowMS()+1, 0)
	if len(again) != 1 || again[0].Span.EndMS != 5000 {
		t.Fatalf("the newer version was lost: %+v", again)
	}
	if err := s.Exported([]int64{again[0].Seq}); err != nil || waiting(t, s) != 0 {
		t.Fatalf("%v, %d still queued", err, waiting(t, s))
	}
}

func TestAddIfAbsentQueuesOnlyWhatItStored(t *testing.T) {
	s := queueing(t)
	add(t, s, span("t", "a", 1000))
	if err := s.Exported([]int64{queued(t, s, model.NowMS()+1, 0)[0].Seq}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddIfAbsent([]model.Span{span("t", "a", 1000), span("t", "b", 1000)}); err != nil {
		t.Fatal(err)
	}
	if q := queued(t, s, model.NowMS()+1, 0); len(q) != 1 || q[0].Span.SpanID != "b" {
		t.Fatalf("%+v", q)
	}
}

func TestATraceSettlesBeforeItIsSentButNotForever(t *testing.T) {
	s := queueing(t)
	add(t, s, span("t", "early", 1000), span("t", "late", 1000), span("other", "x", 1000))
	const now, settle = 1_000_000, 30_000
	at := func(id string, ms int64) {
		t.Helper()
		if _, err := s.db.Exec("UPDATE export_queue SET at_ms = ? WHERE span_id = ?", ms, id); err != nil {
			t.Fatal(err)
		}
	}
	at("x", now-settle)
	at("early", now-settle-1000)
	at("late", now-1000)
	if q := queued(t, s, now, settle); len(q) != 1 || q[0].Span.SpanID != "x" {
		t.Fatalf("a trace that still gets spans was sent: %+v", q)
	}
	at("early", now-maxSettles*settle)
	if q := queued(t, s, now, settle); len(q) != 2 || q[0].Span.SpanID != "early" {
		t.Fatalf("a trace that never goes quiet must still be sent: %+v", q)
	}
}

func TestPrunedSpansLeaveTheQueueAndAreCounted(t *testing.T) {
	for name, prune := range map[string]func(*Store) (int64, error){
		"Prune":          func(s *Store) (int64, error) { return s.Prune(1, model.NowMS()-86_400_000) },
		"RollupAndPrune": func(s *Store) (int64, error) { return s.RollupAndPrune(1, model.NowMS()-86_400_000) },
	} {
		t.Run(name, func(t *testing.T) {
			s := queueing(t)
			add(t, s, span("old", "a", 1000), span("old", "b", 1000), span("new", "c", model.NowMS()))
			if n, err := prune(s); err != nil || n != 1 {
				t.Fatalf("pruned %d, %v", n, err)
			}
			if waiting(t, s) != 1 || s.ExportLost() != 2 {
				t.Fatalf("%d queued, %d lost", waiting(t, s), s.ExportLost())
			}
		})
	}
}
