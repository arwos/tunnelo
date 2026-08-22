package server

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/arwos/tunnelo/internal/auth"
	"github.com/arwos/tunnelo/internal/protocol"
	"github.com/arwos/tunnelo/internal/util"
)

func TestServerForwardsPublicRequest(t *testing.T) {
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	registry := auth.NewRegistry()
	if err := registry.Register(token, "demo"); err != nil {
		t.Fatal(err)
	}
	server, err := New(Config{Server: util.ServerConfig{
		ListenAddr: ":0", BaseDomain: "example.com", TunnelPath: "/tunnel", Timeouts: util.DefaultTimeouts(),
	}, Registry: registry}, nil)
	if err != nil {
		t.Fatal(err)
	}
	public := httptest.NewServer(server.Handler())
	defer public.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tunnelURL := "ws" + strings.TrimPrefix(public.URL, "http") + "/tunnel?subdomain=demo"
	conn, _, err := websocket.Dial(ctx, tunnelURL, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()

	requestDone := make(chan struct{})
	go func() {
		defer close(requestDone)
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		message, err := protocol.Decode(data)
		if err != nil {
			t.Error(err)
			return
		}
		request := message.(*protocol.TunnelRequest)
		if request.Headers.Get("X-Forwarded-For") == "spoofed" {
			t.Error("spoofed forwarding header was accepted")
		}
		response, _ := protocol.Encode(&protocol.TunnelResponse{Type: protocol.TypeResponse, ID: request.ID, Status: http.StatusOK, Headers: http.Header{"X-Tunnel": {"yes"}}, Body: []byte("published")})
		if err := conn.Write(ctx, websocket.MessageText, response); err != nil {
			t.Error(err)
		}
	}()

	request, err := http.NewRequest(http.MethodGet, public.URL+"/hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = "demo.example.com"
	request.Header.Set("X-Forwarded-For", "spoofed")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.Header.Get("X-Tunnel") != "yes" {
		t.Fatalf("unexpected public response: %s, %#v", response.Status, response.Header)
	}
	select {
	case <-requestDone:
	case <-time.After(time.Second):
		t.Fatal("tunnel did not receive public request")
	}
}

func TestTunnelManager(t *testing.T) {
	t.Parallel()
	manager := NewTunnelManager()
	tunnel := &TunnelConn{}
	if err := manager.Register("demo", tunnel); err != nil {
		t.Fatal(err)
	}
	if err := manager.Register("demo", &TunnelConn{}); !errors.Is(err, ErrTunnelExists) {
		t.Fatalf("Register() error = %v, want ErrTunnelExists", err)
	}
	manager.Unregister("demo", &TunnelConn{})
	if _, ok := manager.Get("demo"); !ok {
		t.Fatal("unrelated tunnel unregistered active tunnel")
	}
}

func TestServerLimitsPublicRequests(t *testing.T) {
	t.Parallel()
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	registry := auth.NewRegistry()
	if err := registry.Register(token, "demo"); err != nil {
		t.Fatal(err)
	}
	server, err := New(Config{Server: util.ServerConfig{
		ListenAddr: ":0", BaseDomain: "example.com", TunnelPath: "/tunnel", Timeouts: util.DefaultTimeouts(),
	}, Registry: registry, PublicRequestsPerMinute: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()
	for expected, status := range []int{http.StatusBadGateway, http.StatusTooManyRequests} {
		request := httptest.NewRequest(http.MethodGet, "http://unknown.example.com/", nil)
		request.Host = "unknown.example.com"
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("request %d status = %d, want %d", expected+1, response.Code, status)
		}
	}
}
