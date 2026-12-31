package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

func TestPaginateLogs(t *testing.T) {
	entries := []int{1, 2, 3, 4, 5}
	_ = entries
	logs := make([]proto.LogEntry, 5)
	for i := range logs {
		logs[i].Message = string(rune('a' + i))
	}
	page, next, err := paginateLogs(logs, 0, 2)
	if err != nil || len(page) != 2 || page[0].Message != "a" || next != "2" {
		t.Fatalf("page=%+v next=%q err=%v", page, next, err)
	}
	page, next, err = paginateLogs(logs, 4, 2)
	if err != nil || len(page) != 1 || next != "" {
		t.Fatalf("last page=%+v next=%q err=%v", page, next, err)
	}
	if _, err := parseLogCursor("-1"); err == nil {
		t.Fatal("negative cursor should fail")
	}
}

func TestFilterLogEntries(t *testing.T) {
	entries := []proto.LogEntry{
		{Timestamp: "2026-01-01T00:00:01Z", Source: "system", Level: "INFO", Message: "started"},
		{Timestamp: "2026-01-01T00:00:02Z", Source: "app", Level: "WARN", Message: "disk low"},
		{Timestamp: "2026-01-01T00:00:03Z", Source: "app", Level: "ERROR", Message: "boom"},
	}
	got := filterLogEntries(entries, "WARN", "", nil, nil)
	if len(got) != 1 || got[0].Message != "disk low" {
		t.Fatalf("level filter = %+v", got)
	}
	got = filterLogEntries(entries, "", "BOOM", nil, nil)
	if len(got) != 1 || got[0].Level != "ERROR" {
		t.Fatalf("query filter = %+v", got)
	}
}

func TestSafeNginxPathAndRead(t *testing.T) {
	dir := t.TempDir()
	if _, err := safeNginxPath(dir, "../etc/passwd"); err == nil {
		t.Fatal("traversal should fail")
	}
	if _, err := safeNginxPath(dir, "sub/access.log"); err == nil {
		t.Fatal("subdir should fail")
	}
	if _, err := safeNginxPath(dir, "access.log"); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "access.log")
	if err := os.WriteFile(logPath, []byte(`127.0.0.1 - - [10/Oct/2000:13:55:36 -0700] "GET / HTTP/1.1" 500 12`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Symlink to outside file must be skipped.
	outside := filepath.Join(t.TempDir(), "secret.log")
	if err := os.WriteFile(outside, []byte(`127.0.0.1 - - [10/Oct/2000:13:55:36 -0700] "GET / HTTP/1.1" 200 1`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "evil.log")); err != nil {
		t.Fatal(err)
	}
	entries, err := readNginxLogs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Level != "ERROR" || entries[0].Source != "nginx" || entries[0].Timestamp == "" {
		t.Fatalf("entries = %+v", entries)
	}
}
