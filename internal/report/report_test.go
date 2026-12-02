package report

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/Anefu/otelcov/internal/kit/lineage"
	"github.com/Anefu/otelcov/internal/requirements"
)

func req() requirements.Requirement {
	return requirements.Requirement{
		ID:       "watched",
		Subjects: requirements.Subjects{Kind: requirements.KindPod, Namespace: "ns", Container: "app"},
		Signal:   requirements.Signal{Metrics: []string{"m"}},
		Reaches:  []requirements.Destination{{Alert: "A", Receivers: []string{"pager"}}},
	}
}

func pods(names ...string) []corev1.Pod {
	var out []corev1.Pod
	for _, n := range names {
		out = append(out, corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "ns"}})
	}
	return out
}

// chain builds the log of one pod's signal reaching alert a1, with extra
// events for the route stage.
func chain(t *testing.T, routeEvents ...lineage.Event) *lineage.Log {
	t.Helper()
	log := lineage.NewLog()
	for _, s := range []lineage.Signal{
		{ID: "s1", Node: "source/otlp-replay", Kind: "otlp_metric", Name: "m"},
		{ID: "p1", Node: "backend/mimir", Kind: "series", From: []lineage.SignalID{"s1"}, Labels: map[string]string{"__name__": "m"}},
		{ID: "a1", Node: "alert/A", Kind: "alert", From: []lineage.SignalID{"p1"}},
	} {
		if err := log.AddSignal(s); err != nil {
			t.Fatal(err)
		}
	}
	log.Record(
		lineage.Event{Node: "source/sdk-env", Signal: "s1", Action: lineage.Attributed, Detail: map[string]any{"pod": "ns/p", "container": "app"}},
		lineage.Event{Node: "collector/k8sattributes", Signal: "s1", Attribute: "k8s.pod.start_time", Action: lineage.Unverified, Reason: "not modeled"},
		lineage.Event{Node: "alert/A", Signal: "a1", Action: lineage.Derived, From: []lineage.SignalID{"p1"}, Detail: map[string]any{"expr": "m"}},
	)
	log.Record(routeEvents...)
	return log
}

func routed(receiver string) lineage.Event {
	return lineage.Event{Node: "alertmanager/route", Signal: "a1", Action: lineage.Routed,
		Detail: map[string]any{"receiver": receiver, "route": []any{map[string]any{"receiver": receiver, "matchers": []any{}}}}}
}

func TestStatuses(t *testing.T) {
	t.Run("covered, irrelevant unverified attribute ignored", func(t *testing.T) {
		r := Build("x", "", chain(t, routed("pager")), []requirements.Requirement{req()}, pods("p"))
		if e := r.Summary[0]; e.Status != Covered || e.Receiver != "pager" || len(e.Path) != 3 {
			t.Errorf("%+v", e)
		}
	})
	t.Run("routed elsewhere", func(t *testing.T) {
		r := Build("x", "", chain(t, routed("email")), []requirements.Requirement{req()}, pods("p"))
		e := r.Summary[0]
		if e.Status != NotCovered || e.BrokenAt != "alertmanager/route" {
			t.Errorf("%+v", e)
		}
		if len(r.Diagnosis) != 1 || !strings.Contains(r.Diagnosis[0].Explanation, "sends it to `email`, not `pager`") {
			t.Errorf("%+v", r.Diagnosis)
		}
	})
	t.Run("uncertain route", func(t *testing.T) {
		r := Build("x", "", chain(t, routed("pager"), lineage.Event{
			Node: "alertmanager/route", Signal: "a1", Action: lineage.Unverified, Reason: "muted at weekends",
		}), []requirements.Requirement{req()}, pods("p"))
		if e := r.Summary[0]; e.Status != Unverified || len(e.UnverifiedBy) != 1 {
			t.Errorf("%+v", e)
		}
	})
	t.Run("no telemetry from the pod", func(t *testing.T) {
		r := Build("x", "", chain(t, routed("pager")), []requirements.Requirement{req()}, pods("other"))
		if e := r.Summary[0]; e.Status != Unverified || e.BrokenAt != "source/otlp-replay" || !strings.Contains(e.Reason, "app container") {
			t.Errorf("%+v", e)
		}
	})
}

func withReaches(r requirements.Requirement, d ...requirements.Destination) requirements.Requirement {
	r.Reaches = d
	return r
}

// Format A destinations (decision 57).
func TestDestinations(t *testing.T) {
	build := func(r requirements.Requirement, pod corev1.Pod, route ...lineage.Event) *Report {
		return Build("x", "", chain(t, route...), []requirements.Requirement{r}, []corev1.Pod{pod})
	}
	pod := pods("p")[0]

	t.Run("every receiver must be reached", func(t *testing.T) {
		r := build(withReaches(req(), requirements.Destination{Alert: "A", Receivers: []string{"pager", "email"}}), pod, routed("pager"))
		if e := r.Summary[0]; e.Status != NotCovered || e.Destination != "alert A → email" || e.BrokenAt != "alertmanager/route" {
			t.Errorf("%+v", e)
		}
	})
	t.Run("no receivers means any", func(t *testing.T) {
		r := build(withReaches(req(), requirements.Destination{Alert: "A"}), pod, routed("email"))
		if e := r.Summary[0]; e.Status != Covered || e.Receiver != "email" || e.Destination != "" {
			t.Errorf("%+v", e)
		}
	})
	t.Run("receiver templated from a pod label", func(t *testing.T) {
		labeled := pod
		labeled.Labels = map[string]string{"team": "search"}
		tmpl := withReaches(req(), requirements.Destination{Alert: "A", Receivers: []string{"{{ subject.labels.team }}-pager"}})
		if e := build(tmpl, labeled, routed("search-pager")).Summary[0]; e.Status != Covered {
			t.Errorf("%+v", e)
		}
		if e := build(tmpl, pod, routed("search-pager")).Summary[0]; e.Status != Unverified || !strings.Contains(e.Reason, "needs pod label `team`") {
			t.Errorf("a pod without the label can't be checked: %+v", e)
		}
	})
	t.Run("the alert must carry the required labels", func(t *testing.T) {
		r := build(withReaches(req(), requirements.Destination{Alert: "A", Receivers: []string{"pager"}, Labels: []string{"k8s_pod_name"}}), pod, routed("pager"))
		e := r.Summary[0]
		if e.Status != NotCovered || e.BrokenAt != "alert/A" || e.Receiver != "pager" {
			t.Errorf("%+v", e)
		}
		if len(r.Diagnosis) != 1 || !strings.Contains(r.Diagnosis[0].Explanation, "has no `k8s_pod_name` label") || r.Diagnosis[0].RootCause == "" {
			t.Errorf("%+v", r.Diagnosis)
		}
	})
	t.Run("unsupported destinations are unverified, after what fails", func(t *testing.T) {
		r := withReaches(req(),
			requirements.Destination{Alert: "A", Receivers: []string{"pager"}},
			requirements.Destination{Dashboard: &requirements.Dashboard{UID: "d", Panel: "p"}})
		e := build(r, pod, routed("pager")).Summary[0]
		if e.Status != Unverified || e.Reason != "dashboard destinations aren't supported yet" || !strings.HasPrefix(e.Destination, "dashboard d") {
			t.Errorf("%+v", e)
		}
		// A destination that isn't covered wins over one that can't be checked.
		e = build(r, pod, routed("email")).Summary[0]
		if e.Status != NotCovered {
			t.Errorf("%+v", e)
		}
		r = req()
		r.MustNotReach = []requirements.Destination{{Backend: "mimir"}}
		if e := build(r, pod, routed("pager")).Summary[0]; e.Status != Unverified || e.Reason != "must_not_reach isn't supported yet" {
			t.Errorf("%+v", e)
		}
	})
	t.Run("other subject kinds are reported, not checked", func(t *testing.T) {
		r := req()
		r.Subjects = requirements.Subjects{Kind: requirements.KindNode}
		rep := build(r, pod, routed("pager"))
		if len(rep.Summary) != 0 || len(rep.Problems) != 1 || !strings.Contains(rep.Problems[0].Message, "kind node aren't supported yet") {
			t.Errorf("summary %+v, problems %+v", rep.Summary, rep.Problems)
		}
	})
	t.Run("any of the metrics counts", func(t *testing.T) {
		r := req()
		r.Signal.Metrics = []string{"other", "m"}
		if e := build(r, pod, routed("pager")).Summary[0]; e.Status != Covered {
			t.Errorf("%+v", e)
		}
	})
}

// A series reaching the alert under another name for its metric: the
// diagnosis goes from the selector to Mimir's translation to the processor
// that removed the metric's unit.
func TestRenamedMetricDiagnosis(t *testing.T) {
	log := lineage.NewLog()
	for _, s := range []lineage.Signal{
		{ID: "s1", Node: "source/otlp-replay", Kind: "otlp_metric", Name: "m"},
		{ID: "p1", Node: "backend/mimir", Kind: "series", From: []lineage.SignalID{"s1"}, Labels: map[string]string{"__name__": "m"}},
	} {
		if err := log.AddSignal(s); err != nil {
			t.Fatal(err)
		}
	}
	ids := log.Record(
		lineage.Event{Node: "source/sdk-env", Signal: "s1", Action: lineage.Attributed, Detail: map[string]any{"pod": "ns/p", "container": "app"}},
		lineage.Event{Node: "gateway/transform/units", Signal: "s1", Attribute: "metric.unit", Action: lineage.Set, Value: "",
			Reason: "set by metric statement `set(metric.unit, \"\")`", Detail: map[string]any{"level": "metric", "was": "By"}},
		lineage.Event{Node: "backend/mimir", Signal: "p1", Action: lineage.Derived, From: []lineage.SignalID{"s1"},
			Detail: map[string]any{"metric": map[string]any{"from": "m", "to": "m"}}},
		lineage.Event{Node: "alert/A", Signal: "p1", Attribute: "__name__", Action: lineage.Dropped,
			Detail: map[string]any{
				"requires":    map[string]any{"label": "__name__", "matcher": `__name__="m_bytes"`, "clause": "selector"},
				"metric_name": map[string]any{"want": "m_bytes", "got": "m", "want_suffix": "bytes", "got_suffix": ""},
			}},
	)
	r := Build("x", "", log, []requirements.Requirement{req()}, pods("p"))
	if e := r.Summary[0]; e.Status != NotCovered || e.BrokenAt != "alert/A" {
		t.Fatalf("%+v", e)
	}
	d := r.Diagnosis[0]
	if strings.Join(d.Chain, ",") != ids[3]+","+ids[2]+","+ids[1] || d.RootCause != ids[1] {
		t.Errorf("chain %v, root %s", d.Chain, d.RootCause)
	}
	for _, want := range []string{
		"Alert `A` selects metric `m_bytes`, but this pod's series is named `m`",
		"Mimir keeps the OpenTelemetry name `m`.",
		"Before that, `gateway/transform/units` removed its unit (`By`): set by metric statement",
	} {
		if !strings.Contains(d.Explanation, want) {
			t.Errorf("explanation lacks %q: %s", want, d.Explanation)
		}
	}
	if len(d.Hints) != 2 || d.Hints[0] != "Keep the metric's unit `By` in `gateway/transform/units`." || d.Hints[1] != "Or select `m` in alert `A`." {
		t.Errorf("hints = %q", d.Hints)
	}
}

// Through a remote-write exporter, the exporter named the series, and its
// add_metric_suffixes is the setting to check (decision 75).
func TestRenamedMetricRemoteWrite(t *testing.T) {
	log := lineage.NewLog()
	for _, s := range []lineage.Signal{
		{ID: "s1", Node: "source/otlp-replay", Kind: "otlp_metric", Name: "m"},
		{ID: "c1", Node: "gateway/prometheusremotewrite", Kind: "series", From: []lineage.SignalID{"s1"}, Labels: map[string]string{"__name__": "m"}},
		{ID: "p1", Node: "backend/mimir", Kind: "series", From: []lineage.SignalID{"c1"}, Labels: map[string]string{"__name__": "m"}},
	} {
		if err := log.AddSignal(s); err != nil {
			t.Fatal(err)
		}
	}
	ids := log.Record(
		lineage.Event{Node: "source/sdk-env", Signal: "s1", Action: lineage.Attributed, Detail: map[string]any{"pod": "ns/p", "container": "app"}},
		lineage.Event{Node: "gateway/prometheusremotewrite", Signal: "c1", Action: lineage.Derived, From: []lineage.SignalID{"s1"},
			Detail: map[string]any{"exporter": "prometheusremotewrite", "metric": map[string]any{"from": "m", "to": "m"}, "resource_to_telemetry_conversion": true}},
		lineage.Event{Node: "backend/mimir", Signal: "p1", Action: lineage.Derived, From: []lineage.SignalID{"c1"}, Detail: map[string]any{"remote_write": true}},
		lineage.Event{Node: "alert/A", Signal: "p1", Attribute: "__name__", Action: lineage.Dropped,
			Detail: map[string]any{
				"requires":    map[string]any{"label": "__name__", "matcher": `__name__="m_bytes"`, "clause": "selector"},
				"metric_name": map[string]any{"want": "m_bytes", "got": "m", "want_suffix": "bytes", "got_suffix": ""},
			}},
	)
	r := Build("x", "", log, []requirements.Requirement{req()}, pods("p"))
	d := r.Diagnosis[0]
	if strings.Join(d.Chain, ",") != ids[3]+","+ids[1] || d.RootCause != ids[1] {
		t.Errorf("chain %v, root %s", d.Chain, d.RootCause)
	}
	if want := "The remote-write exporter `gateway/prometheusremotewrite` keeps the OpenTelemetry name `m`."; !strings.Contains(d.Explanation, want) {
		t.Errorf("explanation lacks %q: %s", want, d.Explanation)
	}
	if len(d.Hints) != 2 || !strings.HasPrefix(d.Hints[0], "`gateway/prometheusremotewrite` adds unit and type suffixes such as `_bytes` only when `add_metric_suffixes` is on (the default)") {
		t.Errorf("hints = %q", d.Hints)
	}
}

// When k8sattributes found no pod, the hint is about the association, not
// the container.
func TestAssociationHints(t *testing.T) {
	chk := check{container: "app"}
	for name, tc := range map[string]struct {
		detail map[string]any
		want   string
	}{
		"other node": {map[string]any{"association": "filtered", "filter": "node", "pod_node": "kind-worker", "watched_node": "kind-worker2"},
			"to the collector on its own node, `kind-worker`"},
		"other filter": {map[string]any{"association": "filtered", "filter": "labels"}, "Make the `filter` of `agent/k8sattributes` include this pod"},
		"ignored":      {map[string]any{"association": "ignored"}, "Stop `agent/k8sattributes` ignoring this pod"},
		"no match":     {map[string]any{"association": "no_match"}, "what the `pod_association` rules of `agent/k8sattributes` look pods up by"},
		"container":    {nil, "Set `k8s.container.name=app` in `OTEL_RESOURCE_ATTRIBUTES`"},
	} {
		root := lineage.Event{Node: "agent/k8sattributes", Attribute: "k8s.container.name", Action: lineage.Skipped, Detail: tc.detail}
		if got := hints(chk, "k8s.container.name", root, `k8s_container_name="app"`, "rule `r`"); len(got) == 0 || !strings.Contains(got[0], tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// mustAdd registers signals or fails the test.
func mustAdd(t *testing.T, log *lineage.Log, signals ...lineage.Signal) {
	t.Helper()
	for _, s := range signals {
		if err := log.AddSignal(s); err != nil {
			t.Fatal(err)
		}
	}
}

var (
	batch    = lineage.Stage{Fidelity: lineage.Approximation, Note: "passes data through"}
	untested = lineage.Stage{Fidelity: lineage.Reimplementation}
	tested   = lineage.Stage{Fidelity: lineage.Reimplementation, Conformance: true}
)

// Positive answers depend on every stage the path crosses (decision 67).
func TestCoveredFidelity(t *testing.T) {
	// reach builds a covered path s1 → [c1 →] p1 → a1; between runs after the
	// source signal is recorded. With copy, the path goes through c1, which
	// branches off s1 at the point between returns.
	reach := func(between func(*lineage.Log), copy bool) *Report {
		log := lineage.NewLog()
		mustAdd(t, log, lineage.Signal{ID: "s1", Node: "source/otlp-replay", Kind: "otlp_metric", Name: "m"})
		log.Record(lineage.Event{Node: "source/sdk-env", Signal: "s1", Action: lineage.Attributed, Detail: map[string]any{"pod": "ns/p", "container": "app"}})
		parent := lineage.SignalID("s1")
		if copy {
			fork := log.Mark()
			between(log)
			mustAdd(t, log, lineage.Signal{ID: "c1", Node: "topology", Kind: "otlp_metric", From: []lineage.SignalID{"s1"}})
			log.Branched([]lineage.SignalID{"c1"}, fork)
			parent = "c1"
		} else {
			between(log)
		}
		mustAdd(t, log,
			lineage.Signal{ID: "p1", Node: "backend/mimir", Kind: "series", From: []lineage.SignalID{parent}, Labels: map[string]string{"__name__": "m"}},
			lineage.Signal{ID: "a1", Node: "alert/A", Kind: "alert", From: []lineage.SignalID{"p1"}})
		log.Record(
			lineage.Event{Node: "alert/A", Signal: "a1", Action: lineage.Derived, From: []lineage.SignalID{"p1"}, Detail: map[string]any{"expr": "m"}},
			routed("pager"))
		return Build("x", "", log, []requirements.Requirement{req()}, pods("p"))
	}
	t.Run("through an approximation", func(t *testing.T) {
		r := reach(func(log *lineage.Log) {
			log.SetStage("collector/batch", batch)
			log.Cross("collector/batch", []lineage.SignalID{"s1"})
		}, false)
		e := r.Summary[0]
		if e.Status != CoveredModelled || strings.Join(e.ModelledBy, ",") != "collector/batch" {
			t.Errorf("%+v", e)
		}
		if r.Stages["collector/batch"] != batch {
			t.Errorf("stages = %+v", r.Stages)
		}
	})
	t.Run("through real and tested stages", func(t *testing.T) {
		e := reach(func(log *lineage.Log) {
			log.SetStage("collector/k8sattributes", tested)
			log.Cross("collector/k8sattributes", []lineage.SignalID{"s1"})
			log.Cross("collector/transform", []lineage.SignalID{"s1"})
		}, false).Summary[0]
		if e.Status != Covered || len(e.ModelledBy) != 0 {
			t.Errorf("%+v", e)
		}
	})
	t.Run("a stage on another branch isn't on the path", func(t *testing.T) {
		// s1 goes on through batch on the first branch; the copy that takes
		// the path branched off before.
		e := reach(func(log *lineage.Log) {
			log.SetStage("gateway/batch", batch)
			log.Cross("gateway/batch", []lineage.SignalID{"s1"})
			log.Record(lineage.Event{Node: "gateway/thing", Signal: "s1", Action: lineage.Unverified, Reason: "on the other branch"})
		}, true).Summary[0]
		if e.Status != Covered || strings.Join(stringsOf(e.Path), ",") != "s1,c1,p1,a1" {
			t.Errorf("%+v", e)
		}
	})
	t.Run("the stage that made the series", func(t *testing.T) {
		e := reach(func(log *lineage.Log) {
			log.SetStage("backend/mimir", untested)
			log.Cross("backend/mimir", []lineage.SignalID{"s1"})
		}, false).Summary[0]
		if e.Status != CoveredModelled || strings.Join(e.ModelledBy, ",") != "backend/mimir" {
			t.Errorf("%+v", e)
		}
	})
}

func stringsOf(ids []lineage.SignalID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = string(id)
	}
	return out
}

// Negative answers depend on unmodelled stages before the break and on the
// diagnosis' chain (decision 70).
func TestNotCoveredFidelity(t *testing.T) {
	// drop builds a pod's series dropped by rule R for lacking label team,
	// which transform didn't set and Mimir didn't promote. extra events on
	// the recorded signal come after transform's; setup runs before the
	// series is made.
	drop := func(setup func(*lineage.Log), extra ...lineage.Event) *Report {
		log := lineage.NewLog()
		mustAdd(t, log, lineage.Signal{ID: "s1", Node: "source/otlp-replay", Kind: "otlp_metric", Name: "m"})
		log.Record(
			lineage.Event{Node: "source/sdk-env", Signal: "s1", Action: lineage.Attributed, Detail: map[string]any{"pod": "ns/p", "container": "app"}},
			lineage.Event{Node: "collector/k8sattributes", Signal: "s1", Attribute: "k8s.pod.start_time", Action: lineage.Unverified, Reason: "not modeled"},
			lineage.Event{Node: "collector/transform", Signal: "s1", Attribute: "team", Action: lineage.Skipped, Reason: "its condition didn't hold"},
		)
		log.Record(extra...)
		if setup != nil {
			setup(log)
		}
		mustAdd(t, log, lineage.Signal{ID: "p1", Node: "backend/mimir", Kind: "series", From: []lineage.SignalID{"s1"}, Labels: map[string]string{"__name__": "m"}})
		log.Record(lineage.Event{Node: "backend/mimir", Signal: "p1", Attribute: "team", Action: lineage.Skipped, Reason: "absent on the input resource"})
		log.Record(lineage.Event{Node: "rule/R", Signal: "p1", Attribute: "team", Action: lineage.Dropped, Reason: "no team label",
			Detail: map[string]any{"requires": map[string]any{"label": "team", "matcher": `team="x"`, "clause": "selector"}}})
		return Build("x", "", log, []requirements.Requirement{req()}, pods("p"))
	}
	t.Run("on real stages", func(t *testing.T) {
		r := drop(nil)
		if e := r.Summary[0]; e.Status != NotCovered || e.BrokenAt != "rule/R" || len(e.UnverifiedBy) != 0 {
			t.Errorf("an unverified attribute the drop doesn't depend on counts: %+v", e)
		}
		if len(r.Diagnosis) != 1 || !strings.Contains(r.Diagnosis[0].Explanation, "`collector/transform` didn't set") {
			t.Errorf("%+v", r.Diagnosis)
		}
	})
	t.Run("on a series the Mimir model made", func(t *testing.T) {
		r := drop(func(log *lineage.Log) { log.SetStage("backend/mimir", untested) })
		if e := r.Summary[0]; e.Status != NotCoveredModelled || strings.Join(e.ModelledBy, ",") != "backend/mimir" {
			t.Errorf("%+v", e)
		}
		if _, ok := r.Stages["backend/mimir"]; !ok {
			t.Errorf("stages = %+v", r.Stages)
		}
	})
	t.Run("an approximation before the break doesn't count", func(t *testing.T) {
		e := drop(func(log *lineage.Log) {
			log.SetStage("collector/batch", batch)
			log.Cross("collector/batch", []lineage.SignalID{"s1"})
		}).Summary[0]
		if e.Status != NotCovered {
			t.Errorf("%+v", e)
		}
	})
	t.Run("after an unmodelled stage", func(t *testing.T) {
		r := drop(nil, lineage.Event{Node: "collector/unknown", Signal: "s1", Action: lineage.Unverified, Reason: "processor type unknown isn't modeled yet"})
		e := r.Summary[0]
		if e.Status != Unverified || e.BrokenAt != "rule/R" || len(e.UnverifiedBy) != 1 {
			t.Errorf("%+v", e)
		}
		if len(r.Diagnosis) != 1 || !strings.HasSuffix(r.Diagnosis[0].Explanation, "otelcov can't model might change this, so the answer is unverified.") {
			t.Errorf("the diagnosis still says where it breaks, and why that's unverified: %+v", r.Diagnosis)
		}
	})
	t.Run("with the blamed attribute unverified", func(t *testing.T) {
		e := drop(nil, lineage.Event{Node: "collector/k8sattributes", Signal: "s1", Attribute: "team", Action: lineage.Unverified, Reason: "from a Deployment"}).Summary[0]
		if e.Status != Unverified || len(e.UnverifiedBy) != 1 {
			t.Errorf("%+v", e)
		}
	})
	t.Run("on a simulated change", func(t *testing.T) {
		e := drop(nil, lineage.Event{Node: "source/sdk-env", Signal: "s1", Attribute: "team", Action: lineage.Removed, Simulated: true, Reason: "the change removes it"}).Summary[0]
		if e.Status != NotCoveredModelled || len(e.SimulatedBy) != 1 || len(e.ModelledBy) != 0 {
			t.Errorf("%+v", e)
		}
	})
}
