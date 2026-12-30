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
