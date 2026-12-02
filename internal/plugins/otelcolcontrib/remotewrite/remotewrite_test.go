package remotewrite

import (
	"context"
	"sort"
	"strings"
	"testing"

	"go.opentelemetry.io/collector/featuregate"
	"go.opentelemetry.io/collector/pdata/pmetric"

	"github.com/Anefu/otelcov/internal/kit/graph"
	"github.com/Anefu/otelcov/internal/kit/lineage"
	"github.com/Anefu/otelcov/internal/kit/unit"
)

const ts = 1_700_000_000_000_000_000

// item is one data point of a pod's metric.
func item(id, name string, kind pmetric.MetricType, temporality pmetric.AggregationTemporality) unit.Metric {
	md := pmetric.NewMetrics()
	rm := md.ResourceMetrics().AppendEmpty()
	a := rm.Resource().Attributes()
	a.PutStr("service.name", "api")
	a.PutStr("service.instance.id", "api-1")
	a.PutStr("k8s.pod.name", "api-1")
	a.PutStr("k8s.container.name", "api")
	m := rm.ScopeMetrics().AppendEmpty().Metrics().AppendEmpty()
	m.SetName(name)
	m.SetUnit("By")
	switch kind {
	case pmetric.MetricTypeSum:
		s := m.SetEmptySum()
		s.SetAggregationTemporality(temporality)
		s.SetIsMonotonic(true)
		dp := s.DataPoints().AppendEmpty()
		dp.SetTimestamp(ts)
		dp.SetDoubleValue(5)
	case pmetric.MetricTypeExponentialHistogram:
		h := m.SetEmptyExponentialHistogram()
		h.SetAggregationTemporality(temporality)
		dp := h.DataPoints().AppendEmpty()
		dp.SetTimestamp(ts)
		dp.SetScale(1)
		dp.Positive().SetOffset(1)
		dp.Positive().BucketCounts().FromRaw([]uint64{2, 3})
		dp.SetCount(5)
		dp.SetSum(9)
	default:
		dp := m.SetEmptyGauge().DataPoints().AppendEmpty()
		dp.SetTimestamp(ts)
		dp.SetDoubleValue(1.5e9)
	}
	return unit.Metric{ID: lineage.SignalID(id), Data: md}
}

// collapses reports whether the linked exporter collapses repeated
// underscores in label names, as it does from collector-contrib 0.137. The
// plugin code is tested at every version a build pins (decision 76): 0.139,
// and 0.134, where it doesn't. Test binaries carry no module versions, so
// the exporter's own answer says which one this is.
func collapses(t *testing.T) bool {
	t.Helper()
	n, err := New(context.Background(), "probe", "prometheusremotewrite", nil, lineage.NewIDs("c"))
	if err != nil {
		t.Fatal(err)
	}
	defer n.Shutdown(context.Background())
	l, err := n.label(context.Background(), "a..b")
	if err != nil {
		t.Fatal(err)
	}
	return l == "a_b"
}

func run(t *testing.T, raw map[string]any, in ...unit.Metric) graph.Output {
	t.Helper()
	ctx := context.Background()
	n, err := New(ctx, "gateway/prometheusremotewrite", "prometheusremotewrite", raw, lineage.NewIDs("c"))
	if err != nil {
		t.Fatal(err)
	}
	defer n.Shutdown(ctx)
	out, err := n.ProcessMetrics(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func names(out graph.Output) []string {
	var s []string
	for _, it := range out.Items {
		s = append(s, unit.SeriesLabels(it.Data).String())
	}
	sort.Strings(s)
	return s
}

func TestSeries(t *testing.T) {
	out := run(t, map[string]any{"endpoint": "https://mimir.example/api/v1/push", "tls": map[string]any{"ca_file": "/nope"}},
		item("s1", "process.memory.usage", pmetric.MetricTypeGauge, 0),
		item("s2", "process.memory.usage", pmetric.MetricTypeGauge, 0))
	got := names(out)
	want := []string{
		`{__name__="process_memory_usage_bytes", instance="api-1", job="api"}`,
		`{__name__="target_info", instance="api-1", job="api", k8s_container_name="api", k8s_pod_name="api-1"}`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("series:\n%s", strings.Join(got, "\n"))
	}
	// Both items sent the same series, so each has two parents.
	for _, it := range out.Items {
		if len(it.From) != 2 {
			t.Errorf("%s from %v", it.ID, it.From)
		}
	}
	var skipped, derived int
	for _, e := range out.Events {
		switch e.Action {
		case lineage.Skipped:
			skipped++
			// Each attribute with the label the exporter would make of it.
			attrs, _ := e.Detail["resource_attributes"].(map[string]any)
			if len(attrs) != 2 || attrs["k8s.pod.name"] != "k8s_pod_name" || attrs["k8s.container.name"] != "k8s_container_name" {
				t.Errorf("skipped: %+v", e)
			}
		case lineage.Derived:
			derived++
		}
	}
	if skipped != 2 || derived != 2 {
		t.Errorf("events: %+v", out.Events)
	}
}

func TestResourceToTelemetry(t *testing.T) {
	out := run(t, map[string]any{
		"resource_to_telemetry_conversion": map[string]any{"enabled": true},
		"external_labels":                  map[string]any{"cluster": "staging"},
		"add_metric_suffixes":              false,
		"target_info":                      map[string]any{"enabled": false},
	}, item("s1", "process.memory.usage", pmetric.MetricTypeGauge, 0))
	want := `{__name__="process_memory_usage", cluster="staging", instance="api-1", job="api", k8s_container_name="api", k8s_pod_name="api-1", service_instance_id="api-1", service_name="api"}`
	if got := names(out); len(got) != 1 || got[0] != want {
		t.Fatalf("series: %v", got)
	}
	for _, e := range out.Events {
		if e.Action == lineage.Skipped {
			t.Errorf("nothing is left to target_info: %+v", e)
		}
		if e.Action == lineage.Derived {
			promoted, _ := e.Detail["promoted"].(map[string]any)
			if promoted["k8s.pod.name"] != "k8s_pod_name" || len(promoted) != 2 {
				t.Errorf("promoted: %+v", e.Detail)
			}
		}
	}
}

// The labels resource attributes would become are the exporter's own
// answer, odd names included.
func TestResourceLabels(t *testing.T) {
	it := item("s1", "up", pmetric.MetricTypeGauge, 0)
	a := unit.Resource(it.Data).Attributes()
	a.PutStr("_private", "p")
	a.PutStr("a..b", "ab")
	a.PutStr("ünï", "u")
	out := run(t, nil, it)
	for _, e := range out.Events {
		if e.Action != lineage.Skipped {
			continue
		}
		attrs := e.Detail["resource_attributes"].(map[string]any)
		// From 0.137 the exporter collapses repeated underscores.
		ab := "a_b"
		if !collapses(t) {
			ab = "a__b"
		}
		for attr, want := range map[string]string{"_private": "key_private", "a..b": ab, "ünï": "key_n_"} {
			if attrs[attr] != want {
				t.Errorf("%s becomes %q, want %q", attr, attrs[attr], want)
			}
		}
		// And they are the labels the same exporter sends when it converts
		// resource attributes.
		conv := run(t, map[string]any{"resource_to_telemetry_conversion": map[string]any{"enabled": true}, "target_info": map[string]any{"enabled": false}}, it)
		if len(conv.Items) != 1 {
			t.Fatalf("converted: %v", names(conv))
		}
		sent := unit.SeriesLabels(conv.Items[0].Data)
		for attr, l := range attrs {
			if !sent.Has(l.(string)) {
				t.Errorf("%s: label %q isn't among those sent with the conversion on: %s", attr, l, sent)
			}
		}
		return
	}
	t.Fatalf("no skipped event: %+v", out.Events)
}

func TestDropsWhatItCantTranslate(t *testing.T) {
	out := run(t, nil, item("s1", "requests", pmetric.MetricTypeSum, pmetric.AggregationTemporalityDelta))
	var reason string
	for _, e := range out.Events {
		if e.Action == lineage.Dropped && e.Signal == "s1" {
			reason = e.Reason
		}
	}
	if !strings.Contains(reason, "can't translate it") || !strings.Contains(reason, "requests") {
		t.Errorf("drop reason: %q; events %+v", reason, out.Events)
	}
}

func TestNativeHistograms(t *testing.T) {
	for _, rw2 := range []bool{false, true} {
		if rw2 {
			if err := featuregate.GlobalRegistry().Set("exporter.prometheusremotewritexporter.enableSendingRW2", true); err != nil {
				t.Fatal(err)
			}
			defer featuregate.GlobalRegistry().Set("exporter.prometheusremotewritexporter.enableSendingRW2", false)
		}
		raw := map[string]any{}
		if rw2 {
			raw["protobuf_message"] = "io.prometheus.write.v2.Request"
		}
		out := run(t, raw, item("s1", "rpc.duration", pmetric.MetricTypeExponentialHistogram, pmetric.AggregationTemporalityCumulative))
		if rw2 && !collapses(t) {
			// The 0.134 build: remote write 2 sends exponential histograms
			// from 0.135; before, the exporter sends none, so the item is
			// dropped.
			dropped := false
			for _, e := range out.Events {
				dropped = dropped || e.Action == lineage.Dropped && e.Signal == "s1"
			}
			if !dropped {
				t.Errorf("rw2 at 0.134: want s1 dropped, got %v %+v", names(out), out.Events)
			}
			continue
		}
		found := false
		for _, it := range out.Items {
			if unit.SeriesLabels(it.Data).Get("__name__") != "rpc_duration_bytes" {
				continue
			}
			s := unit.SeriesSamples(it.Data)
			if len(s) != 1 || s[0].H == nil || s[0].H.Count != 5 || s[0].H.Sum != 9 {
				t.Errorf("rw2=%v: samples %+v", rw2, s)
			}
			found = true
		}
		if !found {
			t.Errorf("rw2=%v: no histogram series in %v", rw2, names(out))
		}
	}
}
