package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

func dockerComposeProjects(ctx context.Context) ([]proto.DockerComposeProject, error) {
	d := newDockerAPI()
	body, _, err := d.do(ctx, http.MethodGet, "/containers/json", map[string][]string{"all": {"1"}})
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID     string            `json:"Id"`
		Names  []string          `json:"Names"`
		Image  string            `json:"Image"`
		State  string            `json:"State"`
		Status string            `json:"Status"`
		Labels map[string]string `json:"Labels"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, errors.New("invalid docker containers response")
	}
	items := make([]composeRawContainer, 0, len(raw))
	for _, c := range raw {
		items = append(items, composeRawContainer{ID: c.ID, Names: c.Names, Image: c.Image, State: c.State, Status: c.Status, Labels: c.Labels})
	}
	return parseComposeProjects(items), nil
}

type composeRawContainer struct {
	ID     string
	Names  []string
	Image  string
	State  string
	Status string
	Labels map[string]string
}

func parseComposeProjects(raw []composeRawContainer) []proto.DockerComposeProject {
	type projAccum struct {
		project  proto.DockerComposeProject
		seenCfg  map[string]bool
		services map[string]*proto.DockerComposeService
	}
	projects := make(map[string]*projAccum)
	for _, c := range raw {
		name := strings.TrimSpace(c.Labels["com.docker.compose.project"])
		if name == "" {
			continue
		}
		service := strings.TrimSpace(c.Labels["com.docker.compose.service"])
		if service == "" {
			service = "unknown"
		}
		acc := projects[name]
		if acc == nil {
			acc = &projAccum{
				project:  proto.DockerComposeProject{Name: name},
				seenCfg:  make(map[string]bool),
				services: make(map[string]*proto.DockerComposeService),
			}
			projects[name] = acc
		}
		if wd := strings.TrimSpace(c.Labels["com.docker.compose.project.working_dir"]); wd != "" && acc.project.WorkingDir == "" {
			acc.project.WorkingDir = wd
		}
		for _, f := range strings.Split(c.Labels["com.docker.compose.project.config_files"], ",") {
			f = strings.TrimSpace(f)
			if f != "" && !acc.seenCfg[f] {
				acc.seenCfg[f] = true
				acc.project.ConfigFiles = append(acc.project.ConfigFiles, f)
			}
		}
		svc := acc.services[service]
		if svc == nil {
			svc = &proto.DockerComposeService{Name: service}
			acc.services[service] = svc
		}
		cname := c.ID
		if len(c.Names) > 0 {
			cname = strings.TrimPrefix(c.Names[0], "/")
		}
		svc.Containers = append(svc.Containers, proto.DockerComposeContainer{
			ID: c.ID, Name: cname, Image: c.Image, State: c.State, Status: c.Status,
		})
	}
	out := make([]proto.DockerComposeProject, 0, len(projects))
	for _, acc := range projects {
		p := acc.project
		for _, svc := range acc.services {
			svc.State = composeServiceState(svc.Containers)
			sort.Slice(svc.Containers, func(i, j int) bool { return svc.Containers[i].Name < svc.Containers[j].Name })
			p.Services = append(p.Services, *svc)
		}
		sort.Slice(p.Services, func(i, j int) bool { return p.Services[i].Name < p.Services[j].Name })
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func composeServiceState(containers []proto.DockerComposeContainer) string {
	if len(containers) == 0 {
		return "unknown"
	}
	states := make(map[string]bool)
	for _, c := range containers {
		states[c.State] = true
	}
	for _, s := range []string{"restarting", "paused", "running"} {
		if states[s] {
			return s
		}
	}
	if len(states) == 1 {
		for s := range states {
			return s
		}
	}
	return "exited"
}

func dockerComposeList(ctx context.Context) (proto.DockerComposeList, error) {
	projects, err := dockerComposeProjects(ctx)
	if err != nil {
		return proto.DockerComposeList{}, err
	}
	return proto.DockerComposeList{Projects: projects}, nil
}

func dockerComposeProject(ctx context.Context, name string) (proto.DockerComposeProject, error) {
	if !volumeNameRE.MatchString(name) {
		return proto.DockerComposeProject{}, errors.New("invalid compose project")
	}
	projects, err := dockerComposeProjects(ctx)
	if err != nil {
		return proto.DockerComposeProject{}, err
	}
	for _, p := range projects {
		if p.Name == name {
			return p, nil
		}
	}
	return proto.DockerComposeProject{}, errors.New("compose project not found")
}

func dockerComposeAction(ctx context.Context, name, action string) (proto.DockerActionResult, error) {
	if !volumeNameRE.MatchString(name) {
		return proto.DockerActionResult{}, errors.New("invalid compose project")
	}
	switch action {
	case "up", "down", "restart", "pull", "start", "stop":
	default:
		return proto.DockerActionResult{}, errors.New("unsupported compose action")
	}
	p, err := dockerComposeProject(ctx, name)
	if err != nil {
		return proto.DockerActionResult{}, err
	}
	if p.WorkingDir == "" {
		return proto.DockerActionResult{}, errors.New("compose project working directory unavailable")
	}
	if info, err := os.Stat(p.WorkingDir); err != nil || !info.IsDir() {
		return proto.DockerActionResult{}, errors.New("compose project working directory not accessible")
	}
	args := []string{"compose", "-p", p.Name}
	for _, f := range p.ConfigFiles {
		if !filepath.IsAbs(f) {
			f = filepath.Join(p.WorkingDir, f)
		}
		args = append(args, "-f", f)
	}
	if action == "up" {
		args = append(args, "up", "-d")
	} else {
		args = append(args, action)
	}
	stdout, stderr, err := runCmdDir(ctx, p.WorkingDir, "docker", args...)
	if err != nil {
		return proto.DockerActionResult{}, err
	}
	msg := strings.TrimSpace(stdout)
	if msg == "" {
		msg = strings.TrimSpace(stderr)
	}
	if msg == "" {
		msg = action + " ok"
	}
	if len(msg) > 16384 {
		msg = msg[:16384]
	}
	return proto.DockerActionResult{OK: true, Message: msg}, nil
}

func dockerComposeLogs(ctx context.Context, name, service string, lines int) (proto.DockerLogs, error) {
	if !volumeNameRE.MatchString(name) {
		return proto.DockerLogs{}, errors.New("invalid compose project")
	}
	if !containerRefRE.MatchString(service) {
		return proto.DockerLogs{}, errors.New("invalid compose service")
	}
	if lines <= 0 {
		lines = 200
	}
	if lines > 1000 {
		lines = 1000
	}
	p, err := dockerComposeProject(ctx, name)
	if err != nil {
		return proto.DockerLogs{}, err
	}
	var ids []string
	for _, svc := range p.Services {
		if svc.Name != service {
			continue
		}
		for _, c := range svc.Containers {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return proto.DockerLogs{}, errors.New("compose service not found")
	}
	combined := make([]proto.LogEntry, 0)
	for _, id := range ids {
		res, err := dockerLogs(ctx, id, lines)
		if err != nil {
			return proto.DockerLogs{}, err
		}
		combined = append(combined, res.Entries...)
	}
	sortLogEntriesNewestFirst(combined)
	if len(combined) > lines {
		combined = combined[:lines]
	}
	return proto.DockerLogs{Entries: combined}, nil
}
