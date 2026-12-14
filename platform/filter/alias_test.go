package filter

import (
	"slices"
	"testing"
	"time"

	"github.com/datakaveri/dx-common-go/platform/errors"
)

// The legacy list parser (and the Java services) name the end of a range
// endtime; an endpoint moved here keeps those clients working with Alias.
func TestAliasReadsTheOldName(t *testing.T) {
	s := specForTest(t).Alias("endtime", "endTime")
	req, err := s.Parse(values("time", "2026-01-01T00:00:00Z", "endtime", "2026-02-01T00:00:00Z", "timerel", "between"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	got := req.Times()
	want := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	if len(got) != 1 || got[0].Rel != Between || !got[0].To.Equal(want) {
		t.Fatalf("times = %+v", got)
	}
	// The canonical name still works on the same spec.
	if _, err := s.Parse(values("time", "2026-01-01T00:00:00Z", "endTime", "2026-02-01T00:00:00Z", "timerel", "between")); err != nil {
		t.Fatalf("canonical name: %v", err)
	}
}

func TestAliasForAFilterField(t *testing.T) {
	s := specForTest(t).Alias("entity_type", "entityType")
	req, err := s.Parse(values("entity_type", "A"))
	if err != nil {
		t.Fatal(err)
	}
	if v := req.Exact()["entity_type"]; len(v) != 1 || v[0] != "A" {
		t.Fatalf("exact = %v", req.Exact())
	}
}

func TestAliasAndCanonicalTogetherIsAnError(t *testing.T) {
	s := specForTest(t).Alias("endtime", "endTime")
	_, err := s.Parse(values("time", "2026-01-01T00:00:00Z", "endtime", "2026-02-01T00:00:00Z",
		"endTime", "2026-03-01T00:00:00Z", "timerel", "between"))
	if !errors.IsValidation(err) {
		t.Fatalf("err = %v, want a validation error", err)
	}
}

func TestAliasDoesNotChangeTheCallersValues(t *testing.T) {
	s := specForTest(t).Alias("endtime", "endTime")
	q := values("time", "2026-01-01T00:00:00Z", "endtime", "2026-02-01T00:00:00Z", "timerel", "between")
	if _, err := s.Parse(q); err != nil {
		t.Fatal(err)
	}
	if _, ok := q["endtime"]; !ok {
		t.Fatal("Parse renamed a parameter in the caller's url.Values")
	}
}

func TestAllowAcceptsWithoutParsing(t *testing.T) {
	s := specForTest(t).Allow("search_term")
	if !slices.Contains(s.Names(), "search_term") {
		t.Fatalf("Names() = %v, want search_term in it", s.Names())
	}
	req, err := s.Parse(values("search_term", "x"))
	if err != nil {
		t.Fatal(err)
	}
	if !req.Empty() {
		t.Fatalf("an allowed name became a filter: %+v", req)
	}
}

func TestDerivedSpecsLeaveTheOriginalUnchanged(t *testing.T) {
	base := specForTest(t)
	before := slices.Clone(base.Names())
	_ = base.Alias("endtime", "endTime").Allow("search_term")
	if !slices.Equal(base.Names(), before) {
		t.Fatalf("base names changed: %v -> %v", before, base.Names())
	}
	if _, err := base.Parse(values("endtime", "2026-02-01T00:00:00Z")); err != nil {
		// base does not know endtime; transport rejects it, Parse ignores it.
		t.Fatalf("base.Parse: %v", err)
	}
	if len(base.aliases) != 0 || len(base.allowed) != 0 {
		t.Fatal("base spec gained aliases or allowed names")
	}
}

func TestAliasAndAllowPanicOnContractMistakes(t *testing.T) {
	for name, f := range map[string]func(){
		"canonical not parsed":    func() { specForTest(t).Alias("x", "nope") },
		"old already a field":     func() { specForTest(t).Alias("status", "entityType") },
		"old already a time name": func() { specForTest(t).Alias("timerel", "endTime") },
		"empty alias":             func() { specForTest(t).Alias("", "endTime") },
		"alias twice":             func() { specForTest(t).Alias("endtime", "endTime").Alias("endtime", "time") },
		"allow a field":           func() { specForTest(t).Allow("status") },
		"allow an alias":          func() { specForTest(t).Alias("endtime", "endTime").Allow("endtime") },
		"allow empty":             func() { specForTest(t).Allow("") },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("no panic")
				}
			}()
			f()
		})
	}
}
