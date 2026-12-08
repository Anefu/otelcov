module github.com/Anefu/otelcov/cmd/otelcov-plugin-otelcol-contrib-0.131

go 1.24.0

// collector-contrib 0.131, and the collector core, Prometheus and
// Kubernetes versions it uses. Reviewed for deployed collectors 0.130 to
// 0.133 (decision 80; docs/collector-versions.md). This module is built on
// its own, outside go.work, so nothing raises these versions.
require (
	github.com/open-telemetry/opentelemetry-collector-contrib/exporter/prometheusremotewriteexporter v0.131.0 // indirect
	github.com/open-telemetry/opentelemetry-collector-contrib/pkg/ottl v0.131.0 // indirect
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/attributesprocessor v0.131.0 // indirect
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/deltatocumulativeprocessor v0.131.0 // indirect
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/filterprocessor v0.131.0 // indirect
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/metricstransformprocessor v0.131.0 // indirect
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/resourceprocessor v0.131.0 // indirect
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/transformprocessor v0.131.0 // indirect
	github.com/prometheus/prometheus v0.304.3-0.20250703114031-419d436a447a // indirect
	go.opentelemetry.io/collector/component v1.37.0 // indirect
	go.opentelemetry.io/collector/component/componenttest v0.131.0 // indirect
	go.opentelemetry.io/collector/confmap v1.37.0 // indirect
	go.opentelemetry.io/collector/confmap/xconfmap v0.131.0 // indirect
	go.opentelemetry.io/collector/consumer/consumertest v0.131.0 // indirect
	go.opentelemetry.io/collector/exporter v0.131.0 // indirect
	go.opentelemetry.io/collector/exporter/exportertest v0.131.0 // indirect
	go.opentelemetry.io/collector/featuregate v1.37.0 // indirect
	go.opentelemetry.io/collector/pdata v1.37.0 // indirect
	go.opentelemetry.io/collector/processor v1.37.0 // indirect
	go.opentelemetry.io/collector/processor/processortest v0.131.0 // indirect
	k8s.io/api v0.32.3 // indirect
	k8s.io/apimachinery v0.32.3 // indirect
)

require (
	github.com/Anefu/otelcov/internal/plugins/otelcolcontrib v0.0.0
	github.com/Anefu/otelcov/pkg/plugin v0.0.0
)

replace (
	github.com/Anefu/otelcov/internal/kit => ../../internal/kit
	github.com/Anefu/otelcov/internal/plugins/otelcolcontrib => ../../internal/plugins/otelcolcontrib
	github.com/Anefu/otelcov/pkg/plugin => ../../pkg/plugin
)
