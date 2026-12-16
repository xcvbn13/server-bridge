package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestVersion(t *testing.T) {
	t.Setenv("APP_VERSION", "v9.9.9 [test version]")
	if got := loadConfig().Version; got != "v9.9.9 [test version]" {
		t.Fatalf("APP_VERSION = %q", got)
	}
	t.Setenv("APP_VERSION", "")
	if got := loadConfig().Version; got != defaultVersion {
		t.Fatalf("default version = %q", got)
	}

	s := &Server{cfg: Config{Version: "v9.9.9 [test version]"}}
	rec := httptest.NewRecorder()
	s.handleVersion(rec, httptest.NewRequest(http.MethodGet, "/api/version", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body map[string]string
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body["version"] != "v9.9.9 [test version]" {
		t.Fatalf("response version = %q", body["version"])
	}
}
