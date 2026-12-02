module github.com/Anefu/otelcov/cmd/otelcov-plugin-otelcol-contrib-0.139

go 1.24.0

// collector-contrib 0.139 (decision 66), and the collector core, Prometheus
// and Kubernetes versions it uses. Reviewed for deployed collectors
// 0.137 to 0.139 (decision 76).
require (
	github.com/open-telemetry/opentelemetry-collector-contrib/exporter/prometheusremotewriteexporter v0.139.0
	github.com/open-telemetry/opentelemetry-collector-contrib/pkg/ottl v0.139.0
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/attributesprocessor v0.139.0
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/deltatocumulativeprocessor v0.139.0
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/filterprocessor v0.139.0
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/metricstransformprocessor v0.139.0
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/resourceprocessor v0.139.0
	github.com/open-telemetry/opentelemetry-collector-contrib/processor/transformprocessor v0.139.0
	github.com/prometheus/prometheus v0.307.1
	go.opentelemetry.io/collector/component v1.45.0
	go.opentelemetry.io/collector/component/componenttest v0.139.0
	go.opentelemetry.io/collector/confmap v1.45.0
	go.opentelemetry.io/collector/confmap/xconfmap v0.139.0
	go.opentelemetry.io/collector/consumer/consumertest v0.139.0
	go.opentelemetry.io/collector/exporter v1.45.0
	go.opentelemetry.io/collector/exporter/exportertest v0.139.0
	go.opentelemetry.io/collector/featuregate v1.45.0
	go.opentelemetry.io/collector/pdata v1.45.0
	go.opentelemetry.io/collector/processor v1.45.0
	go.opentelemetry.io/collector/processor/processortest v0.139.0
	k8s.io/api v0.34.1
	k8s.io/apimachinery v0.34.1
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
