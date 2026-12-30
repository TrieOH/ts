package telemetry

import (
	"testing"

	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.21.0"
)

func instanceID(t *testing.T, res *resource.Resource) string {
	t.Helper()
	got, err := metricsResource(res)
	if err != nil {
		t.Fatal(err)
	}
	name, _ := got.Set().Value(semconv.ServiceNameKey)
	if name.AsString() != "app" {
		t.Errorf("service.name = %q, want app", name.AsString())
	}
	id, _ := got.Set().Value(semconv.ServiceInstanceIDKey)
	return id.AsString()
}

// TestMetricsResourceTellsRunsApart — each run is its own counter in Grafana,
// under the same service.
func TestMetricsResourceTellsRunsApart(t *testing.T) {
	res := resource.NewWithAttributes(semconv.SchemaURL, semconv.ServiceName("app"))
	a, b := instanceID(t, res), instanceID(t, res)
	if a == "" || a == b {
		t.Errorf("two runs got the IDs %q and %q, want two different ones", a, b)
	}
}

func TestMetricsResourceKeepsAGivenID(t *testing.T) {
	res := resource.NewWithAttributes(semconv.SchemaURL, semconv.ServiceName("app"), semconv.ServiceInstanceID("given"))
	if id := instanceID(t, res); id != "given" {
		t.Errorf("service.instance.id = %q, want given", id)
	}
}
