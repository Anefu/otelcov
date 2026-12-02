package main

import (
	"bytes"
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
		"plugin otelcov-plugin-otelcol-contrib-0.134: models otelcol-contrib 0.134.0, reviewed for 0.134–0.136 (collector-contrib v0.134.0, pdata v1.40.",
		"plugin otelcov-plugin-otelcol-contrib-0.139: models otelcol-contrib 0.139.0, reviewed for 0.137–0.139 (collector-contrib v0.139.0, pdata v1.45.",
	} {
		if !strings.HasPrefix(got, "otelcov ") || !strings.Contains(got, want) {
			t.Errorf("version output lacks %q:\n%s", want, got)
		}
	}
}
