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

package main

import (
	"flag"
	"io"
	"testing"
	"time"
)

func TestParseFlagsDefaultsAndEnv(t *testing.T) {
	t.Setenv("MCP_PROXY_UPSTREAM", "http://svc:8080/openstack/")
	t.Setenv("MCP_PROXY_ALLOW_INSECURE_UPSTREAM", "true")
	t.Setenv("MCP_PROXY_TOKEN_CACHE_TTL", "2s")

	cfg, err := parseFlags(flag.NewFlagSet("t", flag.ContinueOnError), []string{"--token-file=/var/run/secrets/mcp/x/token"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddr != "127.0.0.1:9100" || cfg.UpstreamURL != "http://svc:8080/openstack/" ||
		!cfg.AllowInsecureUpstream || cfg.TokenCacheTTL != 2*time.Second ||
		cfg.TokenFile != "/var/run/secrets/mcp/x/token" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestParseFlagsFlagOverridesEnvAndRejectsExtraArgs(t *testing.T) {
	t.Setenv("MCP_PROXY_LISTEN", "127.0.0.1:9200")
	cfg, err := parseFlags(flag.NewFlagSet("t", flag.ContinueOnError), []string{"--listen=127.0.0.1:9300"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddr != "127.0.0.1:9300" {
		t.Fatalf("expected flag to override env, got %q", cfg.ListenAddr)
	}
	if _, err := parseFlags(flag.NewFlagSet("t", flag.ContinueOnError), []string{"stray"}, io.Discard); err == nil {
		t.Fatal("expected stray positional argument to be rejected")
	}
}

func TestHealthcheckCmdRejectsUnexpectedArgsAndInvalidTimeout(t *testing.T) {
	if err := runHealthcheckCmd([]string{"--addr=127.0.0.1:9100", "extra"}); err == nil {
		t.Fatal("expected healthcheck to reject unexpected positional arguments")
	}
	if err := runHealthcheckCmd([]string{"--addr=127.0.0.1:9100", "--timeout=0s"}); err == nil {
		t.Fatal("expected healthcheck to reject non-positive timeout")
	}
	if err := runHealthcheckCmd([]string{"--addr=0.0.0.0:9100"}); err == nil {
		t.Fatal("expected healthcheck to reject non-loopback addr")
	}
}
