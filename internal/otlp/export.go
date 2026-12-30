// Copyright 2026 Yauhen Bichel
// SPDX-License-Identifier: Apache-2.0

package otlp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/YauhenBichel/llm-hops/internal/model"
)

// ownPrefix marks the attributes OpenTelemetry has no name for (queue_ms, backend, tok_per_s, ...).
const ownPrefix = "llm_hops."

// exportNames gives the page's attributes their OpenTelemetry names: genAI read backwards. Where the
// conventions renamed an attribute both names are sent, because backends still read the older one.
var exportNames = map[string][]string{
	"model":             {"gen_ai.request.model", "gen_ai.response.model"},
	"provider":          {"gen_ai.provider.name", "gen_ai.system"},
	"prompt_tokens":     {"gen_ai.usage.input_tokens"},
	"completion_tokens": {"gen_ai.usage.output_tokens"},
	"status_code":       {"http.response.status_code"},
	"error":             {"error.type"},
	"client":            {"enduser.id"},
}

// OTLP's numbers for the kind of a span and for a failed one.
const (
	kindInternal = 1
	kindServer   = 2
	kindClient   = 3
	statusError  = 2
)

type outValue struct {
	String *string  `json:"stringValue,omitempty"`
	Int    *string  `json:"intValue,omitempty"` // OTLP/JSON writes 64-bit integers as strings
	Double *float64 `json:"doubleValue,omitempty"`
	Bool   *bool    `json:"boolValue,omitempty"`
}

type outAttr struct {
	Key   string   `json:"key"`
	Value outValue `json:"value"`
}

type outStatus struct {
	Code int `json:"code,omitempty"`
}

type outSpan struct {
	TraceID      string    `json:"traceId"`
	SpanID       string    `json:"spanId"`
	ParentSpanID string    `json:"parentSpanId,omitempty"`
	Name         string    `json:"name"`
	Kind         int       `json:"kind"`
	Start        string    `json:"startTimeUnixNano"`
	End          string    `json:"endTimeUnixNano"`
	Attributes   []outAttr `json:"attributes,omitempty"`
	Status       outStatus `json:"status"`
}

type outScope struct {
	Scope struct {
		Name string `json:"name"`
	} `json:"scope"`
	Spans []outSpan `json:"spans"`
}

type outResource struct {
	Resource struct {
		Attributes []outAttr `json:"attributes"`
	} `json:"resource"`
	ScopeSpans []outScope `json:"scopeSpans"`
}

// Encode is Decode's inverse: spans as one OTLP/JSON ExportTraceServiceRequest, a resource per service.
// Attributes that would carry prompt or completion text are left out here too, whatever put them there.
func Encode(spans []model.Span) ([]byte, error) {
	out := struct {
		ResourceSpans []outResource `json:"resourceSpans"`
	}{ResourceSpans: []outResource{}}
	at := map[string]int{}
	for _, s := range spans {
		i, ok := at[s.Service]
		if !ok {
			i = len(out.ResourceSpans)
			at[s.Service] = i
			var r outResource
			r.Resource.Attributes = []outAttr{attr("service.name", s.Service)}
			r.ScopeSpans = make([]outScope, 1)
			r.ScopeSpans[0].Scope.Name = "llm-hops"
			out.ResourceSpans = append(out.ResourceSpans, r)
		}
		scope := &out.ResourceSpans[i].ScopeSpans[0]
		scope.Spans = append(scope.Spans, encodeSpan(s))
	}
	return json.Marshal(out)
}

func encodeSpan(s model.Span) outSpan {
	o := outSpan{TraceID: traceID(s.TraceID), SpanID: spanID(s.TraceID, s.SpanID), Name: s.Name,
		Kind: kindInternal, Start: unixNano(s.StartMS), End: unixNano(max(s.StartMS, s.EndMS))}
	attrs := exportAttrs(s.Attrs)
	if s.ParentID == "" {
		o.Kind = kindServer
	} else {
		o.ParentSpanID = spanID(s.TraceID, s.ParentID)
	}
	if s.Name == "upstream" { // the hop that is the model call itself
		o.Kind = kindClient
		if _, ok := attrs["gen_ai.operation.name"]; !ok {
			attrs["gen_ai.operation.name"] = "chat"
		}
	}
	if s.Status == "error" {
		o.Status.Code = statusError
	}
	if !strings.EqualFold(o.TraceID, s.TraceID) {
		attrs[ownPrefix+"original_trace_id"] = s.TraceID
	}
	if !strings.EqualFold(o.SpanID, s.SpanID) {
		attrs[ownPrefix+"original_span_id"] = s.SpanID
	}
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if a := attr(k, attrs[k]); a.Value != (outValue{}) {
			o.Attributes = append(o.Attributes, a)
		}
	}
	return o
}

// exportAttrs renames a span's attributes. A name with a dot in it is somebody's convention already and
// stays; the page's own values win over such a name when both are there.
func exportAttrs(in model.Attrs) map[string]any {
	out := make(map[string]any, len(in)+4)
	for k, v := range in {
		if isDropped(strings.TrimPrefix(k, ownPrefix)) || exportNames[k] != nil {
			continue
		}
		if !strings.Contains(k, ".") {
			k = ownPrefix + k
		}
		out[k] = v
	}
	for k, names := range exportNames {
		if v := in[k]; v != nil {
			for _, name := range names {
				out[name] = v
			}
		}
	}
	// what the client asked for, when a router chose another model
	if v := in["requested_model"]; v != nil && in["model"] != nil {
		out["gen_ai.request.model"] = v
	}
	return out
}

func attr(key string, v any) outAttr {
	a := outAttr{Key: key}
	switch t := v.(type) {
	case string:
		a.Value.String = &t
	case bool:
		a.Value.Bool = &t
	case float64:
		// a rate stays a double when it happens to be whole: one attribute, one type
		if t == math.Trunc(t) && math.Abs(t) < 1<<53 && !strings.HasSuffix(key, "_per_s") {
			n := strconv.FormatInt(int64(t), 10)
			a.Value.Int = &n
		} else {
			a.Value.Double = &t
		}
	}
	return a
}

func unixNano(ms int64) string { return strconv.FormatInt(ms*1_000_000, 10) }

// OpenTelemetry's ids are 16 and 8 bytes in hex and never zero, and a collector refuses the whole request
// for one that is not. llm-hops takes any string ("upstream" under every request, say), so other ids are
// hashed: always to the same id, and a span's together with its trace's, so equal names stay apart.
func traceID(id string) string {
	if isHexID(id, 32) {
		return strings.ToLower(id)
	}
	return hashID(16, "trace", id)
}

func spanID(trace, id string) string {
	if isHexID(id, 16) {
		return strings.ToLower(id)
	}
	return hashID(8, "span", trace, id)
}

func hashID(n int, parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:n])
}

func isHexID(id string, length int) bool {
	if len(id) != length || strings.Trim(id, "0") == "" {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}
