module github.com/Anefu/otelcov/internal/plugins/otelcolcontrib

// The otelcol-contrib stage plugin's code (decisions 67, 75, 76, 80). This
// go.mod states the lowest collector-contrib it builds with, 0.131; each build
// module (cmd/otelcov-plugin-otelcol-contrib-<version>) pins the version it
// models, and only raises these.
go 1.24.0

require (
	github.com/Anefu/otelcov/internal/kit v0.0.0
	github.com/Anefu/otelcov/pkg/plugin v0.0.0
	// k8sattributes parses container images with it, as upstream does.
	github.com/distribution/reference v0.6.0
	github.com/golang/snappy v1.0.0
	github.com/open-telemetry/opentelemetry-collector-contrib/exporter/prometheusremotewriteexporter v0.131.0
	github.com/open-telemetry/opentelemetry-collector-contrib/pkg/ottl v0.131.0
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/attributesprocessor v0.131.0
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/deltatocumulativeprocessor v0.131.0
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/filterprocessor v0.131.0
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/metricstransformprocessor v0.131.0
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/resourceprocessor v0.131.0
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/transformprocessor v0.131.0
	github.com/prometheus/prometheus v0.304.3-0.20250703114031-419d436a447a
	go.opentelemetry.io/collector/component v1.37.0
	go.opentelemetry.io/collector/component/componenttest v0.131.0
	go.opentelemetry.io/collector/confmap v1.37.0
	go.opentelemetry.io/collector/confmap/xconfmap v0.131.0
	go.opentelemetry.io/collector/consumer v1.37.0
	go.opentelemetry.io/collector/consumer/consumertest v0.131.0
	go.opentelemetry.io/collector/exporter v0.131.0
	go.opentelemetry.io/collector/exporter/exportertest v0.131.0
	go.opentelemetry.io/collector/featuregate v1.37.0
	go.opentelemetry.io/collector/pdata v1.37.0
	go.opentelemetry.io/collector/pipeline v0.131.0
	go.opentelemetry.io/collector/processor v1.37.0
	go.opentelemetry.io/collector/processor/processortest v0.131.0
	go.uber.org/zap v1.27.0
	k8s.io/api v0.32.3
	k8s.io/apimachinery v0.32.3
)


replace (
	github.com/Anefu/otelcov/internal/kit => ../../kit
	github.com/Anefu/otelcov/pkg/plugin => ../../../pkg/plugin
)
