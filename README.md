# Healios

Autonomous Kubernetes self-healing platform. Detects pod failures, simulates fixes, enforces safety guardrails, and applies patches — all without human intervention.

## Prerequisites

- **Go 1.22+** — Control plane
- **Python 3.11+** — Simulation engine
- **Docker & Docker Compose** — Containerised deployment
- **Kind** (optional) — Local Kubernetes cluster for end-to-end testing
- **kubectl** (optional) — Cluster inspection

## Project Structure

```
Healios/
├── cmd/controller/          # Main entrypoint
├── internal/
│   ├── api/                 # HTTP health + action log endpoints
│   ├── cloudevents/         # CNCF CloudEvents v1.0
│   ├── config/              # Env-var configuration
│   ├── diagnosis/           # Simulation HTTP client
│   ├── executor/            # K8s patch executor (mem/cpu/restart/scale)
│   ├── guardrails/          # 5 safety guardrails
│   ├── models/              # Core data types
│   ├── rules/               # 3 failure detection rules + engine
│   ├── statemachine/        # 5-state incident lifecycle
│   └── telemetry/           # K8s event watcher (informers)
├── pkg/
│   ├── k8s/                 # Kubernetes client factory
│   └── logger/              # Structured JSON logger
├── simulation/              # Python simulation service
│   ├── healios_sim/         # FastAPI app + engine
│   └── tests/               # pytest suite
├── deploy/
│   ├── docker/              # Dockerfiles + docker-compose.yml
│   ├── kind/                # Kind cluster config
│   └── prometheus/          # Prometheus scrape config
├── Makefile
├── TESTING.md               # Full testing guide
└── IMPLEMENTATION.md        # Implementation status & roadmap
```

## Step-by-Step: Running the Project

### 1. Clone & Install Go Dependencies

```bash
cd Healios
go mod tidy
```

### 2. Build the Controller Binary

```bash
make build
# Output: bin/healios-controller
```

### 3. Set Up the Python Simulation Service

```bash
cd simulation
python3 -m venv .venv
source .venv/bin/activate
pip install -e ".[dev]"
cd ..
```

### 4. Run Tests

```bash
# All Go tests (with race detection)
make test

# Python simulation tests
make sim-test

# Both
make test-all
```

### 5. Run Locally (Dry-Run Mode)

**Terminal 1 — Start the simulation service:**

```bash
make sim-run
# Starts FastAPI on http://localhost:8100
```

**Terminal 2 — Start the controller:**

```bash
# Copy and edit the env config
cp .env.example .env

# Run in dry-run mode (no real K8s patches)
make run
```

The controller will:
1. Connect to your current kubeconfig context (or in-cluster if running in a pod)
2. Watch for pod events via K8s informers
3. Detect OOMKilled, CrashLoopBackOff, and CPUThrottle incidents
4. Evaluate rules → simulate → check guardrails → log proposed actions (dry-run)

### 6. Run with Docker Compose

```bash
make docker-up
# Starts: controller, simulation, prometheus

# View logs
make docker-logs

# Stop
make docker-down
```

### 7. Run on a Kind Cluster (Full E2E)

```bash
# Create Kind cluster
make kind-create

# Build and load images
docker build -f deploy/docker/Dockerfile.controller -t healios-controller:latest .
docker build -f deploy/docker/Dockerfile.simulation -t healios-simulation:latest simulation/
kind load docker-image healios-controller:latest --name healios-dev
kind load docker-image healios-simulation:latest --name healios-dev

# Deploy (manual kubectl for now — K8s manifests planned for Phase 2)
# ...

# Tear down
make kind-delete
```

## Configuration

All config is via environment variables. See [.env.example](.env.example) for the full list.

| Variable | Default | Description |
|----------|---------|-------------|
| `HEALIOS_CLUSTER_NAME` | `local-kind` | Cluster name for CloudEvent source |
| `HEALIOS_DRY_RUN` | `true` | When true, logs actions but doesn't patch K8s |
| `HEALIOS_CONFIDENCE_THRESHOLD` | `0.85` | Minimum confidence score to auto-apply |
| `HEALIOS_MAX_PATCHES_PER_HOUR` | `30` | Rate limit for safety |
| `HEALIOS_SIMULATION_URL` | `http://localhost:8100` | Simulation service endpoint |
| `HEALIOS_API_PORT` | `8080` | Controller API port |
| `HEALIOS_LOG_LEVEL` | `info` | Log level (debug/info/warn/error) |
| `HEALIOS_ALLOW_SIMULATION_FALLBACK` | `true` | If false, block actions when simulation fails |
| `HEALIOS_AI_ALLOW_MOCK` | `true` | If false, startup fails when AI is unavailable |

## API Endpoints

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/health` | Health check (returns `{"status": "ok"}`) |
| GET | `/api/v1/actions` | Recent action log |
| GET | `/api/v1/settings` | Current runtime dashboard settings |
| PUT | `/api/v1/settings` | Update runtime settings (rules/guardrails/threshold/rate) |
| POST | `/api/v1/incidents/ingest` | Ingest external incidents for evaluation |
| POST | `/api/v1/chaos/bootstrap` | Create healthy chaos workloads |
| POST | `/api/v1/chaos/apply` | Inject chaos mode into selected workloads |
| POST | `/api/v1/chaos/reset` | Reset chaos workloads back to healthy |
| GET | `/api/v1/chaos/status` | Chaos workloads status |

## How It Works

1. **Telemetry Watcher** monitors K8s pod events via shared informers
2. **Rules Engine** evaluates incidents against enabled rules (OOM, CrashLoop, CPU, ImagePull, NodeNotReady, DiskPressure, Readiness)
3. **Simulation Client** sends proposed actions to the Python service for confidence scoring
4. **Guardrails Enforcer** runs 5 safety checks (no-delete-ns, min-replica, rate-limit, confidence-floor, no-cascade)
5. **Executor** applies K8s patches (strategic merge patch) if confidence is above threshold
6. **State Machine** tracks each incident through IDLE → MONITORING → INCIDENT → DECIDING → ACTING
7. **CloudEvents** are emitted at every stage for observability

## Makefile Targets

```
  build          Build Go controller binary
  test           Run Go tests
  sim-test       Run Python simulation tests
  test-all       Run all tests
  lint           Run Go vet
  fmt            Format Go code
  run            Run controller locally (dry-run mode)
  sim-run        Run simulation service locally
  docker-up      Start all services via Docker Compose
  docker-down    Stop all Docker Compose services
  docker-logs    Tail Docker Compose logs
  kind-create    Create local Kind cluster
  kind-delete    Delete local Kind cluster
  clean          Remove build artifacts
  help           Show this help
```

## Documentation

- [TESTING.md](TESTING.md) — Full testing guide with test matrix
- [IMPLEMENTATION.md](IMPLEMENTATION.md) — Implementation status, architecture, and roadmap
