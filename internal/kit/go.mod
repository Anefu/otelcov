module github.com/Anefu/otelcov/internal/kit

// The code otelcov's core and its stage plugins share (decision 76). Its
// requirements are the lowest versions any plugin build links, collector-
// contrib 0.131's, so requiring the kit never raises a build's versions; the
// core and newer plugin builds raise them with their own requirements.
go 1.24.0

require (
	github.com/Anefu/otelcov/pkg/plugin v0.0.0
	// collector-contrib 0.131's Prometheus and pdata (0.134 has the same
	// Prometheus).
	github.com/prometheus/prometheus v0.304.3-0.20250703114031-419d436a447a
	go.opentelemetry.io/collector/pdata v1.37.0
	// collector-contrib 0.131's Kubernetes.
	k8s.io/api v0.32.3
	k8s.io/apimachinery v0.32.3
	sigs.k8s.io/json v0.0.0-20241010143419-9aa6b5e7a4b3
	sigs.k8s.io/yaml v1.4.0
)


replace github.com/Anefu/otelcov/pkg/plugin => ../../pkg/plugin
