package server

import (
	"testing"
	"time"
)

func TestRateLimiterBurstAndKeys(t *testing.T) {
	limiter := newRateLimiter(1, 2)
	if !limiter.allow("a") || !limiter.allow("a") {
		t.Fatal("burst rejected")
	}
	if limiter.allow("a") {
		t.Fatal("burst limit not enforced")
	}
	if !limiter.allow("b") {
		t.Fatal("independent bucket rejected")
	}
	time.Sleep(1100 * time.Millisecond)
	if !limiter.allow("a") {
		t.Fatal("bucket did not refill")
	}
}
