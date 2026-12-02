package mimir

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"go.opentelemetry.io/collector/pdata/pmetric"

	"github.com/Anefu/otelcov/internal/kit/lineage"
	"github.com/Anefu/otelcov/internal/kit/unit"
)

func item(id string, temporality pmetric.AggregationTemporality, name string) unit.Metric {
	md := pmetric.NewMetrics()
	rm := md.ResourceMetrics().AppendEmpty()
	rm.Resource().Attributes().PutStr("service.name", "api")
	rm.Resource().Attributes().PutStr("service.namespace", "shop")
	rm.Resource().Attributes().PutStr("k8s.pod.name", "api-1")
	m := rm.ScopeMetrics().AppendEmpty().Metrics().AppendEmpty()
	m.SetName(name)
	m.SetUnit("s")
	s := m.SetEmptySum()
	s.SetAggregationTemporality(temporality)
	s.SetIsMonotonic(true)
	dp := s.DataPoints().AppendEmpty()
	dp.SetTimestamp(1_700_000_000_000_000_000)
	dp.SetDoubleValue(3)
	return unit.Metric{ID: lineage.SignalID(id), Data: md}
}

func TestBackend(t *testing.T) {
	n := New("mimir", Limits{PromoteOTelResourceAttributes: "k8s.pod.name", OTelMetricSuffixesEnabled: true})
	out, err := n.ProcessMetrics(context.Background(), []unit.Metric{
		item("s1", pmetric.AggregationTemporalityCumulative, "http.server.duration"),
		item("s2", pmetric.AggregationTemporalityCumulative, "queue.wait"),
		item("s3", pmetric.AggregationTemporalityDelta, "batch.time"),
	})
	if err != nil {
		t.Fatal(err)
	}

	names := map[string]unit.Metric{}
	for _, it := range out.Items {
		names[unit.SeriesLabels(it.Data).Get("__name__")] = it
	}
	got := unit.SeriesLabels(names["http_server_duration_seconds_total"].Data)
	if got.Get("job") != "shop/api" || got.Get("k8s_pod_name") != "api-1" {
		t.Errorf("labels: %s", got)
	}

	// All items share one resource: one target_info with three parents. The
	// translator writes it even for the rejected delta metric's resource.
	ti, ok := names["target_info"]
	if !ok || len(ti.From) != 3 || len(out.Items) != 3 {
		t.Fatalf("want 2 data series and 1 shared target_info, got %d items, target_info from %v", len(out.Items), ti.From)
	}

	// Mimir rejects delta temporality by default.
	dropped := false
	for _, e := range out.Events {
		if e.Signal == "s3" && e.Action == lineage.Dropped && strings.Contains(e.Reason, "temporality") {
			dropped = true
		}
	}
	if !dropped {
		t.Errorf("delta sum should be dropped: %+v", out.Events)
	}
}

func TestSamplesOfOneSeriesAreKept(t *testing.T) {
	n := New("mimir", Limits{})
	a := item("s1", pmetric.AggregationTemporalityCumulative, "requests")
	b := item("s2", pmetric.AggregationTemporalityCumulative, "requests")
	// Same series, a minute later.
	dp := unit.FirstMetric(b.Data).Sum().DataPoints().At(0)
	dp.SetTimestamp(dp.Timestamp() + 60_000_000_000)
	dp.SetDoubleValue(9)
	out, err := n.ProcessMetrics(context.Background(), []unit.Metric{a, b})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range out.Items {
		if unit.SeriesLabels(it.Data).Get("__name__") == "target_info" {
			continue
		}
		if s := unit.SeriesSamples(it.Data); len(s) != 2 || s[1].V != 9 || len(it.From) != 2 {
			t.Errorf("want one series with both samples and both parents, got %v from %v", s, it.From)
		}
	}
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mimir.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadFullConfig(t *testing.T) {
	// A real Mimir config: other sections don't matter for what's stored.
	l, err := Load(Source{Config: writeConfig(t, `
multitenancy_enabled: false
server: {http_listen_port: 8080}
blocks_storage: {backend: filesystem}
limits:
  promote_otel_resource_attributes: "k8s.pod.name,team"
  otel_metric_suffixes_enabled: true
  otel_label_name_underscore_sanitization: false
  max_label_names_per_series: 40
`)})
	if err != nil {
		t.Fatal(err)
	}
	if l.PromoteOTelResourceAttributes != "k8s.pod.name,team" || !l.OTelMetricSuffixesEnabled || len(l.Unverified) > 0 ||
		l.OTelLabelNameUnderscoreSanitization == nil || *l.OTelLabelNameUnderscoreSanitization || l.OTelLabelNamePreserveMultipleUnderscores != nil ||
		l.MaxLabelNamesPerSeries == nil || *l.MaxLabelNamesPerSeries != 40 || l.Tenant != "anonymous" {
		t.Errorf("limits: %+v", l)
	}
}

// Limits are ignored, assumed met or make answers unverified by class
// (decision 74).
func TestLimitClasses(t *testing.T) {
	l, err := Load(Source{Config: writeConfig(t, `
limits:
  otel_metric_suffixes_enabled: true
  compactor_blocks_retention_period: 30d   # ignored
  ingestion_rate: 50000                    # assumed
  max_global_series_per_user: 1000000      # assumed
  drop_labels: []                          # unmodelled, but Mimir's default
  native_histograms_ingestion_enabled: true
  otel_translation_strategy: NoTranslation # unmodelled
  accept_ha_samples: true                  # unmodelled
  limit_from_the_future: 1                 # unknown
`)})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(l.Assumed, ", "); got != "ingestion_rate=50000, max_global_series_per_user=1000000" {
		t.Errorf("assumed: %s", got)
	}
	want := []string{
		"Mimir limit accept_ha_samples is true, which otelcov doesn't model: it deduplicates HA replicas and removes their replica label",
		"Mimir limit limit_from_the_future isn't one otelcov knows (it classified Mimir 3.0–3.2's)",
	}
	if strings.Join(l.Unverified, "\n") != strings.Join(want, "\n") {
		t.Errorf("unverified:\n%s", strings.Join(l.Unverified, "\n"))
	}
	// Only what Mimir stores from OTLP depends on the OTLP limits (decision 75).
	wantOTLP := `Mimir limit otel_translation_strategy is "NoTranslation", which otelcov doesn't model: it changes how OTLP metric and label names are translated`
	if strings.Join(l.UnverifiedOTLP, "\n") != wantOTLP {
		t.Errorf("unverified for OTLP:\n%s", strings.Join(l.UnverifiedOTLP, "\n"))
	}
	if !strings.Contains(l.Assumption(), "answers assume the tenant stays within") || !strings.Contains(l.Assumption(), "set here: ingestion_rate=50000") {
		t.Errorf("assumption: %s", l.Assumption())
	}

	// Every answer through the backend is unverified, with the reasons; the
	// OTLP limit only for what arrives over OTLP.
	rw := unit.Metric{ID: "s2", Data: unit.NewSeries(labels.FromStrings("__name__", "up", "job", "api"), unit.Sample{T: time.UnixMilli(1000), V: 1})}
	out, err := New("mimir", l).RemoteWrite(map[lineage.SignalID]bool{"s2": true}).
		ProcessMetrics(context.Background(), []unit.Metric{item("s1", pmetric.AggregationTemporalityCumulative, "m"), rw})
	if err != nil {
		t.Fatal(err)
	}
	reason := map[lineage.SignalID]string{}
	for _, e := range out.Events {
		if e.Action == lineage.Unverified && e.Attribute == "" {
			reason[e.Signal] = e.Reason
		}
	}
	for _, id := range []lineage.SignalID{"s1", "s2"} {
		if !strings.Contains(reason[id], "accept_ha_samples") || !strings.Contains(reason[id], "limit_from_the_future") {
			t.Errorf("%s unverified reason: %q", id, reason[id])
		}
	}
	if !strings.Contains(reason["s1"], "otel_translation_strategy") || strings.Contains(reason["s2"], "otel_translation_strategy") {
		t.Errorf("OTLP-only reasons: %q", reason)
	}
}

// The tenant's runtime overrides apply over the config's limits.
func TestRuntimeConfig(t *testing.T) {
	config := writeConfig(t, "runtime_config: {file: /etc/mimir/runtime.yaml}\nlimits: {otel_metric_suffixes_enabled: true, promote_otel_resource_attributes: k8s.pod.name}\n")
	runtime := filepath.Join(t.TempDir(), "runtime.yaml")
	if err := os.WriteFile(runtime, []byte(`
overrides:
  team-a:
    promote_otel_resource_attributes: "k8s.pod.name,team"
    ingestion_rate: 100000
  team-b:
    otel_metric_suffixes_enabled: false
ingester_limits: {max_series: 5000000}
multi_kv_config: {primary: consul}
`), 0o644); err != nil {
		t.Fatal(err)
	}

	l, err := Load(Source{Config: config, RuntimeConfig: runtime, Tenant: "team-a"})
	if err != nil {
		t.Fatal(err)
	}
	if l.PromoteOTelResourceAttributes != "k8s.pod.name,team" || !l.OTelMetricSuffixesEnabled || len(l.Unverified) > 0 ||
		strings.Join(l.Assumed, ", ") != `ingester_limits={"max_series":5000000}, ingestion_rate=100000` {
		t.Errorf("team-a: %+v", l)
	}
	if l, _ := Load(Source{Config: config, RuntimeConfig: runtime, Tenant: "team-b"}); l.OTelMetricSuffixesEnabled || l.PromoteOTelResourceAttributes != "k8s.pod.name" {
		t.Errorf("team-b: %+v", l)
	}
	// A tenant without overrides gets the config's limits.
	if l, _ := Load(Source{Config: config, RuntimeConfig: runtime, Tenant: "team-c"}); !l.OTelMetricSuffixesEnabled || len(l.Unverified) > 0 {
		t.Errorf("team-c: %+v", l)
	}
	// Which overrides apply depends on the tenant.
	if l, _ := Load(Source{Config: config, RuntimeConfig: runtime}); len(l.Unverified) != 1 || !strings.Contains(l.Unverified[0], "tenants team-a, team-b, and the topology doesn't say which") {
		t.Errorf("no tenant: %q", l.Unverified)
	}
	// Mimir reads a runtime config the topology doesn't give.
	if l, _ := Load(Source{Config: config}); len(l.Unverified) != 1 || !strings.Contains(l.Unverified[0], "/etc/mimir/runtime.yaml") {
		t.Errorf("runtime config not given: %q", l.Unverified)
	}
	// Without multitenancy, everything is the no-auth tenant's.
	single := writeConfig(t, "multitenancy_enabled: false\nno_auth_tenant: team-b\n")
	if l, _ := Load(Source{Config: single, RuntimeConfig: runtime, Tenant: "team-a"}); l.Tenant != "team-b" || l.OTelMetricSuffixesEnabled {
		t.Errorf("no multitenancy: %+v", l)
	}
}

// Mimir refuses series over its label limits (defaults 30 labels, 80 for
// info series), and hashes long values with the truncate strategy.
func TestLabelLimits(t *testing.T) {
	series := func(name string, attrs int, value string) unit.Metric {
		md := pmetric.NewMetrics()
		rm := md.ResourceMetrics().AppendEmpty()
		rm.Resource().Attributes().PutStr("service.name", "api")
		m := rm.ScopeMetrics().AppendEmpty().Metrics().AppendEmpty()
		m.SetName(name)
		dp := m.SetEmptyGauge().DataPoints().AppendEmpty()
		dp.SetTimestamp(1_700_000_000_000_000_000)
		for i := 0; i < attrs; i++ {
			dp.Attributes().PutStr("a"+strconv.Itoa(i), "v")
		}
		if value != "" {
			dp.Attributes().PutStr("long", value)
		}
		return unit.Metric{ID: lineage.SignalID(name), Data: md}
	}
	in := []unit.Metric{
		series("ok", 28, ""),         // 28 + __name__ + job
		series("over", 29, ""),       // 31
		series("build_info", 29, ""), // an info series: up to 80
		series("long_value", 0, strings.Repeat("x", 2049)),
	}
	kept := func(l Limits) (map[string]bool, map[string]string) {
		out, err := New("mimir", l).ProcessMetrics(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		names := map[string]bool{}
		for _, it := range out.Items {
			names[unit.SeriesLabels(it.Data).Get("__name__")] = true
		}
		events := map[string]string{}
		for _, e := range out.Events {
			if e.Action == lineage.Dropped || e.Action == lineage.Unverified {
				events[string(e.Signal)] = string(e.Action) + ": " + e.Reason
			}
		}
		return names, events
	}
	names, events := kept(Limits{})
	if !names["ok"] || names["over"] || !names["build_info"] || names["long_value"] ||
		events["over"] != "dropped: Mimir refuses series over: it has 31 labels, more than max_label_names_per_series (30)" ||
		events["long_value"] != "dropped: Mimir refuses series long_value: label long's value is longer than max_label_value_length (2048)" {
		t.Errorf("kept %v, events %q", names, events)
	}
	names, events = kept(Limits{LabelValueLengthOverLimitStrategy: "truncate"})
	if !names["long_value"] || !strings.HasPrefix(events["long_value"], "unverified: Mimir replaces label long's value") {
		t.Errorf("truncate: kept %v, events %q", names, events)
	}
}

// Label names keep Mimir's defaults: "key" before a single leading
// underscore, and consecutive underscores kept. Both are limits.
func TestLabelNameSanitization(t *testing.T) {
	no := false
	for name, tc := range map[string]struct {
		limits Limits
		want   []string
	}{
		"defaults": {Limits{PromoteOTelResourceAttributes: "_team,cost..center"}, []string{"key_team", "cost__center"}},
		"off": {Limits{PromoteOTelResourceAttributes: "_team,cost..center",
			OTelLabelNameUnderscoreSanitization: &no, OTelLabelNamePreserveMultipleUnderscores: &no}, []string{"_team", "cost_center"}},
	} {
		it := item("s1", pmetric.AggregationTemporalityCumulative, "m")
		res := unit.Resource(it.Data).Attributes()
		res.PutStr("_team", "a")
		res.PutStr("cost..center", "b")
		out, err := New("mimir", tc.limits).ProcessMetrics(context.Background(), []unit.Metric{it})
		if err != nil {
			t.Fatal(err)
		}
		got := unit.SeriesLabels(out.Items[0].Data)
		if got.Get(tc.want[0]) != "a" || got.Get(tc.want[1]) != "b" {
			t.Errorf("%s: %s, want %v", name, got, tc.want)
		}
	}
	if LabelName("_team") != "key_team" || LabelName("cost..center") != "cost__center" {
		t.Errorf("LabelName: %q %q", LabelName("_team"), LabelName("cost..center"))
	}
}

// Exponential histograms are stored as native histograms (decision 73).
func TestExponentialHistograms(t *testing.T) {
	md := pmetric.NewMetrics()
	rm := md.ResourceMetrics().AppendEmpty()
	rm.Resource().Attributes().PutStr("service.name", "api")
	m := rm.ScopeMetrics().AppendEmpty().Metrics().AppendEmpty()
	m.SetName("rpc.duration")
	m.SetUnit("ms")
	eh := m.SetEmptyExponentialHistogram()
	eh.SetAggregationTemporality(pmetric.AggregationTemporalityCumulative)
	dp := eh.DataPoints().AppendEmpty()
	dp.SetTimestamp(1_700_000_000_000_000_000)
	dp.SetScale(1)
	dp.Positive().SetOffset(2)
	dp.Positive().BucketCounts().FromRaw([]uint64{1, 3})
	dp.SetCount(4)
	dp.SetSum(10)
	out, err := New("mimir", Limits{OTelMetricSuffixesEnabled: true}).ProcessMetrics(context.Background(), []unit.Metric{{ID: "s1", Data: md}})
	if err != nil {
		t.Fatal(err)
	}
	it := out.Items[0]
	lset := unit.SeriesLabels(it.Data)
	samples := unit.SeriesSamples(it.Data)
	if lset.Get("__name__") != "rpc_duration_milliseconds" || lset.Get("job") != "api" || len(samples) != 1 || samples[0].H == nil ||
		samples[0].H.Count != 4 || samples[0].H.Sum != 10 {
		t.Fatalf("got %s %+v", lset, samples)
	}
	if v, ok := out.Signals[0].Value.(string); !ok || !strings.Contains(v, "count:4") {
		t.Errorf("lineage value %v", out.Signals[0].Value)
	}
}

func TestFidelity(t *testing.T) {
	for v, tested := range map[string]bool{"3.0.0": true, "3.1.11": true, "v3.2.3": true, "3.2": true, "2.17.1": false, "3.3.0": false, "": false, "latest": false} {
		st := Fidelity(v)
		if st.Fidelity != lineage.Reimplementation || st.Conformance != tested || !strings.HasPrefix(st.Note, note) {
			t.Errorf("%q: %+v", v, st)
		}
	}
	if st := Fidelity("3.3.0"); !strings.Contains(st.Note, "tested for Mimir 3.0–3.2, not 3.3.0") {
		t.Errorf("note: %s", st.Note)
	}
}

// CI runs the conformance suite at both ends of the tested range.
func TestWorkflowTestsTheRange(t *testing.T) {
	b, err := os.ReadFile("../../../.github/workflows/mimir-conformance.yml")
	if err != nil {
		t.Fatal(err)
	}
	var versions []string
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "- mimir: "); ok {
			versions = append(versions, v)
		}
	}
	if len(versions) != 2 || !strings.HasPrefix(versions[0], TestedMin+".") || !strings.HasPrefix(versions[1], TestedMax+".") {
		t.Errorf("the workflow runs Mimir %v; the model claims %s–%s", versions, TestedMin, TestedMax)
	}
}

// Remote-write series are stored as sent, merged by label set, unless Mimir
// refuses them (decision 75).
func TestRemoteWrite(t *testing.T) {
	series := func(id string, ls labels.Labels, t int64) unit.Metric {
		return unit.Metric{ID: lineage.SignalID(id), Data: unit.NewSeries(ls, unit.Sample{T: time.UnixMilli(t), V: float64(t)})}
	}
	up := labels.FromStrings("__name__", "up", "job", "api", "k8s_pod_name", "api-1")
	in := []unit.Metric{
		series("s1", up, 1000),
		series("s2", up, 2000),
		series("s3", labels.FromStrings("__name__", "http.requests", "job", "api"), 1000),
		series("s4", labels.FromStrings("__name__", "up", "k8s.pod", "api-1"), 1000),
		series("s5", labels.FromStrings("job", "api"), 1000),
		series("s6", labels.FromStrings("__name__", "up", "v", "\xff"), 1000),
		item("s7", pmetric.AggregationTemporalityCumulative, "m"),
	}
	rw := map[lineage.SignalID]bool{}
	for _, it := range in[:6] {
		rw[it.ID] = true
	}
	out, err := New("mimir", Limits{}).RemoteWrite(rw).ProcessMetrics(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range out.Items {
		got = append(got, unit.SeriesLabels(it.Data).String()+" "+strconv.Itoa(len(unit.SeriesSamples(it.Data)))+" from "+string(it.From[0]))
	}
	want := []string{
		`{__name__="up", job="api", k8s_pod_name="api-1"} 2 from s1`,
		`{__name__="m", job="shop/api"} 1 from s7`,
		`{__name__="target_info", job="shop/api", k8s_pod_name="api-1"} 1 from s7`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("stored:\n%s", strings.Join(got, "\n"))
	}
	if from := out.Items[0].From; len(from) != 2 {
		t.Errorf("merged series from %v", from)
	}
	refused := map[lineage.SignalID]string{}
	stored := 0
	for _, e := range out.Events {
		switch {
		case e.Action == lineage.Dropped:
			refused[e.Signal] = e.Reason
		case e.Action == lineage.Derived && e.Detail["remote_write"] == true:
			stored++
		}
	}
	for id, want := range map[lineage.SignalID]string{
		"s3": `series "http.requests": its name isn't valid`,
		"s4": `label name "k8s.pod" isn't valid`,
		"s5": "without a metric name",
		"s6": "isn't valid UTF-8",
	} {
		if !strings.Contains(refused[id], want) {
			t.Errorf("%s: refused %q, want %q", id, refused[id], want)
		}
	}
	if len(refused) != 4 || stored != 1 {
		t.Errorf("refused %v, stored %d", refused, stored)
	}
}
