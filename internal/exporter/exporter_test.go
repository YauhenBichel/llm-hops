// Copyright 2026 Yauhen Bichel
// SPDX-License-Identifier: Apache-2.0

package exporter

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/YauhenBichel/llm-hops/internal/model"
	"github.com/YauhenBichel/llm-hops/internal/otlp"
	"github.com/YauhenBichel/llm-hops/internal/store"
)

// target is a collector that keeps spans by id. answer, when it returns a status, replaces the acceptance.
type target struct {
	*httptest.Server
	mu     sync.Mutex
	spans  map[string]model.Span
	posts  int
	header http.Header
	answer func(spans []model.Span) (int, string)
}

func newTarget(t *testing.T) *target {
	t.Helper()
	tg := &target{spans: map[string]model.Span{}}
	tg.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		spans, _, err := otlp.Decode(body)
		tg.mu.Lock()
		defer tg.mu.Unlock()
		tg.posts++
		tg.header = r.Header.Clone()
		if r.URL.Path != "/v1/traces" || err != nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if tg.answer != nil {
			if status, text := tg.answer(spans); status != 0 {
				w.WriteHeader(status)
				_, _ = io.WriteString(w, text)
				return
			}
		}
		for _, s := range spans {
			tg.spans[s.TraceID+"/"+s.SpanID] = s
		}
		_, _ = io.WriteString(w, "{}")
	}))
	t.Cleanup(tg.Close)
	return tg
}

func (tg *target) set(answer func([]model.Span) (int, string)) {
	tg.mu.Lock()
	defer tg.mu.Unlock()
	tg.answer = answer
}

func (tg *target) count() (spans, posts int) {
	tg.mu.Lock()
	defer tg.mu.Unlock()
	return len(tg.spans), tg.posts
}

func client(t *testing.T, url, headers string) *Client {
	t.Helper()
	c, err := NewClient(url, headers)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func queue(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "hops.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	s.QueueExport = true
	return s
}

func add(t *testing.T, s *store.Store, n int, name string) {
	t.Helper()
	spans := make([]model.Span, n)
	for i := range spans {
		spans[i] = model.Span{TraceID: fmt.Sprintf("%s-%d", name, i/5), SpanID: fmt.Sprintf("s%d", i), Service: "g", Name: name, StartMS: 1000, EndMS: 1001, Status: "ok"}
	}
	if _, err := s.Add(spans); err != nil {
		t.Fatal(err)
	}
}

func stats(t *testing.T, e *Exporter) Stats {
	t.Helper()
	st, err := e.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// later makes an exporter whose clock is ahead, so that everything stored has settled.
func later(s *store.Store, c *Client) (*Exporter, *time.Time) {
	e := New(s, c, 30*time.Second)
	now := time.Now().Add(time.Minute)
	e.now = func() time.Time { return now }
	return e, &now
}

func TestRunSendsEverySpanOnceAndStops(t *testing.T) {
	tg, s := newTarget(t), queue(t)
	add(t, s, 1200, "a") // more than two batches
	e := New(s, client(t, tg.URL, "authorization=Bearer%20abc, x-org = lab"), 0)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.Run(ctx); close(done) }()
	deadline := time.Now().Add(20 * time.Second)
	for stats(t, e).Queued > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	add(t, s, 7, "later") // nobody announces them: the exporter finds them by itself
	for stats(t, e).Sent < 1207 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if n, _ := tg.count(); n != 1207 {
		t.Fatalf("%d of 1207 spans arrived", n)
	}
	if st := stats(t, e); st.Sent != 1207 || st.Queued != 0 || st.Failures != 0 || st.Lag != 0 {
		t.Fatalf("%+v", st)
	}
	if tg.header.Get("Authorization") != "Bearer abc" || tg.header.Get("X-Org") != "lab" || tg.header.Get("Content-Type") != "application/json" {
		t.Fatalf("headers: %v", tg.header)
	}
}

func TestATargetThatIsDownForTenMinutesLosesNothing(t *testing.T) {
	tg, s := newTarget(t), queue(t)
	for _, status := range []int{401, 404, 429, 503} {
		tg.set(func([]model.Span) (int, string) { return status, "" })
		e, now := later(s, client(t, tg.URL, ""))
		add(t, s, 40, fmt.Sprint("down", status))
		tries, begin := 0, *now
		for now.Sub(begin) < 10*time.Minute {
			wait := e.step(context.Background())
			if wait < firstBackoff || wait > maxBackoff {
				t.Fatalf("%d: waits %s", status, wait)
			}
			*now = now.Add(wait)
			tries++
		}
		if st := stats(t, e); st.Queued != 40 || st.Failures != int64(tries) || st.Sent+st.Rejected != 0 || st.Lag < 10*time.Minute || tries > 20 {
			t.Fatalf("%d: %+v after %d tries", status, st, tries)
		}
		tg.set(nil)
		if e.step(context.Background()); stats(t, e).Queued != 0 || e.backoff != 0 {
			t.Fatalf("%d: did not recover: %+v", status, stats(t, e))
		}
	}
	if n, _ := tg.count(); n != 160 {
		t.Fatalf("%d of 160 spans arrived", n)
	}
}

func TestOneBadSpanDoesNotHoldUpTheRest(t *testing.T) {
	tg, s := newTarget(t), queue(t)
	tg.set(func(spans []model.Span) (int, string) {
		for _, sp := range spans {
			if sp.Name == "poison" {
				return http.StatusBadRequest, "bad span"
			}
		}
		return 0, ""
	})
	add(t, s, 100, "good")
	add(t, s, 1, "poison")
	add(t, s, 100, "fine")
	e, _ := later(s, client(t, tg.URL, ""))
	e.step(context.Background())
	if n, _ := tg.count(); n != 200 {
		t.Fatalf("%d of 200 good spans arrived", n)
	}
	if st := stats(t, e); st.Sent != 200 || st.Rejected != 1 || st.Queued != 0 || st.Failures != 0 {
		t.Fatalf("%+v", st)
	}
}

func TestATargetThatRefusesEverythingThrowsNothingAway(t *testing.T) {
	tg, s := newTarget(t), queue(t)
	tg.set(func([]model.Span) (int, string) { return http.StatusBadRequest, "no JSON here" })
	for _, n := range []int{3, 500} {
		add(t, s, n, fmt.Sprint("n", n))
		_, before := tg.count()
		e, _ := later(s, client(t, tg.URL, ""))
		e.step(context.Background())
		_, after := tg.count()
		if st := stats(t, e); st.Rejected != 0 || st.Failures != 1 || after-before > maxRefused {
			t.Fatalf("%d spans: %+v in %d requests", n, st, after-before)
		}
	}
	if st := stats(t, New(s, client(t, tg.URL, ""), 0)); st.Queued != 503 {
		t.Fatalf("%+v", st)
	}
}

func TestAPartialSuccessIsCountedAndNotRepeated(t *testing.T) {
	for _, answer := range []string{`{"partialSuccess":{"rejectedSpans":"2"}}`, `{"partialSuccess":{"rejectedSpans":2}}`} {
		tg, s := newTarget(t), queue(t)
		tg.set(func([]model.Span) (int, string) { return http.StatusOK, answer })
		add(t, s, 5, "a")
		e, _ := later(s, client(t, tg.URL, ""))
		e.step(context.Background())
		if st := stats(t, e); st.Sent != 3 || st.Rejected != 2 || st.Queued != 0 {
			t.Fatalf("%+v", st)
		}
	}
}

func TestRetryAfterIsKept(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	s := queue(t)
	add(t, s, 1, "a")
	e, _ := later(s, client(t, srv.URL, ""))
	if wait := e.step(context.Background()); wait != 2*time.Minute {
		t.Fatalf("waits %s", wait)
	}
}

func TestBackfillTwiceLeavesEverySpanOnce(t *testing.T) {
	tg := newTarget(t)
	for round := 0; round < 2; round++ {
		fails := 2
		tg.set(func([]model.Span) (int, string) {
			if fails > 0 {
				fails--
				return http.StatusBadGateway, ""
			}
			return 0, ""
		})
		b := Backfill{Client: client(t, tg.URL, ""), pause: func(context.Context, time.Duration) error { return nil }}
		for i := 0; i < 700; i++ {
			if err := b.Add(context.Background(), model.Span{TraceID: "t", SpanID: fmt.Sprint(i), Service: "g", Name: "n"}); err != nil {
				t.Fatal(err)
			}
		}
		if err := b.Flush(context.Background()); err != nil || b.Sent != 700 {
			t.Fatalf("sent %d, %v", b.Sent, err)
		}
	}
	if n, _ := tg.count(); n != 700 {
		t.Fatalf("%d spans at the target", n)
	}
	tg.set(func([]model.Span) (int, string) { return http.StatusUnauthorized, "who are you" })
	b := Backfill{Client: client(t, tg.URL, ""), pause: func(context.Context, time.Duration) error { return nil }}
	_ = b.Add(context.Background(), model.Span{TraceID: "t", SpanID: "x", Service: "g", Name: "n"})
	if err := b.Flush(context.Background()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("a backfill that fails must say why: %v", err)
	}
}

func TestErrorsDoNotRepeatKeys(t *testing.T) {
	for _, c := range [][2]string{
		{"user:hunter2@host", ""}, {"ftp://user:hunter2@host", ""}, {"http://user:hunter2@ho st", ""}, {"", ""},
		{"http://host", "authorization hunter2"}, {"http://host", "a=b,x=hunter2%0d%0aevil: 1"}, {"http://host", "x=hunter2%zz"},
	} {
		if _, err := NewClient(c[0], c[1]); err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%v: %v", c, err)
		}
	}
	c := client(t, "http://user:hunter2@127.0.0.1:1/x?key=hunter2", "")
	if _, err := c.post(context.Background(), nil); err == nil || strings.Contains(err.Error(), "hunter2") || c.Host() != "127.0.0.1:1" {
		t.Errorf("%v %s", err, c.Host())
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	other := newTarget(t)
	srv := httptest.NewServer(http.RedirectHandler(other.URL+"/v1/traces", http.StatusTemporaryRedirect))
	defer srv.Close()
	_, err := client(t, srv.URL, "authorization=x").post(context.Background(), nil)
	if _, posts := other.count(); err == nil || posts != 0 {
		t.Fatalf("the headers went to another address: %v, %d posts", err, posts)
	}
}
