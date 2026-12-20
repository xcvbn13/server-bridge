package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/creack/pty"
)

func TestSafePath(t *testing.T) {
	cases := []struct {
		root, in, want string
		wantErr        bool
	}{
		{root: "/", in: "/etc/passwd", want: "/etc/passwd"},
		{root: "/tmp/r", in: "/sub/file.txt", want: "/tmp/r/sub/file.txt"},
		{root: "/tmp/r", in: "/", want: "/tmp/r"},
		{root: "/tmp/r", in: "/../etc/passwd", wantErr: true},
		{root: "/tmp/r", in: "/sub/../../etc", wantErr: true},
	}
	for _, c := range cases {
		got, err := safePath(c.root, c.in)
		if c.wantErr {
			if err == nil {
				t.Fatalf("safePath(%q,%q) = %q, want error", c.root, c.in, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("safePath(%q,%q) error: %v", c.root, c.in, err)
		}
		if filepath.Clean(got) != filepath.Clean(c.want) {
			t.Fatalf("safePath(%q,%q) = %q, want %q", c.root, c.in, got, c.want)
		}
	}
}

func TestTerminalCredential(t *testing.T) {
	cred, home, err := terminalCredential("root")
	if err != nil {
		t.Fatalf("terminalCredential(root): %v", err)
	}
	if cred == nil || cred.Uid != 0 || home == "" {
		t.Fatalf("unexpected root credential: %+v home=%q", cred, home)
	}
	if _, _, err := terminalCredential("no-such-user-server-bridge"); err == nil {
		t.Fatal("expected error for unknown user")
	}
}

func TestResizeShell(t *testing.T) {
	master, tty, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer tty.Close()

	shellSessions.Store("test-session", master)
	defer shellSessions.Delete("test-session")
	resizeShell("test-session", 999, 1)

	size, err := pty.GetsizeFull(master)
	if err != nil {
		t.Fatal(err)
	}
	if size.Cols != 300 || size.Rows != 5 {
		t.Fatalf("size = %dx%d, want 300x5", size.Cols, size.Rows)
	}
}

func TestEnrollSavesTerminalUser(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"device_id":"dev-1","secret":"s3cret"}`))
	}))
	defer srv.Close()

	t.Setenv("SUDO_USER", "pi")
	path := filepath.Join(t.TempDir(), "agent.json")
	if err := enroll(srv.URL, "tok", "board", path); err != nil {
		t.Fatalf("enroll: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var c config
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	if c.TerminalUser != "pi" {
		t.Fatalf("terminal_user = %q, want pi", c.TerminalUser)
	}
	if c.DeviceID != "dev-1" || c.Secret != "s3cret" {
		t.Fatalf("unexpected config: %+v", c)
	}
}
