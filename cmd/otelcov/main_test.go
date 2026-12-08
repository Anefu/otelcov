package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScenarioCommand(t *testing.T) {
	var out, errs bytes.Buffer
	code := run([]string{"scenario", "../../testdata/thin-slice/scenarios/02-sidecar-added.yaml"}, &out, &errs)
	if code != 1 {
		t.Fatalf("exit %d, want 1 (not covered); stderr: %s", code, errs.String())
	}
	for _, want := range []string{"NOT COVERED", "vllm-embed", "`collector/k8sattributes` didn't set", "fix: Set `k8s.container.name=vllm`"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if code := run([]string{"scenario", "-json", "../../testdata/thin-slice/scenarios/01-single-container.yaml"}, &out, &errs); code != 0 {
		t.Fatalf("exit %d, want 0", code)
	}
	if !strings.Contains(out.String(), `"status": "covered_modelled"`) || !strings.Contains(out.String(), `"modelled_by"`) {
		t.Errorf("JSON output lacks statuses:\n%s", out.String())
	}

	out.Reset()
	if code := run([]string{"scenario", "../../testdata/agent-gateway/scenarios/02-team-condition-pr.yaml", "../../testdata/agent-gateway/scenarios/03-bad-join.yaml"}, &out, &errs); code != 1 {
		t.Fatalf("exit %d, want 1; stderr: %s", code, errs.String())
	}
	for _, want := range []string{
		"fix: Make the condition `attributes[\"k8s.namespace.name\"] == \"inference-prod\"` in `gateway/transform/team` hold for this pod, or set `team` another way.",
		"  unverified: agent/exporters/otlp/gateway -> gateway/receivers/otlp: otlp/gateway sends to port 4318",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}

	page := filepath.Join(t.TempDir(), "report.html")
	out.Reset()
	if code := run([]string{"scenario", "-html", page, "../../testdata/agent-gateway/scenarios/01-baseline.yaml"}, &out, &errs); code != 0 {
		t.Fatalf("exit %d, want 0; stderr: %s", code, errs.String())
	}
	if b, err := os.ReadFile(page); err != nil || !strings.Contains(string(b), `"scenario":"01-baseline"`) || !strings.Contains(string(b), `"description":"The configs as deployed."`) {
		t.Errorf("report page: %v", err)
	}

	if code := run([]string{"bogus"}, &out, &errs); code != 2 {
		t.Errorf("unknown command: exit %d, want 2", code)
	}
}

// The collector versions come from the modules linked into the plugin, so
// they can't drift from the collector-contrib pin (decisions 63, 66, 67).
func TestVersionCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"version"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	got := out.String()
	// One plugin build per collector-contrib version (decision 76).
	for _, want := range []string{
		"plugin otelcov-plugin-otelcol-contrib-0.131: models otelcol-contrib 0.131.0, reviewed for 0.130–0.133 (collector-contrib v0.131.0, pdata v1.37.",
		"plugin otelcov-plugin-otelcol-contrib-0.134: models otelcol-contrib 0.134.0, reviewed for 0.134–0.136 (collector-contrib v0.134.0, pdata v1.40.",
		"plugin otelcov-plugin-otelcol-contrib-0.139: models otelcol-contrib 0.139.0, reviewed for 0.137–0.139 (collector-contrib v0.139.0, pdata v1.45.",
	} {
		if !strings.HasPrefix(got, "otelcov ") || !strings.Contains(got, want) {
			t.Errorf("version output lacks %q:\n%s", want, got)
		}
	}
}

// The gate blocks a change that loses coverage until the losses are
// acknowledged, and writes the evidence and its in-toto statement.
func TestGateCommand(t *testing.T) {
	dir := t.TempDir()
	base, head := filepath.Join(dir, "base"), filepath.Join(dir, "head")
	for _, d := range []string{base, head} {
		if err := os.CopyFS(d, os.DirFS("../../testdata/agent-gateway")); err != nil {
			t.Fatal(err)
		}
	}
	// The team-condition PR (scenario 02's change) as a change to gateway.yaml.
	pr, err := os.ReadFile(filepath.Join(head, "collector/gateway-pr.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(head, "collector/gateway.yaml"), pr, 0o644); err != nil {
		t.Fatal(err)
	}
	scenarioFile := filepath.Join(head, "scenarios/01-baseline.yaml")
	evidence, statement := filepath.Join(dir, "evidence.json"), filepath.Join(dir, "statement.json")

	var out, errOut bytes.Buffer
	code := run([]string{"gate", "-base", base, "-head", head, "-out", evidence, "-statement", statement, scenarioFile}, &out, &errOut)
	if code != 1 || !strings.Contains(out.String(), "gate: blocked, 2 finding(s) need a reviewer's acknowledgement") {
		t.Fatalf("exit %d:\n%s\n%s", code, out.String(), errOut.String())
	}
	var ev struct {
		Items []struct{ ID string } `json:"items"`
	}
	b, err := os.ReadFile(evidence)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &ev); err != nil || len(ev.Items) != 2 {
		t.Fatalf("evidence: %v %s", err, b)
	}
	if b, err := os.ReadFile(statement); err != nil || !strings.Contains(string(b), `"_type": "https://in-toto.io/Statement/v1"`) {
		t.Fatalf("statement: %v %s", err, b)
	}

	acks := "acknowledgements:\n"
	for _, it := range ev.Items {
		acks += "  - {id: " + it.ID + ", by: reviewer}\n"
	}
	ackFile := filepath.Join(dir, "acks.yaml")
	if err := os.WriteFile(ackFile, []byte(acks), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := run([]string{"gate", "-base", base, "-head", head, "-ack", ackFile, scenarioFile}, &out, &errOut); code != 0 || !strings.Contains(out.String(), "gate: pass") {
		t.Errorf("acknowledged: exit %d:\n%s", code, out.String())
	}
}
