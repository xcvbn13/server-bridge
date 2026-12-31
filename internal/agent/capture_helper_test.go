package agent

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/pion/rtcp"
)

func TestCaptureHelperEnabled(t *testing.T) {
	t.Setenv("WEBRTC_CAPTURE_HELPER", "")
	if !captureHelperEnabled() {
		t.Fatal("helper must be enabled by default")
	}
	for _, value := range []string{"1", "true", "native", "ON"} {
		t.Setenv("WEBRTC_CAPTURE_HELPER", value)
		if !captureHelperEnabled() {
			t.Fatalf("helper should be enabled for %q", value)
		}
	}
	for _, value := range []string{"0", "false", "OFF", "no", "legacy"} {
		t.Setenv("WEBRTC_CAPTURE_HELPER", value)
		if captureHelperEnabled() {
			t.Fatalf("helper should be disabled for %q", value)
		}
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
	for _, want := range []string{"--backend wayland", "--fps 30", "--idle-fps 10", "--scale 50", "--gop 60", "--threads " + strconv.Itoa(nativeCaptureThreads())} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args %q missing %q", joined, want)
		}
	}
}

func TestHasKeyframeRequest(t *testing.T) {
	if hasKeyframeRequest(nil) {
		t.Fatal("nil packets requested keyframe")
	}
	if !hasKeyframeRequest([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: 1}}) {
		t.Fatal("PLI not detected")
	}
	if hasKeyframeRequest([]rtcp.Packet{&rtcp.TransportLayerNack{MediaSSRC: 1}}) {
		t.Fatal("NACK treated as keyframe request")
	}
}

func TestRequestNativeKeyframe(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	proc := &captureProcess{ipc: client}
	done := make(chan []byte, 1)
	go func() {
		buf := make([]byte, len(nativeKeyframeRequest))
		_, _ = io.ReadFull(server, buf)
		done <- buf
	}()
	proc.requestNativeKeyframe()
	if got := string(<-done); got != nativeKeyframeRequest {
		t.Fatalf("request = %q", got)
	}
}

func TestSendPointerPosition(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	proc := &captureProcess{ipc: client}
	done := make(chan []byte, 1)
	go func() {
		buf := make([]byte, nativePointerMsgLen)
		_, _ = io.ReadFull(server, buf)
		done <- buf
	}()
	proc.sendPointerPosition(0.5, 1)
	got := <-done
	if string(got[0:4]) != nativePointerEvent {
		t.Fatalf("magic = %q", got[0:4])
	}
	if x := uint16(got[4]) | uint16(got[5])<<8; x != 32768 {
		t.Fatalf("x = %d", x)
	}
	if y := uint16(got[6]) | uint16(got[7])<<8; y != 65535 {
		t.Fatalf("y = %d", y)
	}
	if got := normalizedPointerCoord(-1); got != 0 {
		t.Fatalf("clamped low = %d", got)
	}
	if got := normalizedPointerCoord(2); got != 65535 {
		t.Fatalf("clamped high = %d", got)
	}
}

func TestNativeCaptureDefaultsKeep1080p60(t *testing.T) {
	settings := defaultWebRTCSettings()
	args := strings.Join(nativeCaptureArgs("wayland", settings), " ")
	for _, want := range []string{"--fps 60", "--scale 100", "--idle-fps 10"} {
		if !strings.Contains(args, want) {
			t.Fatalf("default args %q missing %q", args, want)
		}
	}
	for fps, want := range map[int]int{0: 10, 5: 5, 30: 10, 60: 10} {
		if got := nativeIdleFPS(fps); got != want {
			t.Fatalf("idle fps for %d = %d, want %d", fps, got, want)
		}
	}
}
