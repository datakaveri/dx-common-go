package pgx_test

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/datakaveri/dx-common-go/dxtest/containers"
	"github.com/datakaveri/dx-common-go/platform/database/sql"
	pgxsql "github.com/datakaveri/dx-common-go/platform/database/sql/pgx"
	"github.com/datakaveri/dx-common-go/platform/errors"
)

// queries mimics what sqlc's pgx/v5 generator emits, so the adapter is
// exercised through exactly the calls generated code makes.
type queries struct{ db pgxsql.DBTX }

const listNames = `-- name: ListNames :many
SELECT name FROM sqlc_widget WHERE owner = $1 ORDER BY name`

func (q queries) listNames(ctx context.Context, owner string) ([]string, error) {
	rows, err := q.db.Query(ctx, listNames, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (q queries) countFor(ctx context.Context, owner string) (int64, error) {
	var n int64
	err := q.db.QueryRow(ctx, "-- name: CountFor :one\nSELECT count(*) FROM sqlc_widget WHERE owner = $1", owner).Scan(&n)
	return n, err
}

func (q queries) rename(ctx context.Context, owner, name string) (int64, error) {
	tag, err := q.db.Exec(ctx, "-- name: Rename :execrows\nUPDATE sqlc_widget SET name = $2 WHERE owner = $1", owner, name)
	return tag.RowsAffected(), err
}

func (q queries) add(ctx context.Context, name, owner string) error {
	_, err := q.db.Exec(ctx, "-- name: Add :exec\nINSERT INTO sqlc_widget (name, owner) VALUES ($1, $2)", name, owner)
	return err
}

func TestSQLCAdapter(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open(ctx, sql.Config{DSN: containers.Postgres(t).DSN})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if _, err := db.Exec(ctx, `DROP TABLE IF EXISTS sqlc_widget;
		CREATE TABLE sqlc_widget (name text PRIMARY KEY, owner text NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec(context.Background(), `DROP TABLE IF EXISTS sqlc_widget`) })

	q := queries{db: pgxsql.SQLC(db)}
	for _, n := range []string{"b", "a"} {
		if err := q.add(ctx, n, "ann"); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := q.listNames(ctx, "ann"); err != nil || len(got) != 2 || got[0] != "a" {
		t.Fatalf(":many = %v, %v", got, err)
	}
	if n, err := q.countFor(ctx, "ann"); err != nil || n != 2 {
		t.Fatalf(":one = %d, %v", n, err)
	}

	// A duplicate keeps the platform's error mapping.
	if err := q.add(ctx, "a", "bob"); !errors.IsConflict(err) {
		t.Fatalf("duplicate = %v, want a Conflict", err)
	}

	// Inside Manager.Do the generated query joins the transaction: the
	// rename is visible within it and gone after the rollback.
	rollback := stderrors.New("roll back")
	err = sql.NewManager(db).Do(ctx, func(ctx context.Context) error {
		if err := q.add(ctx, "c", "cat"); err != nil {
			return err
		}
		if n, err := q.rename(ctx, "cat", "d"); err != nil || n != 1 {
			t.Errorf(":execrows in tx = %d, %v", n, err)
		}
		if got, _ := q.listNames(ctx, "cat"); len(got) != 1 || got[0] != "d" {
			t.Errorf("in-tx read = %v", got)
		}
		return rollback
	})
	if !stderrors.Is(err, rollback) {
		t.Fatalf("tx = %v", err)
	}
	if got, _ := q.listNames(ctx, "cat"); len(got) != 0 {
		t.Fatalf("rolled-back rows are visible: %v", got)
	}
}
