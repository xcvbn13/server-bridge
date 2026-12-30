package agent

import (
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidContainerRef(t *testing.T) {
	for _, ref := range []string{"abc123", "my_container-1.2", "A"} {
		if !validContainerRef(ref) {
			t.Fatalf("validContainerRef(%q) = false", ref)
		}
	}
	for _, ref := range []string{"", "../x", "a/b", "a b", "-bad", strings.Repeat("a", 200)} {
		if validContainerRef(ref) {
			t.Fatalf("validContainerRef(%q) = true", ref)
		}
	}
}

func TestRedactEnv(t *testing.T) {
	got := redactEnv([]string{"PATH=/bin", "DB_PASSWORD=secret", "API_TOKEN=x", "MY_SECRET=y", "SSH_KEY=z", "NORMAL=ok"})
	want := []string{"PATH=/bin", "DB_PASSWORD=<redacted>", "API_TOKEN=<redacted>", "MY_SECRET=<redacted>", "SSH_KEY=<redacted>", "NORMAL=ok"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("redactEnv = %v, want %v", got, want)
	}
}

func TestParseDockerInspectRedactsEnv(t *testing.T) {
	body := []byte(`{"Id":"abc","Name":"/web","Created":"2026-01-01","Image":"sha256:1","State":{"Status":"running","Running":true,"Pid":10},"Config":{"Image":"nginx:latest","Cmd":["nginx"],"Env":["PASSWORD=hunter2","APP_ENV=prod"]},"HostConfig":{"RestartPolicy":{"Name":"always"},"LogConfig":{"Type":"json-file"}},"NetworkSettings":{"Ports":{"80/tcp":[{"HostIp":"0.0.0.0","HostPort":"8080"}]},"Networks":{"bridge":{"IPAddress":"172.17.0.2"}}}}`)
	d, err := parseDockerInspect(body)
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "web" || d.Image != "nginx:latest" || !d.Running || d.RestartPolicy != "always" || len(d.Ports) != 1 {
		t.Fatalf("inspect = %+v", d)
	}
	if len(d.Env) != 2 || d.Env[0] != "PASSWORD=<redacted>" || d.Env[1] != "APP_ENV=prod" {
		t.Fatalf("env = %v", d.Env)
	}
}

func TestParseDockerLogsMultiplexed(t *testing.T) {
	frame := func(stream byte, s string) []byte {
		b := make([]byte, 8+len(s))
		b[0] = stream
		binary.BigEndian.PutUint32(b[4:8], uint32(len(s)))
		copy(b[8:], s)
		return b
	}
	data := append(
		frame(1, "2026-01-01T00:00:01Z hello\n"),
		frame(2, "2026-01-01T00:00:02Z ERROR boom\n")...,
	)
	entries := parseDockerLogs(data, "abc", 10)
	if len(entries) != 2 {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].Message != "ERROR boom" || entries[0].Level != "ERROR" || entries[0].Timestamp == "" {
		t.Fatalf("newest = %+v", entries[0])
	}
	if entries[1].Message != "hello" || entries[1].Source != "docker" {
		t.Fatalf("oldest = %+v", entries[1])
	}
}

func TestParseDockerStats(t *testing.T) {
	body := []byte(`{"cpu_stats":{"cpu_usage":{"total_usage":300},"system_cpu_usage":2000,"online_cpus":2},"precpu_stats":{"cpu_usage":{"total_usage":100},"system_cpu_usage":1000},"memory_stats":{"usage":1000,"limit":4000,"stats":{"cache":200}},"networks":{"eth0":{"rx_bytes":10,"tx_bytes":20}},"blkio_stats":{"io_service_bytes_recursive":[{"op":"Read","value":5},{"op":"Write","value":6}]},"pids_stats":{"current":3}}`)
	st, err := parseDockerStats(body)
	if err != nil {
		t.Fatal(err)
	}
	if st.CPUPercent != 40 || st.MemUsed != 800 || st.MemLimit != 4000 || st.NetRx != 10 || st.NetTx != 20 || st.BlockRead != 5 || st.BlockWrite != 6 || st.Pids != 3 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestDockerAPIWithFakeServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/info":
			_, _ = w.Write([]byte(`{"ServerVersion":"27.0","OperatingSystem":"Linux","Architecture":"arm64","Containers":2,"ContainersRunning":1,"Images":3}`))
		case r.URL.Path == "/containers/json":
			_, _ = w.Write([]byte(`[{"Id":"abc","Names":["/web"],"Image":"nginx","State":"running","Status":"Up"}]`))
		case r.URL.Path == "/containers/abc/restart" && r.Method == http.MethodPost:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("DOCKER_HOST", srv.URL)
	ctx := t.Context()
	ov, err := dockerOverview(ctx)
	if err != nil || !ov.Available || ov.Running != 1 || ov.Images != 3 {
		t.Fatalf("overview = %+v err=%v", ov, err)
	}
	list, err := dockerContainers(ctx, true)
	if err != nil || len(list.Containers) != 1 || list.Containers[0].Names[0] != "/web" {
		t.Fatalf("containers = %+v err=%v", list, err)
	}
	res, err := dockerContainerAction(ctx, "abc", "restart")
	if err != nil || !res.OK {
		t.Fatalf("action = %+v err=%v", res, err)
	}
	if _, err := dockerContainerAction(ctx, "abc", "rm"); err == nil {
		t.Fatal("unsupported action should fail")
	}
}
