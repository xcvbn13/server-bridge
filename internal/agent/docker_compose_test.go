package agent

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestParseComposeProjects(t *testing.T) {
	raw := []composeRawContainer{
		{
			ID: "c1", Names: []string{"/proj-web-1"}, Image: "nginx", State: "running", Status: "Up",
			Labels: map[string]string{
				"com.docker.compose.project":              "proj",
				"com.docker.compose.service":              "web",
				"com.docker.compose.project.working_dir":  "/srv/proj",
				"com.docker.compose.project.config_files": "/srv/proj/docker-compose.yml,/srv/proj/override.yml",
			},
		},
		{
			ID: "c2", Names: []string{"/proj-db-1"}, Image: "postgres", State: "exited", Status: "Exited",
			Labels: map[string]string{
				"com.docker.compose.project":             "proj",
				"com.docker.compose.service":             "db",
				"com.docker.compose.project.working_dir": "/srv/proj",
			},
		},
		{ID: "c3", Names: []string{"/plain"}, Image: "alpine", State: "running", Labels: map[string]string{}},
	}
	projects := parseComposeProjects(raw)
	if len(projects) != 1 || projects[0].Name != "proj" || projects[0].WorkingDir != "/srv/proj" {
		t.Fatalf("projects = %+v", projects)
	}
	if len(projects[0].ConfigFiles) != 2 || len(projects[0].Services) != 2 {
		t.Fatalf("project = %+v", projects[0])
	}
	if projects[0].Services[0].Name != "db" || projects[0].Services[0].State != "exited" {
		t.Fatalf("db service = %+v", projects[0].Services[0])
	}
	if projects[0].Services[1].Name != "web" || projects[0].Services[1].State != "running" {
		t.Fatalf("web service = %+v", projects[0].Services[1])
	}
}

func TestDockerComposeActionNoShell(t *testing.T) {
	dir := t.TempDir()
	// Fake docker records its exact argument slice and cwd.
	script := `#!/bin/sh
printf '%s\n' "$PWD|$*" > "$PWD/args.txt"
`
	// Put fake docker in temp PATH dir.
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))

	// No project exists => action must fail before executing docker.
	if _, err := dockerComposeAction(t.Context(), "../evil", "up"); err == nil {
		t.Fatal("invalid project should fail")
	}
	if _, err := dockerComposeAction(t.Context(), "missing", "up"); err == nil {
		t.Fatal("missing project should fail")
	}
	_ = dir
}

func TestDockerComposeActionBuildsFixedArgs(t *testing.T) {
	work := t.TempDir()
	cfg := filepath.Join(work, "docker-compose.yml")
	if err := os.WriteFile(cfg, []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Fake docker records cwd and exact args, then succeeds.
	binDir := t.TempDir()
	script := `#!/bin/sh
printf '%s|%s\n' "$PWD" "$*" > "` + filepath.Join(work, "args.txt") + `"
printf 'compose ok\n'
`
	if err := os.WriteFile(filepath.Join(binDir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/json" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`[{"Id":"c1","Names":["/proj-web-1"],"Image":"nginx","State":"running","Status":"Up","Labels":{"com.docker.compose.project":"proj","com.docker.compose.service":"web","com.docker.compose.project.working_dir":"` + work + `","com.docker.compose.project.config_files":"` + cfg + `"}}]`))
	}))
	defer srv.Close()
	t.Setenv("DOCKER_HOST", srv.URL)

	res, err := dockerComposeAction(t.Context(), "proj", "restart")
	if err != nil || !res.OK || res.Message != "compose ok" {
		t.Fatalf("action = %+v err=%v", res, err)
	}
	raw, err := os.ReadFile(filepath.Join(work, "args.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := work + "|compose -p proj -f " + cfg + " restart\n"
	if string(raw) != want {
		t.Fatalf("docker args = %q, want %q", string(raw), want)
	}
	if _, err := dockerComposeAction(t.Context(), "proj", "rm -rf /"); err == nil {
		t.Fatal("unsupported compose action should fail")
	}
}
