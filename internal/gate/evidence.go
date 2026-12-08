package gate

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/Anefu/otelcov/internal/kit/version"
	"github.com/Anefu/otelcov/internal/report"
	"github.com/Anefu/otelcov/internal/topology"
)

// Evidence is the gate's report (decisions 77, 78): what a change does to
// coverage on one recording, what of that a reviewer acknowledged, and every
// input, hashed. It's meant as the first instance of a report format for
// tools that compare a system's behaviour before and after a change, so the
// otelcov-specific parts are fields of items, not the shape.
type Evidence struct {
	Type string `json:"type"`
	// Tool is what produced the evidence.
	Tool Tool `json:"tool"`
	// Base and Head are the two checkouts compared.
	Base Checkout `json:"base"`
	Head Checkout `json:"head"`
	// Verdict is "pass" when nothing blocks, else "blocked".
	Verdict string `json:"verdict"`
	// Items are the findings: differences, unproven answers, config no
	// recorded data reached, requirement changes, and information.
	Items []Item `json:"items"`
	// Unchanged counts the answers that are the same before and after and
	// that the change can't have changed through a model.
	Unchanged int `json:"unchanged"`
	// Acknowledgements are the reviewers' acknowledgements read, including
	// any that match no item (stale, after the change moved on).
	Acknowledgements []Ack `json:"acknowledgements,omitempty"`
	// Problems are what each run found in its inputs (topology validation,
	// unknown pod fields), as in a scenario's report.
	Problems []Problem `json:"problems,omitempty"`
	// Inputs are every file the runs read, with digests: each checkout's
	// configs, requirements and plugins, and the recording both used.
	Inputs []Input `json:"inputs"`
}

// Problem is a problem one run found in its inputs.
type Problem struct {
	Side     string `json:"side"`
	Scenario string `json:"scenario"`
	topology.Problem
}

// EvidenceType names the format.
const EvidenceType = "https://github.com/Anefu/otelcov/evidence/v1"

// Tool is otelcov and the plugins it ran.
type Tool struct {
	Name    string           `json:"name"`
	Version string           `json:"version"`
	Plugins []version.Plugin `json:"plugins,omitempty"`
}

// Checkout is one side of the comparison.
type Checkout struct {
	// Root is the checkout's directory; input paths are relative to it.
	Root string `json:"root"`
}

// Item kinds.
const (
	// KindDifference: an answer differs before and after.
	KindDifference = "difference"
	// KindUnproven: an answer is the same, but the change reaches a step
	// otelcov models, simulates or can't model on its path.
	KindUnproven = "unproven"
	// KindUnreached: the change touches config no recorded data reached.
	KindUnreached = "unreached"
	// KindRequirement: the change removes or edits a requirement.
	KindRequirement = "requirement"
	// KindInfo: for information; never blocks.
	KindInfo = "info"
)

// Item is one finding.
type Item struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Scenario string `json:"scenario"`
	// What the finding is about: a requirement and pod (and destination),
	// or a piece of config.
	Requirement string `json:"requirement,omitempty"`
	Pod         string `json:"pod,omitempty"`
	Destination string `json:"destination,omitempty"`
	Component   string `json:"component,omitempty"`
	Change      string `json:"change,omitempty"`
	// Before and After are the answers in the base and head runs; nil
	// where the run has none.
	Before *Answer `json:"before,omitempty"`
	After  *Answer `json:"after,omitempty"`
	// Summary is one line for people.
	Summary string `json:"summary"`
	// Unproven says what the finding rests on that otelcov can't vouch
	// for.
	Unproven []string `json:"unproven,omitempty"`
	// Blocking: the gate fails until a reviewer acknowledges it.
	Blocking bool `json:"blocking"`
	// Acknowledged is the acknowledgement that covers it.
	Acknowledged *Ack `json:"acknowledged,omitempty"`
	// Status is "intended" (acknowledged), "unrequested" (a difference no
	// one acknowledged), "unacknowledged" (another blocking finding no one
	// acknowledged) or "info".
	Status string `json:"status"`
}

// Answer is one run's answer for a requirement and pod.
type Answer struct {
	Status     string   `json:"status"`
	Receiver   string   `json:"receiver,omitempty"`
	BrokenAt   string   `json:"broken_at,omitempty"`
	ModelledBy []string `json:"modelled_by,omitempty"`
	Simulated  []string `json:"simulated,omitempty"`
	Unverified []string `json:"unverified,omitempty"`
}

func (a *Answer) label() string {
	if a == nil {
		return "no answer"
	}
	s := map[string]string{
		report.Covered: "covered", report.CoveredModelled: "covered (modelled)",
		report.NotCovered: "not covered", report.NotCoveredModelled: "not covered (modelled)",
		report.Unverified: "unverified",
	}[a.Status]
	switch {
	case a.BrokenAt != "":
		s += " at " + a.BrokenAt
	case a.Receiver != "":
		s += " via " + a.Receiver
	}
	return s
}

// Input is a file the runs read.
type Input struct {
	// Side is "base", "head" or "both".
	Side   string            `json:"side"`
	Role   string            `json:"role"`
	Path   string            `json:"path"`
	Digest map[string]string `json:"digest"`
}

// Ack is a reviewer's acknowledgement of a finding (decision 78: given in a
// file for now; wiring it to pull requests comes later).
type Ack struct {
	ID   string `json:"id"`
	By   string `json:"by"`
	At   string `json:"at,omitempty"`
	Note string `json:"note,omitempty"`
	// Stale: no finding has this ID.
	Stale bool `json:"stale,omitempty"`
}

// LoadAcks reads an acknowledgements file (YAML or JSON):
//
//	acknowledgements:
//	  - {id: i3f2a9c0e1b, by: alice, at: "2026-12-08T21:40:00Z", note: "..."}
func LoadAcks(path string) ([]Ack, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f struct {
		Acknowledgements []Ack `json:"acknowledgements"`
	}
	if err := yaml.UnmarshalStrict(data, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for i, a := range f.Acknowledgements {
		if a.ID == "" || a.By == "" {
			return nil, fmt.Errorf("%s: acknowledgement %d needs an id and who gave it (by)", path, i+1)
		}
		if a.At != "" {
			if _, err := time.Parse(time.RFC3339, a.At); err != nil {
				return nil, fmt.Errorf("%s: acknowledgement %s: at: %w", path, a.ID, err)
			}
		}
	}
	return f.Acknowledgements, nil
}

func newEvidence(base, head string) *Evidence {
	return &Evidence{Type: EvidenceType, Tool: Tool{Name: "otelcov", Version: version.Get().Otelcov},
		Base: Checkout{Root: base}, Head: Checkout{Root: head}, Items: []Item{}, Inputs: []Input{}}
}

func (ev *Evidence) add(it Item) {
	it.ID = itemID(it)
	for _, have := range ev.Items {
		if have.ID == it.ID {
			return
		}
	}
	ev.Items = append(ev.Items, it)
}

// acknowledge applies acknowledgements to the items they name.
func (ev *Evidence) acknowledge(acks []Ack) {
	for _, a := range acks {
		found := false
		for i := range ev.Items {
			if ev.Items[i].ID == a.ID {
				ack := a
				ev.Items[i].Acknowledged, found = &ack, true
			}
		}
		a.Stale = !found
		ev.Acknowledgements = append(ev.Acknowledgements, a)
	}
}

// finish sets each item's status and the verdict.
func (ev *Evidence) finish() {
	ev.Verdict = "pass"
	for i := range ev.Items {
		it := &ev.Items[i]
		switch {
		case !it.Blocking:
			it.Status = "info"
		case it.Acknowledged != nil:
			it.Status = "intended"
		case it.Kind == KindDifference:
			it.Status, ev.Verdict = "unrequested", "blocked"
		default:
			it.Status, ev.Verdict = "unacknowledged", "blocked"
		}
	}
	sort.SliceStable(ev.Items, func(i, j int) bool { return rank(ev.Items[i]) < rank(ev.Items[j]) })
}

// rank orders items: what blocks first, then by kind.
func rank(it Item) int {
	order := map[string]int{KindDifference: 0, KindRequirement: 1, KindUnproven: 2, KindUnreached: 3, KindInfo: 4}
	r := order[it.Kind]
	if it.Blocking && it.Acknowledged == nil {
		return r
	}
	return 10 + r
}

// Statement is an in-toto Statement v1 (decision 77: unsigned for now). Its
// subjects are the head checkout's inputs, the configs the change would
// deploy; the predicate is the evidence, which lists every input.
type Statement struct {
	Type          string    `json:"_type"`
	Subject       []Subject `json:"subject"`
	PredicateType string    `json:"predicateType"`
	Predicate     *Evidence `json:"predicate"`
}

// Subject is an in-toto resource descriptor.
type Subject struct {
	Name   string            `json:"name"`
	Digest map[string]string `json:"digest"`
}

// Statement wraps the evidence in an in-toto statement.
func (ev *Evidence) Statement() Statement {
	st := Statement{Type: "https://in-toto.io/Statement/v1", PredicateType: EvidenceType, Predicate: ev, Subject: []Subject{}}
	for _, in := range ev.Inputs {
		if in.Side == "head" && in.Role != "plugin" {
			st.Subject = append(st.Subject, Subject{Name: in.Path, Digest: in.Digest})
		}
	}
	return st
}

// WriteJSON writes v as indented JSON.
func WriteJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
