package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProcessKillRateLimit(t *testing.T) {
	s := &Server{}
	s.ensureLimiters()
	for i := 0; i < 10; i++ {
		if !s.processRate.allow("process:u:d") {
			t.Fatalf("call %d unexpectedly limited", i)
		}
	}
	if s.processRate.allow("process:u:d") {
		t.Fatal("11th call should be rate limited")
	}
}

func TestProcessKillRejectsInvalidPID(t *testing.T) {
	s := &Server{}
	for _, pid := range []string{"1", "0", "-4", "abc"} {
		req := httptest.NewRequest(http.MethodPost, "/api/devices/d/processes/"+pid+"/kill", nil)
		req.SetPathValue("pid", pid)
		rec := httptest.NewRecorder()
		s.handleProcessKill(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("pid %q status = %d, want 400", pid, rec.Code)
		}
	}
}
