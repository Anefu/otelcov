//go:build tools

// Packages the otelcol-contrib plugin module pins so the vendor workflow
// vendors them before any code imports them (see internal/deps in the core
// module).
package otelcolcontrib

import (
	_ "github.com/distribution/reference"
	_ "github.com/golang/snappy"
	_ "github.com/open-telemetry/opentelemetry-collector-contrib/exporter/prometheusremotewriteexporter"
	_ "github.com/open-telemetry/opentelemetry-collector-contrib/pkg/ottl"
	_ "github.com/open-telemetry/opentelemetry-collector-contrib/pkg/ottl/contexts/ottldatapoint"
	_ "github.com/open-telemetry/opentelemetry-collector-contrib/pkg/ottl/contexts/ottlmetric"
	_ "github.com/open-telemetry/opentelemetry-collector-contrib/pkg/ottl/contexts/ottlresource"
	_ "github.com/open-telemetry/opentelemetry-collector-contrib/pkg/ottl/contexts/ottlscope"
	_ "github.com/open-telemetry/opentelemetry-collector-contrib/pkg/ottl/ottlfuncs"
	_ "github.com/open-telemetry/opentelemetry-collector-contrib/processor/attributesprocessor"
	_ "github.com/open-telemetry/opentelemetry-collector-contrib/processor/deltatocumulativeprocessor"
	_ "github.com/open-telemetry/opentelemetry-collector-contrib/processor/filterprocessor"
	_ "github.com/open-telemetry/opentelemetry-collector-contrib/processor/metricstransformprocessor"
	_ "github.com/open-telemetry/opentelemetry-collector-contrib/processor/resourceprocessor"
	_ "github.com/open-telemetry/opentelemetry-collector-contrib/processor/transformprocessor"
	_ "github.com/prometheus/prometheus/prompb/io/prometheus/write/v2"
	_ "go.opentelemetry.io/collector/component"
	_ "go.opentelemetry.io/collector/component/componenttest"
	_ "go.opentelemetry.io/collector/confmap"
	_ "go.opentelemetry.io/collector/confmap/xconfmap"
	_ "go.opentelemetry.io/collector/consumer"
	_ "go.opentelemetry.io/collector/consumer/consumertest"
	_ "go.opentelemetry.io/collector/exporter"
	_ "go.opentelemetry.io/collector/exporter/exportertest"
	_ "go.opentelemetry.io/collector/featuregate"
	_ "go.opentelemetry.io/collector/pipeline"
	_ "go.opentelemetry.io/collector/processor"
	_ "go.opentelemetry.io/collector/processor/processortest"
	_ "go.uber.org/zap/zaptest/observer"
)
