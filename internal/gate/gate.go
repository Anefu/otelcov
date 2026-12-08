// Package gate is the PR gate (decisions 55, 77, 78): it runs a scenario on
// two checkouts of the stack's configs, the target branch's (base) and the
// change's (head), on the same recording, and lists what the change does to
// coverage. Every difference, every answer otelcov can't vouch for after the
// change, and every changed piece of config no recorded data reached needs a
// reviewer's acknowledgement before the gate passes. The result is an
// evidence report, with every input hashed, written as an in-toto statement.
package gate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Anefu/otelcov/internal/flowgraph"
	"github.com/Anefu/otelcov/internal/kit/lineage"
	"github.com/Anefu/otelcov/internal/kit/version"
	"github.com/Anefu/otelcov/internal/nodes/route"
	"github.com/Anefu/otelcov/internal/report"
	"github.com/Anefu/otelcov/internal/requirements"
	"github.com/Anefu/otelcov/internal/scenario"
)

// Options say what to compare.
type Options struct {
	// Base and Head are the two checkouts' root directories.
	Base, Head string
	// Scenarios are scenario files in the head checkout; each is run in both.
	Scenarios []string
	// PluginDir is where stage plugins are found (see scenario.Scenario).
	PluginDir string
	// Acks are the reviewers' acknowledgements.
	Acks []Ack
}

// Run compares the checkouts and returns the evidence.
func Run(ctx context.Context, o Options) (*Evidence, error) {
	head, err := filepath.Abs(o.Head)
	if err != nil {
		return nil, err
	}
	base, err := filepath.Abs(o.Base)
	if err != nil {
		return nil, err
	}
	ev := newEvidence(base, head)
	for _, path := range o.Scenarios {
		if err := ev.scenario(ctx, base, head, path, o.PluginDir); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	ev.acknowledge(o.Acks)
	ev.finish()
	return ev, nil
}

// side is one checkout's run of a scenario.
type side struct {
	path string // the scenario file
	s    *scenario.Scenario
	rep  *report.Report
	res  *scenario.Result
	reqs []requirements.Requirement
	// answers by requirement, pod and destination
	answers map[string]report.Entry
	events  map[string]lineage.Event
}

func key(e report.Entry) string { return e.Requirement + "|" + e.Pod + "|" + e.Destination }

func (ev *Evidence) scenario(ctx context.Context, baseRoot, headRoot, path, plugins string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(headRoot, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("isn't in the head checkout %s", headRoot)
	}
	h := &side{path: abs}
	if h.s, err = scenario.Load(abs, headRoot); err != nil {
		return err
	}
	h.s.PluginDir = plugins
	basePath := filepath.Join(baseRoot, rel)
	b := &side{path: basePath}
	if _, statErr := os.Stat(basePath); statErr != nil {
		return fmt.Errorf("the base checkout has no %s; a new scenario has no before to compare with", rel)
	}
	if b.s, err = scenario.Load(basePath, baseRoot); err != nil {
		return fmt.Errorf("base: %w", err)
	}
	// One recording and one evaluation time for both runs: the change's.
	b.s.Data.Snapshot, b.s.EvalTime, b.s.Name, b.s.PluginDir = h.s.Data.Snapshot, h.s.EvalTime, h.s.Name, plugins

	reqs, err := ev.requirements(h.s, b.s)
	if err != nil {
		return err
	}
	for _, sd := range []*side{b, h} {
		if sd.rep, sd.res, err = scenario.Answer(ctx, sd.s, reqs); err != nil {
			if sd == b {
				return fmt.Errorf("base: %w", err)
			}
			return err
		}
		sd.answers = map[string]report.Entry{}
		for _, e := range sd.rep.Summary {
			sd.answers[key(e)] = e
		}
		sd.events = map[string]lineage.Event{}
		for _, e := range sd.rep.Events {
			sd.events[e.ID] = e
		}
		name := "head"
		if sd == b {
			name = "base"
		}
		for _, p := range sd.rep.Problems {
			ev.Problems = append(ev.Problems, Problem{Side: name, Scenario: h.s.Name, Problem: p})
		}
		for _, p := range sd.rep.Otelcov.Plugins {
			if !hasPlugin(ev.Tool.Plugins, p) {
				ev.Tool.Plugins = append(ev.Tool.Plugins, p)
			}
		}
	}
	changes, err := diff(b.res.Topology, h.res.Topology, b.s.Config.Pods, h.s.Config.Pods)
	if err != nil {
		return err
	}
	ev.compare(h.s.Name, b, h, changes)
	ev.reached(h.s.Name, b, h, changes)
	return ev.hashInputs(b, h)
}

// requirements merges the checkouts' requirements: every requirement of
// either is checked in both runs (decision 78). One the change removes or
// edits is an item to acknowledge; the head's version of an edited one is
// checked.
func (ev *Evidence) requirements(head, base *scenario.Scenario) ([]requirements.Requirement, error) {
	hr, err := requirements.Load(head.Requirements)
	if err != nil {
		return nil, fmt.Errorf("requirements: %w", err)
	}
	br, err := requirements.Load(base.Requirements)
	if err != nil {
		return nil, fmt.Errorf("base requirements: %w", err)
	}
	inHead := map[string]requirements.Requirement{}
	for _, r := range hr {
		inHead[r.ID] = r
	}
	out := append([]requirements.Requirement(nil), hr...)
	seen := map[string]bool{}
	for _, r := range br {
		seen[r.ID] = true
		h, ok := inHead[r.ID]
		switch {
		case !ok:
			out = append(out, r)
			ev.add(Item{Kind: KindRequirement, Scenario: head.Name, Requirement: r.ID, Blocking: true,
				Summary: "requirement " + r.ID + " is removed by this change; both runs still check it"})
		case !sameJSON(h, r):
			ev.add(Item{Kind: KindRequirement, Scenario: head.Name, Requirement: r.ID, Blocking: true,
				Summary: "requirement " + r.ID + " is changed by this change; both runs check the new version"})
		}
	}
	for _, r := range hr {
		if !seen[r.ID] {
			ev.add(Item{Kind: KindInfo, Scenario: head.Name, Requirement: r.ID,
				Summary: "requirement " + r.ID + " is added by this change; both runs check it"})
		}
	}
	return out, nil
}

func hasPlugin(list []version.Plugin, p version.Plugin) bool {
	for _, q := range list {
		if sameJSON(q, p) {
			return true
		}
	}
	return false
}

func sameJSON(a, b any) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(ja) == string(jb)
}

// compare lists the differences between the runs' answers, and the
// unchanged answers the change leaves unproven.
func (ev *Evidence) compare(name string, b, h *side, changes []Change) {
	keys := map[string]bool{}
	for k := range b.answers {
		keys[k] = true
	}
	for k := range h.answers {
		keys[k] = true
	}
	for _, k := range sortedKeys(keys) {
		be, inBase := b.answers[k]
		he, inHead := h.answers[k]
		ref := he
		if !inHead {
			ref = be
		}
		item := Item{Scenario: name, Requirement: ref.Requirement, Pod: ref.Pod, Destination: ref.Destination}
		if inBase {
			item.Before = answer(b, be)
		}
		if inHead {
			item.After = answer(h, he)
		}
		if !inBase || !inHead || be.Status != he.Status || be.Receiver != he.Receiver || be.BrokenAt != he.BrokenAt {
			// Decision 77: a difference that rests on models or unverified
			// steps, before or after, is unproven.
			item.Kind, item.Blocking = KindDifference, true
			item.Unproven = append(restsOn(item.Before, "before"), restsOn(item.After, "after")...)
			item.Summary = fmt.Sprintf("%s %s: %s → %s", item.Requirement, item.Pod, item.Before.label(), item.After.label())
			ev.add(item)
			continue
		}
		// Unchanged: unproven only where the change reaches a step otelcov
		// models or can't model (decision 78). A step that gets the same
		// config and data in both runs does the same in both.
		reasons := reachedModels(b, h, be, he, changes)
		if len(reasons) == 0 {
			ev.Unchanged++
			continue
		}
		item.Kind, item.Blocking, item.Unproven = KindUnproven, true, reasons
		item.Summary = fmt.Sprintf("%s %s: %s, unchanged, but the change reaches steps otelcov can't vouch for", item.Requirement, item.Pod, item.After.label())
		ev.add(item)
	}
}

// answer is an entry as the evidence shows it.
func answer(sd *side, e report.Entry) *Answer {
	a := &Answer{Status: e.Status, Receiver: e.Receiver, BrokenAt: e.BrokenAt, ModelledBy: e.ModelledBy}
	for _, id := range e.UnverifiedBy {
		ev := sd.events[id]
		a.Unverified = append(a.Unverified, ev.Node+": "+ev.Reason)
	}
	for _, id := range e.SimulatedBy {
		ev := sd.events[id]
		a.Simulated = append(a.Simulated, fmt.Sprintf("%s=%v (%s)", ev.Attribute, ev.Value, ev.Node))
	}
	return a
}

// restsOn lists the models and unverified steps an answer rests on.
func restsOn(a *Answer, when string) []string {
	if a == nil {
		return nil
	}
	var out []string
	for _, n := range a.ModelledBy {
		out = append(out, when+": rests on "+n+", which otelcov models")
	}
	for _, s := range a.Simulated {
		out = append(out, when+": rests on the simulated "+s)
	}
	for _, u := range a.Unverified {
		out = append(out, when+": unverified at "+u)
	}
	return out
}

// reachedModels says which changes reach a modelled or unverified step an
// unchanged answer rests on, in either run: the change is at that step, or
// data flows from the change to it.
func reachedModels(b, h *side, be, he report.Entry, changes []Change) []string {
	steps := map[string]string{} // node -> how otelcov handles it
	for _, sd := range []struct {
		s *side
		e report.Entry
	}{{b, be}, {h, he}} {
		for _, n := range sd.e.ModelledBy {
			steps[n] = "which otelcov models (" + string(sd.s.res.Log.Stage(n).Fidelity) + ")"
		}
		for _, id := range sd.e.SimulatedBy {
			steps[sd.s.events[id].Node] = "which otelcov simulates"
		}
		for _, id := range sd.e.UnverifiedBy {
			steps[sd.s.events[id].Node] = "which otelcov can't model"
		}
	}
	var out []string
	for _, step := range sortedKeys(steps) {
		for _, c := range changes {
			if c.Outside {
				continue
			}
			if reaches(&b.res.Flow, c, step) || reaches(&h.res.Flow, c, step) {
				out = append(out, fmt.Sprintf("%s (%s) is at or before %s, %s", c.Where(), c.What, step, steps[step]))
			}
		}
	}
	return out
}

// reaches reports whether data at a change can flow to a step.
func reaches(g *flowgraph.Graph, c Change, step string) bool {
	if c.Collector == "" {
		return g.Reaches(c.Node, step)
	}
	for _, n := range g.Nodes {
		if n.Group == c.Collector && g.Reaches(n.ID, step) {
			return true
		}
	}
	return false
}

// reached lists the changes no recorded data reached, in the run that has
// them: decision 77 counts them unproven. Changes outside what otelcov
// checks are listed for information.
func (ev *Evidence) reached(name string, b, h *side, changes []Change) {
	for _, c := range changes {
		item := Item{Scenario: name, Component: c.Where(), Change: c.What}
		if c.Outside {
			item.Kind, item.Summary = KindInfo, c.Where()+": "+c.What
			ev.add(item)
			continue
		}
		sd := h
		if c.Side == "base" {
			sd = b
		}
		if hit(sd, c) {
			continue
		}
		item.Kind, item.Blocking = KindUnreached, true
		item.Summary = fmt.Sprintf("%s: %s, but no recorded data reached it", c.Where(), c.What)
		ev.add(item)
	}
}

// hit reports whether recorded data reached a changed component in a run.
func hit(sd *side, c Change) bool {
	log := sd.res.Log
	switch {
	case c.Collector != "":
		for _, n := range sd.res.Flow.Nodes {
			if n.Group == c.Collector && log.Entered(n.ID) > 0 {
				return true
			}
		}
		return false
	case c.Node == route.Name:
		for _, e := range sd.rep.Events {
			if e.Node != route.Name || (e.Action != lineage.Routed && e.Action != lineage.Dropped) {
				continue
			}
			path, _ := e.Detail["route"].([]any)
			switch {
			case c.Route != nil:
				// The alert reached the route's parent, so it was matched
				// against the route.
				for _, k := range route.PathKeys(path) {
					if c.Route.Root || k == c.Route.Parent {
						return true
					}
				}
			case c.Receiver != "":
				if e.Detail["receiver"] == c.Receiver {
					return true
				}
			default:
				return true
			}
		}
		return false
	case strings.HasPrefix(c.Node, "rule/") || strings.HasPrefix(c.Node, "alert/"):
		for _, e := range sd.rep.Events {
			if e.Node == c.Node {
				return true
			}
		}
		return false
	}
	return log.Entered(c.Node) > 0
}

// hashInputs records every file the runs read, with its digest.
func (ev *Evidence) hashInputs(b, h *side) error {
	for _, sd := range []struct {
		s    *side
		name string
		root string
	}{{b, "base", ev.Base.Root}, {h, "head", ev.Head.Root}} {
		files := map[string]string{
			sd.s.path:              "scenario",
			sd.s.s.Requirements:    "requirements",
			sd.s.s.Config.Pods:     "pods",
			sd.s.s.Config.Topology: "topology",
		}
		topo := sd.s.res.Topology
		for _, n := range sortedKeys(topo.Collectors) {
			files[topo.Collectors[n].Config] = "collector_config"
		}
		for _, n := range sortedKeys(topo.Backends) {
			files[topo.Backends[n].Config] = "backend_config"
			if rc := topo.Backends[n].RuntimeConfig; rc != "" {
				files[rc] = "backend_runtime_config"
			}
		}
		for _, n := range sortedKeys(topo.Consumers) {
			c := topo.Consumers[n]
			for _, p := range c.Paths {
				files[p] = "rules"
			}
			if c.Config != "" {
				files[c.Config] = "alertmanager_config"
			}
		}
		for _, p := range sortedKeys(files) {
			if err := ev.input(sd.name, sd.root, files[p], p); err != nil {
				return err
			}
		}
		for _, p := range sd.s.res.Plugins {
			if err := ev.input(sd.name, sd.root, "plugin", p.Path); err != nil {
				return err
			}
		}
	}
	// The data both runs read: the change's.
	snap := h.res.Snapshot
	if err := ev.input("both", ev.Head.Root, "snapshot", h.s.Data.Snapshot); err != nil {
		return err
	}
	if err := ev.input("both", ev.Head.Root, "snapshot_pods", snap.Pods); err != nil {
		return err
	}
	for _, r := range snap.Recordings {
		if err := ev.input("both", ev.Head.Root, "recording", r.File); err != nil {
			return err
		}
	}
	return nil
}

// input adds a file and its digest once per side.
func (ev *Evidence) input(sideName, root, role, path string) error {
	if path == "" {
		return nil
	}
	rel := relTo(root, path)
	for _, in := range ev.Inputs {
		if in.Side == sideName && in.Path == rel {
			return nil
		}
	}
	sum, err := fileSHA256(path)
	if err != nil {
		return err
	}
	ev.Inputs = append(ev.Inputs, Input{Side: sideName, Role: role, Path: rel, Digest: map[string]string{"sha256": sum}})
	return nil
}

// relTo is path relative to root with forward slashes, or absolute when it
// lies outside root.
func relTo(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

// itemID is a stable ID for an item: the same finding on a rerun of the
// same change gets the same ID, so an acknowledgement still applies; a
// different finding gets another.
func itemID(it Item) string {
	parts := []string{it.Kind, it.Scenario, it.Requirement, it.Pod, it.Destination, it.Component, it.Change}
	for _, a := range []*Answer{it.Before, it.After} {
		if a == nil {
			parts = append(parts, "-")
			continue
		}
		parts = append(parts, a.Status, a.Receiver, a.BrokenAt)
	}
	sort.Strings(it.Unproven)
	parts = append(parts, it.Unproven...)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "i" + hex.EncodeToString(sum[:])[:10]
}

func sortedKeys[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
