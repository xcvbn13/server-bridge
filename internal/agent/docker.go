package agent

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

var (
	containerRefRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	imageRefRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,180}$`)
	volumeNameRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	driverRE       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
)

const maxDockerResponse = 8 << 20

type dockerAPI struct {
	client *http.Client
	base   string
}

func newDockerAPI() *dockerAPI {
	host := strings.TrimSpace(os.Getenv("DOCKER_HOST"))
	if host == "" {
		host = "unix:///var/run/docker.sock"
	}
	if strings.HasPrefix(host, "unix://") {
		socket := strings.TrimPrefix(host, "unix://")
		tr := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				d := net.Dialer{Timeout: 5 * time.Second}
				return d.DialContext(ctx, "unix", socket)
			},
		}
		return &dockerAPI{client: &http.Client{Transport: tr, Timeout: 30 * time.Second}, base: "http://docker"}
	}
	if !strings.HasPrefix(host, "http://") && !strings.HasPrefix(host, "https://") {
		host = "http://" + host
	}
	return &dockerAPI{client: &http.Client{Timeout: 30 * time.Second}, base: strings.TrimRight(host, "/")}
}

func validContainerRef(ref string) bool {
	return containerRefRE.MatchString(ref)
}

func (d *dockerAPI) do(ctx context.Context, method, path string, q url.Values) ([]byte, int, error) {
	return d.doBody(ctx, method, path, q, nil)
}

func (d *dockerAPI) doBody(ctx context.Context, method, path string, q url.Values, payload []byte) ([]byte, int, error) {
	u := d.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var reqBody io.Reader
	if payload != nil {
		reqBody = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reqBody)
	if err != nil {
		return nil, 0, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, 0, errors.New("docker unavailable: " + err.Error())
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDockerResponse+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(body) > maxDockerResponse {
		return nil, resp.StatusCode, errors.New("docker response too large")
	}
	if resp.StatusCode >= 400 {
		return body, resp.StatusCode, dockerError(body, resp.StatusCode)
	}
	return body, resp.StatusCode, nil
}

func dockerError(body []byte, status int) error {
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &e) == nil && strings.TrimSpace(e.Message) != "" {
		return errors.New(strings.TrimSpace(e.Message))
	}
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		msg = fmt.Sprintf("docker returned status %d", status)
	}
	if len(msg) > 512 {
		msg = msg[:512]
	}
	return errors.New(msg)
}

func dockerOverview(ctx context.Context) (proto.DockerOverview, error) {
	d := newDockerAPI()
	body, _, err := d.do(ctx, http.MethodGet, "/info", nil)
	if err != nil {
		return proto.DockerOverview{}, err
	}
	var raw struct {
		ServerVersion     string `json:"ServerVersion"`
		OperatingSystem   string `json:"OperatingSystem"`
		Architecture      string `json:"Architecture"`
		Containers        int    `json:"Containers"`
		ContainersRunning int    `json:"ContainersRunning"`
		ContainersPaused  int    `json:"ContainersPaused"`
		ContainersStopped int    `json:"ContainersStopped"`
		Images            int    `json:"Images"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return proto.DockerOverview{}, errors.New("invalid docker info response")
	}
	return proto.DockerOverview{
		Available:  true,
		Version:    raw.ServerVersion,
		OS:         raw.OperatingSystem,
		Arch:       raw.Architecture,
		Containers: raw.Containers,
		Running:    raw.ContainersRunning,
		Paused:     raw.ContainersPaused,
		Stopped:    raw.ContainersStopped,
		Images:     raw.Images,
	}, nil
}

func dockerContainers(ctx context.Context, all bool) (proto.DockerList, error) {
	d := newDockerAPI()
	q := url.Values{}
	if all {
		q.Set("all", "1")
	}
	body, _, err := d.do(ctx, http.MethodGet, "/containers/json", q)
	if err != nil {
		return proto.DockerList{}, err
	}
	var raw []struct {
		ID      string   `json:"Id"`
		Names   []string `json:"Names"`
		Image   string   `json:"Image"`
		Command string   `json:"Command"`
		Created int64    `json:"Created"`
		State   string   `json:"State"`
		Status  string   `json:"Status"`
		Ports   []struct {
			IP          string `json:"IP"`
			PrivatePort int    `json:"PrivatePort"`
			PublicPort  int    `json:"PublicPort"`
			Type        string `json:"Type"`
		} `json:"Ports"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return proto.DockerList{}, errors.New("invalid docker containers response")
	}
	out := proto.DockerList{Containers: make([]proto.DockerContainer, 0, len(raw))}
	for _, c := range raw {
		item := proto.DockerContainer{
			ID: c.ID, Names: c.Names, Image: c.Image, Command: c.Command,
			Created: c.Created, State: c.State, Status: c.Status,
		}
		for _, p := range c.Ports {
			item.Ports = append(item.Ports, proto.DockerPort{
				IP: p.IP, PrivatePort: p.PrivatePort, PublicPort: p.PublicPort, Type: p.Type,
			})
		}
		out.Containers = append(out.Containers, item)
	}
	return out, nil
}

func dockerInspect(ctx context.Context, ref string) (proto.DockerInspect, error) {
	if !validContainerRef(ref) {
		return proto.DockerInspect{}, errors.New("invalid container id")
	}
	d := newDockerAPI()
	body, _, err := d.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(ref)+"/json", nil)
	if err != nil {
		return proto.DockerInspect{}, err
	}
	return parseDockerInspect(body)
}

func parseDockerInspect(body []byte) (proto.DockerInspect, error) {
	var raw struct {
		ID      string `json:"Id"`
		Name    string `json:"Name"`
		Created string `json:"Created"`
		Image   string `json:"Image"`
		State   struct {
			Status     string `json:"Status"`
			Running    bool   `json:"Running"`
			Paused     bool   `json:"Paused"`
			Restarting bool   `json:"Restarting"`
			ExitCode   int    `json:"ExitCode"`
			Error      string `json:"Error"`
			StartedAt  string `json:"StartedAt"`
			FinishedAt string `json:"FinishedAt"`
			Pid        int    `json:"Pid"`
			Health     *struct {
				Status string `json:"Status"`
			} `json:"Health"`
		} `json:"State"`
		Config struct {
			Image      string   `json:"Image"`
			Cmd        []string `json:"Cmd"`
			Entrypoint []string `json:"Entrypoint"`
			Env        []string `json:"Env"`
			WorkingDir string   `json:"WorkingDir"`
			User       string   `json:"User"`
		} `json:"Config"`
		HostConfig struct {
			RestartPolicy struct {
				Name              string `json:"Name"`
				MaximumRetryCount int    `json:"MaximumRetryCount"`
			} `json:"RestartPolicy"`
			Privileged bool  `json:"Privileged"`
			Memory     int64 `json:"Memory"`
			NanoCpus   int64 `json:"NanoCpus"`
			LogConfig  struct {
				Type string `json:"Type"`
			} `json:"LogConfig"`
		} `json:"HostConfig"`
		Mounts []struct {
			Type        string `json:"Type"`
			Source      string `json:"Source"`
			Destination string `json:"Destination"`
			RW          bool   `json:"RW"`
		} `json:"Mounts"`
		NetworkSettings struct {
			Ports map[string][]struct {
				HostIP   string `json:"HostIp"`
				HostPort string `json:"HostPort"`
			} `json:"Ports"`
			Networks map[string]struct {
				IPAddress string `json:"IPAddress"`
				Gateway   string `json:"Gateway"`
			} `json:"Networks"`
		} `json:"NetworkSettings"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return proto.DockerInspect{}, errors.New("invalid docker inspect response")
	}
	out := proto.DockerInspect{
		ID: raw.ID, Name: strings.TrimPrefix(raw.Name, "/"), Image: raw.Config.Image,
		ImageID: raw.Image, Created: raw.Created, State: raw.State.Status,
		Running: raw.State.Running, Paused: raw.State.Paused, Restarting: raw.State.Restarting,
		ExitCode: raw.State.ExitCode, Error: raw.State.Error,
		StartedAt: raw.State.StartedAt, FinishedAt: raw.State.FinishedAt,
		Command: raw.Config.Cmd, Entrypoint: raw.Config.Entrypoint,
		Env: redactEnv(raw.Config.Env), WorkingDir: raw.Config.WorkingDir, User: raw.Config.User,
		RestartPolicy: raw.HostConfig.RestartPolicy.Name, RestartMax: raw.HostConfig.RestartPolicy.MaximumRetryCount,
		Privileged: raw.HostConfig.Privileged, LogDriver: raw.HostConfig.LogConfig.Type,
		MemoryLimit: raw.HostConfig.Memory, NanoCPUs: raw.HostConfig.NanoCpus, Pids: raw.State.Pid,
	}
	if raw.State.Health != nil {
		out.Health = raw.State.Health.Status
	}
	for _, m := range raw.Mounts {
		out.Mounts = append(out.Mounts, proto.DockerMount{Type: m.Type, Source: m.Source, Destination: m.Destination, RW: m.RW})
	}
	for name, n := range raw.NetworkSettings.Networks {
		out.Networks = append(out.Networks, proto.DockerNetwork{Name: name, IPAddress: n.IPAddress, Gateway: n.Gateway})
	}
	for port, binds := range raw.NetworkSettings.Ports {
		if len(binds) == 0 {
			out.Ports = append(out.Ports, port)
			continue
		}
		for _, b := range binds {
			host := b.HostIP
			if host == "" {
				host = "0.0.0.0"
			}
			out.Ports = append(out.Ports, fmt.Sprintf("%s:%s -> %s", host, b.HostPort, port))
		}
	}
	return out, nil
}

func redactEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, item := range env {
		key, _, _ := strings.Cut(item, "=")
		upper := strings.ToUpper(key)
		secret := false
		for _, marker := range []string{"PASS", "TOKEN", "SECRET", "KEY"} {
			if strings.Contains(upper, marker) {
				secret = true
				break
			}
		}
		if secret {
			out = append(out, key+"=<redacted>")
		} else {
			out = append(out, item)
		}
	}
	return out
}

func dockerLogs(ctx context.Context, ref string, lines int) (proto.DockerLogs, error) {
	if !validContainerRef(ref) {
		return proto.DockerLogs{}, errors.New("invalid container id")
	}
	if lines <= 0 {
		lines = 200
	}
	if lines > 1000 {
		lines = 1000
	}
	d := newDockerAPI()
	q := url.Values{
		"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"1"},
		"tail": {strconv.Itoa(lines)},
	}
	body, _, err := d.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(ref)+"/logs", q)
	if err != nil {
		return proto.DockerLogs{}, err
	}
	entries := parseDockerLogs(body, ref, lines)
	return proto.DockerLogs{Entries: entries}, nil
}

func parseDockerLogs(data []byte, container string, maxLines int) []proto.LogEntry {
	if len(data) == 0 {
		return nil
	}
	var frames [][]byte
	multi := len(data) >= 8 && data[0] <= 2 && data[1] == 0 && data[2] == 0 && data[3] == 0
	if multi {
		rest := data
		for len(rest) >= 8 {
			size := int(binary.BigEndian.Uint32(rest[4:8]))
			if rest[0] > 2 || size < 0 || size > len(rest)-8 {
				multi = false
				break
			}
			frames = append(frames, rest[8:8+size])
			rest = rest[8+size:]
		}
		if len(frames) == 0 {
			multi = false
		}
	}
	if !multi {
		frames = [][]byte{data}
	}
	entries := make([]proto.LogEntry, 0)
	for _, frame := range frames {
		for _, line := range strings.Split(strings.TrimRight(string(frame), "\n"), "\n") {
			if line == "" {
				continue
			}
			entry := proto.LogEntry{Source: "docker", Container: container, Level: "INFO"}
			if ts, rest, ok := splitDockerLogTimestamp(line); ok {
				entry.Timestamp = ts
				line = rest
			}
			entry.Message = line
			entry.Level = guessLogLevel(line)
			entries = append(entries, entry)
		}
	}
	if maxLines > 0 && len(entries) > maxLines {
		entries = entries[len(entries)-maxLines:]
	}
	for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
		entries[i], entries[j] = entries[j], entries[i]
	}
	return entries
}

func splitDockerLogTimestamp(line string) (string, string, bool) {
	ts, rest, ok := strings.Cut(line, " ")
	if !ok {
		return "", line, false
	}
	if _, err := time.Parse(time.RFC3339Nano, ts); err != nil {
		return "", line, false
	}
	return ts, rest, true
}

func guessLogLevel(line string) string {
	lower := strings.ToLower(strings.TrimSpace(line))
	for _, marker := range []string{"error", "fatal", "panic", "critical"} {
		if hasLogLevelMarker(lower, marker) {
			return "ERROR"
		}
	}
	for _, marker := range []string{"warn", "warning"} {
		if hasLogLevelMarker(lower, marker) {
			return "WARN"
		}
	}
	return "INFO"
}

func hasLogLevelMarker(lower, marker string) bool {
	if strings.HasPrefix(lower, marker+" ") || strings.HasPrefix(lower, "["+marker+"]") {
		return true
	}
	for _, pattern := range []string{
		"level=" + marker,
		`level="` + marker + `"`,
		`level":"` + marker + `"`,
		"level: " + marker,
		"[" + marker + "]",
	} {
		if strings.Contains(lower, pattern) {
			return true
		}
	}
	return false
}

func dockerStats(ctx context.Context, ref string) (proto.DockerStats, error) {
	if !validContainerRef(ref) {
		return proto.DockerStats{}, errors.New("invalid container id")
	}
	d := newDockerAPI()
	body, _, err := d.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(ref)+"/stats", url.Values{"stream": {"false"}})
	if err != nil {
		return proto.DockerStats{}, err
	}
	return parseDockerStats(body)
}

func parseDockerStats(body []byte) (proto.DockerStats, error) {
	var raw struct {
		CPUStats struct {
			CPUUsage struct {
				TotalUsage uint64 `json:"total_usage"`
			} `json:"cpu_usage"`
			SystemCPUUsage uint64   `json:"system_cpu_usage"`
			OnlineCPUs     uint32   `json:"online_cpus"`
			PerCPUUsage    []uint64 `json:"percpu_usage"`
		} `json:"cpu_stats"`
		PreCPUStats struct {
			CPUUsage struct {
				TotalUsage uint64 `json:"total_usage"`
			} `json:"cpu_usage"`
			SystemCPUUsage uint64 `json:"system_cpu_usage"`
		} `json:"precpu_stats"`
		MemoryStats struct {
			Usage uint64            `json:"usage"`
			Limit uint64            `json:"limit"`
			Stats map[string]uint64 `json:"stats"`
		} `json:"memory_stats"`
		Networks map[string]struct {
			RxBytes uint64 `json:"rx_bytes"`
			TxBytes uint64 `json:"tx_bytes"`
		} `json:"networks"`
		BlkioStats struct {
			ServiceBytesRecursive []struct {
				Op    string `json:"op"`
				Value uint64 `json:"value"`
			} `json:"io_service_bytes_recursive"`
		} `json:"blkio_stats"`
		PidsStats struct {
			Current uint64 `json:"current"`
		} `json:"pids_stats"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return proto.DockerStats{}, errors.New("invalid docker stats response")
	}
	out := proto.DockerStats{
		MemUsed:  raw.MemoryStats.Usage,
		MemLimit: raw.MemoryStats.Limit,
		Pids:     raw.PidsStats.Current,
	}
	if cache := raw.MemoryStats.Stats["cache"]; out.MemUsed > cache {
		out.MemUsed -= cache
	}
	for _, n := range raw.Networks {
		out.NetRx += n.RxBytes
		out.NetTx += n.TxBytes
	}
	for _, b := range raw.BlkioStats.ServiceBytesRecursive {
		switch strings.ToLower(b.Op) {
		case "read":
			out.BlockRead += b.Value
		case "write":
			out.BlockWrite += b.Value
		}
	}
	cpuDelta := float64(raw.CPUStats.CPUUsage.TotalUsage) - float64(raw.PreCPUStats.CPUUsage.TotalUsage)
	systemDelta := float64(raw.CPUStats.SystemCPUUsage) - float64(raw.PreCPUStats.SystemCPUUsage)
	if cpuDelta > 0 && systemDelta > 0 {
		cpus := float64(raw.CPUStats.OnlineCPUs)
		if cpus <= 0 {
			cpus = float64(len(raw.CPUStats.PerCPUUsage))
		}
		if cpus <= 0 {
			cpus = 1
		}
		out.CPUPercent = (cpuDelta / systemDelta) * cpus * 100
	}
	return out, nil
}

func dockerContainerAction(ctx context.Context, ref, action string) (proto.DockerActionResult, error) {
	if !validContainerRef(ref) {
		return proto.DockerActionResult{}, errors.New("invalid container id")
	}
	switch action {
	case "start", "stop", "restart", "pause", "unpause":
	default:
		return proto.DockerActionResult{}, errors.New("unsupported container action")
	}
	d := newDockerAPI()
	_, status, err := d.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(ref)+"/"+action, nil)
	if err != nil {
		return proto.DockerActionResult{}, err
	}
	return proto.DockerActionResult{OK: true, Message: fmt.Sprintf("%s ok (%d)", action, status)}, nil
}

func validImageRef(ref string) bool {
	return imageRefRE.MatchString(ref)
}

func dockerImages(ctx context.Context) (proto.DockerImageList, error) {
	d := newDockerAPI()
	body, _, err := d.do(ctx, http.MethodGet, "/images/json", nil)
	if err != nil {
		return proto.DockerImageList{}, err
	}
	var raw []struct {
		ID       string   `json:"Id"`
		RepoTags []string `json:"RepoTags"`
		Size     int64    `json:"Size"`
		Created  int64    `json:"Created"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return proto.DockerImageList{}, errors.New("invalid docker images response")
	}
	out := proto.DockerImageList{Images: make([]proto.DockerImage, 0, len(raw))}
	for _, i := range raw {
		out.Images = append(out.Images, proto.DockerImage{ID: i.ID, RepoTags: i.RepoTags, Size: i.Size, Created: i.Created})
	}
	return out, nil
}

func dockerImageInspect(ctx context.Context, ref string) (proto.DockerImageInspect, error) {
	if !validImageRef(ref) {
		return proto.DockerImageInspect{}, errors.New("invalid image id")
	}
	d := newDockerAPI()
	body, _, err := d.do(ctx, http.MethodGet, "/images/"+url.PathEscape(ref)+"/json", nil)
	if err != nil {
		return proto.DockerImageInspect{}, err
	}
	var raw struct {
		ID           string   `json:"Id"`
		RepoTags     []string `json:"RepoTags"`
		RepoDigests  []string `json:"RepoDigests"`
		Architecture string   `json:"Architecture"`
		OS           string   `json:"Os"`
		Size         int64    `json:"Size"`
		Created      string   `json:"Created"`
		Config       struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
		RootFS struct {
			Layers []string `json:"Layers"`
		} `json:"RootFS"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return proto.DockerImageInspect{}, errors.New("invalid docker image inspect response")
	}
	labels := make(map[string]string, len(raw.Config.Labels))
	for k, v := range raw.Config.Labels {
		upper := strings.ToUpper(k)
		for _, marker := range []string{"PASS", "TOKEN", "SECRET", "KEY"} {
			if strings.Contains(upper, marker) {
				v = "<redacted>"
				break
			}
		}
		labels[k] = v
	}
	return proto.DockerImageInspect{
		ID: raw.ID, RepoTags: raw.RepoTags, RepoDigests: raw.RepoDigests,
		Architecture: raw.Architecture, OS: raw.OS, Size: raw.Size, Created: raw.Created,
		LayerCount: len(raw.RootFS.Layers), Labels: labels,
	}, nil
}

func dockerImageRemove(ctx context.Context, ref string) (proto.DockerActionResult, error) {
	if !validImageRef(ref) {
		return proto.DockerActionResult{}, errors.New("invalid image id")
	}
	d := newDockerAPI()
	_, _, err := d.do(ctx, http.MethodDelete, "/images/"+url.PathEscape(ref), nil)
	if err != nil {
		return proto.DockerActionResult{}, err
	}
	return proto.DockerActionResult{OK: true, Message: "image removed"}, nil
}

func dockerVolumes(ctx context.Context) (proto.DockerVolumeList, error) {
	d := newDockerAPI()
	body, _, err := d.do(ctx, http.MethodGet, "/volumes", nil)
	if err != nil {
		return proto.DockerVolumeList{}, err
	}
	var raw struct {
		Volumes []struct {
			Name       string            `json:"Name"`
			Driver     string            `json:"Driver"`
			Mountpoint string            `json:"Mountpoint"`
			CreatedAt  string            `json:"CreatedAt"`
			Labels     map[string]string `json:"Labels"`
		} `json:"Volumes"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return proto.DockerVolumeList{}, errors.New("invalid docker volumes response")
	}
	out := proto.DockerVolumeList{Volumes: make([]proto.DockerVolume, 0, len(raw.Volumes))}
	for _, v := range raw.Volumes {
		out.Volumes = append(out.Volumes, proto.DockerVolume{Name: v.Name, Driver: v.Driver, Mountpoint: v.Mountpoint, CreatedAt: v.CreatedAt, Labels: v.Labels})
	}
	return out, nil
}

func dockerVolumeInspect(ctx context.Context, name string) (proto.DockerVolume, error) {
	if !volumeNameRE.MatchString(name) {
		return proto.DockerVolume{}, errors.New("invalid volume name")
	}
	d := newDockerAPI()
	body, _, err := d.do(ctx, http.MethodGet, "/volumes/"+url.PathEscape(name), nil)
	if err != nil {
		return proto.DockerVolume{}, err
	}
	var raw struct {
		Name       string            `json:"Name"`
		Driver     string            `json:"Driver"`
		Mountpoint string            `json:"Mountpoint"`
		CreatedAt  string            `json:"CreatedAt"`
		Labels     map[string]string `json:"Labels"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return proto.DockerVolume{}, errors.New("invalid docker volume response")
	}
	return proto.DockerVolume{Name: raw.Name, Driver: raw.Driver, Mountpoint: raw.Mountpoint, CreatedAt: raw.CreatedAt, Labels: raw.Labels}, nil
}

func dockerVolumeCreate(ctx context.Context, name, driver string) (proto.DockerCreateResult, error) {
	if !volumeNameRE.MatchString(name) {
		return proto.DockerCreateResult{}, errors.New("invalid volume name")
	}
	if driver == "" {
		driver = "local"
	}
	if !driverRE.MatchString(driver) {
		return proto.DockerCreateResult{}, errors.New("invalid volume driver")
	}
	payload, _ := json.Marshal(map[string]any{"Name": name, "Driver": driver})
	d := newDockerAPI()
	body, _, err := d.doBody(ctx, http.MethodPost, "/volumes/create", nil, payload)
	if err != nil {
		return proto.DockerCreateResult{}, err
	}
	var raw struct {
		Name string `json:"Name"`
	}
	_ = json.Unmarshal(body, &raw)
	return proto.DockerCreateResult{ID: raw.Name}, nil
}

func dockerVolumeRemove(ctx context.Context, name string) (proto.DockerActionResult, error) {
	if !volumeNameRE.MatchString(name) {
		return proto.DockerActionResult{}, errors.New("invalid volume name")
	}
	d := newDockerAPI()
	_, _, err := d.do(ctx, http.MethodDelete, "/volumes/"+url.PathEscape(name), nil)
	if err != nil {
		return proto.DockerActionResult{}, err
	}
	return proto.DockerActionResult{OK: true, Message: "volume removed"}, nil
}

func parseDockerNetworks(body []byte) ([]proto.DockerNetworkResource, error) {
	var raw []struct {
		ID      string `json:"Id"`
		Name    string `json:"Name"`
		Driver  string `json:"Driver"`
		Scope   string `json:"Scope"`
		Created string `json:"Created"`
		IPAM    struct {
			Config []struct {
				Subnet string `json:"Subnet"`
			} `json:"Config"`
		} `json:"IPAM"`
		Containers map[string]struct {
			Name string `json:"Name"`
		} `json:"Containers"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, errors.New("invalid docker networks response")
	}
	out := make([]proto.DockerNetworkResource, 0, len(raw))
	for _, n := range raw {
		item := proto.DockerNetworkResource{ID: n.ID, Name: n.Name, Driver: n.Driver, Scope: n.Scope, Created: n.Created}
		for _, c := range n.IPAM.Config {
			if c.Subnet != "" {
				item.Subnets = append(item.Subnets, c.Subnet)
			}
		}
		for _, c := range n.Containers {
			name := strings.TrimPrefix(c.Name, "/")
			if name == "" {
				name = c.Name
			}
			item.Containers = append(item.Containers, name)
		}
		out = append(out, item)
	}
	return out, nil
}

func dockerNetworks(ctx context.Context) (proto.DockerNetworkList, error) {
	d := newDockerAPI()
	body, _, err := d.do(ctx, http.MethodGet, "/networks", nil)
	if err != nil {
		return proto.DockerNetworkList{}, err
	}
	networks, err := parseDockerNetworks(body)
	if err != nil {
		return proto.DockerNetworkList{}, err
	}
	return proto.DockerNetworkList{Networks: networks}, nil
}

func dockerNetworkInspect(ctx context.Context, id string) (proto.DockerNetworkResource, error) {
	if !containerRefRE.MatchString(id) {
		return proto.DockerNetworkResource{}, errors.New("invalid network id")
	}
	d := newDockerAPI()
	body, _, err := d.do(ctx, http.MethodGet, "/networks/"+url.PathEscape(id), nil)
	if err != nil {
		return proto.DockerNetworkResource{}, err
	}
	// Single-object payload: wrap to reuse the list parser.
	var wrapped []byte
	if len(body) > 0 && body[0] == '{' {
		wrapped = append(append([]byte("["), body...), ']')
	} else {
		wrapped = body
	}
	networks, err := parseDockerNetworks(wrapped)
	if err != nil || len(networks) == 0 {
		return proto.DockerNetworkResource{}, errors.New("invalid docker network response")
	}
	return networks[0], nil
}

func dockerNetworkCreate(ctx context.Context, name, driver, subnet string) (proto.DockerCreateResult, error) {
	if !volumeNameRE.MatchString(name) {
		return proto.DockerCreateResult{}, errors.New("invalid network name")
	}
	if driver == "" {
		driver = "bridge"
	}
	if !driverRE.MatchString(driver) {
		return proto.DockerCreateResult{}, errors.New("invalid network driver")
	}
	req := map[string]any{"Name": name, "Driver": driver, "CheckDuplicate": true}
	if subnet != "" {
		if _, _, err := net.ParseCIDR(subnet); err != nil {
			return proto.DockerCreateResult{}, errors.New("invalid subnet")
		}
		req["IPAM"] = map[string]any{"Config": []map[string]string{{"Subnet": subnet}}}
	}
	payload, _ := json.Marshal(req)
	d := newDockerAPI()
	body, _, err := d.doBody(ctx, http.MethodPost, "/networks/create", nil, payload)
	if err != nil {
		return proto.DockerCreateResult{}, err
	}
	var raw struct {
		ID      string `json:"Id"`
		Warning string `json:"Warning"`
	}
	_ = json.Unmarshal(body, &raw)
	return proto.DockerCreateResult{ID: raw.ID, Warning: raw.Warning}, nil
}

func dockerNetworkRemove(ctx context.Context, id string) (proto.DockerActionResult, error) {
	if !containerRefRE.MatchString(id) {
		return proto.DockerActionResult{}, errors.New("invalid network id")
	}
	d := newDockerAPI()
	_, _, err := d.do(ctx, http.MethodDelete, "/networks/"+url.PathEscape(id), nil)
	if err != nil {
		return proto.DockerActionResult{}, err
	}
	return proto.DockerActionResult{OK: true, Message: "network removed"}, nil
}
