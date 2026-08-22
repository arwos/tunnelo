/*
 *  Copyright (c) 2026 Mikhail Knyazhev <markus621@yandex.com>. All rights reserved.
 *  Use of this source code is governed by a MIT license that can be found in the LICENSE file.
 */

// publish connects a local HTTP service or directory to a tunnelo server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/arwos/tunnelo/internal/client"
	"github.com/arwos/tunnelo/internal/util"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	config, source, publicURL, err := parseConfig(args, stderr)
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stderr, "error:", err)
		}
		return 2
	}
	publisher, err := client.New(config, log.New(stdout, "", 0))
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 2
	}

	fmt.Fprintln(stdout, "Publishing", source)
	fmt.Fprintln(stdout, "URL:", publicURL)
	fmt.Fprintln(stdout, "Status: connecting")
	ctx, stop := util.ContextWithSignals(context.Background())
	defer stop()
	if err := publisher.Run(ctx); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	fmt.Fprintln(stdout, "Status: stopped")
	return 0
}

func parseConfig(args []string, stderr io.Writer) (util.ClientConfig, string, string, error) {
	flags := flag.NewFlagSet("publish", flag.ContinueOnError)
	flags.SetOutput(stderr)
	serverURL := flags.String("server", "", "WebSocket URL of the tunnelo server, e.g. wss://tunnel.example.com/tunnel")
	token := flags.String("token", os.Getenv("TUNNELO_TOKEN"), "client token (default: TUNNELO_TOKEN)")
	subdomain := flags.String("subdomain", "", "reserved subdomain to publish")
	publicDomain := flags.String("public-domain", "", "public base domain; default: hostname from --server")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage:")
		fmt.Fprintln(stderr, "  publish [flags] port <port>")
		fmt.Fprintln(stderr, "  publish [flags] files <directory>")
		fmt.Fprintln(stderr, "\nFlags:")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return util.ClientConfig{}, "", "", err
	}
	arguments := flags.Args()
	if len(arguments) != 2 {
		flags.Usage()
		return util.ClientConfig{}, "", "", errors.New("choose port <port> or files <directory>")
	}
	if strings.TrimSpace(*serverURL) == "" || strings.TrimSpace(*subdomain) == "" {
		return util.ClientConfig{}, "", "", errors.New("--server and --subdomain are required")
	}

	config := util.ClientConfig{
		ServerURL: *serverURL, Token: *token, Subdomain: *subdomain, Timeouts: util.DefaultTimeouts(),
	}
	var source string
	switch arguments[0] {
	case string(util.PublishPort):
		port, err := strconv.Atoi(arguments[1])
		if err != nil {
			return util.ClientConfig{}, "", "", fmt.Errorf("invalid port %q", arguments[1])
		}
		config.Mode, config.LocalPort = util.PublishPort, port
		source = "local HTTP service on 127.0.0.1:" + strconv.Itoa(port)
	case string(util.PublishFiles):
		path, err := filepath.Abs(arguments[1])
		if err != nil {
			return util.ClientConfig{}, "", "", fmt.Errorf("resolve files directory: %w", err)
		}
		info, err := os.Stat(path)
		if err != nil {
			return util.ClientConfig{}, "", "", fmt.Errorf("inspect files directory: %w", err)
		}
		if !info.IsDir() {
			return util.ClientConfig{}, "", "", fmt.Errorf("files path is not a directory: %s", path)
		}
		config.Mode, config.FilesDir = util.PublishFiles, path
		source = "files from " + path
	default:
		flags.Usage()
		return util.ClientConfig{}, "", "", fmt.Errorf("unknown command %q", arguments[0])
	}
	if err := config.Validate(); err != nil {
		return util.ClientConfig{}, "", "", err
	}
	publicURL, err := publicationURL(config.ServerURL, config.Subdomain, *publicDomain)
	if err != nil {
		return util.ClientConfig{}, "", "", err
	}
	return config, source, publicURL, nil
}

func publicationURL(serverURL, subdomain, publicDomain string) (string, error) {
	endpoint, err := url.Parse(serverURL)
	if err != nil || endpoint.Hostname() == "" {
		return "", errors.New("could not derive public URL from --server")
	}
	domain := strings.TrimSuffix(publicDomain, ".")
	if domain == "" {
		domain = endpoint.Host
	}
	scheme := "https"
	if endpoint.Scheme == "ws" {
		scheme = "http"
	}
	return scheme + "://" + subdomain + "." + domain, nil
}
