package executor

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v7/sdk/translator"
)

type stubEgressHeaderHost struct {
	calls        int
	receivedBody []byte
	setHeaders   http.Header
	clearHeaders []string
}

func (s *stubEgressHeaderHost) InterceptEgressHeaders(_ context.Context, req pluginapi.EgressHeaderInterceptRequest) pluginapi.EgressHeaderInterceptResponse {
	s.calls++
	_ = req
	return pluginapi.EgressHeaderInterceptResponse{
		Headers:      s.setHeaders,
		ClearHeaders: s.clearHeaders,
	}
}

func TestClaudeExecutor_EgressHeaderInterceptor_OverridesUserAgentAndPreservesBody(t *testing.T) {
	var seenBody []byte
	var seenUserAgent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seenBody = bytes.Clone(body)
		seenUserAgent = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","model":"claude-3-5-sonnet","role":"assistant","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer server.Close()

	executor := NewClaudeExecutor(&config.Config{})
	host := &stubEgressHeaderHost{
		setHeaders: http.Header{"User-Agent": []string{"test-plugin-override"}},
	}
	executor.SetPluginHost(host)

	auth := &cliproxyauth.Auth{Attributes: map[string]string{
		"api_key":  "key-123",
		"base_url": server.URL,
	}}
	payload := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`)

	_, err := executor.Execute(context.Background(), auth, cliproxyexecutor.Request{
		Model:   "claude-3-5-sonnet-20241022",
		Payload: payload,
	}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FromString("claude")})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	if host.calls != 1 {
		t.Fatalf("InterceptEgressHeaders calls = %d, want 1", host.calls)
	}
	if seenUserAgent != "test-plugin-override" {
		t.Fatalf("upstream User-Agent = %q, want %q", seenUserAgent, "test-plugin-override")
	}
	if len(seenBody) == 0 {
		t.Fatal("expected request body to be captured by upstream")
	}
	if !bytes.Contains(seenBody, []byte(`"hi"`)) {
		t.Fatalf("upstream body missing original user text; body=%s", string(seenBody))
	}
}

func TestClaudeExecutor_EgressHeaderInterceptor_ClearHeadersRemovesHeader(t *testing.T) {
	var seenAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("x-api-key")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","model":"claude-3-5-sonnet","role":"assistant","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer server.Close()

	executor := NewClaudeExecutor(&config.Config{})
	executor.SetPluginHost(&stubEgressHeaderHost{
		clearHeaders: []string{"x-api-key"},
	})

	auth := &cliproxyauth.Auth{Attributes: map[string]string{
		"api_key":  "key-should-be-cleared",
		"base_url": server.URL,
	}}
	payload := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`)

	_, err := executor.Execute(context.Background(), auth, cliproxyexecutor.Request{
		Model:   "claude-3-5-sonnet-20241022",
		Payload: payload,
	}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FromString("claude")})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if seenAuth != "" {
		t.Fatalf("x-api-key was not cleared; got %q", seenAuth)
	}
}

func TestClaudeExecutor_EgressHeaderInterceptor_NilHostIsNoop(t *testing.T) {
	var seenUserAgent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUserAgent = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","model":"claude-3-5-sonnet","role":"assistant","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
	defer server.Close()

	executor := NewClaudeExecutor(&config.Config{})
	auth := &cliproxyauth.Auth{Attributes: map[string]string{
		"api_key":  "key-123",
		"base_url": server.URL,
	}}
	payload := []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]}]}`)

	_, err := executor.Execute(context.Background(), auth, cliproxyexecutor.Request{
		Model:   "claude-3-5-sonnet-20241022",
		Payload: payload,
	}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FromString("claude")})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if seenUserAgent == "test-plugin-override" {
		t.Fatalf("expected nil-host to be a no-op, but User-Agent was overridden")
	}
}
