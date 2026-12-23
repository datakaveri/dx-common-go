package sql

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

type stubTx struct {
	commits   int
	rollbacks int
}

func (t *stubTx) Query(context.Context, string, ...any) (Rows, error) { return nil, nil }
func (t *stubTx) QueryRow(context.Context, string, ...any) Row        { return nil }
func (t *stubTx) Exec(context.Context, string, ...any) (int64, error) { return 0, nil }
func (t *stubTx) CopyFrom(context.Context, string, []Column, [][]any) (int64, error) {
	return 0, nil
}
func (t *stubTx) Commit(context.Context) error   { t.commits++; return nil }
func (t *stubTx) Rollback(context.Context) error { t.rollbacks++; return nil }

type stubDB struct {
	stubTx
	begins int
}

func (d *stubDB) Begin(context.Context, ...TxOption) (Tx, error) {
	d.begins++
	return &d.stubTx, nil
}
func (d *stubDB) Check(context.Context) error { return nil }
func (d *stubDB) Stats() Stats                { return Stats{} }
func (d *stubDB) Close()                      {}

func TestDoRetryDoesNotReExecuteCommittedTransactionWhenAfterCommitFails(t *testing.T) {
	db := &stubDB{}
	mgr := NewManager(db)

	runs := 0
	serializationErr := MapError(&pgconn.PgError{Code: "40001", Message: "could not serialize access"})
	if !IsRetryable(serializationErr) {
		t.Fatalf("expected 40001 error to be retryable")
	}

	err := mgr.DoRetry(context.Background(), func(ctx context.Context) error {
		runs++
		return AfterCommit(ctx, func(context.Context) error {
			return serializationErr
		})
	})
	if !errors.Is(err, serializationErr) {
		t.Fatalf("DoRetry err = %v, want post-commit error returned", err)
	}
	if runs != 1 || db.commits != 1 {
		t.Fatalf("runs=%d commits=%d; a post-commit hook error must never re-run an already-committed transaction", runs, db.commits)
	}
}

func TestAfterCommitRunsAllHooksOnDetachedContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h := &hooks{}
	hctx := withHooks(ctx, h)

	errA := errors.New("hook A failed")
	errB := errors.New("hook B failed")
	secondSawCancelled := true

	_ = AfterCommit(hctx, func(context.Context) error { return errA })
	_ = AfterCommit(hctx, func(c context.Context) error {
		secondSawCancelled = c.Err() != nil
		return errB
	})

	cancel()
	got := h.run(ctx)
	if !errors.Is(got, errA) || !errors.Is(got, errB) {
		t.Fatalf("expected both hook errors joined, got %v", got)
	}
	if secondSawCancelled {
		t.Fatal("post-commit hooks must receive context.WithoutCancel so cleanup/publish effects finish")
	}
}

func TestQuoteIdentAndSoftDeleteNullSemantics(t *testing.T) {
	if got := quoteIdent(Column("audit.events")); got != `"audit"."events"` {
		t.Errorf("quoteIdent(schema.table) = %q, want %q", got, `"audit"."events"`)
	}

	type row struct {
		ID string `db:"id"`
	}
	repo := NewRepo[row](&stubDB{}, WithTable[row]("audit.events"), WithSoftDelete[row]("deleted_at", "NOW()", nil))
	sqlStr, args := repo.All().build("*")
	if !strings.Contains(sqlStr, `FROM "audit"."events"`) {
		t.Errorf("select SQL = %q, want schema-qualified quoted table", sqlStr)
	}
	if !strings.Contains(sqlStr, `"deleted_at" IS NULL`) || len(args) != 0 {
		t.Errorf("nil active soft-delete rendered %q (args=%v), want IS NULL with 0 args", sqlStr, args)
	}
}

func TestDecodeKeysetCursorPreservesInt64PrecisionAndRejectsComposites(t *testing.T) {
	const bigID int64 = (1 << 53) + 1 // 9007199254740993 — loses precision if decoded as float64
	tok := EncodeKeysetCursor(KeysetCursor{Key: "2026-12-23T00:00:00Z", ID: bigID})
	cur, err := DecodeKeysetCursor(tok)
	if err != nil {
		t.Fatalf("DecodeKeysetCursor: %v", err)
	}
	gotID, ok := cur.ID.(int64)
	if !ok || gotID != bigID {
		t.Fatalf("cur.ID = %T(%v), want int64(%d)", cur.ID, cur.ID, bigID)
	}

	for _, badJSON := range []string{
		`{"k":{"$gt":1},"id":"1"}`,
		`{"k":"a","id":[1,2]}`,
		`{"k":"a","id":"1"} trailing`,
	} {
		badTok := base64.RawURLEncoding.EncodeToString([]byte(badJSON))
		if _, err := DecodeKeysetCursor(badTok); err == nil {
			t.Errorf("expected DecodeKeysetCursor to reject %s", badJSON)
		}
	}
}
