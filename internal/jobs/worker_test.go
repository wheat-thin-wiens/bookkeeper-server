package jobs

import (
	"testing"
	"time"
)

func TestRetryBackoff(t *testing.T) {
	if got := RetryBackoff(1); got != 5*time.Second {
		t.Errorf("RetryBackoff(1) = %v, want 5s", got)
	}
	if got := RetryBackoff(2); got != 10*time.Second {
		t.Errorf("RetryBackoff(2) = %v, want 10s", got)
	}
	if got := RetryBackoff(3); got != 20*time.Second {
		t.Errorf("RetryBackoff(3) = %v, want 20s", got)
	}
	if got := RetryBackoff(20); got != maxRetryDelay {
		t.Errorf("RetryBackoff(20) = %v, want %v", got, maxRetryDelay)
	}
}
