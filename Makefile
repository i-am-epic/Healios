.PHONY: build test sim-test docker-up docker-down kind-create kind-delete run sim-run lint clean fmt help demo

# ─── Variables ──────────────────────────────────────────────────────
GO          := go
GOFLAGS     := -trimpath
BINARY      := healios-controller
BIN_DIR     := bin
SIM_DIR     := simulation
DOCKER_COMP := deploy/docker/docker-compose.yml
KIND_CFG    := deploy/kind/cluster.yaml
KIND_NAME   := healios-dev

# ─── Build ──────────────────────────────────────────────────────────
build: ## Build Go controller binary
	@mkdir -p $(BIN_DIR)
	$(GO) build $(GOFLAGS) -o $(BIN_DIR)/$(BINARY) ./cmd/controller

# ─── Test ───────────────────────────────────────────────────────────
test: ## Run Go tests
	$(GO) test -v -race -count=1 ./...

sim-test: ## Run Python simulation tests
	cd $(SIM_DIR) && python -m pytest tests/ -v

test-all: test sim-test ## Run all tests

# ─── Lint / Format ──────────────────────────────────────────────────
lint: ## Run Go vet
	$(GO) vet ./...

fmt: ## Format Go code
	gofmt -w -s .

# ─── Local Run ──────────────────────────────────────────────────────
run: build ## Run controller locally (uses env/.env values)
	$(BIN_DIR)/$(BINARY)

sim-run: ## Run simulation service locally
	cd $(SIM_DIR) && uvicorn healios_sim.app:app --host 0.0.0.0 --port 8100 --reload

# ─── Docker ─────────────────────────────────────────────────────────
docker-up: ## Start all services via Docker Compose
	docker compose -f $(DOCKER_COMP) up --build -d

docker-down: ## Stop all Docker Compose services
	docker compose -f $(DOCKER_COMP) down

docker-logs: ## Tail Docker Compose logs
	docker compose -f $(DOCKER_COMP) logs -f

# ─── Kind Cluster ───────────────────────────────────────────────────
kind-create: ## Create local Kind cluster
	kind create cluster --config $(KIND_CFG)

kind-delete: ## Delete local Kind cluster
	kind delete cluster --name $(KIND_NAME)

# ─── Demo Dashboard ─────────────────────────────────────────────────
demo: ## Launch interactive dashboard (no K8s needed)
	$(GO) run ./cmd/demo

# ─── Clean ──────────────────────────────────────────────────────────
clean: ## Remove build artifacts
	rm -rf $(BIN_DIR)
	$(GO) clean -cache

# ─── Help ───────────────────────────────────────────────────────────
help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}'
