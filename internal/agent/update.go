package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const maxAgentBinarySize = 128 << 20

func agentAssetName(goos, goarch string) string {
	if goos != "linux" {
		return ""
	}
	if goarch == "arm" {
		goarch = "armv7"
	}
	switch goarch {
	case "amd64", "arm64", "armv7":
		return "server-bridge-linux-" + goarch
	default:
		return ""
	}
}

func parseChecksum(data []byte, name string) (string, bool) {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != name {
			continue
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != sha256.Size*2 {
			continue
		}
		if _, err := hex.DecodeString(sum); err != nil {
			continue
		}
		return sum, true
	}
	return "", false
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fetchAgentChecksum(serverURL, name string) (string, error) {
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Get(strings.TrimRight(serverURL, "/") + "/download/SHA256SUMS")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("checksum status %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	sum, ok := parseChecksum(data, name)
	if !ok {
		return "", fmt.Errorf("checksum missing for %s", name)
	}
	return sum, nil
}

func replaceAgentBinary(exe, binaryURL, expected string) error {
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(binaryURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download status %s", resp.Status)
	}
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".server-bridge-agent-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, maxAgentBinarySize+1))
	if err != nil {
		return err
	}
	if n > maxAgentBinarySize {
		return fmt.Errorf("agent binary too large")
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != expected {
		return fmt.Errorf("agent checksum mismatch")
	}
	if err := tmp.Chmod(0o755); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, exe); err != nil {
		return err
	}
	ok = true
	return nil
}

// selfUpdate replaces the running agent binary when the server publishes a
// different checksum for this architecture, then execs into the new binary.
// The enrollment config is left untouched.
func selfUpdate(serverURL string) error {
	name := agentAssetName(runtime.GOOS, runtime.GOARCH)
	if name == "" {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	current, err := fileSHA256(exe)
	if err != nil {
		return err
	}
	expected, err := fetchAgentChecksum(serverURL, name)
	if err != nil {
		return err
	}
	if current == expected {
		return nil
	}
	binaryURL := strings.TrimRight(serverURL, "/") + "/download/" + name
	if err := replaceAgentBinary(exe, binaryURL, expected); err != nil {
		return err
	}
	log.Printf("agent updated (%s), restarting", expected[:12])
	return syscall.Exec(exe, os.Args, os.Environ())
}
