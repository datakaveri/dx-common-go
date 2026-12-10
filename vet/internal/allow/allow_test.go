package allow

import "testing"

// TestParse pins the directive grammar: the prefix must be followed by a
// space (or nothing), the first word is the analyzer, the rest is the reason.
func TestParse(t *testing.T) {
	cases := []struct {
		text, name, reason string
		ok                 bool
	}{
		{"//dxvet:allow sqlpaging jsonb view, Phase 5", "sqlpaging", "jsonb view, Phase 5", true},
		{"//dxvet:allow\townserver   SADx  not on bootstrap", "ownserver", "SADx not on bootstrap", true},
		{"//dxvet:allow sqlpaging", "sqlpaging", "", true},
		{"//dxvet:allow", "", "", true},
		{"//dxvet:allowed sqlpaging x", "", "", false},
		{"// dxvet:allow sqlpaging x", "", "", false},
		{"//nolint:depguard", "", "", false},
	}
	for _, c := range cases {
		name, reason, ok := parse(c.text)
		if name != c.name || reason != c.reason || ok != c.ok {
			t.Errorf("parse(%q) = (%q, %q, %v), want (%q, %q, %v)", c.text, name, reason, ok, c.name, c.reason, c.ok)
		}
	}
}
