package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"os"

	"github.com/rp/dlp-content-extraction-service/internal/config"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
)

type Shutdown func(context.Context) error

func Init(ctx context.Context, cfg config.Config, logger *slog.Logger) (Shutdown, error) {
	if os.Getenv("OTEL_TRACES_EXPORTER") == "none" {
		otel.SetTracerProvider(sdktrace.NewTracerProvider())
		return func(context.Context) error { return nil }, nil
	}

	res, err := resource.Merge(
		resource.Default(),
		resource.NewSchemaless(semconv.ServiceName(cfg.ServiceName)),
	)
	if err != nil {
		return nil, err
	}

	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, err
	}

	provider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(res),
	)
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))

	logger.Info("telemetry initialized", "service", cfg.ServiceName)
	return provider.Shutdown, nil
}

func JoinShutdown(shutdowns ...Shutdown) Shutdown {
	return func(ctx context.Context) error {
		var joined error
		for _, shutdown := range shutdowns {
			if shutdown == nil {
				continue
			}
			joined = errors.Join(joined, shutdown(ctx))
		}
		return joined
	}
}
