// Copyright 2026 Yauhen Bichel
// SPDX-License-Identifier: Apache-2.0

// Package exporter sends stored spans on to an OpenTelemetry Collector, or to anything else that takes
// OTLP/JSON over HTTP. Delivery is at least once: a span can arrive twice, always with the same ids.
package exporter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/YauhenBichel/llm-hops/internal/model"
	"github.com/YauhenBichel/llm-hops/internal/otlp"
	"github.com/YauhenBichel/llm-hops/internal/store"
)

const (
	batchSize   = 512 // OpenTelemetry's own default for a batch
	postTimeout = 30 * time.Second
	// maxRefused is how many requests one batch may cost while the target has accepted none of its spans.
	maxRefused    = 20
	maxRetryAfter = 5 * time.Minute
)

// Client posts spans to one target.
type Client struct {
	url     string
	headers http.Header
	http    *http.Client
}

// NewClient checks the target and the headers (OTEL_EXPORTER_OTLP_HEADERS: name=value, comma-separated,
// percent-encoded). A URL without a path gets OTLP's own, /v1/traces.
func NewClient(target, headers string) (*Client, error) {
	u, err := url.Parse(target)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		// the URL is not repeated: it may hold a password
		return nil, errors.New("the OTLP target must be a URL such as http://127.0.0.1:4318")
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/v1/traces"
	}
	h, err := parseHeaders(headers)
	if err != nil {
		return nil, err
	}
	h.Set("Content-Type", "application/json")
	return &Client{url: u.String(), headers: h, http: &http.Client{
		Timeout: postTimeout,
		// a redirect would carry the headers, and so the key in them, to another address
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// Host is the target's address, for the log: the URL itself may hold a key.
func (c *Client) Host() string {
	u, err := url.Parse(c.url)
	if err != nil {
		return ""
	}
	return u.Host
}

func parseHeaders(s string) (http.Header, error) {
	h := http.Header{}
	for i, pair := range strings.Split(s, ",") {
		if strings.TrimSpace(pair) == "" {
			continue
		}
		name, value, ok := strings.Cut(pair, "=")
		name = strings.TrimSpace(name)
		value, err := url.PathUnescape(strings.TrimSpace(value))
		if !ok || err != nil || name == "" || strings.ContainsAny(name, " \t\r\n:\"") || strings.ContainsAny(value, "\r\n\x00") {
			return nil, fmt.Errorf("OTEL_EXPORTER_OTLP_HEADERS: entry %d is not name=value", i+1) // never the value: it is a key
		}
		h.Set(name, value)
	}
	return h, nil
}

// refusedError is an answer about the data: sending the same body again gets the same answer.
type refusedError struct{ error }

// waitError is a failure with the target's own word on when to come back.
type waitError struct {
	error
	after time.Duration
}

// post sends spans once. It returns how many of them the target said it rejected.
func (c *Client) post(ctx context.Context, spans []model.Span) (rejected int, err error) {
	body, err := otlp.Encode(spans)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header = c.headers.Clone()
	resp, err := c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) { // without the URL, which may hold a key
			err = ue.Err
		}
		return 0, err
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 == 2 {
		return min(rejectedSpans(answer), len(spans)), nil
	}
	err = fmt.Errorf("the target answered %s: %.200q", resp.Status, answer)
	switch resp.StatusCode {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return 0, refusedError{err}
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		if s, e := strconv.Atoi(resp.Header.Get("Retry-After")); e == nil && s > 0 {
			return 0, waitError{err, min(time.Duration(min(s, 3600))*time.Second, maxRetryAfter)}
		}
	}
	return 0, err
}

// rejectedSpans reads partialSuccess.rejectedSpans, a 64-bit integer and so a string or a number.
func rejectedSpans(answer []byte) int {
	var a struct {
		PartialSuccess struct {
			RejectedSpans any `json:"rejectedSpans"`
		} `json:"partialSuccess"`
	}
	_ = json.Unmarshal(answer, &a) // an empty or foreign body: nothing was reported
	switch t := a.PartialSuccess.RejectedSpans.(type) {
	case string:
		n, _ := strconv.Atoi(t)
		return max(0, n)
	case float64:
		return int(max(0, min(t, 1<<30)))
	}
	return 0
}

// delivery is what became of a batch.
type delivery struct {
	done     []int64 // finished with: accepted, or refused for good
	sent     int
	rejected int
	err      error // why the rest was not delivered
}

// deliver sends a batch. When the target refuses it, one bad span must not hold up the others: the batch is
// halved until the bad ones stand alone. They are given up only if the target took another span of the same
// batch; a target that takes none is misconfigured, and then nothing may be thrown away.
func (c *Client) deliver(ctx context.Context, batch []store.Queued) delivery {
	var d delivery
	var alone []int64
	parts := [][]store.Queued{batch} // breadth first, so a good half is found in the first few requests
	for tries := 1; len(parts) > 0; tries++ {
		part := parts[0]
		parts = parts[1:]
		spans := make([]model.Span, len(part))
		for i, q := range part {
			spans[i] = q.Span
		}
		rejected, err := c.post(ctx, spans)
		if err == nil {
			for _, q := range part {
				d.done = append(d.done, q.Seq)
			}
			d.sent += len(part) - rejected
			d.rejected += rejected
			continue
		}
		var refused refusedError
		if !errors.As(err, &refused) || (len(d.done) == 0 && tries >= maxRefused) {
			d.err = err
			break
		}
		if len(part) == 1 {
			alone = append(alone, part[0].Seq)
			d.err = err
			continue
		}
		parts = append(parts, part[:len(part)/2], part[len(part)/2:])
	}
	if len(d.done) > 0 && len(alone) > 0 {
		d.done = append(d.done, alone...)
		d.rejected += len(alone)
		var refused refusedError
		if errors.As(d.err, &refused) {
			d.err = nil
		}
	}
	return d
}
