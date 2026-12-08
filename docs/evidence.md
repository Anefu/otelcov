# Evidence format, v1

`otelcov gate` writes what a change does to monitoring coverage as an evidence report (decisions 77 and 78 in [AGENTS.md](../AGENTS.md)). The report compares the system's behaviour before and after the change, on the same recorded data, and says which differences a reviewer acknowledged. It's meant as the first instance of a report format for tools that compare behaviour before and after a change, so the shape is general and the otelcov-specific parts are fields of items.

The report is JSON (`-out`). Wrapped in an [in-toto Statement v1](https://github.com/in-toto/attestation/blob/main/spec/v1/statement.md) (`-statement`), its predicate type is `https://github.com/Anefu/otelcov/evidence/v1`, and its subjects are the change's own input files (the head checkout's configs, requirements and scenario), each with its SHA-256. The statement isn't signed yet; signing will wrap it in a DSSE envelope, unchanged.

## Report

| Field | Meaning |
|---|---|
| `type` | `https://github.com/Anefu/otelcov/evidence/v1` |
| `tool` | `name`, `version`, and the `plugins` the runs used (distribution, version, reviewed range, upstream module versions) |
| `base`, `head` | The two checkouts compared: `root` is the directory input paths are relative to |
| `verdict` | `pass` when nothing blocks, else `blocked` |
| `items` | Findings, blocking ones first (below) |
| `unchanged` | How many answers are the same before and after, and can't have changed through a model |
| `acknowledgements` | The reviewers' acknowledgements read; `stale: true` for one that matches no finding, usually because the change moved on |
| `problems` | What each run found in its inputs (`side`, `scenario`, `severity`, `where`, `message`), as in a scenario's report |
| `inputs` | Every file the runs read: `side` (`base`, `head` or `both`), `role`, `path` and `digest` |

Input roles: `scenario`, `topology`, `collector_config`, `backend_config`, `backend_runtime_config`, `rules`, `alertmanager_config`, `pods`, `requirements`, `plugin` (the plugin binaries; absolute paths), and, read by both runs, `snapshot`, `snapshot_pods` and `recording`.

## Items

| Field | Meaning |
|---|---|
| `id` | Stable for the same finding on a rerun of the same change, so an acknowledgement still applies; a different finding gets another ID |
| `kind` | `difference`, `unproven`, `unreached`, `requirement` or `info` (below) |
| `scenario` | The scenario the finding comes from |
| `requirement`, `pod`, `destination` | What an answer is about |
| `component`, `change` | For config findings: the changed component and what changed |
| `before`, `after` | The answers in the base and head runs: `status`, `receiver` or `broken_at`, and what the answer rests on (`modelled_by`, `simulated`, `unverified`). Missing where a run has no answer |
| `summary` | One line for people |
| `unproven` | What the finding rests on that otelcov can't vouch for |
| `blocking` | The gate fails until a reviewer acknowledges the item |
| `acknowledged` | The acknowledgement that covers it: `id`, `by`, `at`, `note` |
| `status` | `intended` (acknowledged), `unrequested` (a difference no one acknowledged), `unacknowledged` (another blocking finding no one acknowledged) or `info` |

Kinds:

- **`difference`**: an answer differs between the runs (status, receiver, or where it breaks), or exists in only one. Blocks. `unproven` lists the models and unverified steps either answer rests on.
- **`unproven`**: an answer is the same before and after, but the change reaches a step on its path that otelcov models, simulates or can't model: the changed component is that step, or data flows from it to that step. A step that gets the same config and data in both runs does the same in both, so other unchanged answers count as proven. Blocks.
- **`unreached`**: the change touches config (a processor, exporter, join, backend, rule, alert, route or receiver) that no recorded data reached, so the recording says nothing about it. Blocks.
- **`requirement`**: the change removes or edits a requirement. Both runs check every requirement either checkout has, the head's version of an edited one. Blocks.
- **`info`**: a requirement the change adds, or config outside the pipelines otelcov checks. Never blocks.

## Acknowledgements

Given to `otelcov gate -ack` as YAML or JSON:

```yaml
acknowledgements:
  - id: i7f10039f05
    by: alice                      # required
    at: "2026-12-08T21:40:00Z"     # optional, RFC 3339
    note: team moves to inference-prod
```

Gathering them from pull request reviews comes later.
