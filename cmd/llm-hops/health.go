// Copyright 2026 Yauhen Bichel
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// health asks a server whether it is up: exit 0 when GET /api/v1/health answers ok. It is what the
// Docker image's HEALTHCHECK runs, since the distroless image has no shell and no curl. The health
// route never needs the token, so none is sent.
func health(args []string) error {
	fs := flag.NewFlagSet("health", flag.ExitOnError)
	to := fs.String("to", "http://127.0.0.1:11602", "the llm-hops server")
	timeout := fs.Duration("timeout", 3*time.Second, "how long to wait for the answer")
	quiet := fs.Bool("q", false, "print nothing when the server is up")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("health takes no arguments")
	}
	line, err := checkHealth(&http.Client{Timeout: *timeout}, *to)
	if err != nil {
		return err
	}
	if !*quiet {
		fmt.Println(line)
	}
	return nil
}

// checkHealth returns a one-line summary when the server answers ok, or why it does not.
func checkHealth(hc *http.Client, base string) (string, error) {
	url := strings.TrimRight(base, "/") + "/api/v1/health"
	r, err := hc.Get(url)
	if err != nil {
		return "", fmt.Errorf("health: %w", err)
	}
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		return "", fmt.Errorf("health: reading %s: %w", url, err)
	}
	if r.StatusCode != http.StatusOK {
		return "", fmt.Errorf("health: %s answered %d", url, r.StatusCode)
	}
	var h struct {
		OK      bool    `json:"ok"`
		DB      string  `json:"db"`
		UptimeS float64 `json:"uptime_s"`
	}
	if err := json.Unmarshal(body, &h); err != nil {
		return "", fmt.Errorf("health: %s did not answer JSON: %w", url, err)
	}
	if !h.OK {
		return "", fmt.Errorf("health: %s answered ok=false (db %q)", url, h.DB)
	}
	return fmt.Sprintf("ok: %s, db %s, up %.0f s", base, h.DB, h.UptimeS), nil
}
