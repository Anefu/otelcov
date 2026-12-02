// Package remotewrite runs the collector's real prometheusremotewrite
// exporter (decision 75) against a remote-write endpoint in the same process,
// and turns what it sends into series items: the series a backend receives.
//
// Everything that shapes the series is the exporter's own code: metric and
// label names, suffixes, target_info, resource_to_telemetry_conversion,
// external labels, remote write 1 or 2. otelcov replaces only what doesn't
// change what's sent: the endpoint, its TLS, auth, header, compression and
// proxy settings, the queue, the WAL and retries. Each item is pushed on its
// own, so the series it becomes are known; identical series from several
// items (target_info of one resource, mostly) become one series with several
// parents.
//
// Which label a resource attribute becomes, for diagnoses, is the exporter's
// answer too: a second instance with resource_to_telemetry_conversion on is
// asked once per attribute name.
package remotewrite

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang/snappy"
	prwexporter "github.com/open-telemetry/opentelemetry-collector-contrib/exporter/prometheusremotewriteexporter"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/prompb"
	writev2 "github.com/prometheus/prometheus/prompb/io/prometheus/write/v2"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/confmap/xconfmap"
	"go.opentelemetry.io/collector/exporter"
	"go.opentelemetry.io/collector/exporter/exportertest"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/Anefu/otelcov/internal/kit/graph"
	"github.com/Anefu/otelcov/internal/kit/lineage"
	"github.com/Anefu/otelcov/internal/kit/unit"
)

// Type is the exporter type this node runs.
const Type = "prometheusremotewrite"

// Node is a prometheusremotewrite exporter.
type Node struct {
	name string
	exp  exporter.Metrics
	srv  *httptest.Server
	logs *observer.ObservedLogs
	ids  *lineage.IDs
	// r2t: resource_to_telemetry_conversion is on.
	r2t bool
	// probe is the exporter with resource_to_telemetry_conversion on and
	// nothing else that adds labels; labels caches what it makes of
	// resource attributes, "" for none.
	probe  exporter.Metrics
	labels map[string]string

	mu   sync.Mutex
	sent []sentSeries
	err  error
}

type sentSeries struct {
	lset    labels.Labels
	samples []unit.Sample
}

// New builds and starts the exporter with component ID id (e.g.
// "prometheusremotewrite/mimir") from its raw collector config. name is the
// node name in lineage; ids hands out IDs for the series.
func New(ctx context.Context, name, id string, raw map[string]any, ids *lineage.IDs) (*Node, error) {
	n := &Node{name: name, ids: ids}
	n.srv = httptest.NewServer(http.HandlerFunc(n.receive))
	ok := false
	defer func() {
		if !ok {
			n.srv.Close()
		}
	}()

	f := prwexporter.NewFactory()
	endpoint := n.srv.URL + "/api/v1/push"
	cfg, err := config(f, local(raw, endpoint))
	if err != nil {
		return nil, fmt.Errorf("%s config: %w", id, err)
	}
	n.r2t = cfg.(*prwexporter.Config).ResourceToTelemetrySettings.Enabled
	// The probe keeps the settings that decide label names (feature gates
	// are process-wide) and drops the ones that add labels.
	probeRaw := local(raw, endpoint)
	delete(probeRaw, "external_labels")
	delete(probeRaw, "namespace")
	probeRaw["resource_to_telemetry_conversion"] = map[string]any{"enabled": true}
	probeRaw["target_info"] = map[string]any{"enabled": false}
	probeCfg, err := config(f, probeRaw)
	if err != nil {
		return nil, fmt.Errorf("%s config: %w", id, err)
	}

	set := exportertest.NewNopSettings(f.Type())
	if _, sub, found := strings.Cut(id, "/"); found {
		set.ID = component.NewIDWithName(f.Type(), sub)
	}
	// The exporter logs what it couldn't translate at debug level: that's
	// the reason for a drop.
	core, logs := observer.New(zapcore.DebugLevel)
	set.Logger, n.logs = zap.New(core), logs

	if n.exp, err = start(ctx, f, set, cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", id, err)
	}
	set.Logger = zap.NewNop()
	if n.probe, err = start(ctx, f, set, probeCfg); err != nil {
		_ = n.exp.Shutdown(ctx)
		return nil, fmt.Errorf("%s: %w", id, err)
	}
	n.labels, ok = map[string]string{}, true
	return n, nil
}

func config(f exporter.Factory, raw map[string]any) (component.Config, error) {
	cfg := f.CreateDefaultConfig()
	if err := confmap.NewFromStringMap(raw).Unmarshal(cfg); err != nil {
		return nil, err
	}
	return cfg, xconfmap.Validate(cfg)
}

func start(ctx context.Context, f exporter.Factory, set exporter.Settings, cfg component.Config) (exporter.Metrics, error) {
	exp, err := f.CreateMetrics(ctx, set, cfg)
	if err != nil {
		return nil, err
	}
	if err := exp.Start(ctx, componenttest.NewNopHost()); err != nil {
		return nil, fmt.Errorf("start: %w", err)
	}
	return exp, nil
}

// local is the exporter's config pointed at endpoint, with sending
// synchronous and nothing that needs a network, a disk or an extension.
func local(raw map[string]any, endpoint string) map[string]any {
	out := map[string]any{}
	for k, v := range raw {
		switch k {
		case "endpoint", "tls", "auth", "proxy_url", "headers", "compression", "wal", "remote_write_queue", "retry_on_failure":
		default:
			out[k] = v
		}
	}
	out["endpoint"] = endpoint
	out["remote_write_queue"] = map[string]any{"enabled": false}
	out["retry_on_failure"] = map[string]any{"enabled": false}
	return out
}

func (n *Node) Name() string { return n.name }

// Shutdown stops the exporters and the endpoint.
func (n *Node) Shutdown(ctx context.Context) error {
	err := errors.Join(n.exp.Shutdown(ctx), n.probe.Shutdown(ctx))
	n.srv.Close()
	return err
}

// push sends md through an exporter and returns the series it sent, or the
// endpoint's error.
func (n *Node) push(ctx context.Context, exp exporter.Metrics, md pmetric.Metrics) ([]sentSeries, error, error) {
	n.mu.Lock()
	n.sent, n.err = nil, nil
	n.mu.Unlock()
	pushErr := exp.ConsumeMetrics(ctx, md)
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.sent, pushErr, n.err
}

// label is the label the exporter makes of resource attribute attr when it
// converts resource attributes, or "" for none.
func (n *Node) label(ctx context.Context, attr string) (string, error) {
	if l, ok := n.labels[attr]; ok {
		return l, nil
	}
	probe := func(withAttr bool) (map[string]bool, error) {
		md := pmetric.NewMetrics()
		rm := md.ResourceMetrics().AppendEmpty()
		if withAttr {
			rm.Resource().Attributes().PutStr(attr, "x")
		}
		m := rm.ScopeMetrics().AppendEmpty().Metrics().AppendEmpty()
		m.SetName("otelcov_probe")
		dp := m.SetEmptyGauge().DataPoints().AppendEmpty()
		dp.SetTimestamp(1_700_000_000_000_000_000)
		dp.SetDoubleValue(1)
		sent, _, err := n.push(ctx, n.probe, md)
		names := map[string]bool{}
		for _, s := range sent {
			s.lset.Range(func(l labels.Label) { names[l.Name] = true })
		}
		return names, err
	}
	without, err := probe(false)
	if err != nil {
		return "", err
	}
	with, err := probe(true)
	if err != nil {
		return "", err
	}
	var made []string
	for l := range with {
		if !without[l] {
			made = append(made, l)
		}
	}
	sort.Strings(made)
	n.labels[attr] = strings.Join(made, ",")
	return n.labels[attr], nil
}

// receive is the remote-write endpoint: it decodes a request, remote write 1
// or 2, and keeps its series.
func (n *Node) receive(w http.ResponseWriter, r *http.Request) {
	fail := func(err error) {
		n.mu.Lock()
		n.err = err
		n.mu.Unlock()
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		fail(err)
		return
	}
	raw, err := snappy.Decode(nil, body)
	if err != nil {
		fail(fmt.Errorf("snappy: %w", err))
		return
	}
	var got []sentSeries
	var samples, histograms int
	if strings.Contains(r.Header.Get("Content-Type"), "io.prometheus.write.v2.Request") {
		var req writev2.Request
		if err := req.Unmarshal(raw); err != nil {
			fail(fmt.Errorf("remote write 2: %w", err))
			return
		}
		b := labels.NewScratchBuilder(0)
		for _, ts := range req.Timeseries {
			// The labels are pairs of references into the symbols. Decoded
			// here, since ToLabels' signature differs between the Prometheus
			// versions collector-contrib 0.134 and 0.139 use.
			b.Reset()
			refs := ts.LabelsRefs
			if len(refs)%2 != 0 {
				fail(fmt.Errorf("remote write 2: odd number of label references"))
				return
			}
			for i := 0; i < len(refs); i += 2 {
				if int(refs[i]) >= len(req.Symbols) || int(refs[i+1]) >= len(req.Symbols) {
					fail(fmt.Errorf("remote write 2: label reference out of the symbols"))
					return
				}
				b.Add(req.Symbols[refs[i]], req.Symbols[refs[i+1]])
			}
			b.Sort()
			s := sentSeries{lset: b.Labels()}
			for _, smp := range ts.Samples {
				s.samples = append(s.samples, unit.Sample{T: time.UnixMilli(smp.Timestamp), V: smp.Value})
			}
			for _, h := range ts.Histograms {
				s.samples = append(s.samples, unit.Sample{T: time.UnixMilli(h.Timestamp), H: h.ToFloatHistogram()})
			}
			samples, histograms = samples+len(ts.Samples), histograms+len(ts.Histograms)
			got = append(got, s)
		}
	} else {
		var req prompb.WriteRequest
		if err := req.Unmarshal(raw); err != nil {
			fail(fmt.Errorf("remote write 1: %w", err))
			return
		}
		b := labels.NewScratchBuilder(0)
		for _, ts := range req.Timeseries {
			s := sentSeries{lset: ts.ToLabels(&b, nil)}
			for _, smp := range ts.Samples {
				s.samples = append(s.samples, unit.Sample{T: time.UnixMilli(smp.Timestamp), V: smp.Value})
			}
			for _, h := range ts.Histograms {
				s.samples = append(s.samples, unit.Sample{T: time.UnixMilli(h.Timestamp), H: floatHistogram(h)})
			}
			got = append(got, s)
		}
	}
	n.mu.Lock()
	n.sent = append(n.sent, got...)
	n.mu.Unlock()
	// What a remote write 2 receiver reports having written.
	w.Header().Set("X-Prometheus-Remote-Write-Samples-Written", strconv.Itoa(samples))
	w.Header().Set("X-Prometheus-Remote-Write-Histograms-Written", strconv.Itoa(histograms))
	w.Header().Set("X-Prometheus-Remote-Write-Exemplars-Written", "0")
	w.WriteHeader(http.StatusNoContent)
}

func floatHistogram(h prompb.Histogram) *histogram.FloatHistogram {
	if h.IsFloatHistogram() {
		return h.ToFloatHistogram()
	}
	return h.ToIntHistogram().ToFloat(nil)
}

// out collects the series the items became, one per label set.
type out struct {
	key     string
	lset    labels.Labels
	samples []unit.Sample
	from    []lineage.SignalID
	metric  string
	// attrs maps the first item's resource attributes to labels.
	attrs map[string]any
}

// ProcessMetrics pushes each item through the exporter on its own and
// returns the series it sent.
func (n *Node) ProcessMetrics(ctx context.Context, in []unit.Metric) (graph.Output, error) {
	var res graph.Output
	byKey := map[string]*out{}
	var order []*out
	for _, it := range in {
		n.logs.TakeAll()
		// The exporter's resource_to_telemetry_conversion changes data in
		// place.
		md := pmetric.NewMetrics()
		it.Data.CopyTo(md)
		sent, pushErr, recvErr := n.push(ctx, n.exp, md)
		if recvErr != nil {
			return graph.Output{}, fmt.Errorf("%s: endpoint: %w", n.name, recvErr)
		}
		attrs, err := n.resourceLabels(ctx, it.Data)
		if err != nil {
			return graph.Output{}, fmt.Errorf("%s: %w", n.name, err)
		}

		metric := unit.FirstMetric(it.Data).Name()
		data := 0
		sort.SliceStable(sent, func(i, j int) bool { return sent[i].lset.String() < sent[j].lset.String() })
		for _, s := range sent {
			name := s.lset.Get(labels.MetricName)
			if name != "target_info" {
				data++
			}
			key := s.lset.String()
			o := byKey[key]
			if o == nil {
				o = &out{key: key, lset: s.lset, metric: metric, attrs: attrs}
				byKey[key] = o
				order = append(order, o)
			}
			if !contains(o.from, it.ID) {
				o.from = append(o.from, it.ID)
			}
			o.samples = merge(o.samples, s.samples)
		}
		if data == 0 {
			res.Events = append(res.Events, lineage.Event{
				Node: n.name, Signal: it.ID, Action: lineage.Dropped, Reason: n.dropReason(pushErr),
			})
		}
		if !n.r2t && len(attrs) > 0 && data > 0 {
			// Each resource attribute with the label it would become.
			res.Events = append(res.Events, lineage.Event{
				Node: n.name, Signal: it.ID, Action: lineage.Skipped,
				Reason: "resource_to_telemetry_conversion is off, so resource attributes only reach target_info",
				Detail: map[string]any{"resource_attributes": attrs, "exporter": Type},
			})
		}
	}
	for _, o := range order {
		id := n.ids.Next()
		res.Items = append(res.Items, unit.Metric{ID: id, From: o.from, Data: unit.NewSeries(o.lset, o.samples...)})
		res.Signals = append(res.Signals, lineage.Signal{
			ID: id, Node: n.name, Kind: "series", From: o.from, Labels: o.lset.Map(), Value: latest(o.samples),
		})
		detail := map[string]any{"exporter": Type, "resource_to_telemetry_conversion": n.r2t}
		reason := "sent by the remote-write exporter"
		if o.lset.Get(labels.MetricName) == "target_info" {
			detail["target_info"] = true
			reason = "the remote-write exporter's target_info for this resource"
		} else {
			detail["metric"] = map[string]any{"from": o.metric, "to": o.lset.Get(labels.MetricName)}
			if n.r2t {
				// Resource attributes that became labels, as the OTLP
				// backend's promoted ones.
				detail["promoted"] = o.attrs
			}
		}
		res.Events = append(res.Events, lineage.Event{
			Node: n.name, Signal: id, Action: lineage.Derived, From: o.from, Reason: reason, Detail: detail,
		})
	}
	return res, nil
}

// dropReason says why the exporter sent no series for an item, from what it
// logged.
func (n *Node) dropReason(pushErr error) string {
	for _, e := range n.logs.TakeAll() {
		for _, f := range e.Context {
			if f.Key == "error" {
				if err, ok := f.Interface.(error); ok {
					return "the remote-write exporter can't translate it: " + err.Error()
				}
			}
		}
	}
	if pushErr != nil {
		return "the remote-write exporter failed: " + pushErr.Error()
	}
	return "the remote-write exporter sends no series for it"
}

// resourceLabels maps an item's resource attributes, except those that
// become job and instance, to the labels the exporter makes of them when it
// converts resource attributes.
func (n *Node) resourceLabels(ctx context.Context, md pmetric.Metrics) (map[string]any, error) {
	out := map[string]any{}
	for k := range md.ResourceMetrics().At(0).Resource().Attributes().All() {
		switch k {
		case "service.name", "service.namespace", "service.instance.id":
			continue
		}
		l, err := n.label(ctx, k)
		if err != nil {
			return nil, err
		}
		out[k] = l
	}
	return out, nil
}

// merge adds samples to a series, keeping the first at each timestamp.
func merge(have, add []unit.Sample) []unit.Sample {
	for _, s := range add {
		dup := false
		for _, h := range have {
			if h.T.Equal(s.T) {
				dup = true
				break
			}
		}
		if !dup {
			have = append(have, s)
		}
	}
	return have
}

func contains(ids []lineage.SignalID, id lineage.SignalID) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// latest is a series' latest value for lineage.
func latest(samples []unit.Sample) any {
	if len(samples) == 0 {
		return 0.0
	}
	last := samples[0]
	for _, s := range samples[1:] {
		if s.T.After(last.T) {
			last = s
		}
	}
	if last.H != nil {
		return last.H.String()
	}
	return last.V
}
