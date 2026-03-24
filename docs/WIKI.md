# Healios Wiki

This wiki is the operator-oriented runbook for Healios.

## 1. End-to-End Runtime Flow

1. Watchers receive pod/event updates from Kubernetes.
2. Incidents are normalized (`OOMKilled`, `CrashLoopBackOff`, `CPUThrottle`, etc.).
3. Rules propose a remediation action.
4. Simulation service calculates confidence/risk.
5. Confidence may be enriched with prediction signals.
6. Guardrails decide allow/block.
7. Action executes through Kubernetes patch/delete/update operations.
8. Result is persisted and broadcast through SSE/API.

## 2. Chaos Control Flow

1. Bootstrap healthy workloads using `POST /api/v1/chaos/bootstrap`.
2. Apply fault to selected workloads using `POST /api/v1/chaos/apply`.
3. Healios detects incident and executes remediation.
4. For OOM chaos workloads, Healios now resets `CHAOS_MODE=healthy` after mem-limit remediation.
5. Workload stabilizes and emits healthy logs.

## 3. API Endpoints

- `GET /api/v1/health` - service health
- `GET /api/v1/actions` - action history
- `GET /api/v1/settings` - fetch runtime settings used by dashboard
- `PUT /api/v1/settings` - update confidence/rate/rules/guardrails live
- `POST /api/v1/incidents/ingest` - ingest incidents from external systems/webhooks
- `GET /api/v1/chaos/status` - chaos workload status
- `POST /api/v1/chaos/bootstrap` - create healthy chaos workloads
- `POST /api/v1/chaos/apply` - inject chaos modes
- `POST /api/v1/chaos/reset` - return workloads to healthy mode

## 4. Dashboard Settings Flow

1. Open the controller dashboard (`/`).
2. Use the `Runtime Settings` section to adjust:
	- confidence threshold
	- rate limit per hour
	- auto remediation on/off
	- simulation fallback on/off
	- rule toggles
	- guardrail toggles
3. Click `SAVE SETTINGS` to apply immediately, no restart required.
4. A `settings` SSE event is emitted and shown in live feed.

## 5. Strict Production Mode

Use this profile for production behavior with no silent mock fallback:

```dotenv
HEALIOS_DRY_RUN=false
HEALIOS_ALLOW_SIMULATION_FALLBACK=false
HEALIOS_AI_ALLOW_MOCK=false
```

Expected behavior:
- If simulation service is unavailable, action is blocked.
- If Gemini is unavailable, controller fails startup.

## 6. Error Handling Strategy

- Config is validated at startup (`cfg.Validate()`); invalid settings fail fast.
- Simulation failures can either fallback or hard-block based on `HEALIOS_ALLOW_SIMULATION_FALLBACK`.
- Action failures are emitted to SSE and action logs with explicit status and reason.
- Storage purge and async services log errors without crashing control loop.

## 7. Environment Variables

Use `.env.example` as the source of truth. Critical groups:

- Core: cluster, dry-run, confidence, API port, logging
- Watcher: resync, dedup, namespace scope
- Simulation: URL + fallback mode
- AI: API key, model, mock allowance
- Storage: DSN + retention
- Security: RBAC + approval controls
- Notifications: Slack/PagerDuty/Webhooks/Email

## 8. Troubleshooting

## 9. Docker Deployment Flow

Use a pullable image and configure behavior through env vars:

```bash
docker run --rm -p 8080:8080 \
	--env-file .env \
	-v $KUBECONFIG:/kube/config:ro \
	-e KUBECONFIG=/kube/config \
	healios-controller:latest
```

Then:
- open dashboard at `http://localhost:8080/`
- configure rules/guardrails/thresholds in `Runtime Settings`
- bootstrap/apply chaos via dashboard or call `/api/v1/chaos/*`
- ingest incidents from external systems through `/api/v1/incidents/ingest`

### Actions are not applied
- Check `HEALIOS_DRY_RUN` is `false`.
- Check guardrail and confidence SSE events.
- Check rate limit (`HEALIOS_MAX_PATCHES_PER_HOUR`).

### OOM workload keeps crashing
- Verify deployment has label `healios.io/chaos-managed=true`.
- Verify mem-limit action succeeded in `/api/v1/actions`.
- Verify deployment env now includes `CHAOS_MODE=healthy` after heal.

### AI panel shows mock or disabled
- Set `GEMINI_API_KEY`.
- Set `HEALIOS_AI_ALLOW_MOCK=false` for strict mode.
- Check startup logs for Gemini init errors.
