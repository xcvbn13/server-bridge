package agent

import (
	"context"
	"strings"
	"testing"
)

func TestParseProcStat(t *testing.T) {
	line := "1234 (my (weird) proc) S 100 1 1 0 -1 0 0 0 0 0 150 50 0 0 20 0 7 0 999 0 42\n"
	stat, err := parseProcStat(line)
	if err != nil {
		t.Fatalf("parseProcStat() error = %v", err)
	}
	if stat.Comm != "my (weird) proc" || stat.State != "S" || stat.PPID != 100 {
		t.Fatalf("identity = %+v", stat)
	}
	if stat.Ticks != 200 || stat.Start != 999 || stat.Threads != 7 || stat.RSS != 42 {
		t.Fatalf("metrics = %+v", stat)
	}
	for _, bad := range []string{"", "1 no-parens", "1 (x) S 1", "1 (x) S bad 1 1 0 -1 0 0 0 0 0 1 1 0 0 20 0 1 0 1 0 1"} {
		if _, err := parseProcStat(bad); err == nil {
			t.Fatalf("parseProcStat(%q) unexpectedly succeeded", bad)
		}
	}
}

func TestParseProcessUID(t *testing.T) {
	status := "Name:\tinit\nUid:\t1000\t1000\t1000\t1000\nGid:\t1000\n"
	uid, ok := parseProcessUID(status)
	if !ok || uid != 1000 {
		t.Fatalf("parseProcessUID() = %d, %v", uid, ok)
	}
	if _, ok := parseProcessUID("Name:\tinit\n"); ok {
		t.Fatal("missing Uid should fail")
	}
	if _, ok := parseProcessUID("Uid:\tbad\n"); ok {
		t.Fatal("invalid Uid should fail")
	}
}

func TestParseProcessCommand(t *testing.T) {
	got := parseProcessCommand([]byte("python3\x00-m\x00http.server\x00"), "python3")
	if got != "python3 -m http.server" {
		t.Fatalf("command = %q", got)
	}
	if got := parseProcessCommand(nil, "kthreadd"); got != "[kthreadd]" {
		t.Fatalf("empty command = %q", got)
	}
	long := parseProcessCommand([]byte(strings.Repeat("a", maxProcessCommand+20)), "a")
	if len(long) > maxProcessCommand+len("…") || !strings.HasSuffix(long, "…") {
		t.Fatalf("long command length = %d", len(long))
	}
}

func TestParseProcessSignal(t *testing.T) {
	cases := map[string]string{
		"":        "SIGTERM",
		"term":    "SIGTERM",
		"SIGTERM": "SIGTERM",
		"KILL":    "SIGKILL",
		"SIGKILL": "SIGKILL",
	}
	for input, want := range cases {
		if _, name, ok := parseProcessSignal(input); !ok || name != want {
			t.Fatalf("parseProcessSignal(%q) = %q, %v", input, name, ok)
		}
	}
	if _, _, ok := parseProcessSignal("STOP"); ok {
		t.Fatal("STOP should be rejected")
	}
}

func TestKillProcessRejectsUnsafeRequests(t *testing.T) {
	if _, err := killProcess(context.Background(), 1, "TERM"); err == nil {
		t.Fatal("pid 1 must be rejected")
	}
	if _, err := killProcess(context.Background(), 12345, "STOP"); err == nil {
		t.Fatal("unsupported signal must be rejected")
	}
}
