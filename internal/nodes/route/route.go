// Package route routes alerts with Alertmanager's own routing code.
package route

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	amconfig "github.com/prometheus/alertmanager/config"
	"github.com/prometheus/alertmanager/dispatch"
	amlabels "github.com/prometheus/alertmanager/pkg/labels"
	"github.com/prometheus/common/model"

	"github.com/Anefu/otelcov/internal/alerting"
	"github.com/Anefu/otelcov/internal/kit/lineage"
)

// Name is the node name used in lineage.
const Name = "alertmanager/route"

// Node routes alerts to receivers.
type Node struct {
	cfg  *amconfig.Config
	root *dispatch.Route
}

// Load reads an Alertmanager config with Alertmanager's own loader.
func Load(path string) (*Node, error) {
	cfg, err := amconfig.LoadFile(path)
	if err != nil {
		return nil, err
	}
	return &Node{cfg: cfg, root: dispatch.NewRoute(cfg.Route, nil)}, nil
}

// Process routes each alert and returns the lineage.
func (n *Node) Process(alerts []alerting.Alert) []lineage.Event {
	var events []lineage.Event
	for _, a := range alerts {
		emit := func(e lineage.Event) {
			e.Node, e.Signal = Name, a.ID
			events = append(events, e)
		}
		for _, r := range n.root.Match(a.LabelSet()) {
			path := n.path(r)
			receiver := r.RouteOpts.Receiver
			if !n.hasIntegrations(receiver) {
				emit(lineage.Event{Action: lineage.Dropped, Reason: fmt.Sprintf("receiver %s has no integrations, so notifications go nowhere", receiver),
					Detail: map[string]any{"receiver": receiver, "route": path}})
				continue
			}
			emit(lineage.Event{Action: lineage.Routed, Detail: map[string]any{"receiver": receiver, "route": path}})
			if ivs := append(append([]string(nil), r.RouteOpts.MuteTimeIntervals...), r.RouteOpts.ActiveTimeIntervals...); len(ivs) > 0 {
				emit(lineage.Event{Action: lineage.Unverified,
					Reason: "the route only notifies outside mute or inside active time intervals (" + strings.Join(ivs, ", ") + ")"})
			}
		}
		for _, ir := range n.cfg.InhibitRules {
			if inhibitTargets(ir, a.LabelSet()) {
				emit(lineage.Event{Action: lineage.Unverified,
					Reason: "an inhibit rule can suppress it while another alert matching " + amlabels.Matchers(ir.SourceMatchers).String() + " fires; inhibition isn't modeled yet"})
				break
			}
		}
	}
	return events
}

// path describes the routes from the root to r.
func (n *Node) path(target *dispatch.Route) []any {
	var walk func(r *dispatch.Route, acc []*dispatch.Route) []*dispatch.Route
	walk = func(r *dispatch.Route, acc []*dispatch.Route) []*dispatch.Route {
		acc = append(acc, r)
		if r == target {
			return acc
		}
		for _, c := range r.Routes {
			if found := walk(c, acc); found != nil {
				return found
			}
		}
		return nil
	}
	var out []any
	for _, r := range walk(n.root, nil) {
		ms := []any{}
		for _, m := range r.Matchers {
			ms = append(ms, m.String())
		}
		out = append(out, map[string]any{"receiver": r.RouteOpts.Receiver, "matchers": ms})
	}
	return out
}

// hasIntegrations reports whether a receiver sends anything anywhere.
func (n *Node) hasIntegrations(name string) bool {
	for _, rc := range n.cfg.Receivers {
		if rc.Name != name {
			continue
		}
		v := reflect.ValueOf(rc)
		for i := 0; i < v.NumField(); i++ {
			f := v.Field(i)
			if strings.HasSuffix(v.Type().Field(i).Name, "Configs") && f.Kind() == reflect.Slice && f.Len() > 0 {
				return true
			}
		}
		return false
	}
	return false
}

// inhibitTargets reports whether an inhibit rule's target side matches lset,
// including the deprecated target_match and target_match_re forms.
func inhibitTargets(ir amconfig.InhibitRule, lset model.LabelSet) bool {
	if !amlabels.Matchers(ir.TargetMatchers).Matches(lset) {
		return false
	}
	for k, v := range ir.TargetMatch {
		if string(lset[model.LabelName(k)]) != v {
			return false
		}
	}
	for k, re := range ir.TargetMatchRE {
		if !re.MatchString(string(lset[model.LabelName(k)])) {
			return false
		}
	}
	return true
}

// Receivers returns the receivers' names, in config order.
func (n *Node) Receivers() []string {
	var out []string
	for _, rc := range n.cfg.Receivers {
		out = append(out, rc.Name)
	}
	return out
}

// Route is one route of the routing tree, for comparing configs (decision
// 78).
type Route struct {
	// Key names the route by its matchers and its parents', from the root:
	// "" for the root, then one "/"-separated segment per level.
	Key string
	// Parent is the parent's key; the root has none.
	Parent string
	Root   bool
	// Receiver is where the route sends alerts.
	Receiver string
	// Settings is everything else that decides what the route does, as
	// text to compare: options, continue, intervals.
	Settings string
}

// Label describes the route for people.
func (r Route) Label() string {
	if r.Root {
		return "the root route (to " + r.Receiver + ")"
	}
	return "route " + r.Key + " (to " + r.Receiver + ")"
}

// Routes lists every route, parents before children.
func (n *Node) Routes() []Route {
	var out []Route
	var walk func(r *dispatch.Route, parent string, root bool)
	walk = func(r *dispatch.Route, parent string, root bool) {
		key := ""
		if !root {
			key = parent + "/" + matchers(r)
		}
		var groupBy []string
		for l := range r.RouteOpts.GroupBy {
			groupBy = append(groupBy, string(l))
		}
		sort.Strings(groupBy)
		o := r.RouteOpts
		settings := fmt.Sprintf("receiver=%s group_by=%v all=%v wait=%s interval=%s repeat=%s continue=%v mute=%v active=%v",
			o.Receiver, groupBy, o.GroupByAll, o.GroupWait, o.GroupInterval, o.RepeatInterval, r.Continue, o.MuteTimeIntervals, o.ActiveTimeIntervals)
		out = append(out, Route{Key: key, Parent: parent, Root: root, Receiver: r.RouteOpts.Receiver, Settings: settings})
		for _, c := range r.Routes {
			walk(c, key, false)
		}
	}
	walk(n.root, "", true)
	return out
}

func matchers(r *dispatch.Route) string {
	ms := make([]string, len(r.Matchers))
	for i, m := range r.Matchers {
		ms[i] = m.String()
	}
	return strings.Join(ms, ",")
}

// PathKeys gives the keys of the routes in a routed event's route path
// (detail "route"), root first.
func PathKeys(path []any) []string {
	var out []string
	key := ""
	for i, step := range path {
		m, _ := step.(map[string]any)
		if i > 0 {
			var ms []string
			list, _ := m["matchers"].([]any)
			for _, x := range list {
				s, _ := x.(string)
				ms = append(ms, s)
			}
			key += "/" + strings.Join(ms, ",")
		}
		out = append(out, key)
	}
	return out
}

// ReceiverConfig is a receiver's config as text to compare, with secrets
// masked as Alertmanager masks them; "" for an unknown receiver.
func (n *Node) ReceiverConfig(name string) string {
	for _, rc := range n.cfg.Receivers {
		if rc.Name == name {
			return amconfig.Config{Receivers: []amconfig.Receiver{rc}}.String()
		}
	}
	return ""
}

// InhibitRules is the inhibit rules as text to compare.
func (n *Node) InhibitRules() string {
	return amconfig.Config{InhibitRules: n.cfg.InhibitRules}.String()
}
