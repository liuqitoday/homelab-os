package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"time"
)

type connector struct {
	c        *client
	readOnly bool
}

func (c *connector) Connect(context.Context) (driver.Conn, error) { return &conn{connector: c}, nil }
func (c *connector) Driver() driver.Driver                        { return c }
func (c *connector) Open(string) (driver.Conn, error)             { return c.Connect(context.Background()) }
func Remote(db *sql.DB) bool                                      { _, ok := db.Driver().(*connector); return ok }

type conn struct {
	*connector
	tx *transaction
}

func (c *conn) Close() error { return nil }
func (c *conn) Ping(ctx context.Context) error {
	r, err := c.QueryContext(ctx, "SELECT 1", nil)
	if err != nil {
		return err
	}
	return r.Close()
}
func (c *conn) Begin() (driver.Tx, error) { return c.BeginTx(context.Background(), driver.TxOptions{}) }
func (c *conn) BeginTx(ctx context.Context, o driver.TxOptions) (driver.Tx, error) {
	if o.Isolation != 0 || c.tx != nil || (c.readOnly && !o.ReadOnly) {
		return nil, errors.New("unsupported Turso transaction")
	}
	begin := "BEGIN IMMEDIATE"
	if o.ReadOnly {
		begin = "BEGIN DEFERRED"
	}
	c.tx = &transaction{conn: c, stream: stream{client: c.c, base: c.c.url}, ctx: ctx, readOnly: o.ReadOnly, pending: []statement{{SQL: begin}}}
	return c.tx, nil
}

type transaction struct {
	*conn
	stream
	ctx      context.Context
	readOnly bool
	pending  []statement
	size     int
	failed   error
}

func (t *transaction) flush(ctx context.Context, finish bool) (*result, error) {
	if t.failed != nil {
		return nil, t.failed
	}
	r, err := t.run(ctx, t.pending, finish)
	t.pending = nil
	t.size = 0
	t.failed = err
	return r, err
}
func (t *transaction) Commit() error {
	defer t.Rollback()
	t.pending = append(t.pending, statement{SQL: "COMMIT"})
	_, err := t.flush(t.ctx, true)
	return err
}
func (t *transaction) Rollback() error {
	t.conn.tx = nil
	// Closing a stream with an open transaction rolls it back.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return t.stream.close(ctx)
}
func bind(q string, a []driver.NamedValue) (statement, int, error) {
	s := statement{SQL: q}
	size := len(q) + 128
	for _, arg := range a {
		if arg.Name != "" {
			return s, 0, errors.New("expected positional parameter")
		}
		v, err := encode(arg.Value)
		if err != nil {
			return s, 0, err
		}
		size += 64
		if str, ok := v.Value.(string); ok {
			size += len(str)
		}
		if v.Base64 != nil {
			size += len(*v.Base64)
		}
		s.Args = append(s.Args, v)
	}
	return s, size, nil
}
func (c *conn) QueryContext(ctx context.Context, q string, a []driver.NamedValue) (driver.Rows, error) {
	if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(q)), "SELECT ") {
		return nil, errors.New("expected a SELECT query")
	}
	st, _, err := bind(q, a)
	if err != nil {
		return nil, err
	}
	st.Rows = true
	if c.tx != nil {
		c.tx.pending = append(c.tx.pending, st)
		return c.tx.flush(ctx, false)
	}
	s := stream{client: c.c, base: c.c.url}
	return s.run(ctx, []statement{st}, true)
}

// The collector never consumes results from transactional writes. Delay them
// until the next read, the batch limit or COMMIT, where errors are observed.
func (c *conn) ExecContext(ctx context.Context, q string, a []driver.NamedValue) (driver.Result, error) {
	if c.readOnly || (c.tx != nil && c.tx.readOnly) {
		return nil, errors.New("read-only Turso connection")
	}
	st, n, err := bind(q, a)
	if err != nil {
		return nil, err
	}
	if t := c.tx; t != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		t.pending = append(t.pending, st)
		t.size += n
		if len(t.pending) >= 128 || t.size >= 512<<10 {
			_, err = t.flush(ctx, false)
		}
		return driver.ResultNoRows, err
	}
	s := stream{client: c.c, base: c.c.url}
	r, err := s.run(ctx, []statement{st}, true)
	if err != nil {
		return nil, err
	}
	return driver.RowsAffected(r.Affected), nil
}

type prepared struct {
	*conn
	q string
}

func (c *conn) Prepare(q string) (driver.Stmt, error)          { return &prepared{c, q}, nil }
func (p *prepared) NumInput() int                              { return -1 }
func (p *prepared) Exec([]driver.Value) (driver.Result, error) { return nil, driver.ErrSkip }
func (p *prepared) Query([]driver.Value) (driver.Rows, error)  { return nil, driver.ErrSkip }
func (p *prepared) ExecContext(ctx context.Context, a []driver.NamedValue) (driver.Result, error) {
	return p.conn.ExecContext(ctx, p.q, a)
}
