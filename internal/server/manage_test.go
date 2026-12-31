package server

import (
	"net/http"
	"net/http/httptest"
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

func TestManagementModulesKillSwitch(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest(http.MethodGet, "/api/devices/d/services", nil)
	rec := httptest.NewRecorder()
	if _, ok := s.manageCall(rec, req, "services.list", nil, false, ""); ok {
		t.Fatal("manageCall should fail when management modules disabled")
	}
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestDockerActionRateLimit(t *testing.T) {
	s := &Server{}
	s.ensureLimiters()
	for i := 0; i < 10; i++ {
		if !s.dockerRate.allow("docker:u:d") {
			t.Fatalf("call %d unexpectedly limited", i)
		}
	}
	if s.dockerRate.allow("docker:u:d") {
		t.Fatal("11th call should be rate limited")
	}
}
