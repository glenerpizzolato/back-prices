// Package telemetry sends the service's traces, metrics and logs to an OTLP
// backend, which in this project is Grafana Cloud (free tier) through its
// OpenTelemetry gateway.
//
// It is opt-in: when OTEL_EXPORTER_OTLP_ENDPOINT is empty, Setup returns a
// no-op shutdown and the service keeps logging to stdout only. Endpoint and
// credentials come from the standard OpenTelemetry environment variables, so
// the same code also works against a self-hosted collector or Grafana Alloy:
//
//	OTEL_EXPORTER_OTLP_ENDPOINT=https://otlp-gateway-<region>.grafana.net/otlp
//	OTEL_EXPORTER_OTLP_HEADERS=Authorization=Basic <base64(instanceID:token)>
package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// Options identifies the service in the backend.
type Options struct {
	Service string
	Env     string
	Version string
}

// Setup builds the tracer, meter and logger providers and returns the
// function that flushes and closes them. base is the handler the service
// already writes its logs to (stdout): it is kept in the fan-out so Cloud
// Logging continues to receive every line.
//
// Setup must run before the HTTP handler is created, so the handler picks up
// the global providers.
//
// The base handler is passed in on purpose instead of reusing
// slog.Default().Handler(): the default handler writes through the standard
// log package, which forwards back to the slog default logger, so wrapping it
// makes the two call each other forever.
func Setup(ctx context.Context, opts Options, base slog.Handler) (func(context.Context) error, error) {
	noop := func(context.Context) error { return nil }

	if strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")) == "" {
		return noop, nil
	}

	res, err := buildResource(ctx, opts)
	if err != nil {
		return noop, err
	}

	traceExporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return noop, err
	}
	metricExporter, err := otlpmetrichttp.New(ctx)
	if err != nil {
		return noop, err
	}
	logExporter, err := otlploghttp.New(ctx)
	if err != nil {
		return noop, err
	}

	tracerProvider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(traceExporter),
		sdktrace.WithResource(res),
	)
	meterProvider := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExporter,
			sdkmetric.WithInterval(30*time.Second))),
		sdkmetric.WithResource(res),
	)
	loggerProvider := sdklog.NewLoggerProvider(
		sdklog.WithProcessor(sdklog.NewBatchProcessor(logExporter)),
		sdklog.WithResource(res),
	)

	otel.SetTracerProvider(tracerProvider)
	otel.SetMeterProvider(meterProvider)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	// Export failures are reported through the OTel error handler. Write them
	// straight to the stdout handler: the default handler goes through the
	// standard log package, which forwards to the slog default logger and
	// would feed a failed log export back into the OTLP pipeline forever.
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		record := slog.NewRecord(time.Now(), slog.LevelWarn, "opentelemetry export", 0)
		record.AddAttrs(slog.String("error", err.Error()))
		_ = base.Handle(context.Background(), record)
	}))

	// Runtime metrics (heap, GC, goroutines) are what makes the free metrics
	// quota useful without writing a single counter.
	if err := runtime.Start(runtime.WithMeterProvider(meterProvider)); err != nil {
		slog.Warn("runtime metrics unavailable", "error", err)
	}

	// Keep the usual stdout log (Cloud Logging) and mirror it to the
	// backend through the OTel log bridge.
	slog.SetDefault(slog.New(slog.NewMultiHandler(
		base,
		otelslog.NewHandler(opts.Service, otelslog.WithLoggerProvider(loggerProvider)),
	)))

	return func(ctx context.Context) error {
		return errors.Join(
			loggerProvider.Shutdown(ctx),
			tracerProvider.Shutdown(ctx),
			meterProvider.Shutdown(ctx),
		)
	}, nil
}

func buildResource(ctx context.Context, opts Options) (*resource.Resource, error) {
	res, err := resource.New(ctx,
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
		resource.WithAttributes(
			attribute.String("service.name", opts.Service),
			attribute.String("service.version", opts.Version),
			attribute.String("deployment.environment.name", opts.Env),
		),
	)
	if err != nil {
		// A partial resource is still usable; only schema conflicts get here.
		if res != nil {
			return res, nil
		}
		return nil, err
	}
	return res, nil
}
