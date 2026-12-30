// Copyright 2026 Yauhen Bichel
// SPDX-License-Identifier: Apache-2.0

package otlp

import (
	"reflect"
	"strings"
	"testing"

	"github.com/YauhenBichel/llm-hops/internal/model"
)

const (
	tid = "0af7651916cd43dd8448eb211c80319c"
	sid = "b7ad6b7169203331"
)

func encode(t *testing.T, spans ...model.Span) string {
	t.Helper()
	b, err := Encode(spans)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWhatIsEncodedDecodesToTheSameSpans(t *testing.T) {
	in := []model.Span{
		{TraceID: tid, SpanID: sid, Service: "gateway", Name: "request", StartMS: 1000, EndMS: 2500, Status: "ok",
			Attrs: model.Attrs{"client": "editor", "queue_ms": 12.0, "stream": true, "http.route": "/v1/chat"}},
		{TraceID: tid, SpanID: "00f067aa0ba902b7", ParentID: sid, Service: "ollama", Name: "upstream", StartMS: 1100, EndMS: 2400, Status: "error",
			Attrs: model.Attrs{"model": "qwen", "provider": "ollama", "prompt_tokens": 120.0, "completion_tokens": 34.0, "tok_per_s": 41.0,
				"status_code": 502.0, "error": "timeout"}},
	}
	out, skipped, err := Decode([]byte(encode(t, in...)))
	if err != nil || skipped != 0 || len(out) != 2 {
		t.Fatalf("%v %d %+v", err, skipped, out)
	}
	delete(out[1].Attrs, "gen_ai.operation.name") // added on the way out
	for i := range in {
		if !reflect.DeepEqual(in[i], out[i]) {
			t.Errorf("sent %+v\n got %+v", in[i], out[i])
		}
	}
}

func TestTheOpenTelemetryNamesAreSent(t *testing.T) {
	body := encode(t, model.Span{TraceID: tid, SpanID: sid, ParentID: "00f067aa0ba902b7", Service: "ollama", Name: "upstream", StartMS: 1, EndMS: 2, Status: "ok",
		Attrs: model.Attrs{"model": "qwen", "provider": "ollama", "prompt_tokens": 120.0, "tok_per_s": 41.0, "backend": "a"}})
	for _, want := range []string{
		`"key":"gen_ai.request.model","value":{"stringValue":"qwen"}`, `"key":"gen_ai.response.model"`,
		`"key":"gen_ai.provider.name"`, `"key":"gen_ai.system"`, `"key":"gen_ai.operation.name","value":{"stringValue":"chat"}`,
		`"key":"gen_ai.usage.input_tokens","value":{"intValue":"120"}`,
		`"key":"llm_hops.tok_per_s","value":{"doubleValue":41}`, `"key":"llm_hops.backend"`,
		`"startTimeUnixNano":"1000000"`, `"kind":3`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("no %s in %s", want, body)
		}
	}
}

func TestNoPromptTextLeaves(t *testing.T) {
	for _, prefix := range dropped {
		for _, key := range []string{prefix, ownPrefix + prefix} {
			body := encode(t, model.Span{TraceID: tid, SpanID: sid, Service: "s", Name: "n", Attrs: model.Attrs{key: "the secret text"}})
			if strings.Contains(body, "the secret text") {
				t.Errorf("%s left the machine: %s", key, body)
			}
		}
	}
}

func TestIDsACollectorWouldRefuseAreMappedTheSameWayEveryTime(t *testing.T) {
	in := []model.Span{
		{TraceID: "req-1", SpanID: "root", Service: "g", Name: "request"},
		{TraceID: "req-1", SpanID: "upstream", ParentID: "root", Service: "g", Name: "upstream"},
		{TraceID: "req-2", SpanID: "upstream", ParentID: "root", Service: "g", Name: "upstream"},
		{TraceID: strings.Repeat("0", 32), SpanID: strings.Repeat("0", 16), Service: "g", Name: "zero"},
	}
	body := encode(t, in...)
	if body != encode(t, in...) {
		t.Fatal("two exports of the same spans differ")
	}
	out, _, err := Decode([]byte(body))
	if err != nil || len(out) != 4 {
		t.Fatalf("%v %+v", err, out)
	}
	for _, s := range out {
		if !isHexID(s.TraceID, 32) || !isHexID(s.SpanID, 16) {
			t.Errorf("not OpenTelemetry ids: %+v", s)
		}
	}
	if out[1].ParentID != out[0].SpanID || out[1].TraceID != out[0].TraceID {
		t.Error("a child lost its parent")
	}
	if out[1].SpanID == out[2].SpanID {
		t.Error("the same name in two traces must not become one span id")
	}
	if out[1].Attrs["original_span_id"] != "upstream" || out[1].Attrs["original_trace_id"] != "req-1" {
		t.Errorf("the original ids are gone: %v", out[1].Attrs)
	}
}
