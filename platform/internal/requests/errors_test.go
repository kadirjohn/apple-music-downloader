package requests

import (
	"fmt"
	"testing"
)

// The API turns these codes into user-facing text, so the two caps must stay distinct:
// an active-request cap is relieved by finishing work already in flight, a daily cap
// only by waiting for the next day. Collapsing them produced one message that told
// nobody what to do.
func TestResolveErrorSeparatesLimitKinds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		err  error
		code string
	}{
		{fmt.Errorf("wrap: %w", ErrActiveLimit), "active_limit_reached"},
		{fmt.Errorf("wrap: %w", ErrDailyLimit), "daily_limit_reached"},
		{ErrBatchTooLarge, "batch_too_large"},
		{ErrRightsDenied, "rights_denied"},
	}
	for _, c := range cases {
		code, status := ResolveError(c.err)
		if code != c.code {
			t.Errorf("%v: got code %q, want %q", c.err, code, c.code)
		}
		if status < 400 || status >= 500 {
			t.Errorf("%v: client errors must map to 4xx, got %d", c.err, status)
		}
	}
}
