package repo

import (
	"fmt"
	"strconv"
)

const cols = "id, name"

func reported(where, order string, n, limit int) []string {
	return []string{
		// Postgres bind parameters.
		`SELECT id FROM t WHERE user_id = $1 ORDER BY id LIMIT $2 OFFSET $3`, // want `hand-written SQL paging`
		// A format verb that becomes the parameter number.
		fmt.Sprintf(`SELECT %s FROM t%s%s LIMIT $%d OFFSET $%d`, cols, where, order, n+1, n+2), // want `hand-written SQL paging`
		// The value itself formatted in.
		fmt.Sprintf("SELECT * FROM t LIMIT %d", limit), // want `hand-written SQL paging`
		// ? and named parameters, upper-case keyword without SELECT in the literal.
		"ORDER BY id LIMIT ? OFFSET ?", // want `hand-written SQL paging`
		" OFFSET @offset",              // want `hand-written SQL paging`
		// Lower-case SQL still counts when the literal is a query.
		"select id from t limit $1 offset $2", // want `hand-written SQL paging`
		// The keyword at the end of a literal with the value appended.
		"SELECT id FROM t" + " LIMIT " + strconv.Itoa(limit), // want `hand-written SQL paging`
		(" OFFSET ") + strconv.Itoa(n),                       // want `hand-written SQL paging`
	}
}

func notReported(limit int) []any {
	return []any{
		// A constant LIMIT is not paging.
		"SELECT id FROM t WHERE email = $1 LIMIT 1",
		// Prose: lower case and no SELECT.
		fmt.Errorf("size exceeds the limit %d", limit),
		"rate limit ?",
		// The keyword at the end, but nothing appended.
		"SELECT id FROM t LIMIT",
		// Appended, but the literal is prose.
		"over the limit " + strconv.Itoa(limit),
		// Raw identifiers that only contain the word.
		"SELECT limits, offsets FROM quota",
	}
}

func allowed(limit int) []string {
	return []string{
		//dxvet:allow sqlpaging report rows are jsonb views, no dxsql Repo yet (Phase 5)
		fmt.Sprintf("SELECT to_jsonb(t) FROM r t LIMIT $%d", limit),
		"SELECT 1 LIMIT $1", //dxvet:allow sqlpaging same-line form
	}
}

func directives() string {
	//dxvet:allow sqlpaging nothing here pages // want `suppresses nothing here`
	a := "SELECT 1"
	/* want `needs a reason` */ //dxvet:allow sqlpaging
	b := "SELECT id FROM t LIMIT $1"
	//dxvet:allow ownserver another analyzer's directive is not ours to judge
	c := "SELECT 2"
	return a + b + c
}
