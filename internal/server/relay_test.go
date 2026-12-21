package server

import (
	"bufio"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"

	"github.com/xcvbn13/server-bridge/internal/proto"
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

func TestSendTerminalResizeDeliversHeader(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	sender, err := yamux.Client(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	receiver, err := yamux.Server(b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()

	got := make(chan proto.Header, 1)
	go func() {
		stream, err := receiver.Accept()
		if err != nil {
			return
		}
		defer stream.Close()
		line, err := bufio.NewReader(stream).ReadBytes('\n')
		if err != nil {
			return
		}
		var h proto.Header
		if json.Unmarshal(line, &h) == nil {
			got <- h
		}
	}()
	sendTerminalResize(sender, "sess-1", 123, 45)
	select {
	case h := <-got:
		if h.Kind != "resize" || h.SessionID != "sess-1" || h.Cols != 123 || h.Rows != 45 {
			t.Fatalf("header = %+v", h)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resize stream was not delivered")
	}
}
