package integration_test

import (
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/arwos/tunnelo/internal/auth"
	"github.com/arwos/tunnelo/internal/client"
	"github.com/arwos/tunnelo/internal/server"
	"github.com/arwos/tunnelo/internal/util"
)

func TestHTTPRoundTripThroughTunnel(t *testing.T) {
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	registry := auth.NewRegistry()
	if err := registry.Register(token, "demo"); err != nil {
		t.Fatal(err)
	}
	tunnelServer, err := server.New(server.Config{
		Server: util.ServerConfig{
			ListenAddr: "127.0.0.1:0", BaseDomain: "example.test", TunnelPath: "/tunnel", Timeouts: util.DefaultTimeouts(),
		},
		Registry: registry,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	publicServer := httptest.NewServer(tunnelServer.Handler())
	defer publicServer.Close()

	localServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/health" || r.URL.RawQuery != "full=true" {
			t.Errorf("unexpected forwarded URL: %s", r.URL)
		}
		if r.Header.Get("X-Forwarded-Host") != "demo.example.test" {
			t.Errorf("X-Forwarded-Host = %q", r.Header.Get("X-Forwarded-Host"))
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"status":"healthy"}`))
	}))
	defer localServer.Close()

	publisher, err := client.New(util.ClientConfig{
		ServerURL: websocketURL(publicServer.URL) + "/tunnel",
		Token:     token, Subdomain: "demo", Mode: util.PublishPort,
		LocalPort: port(t, localServer.URL), Timeouts: util.DefaultTimeouts(),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	clientDone := make(chan error, 1)
	go func() { clientDone <- publisher.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case err := <-clientDone:
			if err != nil {
				t.Errorf("client Run() error = %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Error("client did not stop after context cancellation")
		}
	}()

	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, connected := tunnelServer.Manager().Get("demo"); connected {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("client did not establish a tunnel")
		}
		time.Sleep(10 * time.Millisecond)
	}

	request, err := http.NewRequest(http.MethodGet, publicServer.URL+"/api/health?full=true", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = "demo.example.test"
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusAccepted || response.Header.Get("Content-Type") != "application/json" || string(body) != `{"status":"healthy"}` {
		t.Fatalf("unexpected public response: status=%d headers=%v body=%q", response.StatusCode, response.Header, body)
	}
}

func websocketURL(httpURL string) string {
	return "ws" + strings.TrimPrefix(httpURL, "http")
}

func port(t *testing.T, rawURL string) int {
	t.Helper()
	endpoint, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	_, rawPort, err := net.SplitHostPort(endpoint.Host)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil {
		t.Fatal(err)
	}
	return port
}
