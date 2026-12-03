package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestStartSpanWithoutTracerIsNoop(t *testing.T) {
	ctx := context.Background()
	spanCtx, span := StartSpan(ctx, SpanRequest)
	if spanCtx != ctx {
		t.Error("StartSpan without a tracer must return the context unchanged")
	}
	if span.IsRecording() {
		t.Error("StartSpan without a tracer must return a non-recording span")
	}
	span.SetAttributes(attribute.String(AttrProvider, "openai"))
	span.End()
}

func TestNilTracingIsNoopEverywhere(t *testing.T) {
	var tracing *Tracing
	ctx := context.Background()
	if got := tracing.Extract(ctx, http.Header{}); got != ctx {
		t.Error("nil Tracing Extract must return the context unchanged")
	}
	if got := ContextWithTracing(ctx, tracing); got != ctx {
		t.Error("ContextWithTracing with a nil tracer must return the context unchanged")
	}
	if err := tracing.Shutdown(ctx); err != nil {
		t.Errorf("nil Tracing Shutdown = %v, want nil", err)
	}
}

func TestStartSpanExportsThroughConfiguredTracer(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tracing := NewTracingWithExporter(exporter)
	ctx := ContextWithTracing(context.Background(), tracing)

	spanCtx, span := StartSpan(ctx, SpanRequest, attribute.String(AttrProvider, "openai"))
	if !span.IsRecording() {
		t.Fatal("span under a configured tracer must record")
	}
	AnnotateSpanTimings(spanCtx, 3, 250)
	span.End()

	spans := exporter.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("exported spans = %d, want 1", len(spans))
	}
	got := spans[0]
	if got.Name != SpanRequest {
		t.Errorf("span name = %q, want %q", got.Name, SpanRequest)
	}
	attrs := make(map[attribute.Key]attribute.Value, len(got.Attributes))
	for _, kv := range got.Attributes {
		attrs[kv.Key] = kv.Value
	}
	if v, ok := attrs[AttrProvider]; !ok || v.AsString() != "openai" {
		t.Errorf("attribute %s = %v, want openai", AttrProvider, v.String())
	}
	if v, ok := attrs[AttrOverheadMS]; !ok || v.AsInt64() != 3 {
		t.Errorf("attribute %s = %v, want 3", AttrOverheadMS, v.String())
	}
	if v, ok := attrs[AttrTTFTMS]; !ok || v.AsInt64() != 250 {
		t.Errorf("attribute %s = %v, want 250", AttrTTFTMS, v.String())
	}
}

func TestAnnotateSpanTimingsSkipsZeroValues(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tracing := NewTracingWithExporter(exporter)
	ctx := ContextWithTracing(context.Background(), tracing)

	spanCtx, span := StartSpan(ctx, SpanRequest)
	AnnotateSpanTimings(spanCtx, 5, 0)
	span.End()

	spans := exporter.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("exported spans = %d, want 1", len(spans))
	}
	for _, kv := range spans[0].Attributes {
		if kv.Key == AttrTTFTMS {
			t.Error("a zero TTFT must not land on the span")
		}
	}
}

func TestExtractContinuesInboundTrace(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tracing := NewTracingWithExporter(exporter)

	header := http.Header{}
	header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	ctx := tracing.Extract(context.Background(), header)

	spanContext := trace.SpanContextFromContext(ctx)
	if got := spanContext.TraceID().String(); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("extracted trace ID = %q, want the inbound one", got)
	}

	ctx = ContextWithTracing(ctx, tracing)
	_, span := StartSpan(ctx, SpanRequest)
	span.End()

	spans := exporter.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("exported spans = %d, want 1", len(spans))
	}
	if got := spans[0].SpanContext.TraceID().String(); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("span trace ID = %q, want the inbound one", got)
	}
	if got := spans[0].Parent.SpanID().String(); got != "00f067aa0ba902b7" {
		t.Errorf("span parent = %q, want the inbound span ID", got)
	}
}

func TestTracesConfiguredReadsStandardEnvironment(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	if TracesConfigured() {
		t.Error("TracesConfigured with no environment = true, want false")
	}
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "http://127.0.0.1:4318/v1/traces")
	if !TracesConfigured() {
		t.Error("TracesConfigured with the traces endpoint set = false, want true")
	}
}

// fakeCollector records the path of each OTLP export request it receives.
type fakeCollector struct {
	server *httptest.Server
	mu     sync.Mutex
	paths  []string
}

func newFakeCollector(t *testing.T) *fakeCollector {
	t.Helper()
	collector := &fakeCollector{}
	collector.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		collector.mu.Lock()
		collector.paths = append(collector.paths, r.URL.Path)
		collector.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(collector.server.Close)
	return collector
}

func (c *fakeCollector) received() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.paths)
}

// TestNewTracingExportsToTheConfiguredEndpoint proves that the exporter sends
// spans to the endpoint that the configuration selected, not to the one in the
// process environment, and that it keeps the OTLP path rules: a general
// endpoint gets /v1/traces, and a trace-specific URL is used as is.
func TestNewTracingExportsToTheConfiguredEndpoint(t *testing.T) {
	for _, test := range []struct {
		name     string
		path     string
		base     bool
		wantPath string
	}{
		{name: "general endpoint", path: "/otlp", base: true, wantPath: "/otlp/v1/traces"},
		{name: "general endpoint without a path", base: true, wantPath: "/v1/traces"},
		{name: "trace-specific URL", path: "/custom/spans", wantPath: "/custom/spans"},
	} {
		t.Run(test.name, func(t *testing.T) {
			configured, environment := newFakeCollector(t), newFakeCollector(t)
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", environment.server.URL)
			t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", environment.server.URL+"/v1/traces")

			tracing, err := NewTracing(t.Context(), TraceEndpoint{URL: configured.server.URL + test.path, Base: test.base})
			if err != nil {
				t.Fatalf("NewTracing: %v", err)
			}
			_, span := StartSpan(ContextWithTracing(t.Context(), tracing), SpanRequest)
			span.End()
			if err := tracing.Shutdown(t.Context()); err != nil {
				t.Fatalf("Shutdown: %v", err)
			}

			if got := configured.received(); !slices.Equal(got, []string{test.wantPath}) {
				t.Errorf("configured collector paths = %q, want [%q]", got, test.wantPath)
			}
			if got := environment.received(); len(got) != 0 {
				t.Errorf("process environment collector paths = %q, want none", got)
			}
		})
	}
}

func TestNewTracingRefusesAnEndpointWithoutAHost(t *testing.T) {
	secret := "collector:s3cret-token"
	_, err := NewTracing(t.Context(), TraceEndpoint{URL: secret, Base: true})
	if err == nil {
		t.Fatal("NewTracing accepted an endpoint without a host")
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("error %q repeats the configured value", err)
	}
}
