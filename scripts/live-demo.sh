#!/usr/bin/env bash
#
# Healios Live Demo — sets up a Kind cluster, deploys chaos workloads,
# and runs the Healios controller watching + healing them in real time.
#
# Usage:
#   ./scripts/live-demo.sh          # full setup: cluster + chaos + controller
#   ./scripts/live-demo.sh chaos    # deploy chaos workloads only (cluster exists)
#   ./scripts/live-demo.sh teardown # delete the Kind cluster
#
set -euo pipefail
cd "$(dirname "$0")/.."

# Ensure Go-installed binaries are on PATH
export PATH="${HOME}/go/bin:${PATH}"

# Fix broken /var/run/docker.sock symlink on some macOS setups (e.g. Docker Desktop ≥ 4.x)
if [[ -S "${HOME}/.docker/run/docker.sock" ]]; then
    export DOCKER_HOST="unix://${HOME}/.docker/run/docker.sock"
fi

CLUSTER_NAME="healios-dev"
CHAOS_NS="healios-chaos"
KIND_CONFIG="deploy/kind/cluster.yaml"

GREEN='\033[0;32m'
YELLOW='\033[1;33m'
CYAN='\033[0;36m'
RED='\033[0;31m'
NC='\033[0m'

info()  { echo -e "${GREEN}[INFO]${NC}  $*"; }
warn()  { echo -e "${YELLOW}[WARN]${NC}  $*"; }
step()  { echo -e "${CYAN}━━━ $* ━━━${NC}"; }
fail()  { echo -e "${RED}[FAIL]${NC}  $*" >&2; exit 1; }

# ── Prerequisites ───────────────────────────────────────────────────────
check_prereqs() {
    for cmd in go docker kind kubectl; do
        command -v "$cmd" >/dev/null || fail "$cmd not found — install it first"
    done

    # Verify Docker daemon is actually responding (not just socket file present)
    info "checking Docker daemon..."
    local timeout=15 elapsed=0
    until docker info >/dev/null 2>&1; do
        if (( elapsed >= timeout )); then
            fail "Docker daemon not responding after ${timeout}s.\n  → Open Docker Desktop and wait for the whale icon to turn green, then retry."
        fi
        sleep 1; (( elapsed++ ))
        printf "\r  waiting for Docker daemon... %ds" "$elapsed"
    done
    echo ""
    info "prerequisites OK (go, docker, kind, kubectl)"
}

# ── Kind Cluster ────────────────────────────────────────────────────────
create_cluster() {
    if kind get clusters 2>/dev/null | grep -q "^${CLUSTER_NAME}$"; then
        info "Kind cluster '${CLUSTER_NAME}' already exists"
    else
        step "Creating Kind cluster '${CLUSTER_NAME}' (pulling ~750MB node image on first run — please wait)"
        info "Tip: you can watch Docker pull progress in Docker Desktop or with 'docker pull kindest/node:v1.32.0'"
        kind create cluster --config "$KIND_CONFIG" --name "$CLUSTER_NAME" --verbosity=1 \
            || fail "kind create cluster failed — is Docker running?"
    fi
    kubectl cluster-info --context "kind-${CLUSTER_NAME}" 2>/dev/null \
        && info "kubectl context set to kind-${CLUSTER_NAME}" \
        || warn "kubectl context check failed — context may still be set"
}

# ── Build & Load Images ────────────────────────────────────────────────
build_images() {
    # Detect host arch to build matching binary for the Docker image
    ARCH="$(go env GOARCH)"

    step "Building chaosapp binary (linux/${ARCH})"
    CGO_ENABLED=0 GOOS=linux GOARCH="${ARCH}" go build -ldflags="-s -w" -o bin/chaosapp ./cmd/chaosapp
    info "binary built: bin/chaosapp"

    step "Building chaosapp Docker image"
    docker build --platform "linux/${ARCH}" -t healios/chaosapp:latest -f deploy/docker/Dockerfile.chaosapp .
    info "image built: healios/chaosapp:latest"

    step "Loading image into Kind cluster '${CLUSTER_NAME}'"
    kind load docker-image healios/chaosapp:latest --name "$CLUSTER_NAME"
    info "image loaded into kind-${CLUSTER_NAME}"
}

# ── Deploy Chaos Workloads ──────────────────────────────────────────────
deploy_chaos() {
    step "Deploying chaos workloads into namespace '${CHAOS_NS}'"
    kubectl apply -f deploy/chaos/

    info "Waiting for pods to schedule..."
    sleep 3
    kubectl get pods -n "$CHAOS_NS" -o wide

    echo ""
    info "Chaos workloads deployed! Here's what will happen:"
    echo "  • chaos-oom         → OOMKilled after ~20s"
    echo "  • chaos-crashloop   → CrashLoopBackOff after ~5s"
    echo "  • chaos-cpu         → CPU throttled after ~15s"
    echo "  • chaos-imagepull   → ImagePullBackOff immediately"
    echo "  • chaos-readiness   → Readiness probe fails after ~15s"
    echo "  • chaos-healthy     → Stays healthy (control group)"
}

# ── Run Healios Controller ──────────────────────────────────────────────
run_controller() {
    step "Starting Healios controller (watching namespace: ${CHAOS_NS})"

    export HEALIOS_CLUSTER_NAME="$CLUSTER_NAME"
    export HEALIOS_WATCH_NAMESPACES="$CHAOS_NS"
    export HEALIOS_DRY_RUN="false"
    export HEALIOS_LOG_LEVEL="info"
    export HEALIOS_CONFIDENCE_THRESHOLD="0.60"
    export HEALIOS_MAX_PATCHES_PER_HOUR="30"
    export HEALIOS_STORAGE_DSN="sqlite:///tmp/healios-live.db"
    export HEALIOS_METRICS_ENABLED="true"
    export HEALIOS_METRICS_PORT="9090"
    export HEALIOS_API_PORT="8080"
    export HEALIOS_DEMO_PORT="3000"

    echo ""
    echo "  ╔══════════════════════════════════════════════════════╗"
    echo "  ║         HEALIOS LIVE DEMO — Real K8s Healing        ║"
    echo "  ║                                                      ║"
    echo "  ║  Controller API → http://localhost:8080              ║"
    echo "  ║  Prometheus     → http://localhost:9090/metrics      ║"
    echo "  ║  Dashboard      → http://localhost:3000              ║"
    echo "  ║                                                      ║"
    echo "  ║  Watch events:                                       ║"
    echo "  ║    kubectl get events -n healios-chaos -w            ║"
    echo "  ║    kubectl get pods -n healios-chaos -w              ║"
    echo "  ╚══════════════════════════════════════════════════════╝"
    echo ""

    go run ./cmd/controller
}

# ── Teardown ────────────────────────────────────────────────────────────
teardown() {
    step "Tearing down"
    kind delete cluster --name "$CLUSTER_NAME" 2>/dev/null || true
    rm -f /tmp/healios-live.db
    info "cluster deleted, database cleaned"
}

# ── Watch helper (run in another terminal) ──────────────────────────────
watch_events() {
    step "Watching K8s events in namespace '${CHAOS_NS}'"
    kubectl get events -n "$CHAOS_NS" -w
}

# ── Main ────────────────────────────────────────────────────────────────
case "${1:-full}" in
    full)
        check_prereqs
        create_cluster
        build_images
        deploy_chaos
        run_controller
        ;;
    chaos)
        build_images
        deploy_chaos
        ;;
    controller)
        run_controller
        ;;
    watch)
        watch_events
        ;;
    teardown)
        teardown
        ;;
    *)
        echo "Usage: $0 {full|chaos|controller|watch|teardown}"
        exit 1
        ;;
esac
