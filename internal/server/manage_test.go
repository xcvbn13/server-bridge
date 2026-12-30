package server

import (
	"net/http"
	"testing"
)

func TestManageErrorStatus(t *testing.T) {
	cases := map[string]int{
		"invalid service name": http.StatusBadRequest,
		"unsupported action":   http.StatusBadRequest,
		"unit not found":       http.StatusNotFound,
		"systemctl failed":     http.StatusBadGateway,
	}
	for msg, want := range cases {
		if got := manageErrorStatus(msg); got != want {
			t.Fatalf("manageErrorStatus(%q) = %d, want %d", msg, got, want)
		}
	}
}

func TestServiceActionRateLimit(t *testing.T) {
	s := &Server{}
	s.ensureLimiters()
	for i := 0; i < 10; i++ {
		if !s.serviceRate.allow("service:u:d") {
			t.Fatalf("call %d unexpectedly limited", i)
		}
	}
	if s.serviceRate.allow("service:u:d") {
		t.Fatal("11th call should be rate limited")
	}
}
