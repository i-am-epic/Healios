"""Tests for the Healios simulation engine."""

import pytest

from healios_sim.engine import IncidentReplayer
from healios_sim.models import (
    ActionType,
    Incident,
    IncidentType,
    MetricSnapshot,
    ProposedAction,
    Severity,
)


@pytest.fixture
def replayer():
    return IncidentReplayer()


class TestOOMKillSimulation:
    def _make_oom_incident(self, mem_usage: int = 480, mem_limit: int = 512) -> Incident:
        return Incident(
            id="test-oom-1",
            clusterName="test-cluster",
            namespace="payments",
            podName="payment-svc-3",
            containerName="payment",
            deploymentName="payment-svc",
            type=IncidentType.OOM_KILLED,
            severity=Severity.HIGH,
            metrics=MetricSnapshot(memUsageMiB=mem_usage, memLimitMiB=mem_limit, restartCount=3),
            message="Container OOMKilled",
        )

    def _make_mem_action(self, incident_id: str = "test-oom-1", new_limit: int = 768) -> ProposedAction:
        return ProposedAction(
            id="action-1",
            incidentId=incident_id,
            type=ActionType.INCREASE_MEM_LIMIT,
            description=f"Increase memory limit to {new_limit}Mi",
            parameters={"currentLimitMiB": 512, "newLimitMiB": new_limit},
        )

    def test_oom_good_headroom(self, replayer):
        """A 50% memory increase should give high confidence."""
        incident = self._make_oom_incident(mem_usage=480, mem_limit=512)
        action = self._make_mem_action(new_limit=768)
        result = replayer.simulate(incident, action)

        assert result.confidenceScore >= 0.80
        assert result.predictedOutcome == "pod_stabilised"
        assert result.cascadeRisk is False

    def test_oom_tight_headroom(self, replayer):
        """A small increase should give lower confidence."""
        incident = self._make_oom_incident(mem_usage=500, mem_limit=512)
        action = self._make_mem_action(new_limit=540)
        result = replayer.simulate(incident, action)

        assert result.confidenceScore < 0.90
        assert result.riskScore > 0.10

    def test_oom_wrong_action_type(self, replayer):
        """Restarting a pod won't fix OOMKill — low confidence expected."""
        incident = self._make_oom_incident()
        action = ProposedAction(
            id="action-bad",
            incidentId="test-oom-1",
            type=ActionType.RESTART_POD,
            description="Restart pod",
            parameters={},
        )
        result = replayer.simulate(incident, action)

        assert result.confidenceScore <= 0.3
        assert result.predictedOutcome == "wrong_action_type"


class TestCrashLoopSimulation:
    def _make_crash_incident(self, restart_count: int = 4) -> Incident:
        return Incident(
            id="test-crash-1",
            namespace="orders",
            podName="order-worker-1",
            containerName="worker",
            type=IncidentType.CRASH_LOOP_BACK_OFF,
            severity=Severity.HIGH,
            metrics=MetricSnapshot(restartCount=restart_count),
            message="CrashLoopBackOff",
        )

    def test_transient_crashloop(self, replayer):
        """Low restart count should give reasonable confidence."""
        incident = self._make_crash_incident(restart_count=4)
        action = ProposedAction(
            id="action-restart",
            incidentId="test-crash-1",
            type=ActionType.RESTART_POD,
            description="Restart pod",
            parameters={},
        )
        result = replayer.simulate(incident, action)

        assert result.confidenceScore >= 0.75
        assert result.predictedOutcome == "likely_transient"

    def test_persistent_crashloop(self, replayer):
        """High restart count should give low confidence."""
        incident = self._make_crash_incident(restart_count=15)
        action = ProposedAction(
            id="action-restart",
            incidentId="test-crash-1",
            type=ActionType.RESTART_POD,
            description="Restart pod",
            parameters={},
        )
        result = replayer.simulate(incident, action)

        assert result.confidenceScore <= 0.35
        assert result.predictedOutcome == "likely_persistent_bug"
        assert result.cascadeRisk is True


class TestCPUThrottleSimulation:
    def test_cpu_throttle_resolved(self, replayer):
        """Good CPU increase should resolve throttling."""
        incident = Incident(
            id="test-cpu-1",
            namespace="api",
            podName="api-gateway-2",
            type=IncidentType.CPU_THROTTLE,
            severity=Severity.MEDIUM,
            metrics=MetricSnapshot(cpuLimitMillicores=500, cpuThrottlePercent=85.0),
        )
        action = ProposedAction(
            id="action-cpu",
            incidentId="test-cpu-1",
            type=ActionType.INCREASE_CPU_LIMIT,
            description="Increase CPU limit",
            parameters={"newLimitMillicores": 1500},
        )
        result = replayer.simulate(incident, action)

        assert result.confidenceScore >= 0.85
        assert result.predictedOutcome == "throttle_resolved"


class TestImagePullBackOffSimulation:
    def _make_imagepull_incident(self, pull_errors: int = 2) -> Incident:
        return Incident(
            id="test-imgpull-1",
            namespace="frontend",
            podName="web-app-1",
            containerName="web",
            type=IncidentType.IMAGE_PULL_BACK_OFF,
            severity=Severity.HIGH,
            metrics=MetricSnapshot(imagePullErrors=pull_errors),
            message="ImagePullBackOff",
        )

    def test_imagepull_rollback_low_errors(self, replayer):
        """Low pull errors + rollback should give high confidence."""
        incident = self._make_imagepull_incident(pull_errors=2)
        action = ProposedAction(
            id="action-rollback",
            incidentId="test-imgpull-1",
            type=ActionType.ROLLBACK,
            description="Rollback to previous image",
        )
        result = replayer.simulate(incident, action)

        assert result.confidenceScore >= 0.80
        assert result.predictedOutcome == "rollback_likely_fixes"

    def test_imagepull_rollback_high_errors(self, replayer):
        """Many pull errors + rollback still helps but lower confidence."""
        incident = self._make_imagepull_incident(pull_errors=8)
        action = ProposedAction(
            id="action-rollback",
            incidentId="test-imgpull-1",
            type=ActionType.ROLLBACK,
            description="Rollback to previous image",
        )
        result = replayer.simulate(incident, action)

        assert result.confidenceScore >= 0.65
        assert result.predictedOutcome == "rollback_helps_investigate"
        assert result.cascadeRisk is True

    def test_imagepull_wrong_action(self, replayer):
        """Restarting won't fix ImagePullBackOff."""
        incident = self._make_imagepull_incident()
        action = ProposedAction(
            id="action-bad",
            incidentId="test-imgpull-1",
            type=ActionType.RESTART_POD,
            description="Restart pod",
        )
        result = replayer.simulate(incident, action)

        assert result.confidenceScore <= 0.3
        assert result.predictedOutcome == "wrong_action_type"


class TestNodeNotReadySimulation:
    def test_cordon_network_unavailable(self, replayer):
        """Cordoning a node with NetworkUnavailable should give high confidence."""
        incident = Incident(
            id="test-node-1",
            namespace="kube-system",
            podName="coredns-1",
            type=IncidentType.NODE_NOT_READY,
            severity=Severity.CRITICAL,
            metrics=MetricSnapshot(nodeCondition="NetworkUnavailable"),
        )
        action = ProposedAction(
            id="action-cordon",
            incidentId="test-node-1",
            type=ActionType.CORDON_NODE,
            description="Cordon unhealthy node",
        )
        result = replayer.simulate(incident, action)

        assert result.confidenceScore >= 0.75
        assert result.predictedOutcome == "node_cordoned_reschedule"
        assert result.cascadeRisk is True

    def test_node_wrong_action(self, replayer):
        """Restarting a pod won't fix NodeNotReady."""
        incident = Incident(
            id="test-node-1",
            namespace="kube-system",
            podName="coredns-1",
            type=IncidentType.NODE_NOT_READY,
            severity=Severity.CRITICAL,
            metrics=MetricSnapshot(nodeCondition="Unknown"),
        )
        action = ProposedAction(
            id="action-bad",
            incidentId="test-node-1",
            type=ActionType.RESTART_POD,
            description="Restart pod",
        )
        result = replayer.simulate(incident, action)

        assert result.confidenceScore <= 0.25
        assert result.predictedOutcome == "wrong_action_type"


class TestDiskPressureSimulation:
    def test_disk_cleanup_moderate(self, replayer):
        """Moderate disk pressure should be well-resolved by cleanup."""
        incident = Incident(
            id="test-disk-1",
            namespace="logging",
            podName="fluentd-1",
            type=IncidentType.DISK_PRESSURE,
            severity=Severity.HIGH,
            metrics=MetricSnapshot(diskUsagePercent=88.0),
        )
        action = ProposedAction(
            id="action-clean",
            incidentId="test-disk-1",
            type=ActionType.CLEAN_DISK,
            description="Clean disk on node",
        )
        result = replayer.simulate(incident, action)

        assert result.confidenceScore >= 0.80
        assert result.predictedOutcome == "disk_cleanup_effective"

    def test_disk_critical(self, replayer):
        """Critical disk usage gives lower cleanup confidence."""
        incident = Incident(
            id="test-disk-2",
            namespace="logging",
            podName="fluentd-1",
            type=IncidentType.DISK_PRESSURE,
            severity=Severity.CRITICAL,
            metrics=MetricSnapshot(diskUsagePercent=97.0),
        )
        action = ProposedAction(
            id="action-clean",
            incidentId="test-disk-2",
            type=ActionType.CLEAN_DISK,
            description="Clean disk on node",
        )
        result = replayer.simulate(incident, action)

        assert result.confidenceScore <= 0.65
        assert result.predictedOutcome == "critical_disk_cleanup"
        assert result.cascadeRisk is True

    def test_disk_wrong_action(self, replayer):
        """Restarting a pod won't fix DiskPressure."""
        incident = Incident(
            id="test-disk-1",
            namespace="logging",
            podName="fluentd-1",
            type=IncidentType.DISK_PRESSURE,
            severity=Severity.HIGH,
            metrics=MetricSnapshot(diskUsagePercent=90.0),
        )
        action = ProposedAction(
            id="action-bad",
            incidentId="test-disk-1",
            type=ActionType.RESTART_POD,
            description="Restart pod",
        )
        result = replayer.simulate(incident, action)

        assert result.confidenceScore <= 0.25


class TestReadinessProbeSimulation:
    def test_restart_few_failures(self, replayer):
        """Few probe failures — restart should help."""
        incident = Incident(
            id="test-probe-1",
            namespace="api",
            podName="healthcheck-svc-1",
            type=IncidentType.READINESS_PROBE_FAIL,
            severity=Severity.MEDIUM,
            metrics=MetricSnapshot(probeFailCount=3),
        )
        action = ProposedAction(
            id="action-restart",
            incidentId="test-probe-1",
            type=ActionType.RESTART_POD,
            description="Restart pod",
        )
        result = replayer.simulate(incident, action)

        assert result.confidenceScore >= 0.75
        assert result.predictedOutcome == "restart_clears_probe"

    def test_restart_many_failures(self, replayer):
        """Many probe failures — restart unlikely to help."""
        incident = Incident(
            id="test-probe-2",
            namespace="api",
            podName="healthcheck-svc-1",
            type=IncidentType.READINESS_PROBE_FAIL,
            severity=Severity.HIGH,
            metrics=MetricSnapshot(probeFailCount=20),
        )
        action = ProposedAction(
            id="action-restart",
            incidentId="test-probe-2",
            type=ActionType.RESTART_POD,
            description="Restart pod",
        )
        result = replayer.simulate(incident, action)

        assert result.confidenceScore <= 0.35
        assert result.predictedOutcome == "likely_config_issue"
        assert result.cascadeRisk is True

    def test_probe_wrong_action(self, replayer):
        """Scaling up won't fix readiness probe failures."""
        incident = Incident(
            id="test-probe-1",
            namespace="api",
            podName="healthcheck-svc-1",
            type=IncidentType.READINESS_PROBE_FAIL,
            severity=Severity.MEDIUM,
            metrics=MetricSnapshot(probeFailCount=5),
        )
        action = ProposedAction(
            id="action-bad",
            incidentId="test-probe-1",
            type=ActionType.SCALE_UP,
            description="Scale up deployment",
        )
        result = replayer.simulate(incident, action)

        assert result.confidenceScore <= 0.3
        assert result.predictedOutcome == "wrong_action_type"


class TestTTFEnrichedSimulation:
    """Tests for Phase 2 TTF-enriched prediction simulation."""

    def _make_oom_incident(self) -> Incident:
        return Incident(
            id="test-pred-1",
            namespace="payments",
            podName="payment-svc-3",
            type=IncidentType.OOM_KILLED,
            severity=Severity.HIGH,
            metrics=MetricSnapshot(memUsageMiB=480, memLimitMiB=512, restartCount=3),
        )

    def _make_mem_action(self) -> ProposedAction:
        return ProposedAction(
            id="action-pred",
            incidentId="test-pred-1",
            type=ActionType.INCREASE_MEM_LIMIT,
            description="Increase memory",
            parameters={"newLimitMiB": 768},
        )

    def test_critical_ttf_boosts_confidence(self, replayer):
        """Short TTF should boost confidence via urgency."""
        result = replayer.simulate_with_ttf(
            incident=self._make_oom_incident(),
            action=self._make_mem_action(),
            base_confidence=0.85,
            ttf_seconds=120,
            trend_per_second=1.5,
            metric_name="memory",
        )

        assert result.urgencyLevel == "critical"
        assert result.enrichedConfidence > result.confidenceScore
        assert result.ttfAdjustment == 0.10

    def test_low_ttf_no_boost(self, replayer):
        """Long TTF should get no urgency boost."""
        result = replayer.simulate_with_ttf(
            incident=self._make_oom_incident(),
            action=self._make_mem_action(),
            base_confidence=0.50,
            ttf_seconds=10000,
            trend_per_second=0.01,
            metric_name="memory",
        )

        assert result.urgencyLevel == "low"
        assert result.ttfAdjustment == 0.0

    def test_imminent_failure(self, replayer):
        """Zero TTF = imminent failure, max boost."""
        result = replayer.simulate_with_ttf(
            incident=self._make_oom_incident(),
            action=self._make_mem_action(),
            base_confidence=0.90,
            ttf_seconds=0,
            trend_per_second=5.0,
            metric_name="memory",
        )

        assert result.urgencyLevel == "imminent"
        assert result.ttfAdjustment == 0.12
        assert result.enrichedConfidence <= 0.99
