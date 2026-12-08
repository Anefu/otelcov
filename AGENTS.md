# AGENTS.md

Guidance for coding agents (and humans) working in this repository. Read it fully before changing anything.

## What this project is

A verification tool for OpenTelemetry-based monitoring stacks. It models the whole stack as one dataflow graph:

```
apps → collectors (agent, gateway) → backends (Mimir, Loki) → recording rules → alerts → Alertmanager routes → receivers
                                                          └→ dashboards
```

It replays recorded telemetry through that graph and reports, for each workload, whether its signals reach the alerts and dashboards meant to watch it. When a path breaks, it explains where and why, with structured lineage. It also answers what-ifs: "if this PR merges, which workloads lose coverage?"

The goal is a meaningful open-source contribution, so the design is generic. The first release targets one concrete stack (see Scope).

### Motivating bug

A recording rule used by an alert silently stopped covering some pods. The OTel `k8sattributes` processor only sets `k8s.container.name` when a pod has a single container (counting init containers), or when the telemetry already carries `container.id` or `k8s.container.name`. Adding a sidecar removed the container label, the rule's `k8s_container_name="vllm"` matcher stopped matching, and the alert stopped watching that pod. Nobody touched the alert or the rule. The fixtures in `testdata/thin-slice/` reproduce exactly this.

### Gap it fills

As far as we could find, no existing tool follows one workload's signal across collectors, backend, rules, alerts and routes. Existing tools each cover one step (see Prior art).

## Working agreements

- **The project owner makes the important design decisions.** Present options with their trade-offs and let the owner choose. Do not pick silently, even when one option seems obvious. Record every decision in the Decision log below, with the alternatives considered.
- **Prefer reusing real upstream code over re-implementing it**: Prometheus's PromQL engine and parser, Alertmanager routing, collector-contrib processors, OTTL. Hand-written models drift from reality.
- **Never guess.** Anything the tool can't model or attribute is reported as `unverified`, with the reason. A wrong "covered" is worse than an honest "unverified".
- **Keep the `f(data, config)` split** (see Architecture). Nodes must not read config from anywhere except their config input.
- **Golden files are specs.** When a fixture changes, update the expected reports deliberately and explain why. Never edit an expected report just to make a test pass.
- **No real telemetry in the repo.** Recordings in `testdata/` are synthetic.
- **Clean room for AGPL code.** Never copy code, grammar files (e.g. Loki's goyacc grammar) or tests from AGPL projects (Loki, Mimir, Grafana, Tempo). Learn LogQL from its documentation. Talking to a real Loki over its API in tests is fine; importing its packages is not.

## Status

**Agent + gateway topologies work end to end**: replay, sdk-env, then the collectors as the topology file connects them (real collector-contrib processors, custom k8sattributes and resourcedetection), Mimir backend, recording rules, alerting rules, Alertmanager routing and the report. Transform and filter explain themselves per OTTL statement and condition. `otelcov scenario` runs scenarios from the command line. Daemonset agents run as one instance per node: each recording is one agent's tap, and k8sattributes' `filter` (e.g. `node_from_env_var`) decides which pods each instance sees. The collectors' processors run in a stage plugin, a separate process (`otelcov-plugin-otelcol-contrib`, decision 67); the core doesn't link collector-contrib code. Answers carry the fidelity of the stages they depend on (decisions 67, 70, 71): every path in the fixtures crosses batch, so covered answers are "modelled"; breaks are plain "not covered", since the Mimir model passes its differential suite against real Mimir 3.0.0 and 3.2.6 (decisions 72, 73) and the fixtures run 3.2.3. All thirteen scenarios match their golden reports exactly. Repository: `github.com/Anefu/otelcov`, Apache-2.0.

- `testdata/thin-slice/`: the first end-to-end slice, one collector (4 scenarios). See its README.
- `testdata/agent-gateway/`: daemonset agents + gateway, the owner's topology (12 scenarios, three with the gateway writing to Mimir by remote write). See its README.
- **The PR gate and evidence report** (decisions 77, 78): `otelcov gate -base <dir>` compares coverage before and after a change on the same recording and writes the evidence (`-out`), also as an unsigned in-toto statement (`-statement`). Format: `docs/evidence.md`. Not yet: acknowledgements from pull requests, signing, a page or PR comment for it.
- **Remote write to Mimir** (decision 75): a gateway's `prometheusremotewrite` exporter runs as a stage in the collector plugin (the real exporter, sending to an endpoint inside the plugin), and Mimir stores the series it sends after its own checks. The Mimir conformance suite covers remote write 1.0 and 2.0 at 3.0.0 and 3.2.6.
- `dev/kind/`: a kind cluster running the owner's topology for real (Tilt), with capture, otelcov and a ground-truth comparison against Mimir and Alertmanager. See its README.
- **First real run** (2026-10-23, kind on colima, Kubernetes 1.37): otelcov's answers on a real recording matched the real stack.
  - Baseline: both pods covered, and compare agreed.
  - Gateway team-condition PR, predicted from the old recording and then deployed: both pods not covered. The real stack broke at the same place: series reach Mimir, but the rule output disappears. compare agreed.
  - Apps reached their node's agent with their own pod IP, and the resourcedetection capture gave real per-node values.
  - **The motivating bug, for real**: the apps what-if that drops `OTEL_RESOURCE_ATTRIBUTES` from vllm-embed (the pod with a sidecar), deployed and captured. otelcov: vllm-embed not covered, broken at the recording rule, root cause `agent/k8sattributes` (2 containers, and neither `container.id` nor `k8s.container.name` on the resource); vllm-chat still covered. The real stack: vllm-embed's series reach Mimir without `k8s_container_name`, no rule output, no alert. compare agreed for both pods, before (01) and after (04). So the real k8sattributes (collector 0.135.0 at the time) behaves as otelcov's custom node says.
  - Earlier, in a local rehearsal with the real binaries, otelcov's predicted series labels matched Mimir 3.2.3's exactly, `target_info` included.
- The `testdata/` fixtures pass the real tools: `promtool` 3.5.0 (`check rules`, and the thin slice's rule unit test), `amtool` 0.28.1 (`check-config`, both routes) and `otelcol-contrib validate` 0.134.1 (checked before the move to 0.139, decision 66).
- **Plugin builds** (decisions 66, 76, 80): collectors 0.130 to 0.133 are modeled by the otelcol-contrib plugin built from collector-contrib 0.131, 0.134 to 0.136 by the one built from 0.134, and 0.137 to 0.139 by the one built from 0.139; the core links none of them. [docs/collector-versions.md](docs/collector-versions.md) plans the builds up to 0.166. Every test of the plugin code passes at each build, and every golden report is the same with the fixtures' collectors at each build's version (`TestGoldenReportsAtEveryBuild`).

## Scope of the first release

The owner's stack only, behind generic interfaces:

- OpenTelemetry Collector as **daemonset agents + a gateway**, OTel-native pipelines: OTLP from apps, plus ServiceMonitors / scrape targets scraped by the collectors themselves
- **Mimir** (OTLP ingestion) and **Loki**
- Prometheus-style recording and alerting rules, **Alertmanager**
- **Grafana** dashboards

Other deployment patterns and backends come later, as adapters.

## Direction (owner, 2026-10-28)

- **Fix the known gaps first** (see Known gaps): correctness and reliability before new breadth (decision 52).
- **"Feature rich" means one full end-to-end workflow** that delivers value immediately, not many features (decision 53).
- **The target workflow, after the gaps** (decision 55):
  1. **Predict**: a PR gate that shows the coverage diff.
  2. **Confirm**: after deploy, compare against the real stack.
  3. **Record**: hashed inputs and a signed report, e.g. in-toto.
- **Two reference stacks** (decision 54):
  - **The kind lab, hardened** and run in CI on every PR, compared against the real stack: add a pod with an init container, a k8sattributes `filter`, and a realistic Mimir config with `runtime_config` and non-OTLP limits.
  - **Upstream Helm charts, unchanged**, as a slower acceptance test (e.g. nightly): the OpenTelemetry Collector chart as daemonset agents plus a gateway, `mimir-distributed`, and the OpenTelemetry demo app.
- **The bar for approaching design partners** (decision 56), all three: otelcov works unchanged on the upstream charts; the PR gate works end to end; the first signed evidence report exists.
- **Order (owner, 2026-11-24)**: first k8sattributes `filter` (agents per node), then policies in CEL (decision 62), then the rest of the bar. No estate graph: otelcov stays the engine, and policies generate what it checks.

## Architecture (decided)

### The graph

- Every component is a node; edges mean "feeds into". Mostly a DAG.
- Each node is `f(data, config)`:
  - **data**: the live telemetry flowing through
  - **config**: everything static (pod specs, collector config, rules, routes, dashboards)
- **What-ifs**: keep the recorded data, swap in a PR's config, re-run.
- Nodes take and return **sets** of signals, not single items, so aggregations, Alertmanager grouping and inhibition fit.
- Draft core interface:

  ```go
  type Node interface {
      Name() string
      Run(in Signals, cfg Config) (Signals, error)
  }
  ```

- Nodes that only change attributes keep a signal's ID and emit events. Nodes that change its form or aggregate (backend, rule, alert) create new signals with `from` links.

### Where the graph starts: the tap

- The graph starts at the **collector's input**, not at the backend. Mimir and Loki only hold data after the collector has already run, which would make collector what-ifs impossible.
- Source data is captured by a **tap inside the collector**: an extra pipeline per receiver that writes raw input to disk with the **file exporter** (OTLP/JSON, one export request per line, with rotation).
- The tap is planned for the **daemonset agents**: apps send to the agent on their own node, so the connection IP is the pod's own; host-only receivers (kubeletstats, filelog, hostmetrics) only run there. Cost: one recording file per node to collect. The snapshot metadata lists the recordings, each with the collector and node that recorded it (decision 64).
- Tapping and checks run **only in staging/test**, never in prod.
- **Raw recordings** (not deduplicated label-set inventories), so real values and timestamps are kept and stepped time stays possible.
- **Log bodies are masked by pattern** in the tap, with OTTL `replace_pattern`. Guidance (proposed, not separately decided): mask values, not structure (keep quotes, keys, delimiters so `| json` and `| logfmt` still parse); replace with placeholders or hashes, not nothing; mask attribute values such as URLs and headers too; scanning recordings for leaked secrets can itself be a check.
- **Snapshots** store the config they were recorded with (currently: pod specs, see `recordings/*.meta.yaml`), because the recorded data already contains its effects.

### Where checks run

- **Continuously in staging**, next to the collector.
- **In CI for PRs**: replay the latest snapshot with the PR's config.
- Rule inputs that never appear in staging (e.g. error counters that only exist after an error) are marked **`unverified` and reported**, not failed.

### Nodes

- **Processor nodes (the "middle option")**:
  - Run the **real collector-contrib processor code** in-process, with a wrapper that compares input and output to emit `set` / `removed` / `dropped` events.
  - For **transform and filter**, also emit statement-level events (which statement fired, which condition was false): transform by running the real processor on statement prefixes (decision 59), filter with the OTTL library.
  - **k8sattributes is a custom node**: its decisions depend on pod data, and its key behavior is a non-event (not setting an attribute) that a comparison can't see.
  - Processor types without a node: data passes through, everything downstream is `unverified`.
  - Build against a collector-contrib version that **behaves like the deployed collectors**, or real-code nodes can disagree with production. otelcov is built against 0.139, whose modeled components behave like 0.134's (decision 66).
- **sdk-env node** (first node after the recording): simulates `OTEL_RESOURCE_ATTRIBUTES` changes, which happen in the app *before* the tap and are therefore baked into recordings.
  - Attribution: match the recorded `service.name` to a container's `OTEL_SERVICE_NAME`; otherwise the only container with `OTEL_*` env vars; otherwise `unverified`. Uses the snapshot's pod specs.
  - Env resolution: literal values, `valueFrom.fieldRef` (pod fields) and `$(VAR)` references. `configMapKeyRef`, `secretKeyRef` and `envFrom` give `unverified`.
  - Diff: undo the snapshot's env attributes, apply the config's. Only remove an attribute if its recorded value matches what the snapshot's env var said (apps can also set attributes in code).
  - If the recording disagrees with the snapshot's env vars, the snapshot metadata is wrong: flag it.
  - Results that depend on a simulated attribute are "modelled" (`covered_modelled`, decision 68), with the events in `simulated_by`; the live staging check confirms them after deploy.
- **Backend node**: models OTLP → stored data (Mimir: attribute promotion, name translation; Loki: stream labels vs structured metadata).
- **Rule node**: the **real PromQL engine** decides which outputs exist; an **AST explainer** built on Prometheus's `promql/parser` package explains label flow (`sum by` keeps, `without` drops, `rate()` drops the name, `group_left` copies, `label_replace` creates). Matchers are real `labels.Matcher` objects. If explainer and engine disagree, that's an explainer bug and gets flagged. AST node types the explainer doesn't handle yet give `unverified`.
- **Alert node**: evaluates the alert expression's input; threshold handling, see Coverage semantics.
- **Route node**: real Alertmanager routing code.
- **Dashboard nodes**: each panel query is a leaf consumer node, like a rule without outputs. Template variables use **explicit value lists in the requirements** for now; the checker runs each panel once per combination. A panel using an unlisted variable is `unverified`.

### Checks

- **Forward (coverage)**: for each workload and failure mode, is there a complete path to a human?
- **Backward (dead consumers)**: does every alert and dashboard panel trace back to series something actually produces?
- Checks are **Go code**, one interface (take the graph, return findings), with shared graph helpers ("paths from this workload", "consumers of this series") so each check stays small.

### Requirements

- Proposed principle (the owner hasn't explicitly confirmed it): written **in OTel terms, not backend terms**: "every pod with `app=vllm`: `process.memory.usage` must reach alert X, then receiver Y". The same requirement then works whatever backend stores the data.
- **Format A** (decision 57, `internal/requirements`). Each requirement names its `subjects`, a `signal` and the destinations it `reaches` (all must hold), plus optional `must_not_reach`. Example files: `testdata/*/requirements/vllm.yaml`.

  ```yaml
  requirements:
    - id: vllm-memory
      subjects:
        kind: pod                     # pod | node | workload | namespace | entity
        namespace: inference
        labels: { app.kubernetes.io/name: vllm }   # "*" means the label must exist
        container: vllm
      signal:
        metrics: [process.memory.usage]           # any of these counts
      reaches:
        - alert: VLLMMemoryHigh
          receivers: ["{{ subject.labels.team }}-pager"]   # all of these; a template is resolved per subject
          labels: [k8s_pod_name]                  # the alert must carry these
        - dashboard: { uid: vllm-overview, panel: "Memory by pod" }
      must_not_reach: [ { backend: mimir } ]
  ```

  - **Built: pods only.** Pod subjects (namespace, labels with `"*"` for "exists", container), several metrics (any counts), alert destinations with several receivers (all must be reached; none means any), templated receivers, and the labels check. Anything else in a file is accepted: other subject kinds give an `unverified` problem in the report's `problems` ("subjects of kind node aren't supported yet, so nothing was checked"); dashboard and backend destinations and `must_not_reach` make the pod's answer `unverified` ("dashboard destinations aren't supported yet").
  - **One answer per requirement and pod**: every destination and receiver is checked, and the answer is the first not covered, else the first unverified, else the first covered with simulation, else covered. When a requirement has more than one, the answer's `destination` says which one it's about (`alert VLLMMemoryHigh → inference-pager`).
  - **The labels check**: an alert routed to the receiver but missing a required label is not covered, broken at the alert, with "fires for this pod and reaches `inference-pager`, but it has no `k8s_pod_name` label". This catches a `by (…)` that drops the pod.
  - **Templated receivers** take the label from the **pod's labels**: `{{ subject.labels.<label> }}`, `{{ subject.name }}`, `{{ subject.namespace }}`. A pod without the label gets `unverified`. The kind lab's compare checks the first alert destination, with its receivers resolved per pod.
  - **Kinds are shortcuts for OpenTelemetry entities**: each kind is defined by the resource attributes that identify it (pod: `k8s.pod.uid`, or namespace and name; node: `k8s.node.name`; workload: `k8s.deployment.name` etc. with the namespace), and `kind: entity` with `attributes:` covers things outside Kubernetes.
  - **The previous format is gone**: the three requirements files were converted, and the golden reports didn't change.

### Topology

- Each collector's internals (pipelines, processors, order) come from **its own config**. A separate **thin topology file** holds only what configs can't say: which config is which component, and how components connect ("joins"): exporter → receiver, exporter → backend, dashboard datasource UID → backend.
- The topology file is written by an **agent skill** (discovery) and committed and reviewed like code. It must stay hand-writable for people without an agent.
- It points at **rendered** configs (Helm/Kustomize output). A step **outside the tool** fills the `rendered/` folder before each run: from Git (PR branch) in CI, from the running system (ConfigMaps / OpenTelemetryCollector resources, Mimir ruler, Grafana API) for continuous checks.
- **Staleness: both mechanisms**:
  - Validate on every run: referenced files exist; every join's exporter and receiver exist and are used in a pipeline; endpoints and protocols match. Failures make every path through that part `unverified`.
  - Store a `sha256` per referenced config. Hash differs but validation passes: trusted, with a warning to rerun the skill.
- **Strict**: every exporter must be joined or explicitly listed as external (e.g. `debug`). An unknown exporter fails validation.
- Shape (as implemented; `tap`, `env` and `feature_gates` are unconfirmed defaults, see below):

  ```yaml
  version: 1
  collectors:
    agent:
      config: rendered/otel-agent.yaml
      sha256: …
      distribution: otelcol-contrib    # what the collector runs: picks the stage plugin (decisions 68, 69)
      version: 0.134.1
      tap: metrics/tap                 # the pipeline that records this collector's input
      snapshot_pipelines: [metrics/detected]   # pipelines that only record snapshot metadata; skipped like the tap
      feature_gates: [some.gate, -other.gate]   # as passed with --feature-gates
      env:                             # the collector's environment: ${env:VAR} in the config, and k8sattributes' filter.node_from_env_var
        GATEWAY_ENDPOINT: "otel-gateway:4317"
        K8S_NODE_NAME: { fieldRef: spec.nodeName }   # per instance: the node of the recording (decision 65)
    gateway: { config: rendered/otel-gateway.yaml, sha256: …, distribution: otelcol-contrib, version: 0.134.1 }
  backends:
    mimir:
      type: mimir                      # takes OTLP (otlphttp) and remote write (prometheusremotewrite) joins (decision 75)
      version: 3.2.3                   # whether the Mimir model is tested for it (decision 72)
      config: rendered/mimir.yaml
      sha256: …
      runtime_config: rendered/mimir-runtime.yaml   # Mimir's runtime_config.file, as rendered (decision 74)
      runtime_config_sha256: …
      tenant: team-a                   # whose overrides apply; with multitenancy off, Mimir's no-auth tenant
  consumers:
    rules:        { type: prometheus-rules, paths: [rules/], reads: mimir }
    alertmanager: { type: alertmanager, config: rendered/alertmanager.yaml, reads: rules }
    dashboards:   { type: grafana, paths: [dashboards/], datasources: { mimir-uid: mimir } }
  external: [agent/exporters/debug]
  joins:
    - { from: agent/exporters/otlp/gateway, to: gateway/receivers/otlp }
    - { from: gateway/exporters/otlphttp/mimir, to: mimir }   # or gateway/exporters/prometheusremotewrite/mimir
  ```

- **How a run follows it** (`internal/topology`):
  - Each recording's items enter its collector (the recording's `collector`, or the only tapped one) at the tap pipeline's receivers, as the collector instance on the recording's `node`, and go through every other metrics pipeline using those receivers, processor by processor, in config order. Recordings run one after another, in the order the snapshot lists them.
  - Processors are built per instance: each node's agent has its own (k8sattributes' filter and resourcedetection's host depend on the node), with the same lineage node names. Collectors reached through joins (a gateway) run as one shared instance whose node isn't known.
  - Processors are stages in the collector's **stage plugin** (decision 67): the installed plugin for the collector's `distribution` whose reviewed range includes its `version` (decision 68). A collector without one (no `distribution`/`version`, no plugin for the distribution, or a version outside every reviewed range) gets an `unverified` problem ("no plugin was reviewed for otelcol-contrib 0.140.0; installed: otelcol-contrib 0.139.0 (reviewed for 0.134–0.139), so its processors are unverified"), and its processors pass data through with `unverified` events.
  - A pipeline's exporters: joined to a receiver → the next collector's pipelines using that receiver; joined to a backend → delivered to that backend; listed in `external` → an `exported` event, and the data leaves the modeled system.
  - A **`prometheusremotewrite` exporter joined to a backend runs as a stage** (decision 75), built once per collector and exporter in the collector's plugin (node `<collector>/<exporter id>`, its fidelity recorded): the series it sends are delivered, marked as remote write (`Runner.RemoteWrite`), so the backend stores them as sent. Without a plugin, or when the plugin can't run it, the items stop there with `unverified` events. Env references the runner can't resolve in settings that shape series (not the endpoint, TLS, auth, headers, proxy, compression, queue, WAL or retries, which the stage replaces) make every item `unverified` at the exporter.
  - Fan-out (a receiver feeding a second pipeline, a pipeline with a second exporter) copies the items with new IDs `c1, c2, ...`: node `topology`, action `derived`, `from` the original. The first branch keeps the original IDs.
  - Data crossing a join that validation couldn't trust still flows, so the rest of the path is checked, but every item gets an `unverified` event at the exporter (node `<collector>/<exporter id>`).
- **Validation** (`topology.Validate`), with three severities (unconfirmed default, see below):
  - **fatal** (the run stops): a config can't be loaded; no collector has a tap, or the tap pipeline doesn't exist; an unknown backend or consumer type (the old `mimir-otlp` type gets a message saying it's now `mimir`); a consumer reading something that doesn't exist; a join whose exporter isn't defined or isn't used by a pipeline; an exporter in use that is neither joined nor external (decision 28); the same feature gate set differently on two collectors.
  - **unverified** (paths through the join are unverified): the exporter's port differs from the receiver's; the receiver doesn't enable the exporter's protocol (`otlp` = gRPC, `otlphttp` = HTTP); the receiver listens on localhost only (its default since collector 0.104 is `localhost:4317`/`4318`); non-OTLP exporters or receivers between collectors; an exporter joined to Mimir that is neither `otlphttp` nor `prometheusremotewrite` (decision 75); an `otlphttp` endpoint on `/api/v1/push` or a `prometheusremotewrite` one on `/otlp` (each is the other's Mimir endpoint); an `X-Scope-OrgID` header naming another tenant than the backend's `tenant`.
  - **warning** (reported, results trusted): a config's hash differs from the topology's `sha256`; a receiver feeds a pipeline but isn't tapped, so its data isn't in recordings; an endpoint holds an `${env:...}` reference without a value under `env`, so ports can't be compared.
  - Problems are in the report's `problems` section and printed by the CLI.
- **Feature gates** of the collectors a plugin models are applied to that plugin process's registry before its processors are built.

### Extensibility

- **Plugin design** (decision 67; replaces decision 22's compiled-in Go). Built so far: the stage protocol (`proto/otelcov/plugin/v1/stage.proto`, Go code in `pkg/plugin/pluginv1`, go-plugin glue in `pkg/plugin`), the **otelcol-contrib distribution plugin** (`cmd/otelcov-plugin-otelcol-contrib`, `internal/plugins/otelcolcontrib`: the real processors, the k8sattributes and resourcedetection models, batch and memory_limiter as pass-throughs, and the real `prometheusremotewrite` exporter as an exporter stage (decision 75); reviewed range 0.134–0.139) and the core's host (`internal/pluginhost`). **Fidelity in verdicts** (decisions 67, 68, 70, 71) is built: see Lineage and reports. So is the **Mimir model's differential conformance suite** (decisions 72, 73): see the Mimir node. Not yet: Prometheus and Alertmanager plugins, sources, outputs, failure-mode packs.
  - **Small core**: the core runs the topology graph, follows lineage and reaches verdicts. Everything else is a plugin, at five extension points: **stages** (processors, backends, rules, routes: telemetry in, telemetry out), **sources** (recordings: files or a live OTLP stream from the tap; inventory: a pods file or the live Kubernetes API), **report outputs** (JSON and HTML; Prometheus metrics of coverage when live), and **failure-mode packs** (mutations to test against, e.g. "a sidecar is added").
  - **One stage interface**: `Kind`, `Fidelity`, `Configure`, `Apply`, as in the owner's draft.
  - **Out of process, over gRPC, from the start**: plugins are separate binaries, one per upstream version they're built against (e.g. collector processors built against contrib 0.139 and against 0.166), so one run can model a mixed-version topology, and each plugin builds with its own Go toolchain.
  - **Fidelity per stage, backed by conformance**: each stage declares real engine, reimplementation, approximation or unmodelled. A reimplementation counts as real when its conformance tests against the real component pass at the deployed version; an untested or failing reimplementation, or an approximation, makes a path "covered (modelled)"; an unknown stage is an unmodelled pass-through and makes paths through it `unverified`.
  - **Live mode is a rolling replay**: every few minutes the same pipeline runs over the last window of tapped data with fresh stage instances, so live and replay share one code path.
  - **Details** (decision 68): plugins run on `hashicorp/go-plugin`; there is one stage plugin per **collector distribution** and version (otelcol-contrib 0.139, or a team's own builder distribution), with Prometheus and Alertmanager as plugins of their own; each plugin declares the **version range it has been reviewed against**, which counts as exact, and outside it paths are `unverified`; `covered_simulated` merges into **"covered (modelled)"**, whose reasons list the stages and simulations a path depends on.
  - **More details** (decision 69): each collector's distribution and version is a **topology field**; **conformance means the ported upstream test cases** at that version pass (decision 51); **config sources are plugins** too, so a source plugin defines where configs come from (a rendered folder, ConfigMaps, the Mimir ruler API) in replays and live; **failure-mode packs mutate config, pods or recorded data**.

### Processing units

- Real processors run once per **unit**, never on whole batches: an `Item` (one data point, log record or span, with copies of its resource and scope) or a **metric** group. The runner splits and regroups; the envelope (`ID`, `From`) lives outside `pdata`.
- Matching outputs to inputs: one input means any output came from it (0 outputs: `dropped`; 1: same ID, diff attributes; 2+: new IDs with `From` = input). In a metric group, outputs are matched by timestamps, value and point attributes, ambiguous matches are `unverified` (decision 58), and outputs that match no single input get the whole group as `From`.
- Adapters must pick the unit from config: e.g. transform/filter statements in metric context that look across data points (`HasAttrOnDatapoint`, `aggregate_on_attributes`), metricstransform `aggregate_labels` / `aggregate_label_values` / `combine` need the metric unit. A wrong declaration means silent drift, so adapters default to the metric unit when unsure.
- Not yet supported: **series** units (need stepped time; e.g. deltatocumulative running totals), **trace** units (tail sampling; span IDs would give exact matching), **batch** units (groupbyattrs, dedup). Processors needing them give `unverified`.
- Owner's processors: batch and memory_limiter (pass-through), attributes and resource (real code, item unit), filter, transform and metricstransform (real code, metric unit), deltatocumulative (real code, item unit at a single instant), resourcedetection (custom node, values from snapshot metadata), k8sattributes (custom node).

### Nodes built so far

- **`source/otlp-replay`** (`internal/nodes/source`): one item per data point, from the snapshot's recordings in the order listed; IDs `s1, s2, ...` continue across files; origin `<file>#L<line>`.
- **`source/sdk-env`** (`internal/nodes/sdkenv`): as specified under Nodes. Also handles `OTEL_SERVICE_NAME` (it wins over `service.name` in `OTEL_RESOURCE_ATTRIBUTES`). Attribution compares the recorded `service.name` with each container's SDK service name. Malformed `OTEL_RESOURCE_ATTRIBUTES` gives `unverified`, since SDKs disagree on handling it.
- **`collector/k8sattributes`** (`internal/plugins/otelcolcontrib/k8sattributes`), modeled on contrib 0.134's `processor.go` and `internal/kube/client.go` (decision 61), checked against 0.139 (decision 66):
  - **Association, as upstream** (`pod_association.go`, `client.go` `getIdentifiersFromAssoc`): the first `pod_association` rule whose sources all have a string value on the resource gives the identifier, and only a pod with exactly that identifier matches; later rules aren't tried. Pods are indexed per rule (`k8s.pod.name`, `k8s.namespace.name`, `k8s.pod.uid`, `k8s.pod.ip`/`host.name` as the pod IP, `container.id` per container, any other name from the pod's own attributes), plus their UID and, outside the host network, their IP; a pod that started later wins a shared identifier. Without rules, `k8s.pod.ip`, then `ip`, then an IP in `host.name` is looked up as the connection address. `connection` never resolves in a replay. **Ignored pods** don't match: names matching `exclude.pods` (default `jaeger-agent` and `jaeger-collector`, unanchored), and pods annotated `opentelemetry.io/k8s-processor/ignore: "true"`, which only counts when annotation rules or `otel_annotations` are set (the processor strips annotations otherwise).
  - **Order and precedence, as upstream**: the pod's attributes (metadata fields, then `extract.labels`, the service attributes from `app.kubernetes.io/*` labels, then `extract.annotations` and `otel_annotations`; a later one replaces an earlier one), the container's, the namespace's, the node's. Each is only set if the resource doesn't have it or has it empty (`container.id` and `container.image.repo_digests` are kept whenever present), so the first source wins; `service.namespace` is always set to the namespace, replacing any value. The container is identified on the resource as the pod's attributes left it, so a `resource.opentelemetry.io/k8s.container.name` annotation names it. The node is the pod's only when `k8s.node.name` is extracted (the processor drops the pod's node name otherwise), else the resource's `k8s.node.name`. Namespace and node attributes are added even when no pod matched. When the processor watches nodes (node label or annotation rules, or `k8s.node.uid`), it sets `k8s.node.uid` after the node's other attributes, configured or not.
  - **Every metadata field upstream accepts** (an unknown one is a config error, as upstream): namespace, pod name/uid/hostname/ip, `k8s.pod.start_time` (the pod's `creationTimestamp`, written in UTC), node name, `k8s.node.uid` (from the Node), `k8s.cluster.uid` (the `kube-system` namespace's UID), owner names and UIDs (ReplicaSet, DaemonSet, StatefulSet, Job), `k8s.cronjob.name` (from the Job's name), `k8s.deployment.name` (from the ReplicaSet owner and `pod-template-hash`), container name and ID, `container.image.name`/`.tag` (parsed with `github.com/distribution/reference` like upstream; no tag gives `latest`), `container.image.repo_digests` (the status's `imageID`, if canonical), `service.name` (pod name, then owners, then `app.kubernetes.io/name`, then `/instance`), `service.version` (the `app.kubernetes.io/version` label, else the image's tag and digest), `service.instance.id` (`<namespace>.<pod>.<container>`), `service.namespace`. `k8s.deployment.uid` needs the ReplicaSet object: `unverified`.
  - **Labels and annotations** from the pod, its namespace or its node, by `key` (attribute `tag_name`, default `k8s.<from>.<labels|annotations>.<key>`) or `key_regex` (with `$1`-style references in `tag_name`). Namespaces and nodes come from the cluster file (see Defaults); a missing Namespace or Node object gives `unverified`. A label the object doesn't have is `skipped` ("Namespace `inference`'s labels don't include `team`").
  - **Containers**: container attributes need the container identified, as upstream does: the resource's `k8s.container.name`, else its `container.id` (string values, compared as given; the pod status's IDs lose their `containerd://` prefix), else the pod's only container, **counting init containers** and listing the pod status's containers (plus the spec's when image or service attributes are extracted). A container in the spec without a status yet gets image attributes but no name, ID or `service.instance.id`. `container.id` and the repo digests come from the container's status, checked against the resource's `k8s.container.restart_count` when present.
  - Defaults for `extract.metadata` are upstream's enabled attributes (including `container.image.name` and `.tag`). Config is validated like upstream (metadata fields, `key` with `key_regex`, `from`, `auth_type`, at most 4 association sources, `exclude` patterns); `wait_for_metadata`, its timeout and `context` don't change output and are accepted. Upstream's cases are ported in `upstream_test.go` and `upstream_attrs_test.go` with their source (decision 51), plus cases from a review against the 0.134 source (`TestProcessorOrder`). **Unmodeled settings (labels and annotations from Deployments, StatefulSets, DaemonSets and Jobs) make the whole node `Unsupported`**, rather than being ignored.
  - **Settings added by 0.139**: `deployment_name_from_replicaset` (the Deployment is the ReplicaSet's name without a trailing 10-character hash, as upstream's `extractDeploymentNameFromReplicaSet`; ported in `upstream_0139_test.go`), and `k8s.cronjob.uid` (from the Job object: `unverified` for a Job's pod, `skipped` otherwise).
  - **`filter`, per collector instance** (decisions 64, 65; contrib 0.134 to 0.139 `config.go` `FilterConfig`, `options.go`, `client.go` `selectorsFromFilters`): `node` or `node_from_env_var` (which wins; its value comes from the topology's `env`, where `{fieldRef: spec.nodeName}` is the instance's node), `namespace`, `labels` (equals, not-equals, exists, does-not-exist, as a Kubernetes label selector) and `fields` (equals, not-equals, as a field selector over the pod fields the API server can select by: `metadata.name`, `metadata.namespace`, `spec.nodeName`, `spec.restartPolicy`, `spec.schedulerName`, `spec.serviceAccountName`, `spec.hostNetwork`, `status.phase`, `status.podIP`/`podIPs`, `status.nominatedNodeName`; any other key makes the node `Unsupported`, since the processor's pod watch would fail). A pod the filter leaves out is invisible to the processor: association skips it, with "pod `inference/vllm-chat-…` matches k8s.pod.ip=…, but the processor never sees it: it runs on node `kind-worker`, and the processor only watches pods on node `kind-worker2` (`filter.node_from_env_var: K8S_NODE_NAME`)", and only visible pods compete for a shared identifier. The node informer only watches the filter's node, so another node's labels, annotations and UID are `skipped`. When the node can't be resolved (the recording has no `node`, or the topology doesn't set the variable), pods are looked up on every node and a matched pod gets an `unverified` event saying why.
  - **No pod, no pod attributes**: when no pod is associated (no identifier, no match, an ignored pod, or one the filter leaves out), each configured pod and container attribute gets a `skipped` event with the reason and `detail.association`, so a missing label is diagnosed at k8sattributes, with a hint about the association (for the node filter: send the pod's telemetry to its own node's collector).
- **`<collector>/prometheusremotewrite[/<name>]`** (`internal/plugins/otelcolcontrib/remotewrite`; decision 75): the real exporter from collector-contrib, built from its config section with the endpoint pointed at an HTTP server in the plugin, sending synchronously (queue, WAL and retries off; TLS, auth, headers, compression and proxy dropped). Each item is pushed on its own and what arrives (remote write 1.0 or 2.0, snappy) becomes series items (`c` IDs, kind `series`) with `derived` events (`detail.exporter`, `metric.from`/`to`, `resource_to_telemetry_conversion`, and with it on, `promoted`: each resource attribute and its label). Identical label sets from several items (target_info, mostly) are one series with several parents. An item that sends no data series is `dropped`, with the exporter's own error from its debug log ("the remote-write exporter can't translate it: ..."). With `resource_to_telemetry_conversion` off, each item gets a `skipped` event: its resource attributes (except the three that become `job` and `instance`) and the label each would become. **Those label names are the exporter's own answer**: a second exporter instance with the conversion on is pushed a probe resource per attribute name (cached), so version differences in label naming stay real.
- **`backend/<name>`, type `mimir`** (`internal/nodes/mimir`): runs Prometheus's OTLP translator (3.7, which writes to an appender; otelcov's collects the series) per item with settings from Mimir limits (`promote_otel_resource_attributes`, `otel_metric_suffixes_enabled`, `otel_keep_identifying_resource_attributes`, `otel_label_name_underscore_sanitization` and `otel_label_name_preserve_multiple_underscores`, both true unless set, as Mimir's defaults). Legacy name validation, no delta temporality (rejected metrics get `dropped`). Mimir's label limits apply after translation (`max_label_names_per_series` 30, `max_label_names_per_info_series` 80 for names ending in `_info`, `max_label_name_length` 1024, `max_label_value_length` 2048, counting `__name__` and bytes): a series over them gets a `dropped` event on its inputs, or, for a long value with the `truncate` or `drop` strategy (Mimir hashes it), `unverified`.
  - **Limits as deployed** (decision 74; `limits.go`, `Load`): reads a full Mimir config's `limits` section, and the backend's runtime config when the topology gives it (`runtime_config`), applying the tenant's `overrides` over the config's limits as Mimir does. The tenant is the topology's `tenant`, or Mimir's no-auth tenant (`no_auth_tenant`, default `anonymous`) when `multitenancy_enabled` is false, whatever the topology says. Every per-tenant limit of Mimir 3.0 and 3.2 is classified (`TestEveryLimitIsClassified` checks the lists in `testdata/limits-*.txt`, from Mimir's `/config?mode=defaults`): **modelled** (the ten above), **ignored** (can't change what's stored or how rules run), **assumed** (rates, series caps, sample-time windows, query sizes, rule counts, Mimir's Alertmanager's alert and notification caps: listed when set, and every run gets a `warning` problem per Mimir backend saying answers assume the tenant stays within them), **unmodelled** (17, e.g. `drop_labels`, `metric_relabel_configs`, `accept_ha_samples`, the other `otel_*` limits, `name_validation_scheme`, `prom2_range_compat`, `ruler_recording_rules_evaluation_enabled`: set to anything but Mimir's default, they make every item through the backend `unverified`, naming the limit and what it does). Unknown limits, unknown runtime config sections, overrides without a known tenant, and a runtime config Mimir reads that the topology doesn't give are `unverified` too. The reasons go in one `unverified` event per item. Other config sections (storage, rings, the ruler's own settings) are ignored. Outputs Prometheus-shaped series `p1, p2, ...`: data series first, then `target_info`; identical series from several inputs (e.g. `target_info` of one resource) become one series with several parents. Exponential histograms become native histogram samples (decision 73), which series items, otelcov's PromQL storage and rule outputs carry. Explains promotion in `derived` details and emits `skipped` for promoted attributes missing on the input.
  - **Conformance suite** (decisions 71 to 73; `TestConformance` in `conformance_test.go`, cases in `cases_test.go`): starts the real Mimir binary at `$OTELCOV_MIMIR` (skipped without it), one process with multitenancy on, one tenant per generated input and set of limits, the limits in the runtime config's overrides. Sends each input over OTLP/HTTP (protobuf) to Mimir and through the model (split into units like a replay), then compares every stored series' labels and raw samples, read with an instant query of `{__name__=~".+"}[1h]`. target_info is compared by labels and its latest sample; stale markers, which the query API doesn't return, as "the series ended" (an instant query no longer returns it). Eleven inputs (number types and units, metric names, attribute names and collisions, classic and exponential histograms, summaries, delta, resources without `service.name` or attributes, repeated timestamps over two requests, series at and over label limits, NaN, infinities and no-recorded-value points) under eight sets of limits (defaults, suffixes, a promote list with missing and odd attributes, keeping identifying attributes, the two label-name limits, which Mimir 3.0 doesn't have, so the suite skips them there, small label limits, and ignored and assumed limits away from their defaults). The model loads each tenant's limits with `Load` from the files Mimir runs with. The cases are otelcov's own: Mimir's tests are AGPL. `.github/workflows/mimir-conformance.yml` runs it nightly and on pushes touching the model, at 3.0.0 and 3.2.6 (checksums pinned); `TestWorkflowTestsTheRange` keeps the workflow's versions at the ends of `TestedMin`–`TestedMax`.
  - **Remote write** (decision 75; `received`): inputs the runner marks as remote write are stored as sent, after what Mimir does to them, as the suite shows at 3.0 and 3.2: labels with empty values are removed; a series without a metric name, with a name or label name invalid under the legacy scheme, or with a label value that isn't UTF-8 is `dropped`; then the label limits, as for OTLP. Identical label sets merge across inputs, OTLP and remote write alike. Each stored series gets a `derived` event "stored as the remote-write exporter sent it" (`detail.remote_write`). Unmodelled limits that only change what Mimir stores from OTLP (`otel_convert_histograms_to_nhcb`, `otel_created_timestamp_zero_ingestion_enabled`, `otel_native_delta_ingestion`, `otel_promote_scope_metadata`, `otel_translation_strategy`) go to `Limits.UnverifiedOTLP` and only make OTLP inputs `unverified`; the modelled `otel_*` limits don't touch remote write.
  - **Fidelity** (decision 72): `mimir.Fidelity(version)` is a reimplementation with conformance when the topology's backend `version` lies in 3.0–3.2, else without, with a note saying why (no version, not a version, outside the range).
- **`rule/<record>`** (`internal/nodes/rules`, `internal/promqlx`, `internal/rulefile`): recording rules from rule files (Prometheus's `rulefmt`), evaluated once at `eval_time` in dependency order (a rule sees the outputs of rules it reads), with the real PromQL engine over in-memory series. The explainer gives each output's parents and `dropped` events for selector near-misses (series with the selector's metric name that a matcher rejects; `requires` detail names the label), for series under another name for the selector's metric (decision 60: same words apart from Prometheus's translation suffixes and separators, so `process_memory_usage` or `process.memory.usage` for `process_memory_usage_bytes`; label `__name__`, detail `metric_name` with both names and suffixes; only for `name{...}` and `__name__="..."`, not regex) and for unmatched `and`/`on(...)` sides. Outputs `r1, r2, ...` ordered by first parent. When the explainer says an output is possible but the engine produced none at this instant (too few samples for `rate()`, or a value filter), the inputs get **`unverified`, not `dropped`**. Unsupported constructs: outputs still come from the engine, with every selected series as parents, plus an `unverified` event.
- **Explainer coverage** (`promqlx.Explain`): selectors, aggregations (`by`/`without`; topk-like pass through), label-keeping and name-dropping functions, `histogram_quantile`, `label_replace`, `label_join`, scalar and vector binary ops with `on`/`ignoring`/`group_left`/`group_right`, `and`/`or`/`unless`. Not yet: `count_values`, `absent*`, many-to-many, functions with several vector arguments. `TestExplainerAgreesWithEngine` checks it against the real engine on 25 expressions; add an expression there for every construct you add.
- **`alert/<alertname>`** (`internal/nodes/alerts`, `internal/alerting`): alerting rules evaluated like recording rules (shared `internal/ruleeval`), outputs are `alerting.Alert` values `a1, a2, ...` with series labels minus `__name__`, rule labels and `alertname`. Templated rule labels (`{{ ... }}`) aren't expanded yet: `unverified`. `derived` details carry `expr`, `evaluated_as` (after the rewrite) and `for`.
- **`alertmanager/route`** (`internal/nodes/route`): Alertmanager's own config loader and routing tree (`dispatch.Route.Match`, `continue` respected). `routed` events carry the receiver and the route path (matchers in Alertmanager's sorted order). A receiver without integrations gives `dropped`. Mute/active time intervals on the matched route and inhibit rules targeting the alert give `unverified` (not modeled yet). Silences are runtime state and out of scope.
- **Series keep all their samples** through the backend and rules, so range functions see the recorded history.
- **Real processors** (`internal/plugins/otelcolcontrib/realproc`): attributes, deltatocumulative, filter, metricstransform, resource and transform, built from their factories at the plugin build's collector-contrib version (0.134 or 0.139) with the config section from the collector config (`confmap`, then the component's own `Validate`). An invalid or unknown setting makes the node `Unsupported`. Each unit runs through the real processor; the output is compared with the input:
  - Single-item units: same ID, with `set`/`removed` events for resource attributes, data point attributes (detail `level: datapoint`) and metric fields (`metric.name`, `metric.unit`, `metric.type`, `metric.temporality`); no output gives `dropped`.
  - Metric units: outputs are matched to inputs by start time, timestamp and value, and among those by data point attributes (decision 58). If the processor changed the attributes, the only remaining input with the same timestamps and value is the match; if several remain, they're matched in order and marked `unverified` (unless the outputs are identical), and leftover inputs are `unverified` rather than `dropped`. An output matching no input gets a new `c` ID with every input of the group as parents. `metricstransform`'s `combine` merges different metrics, which needs a batch unit: `unverified`.
  - **filter** names the first condition that matches a dropped item (`dropped by filter metric condition \`...\``), evaluated with the real OTTL library.
  - **transform** explains each statement with the real transform processor (decision 59): for statement *i* it runs a processor built from the config's statements up to *i* (the prefix, groups and their `conditions` kept), and the difference from the prefix before is what statement *i* changed (detail `statement`, and `context` when the group names one). A statement with a condition (its `where`, its group's `conditions`, ORed) that changed nothing runs once more, on the data before it, without the condition; what it would have changed becomes a `skipped` event (detail `condition: false`, `where`, `would_set`), unless another statement did set that attribute. The last prefix's output is checked against the processor's real output for the item: a mismatch gives `unverified`. Every statement the processor accepts is explained: groups with `conditions`, statements without a context block (reasons then say "statement `...`" without a context) and transform-only functions such as `convert_sum_to_gauge`. If a prefix run doesn't return exactly one item (it dropped or split it), that item's changes keep the plain "changed by the transform processor".
  - Skipped events carry the statement's condition as `detail.where`. The report turns a skipped statement into one hint that says what to change: "Make the condition `...` in `gateway/transform/team` hold for this pod, or set `team` another way."
- **`<collector>/resourcedetection`** (`internal/kit/nodes/resourcedetection`): applies values recorded in the snapshot (decision 40), for the collector instance's node when the recording gives it (the processor detects its own host), else the node the signal's pod ran on (`k8s.pod.ip` → snapshot pod → `spec.nodeName`), else the `*` values. `override` (default true) is modeled: with it off, existing attributes are `kept`. No recorded values for the processor or the node, or detector settings that differ from the recorded config (anything but `override`): `unverified`.
- **batch, memory_limiter**: pass-through (they regroup or shed load, but don't change data). Any other processor type: `Unsupported` (data passes through, every item `unverified`).
- **Processor node names**: `<collector>/<processor id>`, or `<collector>/<pipeline>/<processor id>` when the processor is used by several metrics pipelines of that collector.
- Scenario runs: `internal/scenario.Run` validates the topology, then wires replay (every recording in the snapshot) → sdk-env → the topology runner (each recording's items into its collector instance, following joins) → one backend node per backend → recording rules (metrics graph), then alerting rules and routing as separate stages logged with `graph.Record`.
- **Pods** (`internal/kit/kube.LoadPods`) decode like the API server (`sigs.k8s.io/json`). Fields the 1.34 API types don't know, e.g. from a newer cluster, are ignored and reported as a `warning` problem; fixtures must have none (`TestFixturesHaveNoUnknownFields`).
- **Golden tests** (`internal/scenario/golden_test.go`) run every scenario in `testdata/thin-slice` and `testdata/agent-gateway` and compare whole reports exactly, event IDs and topology problems included. To change a golden report deliberately: `go test ./internal/scenario -update`, then review the diff and note why in that fixture directory's README.
- **Report** (`internal/report`): see Lineage and reports.
- **Flow graph** (`internal/flowgraph`, built by `topology.Flow` and `scenario.Run`): the scenario's components in flow order, with lineage node names as IDs (source, sdk-env, each modeled pipeline's processors and exporters following joins, backends, recording rules and alerts with their inputs, Alertmanager routes, receivers). Bad joins carry validation's reason on their edge. `scenario.ReportWithFlow` returns it with the report.
- **Scenario `description`**: one sentence saying what the scenario changes ("A PR adds a log-shipper sidecar to vllm-embed."), shown under its column and above each route on the report page. It isn't part of the JSON report, so golden reports don't carry it.
- **Report page** (`internal/htmlreport`, decision 49): `page.html` holds the styles and script; data is embedded as JSON (html/template escapes it, so config text can't end the script). The page shows the coverage matrix (scenarios as columns, real-stack verdicts when compare ran) and, for the selected cell, a strip map: one row per flow node, grouped by part of the stack, the route as a line that stops where it breaks, the root cause ringed, the pod's events beside each node, and event counts for all signals. Data is always rendered as text, never as HTML. The page embeds only what it shows (decision 50): each entry's path signals and the copies made from them, their events, the events the summary and diagnosis cite, and per-node event counts for the whole run. On the kind lab's two-hour recording that's 130 KB instead of 30 MB; `-json` keeps the full lineage.
- **CLI** (`cmd/otelcov`): `otelcov scenario [-root dir] [-json] [-html page.html] scenario.yaml...`; exit status 1 if anything is not covered, 2 on errors. `otelcov version` prints otelcov's version and the collector-contrib and pdata versions it's built against (`internal/version`, from the build information).

### Snapshot metadata

- `recordings` (decision 64): the recorded files, in replay order, each with the tapped `collector` that wrote it (optional when only one collector has a tap) and the Kubernetes `node` of that collector instance (optional; without it, behavior that depends on the node is `unverified`). Scenarios name only the snapshot (`data.snapshot`); `data.recording` is gone.

  ```yaml
  recordings:
    - { file: kind-worker.otlp.jsonl, collector: agent, node: kind-worker }
    - { file: kind-worker2.otlp.jsonl, collector: agent, node: kind-worker2 }
  ```
- `recorded_at` and `pods` (pod specs at recording time).
- `resource_detection` (decision 40; format is an unconfirmed default): by collector, then processor ID, the processor's `config` at recording time and the detected `values` per Kubernetes node name (daemonsets) or `*`:

  ```yaml
  resource_detection:
    agent:
      resourcedetection:
        config: { detectors: [env, system], override: false }
        values:
          kind-worker: { host.name: kind-worker, os.type: linux }
  ```
- **Capture** (decision 48): the agent runs a second recording pipeline, `metrics/detected`, with a copy of its resourcedetection processor (same settings, `override: true`). Detected values are what that pipeline's output has and the raw tap doesn't, matched by the sender's `k8s.pod.ip` (`dev/kind/snapshot`). The topology lists the pipeline under `snapshot_pipelines`, so runs and validation skip it.

### Lineage and reports

- **Structured events**: `{id, node, signal, attribute?, action, value?, simulated?, reason?, detail?}`.
- Actions: `attributed`, `associated`, `set`, `kept`, `removed`, `skipped`, `derived`, `dropped`, `routed`, `exported` (left the modeled system through an external exporter), `unverified` (the node can't tell what really happens; reason says why).
- Signal ID prefixes: `s` recorded, `c` copies and processor-made items, `p` stored series, `r` rule outputs, `a` alerts.
- **Record non-events** (`skipped`): in the motivating bug, the root cause is something that *didn't* happen.
- Report sections: `otelcov` (otelcov's version and the plugins the run used; decisions 63, 67), `summary` (per requirement and pod: status, path, receiver or `broken_at`), `diagnosis` (event chain from the break back to the root cause, plus hints), `problems` (non-fatal problems in the inputs: topology validation, unknown pod fields), `stages` (the modelled stages answers depend on: fidelity, conformance, note), `signals`, `events`.
- Statuses (decisions 67, 68, 70): `covered`, `covered_modelled`, `not_covered`, `not_covered_modelled`, `unverified` (no telemetry from the pod, or an answer that depends on something otelcov can't model; listed in `unverified_by`). "Modelled" answers list the stages in `modelled_by` and the sdk-env simulations in `simulated_by`. When a requirement has several destinations, the answer is the first not covered, else not covered (modelled), else unverified, else covered (modelled), else covered. The CLI exits 1 for both kinds of not covered.
- How the report answers a requirement (`internal/report`):
  - **Sources**: recorded signals of the requirement's metric that sdk-env attributed to the pod and container (or, without attribution and without a required container, that k8sattributes associated with the pod). None: `unverified`, `broken_at: source/otlp-replay`.
  - **Forward search** through `from` links to the requirement's alert, routed to its receiver.
  - **Relevance**: attribute-level events only count if the path *needs* the attribute: it's promoted to a label that a selector matcher (one that doesn't match the empty string) or a route matcher on the path requires (`job` ← `service.name`, `instance` ← `service.instance.id`). So `k8s.pod.uid` being simulated doesn't make a path `covered_simulated` unless something needs it.
  - **Breaks**: the deepest non-`target_info` signal with a `dropped` event (else `unverified`) gives `broken_at`. An alert routed elsewhere breaks at `alertmanager/route`.
  - **Fidelity** (decisions 67, 70, 71): stages record their fidelity in the log (`lineage.Stage`: real, reimplementation with or without conformance, approximation, unmodelled; a stage that records none is real). A stage is *modelled* when it's an approximation or a reimplementation without conformance. The log keeps which signals entered each modelled stage (batch logs no events), and numbers events, new signals and crossings in one sequence, so a path signal's events and crossings count only up to the point the next path signal was made from it; copies made at a fan-out count from where the data forks (`Log.Branched`).
    - A **covered** path is `unverified` if it has a relevant `unverified` event (see Relevance), else `covered_modelled` if one of its signals entered a modelled stage (e.g. batch, the Mimir model) or it needs a simulated attribute, else `covered`.
    - A **break** is `unverified` if a path signal before it has an `unverified` event without an attribute (an unmodelled stage, a bad join, an unknown node) or one on an attribute the diagnosis blames; the diagnosis stays, with a sentence saying so. Otherwise it's `not_covered_modelled` if the diagnosis' chain has an event from a modelled stage or a simulated event, or a modelled stage made the dropped signal (the Mimir model, for a rule's drop); else `not_covered`. Modelled stages on the path that aren't in the chain don't count (batch can't change the attribute).
    - The Mimir model passes conformance for the Mimir versions its differential suite covers, 3.0–3.2, when the topology's backend gives one (decision 72); otherwise it's an untested reimplementation, with the reason in its stage note. batch and memory_limiter are approximations (decision 71), so covered paths through them are `covered_modelled`; breaks at rules on a tested Mimir are plain `not_covered`.
  - **Diagnosis through remote write** (decision 75): a remote-write exporter with `resource_to_telemetry_conversion` off whose `skipped` event lists an attribute that would become the missing label is the root cause ("would come from resource attribute `k8s.container.name`, which this pod's data has, but `gateway/prometheusremotewrite/mimir` only sends resource attributes on `target_info`"; hint: turn the conversion on). With the conversion on, the attribute is found among those the recorded signal's events touched, by Prometheus's label naming, and the diagnosis goes on as for Mimir's promotion. A renamed metric names the exporter's translation, and `add_metric_suffixes` instead of `otel_metric_suffixes_enabled`. Relevance reads the exporter's `promoted` like Mimir's.
  - **Diagnosis**: from the drop, the missing label → the backend's `skipped` promotion of the attribute it comes from (label names via Prometheus's own `LabelNamer`) → the last collector or sdk-env event on the recorded signal that skipped, removed or couldn't verify that attribute. A drop on `__name__` (decision 60) goes instead to the backend's translation of the series (`derived`, detail `metric.from`/`to`) and, if a processor before it changed the metric's name or unit, to that change; hints point at `otel_metric_suffixes_enabled`, the unit, or selecting the name the series has. Explanations are generated from those events; hints are specific for known root causes (k8sattributes container identification, sdk-env removal, a transform statement whose condition is false) and generic otherwise. Identifiers in explanations and hints are quoted in backticks; the report page shows them as code. Hints say what to change, without restating the explanation.

### PR gate and evidence (decisions 77, 78)

- **`otelcov gate -base <dir> [-head <dir>] [-ack file] [-out file] [-statement file] scenario.yaml...`** (`internal/gate`): each scenario file, in the head checkout, runs again from the same relative path in the base checkout. The base run takes the head's snapshot, evaluation time and name; everything else (pods, topology and the configs it names) is the base's own. A scenario the base checkout doesn't have is an error for now.
- **Requirements**: the union of both checkouts' by ID, checked in both runs (`scenario.Answer` answers a given list). The head's version of an edited one. A removed or edited requirement is a blocking `requirement` item; an added one is `info`.
- **Differences**: answers keyed by requirement, pod and destination; status, receiver or `broken_at` differing, or an answer in one run only. `unproven` lists every modelled stage, simulated event and unverified event either answer rests on (decision 77 as written).
- **Config changes** (`diff`): collectors (added or removed; distribution, version, feature gates, env, tap; per modeled metrics pipeline its receivers, each processor's presence, position and config section, each exporter's), joins and `external` (at the exporter they leave from), backends (type, version, tenant, the content of config and runtime config), rules and alerts by name (expression, labels, `for`, the backend read), Alertmanager routes by their matcher path from the root (receiver and options), receivers by name (Alertmanager's own rendering, secrets masked), inhibit rules, and the pods file (at `source/sdk-env`). Components only non-metrics or recording pipelines use are `info`.
- **Unproven unchanged answers**: for each modelled stage, simulated event's node and unverified event's node the answer rests on, in either run, a change that is that node or reaches it in either run's flow graph (`flowgraph.Reaches`; a collector-wide change counts from every node of that collector).
- **Unreached changes**: a change in the run that has it (base for removals) that no signal entered (`lineage.Log.Entered`, counted at every stage, exporters included), a rule or alert without events, a route no alert was matched against (an alert reached its parent), a receiver no alert was routed to, inhibit rules with no alert routed at all.
- **Item IDs**: `i` plus 10 hex of a SHA-256 over the kind, scenario, subject, both answers (status, receiver, break) and the unproven reasons: the same finding on a rerun keeps its ID; any change to it needs a new acknowledgement.
- **Evidence** (`docs/evidence.md`): `type`, `tool`, `base`, `head`, `verdict`, `items` (blocking first), `unchanged`, `acknowledgements`, `problems`, `inputs` (every file each run read with its SHA-256; the recording once, as `both`; plugin binaries by absolute path). The in-toto statement's subjects are the head's inputs except plugins; its predicate is the evidence.
- **CLI**: exit status 0 when nothing blocks, 1 while something does, 2 on errors.

### Time

- **Single instant** for now: `for:` is treated as met, rules evaluated once. Move to stepped time (walking recorded timestamps, like promtool's test format) only when a check needs it.
- Replays must use **timestamps from the data**, never arrival time; a replay reads files as fast as it can.

## Decision log

| # | Decision | Alternatives considered | Why |
|---|---|---|---|
| 1 | Cross-layer coverage checker | Proving operators correct (Anvil-style), model checking (TLA+/Kivi-style), SMT checks of configs | Fills the real gap (no tool checks one layer against another); usable in CI |
| 2 | Cover the entire monitoring stack as one graph | Label-provenance checker for the collector only | Generality |
| 3 | Checks written in Go | Datalog, Rego, graph DB (Cypher) | Quickest start; same language as the reused Prometheus/Alertmanager/collector code |
| 4 | Every component is a node mapping input → output | — | Owner's model; mostly a DAG with a few stateful nodes |
| 5 | Graph starts at collector input (receivers, scrape targets) | Start at Mimir/Loki | Collector what-ifs need pre-collector data |
| 6 | Tap inside the collector | Re-collect data ourselves; mix | One mechanism for every receiver type |
| 7 | Staging/test only | — | Don't load prod |
| 8 | Checks run continuously; snapshots replayable for CI | Snapshot + CI only | Always fresh |
| 9 | Missing staging series → `unverified` and reported | Fail; generate synthetic traffic | Honest without false alarms |
| 10 | Record raw telemetry (file exporter) | Dump deduplicated inventory | Keeps values and timestamps |
| 11 | Mask log bodies by pattern | Keep bodies; drop bodies | Most log rules stay checkable without storing secrets |
| 12 | Build a thin end-to-end slice first | Collector side first; rules first | Proves the graph design early |
| 13 | Slice: hand-written fixtures, lineage, single instant | kind cluster / EKS lab data; diff-only; stepped time | Fast, deterministic; stepped time when needed |
| 14 | Structured lineage events | Free-text notes | Lets the tool link causes automatically |
| 15 | Rule explanation via AST, reusing `promql/parser` | Leave-one-out re-evaluation | Scales; names the missing label directly |
| 16 | Simulate SDK env vars (sdk-env node) | Accept "unverified until re-recorded"; SDKs send `container.id` | Pre-merge answers for env var fixes |
| 17 | sdk-env attribution: `service.name` match, then only instrumented container | Either alone | Precise first, fallback second |
| 18 | sdk-env syntax: literals + pod fieldRefs + `$(VAR)` | Literals only | Covers the downward API pattern |
| 19 | Processor nodes: real code + comparing wrapper + OTTL statement events; custom k8sattributes | Custom models everywhere; real code + wrapper only | Matches production, keeps the "why" where it matters |
| 20 | Dashboard variables: explicit lists in requirements | Wildcards; resolve via variable queries | Simple now; resolve later |
| 21 | Open source, as generic as possible | — | No existing tool does this |
| 22 | Plugin model: compiled-in Go (replaced by decision 67) | gRPC plugins; WebAssembly | Reuses collector-contrib factories; the others may come later |
| 23 | Topology discovery by an agent skill writing a topology file | Built-in auto-discovery; hand-written only | Handles many patterns; file stays reviewable |
| 24 | First release: owner's stack only | Plus plain Prometheus path; breadth-first parse-only | Something real fastest |
| 25 | Thin topology file | Thick (every node spelled out) | Collector configs already describe pipelines; PR changes to processors are seen automatically |
| 26 | Staleness: validate every run + config hashes | Either alone | Correctness plus a cheap rerun signal |
| 27 | Fetch/render outside the tool (amended by decision 69: config sources are plugins) | Built-in fetchers per adapter | Tool stays simple for now |
| 28 | Strict: unknown exporters fail validation | Lenient (treat as leaving the system) | Clear error instead of every pod silently "not covered" |
| 29 | Name: `otelcov` | `plumbline`, `blindspot` (`sightline` is taken by an IT monitoring vendor) | Descriptive and searchable. Trademark check (2026-10-23): "OpenTelemetry" is a registered Linux Foundation mark, "OTel" isn't listed; the LF guidelines discourage marks or their abbreviations in product names (the approved form is "<name> for OpenTelemetry"), but many community tools use "otel" in their names. The owner kept the name |
| 30 | Write our own LogQL parser | Real Loki as a separate process; AGPL license; metrics-only first release | Loki's `pkg/logql` (parser and engine) is AGPL; our own parser keeps a permissive license possible. Evaluation of filters/parsers comes later; until then they're `unverified` |
| 31 | License: Apache-2.0 | MIT; AGPL-3.0 | Matches the collector, Prometheus and Alertmanager; CNCF default; explicit patent grant |
| 32 | LogQL parser built with a parser generator (goyacc) | Hand-written recursive descent | Declarative grammar, easy to compare with the LogQL docs; can switch later |
| 33 | LogQL conformance: tests from the docs and our own queries, plus comparison against a real Loki in CI | Either alone | Catches differences nobody thought to test |
| 34 | Development builds run in Claude's cloud workspace; whatever can't build there runs in GitHub Actions | Owner's Mac; widening the workspace's network allowlist | No setup for the owner |
| 35 | Signals are collector `pdata` throughout (`pmetric`, `plog`, `ptrace`), including after the backend node | Own types; hybrid (pdata until the backend, own types after) | Real processors run without conversion; tying otelcov to collector versions fits decision 19's version pinning |
| 36 | Dependencies are vendored by CI onto `deps/<branch>` branches | CI compiles everything; build Go/modules from GitHub mirrors; widen the network allowlist | Fast offline builds in the dev workspace; downloads stay checksum-verified against sum.golang.org |
| 37 | Pin collector **0.134** (`pdata` v1.40.0, Go 1.24), the version the owner's collectors run (moved to 0.139 by decision 66). The kind lab runs the `0.134.1` image: the v0.134.0 release has no binaries, and v0.134.1 rebuilt the same contrib v0.134.0 components | 0.135 (used until 2026-10-23); latest collector (needs Go 1.26) | Match the deployed collectors' behavior |
| 38 | Lineage across real processors: run them per item, with IDs and parents kept in an envelope outside `pdata` (Writer-monad style: each node returns outputs plus events) | Hidden ID attribute on each item; matching outputs to inputs by content | Exact matching, and processors can't strip or react to the metadata |
| 39 | Processing units: **item** and **metric** (all data points of one metric in one resource and scope). Adapters choose the unit from their config; an output in a metric group that matches no single input gets the whole group as parents | `unverified` for anything needing more than one item; `unverified` now, units later | Covers metricstransform aggregations and cross-point transform/filter statements in the owner's configs |
| 40 | resourcedetection values come from snapshot metadata: each collector instance's detected attributes are captured at recording time | Read them from Mimir; "present, value unknown" | Real values; a detector added by a PR gives `unverified` until a new snapshot exists |
| 41 | Kubernetes objects use the real API types (`k8s.io/api`, `apimachinery`, same versions as collector-contrib 0.134; 0.139's since decision 66) | Own minimal structs | Exact semantics; nodes, ConfigMaps and Deployments will be needed |
| 42 | Code layout: `internal/{lineage,unit,graph,kube,otelenv,collector,scenario,nodes/...}`, one package per node; nodes are built with their config and take data in `ProcessMetrics` | — | Mirrors the collector (typed pipelines, config at construction) |
| 43 | After the backend node, series are **Prometheus-shaped** `pmetric`: Prometheus name, all labels as data-point attributes, empty resource | OTLP-shaped, translated when queried | Matches what Mimir stores; rule outputs fit the same shape; trivial conversion for PromQL |
| 44 | Alerts are a small Go type of our own, the one exception to decision 35 | `plog` log records | Alerts have state over time and a fixed schema; no collector code runs on them, and Alertmanager needs plain label sets anyway |
| 45 | Prometheus and Alertmanager at the versions collector-contrib 0.134 uses (the same as 0.135) (Prometheus commit `419d436a447a`, Alertmanager v0.28.1; 0.139's since decision 66); OTLP → series uses Prometheus's own translator (`prometheusremotewrite`) | Mimir's fork of the translator (AGPL, can't be imported) | Real code; versions consistent with the collector pin |
| 46 | Coverage ignores values: rules (recording and alerting) are rewritten so comparisons become `bool` and `topk`/`bottomk`/`limitk`/`limit_ratio` pass their input through, then evaluated with the real engine; `for` is treated as met | Strip comparisons and evaluate the left side; explainer only | Owner's point: thresholds don't change *whether* a series is watched, only labels and matching do. The rewrite keeps the real engine as the check on the explainer. Whether thresholds are *realistic* (units, impossible values) is a separate, later check |
| 47 | Next after the thin slice: agent + gateway topology support, and real collector-contrib processor nodes with OTTL statement explanations; then test against a kind cluster running that topology | Stepped time; Loki/LogQL; dashboards | The owner's stack is agents + gateway, and the processors are where coverage silently breaks |
| 48 | kind lab (`dev/kind`, Tilt): collectors as plain manifests; Mimir + Alertmanager + a webhook sink as ground truth to compare otelcov's answers with; a small Python OTel SDK app as the vLLM stand-in; resourcedetection values captured by a second agent pipeline after it | OTel Helm chart or Operator; collectors only (no ground truth) or Mimir only; telemetrygen or real vLLM on CPU; deriving detections in the capture script | otelcov reads the same files that are deployed; real firing alerts check the predictions; full control over metric names and temporality; detection values come from the real processor |
| 49 | Report UI: one static, self-contained HTML page (`otelcov scenario -html`, and `compare -html` in the lab) showing a coverage matrix across scenarios, each pod's route (lineage) on the pipeline graph, and real vs predicted; no build step (Go `html/template`, plain JavaScript, data embedded as JSON) | A local web server (`otelcov serve`); both; a React app with a build step | Opens anywhere, works as a CI/PR artifact, nothing new to install |
| 50 | The report page embeds only what it shows: route signals and their copies, their events, the events the summary and diagnosis cite, and per-node event counts for the whole run | A shorter capture window in the lab; both | A real recording has an event per data point per node (30 MB for two hours of the kind lab); routes need a few dozen. The lab's capture stays as it is |
| 51 | The k8sattributes model is held to upstream's own tests for feature parity: the cases in collector-contrib's `processor/k8sattributesprocessor/processor_test.go` and `internal/kube/client_test.go` at the pinned version. How they're brought in and kept in sync is open (see Open questions) | Hand-written cases only (as so far) | The model is hand-written (decision 19), and checking it against the 0.134 source found a divergence the hand-written tests missed (see Known gaps). Contrib is Apache-2.0 like otelcov, so its tests can be copied with attribution; the AGPL clean room doesn't apply |
| 52 | Fix the known gaps first: correctness and reliability before new breadth | Not recorded (decided in a separate session) | Owner's priority |
| 53 | "Feature rich" means one full end-to-end workflow that delivers value immediately, not many features | Not recorded (decided in a separate session) | Owner's definition |
| 54 | Two reference stacks: the kind lab, hardened (init-container pod, k8sattributes `filter`, realistic Mimir config with `runtime_config` and non-OTLP limits) and run in CI on every PR against the real stack; and the upstream Helm charts unchanged (OTel Collector chart as daemonset + gateway, `mimir-distributed`, OTel demo app) as a slower acceptance test, e.g. nightly | Not recorded (decided in a separate session) | Owner's choice; reasons not recorded |
| 55 | Target workflow after the gaps: predict (PR gate with a coverage diff), confirm (post-deploy compare against the real stack), record (hashed inputs, a signed report, e.g. in-toto) | Not recorded (decided in a separate session) | Owner's choice; reasons not recorded |
| 56 | Bar for approaching design partners, all three: works unchanged on the upstream charts, the PR gate works end to end, a first signed evidence report | Not recorded (decided in a separate session) | Owner's bar |
| 57 | Requirements format A (see Requirements): `subjects` (kinds as shortcuts for OTel entities), `signal.metrics`, `reaches` with alert destinations (several receivers, receivers templated from the pod's labels, required alert labels) and dashboards, `must_not_reach`. Built first for pods only; the rest is accepted and reported `unverified`. Replaces the current format | B: named subjects and destinations, referenced by requirements; C: policies with `any`/`all`/`none`. For subjects: Kubernetes kinds only; OTel entities only. For owner labels: namespace labels; pod then namespace. Keeping the old format alongside | A keeps the report's "one route, one break" explanation and is the smallest step; B's named blocks can be added later without breaking A files, and C's `any`/`all` waits for real use to show the need. Pod labels are already loaded |
| 58 | Group matching in real processors: match outputs to inputs by start time, timestamp, value and data point attributes; when the processor changed the attributes, the only remaining input with the same timestamps and value; when several remain, match in order but mark it `unverified` (unless the outputs are identical), and report leftover inputs as `unverified`, not `dropped` | Run per data point when the config allows (pick the unit from the statements); both; a filter-only fix that evaluates conditions per input | Fixes the reproduced swap (filter dropping one of two equal points) for every processor, never guesses, and is a small change. Per-point units would need a list of cross-point OTTL functions that can drift |
| 59 | Transform statement explanations run the real transform processor: one processor per statement prefix (the statements up to it, groups and `conditions` kept) and, for a statement with a condition, one without the condition; the differences name the statement behind each change and what a skipped statement would have changed. Replaces the statement-by-statement replay with `pkg/ottl` | Extend the `pkg/ottl` replay (groups' `conditions`, context inference for statements without a block) and accept that transform-only functions stay unexplained; both | Covers everything the processor accepts, including transform-only functions and inferred contexts, with no OTTL semantics of otelcov's own to drift. Costs a processor per statement and quadratic runs per item, small for real configs |
| 60 | Renamed metrics, option 1 (name variants): a series is a selector near miss on `__name__` when its name has the same words as the selector's metric name apart from the suffixes Prometheus's OTLP translation adds (unit, `per_<unit>`, `total`, `ratio`; histogram `bucket`/`count`/`sum` must agree) and separators. The diagnosis follows it to Mimir's translation and to the last processor that changed the metric's name or unit | 2: follow lineage from the series back to its OTLP metric and compare with what the selected name would come from; both | Covers the reproduced case (suffixes turned off) and unit changes with a small, local check; option 2 also covers renames to other words but needs the rule explainer to see lineage, so it waits (Known gaps) |
| 61 | k8sattributes models every attribute upstream extracts, including labels and annotations from the pod, its namespace and its node, in upstream's order and precedence. Namespaces and nodes are new inputs, read from the scenario's cluster file | Pod-level attributes only (no namespace or node objects); also Deployment and StatefulSet objects | Owner's choice ("also namespace/node"). Unmodeled attributes were `unverified`, and upstream's defaults extract image name and tag, so default configs got `unverified` events. Deployment and StatefulSet objects wait (Known gaps) |
| 62 | Requirements can come from policies written in CEL. A policy is a subject, a predicate and an object: subjects are selected by a CEL expression over a pod's facts (namespace, labels), and the condition is a CEL expression over the facts otelcov computes for that pod (the alerts that fire for it, with their receivers, labels and source signals). The object can be named ("`VLLMMemoryHigh`") or quantified ("some alert reaching `{{ team }}-pager`"). Failures are diagnosed in three cases: a regression in a diff (explain the path that was lost), a near miss (explain the closest misses from recorded drops and routes), or unwatched (nothing selects the pod's metrics). Severity is block or warn. No estate graph (catalog integration, graph store, query API). Built after the k8sattributes `filter` fix and before the design-partner bar | Extending format A's YAML with `policies:`; Rego over otelcov's facts; a full estate graph with owners and tiers from a catalog; keeping hand-written requirements only | Owner's choice. Hand-written requirements can't see workloads nobody wrote one for; policies over labels can, without building a graph. CEL is familiar from Kubernetes admission policies and can't loop or recurse. Explaining a failed free-form expression is harder than with format A's fixed structure (see Open questions) |
| 63 | Versions track the collector-contrib release otelcov models: git tags `v0.<contrib minor>.<patch>`, so `v0.134.x` while pinned to collector-contrib 0.134 (decision 37) and a new minor when the pin moves; otelcov's own changes bump the patch. Released as tags only (`go install github.com/Anefu/otelcov/cmd/otelcov@v0.134.0`). `otelcov version` and every report (`otelcov` section) carry otelcov's version and the collector-contrib and pdata versions, read from the binary's build information (since decision 67, from the plugins' build information) | SemVer `v0.x` independent of the collector; CalVer; GitHub releases with binaries (GoReleaser); binaries plus a container image | Owner's choice. The version says at a glance which collector otelcov's answers are valid for. Before 1.0 a breaking change to otelcov's own formats (requirements, policies, report) can only show in the patch number, so the tag's notes must say so |
| 64 | Recordings are listed in the snapshot metadata (`recordings`), one per collector instance's tap, each with its `collector` (optional when only one collector has a tap) and Kubernetes `node` (optional). This replaces the scenario's `data.recording`. A run feeds each recording into its collector as the instance on that node | Listing recordings in the scenario file; one file per node by naming convention; keeping `data.recording` alongside the list (alternatives as recalled after a context reset) | Owner's choice. A daemonset agent's behavior depends on its node (k8sattributes `filter`, resourcedetection), so otelcov must know which agent received each line; the snapshot is where facts about the recording live. The kind capture already had one tap file per node |
| 65 | The topology's `env` takes `{fieldRef: spec.nodeName}` as well as literal values: the variable then holds each collector instance's own node, as the downward API gives it to a daemonset's pods. k8sattributes' `filter.node_from_env_var` reads it; `${env:VAR}` substitution only uses literals | Assuming `node_from_env_var` always names the instance's node; per-recording env values in the snapshot metadata (alternatives as recalled after a context reset) | Owner's choice. It says what the collector's manifest says, so the topology stays the place for collector facts, and a missing variable is reported rather than assumed |
| 66 | Move the pin to collector-contrib **0.139** (core v1.45.0/v0.139.0, `pdata` v1.45.0, Go 1.24), with Prometheus v0.307.1 (3.7.1), `prometheus/common` v0.67.2, `otlptranslator` v1.0.0 and Kubernetes API types v0.34.1, the versions contrib 0.139 uses; Alertmanager stays v0.28.1. The first release is `v0.139.0` (decision 63 unchanged). The kind lab runs the 0.139.0 image | Tag `v0.139.0` on 0.134 code, with the tag meaning the highest collector version otelcov's answers hold for (changing decision 63's rule); keep Prometheus 3.5 (amending 45); keep Kubernetes 0.32 (amending 41) | Owner's choice. A review of collector-contrib 0.135–0.139 (changelogs, and code of every modeled component) found no change in behavior for configs 0.134 accepts, only added settings, so answers hold for collectors 0.134–0.139 and the tag says what otelcov is built against. With the dependencies moved, every golden report stayed the same. Prometheus 3.7's translator needed the Mimir node to collect series from an appender and Mimir's label-name defaults set explicitly (otlptranslator v1's defaults differ); rule files are parsed with UTF-8 names, as before. 0.140 is the first release whose changes otelcov doesn't model (see Collector versions under Gotchas) |
| 67 | Plugin design (the owner's draft of 2026-11-02, settled): stages are plugins with one interface (`Kind`, `Fidelity`, `Configure`, `Apply`); the core runs the graph, follows lineage and reaches verdicts. **Fidelity per stage, backed by conformance**: a reimplementation counts as real when its conformance tests against the real component pass at the deployed version, otherwise "covered (modelled)"; unknown stages are unmodelled pass-throughs (`unverified`). **gRPC subprocesses now**, one plugin binary per upstream version. **Live mode is a rolling replay** of the last window with fresh stage instances. The first interface covers **stages, sources (recordings and inventory), report outputs and failure-mode packs**. Replaces decision 22 | Fidelity: any non-real stage gives "covered (modelled)"; fidelity per lineage event, counting only stages the path depends on. Boundary: in-tree Go with a protocol-ready interface first (the draft's first step); WebAssembly. Live: streaming stages that keep state across batches; deciding later. Scope: stages only, or a subset | Owner's choice. Separate binaries per upstream version remove the one-binary-one-version limit (a collector upgrade or a mixed-version rollout can be modeled in one run) and decouple Go toolchains (contrib 0.166 needs Go 1.26). Conformance keeps reimplementations like k8sattributes from making nearly every answer "modelled" while staying honest about untested ones. A rolling replay keeps live and replay on one code path. Sources and outputs are what running live needs |
| 68 | Plugin details: **reviewed range** (a plugin declares the versions it has been checked against, like 0.134–0.139 today; inside the range it counts as built for the deployed version, outside it paths are `unverified`); **one stage plugin per collector distribution** and version (otelcol-contrib 0.139, or a team's own builder distribution with its component set), plus Prometheus and Alertmanager plugins; **`hashicorp/go-plugin`** as the process framework; **`covered_simulated` merges into "covered (modelled)"**, with the reasons listing the stages and sdk-env simulations the path depends on | Mismatch: "covered (modelled)"; `unverified` for any version without its own build. Packaging: per upstream project; per component. Framework: a launcher of otelcov's own (handshake over stdio, gRPC on a Unix socket). Keeping both statuses | Owner's choice. A reviewed range turns reviews like decision 66's into plugin metadata, so small upgrades don't need a new build, and anything outside stays honest. Distributions match what teams deploy, custom builder distributions included. go-plugin is mature (Terraform, Vault, Packer) and gives handshake, health and logs; MPL-2.0 is file-level copyleft and fine as a dependency of Apache-2.0 code. One "modelled" status keeps the verdicts simple; the reasons carry the detail |
| 69 | Plugin details: the deployed **version is a topology field** per collector (distribution and version); a reimplementation **passes conformance when the ported upstream test cases** at that version pass (decision 51); **config sources are plugins** (where configs come from, a rendered folder or the live system, is defined by a source plugin, in replays and live mode); **failure-mode packs** can mutate config, pods or recorded data | Versions: the image tag in rendered manifests; both, cross-checked. Conformance: differential runs against the real component; both. Live configs: a rendered folder written outside otelcov (decision 27 as is); fetchers built into otelcov. Packs: config and pod mutations only; data mutations only | Owner's choice. A topology field is explicit and reviewed like the rest of the topology. Ported cases are cheaper than running real components with fake APIs and build on what exists (decision 51). Source plugins keep fetching out of the core while letting live mode read the live system; a rendered folder is one such plugin |
| 70 | Fidelity decides negative verdicts too: a drop is "not covered" only when everything it depends on is real or conformance-tested; when it depends on an approximation (or an untested reimplementation, or an sdk-env simulation) it is "not covered (modelled)"; when it depends on an unmodelled stage it is `unverified`. A drop depends on an unmodelled stage before the break (it could change anything) and on the stages that decided the attribute behind the missing label (the chain the diagnosis follows), including an `unverified` event on that attribute. Built together with decisions 67 and 68's verdicts | Any uncertainty before the drop makes it `unverified`; only uncertainty that could explain the drop (without the fidelity statuses); scoped unmodelled stages (a refused setting declares what it might change); leaving it as a known gap | Owner's choice. Positive and negative verdicts follow one rule, and a stage otelcov can't model no longer produces a confident "not covered" |
| 71 | Fidelity of stages otelcov builds itself: the **Mimir model** (Prometheus's OTLP translator configured from Mimir's limits) passes conformance by **differential runs against real Mimir** in CI (over its API; Mimir's own tests are AGPL and can't be ported), and until that suite exists it counts as an untested reimplementation; **resourcedetection counts as real** (it applies what the real processor detected at recording time); **batch and memory_limiter count as approximations** (batching and load shedding aren't modeled), so no path through them can be plain "covered" | Mimir: treat as real (the upstream translator Mimir forks); accept it as modelled for good. resourcedetection: a reimplementation that needs conformance tests. batch and memory_limiter: real (passing data through is exact for what otelcov checks) | Owner's choice |
| 72 | The Mimir model's conformance suite (decision 71): the backend's deployed **version is a topology field**, as for collectors; the suite runs real Mimir at **the ends of a tested range, 3.0–3.2 (3.0.0 and 3.2.6)**, and any version in the range counts as tested; its inputs are **generated cases** written for the suite (each modelled limit, each metric type and edge case: histograms, summaries, units, odd attribute names, delta temporality, no `service.name`, suffixes on and off); a pass needs the **stored series' labels and samples** to agree (`target_info` included); CI runs it **nightly and on pushes that touch the Mimir model or `go.mod`** | Versions: one pinned version (3.2.3) whose pass covers any deployed Mimir; a topology version and a list of tested versions; ranges 3.2 only, or 2.17–3.2. Inputs: the fixtures' traffic to Mimir; both. Match: labels only; labels, samples and which inputs Mimir refuses. CI: every push and PR; manual only | Owner's choice. A range like the collector plugin's reviewed range keeps runs few while covering all of 3.x; generated cases compare shapes the fixtures never send (a fixture-only suite would certify histograms untested); samples matter to rules that compute on values |
| 73 | What the Mimir suite found at 3.0.0 and 3.2.6, settled: **target_info is compared by what queries see**, its labels and latest sample (Mimir writes its samples per OTLP request, from the resource's first to its last point and every 2.5 minutes between; the model translates each point on its own and writes one per point; which points share a request depends on batching, which otelcov doesn't model); **native histogram samples are modelled**: exponential histograms become native histogram samples in the model, in series items and in otelcov's rule engine, and the suite compares them | target_info: make the model write it as if each resource's points arrived in one request (still differs over several requests); have the suite send one point per request (exact match, unrealistic requests). Native histograms: keep their labels and mark their samples `unverified` | Owner's choice. Queries look at a series' latest sample within the 5-minute lookback, and both have one at the resource's latest point. Everything else agreed at both ends: names, attributes, every modelled limit, classic histograms, summaries, delta rejection, duplicate timestamps, special values |
| 74 | Mimir configs as deployed: **every per-tenant limit is classified** for the tested range (3.0–3.2) instead of refusing any limit otelcov doesn't model: limits that can't change coverage are ignored; load, timing and size limits a replay can't see are **assumed met, and the report says so**; limits that change what's stored or how rules run but aren't modelled make answers through the backend **`unverified`, naming the limit**, unless set to Mimir's default; unknown limits are `unverified` too. **Runtime config is read**: the topology names the backend's runtime config file and tenant, and that tenant's overrides apply over the config's `limits` | Keep refusing, with a reviewed ignore list (load limits assumed); check only `otel_*` and `promote_otel_*` and ignore the rest; runtime config later | Owner's choice. Real configs set many limits; refusing them stops every real run, and ignoring them could hide a limit like `drop_labels` that removes the label a rule needs. Marking follows decisions 67 and 70. Most deployments keep per-tenant limits in a runtime config |
| 75 | Remote write to Mimir: the collector plugin runs the **real `prometheusremotewrite` exporter against a remote-write endpoint inside the plugin** that records what it receives (otelcov swaps out the endpoint, queue, WAL and auth, which don't change content); **one `mimir` backend type** takes whatever its joins send (OTLP through Mimir's OTLP translation, remote write as sent), OTLP-only limits apply only to OTLP, and the old `mimir-otlp` name is dropped; the **differential suite covers the remote-write path** too, at 3.0.0 and 3.2.6 | Exporter: call the translation function the exporter calls, with settings built from its config (otelcov's own glue, a reimplementation). Backend: a separate `mimir-prw` type beside `mimir-otlp`. Suite: count the remote-write path as untested for now | Owner's choice. The owner's stack writes to Mimir with remote write. Running the real exporter keeps every setting that shapes series (suffixes, target_info, resource_to_telemetry_conversion, external labels, RW2) in real code; one backend type matches one Mimir receiving both |
| 76 | Collectors 0.134–0.136 get **a collector plugin built from contrib 0.134**, beside the one built from 0.139, and the host picks the build whose reviewed range holds the deployed version: from contrib 0.137 the remote-write exporter names some labels differently (repeated separators collapse, target_info keeps a leading underscore, names that become only underscores are refused), so one 0.139 build can't speak for 0.134. **Built as Go modules with a shared kit** (2026-12-02): the core, `internal/kit` (shared code, requiring contrib 0.134's versions), `pkg/plugin`, the plugin's code (`internal/plugins/otelcolcontrib`, requiring contrib 0.134 as the lowest) and one small build module per contrib version that pins it; `go.work` holds all but the 0.134 build | Tell the plugin each collector's version and mark series whose names the old rules would name differently `unverified`; rename them the old way (modelled); model remote write for 0.137–0.139 only. Build mechanism: one source tree with a second `go.mod` (`-modfile`) and build tags; a generated copy of the plugin's code as its own module | Owner's choice. The old version's own code is the reference, not otelcov's reading of it (an independent oracle); upgrades will need per-version builds anyway. Modules: a conventional Go layout without generated code, where each build's versions are only what it requires |
| 77 | The evidence report (decision 55's record step, and the rest of decision 56's bar), after remote write: a PR gate diffs coverage before and after a change on the same recording; **a difference is intended only when a reviewer acknowledges it** in the PR (no intent stated up front), otherwise unrequested; **unproven** marks differences, or unchanged answers, that **rest on modelled or unverified steps**, and changes to config (a statement, rule or route) that **no recorded data reached**; the report carries **every input hashed in an in-toto statement, unsigned for now** (signing when a partner asks). Built after remote write | Intent: a file in the change, protected like policies; a block in the PR description. Signing: Sigstore keyless in CI (public transparency log); an own key. Order: report first | Owner's choice. The report is the first instance of a family of behavioural-evidence tools (past vs present); remote write first so otelcov can run on the owner's stack |
| 78 | The PR gate's mechanics (decision 77): `otelcov gate` runs each scenario on **two checkouts** given as directories (`-base`, `-head`), so otelcov never runs git; both runs use the head's recording and evaluation time. **Acknowledgements come from a file** (`-ack`, finding IDs, who, when) for now; wiring it to pull requests comes later. **The gate fails on unrequested and unproven findings** until acknowledged: differences, unchanged answers the change reaches through a model, config no recorded data reached, removed or edited requirements. Both runs check **both checkouts' requirements**, merged by ID. **An unchanged answer is unproven only where the change reaches a step it rests on that otelcov models, simulates or can't model** (the changed component is that step, or data flows from it there): the owner asked for the best option, and this is otelcov's pick | Base: otelcov reads git (`-base origin/main`); two scenario files. Acks: a comment command read by a GitHub Action; an approving review after the latest report. Blocking: any unrequested change, gains included, unproven reported only; unrequested losses only. Requirements: the PR's for both runs; each run its own. Unchanged answers: every one resting on a model (decision 77 read literally); none | Owner's choices, except the last. Two checkouts keep otelcov independent of git and any CI; the ack file keeps the core platform-neutral. Merged requirements show a removed requirement instead of dropping it silently. With batch in nearly every pipeline, counting every modelled unchanged answer would make every change need an acknowledgement; a model that gets the same config and data in both runs gives the same result in both, so only answers the change reaches through a model can differ unseen. Differences keep decision 77's rule: any model either answer rests on is listed |
| 79 | Releases are **binaries on GitHub releases**: on a `v*` tag a workflow builds the CLI and both plugin builds for linux and darwin (amd64, arm64), one archive per platform with LICENSE, README and third-party notices, a checksums file, **signed build provenance** (GitHub artifact attestations, Sigstore keyless, public transparency log), and publishes the release with the tag's message as notes. The first is **v0.139.0, now, as a preview** (a pre-release; v0 releases are pre-releases). Replaces decision 63's tags-only `go install` | `go install` from per-module tags (six tags and three commits per release, since the module split); binaries plus a container image for CI. Version: own SemVer (v0.1.0). Timing: after a kind lab run at collector 0.139; after decision 56's bar. Provenance: checksums only, signing later | Owner's choices. Since decision 76 the go.mod files point at local folders and the plugins are separate modules, so `go install …@tag` no longer works. One download with the plugins already next to the CLI; provenance from the first so partners can check what they run. Decision 63's version rule stays: the newest collector-contrib modeled |
| 80 | **Upgrade harness: model every collector-contrib version from 0.130 to 0.166** (owner, 2026-12-08), for the owner's upgrade from 0.131 to 0.165 and any version they stop at on the way. Real code comes from **plugin builds at 0.131, 0.134, 0.139, 0.145, 0.152, 0.160 and 0.165** (proposed, not yet confirmed), each serving a range of deployed versions ([docs/collector-versions.md](docs/collector-versions.md)); 0.131 and 0.165 are built exactly, the others at the top of their range. The **k8sattributes model is versioned**: it switches behaviour by the deployed version at each version where upstream's changed, and is held to upstream's tests at those versions (decision 51) | Builds for 0.131 and 0.165 only; a build per version where real code changes (about 22). k8sattributes: one model for all versions, with version differences reported as unverified | Owner's choices (ranges: "Full coverage 0.130–0.166"; k8sattributes: "Version the model"). The review of 0.130–0.166 (docs/collector-versions.md) found real-code changes on the metrics path in about 22 versions, so ranges keep the changes that alter which series reach a backend for common configs at their edges (0.137 label names, 0.146 scope labels, 0.153 `error_mode`, 0.161 `set` with missing values) and list what differs inside each range. Builds from 0.146 need Go 1.25 and from 0.160 Go 1.26, which the dev workspace doesn't have, so those are built and tested in CI only |

## Defaults in the fixtures, not yet confirmed by the owner

Treat these as open; ask before building on them.

- **Pod association for replays**: the tap runs `k8sattributes` in `passthrough` mode so recordings carry `k8s.pod.ip` (a file has no client connection). Alternative: SDKs set `k8s.pod.uid` via the downward API and the tap stays processor-free.

Chosen while building decision 47 (the owner was away); each is easy to change:

- **Topology file additions**: `tap` names the tap pipeline (the draft had `tap: true`); `env` gives values for `${env:VAR}` references (unresolved ones stay as written and give a warning; `{fieldRef: spec.nodeName}` values are decision 65); `feature_gates` per collector.
- **Validation severities** (see Topology). **This deviates from decision 26**, which says validation failures make paths `unverified`: missing configs, joins from undefined or unused exporters, and conflicting feature gates are **fatal** instead, because the run can't model those collectors at all. Mismatched ports and protocols follow decision 26 (`unverified`).
- **Conflicting feature gates are fatal**: one otelcov process has one gate registry, so two collectors can't have different settings for the same gate.
- **Bad joins still pass data**, with an `unverified` event per item, so problems further down the path are still found.
- **Fan-out copies**: new `c` IDs, node `topology`, action `derived`; the first branch keeps the original IDs. `exported` is a new action for external exporters.
- **Processor node names**: `<collector>/<processor id>`, with the pipeline added only when the processor is shared by several pipelines.
- **memory_limiter is a pass-through**, like batch. Under real memory pressure it refuses data; that's runtime state, not config.
- **transform, filter and metricstransform always run in the metric unit**, rather than choosing the unit from their statements (decision 39 allows either). Item-level behavior is the same; it only costs precision when a group's outputs can't be matched to single inputs.
- **resource_detection snapshot format** (see Snapshot metadata), keyed by collector then processor ID, with the processor's config recorded so changed detector settings give `unverified`. A gateway's values should be under `*`: per-node keys are looked up by the *app* pod's node, which is only right for daemonsets.
- **Statement explanations**: a `skipped` statement is hidden when another statement set the same attribute, so the diagnosis doesn't blame a statement that didn't matter.

Chosen while building decision 67 (the first stage plugin):

- **The protocol's details** (the proposed default for "data across the boundary"): units as OTLP protobuf; lineage values, details and resources as JSON decoded with `json.Number`, so reports read exactly as before; the core hands each Apply call the next `c` number and the plugin reports how many it used, so IDs stay one sequence; units go in batches of up to 64 MB, in order (processors run per unit, so batching doesn't change results).
- **One plugin process per run**, started when the run needs it; `Init` once per process, with the feature gates of every collector it models (process-wide, as in the collector).
- **Where plugins are found**: `-plugins dir`, else `$OTELCOV_PLUGINS`, else next to the otelcov binary; files named `otelcov-plugin-*`. Tests build the plugins first (`internal/plugintest`).
- **No `distribution`/`version` in the topology is `unverified`**, with a problem, rather than fatal or a default version.
- **Fidelity as declared by the otelcol-contrib plugin**: real processors `real`; k8sattributes `reimplementation` with conformance (its ported upstream cases pass); resourcedetection `real` (decision 71); batch and memory_limiter `approximation` (pass-through).
- **Reports' `otelcov` section** lists the plugins a run used (`plugins`: distribution, version, reviewed range, modules) instead of `collector_contrib` and `pdata`; `otelcov version` lists the installed plugins.
- **The public API is `pkg/plugin`** (handshake, `Serve`, `Start`) and `pkg/plugin/pluginv1`, so plugins can live in other repositories later; conversions (`internal/pluginwire`) stay internal.

Chosen while building decision 74 (Mimir limits as deployed):

- **Where each limit goes**: the classification in `internal/nodes/mimir/limits.go` is otelcov's reading of each limit's flag help and name, checked by the suite only for the limits it sets. Ruler rule-count limits are assumed (Mimir refuses an oversized rule group when it's loaded, which someone would see); `ruler_evaluation_delay_duration` is assumed; Mimir's Alertmanager's config, template, firewall and notify-hook limits are ignored (delivery, not routing); HA tracker settings are ignored unless `accept_ha_samples` turns it on; `reduce_native_histogram_over_max_buckets` is ignored unless `max_native_histogram_buckets` is set; `metric_relabeling_enabled` (3.0) is ignored, `metric_relabel_configs` unmodelled.
- **Mimir's label limits are modelled, not just classified**: their defaults always apply, so a series over 30 labels was silently kept before. The `error` strategy's refusal is modelled; `truncate` and `drop` (hashing) are `unverified`. Counting rules (`__name__` counts, `_info` suffix, bytes) come from the suite's label-limits cases, which agree at 3.0.0 and 3.2.6.
- **The assumption is a `warning` on every run**, once per Mimir backend, since Mimir's defaults apply even when the config sets none; it lists the assumed limits the config or overrides set.
- **A value equal to Mimir's default counts as unset** for unmodelled limits (`drop_labels: []` changes nothing); defaults are the same in 3.0 and 3.2.
- **Unknown limits are `unverified`, not errors**: e.g. a limit from a newer Mimir. Mimir itself refuses misspelled limits.
- **One runtime config file**: Mimir can merge several (comma-separated, left to right); render them into one for otelcov. Its `ingester_limits` and `distributor_limits` are assumed; `multi_kv_config` is ignored.
- **The tenant is a topology field**; reading `X-Scope-OrgID` from the exporters' headers would be the alternative. With multitenancy off, Mimir's no-auth tenant wins over the field.
- **Suite**: the model side now loads its limits with `Load` from the very files Mimir runs with (config plus runtime overrides, per tenant). Two more limit sets: `label-limits` (12 labels, 15 for info series, names of 20, values of 40) with a `label-limits` input at and over each, and `ignored-and-assumed` (21 ignored or assumed limits away from their defaults), under which nothing stored may change.

Chosen while building the gate (decision 78):

- **The base run uses the head's evaluation time and scenario name**, besides its recording, so both runs are named and timed alike in the evidence.
- **A scenario missing from the base checkout is an error**, rather than a list of new answers to acknowledge.
- **A difference includes the place an answer breaks or the receiver it reaches**, not only its status.
- **Granularity**: a transform processor is one component (data reaching it reaches every statement, which is tested on it); a route is reached when an alert reached its parent, so it was matched against the route.
- **The over-approximation in "reaches"**: a change upstream of a model counts even when this answer's own data took another branch to it.
- **Not modeled pipelines**: changes only non-metrics or recording pipelines see are `info`, never blocking (otelcov doesn't check traces or logs; a spanmetrics connector's changes land here).
- **Topology hashes**: a change that edits a config without updating the topology's `sha256` gets the usual warning, listed under the evidence's `problems`.

Chosen while building remote write (decision 75):

- **The exporter stage merges identical series within a run**, keeping the first sample at each timestamp, as Mimir keeps the first; Mimir's node merges again across stage batches and with OTLP series.
- **Settings the stage replaces**: `endpoint`, `tls`, `auth`, `proxy_url`, `headers`, `compression`, `wal`, `remote_write_queue`, `retry_on_failure`. Unresolved env references elsewhere in the exporter's config make its items `unverified`.
- **An exporter otelcov can't run stops the data**, `unverified`, rather than passing OTLP items to the backend (Mimir's OTLP translation would be the wrong model).
- **Endpoint and tenant checks** in validation (see Topology): path substrings `/api/v1/push` and `/otlp`, and `X-Scope-OrgID` against the backend's `tenant` when both are given, as `unverified` joins.
- **The flow graph notes the exporter stage** with the plugin's note ("the real exporter: what it sends is what the backend receives").
- **Suite**: six remote-write inputs (`rw_cases_test.go`: numbers and special values, names, label values, native histograms, a series over time, label limits), each sent as remote write 1.0 and 2.0 under every limit set: 96 more cases at 3.2.6 (184 in all) and 72 at 3.0.0 (138). No input has a sample older than one before it, since `out_of_order_time_window` decides those and is assumed (decision 74).
- **Fixtures**: scenarios 10–12 in `testdata/agent-gateway` run the gateway as collector 0.139.0 with `prometheusremotewrite/mimir` (`resource_to_telemetry_conversion` on, `external_labels: {env: staging}`), a PR turning the conversion off, and 04's init-container PR through remote write.

Chosen while building the Mimir conformance suite (decisions 72, 73):

- **Fixture topologies run Mimir 3.2.3**, the kind lab's, so their Mimir model is tested and breaks at rules are plain `not_covered`.
- **A backend without a version** gets an untested Mimir model, with "the topology doesn't say which Mimir version runs" in its stage note; it isn't a topology problem.
- **One Mimir process for the whole suite**: a tenant per input and set of limits, the limits as runtime-config overrides; samples lie in the minutes before the run (Mimir refuses future ones).
- **Limits a Mimir version doesn't have are skipped there**, found from its `-help-all` flags (the label-name limits at 3.0.0); a 3.0 Mimir would refuse a config with them anyway.
- **Push answers are logged, not compared** (decision 72 left refusals out); what's stored decides.
- **Stale markers**: the model's are compared as "the series ended", checked with an instant query, since the query API never returns stale markers.
- **CI paths**: "touching the model" means `internal/nodes/mimir/**`, `internal/kit/unit/**` (series items), `go.mod`, `go.sum` and the workflow itself.
- **Series items keep native histograms** in an exponential histogram metric of the series' name, holding Prometheus's histogram rather than OTLP's: scale is the schema, offsets are Prometheus bucket indexes, counts are float64 bits (PromQL's counts are floats), flags hold the counter reset hint, exemplar values the custom bucket bounds. A series without samples keeps its labels in the gauge's metadata (before, it lost them).
- **A histogram series' lineage value** is the latest histogram in Prometheus's text form (`{count:7, sum:12.5, …}`); `unit.LastValue` gives its count.

Chosen while building fidelity in verdicts (decisions 67, 68, 70, 71):

- **Status names and order**: `covered_modelled` and `not_covered_modelled`; with several destinations, not covered beats not covered (modelled), which beats unverified, then covered (modelled), then covered. A pod with several recorded signals is covered by its first plainly covered one, else its first covered (modelled) one.
- **Exit status 1 for `not_covered_modelled` too**, so CI gates don't loosen while the Mimir model is untested. compare treats the modelled statuses like their plain ones.
- **Stages that record no fidelity count as real**: source, sdk-env (its simulations count per event), rules, alerts and routing (Prometheus's and Alertmanager's own code, though still in the core).
- **A break also depends on the modelled stage that made the dropped signal**, even when the diagnosis' chain doesn't name it (e.g. "no resource attribute is promoted to `team`" is a claim about the Mimir model). Decision 70 names only the chain.
- **An unverified break keeps its diagnosis**, explanation plus hints, with "Steps on the way that otelcov can't model might change this, so the answer is unverified." added. Alternative: drop the diagnosis, as for an unverified stop event.
- **Plugin stage fidelity**: the fidelity Configure returns for the instance, else the component's from Describe; conformance from Describe; a stage the plugin can't model is unmodelled; a plugin that gives no fidelity counts as an untested reimplementation.
- **Where a path's events stop counting**: at the point the next path signal was made (events and crossings are numbered in one sequence; a stage's events on its inputs come before the signals it makes). This also narrows `unverified_by` for covered paths, which used to count events a signal got after a copy of it took the path; no golden report changed.
- **Report and page**: `modelled_by` (stage names) and a report-level `stages` map describing them; `simulated_by` stays. The page shows modelled answers in the status color with a dashed edge, rings modelled stages in purple on the route, and lists them in the notes; the CLI prints one `modelled:` line per answer, grouped by kind.

Chosen while building decisions 64 and 65 (k8sattributes `filter`):

- **Node unknown → look up on every node, `unverified`**: when the filter's node can't be resolved, a matched pod still gets its attributes, plus an attribute-less `unverified` event; a pod that matches on no node gets no such event, since the node can't change that. Alternative: make the whole node `Unsupported`.
- **Unselectable field keys make the node `Unsupported`**: the API server rejects them, so the real processor's pod watch keeps failing; otelcov doesn't model what the processor does then.
- **Skipped pod attributes when no pod is associated**, with `detail.association` (`no_identifier`, `no_match`, `ignored`, `filtered` with `filter`, `pod_node`, `watched_node`), and hints per case.
- **The kind lab's agents run with `filter.node_from_env_var: K8S_NODE_NAME`** (decision 54), and the capture writes `recordings/<node>.otlp.jsonl` with the node per recording.
- **Golden reports leave out the `otelcov` section** (the report's field is a pointer; `-update` clears it).

Chosen while building decision 61 (k8sattributes namespaces and nodes):

- **Cluster file**: the scenario's `config.pods` file can also hold Namespace and Node objects, in one List (as `kubectl get pods,namespaces,nodes -o yaml` writes it); other kinds are an error. The kind capture writes it that way, and apps what-ifs keep the namespaces and nodes. Alternative: separate `namespaces:` and `nodes:` files.
- **A missing Namespace or Node object is `unverified`**, whether the file has none or only lacks that one, rather than "no labels": a pod's namespace and node always exist in a cluster, so a missing one means the file is incomplete.
- **`k8s.pod.start_time` is written in UTC.** The processor formats the time in the collector's time zone, which is UTC in the usual container images.
- **`$$` in collector configs is `$`**, as the collector's resolver does (e.g. a k8sattributes `tag_name: $$1`).

Chosen while building the kind lab (decision 48):

- **`snapshot_pipelines`** as the topology field naming the agent's detection pipeline.
- **Pods from newer clusters** load with unknown fields ignored and reported as a `warning`. kind's node images can be newer than otelcov's 1.34 API types (decisions 41, 66), so strict loading would refuse every real capture. Alternative: make those paths `unverified`.
- **The report's `topology` section is now `problems`**, since unknown pod fields go there too.
- **Mimir config**: only the `limits` section, `multitenancy_enabled`, `no_auth_tenant` and `runtime_config.file` are read; for limits, see decision 74 and its defaults below.
- **Capture**: the snapshot's `eval_time` is the recording's last data point timestamp (rounded up to the second). A cut-off last line in a tap file is skipped. Each capture replaces the previous one.
- **compare's verdicts**: covered (modelled or not) agrees only if the alert is routed to the required receiver; not covered (modelled or not) agrees if there's no alert in the ruler or Alertmanager; unverified is `n/a`. Only scenarios whose collector configs equal the deployed ConfigMaps are compared.
- **kind-only settings**: the alert threshold is `> 0` with `for: 1m`, the rule interval is 30s, and Alertmanager waits are short, so the real stack answers within minutes.
- **Apps what-ifs in the lab** (`dev/kind/snapshot/whatif.go`): a manifest's Deployment templates are applied to the captured pods they own (ReplicaSet `<deployment>-<pod-template-hash>`). Only container env/envFrom and pod labels change; a template with a different set of containers is refused. This is a first, lab-only answer to the open question on PR what-ifs for Deployment templates.
- **compare and replaced pods**: a pod that no longer exists gives `n/a` (capture again). A pod that exists but has no series in Mimir is a disagreement when otelcov said covered.

Chosen while building the report page (decision 49):

- **Design**: one plane separated by rules, Atkinson Hyperlegible Next and Mono (loaded from Google Fonts, with system fallbacks offline; contextual alternates off so IDs render as typed), status colors always paired with words, light and dark. The route is drawn as a strip map rather than a free-form graph, because the flow is mostly a chain; side branches (e.g. copies to `debug`) get an elbow.
- **What the route shows**: the requirement's path signals plus copies made from them. A node is on the route if the signal acted there or it lies between such nodes, so pass-through processors appear hollow. The page opens on the URL's `#scenario|requirement|pod`, else the first result that isn't covered.
- **Report schema details**: signal ID prefixes (`s`, `p`, `r`, `a`), field names. (The `covered_simulated` status chosen here merged into `covered_modelled`, decision 68.)
- **Repository layout**: fixtures in `testdata/` (Go convention).

## Planned for later

- **Stepped time** (`for:`, `rate()` over real timestamps), when a check needs it.
- **Resolve dashboard variables** by running their own queries against the data.
- **Built-in fetchers** (Helm render, ConfigMaps, Mimir ruler, Grafana API).
- **Deterministic topology discovery** in code, next to the skill.
- **More stacks**: plain Prometheus (OTLP receiver, remote write), other backends and consumers, other collector deployment patterns (sidecars, load-balancing exporter, queues like Kafka between collectors).
- **OTel Weaver live-check** as a possible source-side node (does the app emit what its schema says?).

## Known gaps

- **The gate's acknowledgements are a file**: nothing gathers them from pull request reviews yet, nothing signs the evidence, and there's no page or PR comment for it (decision 78).


- **A metric renamed to other words leaves no trace** (found 2026-10-24, narrowed by decision 60): a series under another name for the selector's metric is a near miss only when the words are the same apart from translation suffixes and separators. A rename to other words (a `metricstransform` or transform `set(metric.name, ...)` rename, `process.memory.used` for `process.memory.usage`) and suffixes from units outside the translator's unit map (`{requests}` is dropped, but `items` becomes `_items`) still leave the selector ignoring the series like any unrelated one: the pod comes out `unverified`, "the signal reaches no alert and nothing explains why". Possible fix: count a series as a near miss when it comes from the same OTLP metric as the selected name would, following lineage back to the recorded metric.
- **k8sattributes without ReplicaSet, Deployment and StatefulSet objects** (decision 61): upstream reads the Deployment of a pod from its ReplicaSet object; otelcov derives the name from the ReplicaSet owner and the pod's `pod-template-hash` label (Kubernetes names a Deployment's ReplicaSets `<deployment>-<hash>`), and reports `k8s.deployment.uid` (and, without Job objects, `k8s.cronjob.uid`) as `unverified`. Labels and annotations `from: deployment`, `statefulset`, `daemonset` or `job` make the node `Unsupported`. Loading those objects from the cluster file, like namespaces and nodes, would close this.

## Open questions

- **Policies in CEL (decision 62), details to settle before building**:
  - **The facts model**: what a pod's facts contain (namespace, labels, alerts that fire for it with receivers, labels and source signals; maybe the path's unverified events), and whether facts for nodes, workloads and namespaces come later.
  - **Explaining failures**: otelcov needs to know which alert to diagnose. Expressions of a recognizable shape (`pod.alerts.exists(a, ...)` with conditions on the alert) can be explained with the three cases; anything else falls back to "policy failed" plus the pod's facts. Alternatively, restrict policies to that shape.
  - **How `unverified` counts**: a pod whose path is unverified neither passes nor fails a policy.
  - **Exceptions**: with an owner, a reason and an expiry, in the policy or in a separate file.
  - **Where policies live, and protecting them**: out of an agent's reach (e.g. CODEOWNERS), so a change can't pass by loosening its policy.
  - **Format A requirements**: kept alongside, or expressed as policies with a named object.
  - **Dependency**: `github.com/google/cel-go`, vendored through the CI round trip.

- **Plugin design, details to settle before building** (decision 67 settled the shape):
  - **Conformance results**: how a plugin reports which versions its ported cases pass for (metadata from CI), and how the ports are kept in sync with upstream (decision 51).
  - **Building a distribution's plugin**: from its builder manifest, like the collector's own builder, so custom distributions get one too.
  - **Live mode**: window length and cadence, output metric names.
  - **Failure-mode packs**: the mutation format, and how results are reported.
  - **Migration**: the collector distribution is done (decision 67's first step); still in the core: source, sdk-env, Mimir, rules, alerts and routes. In what order they move.

- **Bringing upstream k8sattributes tests in and keeping them in sync** (decision 51). Cases are ported for now (`internal/nodes/k8sattributes/upstream_test.go` for container identification, `upstream_attrs_test.go` for pod, container, namespace and node attributes and image parsing, each naming its upstream file, test and case); what keeps them in sync is still open. Upstream tests come in two layers: `processor_test.go` feeds the processor pre-built cache entries (`kube.Pod{Containers: ByName/ByID}`), and `internal/kube/client_test.go` checks how a Kubernetes pod becomes those entries. otelcov's model goes from a pod straight to attributes, so each case has to be translated, and Go can't import another module's `_test.go` files or `internal/` packages, so the tests can't be called directly. Options:
  - **Port with provenance, plus a drift check**: each case keeps the upstream file, test and case name and the version; a test reads the upstream test files from the Go module cache at the pinned version (module downloads include `_test.go` files) and fails when their hash differs from the one recorded at the last port, naming the changed tests, so a version bump forces a re-port.
  - **Reference the upstream files directly**: no copies; our tests point at upstream cases by name and the module-cache files are the source of truth. Still needs each case translated in code, so in practice it's the drift check without the copies.
  - **Differential testing against the real processor**: run the real k8sattributes processor too (it needs a Kubernetes API, e.g. a fake API server serving the pods) on the same inputs, including every upstream case, and compare outputs. The real code is the oracle and stays in sync with the pin by itself; the most work.

- **PR what-ifs on Deployment templates**: fixtures keep pod names and IPs stable. A real PR changes a template, so the checker must map recorded pods to their owner and apply the new template.
- **LogQL evaluation**: when and how to evaluate line filters and parsers (`|= "error"`, `| json`); until then they're `unverified`.
- **Snapshot metadata contents**: pod specs and resourcedetection values today; which other configs (collector config SHAs, ServiceMonitors) to store.
- **Per-instance differences between agents**: every agent instance runs the same config; k8sattributes' filter and resourcedetection's values differ per node (decisions 64, 65). Other per-instance values (env literals that differ per pod, a gateway's own node) aren't modeled.
- **Version pinning mechanism** for collector-contrib (builder manifest field, check against deployed version?).
- **A definite port mismatch** (exporter and receiver ports differ) is `unverified` per decision 26. The kind lab shows the real result is a total loss; arguably that's `not_covered`.
- **Repository conventions**: Go module path, CI setup, contribution guidelines.

## Gotchas and facts worth knowing

- **k8sattributes**: container-level attributes need `k8s.container.name` or `container.id` on the incoming resource, or a pod with exactly one container, **counting init containers**: a service-mesh `istio-init` or a wait-for-db step is enough to lose the container name. It doesn't overwrite attributes already present, unless their value is empty (contrib 0.134's source). A pod whose status lists no containers yet can't have its container identified at all; several containers without IDs yet collapse into one, and the processor then names the last one listed.
- **k8sattributes association doesn't fall back**: with `pod_association` rules for `k8s.pod.ip` then `k8s.pod.uid`, a resource that has a pod IP is only looked up by IP; if no pod has that IP, the UID rule isn't tried. Without any rules, a UID alone matches nothing.
- **Collector versions**: what changes from 0.130 to 0.166 in the components otelcov models, and which build serves which version, is in [docs/collector-versions.md](docs/collector-versions.md) (reviewed 2026-12-08). The changes that most alter which series reach a backend:
  - 0.137 and 0.162: the remote-write exporter's label names collapse repeated underscores from 0.137 (`a..b` becomes `a_b`) and keep leading and repeated ones again from 0.162 (`a__b`, `_foo`).
  - 0.146: the remote-write exporter adds `otel_scope_name`, `otel_scope_version` and `otel_scope_<attribute>` labels to every series from a named scope (`disable_scope_info` from 0.147).
  - 0.153: transform and filter default to `error_mode: ignore`, so a failing statement no longer drops the whole batch.
  - 0.161: OTTL `set` with a missing value creates the attribute empty instead of doing nothing; k8sattributes emits singular label and annotation names (`k8s.pod.label.<key>`) and no plural ones.
  - 0.146 onwards: components renamed (`k8s_attributes`, `otlp_grpc`/`otlp_http` from core 0.144, `metrics_transform`, `resource_detection`, `prometheus_remote_write`, `delta_to_cumulative`), old names kept as aliases. A config using the new names gets `Unsupported` nodes and unverified joins until otelcov knows them.
  - k8sattributes model changes (versioned by decision 80, not yet done): 0.140 `k8s.pod.ip` only when asked for; 0.141 `service.namespace` from an annotation first, `host.name` only as an IP; 0.145 `k8s.node.uid` without the node name; 0.151 the `service.name` annotation before `app.kubernetes.io/name`; 0.153 Deployment names from the ReplicaSet name by default; 0.160 `deployment_name_from_replicaset` removed. In a replay the recorded `k8s.pod.ip` stays on the item.
- **Changelogs name components two ways**: before 0.138 entries use names like `transformprocessor` or `prometheusremotewriteexporter`, from 0.138 `processor/transform`, and from 0.162 the Prometheus translator is `pkg/prometheus`. A review that greps for one form misses the others.
- **otlptranslator v1's defaults differ from Mimir's**: it collapses consecutive underscores and doesn't prefix `key` to a leading underscore unless told to; Mimir does both by default. The Mimir node sets them from the limits.
- **k8sattributes `filter.node_from_env_var` on daemonset agents**: each agent only watches pods on its own node. An app whose telemetry reaches another node's agent (sent to the agents' Service without `internalTrafficPolicy: Local`, or to a fixed agent) gets no pod attributes at all. The processor refuses to start if the variable isn't set (`FilterConfig.Validate`).
- **k8sattributes node labels need the node name**: the processor keeps a pod's node name only when `k8s.node.name` is extracted; otherwise node labels, annotations and `k8s.node.uid` come only for resources that already carry `k8s.node.name`.
- **k8sattributes `service.namespace` always wins**: the processor sets it to the namespace after everything else, over the resource's value and over a `resource.opentelemetry.io/service.namespace` annotation. `k8s.pod.hostname` and `k8s.pod.ip` are set even when empty. An image without a tag gets `container.image.tag: latest`, even when it has a digest.
- **Prometheus/Mimir OTLP ingestion**: only promoted resource attributes become labels (Mimir: `promote_otel_resource_attributes`, comma-separated string); the rest go to `target_info`. Dots become underscores; `service.name` becomes `job`.
- **Mimir's OTLP limits by version**: `otel_metric_suffixes_enabled`, `promote_otel_resource_attributes` and `otel_keep_identifying_resource_attributes` exist in 3.0 and 3.2; `otel_label_name_underscore_sanitization` and `otel_label_name_preserve_multiple_underscores` aren't in 3.0.0 but are in 3.2.6 (both default true; a 3.0 Mimir behaves as if both were true). Mimir 3.0.0 answers 400 to a request with a metric without data points ("empty data points") but stores the rest; 3.2.6 answers 200.
- **Mimir refuses limits it doesn't know** in its config or runtime config (strict YAML), and refuses `query_ingesters_within` at or below `query_store_after` (12h by default). `metric_relabel_configs` is a limit in 3.0 and 3.2 even though `/config?mode=defaults` leaves it out.
- **Mimir and remote write** (suite, 3.0 and 3.2): labels with empty values are dropped before validation and limits; a label value that isn't UTF-8 is refused (`err-mimir-label-value-invalid`); the legacy name scheme applies to remote-write names too (`http.server.duration` is refused); remote write 2.0 is accepted at both versions. A refused series doesn't stop the rest of the request: Mimir stores the others and answers 400.
- **The remote-write exporter at 0.134** (the 0.134 build's tests): label names keep repeated underscores (`a..b` becomes `a__b`; `a_b` from 0.137), and remote write 2.0 sends no exponential histograms (added in 0.135), so the exporter drops them.
- **The remote-write exporter's label names** come from Prometheus's translator with contrib's settings: in 0.139, `ünï` becomes `key_n_` (invalid characters to `_`, repeated underscores collapsed, then `key` before a single leading underscore). Its translation errors are logged at debug level only ("failed to translate metrics, exporting remaining metrics"), so a delta sum disappears silently in a real gateway.
- **Without `resource_to_telemetry_conversion` and without `service.instance.id`**, two pods' series of one metric have the same labels (`job` and the metric's own), so Mimir stores them as one series (agent-gateway scenario 11).
- **Mimir writes target_info per OTLP request**: from the earliest to the latest point of each resource in the request, one sample every half lookback (2.5 minutes) and one at the latest point. Native histogram ingestion is on by default (3.0 and 3.2), so OTLP exponential histograms are stored as native histograms.
- **Loki OTLP ingestion**: some resource attributes become stream labels, the rest structured metadata. A stream selector on a structured-metadata attribute matches nothing.
- **File exporter**: `format` is `json` or `proto`; `rotation` has `max_megabytes`, `max_days`, `max_backups`, `localtime`; `append` and `rotation` can't be combined; whether `compression: zstd` works with JSON is unconfirmed.
- **ServiceMonitor relabelings** are already applied by the time data reaches the tap, so a snapshot can't test a PR that changes them. With the OTel Operator's Target Allocator, its API lists every scrape target; relabeling can run on Prometheus's own relabel package.
- **Changes left of the tap** (SDK env vars, app instrumentation) are baked into recordings; only sdk-env can simulate them.
- **Real processors don't explain non-events**; that's why k8sattributes is custom, and why transform statements run as prefixes of the config, plus once without their condition, to find the ones whose condition was false.
- **Transform-only OTTL functions** (`convert_sum_to_gauge`, `extract_sum_metric`, ...) live in the transform processor, not in `pkg/ottl`'s standard functions; a replay with `pkg/ottl` alone can't run them, which is why statements are explained by running the processor itself (decision 59).
- **Transform group `conditions` are ORed** and apply to every statement in the group, together with each statement's own `where`.
- **OTLP receiver default endpoints** are `localhost:4317` (gRPC) and `localhost:4318` (HTTP) since collector 0.104, so a receiver config without `endpoint` isn't reachable from other pods.
- **Build environment**: Claude's cloud workspace has Go 1.24 and can fetch modules hosted on GitHub via `GOPROXY=direct`, but not `proxy.golang.org`, `sum.golang.org`, the Go toolchain downloads, or custom import paths (`golang.org/x`, `go.opentelemetry.io`, `google.golang.org`, `gopkg.in`, `k8s.io`). `pdata` v1.69.0 needs Go 1.26 and several of those paths.
- **Collector compatibility**: `pdata` (v1) follows Go's compatibility promise and OTLP is wire-stable, but most collector-contrib modules are v0 and component *output* can change between versions (alpha/beta components, feature gates flipping). Hence the version pin.
- **Feature gates are config.** Collectors run with `--feature-gates`; nodes must apply the same gate settings, or processors behave differently. The topology file lists them per collector; otelcov applies them to the process-wide registry, so two collectors can't set one gate differently.
- **One binary links one version of each module.** If agent and gateway run different collector-contrib versions, one otelcov build can only match one of them.
- **promtool unit tests** compare alert annotations exactly; keep test annotations deterministic.
- **Mimir rings and memberlist advertise the host's interface address.** In a pod that's the pod IP, which is fine. Where there's no private IP (Claude's workspace), memberlist fails to start; pass `-memberlist.advertise-addr=127.0.0.1` and the ring/frontend `instance-addr` flags to 127.0.0.1.
- **Mimir 3.x** still supports the classic architecture (ingest storage is off by default). `-target=all` includes the ruler but not the Alertmanager. With `ruler_storage.backend: local`, rules live at `<directory>/<tenant>/<file>`, and the tenant is `anonymous` when multitenancy is off. The ruler's Alertmanager URL is `-ruler.alertmanager-url` (the YAML `ruler.alertmanager_url` is deprecated).
- **`go test ./internal/scenario -update` rewrites every golden report** in sorted key order, including unchanged ones. Limit it with `-run 'TestGoldenReports/<dir>/<scenario>'`, or restore the files that only changed order. It leaves out the report's `otelcov` section.

## Prior art

| Tool | What it does | What it doesn't |
|---|---|---|
| Anvil (OSDI '24) | Verifies Kubernetes controllers in Rust/Verus with machine-checked proofs | Monitoring, telemetry |
| Kivi (ATC '24) | Model-checks Kubernetes controllers and their configs | Monitoring, telemetry |
| Cluster Guardian | Flags unscraped Services and missing alerts for known stateful services, by heuristics | Per-workload paths, pipelines |
| Gremlin scenarios | Injects resource spikes and checks monitoring notices | Explanations, pre-merge checks |
| Bindplane | Snapshot Recordings at a processor, replayed through processor changes (Live Preview) | Stops at the collector; Bindplane-managed only; no coverage |
| OTTL Playground (Elastic) | Real collector code via WebAssembly for transform/filter, before/after diffs | Single processor, manual |
| OTel Weaver live-check | Checks emitted telemetry against semantic conventions or a custom registry | Pipelines, alerts |
| mimirtool analyze | Metrics used by dashboards/rules vs metrics in Mimir | Labels, per-workload view, pipelines |
| OTelBin | Visualizes and validates collector configs | Data |
| pint, promtool | Rule linting and unit tests | Pipelines, per-workload coverage |

## Commands

### Building offline (dev workspace)

`vendor/` is never committed to source branches. The `vendor` workflow runs on every push that touches Go files or `go.mod`, tidies every module, and publishes every `go.mod` and `go.sum`, `go.work.sum`, the workspace's `vendor/` and the own `vendor/` of each plugin build outside the workspace (`dev/plugin-builds.sh alone`) on `deps/<branch>`. It publishes before building, so a build that doesn't compile yet still gets its dependencies for offline work.

```sh
git fetch origin '+refs/heads/deps/main:refs/remotes/origin/deps/main'
git checkout origin/deps/main -- $(git ls-tree -r --name-only origin/deps/main | grep -E '(^|/)go\.(mod|sum)$|^go\.work\.sum$') && git reset -q .
git archive origin/deps/main vendor $(dev/plugin-builds.sh alone | sed 's#$#/vendor#') | tar -x
# Every workspace module (./... alone is only the core); tests that run scenarios build every plugin
GOFLAGS=-mod=vendor go test ./... ./internal/kit/... ./internal/plugins/otelcolcontrib/... ./pkg/plugin/... ./cmd/otelcov-plugin-otelcol-contrib-0.139/...
```

- To use a new dependency: add it to the module's `go.mod` and its pins (`internal/deps/tools.go` for the core, `internal/plugins/otelcolcontrib/deps.go` for the plugin), push, wait for the workflow, fetch again, then commit the `go.mod`/`go.sum` files from the deps branch (they're verified by CI).
- **Vendored copies of local modules go stale**: the builds outside the workspace vendor the kit, the protocol and the plugin code as copies, so after editing them, refresh their `vendor/` from the next deps branch (or copy the edited files into `cmd/<build>/vendor/github.com/Anefu/otelcov/...`) before building them. The workspace reads its own modules from disk.
- **The plugin code at each build outside the workspace**: CI runs `go test github.com/Anefu/otelcov/internal/plugins/otelcolcontrib/... github.com/Anefu/otelcov/internal/kit/...` in each such build's directory with `GOWORK=off` (one matrix job per build). Offline that runs nothing, since vendored copies have no tests: copy the module to a scratch directory, copy the kit's, protocol's and plugin code's files (tests and testdata included) over their vendored copies, add `github.com/Anefu/otelcov/internal/kit/nodes/nodetest` to the kit's packages in `vendor/modules.txt`, and run it there.
- **Never `go work sync`**: it writes the workspace's versions into every module's `go.mod`, raising the plugin code's lowest versions to 0.139.
- With normal network access (e.g. on a laptop or in CI), plain `go test ./...` works; vendoring isn't needed.

### Releasing (decisions 63, 79)

Releases are archives on GitHub releases, built by `.github/workflows/release.yml` (`dev/release/build.sh`, notices from `dev/release/notices`). A push that changes the release tooling runs it as a dry run, which keeps the archives as a workflow artifact.

```sh
# 1. main is green (ci, vendor, mimir-conformance) and the last dry run passed.
# 2. Write the notes (docs/releases/<version>.md): what changed, breaking format changes first.
# 3. Tag main with v0.<newest collector-contrib minor modeled>.<patch> and push the tag; the workflow
#    builds, attests and publishes. Tag pushes are blocked from Claude's sessions: the owner pushes it.
git tag -a v0.139.0 -F docs/releases/v0.139.0.md && git push origin v0.139.0
# 4. Check: the release has 4 archives and the checksums; an archive verifies and reports the version.
gh attestation verify otelcov_v0.139.0_linux_amd64.tar.gz -R Anefu/otelcov
```

Binaries built at a tag report it (`otelcov version`; Go stamps the version from the tag). The build fails if the tree changes during it (Go would stamp `+dirty`), if the CLI doesn't report the tag, or if a module has no licence file. A local `go build` reports a pseudo-version from git (`v0.0.0-<date>-<commit>`, `+dirty` with uncommitted changes); `go run` and tests report `devel`. Golden tests don't compare the report's `otelcov` section.

### Running

```sh
# The CLI and the stage plugins into one directory (otelcov finds plugins next to itself;
# `go run` doesn't put them there, so every processor would come out unverified)
GOFLAGS=-mod=vendor go build -o bin/ ./cmd/...
for m in $(dev/plugin-builds.sh alone); do (cd $m && GOWORK=off GOFLAGS=-mod=vendor go build -o ../../bin/ .); done
bin/otelcov scenario testdata/thin-slice/scenarios/*.yaml
bin/otelcov scenario testdata/agent-gateway/scenarios/*.yaml

# The PR gate (decision 78): the change's checkout here, the target branch's next to it
git worktree add ../base origin/main
bin/otelcov gate -base ../base -out evidence.json -statement evidence.intoto.json testdata/agent-gateway/scenarios/01-baseline.yaml

# The Mimir model against real Mimir (decision 72): any Mimir binary from its GitHub releases
# (mimir-linux-amd64); CI runs 3.0.0 and 3.2.6, the ends of the tested range
OTELCOV_MIMIR=/path/to/mimir GOFLAGS=-mod=vendor go test ./internal/nodes/mimir -run TestConformance -v

# After changing proto/: regenerate pkg/plugin/pluginv1 (needs protoc 28.3 on PATH; CI checks it)
GOFLAGS=-mod=vendor ./proto/generate.sh

# kind lab (owner's laptop): see dev/kind/README.md
kind create cluster --config dev/kind/kind.yaml && tilt up -f dev/kind/Tiltfile

# After editing a config on purpose, refresh its sha256 in the topology file
sha256sum testdata/agent-gateway/collector/*.yaml
```

### Fixtures

```sh
# Real-tool checks of the fixtures (they pass; see Status)
cd testdata/thin-slice
promtool check rules rules/inference.rules.yaml
(cd promtool && promtool test rules inference.rules.test.yaml)
amtool check-config alertmanager/alertmanager.yaml
amtool config routes test --config.file=alertmanager/alertmanager.yaml \
  --verify.receivers=inference-pager alertname=VLLMMemoryHigh severity=page team=inference
otelcol-contrib validate --config=collector/collector.yaml
```

## Layout

```
AGENTS.md                 this file
README.md                 human-facing overview
LICENSE                   Apache-2.0
go.work                   the modules developed together (decision 76): all below but the plugin builds other than 0.139
go.mod, go.sum            module github.com/Anefu/otelcov: the core (links no collector code)
cmd/otelcov               the CLI
cmd/otelcov-plugin-otelcol-contrib-0.139  module: the otelcol-contrib plugin built from collector-contrib 0.139 (collectors 0.137–0.139)
cmd/otelcov-plugin-otelcol-contrib-0.134  module, outside go.work: the same plugin built from collector-contrib 0.134 (collectors 0.134–0.136)
cmd/otelcov-plugin-otelcol-contrib-0.131  module, outside go.work: built from collector-contrib 0.131 (collectors 0.130–0.133)
proto/                    the stage plugin protocol (protobuf) and generate.sh
pkg/plugin                module: plugin handshake, Serve and Start (hashicorp/go-plugin); pluginv1 is the generated protocol code
internal/deps/tools.go    the core's packages pinned for vendoring (build tag `tools`)
internal/kit              module: code the core and the plugins share, at the lowest plugin build's versions (collector-contrib 0.131's)
internal/kit/lineage      signal IDs, events, the run's log, stage fidelity and crossings
internal/kit/unit         items, metric groups and Prometheus-shaped series items over pdata
internal/kit/graph        node interfaces, runner, PassThrough, Unsupported
internal/kit/kube         loading pods, env var resolution (downward API, $(VAR))
internal/kit/collector    minimal collector config reader, ${env:VAR} substitution
internal/kit/version      otelcov and collector versions, from the build information
internal/kit/pluginwire   units and lineage to and from the protocol
internal/kit/nodes/resourcedetection  resourcedetection from the snapshot (the core reads its snapshot format)
internal/kit/nodes/nodetest  test helpers for nodes
internal/plugins/otelcolcontrib  module: the otelcol-contrib plugin's code; its go.mod states collector-contrib 0.134 as the lowest
internal/plugins/otelcolcontrib/realproc       real collector-contrib processors, OTTL statement and condition explanations
internal/plugins/otelcolcontrib/remotewrite    the real prometheusremotewrite exporter against an in-plugin endpoint
internal/plugins/otelcolcontrib/k8sattributes  otelcov's k8sattributes model
internal/plugins/otelcolcontrib/deps.go        the plugin's packages pinned for vendoring
internal/otelenv          SDK resource from OTEL_RESOURCE_ATTRIBUTES / OTEL_SERVICE_NAME
internal/topology         topology file, validation, the runner that follows joins
internal/promqlx          real PromQL engine over in-memory series; the label-flow explainer
internal/rulefile         rule files (rulefmt), dependency order
internal/ruleeval         one expression for coverage: rewrite, engine, explainer, parents
internal/alerting         the Alert type
internal/requirements     coverage requirements, format A (OTel terms)
internal/report           summary, diagnosis
internal/flowgraph        a scenario's components and how they connect, for the report page
internal/htmlreport       the self-contained report page (page.html)
internal/scenario         scenario loading, runs, golden tests
internal/gate             the PR gate: two checkouts, config diff, findings, acknowledgements, evidence and its in-toto statement
docs/evidence.md          the evidence format
internal/pluginhost       the core's side of plugins: finding them, picking one per collector, stages over gRPC
internal/plugintest       builds the plugin modules for tests that run scenarios
internal/nodes/...        the core's nodes: source, sdk-env, the Mimir model, rules, alerts, routes
.github/workflows/ci.yml      gofmt, tidy (every module), vet, tests (the workspace, and the plugin code at each build outside it), protocol code
.github/workflows/vendor.yml  vendors dependencies onto deps/<branch>: the workspace, and each build outside it
dev/plugin-builds.sh      lists the plugin builds: all, the one in the workspace, the ones outside it
.github/workflows/mimir-conformance.yml  the Mimir model against real Mimir 3.0.0 and 3.2.6, nightly and on model changes
.github/workflows/release.yml  release archives, provenance and the GitHub release on v* tags; dry runs when the tooling changes
dev/release/              build.sh (archives, checksums, checks) and notices (third-party licences of what the binaries link)
docs/releases/            release notes, one file per version (the tag's message)
testdata/thin-slice/      fixtures for the first slice; see its README
testdata/agent-gateway/   daemonset agents + gateway fixtures; see its README
dev/kind/                 kind lab: Tiltfile, manifests, configs, demo app, capture/snapshot/compare; see its README
```
