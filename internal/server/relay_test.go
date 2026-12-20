package server

import (
	"testing"

	"github.com/coder/websocket"
)

func TestParseTerminalResize(t *testing.T) {
	cols, rows, ok := parseTerminalResize(websocket.MessageBinary, []byte(`{"type":"resize","cols":100,"rows":30}`))
	if !ok || cols != 100 || rows != 30 {
		t.Fatalf("binary resize = %d,%d ok=%v", cols, rows, ok)
	}
	if _, _, ok := parseTerminalResize(websocket.MessageText, []byte(`{"type":"resize","cols":100,"rows":30}`)); ok {
		t.Fatal("text frame must stay terminal input")
	}
	if _, _, ok := parseTerminalResize(websocket.MessageBinary, []byte(`{"type":"other"}`)); ok {
		t.Fatal("unknown control must be ignored")
	}
	cols, rows, ok = parseTerminalResize(websocket.MessageBinary, []byte(`{"type":"resize","cols":999,"rows":1}`))
	if !ok || cols != 300 || rows != 5 {
		t.Fatalf("clamped resize = %d,%d ok=%v", cols, rows, ok)
	}
}
