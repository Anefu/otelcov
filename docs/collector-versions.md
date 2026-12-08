# Collector versions

Which otelcov build models which otelcol-contrib version, and what changes between versions for the parts of the collector otelcov models (decision 80 in [AGENTS.md](../AGENTS.md)). Reviewed 2026-12-08 against collector-contrib's changelogs for 0.130 to 0.166, and its code where a note says so.

otelcov models a collector in three ways, and each follows versions differently:

- **Real code**: transform, filter, attributes, resource, metricstransform, deltatocumulative and the prometheusremotewrite exporter run as collector-contrib's own code, from the plugin build otelcov picks for the deployed version. A build behaves exactly like its own version; other versions in its range differ by the changes listed under that build below.
- **The k8sattributes model**: otelcov's own code, held to upstream's tests (decision 51). It switches behaviour by the deployed version, so every version gets its own behaviour, whichever build runs it.
- **resourcedetection**: recorded results (decision 40), so the version doesn't matter.

batch and memory_limiter are pass-throughs, and the receivers and exporters other than remote write only join collectors.

## Builds

Proposed; the boundaries follow the changes that alter which series reach a backend for common configs (the remote-write label name changes at 0.137, scope labels at 0.146, the default `error_mode` at 0.153, `set` with missing values at 0.161), so those never fall inside a range.

| Build | Deployed versions | Go to build it | Status |
|---|---|---|---|
| 0.131 | 0.130 – 0.133 | 1.24 | built |
| 0.134 | 0.134 – 0.136 | 1.24 | built |
| 0.139 | 0.137 – 0.140 | 1.24 | built (range ends at 0.139 today) |
| 0.145 | 0.141 – 0.145 | 1.24 | planned |
| 0.152 | 0.146 – 0.152 | 1.25 | planned |
| 0.160 | 0.153 – 0.160 | 1.26 | planned |
| 0.165 | 0.161 – 0.166 | 1.26 | planned |

Every golden report is the same with the fixtures' collectors at each built version (`TestGoldenReportsAtEveryBuild` in internal/scenario): the fixtures use none of the changes between the builds.

Each build is the top of its range, except 0.131 (the version the owner runs) and 0.165 (the version they upgrade to), which are built exactly. A build at the top of its range accepts every setting the lower versions accept. A build below the top (0.131, 0.139 and 0.165) rejects settings added later in its range, and that collector's processor becomes unsupported, as for any config the build can't load.

Settings a later version removed are a problem only for 0.165 serving 0.161 – 0.164: transform's `flatten_data` (logs only) was removed in 0.165.

### What differs inside each range

For a deployed version below its build, these changes are in the build but not in the collector. Where a config uses what changed, otelcov's answer can be wrong for that version.

- **0.131** serving 0.132 – 0.133: remote write 2.0 handles hash conflicts between series from 0.132 (rare).
- **0.134** serving 0.135 – 0.136: none found (decision 66's review).
- **0.139** serving 0.137 – 0.138 and 0.140: none found for 0.137 – 0.139 (decision 66's review); 0.140 changed only profiles and k8sattributes (modelled per version).
- **0.145** serving 0.141 – 0.144:
  - 0.142: the remote-write exporter speaks remote write 2.0 rc.4 (the receiver needs Prometheus 3.8 or later); the filter processor's metric and data point conditions get their context set up differently (a fix, #44813).
  - 0.144: OTTL parses signed numbers in arithmetic (`3-5`) and floats like `3.`.
  - 0.145: deltatocumulative no longer panics on exponential histograms with empty buckets.
- **0.152** serving 0.146 – 0.151:
  - 0.147: the remote-write exporter keeps an exponential histogram's zero threshold; `disable_scope_info` turns scope labels off.
  - 0.148: OTTL `truncate_all` cuts on UTF-8 character boundaries by default.
  - 0.150: OTTL setters in more contexts return errors for values of the wrong type.
  - 0.151: the remote-write exporter skips attributes with empty values, sends non-monotonic sums as gauges, drops scope attributes named `name`, `version` and `schema_url`, and adds `translation_strategy` (`add_metric_suffixes` deprecated); OTTL `Substring` validates its bounds and `scope.schema_url` reads the scope's own URL.
- **0.160** serving 0.153 – 0.159:
  - 0.155: OTTL `replace_pattern` and `replace_all_patterns` with a function argument replace each match only where it is; metricstransform rejects `combine` without `new_name` or `aggregation_type`.
  - 0.157: metricstransform's `submatch_case` takes effect (it was ignored), and label aggregation on summaries is skipped instead of dropping every data point.
  - 0.159: with `pkg.translator.prometheus.PermissiveLabelSanitization` on, remote-write label names keep repeated underscores; metricstransform's `combine` skips a lone summary instead of dropping it.
  - 0.160: OTTL errors when a string can't be read as an integer and rejects malformed list literals; remote write 2.0 sends start timestamps; `target_info` label names follow the translation strategy; `resource_to_telemetry_conversion` is deprecated for `resource_constant_labels`.
- **0.165** serving 0.161 – 0.164 and 0.166:
  - 0.162: remote-write label names keep leading and repeated underscores (`_foo` stays `_foo`, was `key_foo`; `a..b` becomes `a__b`), because `pkg.translator.prometheus.PermissiveLabelSanitization` is on by default (code checked); metricstransform keeps a histogram's sum absent when merging points without one; transform's exponential-to-explicit histogram conversion was rewritten; deltatocumulative downscales exponential histograms within the bucket limit.
  - 0.163: OTTL rejects a non-list literal for a list argument at parse time; `Time` no longer reads a trailing `%Z` as UTC.
  - 0.164: that gate can't be turned off; exponential histogram points without a sum are dropped; OTTL infers contexts correctly for all-uppercase converter names.
  - 0.166 (above the build): the remote-write exporter adds an `otel_scope_schema_url` label when a scope has a schema URL and applies the specification's rules for scope attribute collisions; exemplars follow the specification in remote write 2.0; native histograms are sorted by time.

## Changes by version

Behaviour on the metrics path, for the components otelcov models. Additions of settings and functions aren't listed unless they change a default; neither are fixes for logs, traces, profiles, panics, memory, or the collector's own telemetry.

| Version | Real code | k8sattributes model | Names and settings |
|---|---|---|---|
| 0.130 | OTTL functions use setters; nanosecond time formats fixed | | |
| 0.131 | | labels and annotations from StatefulSets (`from: statefulset`) | |
| 0.132 | remote write 2.0 handles hash conflicts | | |
| 0.133 | | | Go 1.24 |
| 0.134 | OTTL `replace_all_patterns` keeps the original map when the replacement function fails | | |
| 0.135 – 0.139 | metricstransform merges exponential histograms with different offsets; 0.137: remote-write label names collapse repeated underscores (`a..b` becomes `a_b`, was `a__b`) | `from: daemonset`/`job`, `k8s.cronjob.uid`, `deployment_name_from_replicaset`; singular-names gate added (off) | |
| 0.140 | | `k8s.pod.ip` only when `extract.metadata` asks for it | |
| 0.141 | OTTL reads the string `"nil"` as text; setters error on values of the wrong type | `service.namespace` follows semconv (an annotation wins over the namespace); `host.name` is used for association only when it's an IP | |
| 0.142 | remote write 2.0 rc.4; filter metric and data point contexts fixed | the singular-names gate changes the default tag names too | |
| 0.144 | OTTL arithmetic with signed numbers | | core renames `otlp` exporters to `otlp_grpc`/`otlp_http` (old names kept) |
| 0.145 | deltatocumulative exponential histograms with empty buckets | `k8s.node.uid` without `k8s.node.name` | |
| 0.146 | **remote write adds scope labels** (`otel_scope_name`, `otel_scope_version`, `otel_scope_<attribute>`) to every series from a named scope (code checked) | singular/plural gates added (off); `key_regex` without `tag_name` uses the default tag name | `k8sattributes` renamed `k8s_attributes`; Go 1.25 |
| 0.147 | remote write keeps exponential histogram zero thresholds | | `disable_scope_info` |
| 0.148 | OTTL `truncate_all` is UTF-8 safe by default | | |
| 0.150 | OTTL setters error on wrong types in more contexts | | |
| 0.151 | remote write skips empty attributes, sends non-monotonic sums as gauges, drops scope attributes `name`/`version`/`schema_url` | `resource.opentelemetry.io/service.name` wins over `app.kubernetes.io/name` | `translation_strategy`; `add_metric_suffixes` deprecated |
| 0.152 | | better Deployment names when `deployment_name_from_replicaset` is on | `metricstransform` renamed `metrics_transform`; `default` values in attributes and resource |
| 0.153 | **transform and filter default to `error_mode: ignore`** (was `propagate`); OTTL data point setters error on the wrong point type | Deployment name from the ReplicaSet name by default; CronJob names from the Job | `deployment_name_from_replicaset` deprecated; `resourcedetection` renamed `resource_detection` |
| 0.154 | | | `prometheusremotewrite` renamed `prometheus_remote_write` |
| 0.155 | OTTL `replace_pattern` with a function fixed | | metricstransform validates `combine` |
| 0.157 | metricstransform `submatch_case` works; summaries survive label aggregation | | the `error_mode` gates are stable |
| 0.158 | | | `deltatocumulative` renamed `delta_to_cumulative` |
| 0.159 | permissive label sanitization keeps repeated underscores (gate) | | |
| 0.160 | OTTL integer parsing errors; remote write 2.0 start timestamps | `deployment_name_from_replicaset` removed (a config with it fails); duplicate `pod_association` rules rejected; labels and annotations from CronJobs and ReplicaSets | `resource_to_telemetry_conversion` deprecated for `resource_constant_labels`; Go 1.26 |
| 0.161 | **OTTL `set` with a missing value creates the attribute empty** (was a no-op) | **singular label and annotation names by default** (`k8s.pod.label.<key>`), plural ones no longer emitted | |
| 0.162 | **remote-write label names keep leading and repeated underscores** (permissive sanitization on by default); metricstransform histogram sums; transform exponential-to-explicit conversion; deltatocumulative downscaling | | |
| 0.163 | OTTL list arguments checked at parse time | | experimental OTTL functions need `pkg.ottl.functions.enableExperimental` |
| 0.164 | remote write drops exponential histogram points without a sum | | permissive label sanitization can't be turned off |
| 0.165 | | | transform's `flatten_data` removed |
| 0.166 | remote write adds `otel_scope_schema_url`; exemplar and histogram fixes | labels and annotations from HorizontalPodAutoscalers | |

## Renamed components

From the version shown, configs can use the new type names; the old ones stay as aliases. A build from before a rename doesn't know the new name.

| Old | New | From |
|---|---|---|
| `otlp` exporter | `otlp_grpc` | core 0.144 |
| `otlphttp` exporter | `otlp_http` | core 0.144 |
| `k8sattributes` | `k8s_attributes` | 0.146 |
| `metricstransform` | `metrics_transform` | 0.152 |
| `prometheusremotewrite` | `prometheus_remote_write` | 0.154 |
| `deltatocumulative` | `delta_to_cumulative` | 0.158 |
| `resourcedetection` | `resource_detection` | 0.153 |
