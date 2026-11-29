package plugin

import (
	"testing"
	"time"
)

// A length of time is more than none and fits a Duration, as a number of
// seconds or as text.
func TestDurationIsMoreThanNone(t *testing.T) {
	for _, v := range []any{-1.0, 0.0, 1e-12, 9.3e9, 1e300, "0s", "-1s", "soon", true} {
		if d, err := (Options{"timeout": v}).Duration("timeout", time.Second); err == nil {
			t.Errorf("a timeout of %v gave %s", v, d)
		}
	}
	for v, want := range map[any]time.Duration{0.05: 50 * time.Millisecond, 30.0: 30 * time.Second, "5m": 5 * time.Minute} {
		if d, err := (Options{"timeout": v}).Duration("timeout", time.Second); err != nil || d != want {
			t.Errorf("a timeout of %v gave %s, %v", v, d, err)
		}
	}
}
