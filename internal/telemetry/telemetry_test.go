package telemetry

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"go.opentelemetry.io/otel"
)

func TestSetupWithoutEndpointIsNoop(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")

	before := slog.Default()
	shutdown, err := Setup(context.Background(), Options{Service: "test", Env: "LOCAL"}, slog.NewJSONHandler(io.Discard, nil))
	if err != nil {
		t.Fatalf("Setup without endpoint: %v", err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Errorf("noop shutdown: %v", err)
	}
	if slog.Default() != before {
		t.Error("Setup without endpoint replaced the default logger")
	}
}

func TestSetupExportsTracesMetricsAndLogs(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL)
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "")

	prevLogger := slog.Default()
	prevTracerProvider := otel.GetTracerProvider()
	prevMeterProvider := otel.GetMeterProvider()
	prevErrorHandler := otel.GetErrorHandler()
	defer slog.SetDefault(prevLogger)
	defer otel.SetTracerProvider(prevTracerProvider)
	defer otel.SetMeterProvider(prevMeterProvider)
	defer otel.SetErrorHandler(prevErrorHandler)

	shutdown, err := Setup(context.Background(), Options{Service: "test", Env: "LOCAL"}, slog.NewJSONHandler(io.Discard, nil))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if slog.Default() == prevLogger {
		t.Error("Setup with endpoint did not add the OTLP log handler")
	}

	ctx, span := otel.Tracer("test").Start(context.Background(), "operation")
	span.End()
	counter, err := otel.Meter("test").Int64Counter("test.counter")
	if err != nil {
		t.Fatalf("counter: %v", err)
	}
	counter.Add(ctx, 1)
	slog.InfoContext(ctx, "hello telemetry")

	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	for _, path := range []string{"/v1/traces", "/v1/metrics", "/v1/logs"} {
		if hits[path] == 0 {
			t.Errorf("no export to %s (hits: %v)", path, hits)
		}
	}
}
