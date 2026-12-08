package gate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"sort"
	"strings"

	"github.com/Anefu/otelcov/internal/kit/collector"
	"github.com/Anefu/otelcov/internal/nodes/route"
	"github.com/Anefu/otelcov/internal/nodes/sdkenv"
	"github.com/Anefu/otelcov/internal/rulefile"
	"github.com/Anefu/otelcov/internal/topology"
)

// Change is one difference between the base and head configs (decision 78).
type Change struct {
	// Node is the lineage node the change is in, e.g.
	// "gateway/transform/team", "backend/mimir", "rule/x", "alert/y",
	// "alertmanager/route".
	Node string `json:"node,omitempty"`
	// Collector, when set, means the change affects every node of that
	// collector: its version, feature gates, receivers or pipeline wiring.
	Collector string `json:"collector,omitempty"`
	// Route and Receiver narrow a change at alertmanager/route.
	Route    *route.Route `json:"-"`
	Receiver string       `json:"-"`
	// What says what changed, for people.
	What string `json:"what"`
	// Side is "base" for something the change removes, "head" for something
	// it adds, "" for something in both that differs.
	Side string `json:"side,omitempty"`
	// Outside: the change is in a part of the configs otelcov doesn't check
	// (a pipeline that isn't a modeled metrics pipeline).
	Outside bool `json:"outside,omitempty"`
}

// Where names the changed component for people.
func (c Change) Where() string {
	switch {
	case c.Collector != "":
		return "collector " + c.Collector
	case c.Route != nil:
		return c.Route.Label()
	case c.Receiver != "":
		return "receiver " + c.Receiver
	}
	return c.Node
}

// diff compares the stack's configs: the topology files, every collector,
// backend, rule and Alertmanager config they name, and the pods file.
func diff(base, head *topology.File, basePods, headPods string) ([]Change, error) {
	var out []Change
	add := func(c Change) { out = append(out, c) }

	// Collectors.
	for _, name := range union(topology.Names(base.Collectors), topology.Names(head.Collectors)) {
		bc, inBase := base.Collectors[name]
		hc, inHead := head.Collectors[name]
		switch {
		case !inBase:
			add(Change{Collector: name, What: "collector added", Side: "head"})
			continue
		case !inHead:
			add(Change{Collector: name, What: "collector removed", Side: "base"})
			continue
		}
		for _, d := range []struct {
			what string
			a, b any
		}{
			{"distribution", bc.Distribution, hc.Distribution},
			{"version", bc.Version, hc.Version},
			{"feature gates", bc.FeatureGates, hc.FeatureGates},
			{"env", bc.Env, hc.Env},
			{"tap pipeline", bc.Tap, hc.Tap},
		} {
			if !reflect.DeepEqual(d.a, d.b) {
				add(Change{Collector: name, What: fmt.Sprintf("%s: %s → %s", d.what, text(d.a), text(d.b))})
			}
		}
		bcfg, err := base.LoadCollector(name)
		if err != nil {
			return nil, fmt.Errorf("base: %w", err)
		}
		hcfg, err := head.LoadCollector(name)
		if err != nil {
			return nil, fmt.Errorf("head: %w", err)
		}
		out = append(out, diffCollector(name, bc, hc, bcfg, hcfg)...)
	}

	// Joins and external exporters: the exporter node they leave from.
	joins := func(f *topology.File) map[string]string {
		m := map[string]string{}
		for _, j := range f.Joins {
			m[j.From+" -> "+j.To] = j.From
		}
		for _, e := range f.External {
			m[e+" (external)"] = e
		}
		return m
	}
	bj, hj := joins(base), joins(head)
	for _, k := range union(topology.Names(bj), topology.Names(hj)) {
		from, side, what := hj[k], "head", "join "+k+" added"
		if _, ok := hj[k]; !ok {
			from, side, what = bj[k], "base", "join "+k+" removed"
		} else if _, ok := bj[k]; ok {
			continue
		}
		coll, exp, _ := strings.Cut(from, "/exporters/")
		add(Change{Node: topology.ExporterName(coll, exp), What: what, Side: side})
	}

	// Backends: their settings and the files they read.
	for _, name := range union(topology.Names(base.Backends), topology.Names(head.Backends)) {
		node := topology.BackendNode(name)
		bb, inBase := base.Backends[name]
		hb, inHead := head.Backends[name]
		switch {
		case !inBase:
			add(Change{Node: node, What: "backend added", Side: "head"})
			continue
		case !inHead:
			add(Change{Node: node, What: "backend removed", Side: "base"})
			continue
		}
		if bb.Type != hb.Type || bb.Version != hb.Version || bb.Tenant != hb.Tenant {
			add(Change{Node: node, What: fmt.Sprintf("backend %s %s (tenant %q) → %s %s (tenant %q)", bb.Type, bb.Version, bb.Tenant, hb.Type, hb.Version, hb.Tenant)})
		}
		if !sameFile(bb.Config, hb.Config) {
			add(Change{Node: node, What: "backend config changed"})
		}
		if !sameFile(bb.RuntimeConfig, hb.RuntimeConfig) {
			add(Change{Node: node, What: "backend runtime config changed"})
		}
	}

	// Consumers: rules by name, Alertmanager by route and receiver.
	for _, name := range union(topology.Names(base.Consumers), topology.Names(head.Consumers)) {
		bc, inBase := base.Consumers[name]
		hc, inHead := head.Consumers[name]
		typ := hc.Type
		if !inHead {
			typ = bc.Type
		}
		switch typ {
		case "prometheus-rules":
			c, err := diffRules(bc, hc, inBase, inHead)
			if err != nil {
				return nil, err
			}
			out = append(out, c...)
		case "alertmanager":
			c, err := diffAlertmanager(bc, hc, inBase, inHead)
			if err != nil {
				return nil, err
			}
			out = append(out, c...)
		}
	}

	// Pods: sdk-env simulates the SDK environment from them, and
	// k8sattributes looks pods up in them, at the start of every path.
	if !sameFile(basePods, headPods) {
		add(Change{Node: sdkenv.Name, What: "pods (the cluster file of the config under test) changed"})
	}
	return out, nil
}

// diffCollector compares one collector's configs: its modeled metrics
// pipelines component by component, and components only other pipelines use
// as outside otelcov's checks.
func diffCollector(name string, bc, hc topology.Collector, bcfg, hcfg *collector.Config) []Change {
	var out []Change
	modeled := func(c topology.Collector, cfg *collector.Config) []string {
		var ids []string
		for _, pid := range topology.Names(cfg.Service.Pipelines) {
			if topology.IsMetrics(pid) && !c.Recording(pid) {
				ids = append(ids, pid)
			}
		}
		return ids
	}
	used := map[string]bool{} // "processors/<id>", "exporters/<id>", "receivers/<id>" in modeled pipelines
	for _, pid := range union(modeled(bc, bcfg), modeled(hc, hcfg)) {
		bp, inBase := bcfg.Service.Pipelines[pid]
		hp, inHead := hcfg.Service.Pipelines[pid]
		if !inBase || !inHead || !modeledIn(bc, bcfg, pid) || !modeledIn(hc, hcfg, pid) {
			out = append(out, Change{Collector: name, What: "metrics pipeline " + pid + " added or removed"})
			continue
		}
		for _, r := range union(bp.Receivers, hp.Receivers) {
			used["receivers/"+r] = true
		}
		if !reflect.DeepEqual(bp.Receivers, hp.Receivers) {
			out = append(out, Change{Collector: name, What: fmt.Sprintf("pipeline %s receivers: %s → %s", pid, text(bp.Receivers), text(hp.Receivers))})
		}
		for _, id := range union(bp.Processors, hp.Processors) {
			used["processors/"+id] = true
			bi, hi := index(bp.Processors, id), index(hp.Processors, id)
			switch {
			case bi < 0:
				out = append(out, Change{Node: topology.ProcessorName(hcfg, hc, name, pid, id), What: "processor " + id + " added to pipeline " + pid, Side: "head"})
			case hi < 0:
				out = append(out, Change{Node: topology.ProcessorName(bcfg, bc, name, pid, id), What: "processor " + id + " removed from pipeline " + pid, Side: "base"})
			case !reflect.DeepEqual(bcfg.Processors[id], hcfg.Processors[id]):
				out = append(out, Change{Node: topology.ProcessorName(hcfg, hc, name, pid, id), What: "config of processor " + id + " changed"})
			case bi != hi:
				out = append(out, Change{Node: topology.ProcessorName(hcfg, hc, name, pid, id), What: "processor " + id + " moved in pipeline " + pid})
			}
		}
		for _, id := range union(bp.Exporters, hp.Exporters) {
			used["exporters/"+id] = true
			node := topology.ExporterName(name, id)
			switch bi, hi := index(bp.Exporters, id), index(hp.Exporters, id); {
			case bi < 0:
				out = append(out, Change{Node: node, What: "exporter " + id + " added to pipeline " + pid, Side: "head"})
			case hi < 0:
				out = append(out, Change{Node: node, What: "exporter " + id + " removed from pipeline " + pid, Side: "base"})
			case !reflect.DeepEqual(bcfg.Exporters[id], hcfg.Exporters[id]):
				out = append(out, Change{Node: node, What: "config of exporter " + id + " changed"})
			}
		}
	}
	// Receivers of modeled pipelines decide what reaches them (and ports);
	// other components' changes are outside the pipelines otelcov checks.
	for _, kind := range []string{"receivers", "processors", "exporters", "connectors"} {
		bm, hm := section(bcfg, kind), section(hcfg, kind)
		for _, id := range union(topology.Names(bm), topology.Names(hm)) {
			if reflect.DeepEqual(bm[id], hm[id]) {
				continue
			}
			switch {
			case kind == "receivers" && used["receivers/"+id]:
				out = append(out, Change{Collector: name, What: "config of receiver " + id + " changed"})
			case used[kind+"/"+id]:
				// Compared per pipeline above.
			default:
				out = append(out, Change{Collector: name, What: "config of " + strings.TrimSuffix(kind, "s") + " " + id + " changed, outside the metrics pipelines otelcov checks", Outside: true})
			}
		}
	}
	return out
}

func modeledIn(c topology.Collector, cfg *collector.Config, pid string) bool {
	_, ok := cfg.Service.Pipelines[pid]
	return ok && topology.IsMetrics(pid) && !c.Recording(pid)
}

func section(cfg *collector.Config, kind string) map[string]map[string]any {
	switch kind {
	case "receivers":
		return cfg.Receivers
	case "processors":
		return cfg.Processors
	case "exporters":
		return cfg.Exporters
	}
	return cfg.Connectors
}

// diffRules compares recording and alerting rules by name: expression,
// labels and `for`.
func diffRules(bc, hc topology.Consumer, inBase, inHead bool) ([]Change, error) {
	load := func(c topology.Consumer, ok bool) (map[string]string, error) {
		m := map[string]string{}
		if !ok {
			return m, nil
		}
		set, err := rulefile.Load(c.Paths)
		if err != nil {
			return nil, err
		}
		for _, r := range set.Recording {
			m["rule/"+r.Record] = fmt.Sprintf("%s %s reads=%s", r.Expr, text(r.Labels), c.Reads)
		}
		for _, a := range set.Alerting {
			m["alert/"+a.Alert] = fmt.Sprintf("%s for=%s %s reads=%s", a.Expr, a.For, text(a.Labels), c.Reads)
		}
		return m, nil
	}
	bm, err := load(bc, inBase)
	if err != nil {
		return nil, fmt.Errorf("base: %w", err)
	}
	hm, err := load(hc, inHead)
	if err != nil {
		return nil, fmt.Errorf("head: %w", err)
	}
	var out []Change
	for _, node := range union(topology.Names(bm), topology.Names(hm)) {
		kind := strings.TrimSuffix(strings.SplitN(node, "/", 2)[0], "/")
		switch b, inB := bm[node]; {
		case !inB:
			out = append(out, Change{Node: node, What: kind + " added", Side: "head"})
		case hm[node] == "":
			out = append(out, Change{Node: node, What: kind + " removed", Side: "base"})
		case b != hm[node]:
			out = append(out, Change{Node: node, What: kind + " changed"})
		}
	}
	return out, nil
}

// diffAlertmanager compares routes by their matchers, receivers by name, and
// the inhibit rules.
func diffAlertmanager(bc, hc topology.Consumer, inBase, inHead bool) ([]Change, error) {
	load := func(c topology.Consumer, ok bool) (*route.Node, error) {
		if !ok {
			return nil, nil
		}
		return route.Load(c.Config)
	}
	bn, err := load(bc, inBase)
	if err != nil {
		return nil, fmt.Errorf("base: %w", err)
	}
	hn, err := load(hc, inHead)
	if err != nil {
		return nil, fmt.Errorf("head: %w", err)
	}
	var out []Change
	if bn == nil || hn == nil {
		side := "head"
		if hn == nil {
			side = "base"
		}
		return []Change{{Node: route.Name, What: "Alertmanager added or removed", Side: side}}, nil
	}
	routes := func(n *route.Node) map[string]route.Route {
		m := map[string]route.Route{}
		for _, r := range n.Routes() {
			if _, dup := m[r.Key]; !dup {
				m[r.Key] = r
			}
		}
		return m
	}
	br, hr := routes(bn), routes(hn)
	for _, key := range union(topology.Names(br), topology.Names(hr)) {
		b, inB := br[key]
		h, inH := hr[key]
		switch {
		case !inB:
			out = append(out, Change{Node: route.Name, Route: &h, What: h.Label() + " added", Side: "head"})
		case !inH:
			out = append(out, Change{Node: route.Name, Route: &b, What: b.Label() + " removed", Side: "base"})
		case b.Receiver != h.Receiver || b.Settings != h.Settings:
			out = append(out, Change{Node: route.Name, Route: &h, What: fmt.Sprintf("%s changed (receiver %s → %s)", h.Label(), b.Receiver, h.Receiver)})
		}
	}
	for _, name := range union(bn.Receivers(), hn.Receivers()) {
		switch b, h := bn.ReceiverConfig(name), hn.ReceiverConfig(name); {
		case b == "":
			out = append(out, Change{Node: route.Name, Receiver: name, What: "receiver added", Side: "head"})
		case h == "":
			out = append(out, Change{Node: route.Name, Receiver: name, What: "receiver removed", Side: "base"})
		case b != h:
			out = append(out, Change{Node: route.Name, Receiver: name, What: "receiver changed"})
		}
	}
	if bn.InhibitRules() != hn.InhibitRules() {
		out = append(out, Change{Node: route.Name, What: "inhibit rules changed"})
	}
	return out, nil
}

// sameFile reports whether two files have the same content; two empty paths
// are the same, one empty path isn't.
func sameFile(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	ha, errA := fileSHA256(a)
	hb, errB := fileSHA256(b)
	return errA == nil && errB == nil && ha == hb
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func union(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range [][]string{a, b} {
		for _, x := range l {
			if !seen[x] {
				seen[x] = true
				out = append(out, x)
			}
		}
	}
	sort.Strings(out)
	return out
}

func index(list []string, x string) int {
	for i, y := range list {
		if y == x {
			return i
		}
	}
	return -1
}

// text formats a value for change descriptions.
func text(v any) string {
	if s, ok := v.(string); ok {
		if s == "" {
			return `""`
		}
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}
