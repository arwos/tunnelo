/*
 *  Copyright (c) 2026 Mikhail Knyazhev <markus621@yandex.com>. All rights reserved.
 *  Use of this source code is governed by a MIT license that can be found in the LICENSE file.
 */

// publish-server is the public endpoint for tunnelo clients.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/arwos/tunnelo/internal/auth"
	"github.com/arwos/tunnelo/internal/server"
	"github.com/arwos/tunnelo/internal/util"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	config, tlsConfig, certFile, keyFile, err := parseConfig(args, stderr)
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stderr, "error:", err)
		}
		return 2
	}
	tunnelServer, err := server.New(config, log.New(stdout, "", 0))
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}

	httpServer := &http.Server{
		Addr:              config.Server.ListenAddr,
		Handler:           tunnelServer.Handler(),
		ReadHeaderTimeout: config.Server.Timeouts.Connect,
		WriteTimeout:      config.Server.Timeouts.Request,
		IdleTimeout:       config.Server.Timeouts.Heartbeat * 3,
		TLSConfig:         tlsConfig,
	}
	listener, err := net.Listen("tcp", httpServer.Addr)
	if err != nil {
		fmt.Fprintln(stderr, "error: listen:", err)
		return 1
	}
	defer listener.Close()

	fmt.Fprintln(stdout, "Listening:", listener.Addr())
	fmt.Fprintln(stdout, "Public domain: *."+config.Server.BaseDomain)
	fmt.Fprintln(stdout, "Tunnel endpoint:", config.Server.TunnelPath)
	if certFile != "" {
		fmt.Fprintln(stdout, "TLS: enabled")
	} else {
		fmt.Fprintln(stdout, "TLS: disabled")
	}

	ctx, stop := util.ContextWithSignals(context.Background())
	defer stop()
	shutdownDone := make(chan struct{})
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
		close(shutdownDone)
	}()

	if certFile != "" {
		err = httpServer.ServeTLS(listener, certFile, keyFile)
	} else {
		err = httpServer.Serve(listener)
	}
	if errors.Is(err, http.ErrServerClosed) {
		<-shutdownDone
		fmt.Fprintln(stdout, "Server stopped")
		return 0
	}
	fmt.Fprintln(stderr, "error: serve:", err)
	return 1
}

func parseConfig(args []string, stderr io.Writer) (server.Config, *tls.Config, string, string, error) {
	flags := flag.NewFlagSet("publish-server", flag.ContinueOnError)
	flags.SetOutput(stderr)
	listenAddr := flags.String("listen", ":8080", "address for public HTTP(S) traffic and the tunnel endpoint")
	domain := flags.String("domain", "", "base public domain, e.g. example.com")
	tunnelPath := flags.String("tunnel-path", "/tunnel", "WebSocket tunnel endpoint path")
	credentialValues := multiValue{}
	flags.Var(&credentialValues, "credential", "token:subdomain[,subdomain...] (may be repeated)")
	maxRequests := flags.Int("max-concurrent-requests", 100, "maximum public requests handled concurrently")
	rate := flags.Int("tunnel-rate-limit", 60, "tunnel connection attempts per minute per IP")
	publicRate := flags.Int("public-rate-limit", 600, "public HTTP requests per minute per IP")
	certFile := flags.String("tls-cert", "", "path to PEM TLS certificate")
	keyFile := flags.String("tls-key", "", "path to PEM TLS private key")
	clientCAFile := flags.String("tls-client-ca", "", "path to PEM CA for optional mTLS client verification")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage: publish-server --domain example.com --credential TOKEN:demo [flags]")
		fmt.Fprintln(stderr, "\nEach --credential value gives one client token access to listed subdomains.")
		fmt.Fprintln(stderr, "\nFlags:")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return server.Config{}, nil, "", "", err
	}
	if flags.NArg() != 0 {
		flags.Usage()
		return server.Config{}, nil, "", "", errors.New("unexpected positional arguments")
	}
	if strings.TrimSpace(*domain) == "" {
		return server.Config{}, nil, "", "", errors.New("--domain is required")
	}
	if len(credentialValues) == 0 {
		return server.Config{}, nil, "", "", errors.New("at least one --credential is required")
	}
	if (*certFile == "") != (*keyFile == "") {
		return server.Config{}, nil, "", "", errors.New("--tls-cert and --tls-key must be provided together")
	}
	if *clientCAFile != "" && *certFile == "" {
		return server.Config{}, nil, "", "", errors.New("--tls-client-ca requires --tls-cert and --tls-key")
	}

	registry, err := credentialRegistry(credentialValues)
	if err != nil {
		return server.Config{}, nil, "", "", err
	}
	config := server.Config{
		Server: util.ServerConfig{
			ListenAddr: *listenAddr, BaseDomain: *domain, TunnelPath: *tunnelPath, Timeouts: util.DefaultTimeouts(),
		},
		Registry: registry, MaxConcurrentRequests: *maxRequests, TunnelConnectionsPerMinute: *rate, PublicRequestsPerMinute: *publicRate,
	}
	if _, err := server.New(config, nil); err != nil {
		return server.Config{}, nil, "", "", err
	}
	tlsConfig, err := clientTLSConfig(*clientCAFile)
	if err != nil {
		return server.Config{}, nil, "", "", err
	}
	return config, tlsConfig, *certFile, *keyFile, nil
}

type multiValue []string

func (m *multiValue) String() string { return strings.Join(*m, ", ") }
func (m *multiValue) Set(value string) error {
	*m = append(*m, value)
	return nil
}

func credentialRegistry(credentials []string) (*auth.Registry, error) {
	registry := auth.NewRegistry()
	for _, credential := range credentials {
		token, rawSubdomains, ok := strings.Cut(credential, ":")
		if !ok || token == "" || rawSubdomains == "" {
			return nil, fmt.Errorf("credential must have TOKEN:subdomain[,subdomain...] format")
		}
		subdomains := strings.Split(rawSubdomains, ",")
		if err := registry.Register(token, subdomains...); err != nil {
			return nil, fmt.Errorf("register credential: %w", err)
		}
	}
	return registry, nil
}

func clientTLSConfig(caFile string) (*tls.Config, error) {
	if caFile == "" {
		return nil, nil
	}
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("read TLS client CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("TLS client CA does not contain a certificate")
	}
	return &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool, MinVersion: tls.VersionTLS12}, nil
}
