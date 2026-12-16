// Copyright 2026 Yauhen Bichel
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// undocumented are the routes the OpenAPI document leaves out on purpose: the page, its files, the
// cookie exchange only the page uses, and the old address of the document itself.
var undocumented = map[string]bool{
	"/api/v1/session":   true,
	"/api/openapi.json": true,
	"/ui/{name}":        true,
	"/{$}":              true,
}

func TestEveryRouteIsDocumented(t *testing.T) {
	var doc struct {
		Info  struct{ Version string }
		Paths map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal([]byte(openAPI), &doc); err != nil {
		t.Fatalf("the OpenAPI document is not JSON: %v", err)
	}
	if doc.Info.Version != "1" {
		t.Fatalf("info.version is %q; the API under /api/v1/ is version 1", doc.Info.Version)
	}
	s := New(nil, NewBroadcast())
	seen := map[string]bool{}
	for _, rt := range s.routes() {
		if undocumented[rt.path] {
			continue
		}
		seen[rt.path] = true
		if _, ok := doc.Paths[rt.path][strings.ToLower(rt.method)]; !ok {
			t.Errorf("%s %s is served but not in the OpenAPI document", rt.method, rt.path)
		}
	}
	for p := range doc.Paths {
		if !seen[p] {
			t.Errorf("%s is in the OpenAPI document but not served", p)
		}
	}
}

func TestTheAPIIsVersioned(t *testing.T) {
	s := New(nil, NewBroadcast())
	for _, rt := range s.routes() {
		if strings.HasPrefix(rt.path, "/api/") && !strings.HasPrefix(rt.path, "/api/v1/") && rt.path != "/api/openapi.json" {
			t.Errorf("%s %s: API routes live under /api/v1/", rt.method, rt.path)
		}
	}
}

func TestTheOpenAPIDocumentAnswersAtBothAddressesWithoutTheToken(t *testing.T) {
	s, ts := newServer(t)
	s.Token = "made-up-token"
	var bodies []string
	for _, p := range []string{"/api/v1/openapi.json", "/api/openapi.json"} {
		r, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if r.StatusCode != 200 || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			t.Fatalf("%s: %d %s", p, r.StatusCode, r.Header.Get("Content-Type"))
		}
		bodies = append(bodies, string(b))
	}
	if bodies[0] != bodies[1] {
		t.Fatal("the alias serves a different document")
	}
	r, err := http.Get(ts.URL + "/api/v1/stats")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the rest of the API still needs the token: %d", r.StatusCode)
	}
}
