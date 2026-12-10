package pluginhost

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type egressHeaderInterceptorFunc func(context.Context, pluginapi.EgressHeaderInterceptRequest) (pluginapi.EgressHeaderInterceptResponse, error)

func (f egressHeaderInterceptorFunc) InterceptEgressHeaders(ctx context.Context, req pluginapi.EgressHeaderInterceptRequest) (pluginapi.EgressHeaderInterceptResponse, error) {
	return f(ctx, req)
}

func TestEgressHeaderInterceptorChainClearsHeadersAndIsolatesFailures(t *testing.T) {
	for _, failure := range []string{"error", "panic"} {
		t.Run(failure, func(t *testing.T) {
			failedCalls := 0
			host := newHostWithRecords(
				capabilityRecord{id: "failed", priority: 30, plugin: pluginapi.Plugin{Capabilities: pluginapi.Capabilities{
					EgressHeaderInterceptor: egressHeaderInterceptorFunc(func(_ context.Context, req pluginapi.EgressHeaderInterceptRequest) (pluginapi.EgressHeaderInterceptResponse, error) {
						failedCalls++
						req.Headers.Set("X-Leaked", "must-not-leak")
						if failure == "panic" {
							panic("egress failure")
						}
						return pluginapi.EgressHeaderInterceptResponse{}, errors.New("egress failure")
					}),
				}}},
				capabilityRecord{id: "clear", priority: 20, plugin: pluginapi.Plugin{Capabilities: pluginapi.Capabilities{
					EgressHeaderInterceptor: egressHeaderInterceptorFunc(func(_ context.Context, req pluginapi.EgressHeaderInterceptRequest) (pluginapi.EgressHeaderInterceptResponse, error) {
						if req.Headers.Get("X-Leaked") != "" {
							t.Fatal("failed interceptor mutated the next request")
						}
						return pluginapi.EgressHeaderInterceptResponse{ClearHeaders: []string{"X-Remove"}, Headers: http.Header{"User-Agent": {"plugin-agent"}}}, nil
					}),
				}}},
				capabilityRecord{id: "observe", priority: 10, plugin: pluginapi.Plugin{Capabilities: pluginapi.Capabilities{
					EgressHeaderInterceptor: egressHeaderInterceptorFunc(func(_ context.Context, req pluginapi.EgressHeaderInterceptRequest) (pluginapi.EgressHeaderInterceptResponse, error) {
						if req.Headers.Get("X-Remove") != "" || req.Headers.Get("User-Agent") != "plugin-agent" {
							t.Fatalf("chain headers = %#v", req.Headers)
						}
						return pluginapi.EgressHeaderInterceptResponse{}, nil
					}),
				}}},
			)
			original := http.Header{"X-Remove": {"secret"}, "User-Agent": {"original"}, "X-Keep": {"kept"}}
			for range 2 {
				resp := host.InterceptEgressHeaders(context.Background(), pluginapi.EgressHeaderInterceptRequest{Headers: original})
				if resp.Headers.Get("X-Remove") != "" || resp.Headers.Get("User-Agent") != "plugin-agent" || resp.Headers.Get("X-Keep") != "kept" {
					t.Fatalf("final headers = %#v", resp.Headers)
				}
			}
			if original.Get("X-Remove") != "secret" || original.Get("User-Agent") != "original" || original.Get("X-Leaked") != "" {
				t.Fatalf("original headers mutated: %#v", original)
			}
			if failure == "panic" && (failedCalls != 1 || !host.isPluginFused("failed")) {
				t.Fatalf("panicking plugin not fused: calls=%d", failedCalls)
			}
		})
	}
}

func TestEgressHeaderInterceptorRPCCompatibility(t *testing.T) {
	for _, schema := range []uint32{6, pluginabi.SchemaVersion} {
		plugin := pluginapi.Plugin{Capabilities: pluginapi.Capabilities{
			EgressHeaderInterceptor: egressHeaderInterceptorFunc(func(context.Context, pluginapi.EgressHeaderInterceptRequest) (pluginapi.EgressHeaderInterceptResponse, error) {
				return pluginapi.EgressHeaderInterceptResponse{}, nil
			}),
			CompactionProvider: &testCompactionProvider{},
		}}
		lookup := newTestSymbolLookup(&testPlugin{registerResult: plugin})
		lookup.schemaVersion = schema
		registered, errRegister := registerRPCPlugin(context.Background(), nil, "egress-wire", lookup, pluginabi.MethodPluginRegister, nil)
		if errRegister != nil {
			t.Fatalf("schema %d registration: %v", schema, errRegister)
		}
		if registered.Capabilities.EgressHeaderInterceptor == nil || registered.Capabilities.CompactionProvider == nil {
			t.Fatalf("schema %d lost egress or compaction capability", schema)
		}
	}
	client := &rpcObserverRecordingClient{}
	adapter := &rpcPluginAdapter{id: "egress-wire", client: client}
	_, errIntercept := adapter.InterceptEgressHeaders(context.Background(), pluginapi.EgressHeaderInterceptRequest{
		Headers: http.Header{"User-Agent": {"test-agent"}}, Model: "test-model", Stream: true,
		Metadata: map[string]any{"safe": "value", "unsafe": func() {}},
	})
	if errIntercept != nil {
		t.Fatal(errIntercept)
	}
	if client.lastMethod != "egress.header_intercept" {
		t.Fatalf("RPC method = %q", client.lastMethod)
	}
	var req rpcEgressHeaderInterceptRequest
	if errUnmarshal := json.Unmarshal(client.lastRequest, &req); errUnmarshal != nil {
		t.Fatal(errUnmarshal)
	}
	if req.Headers.Get("User-Agent") != "test-agent" || req.Model != "test-model" || !req.Stream || req.Metadata["safe"] != "value" {
		t.Fatalf("RPC payload = %#v", req)
	}
	if _, ok := req.Metadata["unsafe"]; ok {
		t.Fatal("unsafe metadata was not sanitized")
	}
}
