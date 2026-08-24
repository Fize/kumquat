package observability

import (
	"context"
	"fmt"

	promclient "github.com/prometheus/client_golang/prometheus"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
)

var meterProvider *sdkmetric.MeterProvider

// Meter returns the global Meter for this service.
func Meter(instrumentationName string, opts ...metric.MeterOption) metric.Meter {
	if meterProvider == nil {
		return noopMeterProvider.Meter(instrumentationName, opts...)
	}
	return meterProvider.Meter(instrumentationName, opts...)
}

var noopMeterProvider = sdkmetric.NewMeterProvider()

// InitMeterProvider initializes the global MeterProvider with a Prometheus exporter,
// sharing the controller-runtime prometheus.Registry on /metrics.
func InitMeterProvider(cfg Config, registry promclient.Registerer) error {
	exporter, err := otelprom.New(otelprom.WithRegisterer(registry))
	if err != nil {
		return fmt.Errorf("creating Prometheus metric exporter: %w", err)
	}

	meterProvider = sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(exporter),
		sdkmetric.WithResource(resourceFromConfig(cfg)),
	)

	return nil
}

func ShutdownMeterProvider(ctx context.Context) error {
	if meterProvider != nil {
		return meterProvider.Shutdown(ctx)
	}
	return nil
}

func resourceFromConfig(cfg Config) *resource.Resource {
	return resource.NewWithAttributes(
		semconv.SchemaURL,
		semconv.ServiceName(cfg.ServiceName),
	)
}
