// Copyright 2026 Yauhen Bichel
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/YauhenBichel/llm-hops/internal/server"
	"github.com/YauhenBichel/llm-hops/internal/store"
)

var quick = &http.Client{Timeout: 2 * time.Second}

// The health check passes against a real server, even one with a token: the route never needs it.
func TestHealthPassesAgainstARunningServer(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hops.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := server.New(st, server.NewBroadcast())
	s.Token = "made-up-token"
	ts := httptest.NewServer(s)
	defer ts.Close()

	line, err := checkHealth(quick, ts.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(line, "ok: ") || !strings.Contains(line, "hops.db") {
		t.Fatalf("summary: %q", line)
	}
}

func TestHealthFailsWhenNothingListens(t *testing.T) {
	if _, err := checkHealth(quick, "http://"+freeAddr(t)); err == nil {
		t.Fatal("a closed port passed the health check")
	}
}

func TestHealthFailsOnAnAnswerThatIsNotOK(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"status":   func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "down", http.StatusServiceUnavailable) },
		"ok=false": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"ok":false}`)) },
		"not JSON": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`<html>`)) },
		"slow": func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(300 * time.Millisecond)
			_, _ = w.Write([]byte(`{"ok":true}`))
		},
	} {
		ts := httptest.NewServer(h)
		hc := quick
		if name == "slow" {
			hc = &http.Client{Timeout: 50 * time.Millisecond}
		}
		if _, err := checkHealth(hc, ts.URL); err == nil {
			t.Errorf("%s: passed the health check", name)
		}
		ts.Close()
	}
}
