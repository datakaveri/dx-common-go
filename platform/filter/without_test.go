package filter

import "testing"

// Without drops exact filters and keeps the rest, leaving the original intact:
// a service pins or rewrites a filter without touching what Parse returned.
func TestWithoutDropsExactFiltersOnly(t *testing.T) {
	req, err := specForTest(t).Parse(values(
		"entityType", "A", "status", "pending", "orgName", "x",
		"time", "2026-01-01T00:00:00Z", "timerel", "after"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	got := req.Without("status", "org_name", "not_a_key")
	if got.Has("status") || got.Has("org_name") || !got.Has("entity_type") {
		t.Fatalf("Without: exact = %v", got.Exact())
	}
	if len(got.Times()) != 1 {
		t.Fatalf("Without dropped the time filter: %v", got.Times())
	}
	if !req.Has("status") || !req.Has("org_name") || len(req.Exact()) != 3 {
		t.Fatalf("Without changed the original: %v", req.Exact())
	}
	if empty := (Request{}).Without("status"); !empty.Empty() {
		t.Fatalf("Without on an empty request: %v", empty.Exact())
	}
}
