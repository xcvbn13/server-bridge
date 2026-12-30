package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCaptureHelperEnabled(t *testing.T) {
	t.Setenv("WEBRTC_CAPTURE_HELPER", "")
	if captureHelperEnabled() {
		t.Fatal("helper must be opt-in")
	}
	for _, value := range []string{"1", "true", "native", "ON"} {
		t.Setenv("WEBRTC_CAPTURE_HELPER", value)
		if !captureHelperEnabled() {
			t.Fatalf("helper should be enabled for %q", value)
		}
	}
	t.Setenv("WEBRTC_CAPTURE_HELPER", "0")
	if captureHelperEnabled() {
		t.Fatal("helper should be disabled for 0")
	}
}

func TestMaterializeCaptureHelper(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "helper")
	data := []byte("fake-helper-binary")
	path, err := materializeCaptureHelper(data, dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(data) {
		t.Fatalf("helper content = %q", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("helper mode = %v", info.Mode())
	}
	again, err := materializeCaptureHelper(data, dir)
	if err != nil {
		t.Fatal(err)
	}
	if again != path {
		t.Fatalf("path changed: %q vs %q", path, again)
	}
}

func TestParseNativeFrameHeader(t *testing.T) {
	raw := make([]byte, nativeFrameHeaderLen)
	copy(raw, "SBCF")
	raw[4] = 1
	raw[5] = 1
	raw[8] = 0x80
	raw[9] = 0x07
	raw[12] = 0x38
	raw[13] = 0x04
	raw[16] = 0x10
	width, height, payloadLen, keyframe, err := parseNativeFrameHeader(raw)
	if err != nil {
		t.Fatal(err)
	}
	if width != 1920 || height != 1080 || payloadLen != 16 || !keyframe {
		t.Fatalf("header = %d x %d len=%d key=%v", width, height, payloadLen, keyframe)
	}
	raw[0] = 'X'
	if _, _, _, _, err := parseNativeFrameHeader(raw); err == nil {
		t.Fatal("bad magic accepted")
	}
}

func TestSplitAnnexB(t *testing.T) {
	data := []byte{
		0, 0, 0, 1, 0x67, 0x42,
		0, 0, 1, 0x68, 0xce,
		0, 0, 0, 1, 0x65, 0x88, 0x84,
	}
	nals := splitAnnexB(data)
	if len(nals) != 3 {
		t.Fatalf("got %d NALs: %x", len(nals), nals)
	}
	if nals[0][0] != 0x67 || nals[1][0] != 0x68 || nals[2][0] != 0x65 {
		t.Fatalf("unexpected NAL headers: %x %x %x", nals[0][0], nals[1][0], nals[2][0])
	}
}

func TestNativeCaptureArgs(t *testing.T) {
	args := nativeCaptureArgs("wayland", webRTCSettings{Quality: 9, FPS: 30, Scale: 50})
	joined := ""
	for _, arg := range args {
		joined += arg + " "
	}
	for _, want := range []string{"--backend wayland", "--fps 30", "--scale 50", "--gop 60", "--threads 4"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args %q missing %q", joined, want)
		}
	}
}
