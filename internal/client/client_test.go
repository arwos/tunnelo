package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/arwos/tunnelo/internal/protocol"
	"github.com/arwos/tunnelo/internal/util"
)

func TestClientRelaysRequest(t *testing.T) {
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/hello" || r.URL.RawQuery != "name=world" {
			t.Errorf("unexpected local request %s", r.URL)
		}
		w.Header().Set("X-Local", "yes")
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte("hello " + r.URL.Query().Get("name")))
	}))
	defer local.Close()

	result := make(chan *protocol.TunnelResponse, 1)
	tunnel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.URL.Query().Get("subdomain"); got != "demo" {
			t.Errorf("subdomain = %q", got)
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		request := &protocol.TunnelRequest{Type: protocol.TypeRequest, ID: "r-1", Method: http.MethodGet, Path: "/hello?name=world"}
		data, _ := protocol.Encode(request)
		if err := conn.Write(r.Context(), websocket.MessageText, data); err != nil {
			t.Error(err)
			return
		}
		_, data, err = conn.Read(r.Context())
		if err != nil {
			t.Error(err)
			return
		}
		message, err := protocol.Decode(data)
		if err != nil {
			t.Error(err)
			return
		}
		response, ok := message.(*protocol.TunnelResponse)
		if !ok {
			t.Errorf("message is %T, want response", message)
			return
		}
		result <- response
	}))
	defer tunnel.Close()

	client, err := New(util.ClientConfig{
		ServerURL: "ws" + strings.TrimPrefix(tunnel.URL, "http"), Token: "test-token", Subdomain: "demo",
		Mode: util.PublishPort, LocalPort: portFromURL(t, local.URL), Timeouts: util.DefaultTimeouts(),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()

	select {
	case response := <-result:
		if response.Status != http.StatusCreated || string(response.Body) != "hello world" || response.Headers.Get("X-Local") != "yes" {
			t.Fatalf("unexpected response: %#v", response)
		}
		cancel()
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("timed out waiting for tunnel response")
	}
	if err := <-done; err != nil {
		t.Fatalf("Run() error = %v", err)
	}
}

func TestFilterHopHeaders(t *testing.T) {
	t.Parallel()
	headers := http.Header{"Connection": {"X-Remove"}, "X-Remove": {"yes"}, "X-Keep": {"yes"}}
	filtered := filterHopHeaders(headers)
	if filtered.Get("X-Remove") != "" || filtered.Get("Connection") != "" || filtered.Get("X-Keep") != "yes" {
		t.Fatalf("unexpected headers: %#v", filtered)
	}
}

func TestClientServesFilesWithCORS(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "index.html"), []byte("published file"), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := New(util.ClientConfig{
		ServerURL: "wss://tunnel.example.com/tunnel", Token: "test-token", Mode: util.PublishFiles,
		FilesDir: directory, Timeouts: util.DefaultTimeouts(),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	response := client.handleRequest(context.Background(), &protocol.TunnelRequest{
		Type: protocol.TypeRequest, ID: "files-1", Method: http.MethodGet, Path: "/",
	})
	if response.Status != http.StatusOK || string(response.Body) != "published file" {
		t.Fatalf("unexpected response: %#v", response)
	}
	if response.Headers.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("CORS header = %q", response.Headers.Get("Access-Control-Allow-Origin"))
	}
}

func TestClientReconnectsAfterDisconnect(t *testing.T) {
	var connections atomic.Int32
	connected := make(chan int32, 2)
	tunnel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		connection := connections.Add(1)
		connected <- connection
		if connection == 1 {
			_ = conn.Close(websocket.StatusGoingAway, "test reconnect")
			return
		}
		defer conn.CloseNow()
		<-r.Context().Done()
	}))
	defer tunnel.Close()

	client, err := New(util.ClientConfig{
		ServerURL: "ws" + strings.TrimPrefix(tunnel.URL, "http"), Token: "test-token",
		Mode: util.PublishPort, LocalPort: 3000, Timeouts: util.DefaultTimeouts(),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()

	for expected := int32(1); expected <= 2; expected++ {
		select {
		case got := <-connected:
			if got != expected {
				t.Fatalf("connection number = %d, want %d", got, expected)
			}
		case <-time.After(4 * time.Second):
			t.Fatalf("timed out waiting for connection %d", expected)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run() did not stop after cancellation")
	}
}

func TestReconnectDelayUsesBoundedJitter(t *testing.T) {
	t.Parallel()
	for _, attempt := range []int{0, 1, 5, 20} {
		delay := reconnectDelay(attempt)
		if delay < 750*time.Millisecond || delay > reconnectMaxDelay {
			t.Fatalf("reconnectDelay(%d) = %s outside expected range", attempt, delay)
		}
	}
}

func portFromURL(t *testing.T, rawURL string) int {
	t.Helper()
	parts := strings.Split(rawURL, ":")
	if len(parts) != 3 {
		t.Fatalf("unexpected local URL %q", rawURL)
	}
	var port int
	if _, err := fmt.Sscanf(parts[2], "%d", &port); err != nil {
		t.Fatal(err)
	}
	return port
}
