package redis

import "testing"

func TestEscapeGlobMasksRedisMetacharacters(t *testing.T) {
	cases := map[string]string{
		"plain:key:1":     "plain:key:1",
		"tenant:*":        `tenant:\*`,
		"user?1":          `user\?1`,
		"range:[a-z]":     `range:\[a-z\]`,
		`back\slash*test`: `back\\slash\*test`,
	}
	for in, want := range cases {
		if got := escapeGlob(in); got != want {
			t.Errorf("escapeGlob(%q) = %q, want %q", in, got, want)
		}
	}
}
