# Healios Testing Guide

## Overview

Healios uses a two-language test strategy:
- **Go** — Control plane unit tests using the standard `testing` package with race detection
- **Python** — Simulation engine tests using `pytest`

---

## Quick Start

### Run All Go Tests

```bash
cd /path/to/Healios
go test -v -race ./...
```

### Run All Python Tests

```bash
cd simulation
source .venv/bin/activate   # or create: python3 -m venv .venv && pip install -e ".[dev]"
python -m pytest tests/ -v
```

---

## Test Matrix

### Go Control Plane (28 tests)

| Package | File | Tests | What It Covers |
|---------|------|-------|----------------|
| `internal/config` | `config_test.go` | 4 | Default config values, env var overrides, invalid env fallback, config validation |
| `internal/cloudevents` | `event_test.go` | 3 | CloudEvent creation, JSON marshal roundtrip, invalid data error |
| `internal/rules` | `rules_test.go` | 9 | OOMKillRule (match/no-match/default-mem), CrashLoopRule (match/low-restart), CPUThrottleRule (match/low-throttle), Engine first-match, Engine no-match |
| `internal/statemachine` | `machine_test.go` | 7 | Initial state, valid transition cycle, invalid transition rejection, reset, registry create/remove/count |
| `internal/guardrails` | `guardrails_test.go` | 8 | NoDeleteNamespace, MinReplicaGuard, RateLimitGuard, ConfidenceFloorGuard (below/above/zero), Enforcer all-pass, Enforcer blocked |

### Python Simulation Engine (6 tests)

| Class | Test | What It Covers |
|-------|------|----------------|
| `TestOOMKillSimulation` | `test_oom_good_headroom` | OOMKill with 30% memory increase → high confidence |
| `TestOOMKillSimulation` | `test_oom_tight_headroom` | OOMKill with insufficient memory → low confidence |
| `TestOOMKillSimulation` | `test_oom_wrong_action_type` | Wrong action type → graceful rejection |
| `TestCrashLoopSimulation` | `test_transient_crashloop` | Low restart count → transient, fixable |
| `TestCrashLoopSimulation` | `test_persistent_crashloop` | High restart count → persistent, unfixable |
| `TestCPUThrottleSimulation` | `test_cpu_throttle_resolved` | 3x CPU increase → throttle resolved |

---

## What Each Test Validates

### Config (`internal/config`)

Tests the environment-variable-driven configuration system:

- **`TestLoadDefaults`** — When no env vars are set, defaults are applied consistently (cluster name, dry-run mode, confidence threshold, watcher/storage/metrics defaults, etc.)
- **`TestLoadEnvOverrides`** — Setting `HEALIOS_*` env vars correctly overrides defaults
- **`TestLoadInvalidEnvFallsBackToDefaults`** — Invalid env values (e.g., "not-a-bool" for `HEALIOS_DRY_RUN`) gracefully fall back to defaults instead of crashing
- **`TestValidateInvalidThreshold`** — Startup validation catches invalid confidence threshold values

### CloudEvents (`internal/cloudevents`)

Tests the CNCF CloudEvents v1.0 implementation:

- **`TestNewEvent`** — Creates a CloudEvent with correct spec version, UUID, timestamp, source, type, subject, and JSON-encoded data
- **`TestCloudEvent_Marshal`** — JSON marshal/unmarshal roundtrip preserves all fields
- **`TestNewEvent_InvalidData`** — Passing un-marshalable data (Go channel) returns an error

### Rules (`internal/rules`)

Tests the three MVP failure detection rules:

- **OOMKillRule** — Matches `OOMKilled` incidents, proposes `increase-mem-limit` with 30% increase. Uses 512Mi default when no limit set. Ignores non-OOM incidents.
- **CrashLoopRule** — Matches `CrashLoopBackOff` with restartCount ≥ 3, proposes `restart-pod`. Ignores pods with fewer restarts.
- **CPUThrottleRule** — Matches `CPUThrottle` with throttle ≥ 80%, proposes `increase-cpu-limit` with 20% increase. Ignores low-throttle pods.
- **Engine** — Returns the first matching rule's action. Returns no-match when no rule fires.

### State Machine (`internal/statemachine`)

Tests the 5-state lifecycle machine (IDLE → MONITORING → INCIDENT → DECIDING → ACTING):

- **Valid transitions** — Full cycle through all 5 states succeeds
- **Invalid transitions** — Direct jump (IDLE → ACTING) is rejected with error
- **Reset** — Resets any state back to IDLE
- **Registry** — Creates machines on demand, returns same machine for same ID, removes completed machines, tracks active count

### Guardrails (`internal/guardrails`)

Tests the 5 safety checks that protect against dangerous actions:

- **NoDeleteNamespace** — Blocks any `delete-namespace` action unconditionally
- **MinReplicaGuard** — Blocks `scale-down` when target replicas < 1
- **RateLimitGuard** — Allows up to N actions per hour, blocks subsequent ones (sliding window)
- **ConfidenceFloorGuard** — Blocks actions with confidence below threshold. Passes zero-confidence (unscored) actions through.
- **Enforcer** — Composes all 5 guardrails; all must pass for action to proceed

### Simulation Engine (Python)

Tests the deterministic incident replay engine:

- **OOM simulation** — Replays memory usage with noise, computes headroom ratio, scores confidence
- **CrashLoop simulation** — Uses restart count heuristic (≤5 = transient, >10 = persistent bug)
- **CPU throttle simulation** — Estimates new throttle percentage from CPU increase ratio

---

## Test Categories Not Yet Covered

These are planned for Phase 2:

| Area | Reason Deferred | Phase |
|------|-----------------|-------|
| `internal/executor` | Requires K8s API mocking (client-go fake) | Phase 2 |
| `internal/telemetry` | Requires K8s informer mocking | Phase 2 |
| `internal/diagnosis` | Requires HTTP test server for simulation client | Phase 2 |
| `internal/api` | Requires `httptest` for health/actions endpoints | Phase 2 |
| `cmd/controller` | Integration test — full control loop | Phase 2 |
| Docker build | Container build/run smoke test | Phase 2 |
| End-to-end (Kind) | Deploy to Kind cluster, inject failures, verify healing | Phase 3 |

---

## Running Specific Test Packages

```bash
# Single package
go test -v -race ./internal/rules/...

# Single test function
go test -v -run TestOOMKillRule_Match ./internal/rules/...

# With coverage
go test -coverprofile=coverage.out ./...
go tool cover -html=coverage.out

# Python single test class
cd simulation && source .venv/bin/activate
python -m pytest tests/test_engine.py::TestOOMKillSimulation -v
```

---

## CI Integration

The Makefile provides these targets:

```bash
make test          # Run all Go tests
make test-sim      # Run Python simulation tests
make test-all      # Run both
make lint          # go vet + staticcheck (if installed)
```
