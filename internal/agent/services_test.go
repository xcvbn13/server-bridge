package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

func TestValidUnitName(t *testing.T) {
	valid := []string{"nginx.service", "getty@tty1.service", "docker.socket", "foo_bar-1"}
	for _, u := range valid {
		if !validUnitName(u) {
			t.Fatalf("validUnitName(%q) = false", u)
		}
	}
	invalid := []string{"", "-evil.service", "../x", "a b", "a/b", ".hidden", strings.Repeat("a", 300)}
	for _, u := range invalid {
		if validUnitName(u) {
			t.Fatalf("validUnitName(%q) = true", u)
		}
	}
}

func TestParseServiceUnits(t *testing.T) {
	units := parseServiceUnits(
		"● nginx.service loaded failed failed A web server\nssh.service loaded active running OpenSSH server\n",
		"nginx.service enabled enabled\nssh.service enabled enabled\n",
	)
	if len(units) != 2 {
		t.Fatalf("units = %+v", units)
	}
	if units[0].Name != "nginx.service" || units[0].ActiveState != "failed" || units[0].Description != "A web server" || units[0].UnitFileState != "enabled" {
		t.Fatalf("nginx = %+v", units[0])
	}
	if units[1].Name != "ssh.service" || units[1].SubState != "running" {
		t.Fatalf("ssh = %+v", units[1])
	}
}

func TestParseServiceDetail(t *testing.T) {
	out := strings.Join([]string{
		"Id=nginx.service",
		"Description=Web server",
		"LoadState=loaded",
		"ActiveState=active",
		"SubState=running",
		"UnitFileState=enabled",
		"FragmentPath=/lib/systemd/system/nginx.service",
		"DropInPaths=/etc/systemd/system/nginx.service.d/a.conf /etc/systemd/system/nginx.service.d/b.conf",
		"MainPID=123",
		"MemoryCurrent=2048",
		"CPUUsageNSec=1000",
		"Restart=on-failure",
		"RestartUSec=5s",
		"Requires=network.target",
		"Wants=foo.service bar.service",
		"After=network.target",
		"Before=shutdown.target",
	}, "\n")
	d := parseServiceDetail("nginx.service", out)
	if d.Name != "nginx.service" || d.MainPID != 123 || d.MemoryCurrent != 2048 || d.Restart != "on-failure" {
		t.Fatalf("detail = %+v", d)
	}
	if len(d.DropInPaths) != 2 || len(d.Wants) != 2 || len(d.Requires) != 1 {
		t.Fatalf("detail arrays = %+v", d)
	}
}

func TestParseJournalJSON(t *testing.T) {
	data := []byte(`{"__REALTIME_TIMESTAMP":"1700000000000000","PRIORITY":"3","_SYSTEMD_UNIT":"nginx.service","MESSAGE":"boom"}` + "\n" +
		`{"__REALTIME_TIMESTAMP":"1700000001000000","PRIORITY":"4","MESSAGE":[104,105]}` + "\n" +
		`{"__REALTIME_TIMESTAMP":"1700000002000000","PRIORITY":"6","MESSAGE":"ok"}` + "\n")
	entries := parseJournalJSON(data, "default.service", "app")
	if len(entries) != 3 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].Message != "ok" || entries[1].Message != "hi" || entries[2].Message != "boom" {
		t.Fatalf("messages = %+v", entries)
	}
	if entries[2].Level != "ERROR" || entries[1].Level != "WARN" || entries[2].Unit != "nginx.service" {
		t.Fatalf("normalized = %+v", entries)
	}
	if !strings.HasPrefix(entries[2].Timestamp, "2023-11-14T") {
		t.Fatalf("timestamp = %q", entries[2].Timestamp)
	}
}

func TestDispatchManageServices(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
case "$1" in
  list-units)
    printf 'nginx.service loaded active running Web server\n'
    ;;
  list-unit-files)
    printf 'nginx.service enabled enabled\n'
    ;;
  show)
    printf 'Id=nginx.service\nDescription=Web server\nActiveState=active\nSubState=running\nMainPID=42\nRestart=on-failure\n'
    ;;
  --no-ask-password)
    printf 'restarted %s\n' "$3"
    ;;
  *)
    echo "unexpected systemctl args: $*" >&2
    exit 1
    ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	res := dispatchManage(proto.ManageRequest{Op: "services.list"})
	if !res.OK {
		t.Fatalf("services.list error: %s", res.Error)
	}
	var list proto.ServiceList
	if err := json.Unmarshal(res.Data, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Units) != 1 || list.Units[0].Name != "nginx.service" || list.Units[0].UnitFileState != "enabled" {
		t.Fatalf("list = %+v", list)
	}

	args, _ := json.Marshal(map[string]string{"unit": "nginx.service"})
	res = dispatchManage(proto.ManageRequest{Op: "services.get", Args: args})
	if !res.OK {
		t.Fatalf("services.get error: %s", res.Error)
	}
	var detail proto.ServiceDetail
	if err := json.Unmarshal(res.Data, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.MainPID != 42 || detail.ActiveState != "active" {
		t.Fatalf("detail = %+v", detail)
	}

	args, _ = json.Marshal(map[string]string{"unit": "nginx.service", "action": "restart"})
	res = dispatchManage(proto.ManageRequest{Op: "services.action", Args: args})
	if !res.OK {
		t.Fatalf("services.action error: %s", res.Error)
	}

	args, _ = json.Marshal(map[string]string{"unit": "../bad", "action": "restart"})
	res = dispatchManage(proto.ManageRequest{Op: "services.action", Args: args})
	if res.OK || !strings.Contains(res.Error, "invalid") {
		t.Fatalf("invalid unit response = %+v", res)
	}
}
