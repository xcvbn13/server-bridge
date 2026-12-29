package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentAssetName(t *testing.T) {
	cases := map[string]string{
		"linux/amd64":  "server-bridge-linux-amd64",
		"linux/arm64":  "server-bridge-linux-arm64",
		"linux/arm":    "server-bridge-linux-armv7",
		"darwin/amd64": "",
		"linux/mips":   "",
	}
	for in, want := range cases {
		parts := strings.Split(in, "/")
		if got := agentAssetName(parts[0], parts[1]); got != want {
			t.Errorf("%s = %q, want %q", in, got, want)
		}
	}
}

func TestParseChecksum(t *testing.T) {
	sum := strings.Repeat("ab", sha256.Size)
	data := []byte("0000  server-bridge-linux-arm64\n" + sum + "  server-bridge-linux-amd64\n")
	if got, ok := parseChecksum(data, "server-bridge-linux-amd64"); !ok || got != sum {
		t.Fatalf("parse = %q, %v", got, ok)
	}
	if _, ok := parseChecksum(data, "server-bridge-linux-armv7"); ok {
		t.Fatal("missing asset accepted")
	}
	if _, ok := parseChecksum([]byte("xyz  server-bridge-linux-amd64\n"), "server-bridge-linux-amd64"); ok {
		t.Fatal("bad checksum accepted")
	}
}

func TestFetchAgentChecksumAndReplace(t *testing.T) {
	next := []byte("new agent binary")
	sum := sha256.Sum256(next)
	hexSum := hex.EncodeToString(sum[:])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/download/SHA256SUMS":
			_, _ = w.Write([]byte(hexSum + "  server-bridge-linux-amd64\n"))
		case "/download/server-bridge-linux-amd64":
			_, _ = w.Write(next)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	got, err := fetchAgentChecksum(srv.URL, "server-bridge-linux-amd64")
	if err != nil || got != hexSum {
		t.Fatalf("checksum = %q, %v", got, err)
	}

	dir := t.TempDir()
	exe := filepath.Join(dir, "server-bridge")
	if err := os.WriteFile(exe, []byte("old agent binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	url := srv.URL + "/download/server-bridge-linux-amd64"
	if err := replaceAgentBinary(exe, url, strings.Repeat("00", sha256.Size)); err == nil {
		t.Fatal("checksum mismatch accepted")
	}
	if b, err := os.ReadFile(exe); err != nil || string(b) != "old agent binary" {
		t.Fatalf("old binary changed: %q, %v", b, err)
	}
	if err := replaceAgentBinary(exe, url, hexSum); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(exe); err != nil || string(b) != string(next) {
		t.Fatalf("new binary = %q, %v", b, err)
	}
	if info, err := os.Stat(exe); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %v, %v", info.Mode().Perm(), err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("temp files left: %v, %v", entries, err)
	}
}
