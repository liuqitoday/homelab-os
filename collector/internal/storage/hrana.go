package storage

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
	"sync/atomic"
	"time"
)

// The collector needs read-only transactions, bounded response sizes and a
// single atomic batch per probe. Use the Hrana 3 HTTP subset for these only.
// https://github.com/tursodatabase/libsql/blob/main/docs/HRANA_3_SPEC.md
type client struct {
	url, token  string
	http        *http.Client
	index       atomic.Uint64
	baseline    atomic.Pointer[baseline]
	bulkTimeout time.Duration
}
type stream struct {
	*client
	base, baton string
}
type statement struct {
	SQL  string  `json:"sql"`
	Args []value `json:"args,omitempty"`
	Rows bool    `json:"want_rows"`
}
type step struct {
	Statement statement `json:"stmt"`
	Condition any       `json:"condition,omitempty"`
}
type batch struct {
	Steps []step `json:"steps"`
	Index uint64 `json:"replication_index,omitempty"`
}
type request struct {
	Type  string `json:"type"`
	Batch *batch `json:"batch,omitempty"`
}
type pipeline struct {
	Baton    string    `json:"baton,omitempty"`
	Requests []request `json:"requests"`
}
type response struct {
	Baton   string
	Base    string `json:"base_url"`
	Results []struct {
		Type     string
		Response struct {
			Type   string
			Result struct {
				Steps  []*result                `json:"step_results"`
				Errors []*struct{ Code string } `json:"step_errors"`
				Index  json.RawMessage          `json:"replication_index"`
			}
		}
	}
}

// A server error may contain parameter values. Never forward bodies, URLs,
// routing batons or request headers to the collector's logs.
func (s *stream) send(ctx context.Context, p pipeline) (response, error) {
	var out response
	b, err := json.Marshal(p)
	if err != nil || len(b) > 8<<20 {
		return out, errors.New("invalid or oversized Turso request")
	}
	// Large archive values may take longer than an interactive query. Never
	// extend the caller's deadline, and never hold a live write lock for a download.
	timeout, limit := 5*time.Second, 4<<20
	if len(b) > 128<<10 {
		timeout = 30 * time.Second
	}
	for _, r := range p.Requests {
		if r.Batch == nil {
			continue
		}
		for _, st := range r.Batch.Steps {
			if st.Statement.Rows && st.Statement.SQL == readBaselineSQL {
				timeout, limit = 15*time.Second, 128<<10
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, max(timeout, s.bulkTimeout))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+"/v3/pipeline", bytes.NewReader(b))
	if err != nil {
		return out, errProtocol
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.token)
	res, err := s.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, errors.New("Turso connection unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return out, fmt.Errorf("Turso HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, int64(limit)+1))
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if err != nil || len(data) > limit || json.Unmarshal(data, &out) != nil || len(out.Results) != len(p.Requests) {
		return out, errProtocol
	}
	s.baton = out.Baton
	if out.Base != "" && s.baton != "" {
		u, err := url.Parse(out.Base)
		if err != nil || u.Scheme != "https" || u.User != nil || !tursoHost.MatchString(u.Host) || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			return out, errProtocol
		}
		s.base = "https://" + u.Host
	}
	for i, r := range out.Results {
		if r.Type != "ok" || r.Response.Type != p.Requests[i].Type {
			return out, errors.New("Turso operation rejected")
		}
	}
	return out, nil
}

func (s *stream) close(ctx context.Context) error {
	if s.baton == "" {
		return nil
	}
	_, err := s.send(ctx, pipeline{Baton: s.baton, Requests: []request{{Type: "close"}}})
	return err
}

// Every following statement (including COMMIT) depends on its predecessor.
// A resumed transaction must still be open. An expired stream must never
// turn the remaining statements into independent autocommit writes.
func (s *stream) run(ctx context.Context, stmts []statement, finish bool) (*result, error) {
	b := batch{Index: s.index.Load()}
	for i, stmt := range stmts {
		st := step{Statement: stmt}
		if i > 0 {
			// A statement may have succeeded just as the server rolled back
			// the transaction. Require both the predecessor and an open txn.
			st.Condition = map[string]any{"type": "and", "conds": []any{map[string]any{"type": "ok", "step": i - 1}, map[string]any{"type": "not", "cond": map[string]string{"type": "is_autocommit"}}}}
		} else if s.baton != "" {
			st.Condition = map[string]any{"type": "not", "cond": map[string]string{"type": "is_autocommit"}}
		}
		b.Steps = append(b.Steps, st)
	}
	p := pipeline{Baton: s.baton, Requests: []request{{Type: "batch", Batch: &b}}}
	if finish {
		p.Requests = append(p.Requests, request{Type: "close"})
	}
	r, err := s.send(ctx, p)
	if err != nil {
		return nil, err
	}
	if !finish && s.baton == "" {
		return nil, errProtocol
	}
	br := r.Results[0].Response.Result
	if len(br.Steps) != len(stmts) || len(br.Errors) != len(stmts) {
		return nil, errProtocol
	}
	for i, v := range br.Steps {
		if br.Errors[i] != nil || v == nil {
			return nil, fmt.Errorf("Turso statement %d failed or skipped", i+1)
		}
	}
	if len(br.Index) > 0 && string(br.Index) != "null" {
		n, err := strconv.ParseUint(strings.Trim(string(br.Index), `"`), 10, 64)
		if err != nil {
			return nil, errProtocol
		}
		for old := s.index.Load(); n > old && !s.index.CompareAndSwap(old, n); old = s.index.Load() {
		}
	}
	return br.Steps[len(stmts)-1], nil
}
