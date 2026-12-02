// Package report turns a run's lineage into answers: for each requirement and
// pod, is there a path from the pod's signal to the alert and receiver, and if
// not, where does it break and why.
package report

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"
	corev1 "k8s.io/api/core/v1"

	"github.com/Anefu/otelcov/internal/kit/kube"
	"github.com/Anefu/otelcov/internal/kit/lineage"
	"github.com/Anefu/otelcov/internal/kit/version"
	"github.com/Anefu/otelcov/internal/nodes/alerts"
	"github.com/Anefu/otelcov/internal/nodes/mimir"
	"github.com/Anefu/otelcov/internal/nodes/route"
	"github.com/Anefu/otelcov/internal/nodes/sdkenv"
	"github.com/Anefu/otelcov/internal/nodes/source"
	"github.com/Anefu/otelcov/internal/promqlx"
	"github.com/Anefu/otelcov/internal/requirements"
	"github.com/Anefu/otelcov/internal/topology"
)

// Statuses. An answer is only as good as the stages it depends on
// (decisions 67, 68 and 70): one that depends on otelcov's models rather than
// the components' own behavior (an approximation, a reimplementation without
// conformance tests, an sdk-env simulation) is "modelled", and one that
// depends on a stage otelcov can't model is unverified.
const (
	Covered            = "covered"
	CoveredModelled    = "covered_modelled"
	NotCovered         = "not_covered"
	NotCoveredModelled = "not_covered_modelled"
	Unverified         = "unverified"
)

// Entry is the answer for one requirement and pod.
type Entry struct {
	Requirement string             `json:"requirement"`
	Pod         string             `json:"pod"`
	Status      string             `json:"status"`
	Path        []lineage.SignalID `json:"path"`
	Receiver    string             `json:"receiver,omitempty"`
	BrokenAt    string             `json:"broken_at,omitempty"`
	// ModelledBy lists the modelled stages the answer depends on (see the
	// report's stages).
	ModelledBy []string `json:"modelled_by,omitempty"`
	// SimulatedBy lists the simulated events the answer depends on.
	SimulatedBy []string `json:"simulated_by,omitempty"`
	// UnverifiedBy lists the unverified events that make the answer
	// unverified.
	UnverifiedBy []string `json:"unverified_by,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	// Destination names the alert and receiver (or other destination) the
	// status is about, when the requirement has several.
	Destination string `json:"destination,omitempty"`
}

// Diagnosis explains one break, from where it happened back to its root cause.
type Diagnosis struct {
	Requirement  string   `json:"requirement"`
	Pod          string   `json:"pod"`
	MissingLabel string   `json:"missing_label,omitempty"`
	Chain        []string `json:"chain"`
	RootCause    string   `json:"root_cause"`
	Explanation  string   `json:"explanation"`
	Hints        []string `json:"hints,omitempty"`
}

// Report is the result of a run.
type Report struct {
	// Otelcov is the otelcov that wrote the report and the collector release
	// it models. Golden reports leave it out.
	Otelcov   *version.Info                       `json:"otelcov,omitempty"`
	Scenario  string                              `json:"scenario"`
	EvalTime  string                              `json:"eval_time"`
	Summary   []Entry                             `json:"summary"`
	Diagnosis []Diagnosis                         `json:"diagnosis"`
	Signals   map[lineage.SignalID]lineage.Signal `json:"signals"`
	Events    []lineage.Event                     `json:"events"`
	// Problems lists non-fatal problems found in the inputs: topology
	// validation, pod fields otelcov doesn't know.
	Problems []topology.Problem `json:"problems,omitempty"`
	// Stages describes the modelled stages answers depend on.
	Stages map[string]lineage.Stage `json:"stages,omitempty"`
}

// Modelled reports whether a status rests on otelcov's models.
func Modelled(status string) bool { return status == CoveredModelled || status == NotCoveredModelled }

// Failed reports whether a status says a requirement isn't met.
func Failed(status string) bool { return status == NotCovered || status == NotCoveredModelled }

// Build answers the requirements from a run's lineage. pods are the pods of
// the config under test.
func Build(scenario, evalTime string, log *lineage.Log, reqs []requirements.Requirement, pods []corev1.Pod) *Report {
	ix := newIndex(log)
	v := version.Get()
	r := &Report{
		Otelcov:  &v,
		Scenario: scenario, EvalTime: evalTime,
		Summary: []Entry{}, Diagnosis: []Diagnosis{},
		Signals: map[lineage.SignalID]lineage.Signal{}, Events: log.Events(),
	}
	for _, s := range log.Signals() {
		r.Signals[s.ID] = s
	}
	for _, req := range reqs {
		if req.Subjects.Kind != requirements.KindPod {
			r.Problems = append(r.Problems, topology.Problem{Severity: topology.Unverified, Where: "requirement " + req.ID,
				Message: fmt.Sprintf("subjects of kind %s aren't supported yet, so nothing was checked", req.Subjects.Kind)})
			continue
		}
		for _, pod := range req.Pods(pods) {
			entry, diag := ix.answerRequirement(req, pod)
			r.Summary = append(r.Summary, entry)
			if diag != nil {
				r.Diagnosis = append(r.Diagnosis, *diag)
			}
			for _, node := range entry.ModelledBy {
				if r.Stages == nil {
					r.Stages = map[string]lineage.Stage{}
				}
				r.Stages[node] = log.Stage(node)
			}
		}
	}
	return r
}

// check is one thing a pod's signal must do: reach an alert that is routed
// to a receiver ("" for any) and carries some labels.
type check struct {
	requirement string
	metrics     []string
	container   string
	alert       string
	receiver    string
	labels      []string
}

// answerRequirement checks every destination of a pod requirement and
// returns the answer that matters most: the first not covered, else the first
// not covered by otelcov's models, else the first unverified, else the first
// covered by otelcov's models, else covered.
func (ix *index) answerRequirement(req requirements.Requirement, pod *corev1.Pod) (Entry, *Diagnosis) {
	base := Entry{Requirement: req.ID, Pod: kube.Ref(pod), Path: []lineage.SignalID{}}
	type result struct {
		e Entry
		d *Diagnosis
	}
	var results []result
	unsupported := func(dest, why string) {
		e := base
		e.Status, e.Reason, e.Destination = Unverified, why, dest
		results = append(results, result{e: e})
	}
	for _, dest := range req.Reaches {
		if dest.Alert == "" {
			kind := "backend"
			if dest.Dashboard != nil {
				kind = "dashboard"
			}
			unsupported(dest.String(), kind+" destinations aren't supported yet")
			continue
		}
		receivers := dest.Receivers
		if len(receivers) == 0 {
			receivers = []string{""}
		}
		for _, tmpl := range receivers {
			rcv, err := requirements.Resolve(tmpl, pod)
			if err != nil {
				unsupported(destination(dest.Alert, tmpl), err.Error())
				continue
			}
			e, d := ix.answer(check{requirement: req.ID, metrics: req.Signal.Metrics, container: req.Subjects.Container,
				alert: dest.Alert, receiver: rcv, labels: dest.Labels}, pod, base)
			e.Destination = destination(dest.Alert, rcv)
			results = append(results, result{e, d})
		}
	}
	for _, dest := range req.MustNotReach {
		unsupported("not "+dest.String(), "must_not_reach isn't supported yet")
	}
	if len(results) == 1 {
		results[0].e.Destination = ""
	}
	for _, status := range []string{NotCovered, NotCoveredModelled, Unverified, CoveredModelled} {
		for _, r := range results {
			if r.e.Status == status {
				return r.e, r.d
			}
		}
	}
	return results[0].e, results[0].d
}

func destination(alert, receiver string) string {
	if receiver == "" {
		receiver = "any receiver"
	}
	return "alert " + alert + " → " + receiver
}

type index struct {
	log      *lineage.Log
	signals  map[lineage.SignalID]lineage.Signal
	order    []lineage.SignalID
	children map[lineage.SignalID][]lineage.SignalID
	events   map[lineage.SignalID][]lineage.Event
	byID     map[string]lineage.Event
}

func newIndex(log *lineage.Log) *index {
	ix := &index{
		log:      log,
		signals:  map[lineage.SignalID]lineage.Signal{},
		children: map[lineage.SignalID][]lineage.SignalID{},
		events:   map[lineage.SignalID][]lineage.Event{},
		byID:     map[string]lineage.Event{},
	}
	for _, s := range log.Signals() {
		ix.signals[s.ID] = s
		ix.order = append(ix.order, s.ID)
		for _, p := range s.From {
			ix.children[p] = append(ix.children[p], s.ID)
		}
	}
	for _, e := range log.Events() {
		ix.events[e.Signal] = append(ix.events[e.Signal], e)
		ix.byID[e.ID] = e
	}
	return ix
}

// onPath returns the events of a path's i-th signal that are part of the
// path: those that happened before the path's next signal was made from it.
// (A signal can go on elsewhere after a copy of it took the path.)
func (ix *index) onPath(path []lineage.SignalID, i int) []lineage.Event {
	before := ix.before(path, i)
	if before == 0 {
		return ix.events[path[i]]
	}
	var out []lineage.Event
	for _, e := range ix.events[path[i]] {
		if ix.log.EventSeq(e.ID) < before {
			out = append(out, e)
		}
	}
	return out
}

// before is the point at which the path's next signal was made from its
// i-th signal; 0 for the last.
func (ix *index) before(path []lineage.SignalID, i int) int {
	if i+1 >= len(path) {
		return 0
	}
	return ix.log.Born(path[i+1])
}

// add appends s to list unless it's there.
func add(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

func (ix *index) find(id lineage.SignalID, match func(lineage.Event) bool) (lineage.Event, bool) {
	for _, e := range ix.events[id] {
		if match(e) {
			return e, true
		}
	}
	return lineage.Event{}, false
}

// sources finds the recorded signals of a check's metrics sent by pod.
func (ix *index) sources(c check, pod *corev1.Pod) []lineage.SignalID {
	ref := kube.Ref(pod)
	metric := map[string]bool{}
	for _, m := range c.metrics {
		metric[m] = true
	}
	var out []lineage.SignalID
	for _, id := range ix.order {
		s := ix.signals[id]
		if s.Node != source.Name || !metric[s.Name] {
			continue
		}
		if e, ok := ix.find(id, func(e lineage.Event) bool { return e.Node == sdkenv.Name && e.Action == lineage.Attributed }); ok {
			if e.Detail["pod"] == ref && (c.container == "" || e.Detail["container"] == c.container) {
				out = append(out, id)
			}
			continue
		}
		// Not attributed to a container: fall back to pod association, which
		// can't check the container.
		if _, ok := ix.find(id, func(e lineage.Event) bool {
			return e.Action == lineage.Associated && e.Detail["pod"] == ref
		}); ok && c.container == "" {
			out = append(out, id)
		}
	}
	return out
}

func (ix *index) answer(c check, pod *corev1.Pod, entry Entry) (Entry, *Diagnosis) {
	srcs := ix.sources(c, pod)
	if len(srcs) == 0 {
		entry.Status, entry.BrokenAt = Unverified, source.Name
		entry.Reason = "the recording has no " + strings.Join(c.metrics, " or ") + " from this pod"
		if c.container != "" {
			entry.Reason += "'s " + c.container + " container"
		}
		return entry, nil
	}
	// The pod is covered when one of its signals is: by the components'
	// own behavior if one is, else by otelcov's models.
	var modelled, fallback *Entry
	var fallbackDiag *Diagnosis
	for _, s := range srcs {
		e, d := ix.answerFrom(c, s, entry)
		switch {
		case e.Status == Covered:
			return e, nil
		case e.Status == CoveredModelled && modelled == nil:
			modelled = &e
		case fallback == nil:
			fallback, fallbackDiag = &e, d
		}
	}
	if modelled != nil {
		return *modelled, nil
	}
	return *fallback, fallbackDiag
}

// answerFrom follows one source signal forward.
func (ix *index) answerFrom(c check, src lineage.SignalID, entry Entry) (Entry, *Diagnosis) {
	parent := map[lineage.SignalID]lineage.SignalID{}
	depth := map[lineage.SignalID]int{src: 0}
	queue := []lineage.SignalID{src}
	var visited []lineage.SignalID
	// hit: the alert delivered to the receiver. reached: the alert, delivered
	// elsewhere or nowhere.
	var hit, reached lineage.SignalID
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		visited = append(visited, id)
		if ix.signals[id].Node == alerts.Prefix+c.alert {
			if _, ok := ix.routedTo(id, c.receiver); ok {
				hit = id
				break
			}
			if reached == "" {
				reached = id
			}
		}
		for _, c := range ix.children[id] {
			if _, seen := depth[c]; !seen {
				depth[c], parent[c] = depth[id]+1, id
				queue = append(queue, c)
			}
		}
	}
	pathTo := func(end lineage.SignalID) []lineage.SignalID {
		var p []lineage.SignalID
		for id := end; ; id = parent[id] {
			p = append([]lineage.SignalID{id}, p...)
			if id == src {
				return p
			}
		}
	}

	if hit != "" {
		entry.Path = pathTo(hit)
		routed, _ := ix.routedTo(hit, c.receiver)
		entry.Receiver, _ = routed.Detail["receiver"].(string)
		if d := ix.missingLabels(c, hit, &entry); d != nil {
			ix.settle(&entry, d, "")
			return entry, d
		}
		// A path depends on every stage it crosses (decision 67), and on
		// the simulated events that set an attribute it needs.
		needed := ix.neededAttributes(entry.Path, routed)
		for i, id := range entry.Path {
			for _, e := range ix.onPath(entry.Path, i) {
				relevant := e.Attribute == "" || needed[e.Attribute] || ix.signals[id].Node != source.Name
				if e.Action == lineage.Unverified && relevant {
					entry.UnverifiedBy = append(entry.UnverifiedBy, e.ID)
				}
				if e.Simulated && needed[e.Attribute] {
					entry.SimulatedBy = append(entry.SimulatedBy, e.ID)
				}
			}
			for _, node := range ix.log.Crossed(id, ix.before(entry.Path, i)) {
				entry.ModelledBy = add(entry.ModelledBy, node)
			}
		}
		switch {
		case len(entry.UnverifiedBy) > 0:
			entry.Status = Unverified
			entry.ModelledBy, entry.SimulatedBy = nil, nil
		case len(entry.ModelledBy) > 0 || len(entry.SimulatedBy) > 0:
			entry.Status = CoveredModelled
		default:
			entry.Status = Covered
		}
		return entry, nil
	}

	if reached != "" {
		// Reached the alert, but routing doesn't deliver it to the receiver.
		a := reached
		entry.Status, entry.BrokenAt, entry.Path = NotCovered, route.Name, pathTo(a)
		var chain []string
		var got []string
		for _, e := range ix.events[a] {
			if e.Node == route.Name {
				chain = append(chain, e.ID)
				if r, ok := e.Detail["receiver"].(string); ok {
					got = append(got, r)
				}
			}
		}
		d := &Diagnosis{Requirement: c.requirement, Pod: entry.Pod, Chain: chain,
			Explanation: fmt.Sprintf("%s fires for this pod, but routing sends it to %s, not %s.", q(c.alert), qs(got), q(c.receiver)),
			Hints:       []string{"Check the route matchers on the way to " + q(c.receiver) + " against the alert's labels."}}
		if c.receiver == "" {
			d.Explanation = fmt.Sprintf("%s fires for this pod, but no route delivers it to a receiver that sends notifications.", q(c.alert))
			d.Hints = []string{"Check the routes the alert matches, and that their receivers have integrations."}
		}
		if len(chain) > 0 {
			d.RootCause = chain[len(chain)-1]
		}
		ix.settle(&entry, d, "")
		return entry, d
	}

	// Where did it stop? The deepest data signal with a dropped event, else
	// the deepest with an unverified one. target_info series aren't the
	// requirement's signal.
	var stop lineage.SignalID
	var stopEvent lineage.Event
	for _, action := range []lineage.Action{lineage.Dropped, lineage.Unverified} {
		best := -1
		for _, id := range visited {
			if ix.signals[id].Labels["__name__"] == "target_info" {
				continue
			}
			if e, ok := ix.find(id, func(e lineage.Event) bool { return e.Action == action }); ok && depth[id] > best {
				best, stop, stopEvent = depth[id], id, e
			}
		}
		if stop != "" {
			break
		}
	}
	if stop == "" {
		entry.Status, entry.Path = Unverified, []lineage.SignalID{src}
		entry.Reason = "the signal reaches no alert and nothing explains why"
		return entry, nil
	}
	entry.Path, entry.BrokenAt = pathTo(stop), stopEvent.Node
	if stopEvent.Action == lineage.Unverified {
		entry.Status, entry.UnverifiedBy = Unverified, []string{stopEvent.ID}
		return entry, nil
	}
	d := ix.diagnose(c, entry, stopEvent)
	ix.settle(&entry, d, stop)
	return entry, d
}

// settle decides a break's status from what the break depends on (decision
// 70): a stage otelcov can't model before the break, or an unverified event
// on the attribute the diagnosis blames, makes it unverified; a modelled
// stage or a simulated event in the diagnosis' chain, or a modelled stage
// that made the dropped signal, makes it "not covered" by otelcov's models.
// dropped is the signal dropped, if the break is a drop.
func (ix *index) settle(entry *Entry, d *Diagnosis, dropped lineage.SignalID) {
	blamed := map[string]bool{}
	for i, id := range d.Chain {
		if e := ix.byID[id]; i > 0 && e.Attribute != "" {
			blamed[e.Attribute] = true
		}
	}
	for i := range entry.Path {
		for _, e := range ix.onPath(entry.Path, i) {
			if e.Action == lineage.Unverified && (e.Attribute == "" || blamed[e.Attribute]) {
				entry.UnverifiedBy = append(entry.UnverifiedBy, e.ID)
			}
		}
	}
	if len(entry.UnverifiedBy) > 0 {
		entry.Status = Unverified
		d.Explanation += " Steps on the way that otelcov can't model might change this, so the answer is unverified."
		return
	}
	for _, id := range d.Chain {
		e := ix.byID[id]
		if ix.log.Stage(e.Node).Modelled() {
			entry.ModelledBy = add(entry.ModelledBy, e.Node)
		}
		if e.Simulated {
			entry.SimulatedBy = append(entry.SimulatedBy, e.ID)
		}
	}
	if dropped != "" {
		if made := ix.signals[dropped].Node; ix.log.Stage(made).Modelled() {
			entry.ModelledBy = add(entry.ModelledBy, made)
		}
	}
	entry.Status = NotCovered
	if len(entry.ModelledBy) > 0 || len(entry.SimulatedBy) > 0 {
		entry.Status = NotCoveredModelled
	}
}

// missingLabels checks that an alert routed to the receiver carries the
// labels the check requires. If not, the entry is not covered at the alert.
func (ix *index) missingLabels(c check, alert lineage.SignalID, entry *Entry) *Diagnosis {
	have := ix.signals[alert].Labels
	var missing []string
	for _, l := range c.labels {
		if have[l] == "" {
			missing = append(missing, l)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	entry.BrokenAt = alerts.Prefix + c.alert
	d := &Diagnosis{Requirement: c.requirement, Pod: entry.Pod, MissingLabel: missing[0],
		Explanation: fmt.Sprintf("%s fires for this pod and reaches %s, but it has no %s label, which the requirement says it must carry.", q(c.alert), q(entry.Receiver), qs(missing)),
		Hints:       []string{fmt.Sprintf("Keep %s in the alerting rule's expression (for example in its `by (…)`), or set it in the rule's labels.", qs(missing))}}
	if e, ok := ix.find(alert, func(e lineage.Event) bool { return e.Action == lineage.Derived }); ok {
		d.Chain, d.RootCause = []string{e.ID}, e.ID
	}
	return d
}

// routedTo finds the routing event delivering an alert to receiver (any
// receiver when empty).
func (ix *index) routedTo(alert lineage.SignalID, receiver string) (lineage.Event, bool) {
	return ix.find(alert, func(e lineage.Event) bool {
		return e.Node == route.Name && e.Action == lineage.Routed && (receiver == "" || e.Detail["receiver"] == receiver)
	})
}

// neededAttributes returns the resource attributes the path depends on: those
// promoted to labels that a selector or route matcher on the path requires.
func (ix *index) neededAttributes(path []lineage.SignalID, routed lineage.Event) map[string]bool {
	neededLabels := map[string]bool{}
	for _, id := range path {
		for _, e := range ix.events[id] {
			if e.Action != lineage.Derived {
				continue
			}
			expr, _ := e.Detail["expr"].(string)
			if expr == "" {
				continue
			}
			parsed, err := parser.ParseExpr(expr)
			if err != nil {
				continue
			}
			for _, vs := range promqlx.Selectors(parsed) {
				for _, m := range vs.LabelMatchers {
					if m.Name != labels.MetricName && !m.Matches("") {
						neededLabels[m.Name] = true
					}
				}
			}
		}
	}
	if steps, ok := routed.Detail["route"].([]any); ok {
		for _, st := range steps {
			ms, _ := st.(map[string]any)["matchers"].([]any)
			for _, m := range ms {
				name := strings.TrimLeft(strings.SplitN(m.(string), "=", 2)[0], " ")
				name = strings.TrimRight(name, "!~")
				neededLabels[name] = true
			}
		}
	}
	// The backend's translation, or the remote-write exporter's, names
	// the labels resource attributes become.
	out := map[string]bool{}
	for _, id := range path {
		e, ok := ix.find(id, func(e lineage.Event) bool {
			return e.Action == lineage.Derived && (strings.HasPrefix(e.Node, mimir.Prefix) || remoteWrite(e))
		})
		if !ok {
			continue
		}
		if promoted, ok := e.Detail["promoted"].(map[string]any); ok {
			for attr, lbl := range promoted {
				if neededLabels[lbl.(string)] {
					out[attr] = true
				}
			}
		}
		if neededLabels["job"] {
			out["service.name"], out["service.namespace"] = true, true
		}
		if neededLabels["instance"] {
			out["service.instance.id"] = true
		}
	}
	return out
}

// remoteWrite reports whether an event is a remote-write exporter's
// (decision 75).
func remoteWrite(e lineage.Event) bool { return e.Detail["exporter"] == topology.RemoteWriteExporter }

// conversion is the remote-write exporter's resource_to_telemetry_conversion
// setting.
const conversion = "resource_to_telemetry_conversion"

// diagnose traces a drop back to its root cause.
func (ix *index) diagnose(c check, entry Entry, drop lineage.Event) *Diagnosis {
	d := &Diagnosis{Requirement: c.requirement, Pod: entry.Pod, Chain: []string{drop.ID}, RootCause: drop.ID}
	label := drop.Attribute
	matcher := ""
	if reqs, ok := drop.Detail["requires"].(map[string]any); ok {
		matcher, _ = reqs["matcher"].(string)
	}
	where := nodeRef(drop.Node)
	if nm, ok := drop.Detail["metric_name"].(map[string]any); ok {
		return ix.diagnoseName(c, entry, d, nm, where)
	}
	if label == "" {
		d.Explanation = fmt.Sprintf("%s drops this pod's series: %s.", capitalize(where), drop.Reason)
		d.Hints = []string{"Check the matching in " + where + " against this pod's series."}
		return d
	}
	d.MissingLabel = label
	d.Explanation = fmt.Sprintf("%s only selects series matching %s, and this pod's series has no %s label, so it never reaches %s.",
		capitalize(where), q(matcher), q(label), q(c.alert))

	// Which resource attribute should have become the label? Mimir's
	// translation says which it promotes; a remote-write exporter without
	// resource_to_telemetry_conversion, which it would have made the label
	// (decision 75).
	var attr string
	var backend lineage.Event
	for i := len(entry.Path) - 1; i >= 0 && attr == ""; i-- {
		for _, e := range ix.events[entry.Path[i]] {
			if e.Action != lineage.Skipped {
				continue
			}
			if strings.HasPrefix(e.Node, mimir.Prefix) && mimir.LabelName(e.Attribute) == label {
				attr, backend = e.Attribute, e
				break
			}
			if attrs, ok := e.Detail["resource_attributes"].(map[string]any); ok && remoteWrite(e) {
				for _, a := range topology.Names(attrs) {
					if attrs[a] == label {
						attr, backend = a, e
						break
					}
				}
			}
			if attr != "" {
				break
			}
		}
	}
	rw, sent := ix.sentBy(entry.Path)
	converts, _ := rw.Detail[conversion].(bool)
	switch {
	case attr != "" && remoteWrite(backend):
		// The attribute is there; the exporter leaves it on target_info.
		d.Chain = append(d.Chain, backend.ID)
		d.RootCause = backend.ID
		d.Explanation += fmt.Sprintf(" %s would come from resource attribute %s, which this pod's data has, but %s only sends resource attributes on %s (%s is off).",
			q(label), q(attr), q(backend.Node), q("target_info"), q(conversion))
		d.Hints = []string{fmt.Sprintf("Turn on %s in %s, or relax %s in %s.", q(conversion), q(backend.Node), q(matcher), where)}
		return d
	case attr == "" && sent && !converts:
		d.Hints = []string{fmt.Sprintf("Nothing gives the series a %s label: %s only sends resource attributes on %s (%s is off). Turn it on and set the resource attribute that becomes %s, or relax %s in %s.",
			q(label), q(rw.Node), q("target_info"), q(conversion), q(label), q(matcher), where)}
		return d
	case attr == "" && sent:
		// The exporter turns every resource attribute into a label: the
		// attribute is missing. Which one, from what touched the recorded
		// signal's attributes.
		for _, e := range ix.events[entry.Path[0]] {
			if e.Attribute != "" && mimir.LabelName(e.Attribute) == label &&
				(e.Action == lineage.Skipped || e.Action == lineage.Removed || e.Action == lineage.Unverified) {
				attr = e.Attribute
			}
		}
		if attr == "" {
			d.Hints = []string{fmt.Sprintf("No resource attribute becomes %s: %s turns resource attributes into labels, and none of this pod's does. Set one, or relax %s in %s.",
				q(label), q(rw.Node), q(matcher), where)}
			return d
		}
	case attr == "":
		d.Hints = []string{fmt.Sprintf("No resource attribute is promoted to %s. Promote one in Mimir, or relax %s in %s.", q(label), q(matcher), where)}
		return d
	default:
		d.Chain = append(d.Chain, backend.ID)
		d.RootCause = backend.ID
	}
	d.Explanation += fmt.Sprintf(" %s comes from resource attribute %s", q(label), q(attr))

	// The last node that touched the attribute on the recorded signal.
	var root lineage.Event
	for _, e := range ix.events[entry.Path[0]] {
		if e.Attribute == attr && (e.Action == lineage.Skipped || e.Action == lineage.Removed || e.Action == lineage.Unverified) {
			root = e
		}
	}
	if root.ID == "" {
		d.Explanation += ", which nothing sets for this pod."
		d.Hints = []string{fmt.Sprintf("Set %s before the data reaches the backend: in the SDK's `OTEL_RESOURCE_ATTRIBUTES`, or with a collector processor.", q(attr))}
		return d
	}
	d.Chain = append(d.Chain, root.ID)
	d.RootCause = root.ID
	d.Explanation += fmt.Sprintf(", which %s didn't set: %s.", q(root.Node), root.Reason)
	d.Hints = hints(c, attr, root, matcher, where)
	return d
}

// sentBy finds the remote-write exporter's event that made a series on the
// path, if a remote-write exporter sent it (decision 75).
func (ix *index) sentBy(path []lineage.SignalID) (lineage.Event, bool) {
	for _, id := range path {
		if e, ok := ix.find(id, func(e lineage.Event) bool { return e.Action == lineage.Derived && remoteWrite(e) }); ok {
			return e, true
		}
	}
	return lineage.Event{}, false
}

// diagnoseName explains a series that reaches a selector under another name
// for its metric: the translation that named it, Mimir's or a remote-write
// exporter's, and the last processor that changed the metric's name or unit.
func (ix *index) diagnoseName(c check, entry Entry, d *Diagnosis, nm map[string]any, where string) *Diagnosis {
	str := func(k string) string { s, _ := nm[k].(string); return s }
	want, got, wantSuffix, gotSuffix := str("want"), str("got"), str("want_suffix"), str("got_suffix")
	d.Explanation = fmt.Sprintf("%s selects metric %s, but this pod's series is named %s, so it never reaches %s.",
		capitalize(where), q(want), q(got), q(c.alert))

	// The translation that named the series.
	var backend lineage.Event
	at := -1
	for i := len(entry.Path) - 1; i >= 0 && at < 0; i-- {
		for _, e := range ix.events[entry.Path[i]] {
			m, _ := e.Detail["metric"].(map[string]any)
			if (strings.HasPrefix(e.Node, mimir.Prefix) || remoteWrite(e)) && e.Action == lineage.Derived && m["to"] == got {
				backend, at = e, i
				break
			}
		}
	}
	// Who adds suffixes, and the setting that turns them on.
	who, setting, when := "Mimir", q("otel_metric_suffixes_enabled"), " for the tenant"
	if rw, ok := ix.sentBy(entry.Path); ok {
		who, setting, when = q(rw.Node), q("add_metric_suffixes"), " (the default)"
	}
	switch {
	case gotSuffix == "" && wantSuffix != "":
		d.Hints = []string{
			fmt.Sprintf("%s adds unit and type suffixes such as %s only when %s is on%s, and only from the metric's unit: check both.", who, q("_"+wantSuffix), setting, when),
			fmt.Sprintf("Or select %s in %s.", q(got), where),
		}
	case wantSuffix == "" && gotSuffix != "":
		d.Hints = []string{fmt.Sprintf("Select %s in %s: %s adds unit and type suffixes when %s is on.", q(got), where, who, setting)}
	default:
		d.Hints = []string{fmt.Sprintf("Select %s in %s, or check the metric's unit and how %s translates names (%s).", q(got), where, who, setting)}
	}
	if at < 0 {
		return d
	}
	m := backend.Detail["metric"].(map[string]any)
	from, _ := m["from"].(string)
	d.Chain = append(d.Chain, backend.ID)
	d.RootCause = backend.ID
	translator := "Mimir"
	if remoteWrite(backend) {
		translator = "The remote-write exporter " + q(backend.Node)
	}
	if from == got {
		d.Explanation += fmt.Sprintf(" %s keeps the OpenTelemetry name %s.", translator, q(from))
	} else {
		d.Explanation += fmt.Sprintf(" %s translates OpenTelemetry metric %s to %s.", translator, q(from), q(got))
	}

	// The last processor before the backend that changed the metric's name
	// or unit, which decide the translated name.
	var change lineage.Event
	for _, id := range entry.Path[:at] {
		for _, e := range ix.events[id] {
			if e.Action == lineage.Set && (e.Attribute == "metric.unit" || e.Attribute == "metric.name") {
				change = e
			}
		}
	}
	if change.ID == "" {
		return d
	}
	field := strings.TrimPrefix(change.Attribute, "metric.")
	was, _ := change.Detail["was"].(string)
	now, _ := change.Value.(string)
	what := fmt.Sprintf("changed its %s from %s to %s", field, q(was), q(now))
	switch {
	case now == "":
		what = fmt.Sprintf("removed its %s (%s)", field, q(was))
	case was == "":
		what = fmt.Sprintf("set its %s to %s", field, q(now))
	}
	d.Chain = append(d.Chain, change.ID)
	d.RootCause = change.ID
	d.Explanation += fmt.Sprintf(" Before that, %s %s: %s.", q(change.Node), what, change.Reason)
	d.Hints = append([]string{fmt.Sprintf("Keep the metric's %s %s in %s.", field, q(was), q(change.Node))}, d.Hints[len(d.Hints)-1])
	return d
}

func hints(chk check, attr string, root lineage.Event, matcher, where string) []string {
	c := chk.container
	assoc, _ := root.Detail["association"].(string)
	switch {
	case assoc != "" && strings.HasSuffix(root.Node, "k8sattributes"):
		// k8sattributes found no pod, so none of its attributes were added.
		filter, _ := root.Detail["filter"].(string)
		podNode, _ := root.Detail["pod_node"].(string)
		switch {
		case assoc == "filtered" && filter == "node" && podNode != "":
			return []string{fmt.Sprintf("Send this pod's telemetry to the collector on its own node, %s: for example to the node's IP (%s from the downward API), or through a Service with %s.",
				q(podNode), q("status.hostIP"), q("internalTrafficPolicy: Local"))}
		case assoc == "filtered":
			return []string{fmt.Sprintf("Make the %s of %s include this pod, or send its telemetry to a collector that watches it.", q("filter"), q(root.Node))}
		case assoc == "ignored":
			return []string{fmt.Sprintf("Stop %s ignoring this pod (%s, or the pod's ignore annotation), or set %s another way.", q(root.Node), q("exclude"), q(attr))}
		}
		return []string{fmt.Sprintf("Make sure this pod's telemetry carries what the %s rules of %s look pods up by, such as %s.", q("pod_association"), q(root.Node), q("k8s.pod.ip"))}
	case strings.HasSuffix(root.Node, "k8sattributes") && attr == "k8s.container.name" && c != "":
		return []string{
			fmt.Sprintf("Set %s in %s on the %s container.", q("k8s.container.name="+c), q("OTEL_RESOURCE_ATTRIBUTES"), q(c)),
			fmt.Sprintf("Or have the SDK send %s, so k8sattributes can match the container.", q("container.id")),
		}
	case root.Action == lineage.Skipped && root.Detail["statement"] != nil:
		// The explanation already quotes the statement; the hint says what to change.
		if cond, ok := root.Detail["where"].(string); ok && cond != "" {
			return []string{fmt.Sprintf("Make the condition %s in %s hold for this pod, or set %s another way.", q(cond), q(root.Node), q(attr))}
		}
		return []string{fmt.Sprintf("Make the statement's condition in %s hold for this pod, or set %s another way.", q(root.Node), q(attr))}
	case root.Node == sdkenv.Name && root.Action == lineage.Removed:
		return []string{fmt.Sprintf("The change under test removes %s from the SDK environment. Keep it, or relax %s in %s.", q(attr), q(matcher), where)}
	}
	return []string{fmt.Sprintf("Make sure the series carries %s, or relax %s in %s.", q(attr), q(matcher), where)}
}

// Explanations and hints quote identifiers in backticks; the report page and
// the CLI show quoted spans as code.
func q(s string) string { return "`" + s + "`" }

func qs(list []string) string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = q(s)
	}
	return strings.Join(out, ", ")
}

// nodeRef names a lineage node in prose: "rule/x" is rule `x`.
func nodeRef(node string) string {
	if kind, name, ok := strings.Cut(node, "/"); ok && (kind == "rule" || kind == "alert") {
		return kind + " " + q(name)
	}
	return q(node)
}

func capitalize(s string) string {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// SortedSignalIDs returns signal IDs in a stable, readable order.
func SortedSignalIDs(m map[lineage.SignalID]lineage.Signal) []lineage.SignalID {
	ids := make([]lineage.SignalID, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := string(ids[i]), string(ids[j])
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		na, _ := strconv.Atoi(a[1:])
		nb, _ := strconv.Atoi(b[1:])
		return na < nb
	})
	return ids
}
