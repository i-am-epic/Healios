"""
Healios Simulation Engine — IncidentReplayer

Replays historical metrics for an incident, applies the proposed action
in simulation, and computes a confidence score for the fix.

MVP uses deterministic rules. Phase 2 replaces this with ML models.
"""

import uuid

from .models import (
    ActionType,
    Incident,
    IncidentType,
    PredictionResult,
    ProposedAction,
    SimulationResult,
)


class IncidentReplayer:
    """Simulates the effect of a proposed action on an incident scenario."""

    def simulate(self, incident: Incident, action: ProposedAction) -> SimulationResult:
        """Run the simulation and return a scored result."""
        sim_id = f"sim_{uuid.uuid4().hex[:12]}"

        match incident.type:
            case IncidentType.OOM_KILLED:
                return self._simulate_oom(sim_id, incident, action)
            case IncidentType.CRASH_LOOP_BACK_OFF:
                return self._simulate_crashloop(sim_id, incident, action)
            case IncidentType.CPU_THROTTLE:
                return self._simulate_cpu_throttle(sim_id, incident, action)
            case IncidentType.IMAGE_PULL_BACK_OFF:
                return self._simulate_imagepull(sim_id, incident, action)
            case IncidentType.NODE_NOT_READY:
                return self._simulate_node_notready(sim_id, incident, action)
            case IncidentType.DISK_PRESSURE:
                return self._simulate_disk_pressure(sim_id, incident, action)
            case IncidentType.READINESS_PROBE_FAIL:
                return self._simulate_readiness_probe(sim_id, incident, action)
            case _:
                return SimulationResult(
                    simulationId=sim_id,
                    incidentId=incident.id,
                    confidenceScore=0.5,
                    predictedOutcome="unknown_scenario",
                    riskScore=0.5,
                    cascadeRisk=False,
                    explanation="Unknown incident type — cannot simulate",
                )

    def _simulate_oom(
        self, sim_id: str, incident: Incident, action: ProposedAction
    ) -> SimulationResult:
        """Simulate an OOMKill fix with deterministic usage-aware headroom checks."""
        metrics = incident.metrics
        current_limit = metrics.memLimitMiB or 512
        current_usage = metrics.memUsageMiB or int(current_limit * 0.95)

        if action.type != ActionType.INCREASE_MEM_LIMIT:
            return SimulationResult(
                simulationId=sim_id,
                incidentId=incident.id,
                confidenceScore=0.3,
                predictedOutcome="wrong_action_type",
                riskScore=0.7,
                cascadeRisk=False,
                explanation=f"Action type {action.type} is not appropriate for OOMKill",
            )

        new_limit = action.parameters.get("newLimitMiB", int(current_limit * 1.3))
        # Deterministic projected peak keeps results stable for identical inputs.
        projected_peak = float(current_usage) * 1.08
        headroom_ratio = (new_limit - projected_peak) / new_limit if new_limit > 0 else 0

        if headroom_ratio >= 0.18:
            confidence = min(0.98, 0.86 + (headroom_ratio-0.18)*0.25)
            outcome = "pod_stabilised"
            risk = max(0.02, 1.0 - confidence)
            explanation = (
                f"Projected peak {projected_peak:.0f}Mi stays below proposed limit {new_limit}Mi "
                f"with {headroom_ratio:.0%} headroom. Fix is likely to stabilise the pod."
            )
        elif headroom_ratio >= 0.08:
            confidence = 0.70 + (headroom_ratio-0.08)*0.7
            outcome = "marginal_fix"
            risk = max(0.18, 1.0 - confidence)
            explanation = (
                f"Projected peak {projected_peak:.0f}Mi is under the proposed limit {new_limit}Mi, "
                f"but headroom is only {headroom_ratio:.0%}. Fix may be temporary."
            )
        elif headroom_ratio >= 0.0:
            confidence = 0.55
            outcome = "tight_limit"
            risk = 0.45
            explanation = (
                f"Projected peak {projected_peak:.0f}Mi is close to limit {new_limit}Mi. "
                "A larger memory increase is recommended."
            )
        else:
            deficit = abs(headroom_ratio)
            confidence = max(0.20, 0.45 - deficit*0.6)
            outcome = "insufficient_fix"
            risk = min(0.90, 1.0 - confidence)
            explanation = (
                f"Projected peak {projected_peak:.0f}Mi exceeds proposed limit {new_limit}Mi. "
                f"Deficit is {deficit:.0%}, so this fix will likely not prevent the next OOMKill."
            )

        return SimulationResult(
            simulationId=sim_id,
            incidentId=incident.id,
            confidenceScore=round(confidence, 3),
            predictedOutcome=outcome,
            riskScore=round(risk, 3),
            cascadeRisk=False,
            explanation=explanation,
        )

    def _simulate_crashloop(
        self, sim_id: str, incident: Incident, action: ProposedAction
    ) -> SimulationResult:
        """Simulate a CrashLoopBackOff fix."""
        restart_count = incident.metrics.restartCount

        if action.type != ActionType.RESTART_POD:
            return SimulationResult(
                simulationId=sim_id,
                incidentId=incident.id,
                confidenceScore=0.3,
                predictedOutcome="wrong_action_type",
                riskScore=0.6,
                cascadeRisk=False,
                explanation=f"Action type {action.type} won't resolve CrashLoopBackOff",
            )

        # Heuristic: if restart count is low, a fresh restart often helps
        # (transient errors). If very high, it's likely a code/config issue.
        if restart_count <= 5:
            confidence = 0.88
            outcome = "likely_transient"
            explanation = (
                f"Pod has restarted {restart_count} times — likely transient. "
                f"A clean restart has a strong chance of resolving a startup race or transient dependency issue."
            )
        elif restart_count <= 10:
            confidence = 0.55
            outcome = "possibly_persistent"
            explanation = (
                f"Pod has restarted {restart_count} times — may be a persistent issue. "
                f"Restart may help temporarily, but root cause investigation recommended."
            )
        else:
            confidence = 0.30
            outcome = "likely_persistent_bug"
            explanation = (
                f"Pod has restarted {restart_count} times — almost certainly a code/config bug. "
                f"Restart will not resolve. Human investigation required."
            )

        return SimulationResult(
            simulationId=sim_id,
            incidentId=incident.id,
            confidenceScore=round(confidence, 3),
            predictedOutcome=outcome,
            riskScore=round(1.0 - confidence, 3),
            cascadeRisk=restart_count > 8,
            explanation=explanation,
        )

    def _simulate_cpu_throttle(
        self, sim_id: str, incident: Incident, action: ProposedAction
    ) -> SimulationResult:
        """Simulate a CPU throttle fix."""
        metrics = incident.metrics
        current_limit = metrics.cpuLimitMillicores or 500
        throttle_pct = metrics.cpuThrottlePercent or 80.0

        if action.type != ActionType.INCREASE_CPU_LIMIT:
            return SimulationResult(
                simulationId=sim_id,
                incidentId=incident.id,
                confidenceScore=0.3,
                predictedOutcome="wrong_action_type",
                riskScore=0.6,
                cascadeRisk=False,
                explanation=f"Action type {action.type} won't resolve CPU throttling",
            )

        new_limit = action.parameters.get("newLimitMillicores", int(current_limit * 1.2))
        increase_ratio = (new_limit - current_limit) / current_limit if current_limit > 0 else 0

        # Estimate new throttle percentage
        estimated_new_throttle = throttle_pct * (current_limit / new_limit) if new_limit > 0 else throttle_pct

        if estimated_new_throttle < 30:
            confidence = 0.92
            outcome = "throttle_resolved"
            explanation = (
                f"Increasing CPU from {current_limit}m to {new_limit}m (+{increase_ratio:.0%}) "
                f"reduces estimated throttle from {throttle_pct:.0f}% to {estimated_new_throttle:.0f}%."
            )
        elif estimated_new_throttle < 60:
            confidence = 0.75
            outcome = "throttle_reduced"
            explanation = (
                f"CPU increase reduces throttle to ~{estimated_new_throttle:.0f}% — "
                f"improved but may still experience some throttling."
            )
        else:
            confidence = 0.45
            outcome = "insufficient_increase"
            explanation = (
                f"Even after increase, estimated throttle is {estimated_new_throttle:.0f}%. "
                f"A larger increase or architectural change may be needed."
            )

        return SimulationResult(
            simulationId=sim_id,
            incidentId=incident.id,
            confidenceScore=round(confidence, 3),
            predictedOutcome=outcome,
            riskScore=round(max(0.05, estimated_new_throttle / 100), 3),
            cascadeRisk=False,
            explanation=explanation,
        )

    def _simulate_imagepull(
        self, sim_id: str, incident: Incident, action: ProposedAction
    ) -> SimulationResult:
        """Simulate an ImagePullBackOff fix."""
        pull_errors = incident.metrics.imagePullErrors

        if action.type != ActionType.ROLLBACK:
            return SimulationResult(
                simulationId=sim_id,
                incidentId=incident.id,
                confidenceScore=0.3,
                predictedOutcome="wrong_action_type",
                riskScore=0.6,
                cascadeRisk=False,
                explanation=f"Action type {action.type} won't resolve ImagePullBackOff — rollback to a known-good image is recommended",
            )

        if pull_errors <= 3:
            confidence = 0.85
            outcome = "rollback_likely_fixes"
            explanation = (
                f"Only {pull_errors} pull errors — likely a bad tag or transient registry issue. "
                f"Rolling back to the previous image should resolve."
            )
        else:
            confidence = 0.70
            outcome = "rollback_helps_investigate"
            explanation = (
                f"{pull_errors} pull errors — persistent issue. "
                f"Rollback restores service but registry/image investigation needed."
            )

        return SimulationResult(
            simulationId=sim_id,
            incidentId=incident.id,
            confidenceScore=round(confidence, 3),
            predictedOutcome=outcome,
            riskScore=round(1.0 - confidence, 3),
            cascadeRisk=pull_errors > 5,
            explanation=explanation,
        )

    def _simulate_node_notready(
        self, sim_id: str, incident: Incident, action: ProposedAction
    ) -> SimulationResult:
        """Simulate a NodeNotReady fix by cordoning the node."""
        node_condition = incident.metrics.nodeCondition

        if action.type != ActionType.CORDON_NODE:
            return SimulationResult(
                simulationId=sim_id,
                incidentId=incident.id,
                confidenceScore=0.25,
                predictedOutcome="wrong_action_type",
                riskScore=0.7,
                cascadeRisk=True,
                explanation=f"Action type {action.type} won't resolve NodeNotReady — cordon the node to prevent scheduling",
            )

        if node_condition in ("NetworkUnavailable", "Unknown"):
            confidence = 0.80
            outcome = "node_cordoned_reschedule"
            explanation = (
                f"Node condition is '{node_condition}'. Cordoning prevents new pods from scheduling "
                f"on unhealthy node. Existing pods will be rescheduled by controllers."
            )
        else:
            confidence = 0.75
            outcome = "node_cordoned"
            explanation = (
                f"Cordoning node removes it from scheduling pool. "
                f"Pods will migrate to healthy nodes."
            )

        return SimulationResult(
            simulationId=sim_id,
            incidentId=incident.id,
            confidenceScore=round(confidence, 3),
            predictedOutcome=outcome,
            riskScore=round(1.0 - confidence, 3),
            cascadeRisk=True,
            explanation=explanation,
        )

    def _simulate_disk_pressure(
        self, sim_id: str, incident: Incident, action: ProposedAction
    ) -> SimulationResult:
        """Simulate a DiskPressure fix by cleaning disk."""
        disk_usage = incident.metrics.diskUsagePercent

        if action.type != ActionType.CLEAN_DISK:
            return SimulationResult(
                simulationId=sim_id,
                incidentId=incident.id,
                confidenceScore=0.25,
                predictedOutcome="wrong_action_type",
                riskScore=0.7,
                cascadeRisk=True,
                explanation=f"Action type {action.type} won't resolve DiskPressure — disk cleanup required",
            )

        if disk_usage >= 95:
            confidence = 0.60
            outcome = "critical_disk_cleanup"
            explanation = (
                f"Disk usage is at {disk_usage:.0f}% — critically full. "
                f"Cleanup may free space but capacity expansion likely needed."
            )
        elif disk_usage >= 85:
            confidence = 0.85
            outcome = "disk_cleanup_effective"
            explanation = (
                f"Disk usage at {disk_usage:.0f}%. Cleanup of old logs, images, "
                f"and temp files should bring usage below eviction threshold."
            )
        else:
            confidence = 0.90
            outcome = "disk_cleanup_sufficient"
            explanation = (
                f"Disk usage at {disk_usage:.0f}% — moderate pressure. "
                f"Cleanup should fully resolve the condition."
            )

        return SimulationResult(
            simulationId=sim_id,
            incidentId=incident.id,
            confidenceScore=round(confidence, 3),
            predictedOutcome=outcome,
            riskScore=round(max(0.05, disk_usage / 100 - 0.15), 3),
            cascadeRisk=disk_usage >= 95,
            explanation=explanation,
        )

    def _simulate_readiness_probe(
        self, sim_id: str, incident: Incident, action: ProposedAction
    ) -> SimulationResult:
        """Simulate a readiness probe failure fix."""
        probe_fails = incident.metrics.probeFailCount

        if action.type != ActionType.RESTART_POD:
            return SimulationResult(
                simulationId=sim_id,
                incidentId=incident.id,
                confidenceScore=0.3,
                predictedOutcome="wrong_action_type",
                riskScore=0.6,
                cascadeRisk=False,
                explanation=f"Action type {action.type} won't resolve readiness probe failures",
            )

        if probe_fails <= 5:
            confidence = 0.88
            outcome = "restart_clears_probe"
            explanation = (
                f"Only {probe_fails} probe failures — likely transient. "
                f"A clean pod restart has a high probability of allowing the container "
                f"to pass readiness checks on the next startup cycle."
            )
        elif probe_fails <= 15:
            confidence = 0.55
            outcome = "restart_may_help"
            explanation = (
                f"{probe_fails} probe failures suggest a deeper issue. "
                f"Restart may help temporarily but root cause should be investigated."
            )
        else:
            confidence = 0.30
            outcome = "likely_config_issue"
            explanation = (
                f"{probe_fails} probe failures — likely a misconfigured probe or app bug. "
                f"Restart alone is unlikely to resolve. Review probe configuration."
            )

        return SimulationResult(
            simulationId=sim_id,
            incidentId=incident.id,
            confidenceScore=round(confidence, 3),
            predictedOutcome=outcome,
            riskScore=round(1.0 - confidence, 3),
            cascadeRisk=probe_fails > 15,
            explanation=explanation,
        )

    # ── Phase 2: TTF-enriched simulation ─────────────────────────

    def simulate_with_ttf(
        self,
        incident: Incident,
        action: ProposedAction,
        base_confidence: float,
        ttf_seconds: float,
        trend_per_second: float,
        metric_name: str,
    ) -> PredictionResult:
        """Run normal simulation, then enrich confidence with TTF data."""
        sim_result = self.simulate(incident, action)

        # Determine urgency from TTF
        if ttf_seconds <= 0:
            urgency = "imminent"
            ttf_boost = 0.12
        elif ttf_seconds < 300:
            urgency = "critical"
            ttf_boost = 0.10
        elif ttf_seconds < 1800:
            urgency = "high"
            ttf_boost = 0.05
        elif ttf_seconds < 7200:
            urgency = "medium"
            ttf_boost = 0.02
        else:
            urgency = "low"
            ttf_boost = 0.0

        # Blend: start from simulation confidence, boost by TTF urgency
        enriched = min(0.99, sim_result.confidenceScore + ttf_boost)

        # If base_confidence from Go prediction engine is provided, average
        if base_confidence > 0:
            enriched = min(0.99, (enriched + base_confidence) / 2 + ttf_boost)

        explanation = (
            f"{sim_result.explanation} "
            f"[TTF: {metric_name} trending at {trend_per_second * 60:+.1f}/min, "
            f"failure in ~{ttf_seconds:.0f}s — urgency={urgency}]"
        )

        return PredictionResult(
            simulationId=sim_result.simulationId,
            incidentId=sim_result.incidentId,
            confidenceScore=round(sim_result.confidenceScore, 3),
            enrichedConfidence=round(enriched, 3),
            predictedOutcome=sim_result.predictedOutcome,
            riskScore=round(sim_result.riskScore, 3),
            cascadeRisk=sim_result.cascadeRisk,
            ttfAdjustment=round(ttf_boost, 3),
            urgencyLevel=urgency,
            explanation=explanation,
        )
