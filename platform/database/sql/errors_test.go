package sql_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/datakaveri/dx-common-go/platform/database/sql"
	"github.com/datakaveri/dx-common-go/platform/errors"
)

func TestMapErrorForeignKeys(t *testing.T) {
	for name, c := range map[string]struct {
		code, msg string
		want      errors.Code
	}{
		"points at nothing": {"23503", `insert or update on table "child" violates foreign key constraint "fk"`, errors.CodeValidation},
		"still referenced":  {"23503", `update or delete on table "parent" violates foreign key constraint "fk" on table "child"`, errors.CodeConflict},
		"restricted":        {"23001", `update or delete on table "parent" violates RESTRICT setting of foreign key constraint "fk" on table "child"`, errors.CodeConflict},
		"no message":        {"23503", "", errors.CodeValidation},
	} {
		if got := errors.CodeOf(sql.MapError(&pgconn.PgError{Code: c.code, Message: c.msg})); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// The same two against a real server, whose wording the mapping relies on.
func TestForeignKeyErrorsFromPostgres(t *testing.T) {
	ctx, db := context.Background(), newDB(t)
	for _, q := range []string{
		"CREATE TABLE fk_parent (id int PRIMARY KEY)",
		"CREATE TABLE fk_child (parent_id int REFERENCES fk_parent(id))",
		"INSERT INTO fk_parent VALUES (1)",
		"INSERT INTO fk_child VALUES (1)",
	} {
		if _, err := db.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	t.Cleanup(func() { _, _ = db.Exec(ctx, "DROP TABLE fk_child, fk_parent") })
	if _, err := db.Exec(ctx, "DELETE FROM fk_parent WHERE id = 1"); !errors.IsConflict(err) {
		t.Errorf("deleting a referenced row: %v, want a conflict", err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO fk_child VALUES (2)"); !errors.IsValidation(err) {
		t.Errorf("referring to a missing row: %v, want a validation error", err)
	}
}
