// Copyright 2026 Yauhen Bichel
// SPDX-License-Identifier: Apache-2.0

package server

import "net/http"

// openAPI describes the API for anyone generating a client: served at /api/v1/openapi.json and, as
// before, at /api/openapi.json. Written by hand and kept short; the README's table says the same in prose.
// TestEveryRouteIsDocumented keeps it in step with the routes.
const openAPI = `{
  "openapi": "3.1.0",
  "info": {"title": "llm-hops", "version": "1", "description": "Every hop of a request through a local LLM system. Times are milliseconds since the Unix epoch.",
           "license": {"name": "Apache-2.0"}},
  "servers": [{"url": "/"}],
  "components": {
    "securitySchemes": {"bearer": {"type": "http", "scheme": "bearer"}},
    "schemas": {
      "Span": {"type": "object", "required": ["trace_id", "start_ms"],
        "properties": {"trace_id": {"type": "string"}, "span_id": {"type": "string"}, "parent_id": {"type": ["string", "null"]},
          "service": {"type": "string"}, "name": {"type": "string"}, "start_ms": {"type": "integer"}, "end_ms": {"type": "integer"},
          "status": {"type": "string", "enum": ["ok", "error"]},
          "attrs": {"type": "object", "additionalProperties": {"type": ["string", "number", "boolean", "null"]},
                    "description": "flat; never prompt or completion text. Names the page understands: client, model, role, wire, backend, provider, status_code, queue_ms, ttft_ms, prompt_tokens, completion_tokens, tok_per_s, error, rule, cache"}}},
      "TraceSummary": {"type": "object", "properties": {"trace_id": {"type": "string"}, "start_ms": {"type": "integer"}, "end_ms": {"type": "integer"},
        "duration_ms": {"type": "integer"}, "service": {"type": "string"}, "name": {"type": "string"}, "status": {"type": "string"}, "spans": {"type": "integer"}, "attrs": {"type": "object"}}}
    }
  },
  "security": [{"bearer": []}, {}],
  "paths": {
    "/api/v1/spans": {"post": {"summary": "Send spans", "requestBody": {"required": true, "content": {"application/json": {"schema": {"oneOf": [
        {"type": "array", "items": {"$ref": "#/components/schemas/Span"}}, {"type": "object", "properties": {"spans": {"type": "array", "items": {"$ref": "#/components/schemas/Span"}}}}]}}}},
      "responses": {"200": {"description": "accepted, rejected (with errors: why, the first few reasons), the trace ids touched; dropped and a note when a trace was at max_spans_per_trace. Ids are at most 64 bytes; a span with a longer one is rejected, not shortened. A span sent again with the same trace_id and span_id replaces the stored one"}}}},
    "/v1/traces": {"post": {"summary": "OpenTelemetry OTLP/JSON traces (any OTel SDK's OTLP HTTP exporter, JSON encoding)",
      "responses": {"200": {"description": "accepted and skipped counts"}}}},
    "/api/v1/traces": {"get": {"summary": "Trace summaries, newest first (or slowest first with sort=duration)", "parameters": [
        {"name": "since", "in": "query", "schema": {"type": "integer"}}, {"name": "until", "in": "query", "schema": {"type": "integer"}},
        {"name": "limit", "in": "query", "schema": {"type": "integer", "maximum": 5000}}, {"name": "model", "in": "query", "schema": {"type": "string"}},
        {"name": "client", "in": "query", "schema": {"type": "string"}}, {"name": "service", "in": "query", "schema": {"type": "string"}},
        {"name": "status", "in": "query", "schema": {"type": "string", "enum": ["ok", "error"]}}, {"name": "min_ms", "in": "query", "schema": {"type": "integer"}},
        {"name": "q", "in": "query", "schema": {"type": "string", "maxLength": 200}},
        {"name": "sort", "in": "query", "schema": {"type": "string", "enum": ["start", "duration"]}, "description": "start: newest first (default); duration: slowest first over the whole window"},
        {"name": "offset", "in": "query", "schema": {"type": "integer"}, "description": "rows to skip, for the next page"},
        {"name": "count", "in": "query", "schema": {"type": "string", "enum": ["1"]}, "description": "1: also answer total, how many traces match"},
        {"name": "kind", "in": "query", "schema": {"type": "string"}, "description": "empty: requests only; load; unload; any"}],
      "responses": {"200": {"description": "traces", "content": {"application/json": {"schema": {"type": "object", "properties": {"traces": {"type": "array", "items": {"$ref": "#/components/schemas/TraceSummary"}}, "total": {"type": "integer", "description": "with count=1"}}}}}}}}},
    "/api/v1/traces/{id}": {"get": {"summary": "One trace: summary and every span", "parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}},
        {"name": "max_spans", "in": "query", "schema": {"type": "integer"}, "description": "only the first so many spans by start time; trace.spans still says how many there are"}],
      "responses": {"200": {"description": "trace and spans"}, "404": {"description": "no such trace"}}}},
    "/api/v1/stats": {"get": {"summary": "Counts, percentiles, per hop, per model, per backend (local or cloud), requests per bucket", "parameters": [
        {"name": "since", "in": "query", "schema": {"type": "integer"}}, {"name": "until", "in": "query", "schema": {"type": "integer"}}, {"name": "bucket_ms", "in": "query", "schema": {"type": "integer"}}],
      "responses": {"200": {"description": "stats"}}}},
    "/api/v1/flow": {"get": {"summary": "Services and the aggregated hops between them", "responses": {"200": {"description": "services and edges"}}}},
    "/api/v1/facets": {"get": {"summary": "Distinct values of model, client, wire, role, service in a window", "responses": {"200": {"description": "facets"}}}},
    "/api/v1/stream": {"get": {"summary": "Server-sent events: one per trace touched", "responses": {"200": {"description": "text/event-stream"}}}},
    "/api/v1/loads": {"get": {"summary": "Model loads in a window, oldest first, plus the last one before it (what was loaded when the window opened): the model timeline", "parameters": [
        {"name": "since", "in": "query", "schema": {"type": "integer"}}, {"name": "until", "in": "query", "schema": {"type": "integer"}}],
      "responses": {"200": {"description": "since_ms, until_ms and loads"}}}},
    "/api/v1/health": {"get": {"summary": "Liveness (never needs the token)", "security": [], "responses": {"200": {"description": "ok"}}}},
    "/api/v1/openapi.json": {"get": {"summary": "This document (never needs the token); /api/openapi.json is an alias", "security": [], "responses": {"200": {"description": "OpenAPI 3.1"}}}},
    "/metrics": {"get": {"summary": "Prometheus text: the last five minutes", "responses": {"200": {"description": "text/plain"}}}}
  }
}`

func (s *Server) openapi(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write([]byte(openAPI))
}
