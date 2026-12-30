// Copyright 2026 Yauhen Bichel
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/YauhenBichel/llm-hops/internal/model"
)

// The spans still to be exported. A row is written in the transaction that stores its span, so neither a
// crash nor a target that is down for a day loses one. seq names one version of a span: storing the span
// again gives its row a new seq, so a confirmation for the old version cannot remove the new one. (A cursor
// over the rowid of `spans` would not do: a prune lets SQLite use rowids again and a vacuum renumbers them.)
const queueSchema = `
CREATE TABLE IF NOT EXISTS export_queue (
  seq      INTEGER PRIMARY KEY AUTOINCREMENT,
  trace_id TEXT NOT NULL,
  span_id  TEXT NOT NULL,
  at_ms    INTEGER NOT NULL,
  UNIQUE (trace_id, span_id)
);
CREATE INDEX IF NOT EXISTS export_queue_at ON export_queue(at_ms);
CREATE INDEX IF NOT EXISTS export_queue_trace ON export_queue(trace_id, at_ms);
`

const enqueue = "INSERT OR REPLACE INTO export_queue (trace_id, span_id, at_ms) VALUES (?,?,?)"

// maxSettles is after how many settle times a trace that keeps getting spans is exported anyway.
const maxSettles = 10

// Queued is a span waiting to be exported.
type Queued struct {
	Seq  int64 // this version of the span, for Exported
	Span model.Span
}

// QueuedSpans returns up to limit spans to export, oldest first. A trace is ready when nothing was added to
// it for settleMS, so that a hop which arrives late, or replaces an earlier version, still travels with it;
// a trace that never goes quiet is sent after ten times that.
func (s *Store) QueuedSpans(ctx context.Context, nowMS, settleMS int64, limit int) ([]Queued, error) {
	quiet, overdue := nowMS-settleMS, nowMS-maxSettles*settleMS
	rows, err := s.rdb.QueryContext(ctx, "SELECT q.seq,s.trace_id,s.span_id,COALESCE(s.parent_id,''),s.service,s.name,s.start_ms,s.end_ms,s.status,s.attrs "+
		"FROM export_queue q JOIN spans s ON s.trace_id = q.trace_id AND s.span_id = q.span_id "+
		"WHERE q.at_ms <= ? AND (NOT EXISTS (SELECT 1 FROM export_queue n WHERE n.trace_id = q.trace_id AND n.at_ms > ?) "+
		"OR EXISTS (SELECT 1 FROM export_queue o WHERE o.trace_id = q.trace_id AND o.at_ms <= ?)) "+
		"ORDER BY q.at_ms, q.seq LIMIT ?", quiet, quiet, overdue, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Queued
	for rows.Next() {
		var q Queued
		var attrs string
		sp := &q.Span
		if err := rows.Scan(&q.Seq, &sp.TraceID, &sp.SpanID, &sp.ParentID, &sp.Service, &sp.Name, &sp.StartMS, &sp.EndMS, &sp.Status, &attrs); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(attrs), &sp.Attrs); err != nil {
			return nil, fmt.Errorf("span %s/%s: %w", sp.TraceID, sp.SpanID, err)
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// Exported takes the given versions off the queue. A span stored again since it was read stays queued.
func (s *Store) Exported(seqs []int64) error {
	if len(seqs) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after Commit
	stmt, err := tx.Prepare("DELETE FROM export_queue WHERE seq = ?")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, seq := range seqs {
		if _, err := stmt.Exec(seq); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ExportQueue says how many spans wait to be exported and when the oldest was stored (0 when none waits).
func (s *Store) ExportQueue(ctx context.Context) (waiting, oldestMS int64, err error) {
	err = s.rdb.QueryRowContext(ctx, "SELECT count(*), COALESCE(min(at_ms), 0) FROM export_queue").Scan(&waiting, &oldestMS)
	return waiting, oldestMS, err
}

// ExportLost is how many spans were pruned, since the process started, before they could be exported.
func (s *Store) ExportLost() int64 { return s.exportLost.Load() }

// dequeuePruned forgets the queued spans of the traces that are about to be pruned and says how many.
func dequeuePruned(tx *sql.Tx, cutoffMS int64) (int64, error) {
	r, err := tx.Exec("DELETE FROM export_queue WHERE trace_id IN (SELECT trace_id FROM traces WHERE start_ms < ?)", cutoffMS)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}
