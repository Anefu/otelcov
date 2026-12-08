package gate

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Anefu/otelcov/internal/plugintest"
)

func TestMain(m *testing.M) { plugintest.Main(m) }

// checkouts copies the agent-gateway fixtures into a base and a head
// checkout, and applies edits to the head: {file, old, new}, or {file, "",
// content} to append.
func checkouts(t *testing.T, edits ...[3]string) (base, head string) {
	t.Helper()
	dir := t.TempDir()
	base, head = filepath.Join(dir, "base"), filepath.Join(dir, "head")
	for _, d := range []string{base, head} {
		if err := os.CopyFS(d, os.DirFS("../../testdata/agent-gateway")); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range edits {
		edit(t, filepath.Join(head, e[0]), e[1], e[2])
	}
	return base, head
}

func edit(t *testing.T, path, old, new string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	switch {
	case old == "":
		s += new
	case !strings.Contains(s, old):
		t.Fatalf("%s doesn't contain %q", path, old)
	default:
		s = strings.Replace(s, old, new, 1)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, base, head string, acks ...Ack) *Evidence {
	t.Helper()
	ev, err := Run(context.Background(), Options{Base: base, Head: head, Acks: acks,
		Scenarios: []string{filepath.Join(head, "scenarios/01-baseline.yaml")}})
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

// kinds lists the items as "kind status summary", sorted.
func kinds(ev *Evidence) []string {
	var out []string
	for _, it := range ev.Items {
		out = append(out, it.Kind+" "+it.Status+" "+it.Summary)
	}
	sort.Strings(out)
	return out
}

func TestNoChange(t *testing.T) {
	base, head := checkouts(t)
	ev := run(t, base, head)
	if ev.Verdict != "pass" || len(ev.Items) != 0 || ev.Unchanged != 2 {
		t.Errorf("verdict %s, unchanged %d, items %q", ev.Verdict, ev.Unchanged, kinds(ev))
	}
}

// A change that breaks coverage: each lost answer blocks until a reviewer
// acknowledges it; then it's intended.
func TestDifferences(t *testing.T) {
	base, head := checkouts(t, [3]string{"collector/gateway.yaml", `attributes["k8s.namespace.name"] == "inference"`, `attributes["k8s.namespace.name"] == "inference-prod"`})
	ev := run(t, base, head)
	if ev.Verdict != "blocked" || len(ev.Items) != 2 {
		t.Fatalf("verdict %s, items %q", ev.Verdict, kinds(ev))
	}
	var acks []Ack
	for _, it := range ev.Items {
		if it.Kind != KindDifference || it.Status != "unrequested" || !it.Blocking ||
			it.Before.Status != "covered_modelled" || it.After.Status != "not_covered" || it.After.BrokenAt != "rule/team:vllm_memory_bytes:max" {
			t.Errorf("item: %+v", it)
		}
		// The answer before rested on batch, which otelcov approximates.
		if !strings.Contains(strings.Join(it.Unproven, "\n"), "before: rests on gateway/batch") {
			t.Errorf("unproven: %q", it.Unproven)
		}
		acks = append(acks, Ack{ID: it.ID, By: "reviewer"})
	}

	ev = run(t, base, head, append(acks, Ack{ID: "i0000000000", By: "reviewer"})...)
	if ev.Verdict != "pass" {
		t.Errorf("acknowledged: verdict %s, items %q", ev.Verdict, kinds(ev))
	}
	for _, it := range ev.Items {
		if it.Status != "intended" || it.Acknowledged == nil || it.Acknowledged.By != "reviewer" {
			t.Errorf("item: %+v", it)
		}
	}
	if n := len(ev.Acknowledgements); n != 3 || !ev.Acknowledgements[2].Stale {
		t.Errorf("acknowledgements: %+v", ev.Acknowledgements)
	}
}

// A change to a rule after every modelled step, that every recorded signal
// reaches, can't change an answer through a model: it passes as is
// (decision 78).
func TestRuleChangePasses(t *testing.T) {
	base, head := checkouts(t, [3]string{"rules/inference.rules.yaml", "for: 10m", "for: 15m"})
	ev := run(t, base, head)
	if ev.Verdict != "pass" || len(ev.Items) != 0 || ev.Unchanged != 2 {
		t.Errorf("verdict %s, unchanged %d, items %q", ev.Verdict, ev.Unchanged, kinds(ev))
	}
}

// What otelcov can't vouch for blocks too: an unchanged answer the change
// reaches through a model, config no recorded data reaches, a requirement
// the change removes.
func TestUnproven(t *testing.T) {
	base, head := checkouts(t,
		// Before gateway/batch, without changing any answer.
		[3]string{"collector/gateway.yaml", `          - set(attributes["team"], "inference") where attributes["k8s.namespace.name"] == "inference"`,
			`          - set(attributes["team"], "inference") where attributes["k8s.namespace.name"] == "inference"
          - set(attributes["owner.slack"], "#inference") where attributes["k8s.namespace.name"] == "inference"`},
		// An alert on a metric that isn't recorded.
		[3]string{"rules/inference.rules.yaml", "", `
      - alert: DiskAlmostFull
        expr: node_filesystem_free_bytes{job="node"} < 1e9
        labels:
          severity: page
`},
		// A route alerts are matched against, and its new receiver, which
		// none reaches.
		[3]string{"alertmanager/alertmanager.yaml", "        - severity=\"page\"\n", "        - severity=\"page\"\n    - receiver: storage-pager\n      matchers:\n        - team=\"storage\"\n"},
		[3]string{"alertmanager/alertmanager.yaml", "", "  - name: storage-pager\n    webhook_configs:\n      - url: http://alert-sink.example.com/storage-pager\n"},
	)
	// A requirement only the base has.
	edit(t, filepath.Join(base, "requirements/vllm.yaml"), "", `
  - id: vllm-memory-default-route
    description: The memory alert also reaches the platform's default receiver.
    subjects: {kind: pod, namespace: inference, labels: {app.kubernetes.io/name: vllm}}
    signal: {metrics: [process.memory.usage]}
    reaches: [{alert: VLLMMemoryHigh, receivers: [platform-default]}]
`)
	ev := run(t, base, head)
	want := []string{
		"requirement unacknowledged requirement vllm-memory-default-route is removed by this change; both runs still check it",
		"unproven unacknowledged vllm-memory-watched inference/vllm-chat-6f9d8b7c4d-k2x7p: covered (modelled) via inference-pager, unchanged, but the change reaches steps otelcov can't vouch for",
		"unproven unacknowledged vllm-memory-watched inference/vllm-embed-5c8b9d6f7b-q4m9t: covered (modelled) via inference-pager, unchanged, but the change reaches steps otelcov can't vouch for",
		"unreached unacknowledged alert/DiskAlmostFull: alert added, but no recorded data reached it",
		"unreached unacknowledged receiver storage-pager: receiver added, but no recorded data reached it",
	}
	if got := kinds(ev); strings.Join(got, "\n") != strings.Join(want, "\n") || ev.Verdict != "blocked" {
		t.Errorf("verdict %s, items:\n%s", ev.Verdict, strings.Join(got, "\n"))
	}
	for _, it := range ev.Items {
		if it.Kind == KindUnproven && (len(it.Unproven) != 1 ||
			it.Unproven[0] != "gateway/transform/team (config of processor transform/team changed) is at or before gateway/batch, which otelcov models (approximation)") {
			t.Errorf("unproven: %q", it.Unproven)
		}
	}
}

// The statement's subjects are the head checkout's files; the predicate
// lists every input of both runs, with the recording once.
func TestStatement(t *testing.T) {
	base, head := checkouts(t, [3]string{"rules/inference.rules.yaml", "for: 10m", "for: 15m"})
	ev := run(t, base, head)
	st := ev.Statement()
	if st.Type != "https://in-toto.io/Statement/v1" || st.PredicateType != EvidenceType || st.Predicate != ev {
		t.Fatalf("statement: %+v", st)
	}
	names := map[string]string{}
	for _, s := range st.Subject {
		names[s.Name] = s.Digest["sha256"]
	}
	for _, n := range []string{"topology.yaml", "collector/gateway.yaml", "rules/inference.rules.yaml", "requirements/vllm.yaml", "scenarios/01-baseline.yaml"} {
		if len(names[n]) != 64 {
			t.Errorf("subject %s: %q", n, names[n])
		}
	}
	roles := map[string]int{}
	var rules []string
	for _, in := range ev.Inputs {
		roles[in.Side+" "+in.Role]++
		if in.Role == "rules" {
			rules = append(rules, in.Digest["sha256"])
		}
	}
	if roles["both recording"] != 1 || roles["both snapshot"] != 1 || roles["base topology"] != 1 || roles["head plugin"] == 0 {
		t.Errorf("inputs: %v", roles)
	}
	if len(rules) != 2 || rules[0] == rules[1] {
		t.Errorf("the changed rule file's digests: %v", rules)
	}
}
