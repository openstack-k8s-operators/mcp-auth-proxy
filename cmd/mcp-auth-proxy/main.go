/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Command mcp-auth-proxy is a loopback sidecar that forwards MCP requests to
// an upstream server, injecting a rotating Kubernetes projected
// ServiceAccount token as a bearer credential.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/openstack-k8s-operators/mcp-auth-proxy/pkg/authproxy"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "healthcheck":
			if err := runHealthcheckCmd(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "mcp-auth-proxy healthcheck failed: %v\n", err)
				os.Exit(1)
			}
			return
		case "version", "--version", "-version":
			fmt.Println(version)
			return
		}
	}

	cfg, err := parseFlags(flag.CommandLine, os.Args[1:], os.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}

	if cfg.AllowInsecureUpstream && strings.HasPrefix(strings.ToLower(strings.TrimSpace(cfg.UpstreamURL)), "http://") {
		log.Printf("warning: upstream %s is plain http; the bearer token is sent unencrypted. "+
			"Only use this where the network path is otherwise protected.", cfg.UpstreamURL)
	} else if strings.TrimSpace(cfg.CAFile) == "" {
		log.Printf("warning: --ca-file not set; upstream TLS is verified against the system trust store. " +
			"An endpoint signed by an internal CA will fail the TLS handshake (fail-closed) unless its CA is set via --ca-file.")
	}

	if err := run(cfg); err != nil {
		log.Fatalf("mcp-auth-proxy fatal error: %v", err)
	}
}

func parseFlags(fs *flag.FlagSet, args []string, output io.Writer) (authproxy.Config, error) {
	fs.SetOutput(output)
	listenAddr := fs.String("listen", envOrDefault("MCP_PROXY_LISTEN", authproxy.DefaultListenAddr), "Loopback HTTP listen address (non-loopback refused)")
	upstreamURL := fs.String("upstream", envOrDefault("MCP_PROXY_UPSTREAM", ""), "Upstream MCP server URL (https unless --allow-insecure-upstream)")
	tokenFile := fs.String("token-file", envOrDefault("MCP_PROXY_TOKEN_FILE", ""), "Path to rotating projected ServiceAccount token file")
	caFile := fs.String("ca-file", envOrDefault("MCP_PROXY_CA_FILE", ""), "Optional PEM CA bundle file for upstream HTTPS verification (hot-reloaded)")
	clientCertFile := fs.String("client-cert", envOrDefault("MCP_PROXY_CLIENT_CERT", ""), "Optional PEM client certificate file for mTLS (hot-reloaded)")
	clientKeyFile := fs.String("client-key", envOrDefault("MCP_PROXY_CLIENT_KEY", ""), "Optional PEM client private key file for mTLS (hot-reloaded)")
	tokenCacheTTL := fs.Duration("token-cache-ttl", envDurationOrDefault("MCP_PROXY_TOKEN_CACHE_TTL", authproxy.DefaultTokenCacheTTL), "Cache TTL for reading --token-file before re-reading")
	upstreamTimeout := fs.Duration("upstream-timeout", envDurationOrDefault("MCP_PROXY_UPSTREAM_TIMEOUT", authproxy.DefaultUpstreamTimeout), "Upstream response header timeout")
	allowInsecure := fs.Bool("allow-insecure-upstream", envBoolOrDefault("MCP_PROXY_ALLOW_INSECURE_UPSTREAM", false), "Permit a plain-http upstream (token is sent unencrypted)")
	if err := fs.Parse(args); err != nil {
		return authproxy.Config{}, err
	}
	if fs.NArg() > 0 {
		err := fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
		fmt.Fprintln(output, err)
		return authproxy.Config{}, err
	}
	return authproxy.Config{
		ListenAddr:            *listenAddr,
		UpstreamURL:           *upstreamURL,
		TokenFile:             *tokenFile,
		CAFile:                *caFile,
		ClientCertFile:        *clientCertFile,
		ClientKeyFile:         *clientKeyFile,
		TokenCacheTTL:         *tokenCacheTTL,
		UpstreamTimeout:       *upstreamTimeout,
		AllowInsecureUpstream: *allowInsecure,
	}, nil
}

func run(cfg authproxy.Config) error {
	proxy, err := authproxy.NewProxy(cfg)
	if err != nil {
		return err
	}
	defer proxy.Close()

	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listening on %s: %w", cfg.ListenAddr, err)
	}

	srv := &http.Server{
		Handler:           proxy,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// WriteTimeout is intentionally 0 so long-lived MCP Streamable HTTP / SSE
		// responses are not prematurely severed; upstream response budgets are
		// enforced by --upstream-timeout on the upstream transport.
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("mcp-auth-proxy %s listening on http://%s -> %s (ca=%v, mtls=%v, tokenCacheTTL=%s, upstreamTimeout=%s)",
			version,
			ln.Addr().String(),
			proxy.Upstream().String(),
			strings.TrimSpace(cfg.CAFile) != "",
			strings.TrimSpace(cfg.ClientCertFile) != "",
			cfg.TokenCacheTTL,
			cfg.UpstreamTimeout,
		)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-errCh:
		return err
	case sig := <-sigCh:
		log.Printf("received signal %s, shutting down gracefully", sig)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return srv.Shutdown(ctx)
	}
}

func runHealthcheckCmd(args []string) error {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	addr := fs.String("addr", envOrDefault("MCP_PROXY_LISTEN", authproxy.DefaultListenAddr), "Loopback address of running mcp-auth-proxy (host:port)")
	timeout := fs.Duration("timeout", authproxy.DefaultHealthcheckTimeout, "Timeout for healthcheck HTTP request")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	return authproxy.CheckHealth(context.Background(), *addr, *timeout)
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envDurationOrDefault(key string, fallback time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		log.Printf("mcp-auth-proxy: ignoring invalid duration %s=%q: %v", key, v, err)
		return fallback
	}
	return d
}

func envBoolOrDefault(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		log.Printf("mcp-auth-proxy: ignoring invalid boolean %s=%q: %v", key, v, err)
		return fallback
	}
	return b
}
