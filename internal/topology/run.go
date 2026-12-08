package topology

import (
	"context"
	"fmt"
	"strings"

	"go.opentelemetry.io/collector/pdata/pmetric"

	"github.com/Anefu/otelcov/internal/kit/collector"
	"github.com/Anefu/otelcov/internal/kit/graph"
	"github.com/Anefu/otelcov/internal/kit/lineage"
	"github.com/Anefu/otelcov/internal/kit/unit"
	"github.com/Anefu/otelcov/internal/pluginhost"
)

// CopyNode is the lineage node of copies made where data fans out.
const CopyNode = "topology"

// RemoteWriteExporter is the exporter type that runs as a stage (decision
// 75): what it sends a backend is the series the real exporter makes.
// Other exporters are joins: the items they send arrive as they are.
const RemoteWriteExporter = "prometheusremotewrite"

// Inputs are what a run needs besides the topology.
type Inputs struct {
	// Plugins model the collectors' processors (decision 67): each
	// collector's distribution and version picks one.
	Plugins *pluginhost.Host
}

// Runner moves items through the collectors, following joins.
type Runner struct {
	f       *File
	v       *Validation
	in      Inputs
	log     *lineage.Log
	ids     *lineage.IDs
	configs map[string]*collector.Config
	nodes   map[string][]graph.MetricsNode // per collector/pipeline
	// plugins models each collector's processors; noPlugin says why a
	// collector has none.
	plugins  map[string]*pluginhost.Plugin
	noPlugin map[string]string
	// exporters are the exporter stages, per collector and exporter.
	exporters map[string]graph.MetricsNode
	// Delivered collects, per backend, the items that reach it, in the
	// order they arrive: OTLP items, and the series of remote-write
	// exporters, which RemoteWrite marks.
	Delivered   map[string][]unit.Metric
	RemoteWrite map[lineage.SignalID]bool
}

// NewRunner prepares a run: it picks the plugin for each collector's
// distribution and version and starts it with the feature gates of the
// collectors it models (Validate rejects conflicting settings). A collector
// without a plugin gets a problem, and its processors are unverified.
func NewRunner(ctx context.Context, f *File, v *Validation, in Inputs, log *lineage.Log) (*Runner, error) {
	r := &Runner{f: f, v: v, in: in, log: log, ids: lineage.NewIDs("c"),
		configs: map[string]*collector.Config{}, nodes: map[string][]graph.MetricsNode{}, exporters: map[string]graph.MetricsNode{},
		Delivered: map[string][]unit.Metric{}, RemoteWrite: map[lineage.SignalID]bool{},
		plugins: map[string]*pluginhost.Plugin{}, noPlugin: map[string]string{}}
	var order []*pluginhost.Plugin
	gates := map[*pluginhost.Plugin][]string{}
	for _, name := range Names(f.Collectors) {
		cfg, err := f.LoadCollector(name)
		if err != nil {
			return nil, err
		}
		r.configs[name] = cfg
		c := f.Collectors[name]
		var why string
		switch {
		case c.Distribution == "" || c.Version == "":
			why = "the topology doesn't say which distribution and version collector " + name + " runs (`distribution`, `version`)"
		case in.Plugins == nil:
			why = "no stage plugins are available"
		default:
			p, w, err := in.Plugins.Resolve(c.Distribution, c.Version)
			if err != nil {
				return nil, err
			}
			if p != nil {
				if _, ok := gates[p]; !ok {
					order = append(order, p)
				}
				gates[p] = append(gates[p], c.FeatureGates...)
				r.plugins[name] = p
				continue
			}
			why = w
		}
		r.noPlugin[name] = why
		v.Problems = append(v.Problems, Problem{Severity: Unverified, Where: name,
			Message: why + ", so its processors are unverified"})
	}
	for _, p := range order {
		if err := in.Plugins.Start(ctx, p, gates[p]); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Group is recorded items that one instance of a tapped collector received:
// one recording.
type Group struct {
	Collector string
	// Node is the instance's Kubernetes node (a daemonset agent's); "" when
	// unknown.
	Node  string
	Items []unit.Metric
}

// Tapped returns the collectors that have a tap, in name order.
func (f *File) Tapped() []string {
	var out []string
	for _, name := range Names(f.Collectors) {
		if f.Collectors[name].Tap != "" {
			out = append(out, name)
		}
	}
	return out
}

// Run feeds each group of recorded items into its collector, as the instance
// on its node, and follows them to the backends. Collectors after the first
// (e.g. a gateway) run as one shared instance.
func (r *Runner) Run(ctx context.Context, groups []Group) error {
	defer r.shutdown(ctx)
	for _, g := range groups {
		c, ok := r.f.Collectors[g.Collector]
		if !ok || c.Tap == "" {
			return fmt.Errorf("a recording is for collector %q, which has no tap in the topology", g.Collector)
		}
		receivers := map[string]bool{}
		for _, rc := range r.configs[g.Collector].Service.Pipelines[c.Tap].Receivers {
			receivers[rc] = true
		}
		if err := r.flow(ctx, g.Collector, receivers, g.Items, 0, g.Node); err != nil {
			return err
		}
	}
	return nil
}

// flow runs items through the pipelines of one collector instance. node is
// the instance's node, for a tapped collector's instance; "" otherwise.
func (r *Runner) flow(ctx context.Context, coll string, receivers map[string]bool, items []unit.Metric, depth int, node string) error {
	if depth > 16 {
		return fmt.Errorf("joins form a loop through %s", coll)
	}
	if len(items) == 0 {
		return nil
	}
	cfg := r.configs[coll]
	c := r.f.Collectors[coll]
	var pipelines []string
	for _, pid := range Names(cfg.Service.Pipelines) {
		if c.Recording(pid) || !IsMetrics(pid) {
			continue
		}
		for _, rc := range cfg.Service.Pipelines[pid].Receivers {
			if receivers[rc] {
				pipelines = append(pipelines, pid)
				break
			}
		}
	}
	if len(pipelines) == 0 {
		return r.record(coll, eachEvent(items, lineage.Event{Node: coll, Action: lineage.Dropped,
			Reason: "no metrics pipeline of " + coll + " uses the receiver it arrives on"}))
	}

	// Each pipeline after the first gets copies of what the receiver got,
	// and each exporter after the first copies of what the pipeline made.
	// The copies are made after the first branch has run to the end, but
	// branch off where the data forks.
	received := r.log.Mark()
	for pi, pid := range pipelines {
		in := items
		if pi > 0 {
			var err error
			if in, err = r.copies(items, "the receiver also feeds "+coll+" pipeline "+pid, received); err != nil {
				return err
			}
		}
		nodes, err := r.pipelineNodes(ctx, coll, pid, node)
		if err != nil {
			return err
		}
		out, err := graph.Process(ctx, nodes, in, r.log)
		if err != nil {
			return err
		}
		processed := r.log.Mark()
		for ei, exp := range cfg.Service.Pipelines[pid].Exporters {
			x := out
			if ei > 0 {
				if x, err = r.copies(out, coll+" pipeline "+pid+" also exports to "+exp, processed); err != nil {
					return err
				}
			}
			if err := r.export(ctx, coll, exp, x, depth); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Runner) export(ctx context.Context, coll, exp string, items []unit.Metric, depth int) error {
	key := coll + "/exporters/" + exp
	node := exporterName(coll, exp)
	if collector.Type(exp) != RemoteWriteExporter {
		// A stage crosses itself; a join or an external exporter only
		// counts what reached it.
		ids := make([]lineage.SignalID, len(items))
		for i, it := range items {
			ids[i] = it.ID
		}
		r.log.Cross(node, ids)
	}
	for _, e := range r.f.External {
		if e == key {
			return r.record(node, eachEvent(items, lineage.Event{Node: node, Action: lineage.Exported,
				Reason: "leaves the modeled system: the exporter is listed as external in the topology"}))
		}
	}
	for i, j := range r.f.Joins {
		if j.From != key {
			continue
		}
		if reason, bad := r.v.BadJoins[i]; bad {
			if err := r.record(node, eachEvent(items, lineage.Event{Node: node, Action: lineage.Unverified,
				Reason: "the join " + j.From + " -> " + j.To + " can't be trusted: " + reason})); err != nil {
				return err
			}
		}
		to, err := r.f.ParseEndpoint(j.To)
		if err != nil {
			return err
		}
		if to.Backend != "" && collector.Type(exp) == RemoteWriteExporter {
			return r.remoteWrite(ctx, coll, exp, to.Backend, items)
		}
		if to.Backend != "" {
			r.Delivered[to.Backend] = append(r.Delivered[to.Backend], items...)
			return nil
		}
		return r.flow(ctx, to.Collector, map[string]bool{to.ID: true}, items, depth+1, "")
	}
	return fmt.Errorf("%s is neither joined nor external", key)
}

// remoteWrite runs items through a remote-write exporter's stage and
// delivers the series it sends (decision 75). An exporter otelcov can't run
// sends nothing it knows of: the items stop there, unverified.
func (r *Runner) remoteWrite(ctx context.Context, coll, exp, backend string, items []unit.Metric) error {
	key := coll + "/exporters/" + exp
	n, ok := r.exporters[key]
	name := exporterName(coll, exp)
	if !ok {
		raw := r.configs[coll].Exporters[exp]
		if p := r.plugins[coll]; p != nil {
			var st lineage.Stage
			var err error
			if n, st, err = p.Stage(ctx, "exporter", exp, name, raw, pluginhost.Instance{Collector: coll, Env: r.f.Collectors[coll].Env}, r.ids); err != nil {
				return err
			}
			r.log.SetStage(name, st)
		} else {
			n = graph.Unsupported{NodeName: name, Reason: r.noPlugin[coll] + ", so the series " + exp + " sends are unknown"}
			r.log.SetStage(name, lineage.Stage{Fidelity: lineage.Unmodelled})
		}
		if _, unsupported := n.(graph.Unsupported); !unsupported {
			if refs := unresolved(raw, "", remoteWriteLocal); len(refs) > 0 {
				n = &unresolvedEnv{MetricsNode: n, reason: fmt.Sprintf("%s's config has env references otelcov can't resolve (%s), so the series it sends may differ; add their values under env for %s",
					exp, strings.Join(refs, ", "), coll)}
			}
		}
		r.exporters[key] = n
	}
	out, err := graph.Process(ctx, []graph.MetricsNode{n}, items, r.log)
	if err != nil {
		return err
	}
	if _, unsupported := n.(graph.Unsupported); unsupported {
		return nil
	}
	for _, it := range out {
		r.RemoteWrite[it.ID] = true
	}
	r.Delivered[backend] = append(r.Delivered[backend], out...)
	return nil
}

// remoteWriteLocal are the remote-write exporter settings the stage replaces
// with its own (internal/nodes/remotewrite): env references in them don't
// matter.
var remoteWriteLocal = map[string]bool{"endpoint": true, "tls": true, "auth": true, "proxy_url": true, "headers": true,
	"compression": true, "wal": true, "remote_write_queue": true, "retry_on_failure": true}

// unresolved lists the settings of a component's config that still hold env
// references, as dotted paths, except the top-level keys in skip.
func unresolved(v any, path string, skip map[string]bool) []string {
	var out []string
	switch v := v.(type) {
	case map[string]any:
		for _, k := range Names(v) {
			if path == "" && skip[k] {
				continue
			}
			p := k
			if path != "" {
				p = path + "." + k
			}
			out = append(out, unresolved(v[k], p, nil)...)
		}
	case []any:
		for i, x := range v {
			out = append(out, unresolved(x, fmt.Sprintf("%s[%d]", path, i), nil)...)
		}
	case string:
		if collector.Unresolved(v) {
			out = append(out, path)
		}
	}
	return out
}

// unresolvedEnv is a stage whose config has env references otelcov can't
// resolve: what it does to every item is unverified.
type unresolvedEnv struct {
	graph.MetricsNode
	reason string
}

func (u *unresolvedEnv) ProcessMetrics(ctx context.Context, in []unit.Metric) (graph.Output, error) {
	out, err := u.MetricsNode.ProcessMetrics(ctx, in)
	if err != nil {
		return out, err
	}
	out.Events = append(eachEvent(in, lineage.Event{Node: u.Name(), Action: lineage.Unverified, Reason: u.reason}), out.Events...)
	return out, nil
}

func (u *unresolvedEnv) Shutdown(ctx context.Context) error {
	if sd, ok := u.MetricsNode.(graph.Shutdowner); ok {
		return sd.Shutdown(ctx)
	}
	return nil
}

// pipelineNodes builds (once per collector instance) the processor nodes of
// a pipeline.
func (r *Runner) pipelineNodes(ctx context.Context, coll, pid, node string) ([]graph.MetricsNode, error) {
	key := coll + "/" + pid + "@" + node
	if n, ok := r.nodes[key]; ok {
		return n, nil
	}
	cfg := r.configs[coll]
	var nodes []graph.MetricsNode
	for _, id := range cfg.Service.Pipelines[pid].Processors {
		name := processorName(cfg, r.f.Collectors[coll], coll, pid, id)
		n, err := r.processorNode(ctx, coll, name, id, cfg.Processors[id], node)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, n)
	}
	r.nodes[key] = nodes
	return nodes, nil
}

// processorName is a processor's node name in lineage:
// "<collector>/<processor id>", or "<collector>/<pipeline>/<processor id>" when
// several modeled pipelines of the collector use the processor.
func processorName(cfg *collector.Config, c Collector, coll, pid, id string) string {
	uses := 0
	for p, pl := range cfg.Service.Pipelines {
		if !IsMetrics(p) || c.Recording(p) {
			continue
		}
		for _, x := range pl.Processors {
			if x == id {
				uses++
			}
		}
	}
	if uses > 1 {
		return coll + "/" + pid + "/" + id
	}
	return coll + "/" + id
}

// exporterName is an exporter's node name in lineage.
func exporterName(coll, exp string) string { return coll + "/" + exp }

// ProcessorName is a processor's node name in lineage (processorName).
func ProcessorName(cfg *collector.Config, c Collector, coll, pid, id string) string {
	return processorName(cfg, c, coll, pid, id)
}

// ExporterName is an exporter's node name in lineage.
func ExporterName(coll, exp string) string { return exporterName(coll, exp) }

// processorNode builds a processor's stage and records its fidelity, so
// answers can say which stages they depend on.
func (r *Runner) processorNode(ctx context.Context, coll, name, id string, raw map[string]any, node string) (graph.MetricsNode, error) {
	p := r.plugins[coll]
	if p == nil {
		r.log.SetStage(name, lineage.Stage{Fidelity: lineage.Unmodelled})
		return graph.Unsupported{NodeName: name, Reason: r.noPlugin[coll]}, nil
	}
	n, st, err := p.Stage(ctx, "processor", id, name, raw, pluginhost.Instance{Collector: coll, Node: node, Env: r.f.Collectors[coll].Env}, r.ids)
	if err != nil {
		return nil, err
	}
	r.log.SetStage(name, st)
	return n, nil
}

// copies duplicates items for another branch, with new IDs, branching off
// at a point from lineage.Log.Mark.
func (r *Runner) copies(items []unit.Metric, reason string, at int) ([]unit.Metric, error) {
	out := make([]unit.Metric, len(items))
	var events []lineage.Event
	var signals []lineage.Signal
	for i, it := range items {
		id := r.ids.Next()
		data := pmetric.NewMetrics()
		it.Data.CopyTo(data)
		from := []lineage.SignalID{it.ID}
		out[i] = unit.Metric{ID: id, From: from, Data: data}
		signals = append(signals, lineage.Signal{ID: id, Node: CopyNode, Kind: "otlp_metric",
			Name: unit.FirstMetric(data).Name(), From: from, Resource: unit.Resource(data).Attributes().AsRaw()})
		events = append(events, lineage.Event{Node: CopyNode, Signal: id, Action: lineage.Derived, From: from, Reason: reason})
	}
	ids := make([]lineage.SignalID, len(out))
	for i, it := range out {
		ids[i] = it.ID
	}
	if err := graph.Record(r.log, CopyNode, events, signals, ids); err != nil {
		return nil, err
	}
	r.log.Branched(ids, at)
	return out, nil
}

func (r *Runner) record(node string, events []lineage.Event) error {
	return graph.Record(r.log, node, events, nil, nil)
}

func (r *Runner) shutdown(ctx context.Context) {
	for _, ns := range r.nodes {
		graph.Shutdown(ctx, ns)
	}
	for _, n := range r.exporters {
		graph.Shutdown(ctx, []graph.MetricsNode{n})
	}
}

func eachEvent(items []unit.Metric, e lineage.Event) []lineage.Event {
	out := make([]lineage.Event, len(items))
	for i, it := range items {
		out[i] = e
		out[i].Signal = it.ID
	}
	return out
}
