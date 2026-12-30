// Copyright 2026 Yauhen Bichel
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/YauhenBichel/llm-hops/internal/model"
)

// metrics renders the last five minutes in Prometheus' text format: what a Grafana panel or an alert rule
// needs, without a client library. Percentiles are computed on the window, not estimated from buckets.
func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	now := model.NowMS()
	st, err := s.Store.Stats(r.Context(), now-300_000, now+1, 60_000) // +1: a trace that started this millisecond counts
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var b strings.Builder
	line := func(name, help, typ string, rows ...string) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
		for _, r := range rows {
			b.WriteString(r)
			b.WriteByte('\n')
		}
	}
	line("llm_hops_spans_received_total", "Spans accepted since the process started.", "counter",
		fmt.Sprintf("llm_hops_spans_received_total %d", s.spansReceived.Load()))
	line("llm_hops_spans_rejected_total", "Spans rejected as malformed since the process started.", "counter",
		fmt.Sprintf("llm_hops_spans_rejected_total %d", s.spansRejected.Load()))
	line("llm_hops_spans_dropped_total", "Spans not stored since the process started: their trace was at max_spans_per_trace.", "counter",
		fmt.Sprintf("llm_hops_spans_dropped_total %d", s.Store.Dropped()))
	line("llm_hops_requests_5m", "Requests (traces) that started in the last five minutes.", "gauge",
		fmt.Sprintf("llm_hops_requests_5m %d", st.Requests))
	line("llm_hops_errors_5m", "Requests with an error in the last five minutes.", "gauge",
		fmt.Sprintf("llm_hops_errors_5m %d", st.Errors))
	line("llm_hops_model_switches_5m", "Changes of the served model between consecutive requests in the last five minutes.", "gauge",
		fmt.Sprintf("llm_hops_model_switches_5m %d", st.ModelSwitches))
	line("llm_hops_request_ms", "Request duration percentiles over the last five minutes.", "gauge",
		fmt.Sprintf("llm_hops_request_ms{quantile=\"0.5\"} %d", st.P50MS),
		fmt.Sprintf("llm_hops_request_ms{quantile=\"0.95\"} %d", st.P95MS),
		fmt.Sprintf("llm_hops_request_ms{quantile=\"1\"} %d", st.MaxMS))
	hops := make([]string, 0, len(st.Hops))
	for name := range st.Hops {
		hops = append(hops, name)
	}
	sort.Strings(hops)
	rows := []string{}
	for _, name := range hops {
		h := st.Hops[name]
		rows = append(rows,
			fmt.Sprintf("llm_hops_hop_ms{hop=%q,quantile=\"0.5\"} %d", name, h.P50MS),
			fmt.Sprintf("llm_hops_hop_ms{hop=%q,quantile=\"0.95\"} %d", name, h.P95MS))
	}
	line("llm_hops_hop_ms", "Per-hop duration percentiles over the last five minutes (leaf hops).", "gauge", rows...)
	rows = rows[:0]
	for _, m := range st.Models {
		rows = append(rows,
			fmt.Sprintf("llm_hops_model_requests_5m{model=%q} %d", m.Model, m.Requests),
			fmt.Sprintf("llm_hops_model_errors_5m{model=%q} %d", m.Model, m.Errors),
			fmt.Sprintf("llm_hops_model_request_ms{model=%q,quantile=\"0.95\"} %d", m.Model, m.P95MS))
	}
	line("llm_hops_model_requests_5m", "Requests per served model in the last five minutes (with errors and p95 as neighbours).", "gauge", rows...)
	if s.Export != nil {
		e, err := s.Export(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		one := func(name, help, typ string, v any) { line(name, help, typ, fmt.Sprintf("%s %v", name, v)) }
		one("llm_hops_otlp_sent_total", "Spans the OTLP target accepted since the process started.", "counter", e.Sent)
		one("llm_hops_otlp_rejected_total", "Spans the OTLP target refused for good since the process started.", "counter", e.Rejected)
		one("llm_hops_otlp_lost_total", "Spans pruned before they could be exported, since the process started.", "counter", e.Lost)
		one("llm_hops_otlp_failures_total", "Failed export attempts since the process started; they are retried.", "counter", e.Failures)
		one("llm_hops_otlp_queue", "Spans waiting to be exported.", "gauge", e.Queued)
		one("llm_hops_otlp_lag_seconds", "Age of the oldest span waiting to be exported (0: none waits).", "gauge", e.Lag.Seconds())
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}
