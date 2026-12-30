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

func TestDockerResourcesFakeServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/images/json":
			_, _ = w.Write([]byte(`[{"Id":"sha256:abc","RepoTags":["nginx:latest"],"Size":123,"Created":1700000000}]`))
		case r.URL.Path == "/images/sha256:abc/json":
			_, _ = w.Write([]byte(`{"Id":"sha256:abc","Architecture":"arm64","Os":"linux","Size":123,"Config":{"Labels":{"API_KEY":"secret","role":"web"}},"RootFS":{"Layers":["l1","l2"]}}`))
		case r.URL.Path == "/images/sha256:abc" && r.Method == http.MethodDelete:
			_, _ = w.Write([]byte(`[]`))
		case r.URL.Path == "/volumes" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"Volumes":[{"Name":"data","Driver":"local","Mountpoint":"/var/lib/docker/volumes/data/_data"}]}`))
		case r.URL.Path == "/volumes/data" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"Name":"data","Driver":"local","Mountpoint":"/mnt"}`))
		case r.URL.Path == "/volumes/create" && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"Name":"newvol","Driver":"local"}`))
		case r.URL.Path == "/volumes/newvol" && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/networks" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`[{"Id":"n1","Name":"bridge","Driver":"bridge","Scope":"local","IPAM":{"Config":[{"Subnet":"172.17.0.0/16"}]},"Containers":{"c1":{"Name":"/web"}}}]`))
		case r.URL.Path == "/networks/n1" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"Id":"n1","Name":"bridge","Driver":"bridge","Scope":"local"}`))
		case r.URL.Path == "/networks/create" && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"Id":"n2","Warning":""}`))
		case r.URL.Path == "/networks/n2" && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("DOCKER_HOST", srv.URL)
	ctx := t.Context()

	imgs, err := dockerImages(ctx)
	if err != nil || len(imgs.Images) != 1 || imgs.Images[0].ID != "sha256:abc" {
		t.Fatalf("images = %+v err=%v", imgs, err)
	}
	ii, err := dockerImageInspect(ctx, "sha256:abc")
	if err != nil || ii.Architecture != "arm64" || ii.LayerCount != 2 || ii.Labels["API_KEY"] != "<redacted>" || ii.Labels["role"] != "web" {
		t.Fatalf("image inspect = %+v err=%v", ii, err)
	}
	if _, err := dockerImageRemove(ctx, "sha256:abc"); err != nil {
		t.Fatal(err)
	}

	vols, err := dockerVolumes(ctx)
	if err != nil || len(vols.Volumes) != 1 || vols.Volumes[0].Name != "data" {
		t.Fatalf("volumes = %+v err=%v", vols, err)
	}
	if v, err := dockerVolumeInspect(ctx, "data"); err != nil || v.Mountpoint != "/mnt" {
		t.Fatalf("volume inspect = %+v err=%v", v, err)
	}
	if res, err := dockerVolumeCreate(ctx, "newvol", ""); err != nil || res.ID != "newvol" {
		t.Fatalf("volume create = %+v err=%v", res, err)
	}
	if _, err := dockerVolumeRemove(ctx, "newvol"); err != nil {
		t.Fatal(err)
	}
	if _, err := dockerVolumeCreate(ctx, "../bad", ""); err == nil {
		t.Fatal("invalid volume name should fail")
	}

	nets, err := dockerNetworks(ctx)
	if err != nil || len(nets.Networks) != 1 || nets.Networks[0].Subnets[0] != "172.17.0.0/16" || nets.Networks[0].Containers[0] != "web" {
		t.Fatalf("networks = %+v err=%v", nets, err)
	}
	if n, err := dockerNetworkInspect(ctx, "n1"); err != nil || n.Name != "bridge" {
		t.Fatalf("network inspect = %+v err=%v", n, err)
	}
	if res, err := dockerNetworkCreate(ctx, "backend", "bridge", "10.1.0.0/24"); err != nil || res.ID != "n2" {
		t.Fatalf("network create = %+v err=%v", res, err)
	}
	if _, err := dockerNetworkCreate(ctx, "bad", "bridge", "not-a-cidr"); err == nil {
		t.Fatal("invalid subnet should fail")
	}
	if _, err := dockerNetworkRemove(ctx, "n2"); err != nil {
		t.Fatal(err)
	}
}

func TestGuessLogLevelAvoidsMessageSubstring(t *testing.T) {
	cases := map[string]string{
		"2026-12-30T23:20:41Z INFO logger=plugins flag evaluation failed ErrorCode=STATIC": "INFO",
		"level=error msg=boom":          "ERROR",
		`{"level":"warn","msg":"slow"}`: "WARN",
		"ERROR failed to connect":       "ERROR",
	}
	for line, want := range cases {
		if got := guessLogLevel(line); got != want {
			t.Fatalf("guessLogLevel(%q) = %q, want %q", line, got, want)
		}
	}
}
