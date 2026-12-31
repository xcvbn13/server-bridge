package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os/exec"
	"strings"
	"time"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

// serveManage handles structured management requests on a yamux stream. Each
// request is one JSON line and gets one JSON line response.
func serveManage(stream net.Conn, br *bufio.Reader) {
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			return
		}
		var req proto.ManageRequest
		if err := json.Unmarshal(line, &req); err != nil {
			writeJSONLine(stream, proto.ManageResponse{Error: "invalid management request"})
			continue
		}
		res := dispatchManage(req)
		writeJSONLine(stream, res)
	}
}

func dispatchManage(req proto.ManageRequest) proto.ManageResponse {
	timeout := 30 * time.Second
	if req.Op == "docker.image.pull" || req.Op == "docker.container.action" || strings.HasPrefix(req.Op, "docker.compose.action") {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var (
		data any
		err  error
	)
	switch req.Op {
	case "services.list":
		data, err = listServices(ctx)
	case "services.get":
		var args struct {
			Unit string `json:"unit"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = getService(ctx, args.Unit)
		}
	case "services.logs":
		var args struct {
			Unit  string `json:"unit"`
			Lines int    `json:"lines"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = serviceLogs(ctx, args.Unit, args.Lines)
		}
	case "services.action":
		var args struct {
			Unit   string `json:"unit"`
			Action string `json:"action"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = serviceAction(ctx, args.Unit, args.Action)
		}
	case "processes.list":
		data, err = listProcesses(ctx)
	case "processes.kill":
		var args struct {
			PID    int    `json:"pid"`
			Signal string `json:"signal"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = killProcess(ctx, args.PID, args.Signal)
		}
	case "docker.overview":
		data, err = dockerOverview(ctx)
	case "docker.containers":
		var args struct {
			All bool `json:"all"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerContainers(ctx, args.All)
		}
	case "docker.inspect":
		var args struct {
			Container string `json:"container"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerInspect(ctx, args.Container)
		}
	case "docker.logs":
		var args struct {
			Container string `json:"container"`
			Lines     int    `json:"lines"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerLogs(ctx, args.Container, args.Lines)
		}
	case "docker.stats":
		var args struct {
			Container string `json:"container"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerStats(ctx, args.Container)
		}
	case "docker.container.action":
		var args struct {
			Container string `json:"container"`
			Action    string `json:"action"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerContainerAction(ctx, args.Container, args.Action)
		}
	case "docker.images.list":
		data, err = dockerImages(ctx)
	case "docker.images.inspect":
		var args struct {
			Image string `json:"image"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerImageInspect(ctx, args.Image)
		}
	case "docker.images.remove":
		var args struct {
			Image string `json:"image"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerImageRemove(ctx, args.Image)
		}
	case "docker.volumes.list":
		data, err = dockerVolumes(ctx)
	case "docker.volumes.inspect":
		var args struct {
			Volume string `json:"volume"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerVolumeInspect(ctx, args.Volume)
		}
	case "docker.volumes.create":
		var args struct {
			Name   string `json:"name"`
			Driver string `json:"driver"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerVolumeCreate(ctx, args.Name, args.Driver)
		}
	case "docker.volumes.remove":
		var args struct {
			Volume string `json:"volume"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerVolumeRemove(ctx, args.Volume)
		}
	case "docker.networks.list":
		data, err = dockerNetworks(ctx)
	case "docker.networks.inspect":
		var args struct {
			Network string `json:"network"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerNetworkInspect(ctx, args.Network)
		}
	case "docker.networks.create":
		var args struct {
			Name   string `json:"name"`
			Driver string `json:"driver"`
			Subnet string `json:"subnet"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerNetworkCreate(ctx, args.Name, args.Driver, args.Subnet)
		}
	case "docker.networks.remove":
		var args struct {
			Network string `json:"network"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerNetworkRemove(ctx, args.Network)
		}
	case "docker.compose.list":
		data, err = dockerComposeList(ctx)
	case "docker.compose.get":
		var args struct {
			Project string `json:"project"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerComposeProject(ctx, args.Project)
		}
	case "docker.compose.action":
		var args struct {
			Project string `json:"project"`
			Action  string `json:"action"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerComposeAction(ctx, args.Project, args.Action)
		}
	case "docker.compose.logs":
		var args struct {
			Project string `json:"project"`
			Service string `json:"service"`
			Lines   int    `json:"lines"`
		}
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = dockerComposeLogs(ctx, args.Project, args.Service, args.Lines)
		}
	case "logs.query":
		var args logQueryArgs
		err = decodeManageArgs(req.Args, &args)
		if err == nil {
			data, err = logExplorerQuery(ctx, args)
		}
	default:
		err = errors.New("unknown management operation")
	}
	if err != nil {
		return proto.ManageResponse{OK: false, Error: err.Error()}
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return proto.ManageResponse{OK: false, Error: "encode management response"}
	}
	return proto.ManageResponse{OK: true, Data: raw}
}

func decodeManageArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return errors.New("invalid management arguments")
	}
	return nil
}

func runCmd(ctx context.Context, name string, args ...string) (string, string, error) {
	return runCmdDir(ctx, "", name, args...)
}

func runCmdDir(ctx context.Context, dir, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.String(), stderr.String(), nil
	}
	if ctx.Err() != nil {
		return stdout.String(), stderr.String(), errors.New("command timed out")
	}
	msg := strings.TrimSpace(stderr.String())
	if msg == "" {
		msg = strings.TrimSpace(stdout.String())
	}
	if msg == "" {
		msg = err.Error()
	}
	if len(msg) > 4096 {
		msg = msg[:4096]
	}
	return stdout.String(), stderr.String(), errors.New(msg)
}
