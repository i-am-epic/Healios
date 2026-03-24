"""
Healios Simulation Service — FastAPI application.

Provides the /api/v1/simulate endpoint consumed by the Go controller.
"""

import logging

from fastapi import FastAPI, HTTPException

from .engine import IncidentReplayer
from .models import PredictionRequest, PredictionResult, SimulationRequest, SimulationResult

logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
logger = logging.getLogger("healios.simulation")

app = FastAPI(
    title="Healios Simulation Engine",
    version="0.1.0",
    description="Simulates proposed Kubernetes fixes and scores confidence.",
)

replayer = IncidentReplayer()


@app.get("/api/v1/health")
def health():
    return {"status": "healthy", "service": "healios-simulation"}


@app.post("/api/v1/simulate", response_model=SimulationResult)
def simulate(request: SimulationRequest):
    """Run a simulation for the proposed action against the incident."""
    logger.info(
        "Simulation request: incident=%s action=%s",
        request.incidentId,
        request.action.type,
    )

    try:
        result = replayer.simulate(request.incident, request.action)
    except Exception as e:
        logger.exception("Simulation failed: %s", e)
        raise HTTPException(status_code=500, detail=f"Simulation error: {e}") from e

    logger.info(
        "Simulation result: id=%s confidence=%.2f outcome=%s",
        result.simulationId,
        result.confidenceScore,
        result.predictedOutcome,
    )

    return result


@app.post("/api/v1/predict", response_model=PredictionResult)
def predict(request: PredictionRequest):
    """Run simulation enriched with TTF prediction data."""
    logger.info(
        "Prediction request: incident=%s ttf=%.0fs metric=%s",
        request.incidentId,
        request.ttfSeconds,
        request.metricName,
    )

    try:
        result = replayer.simulate_with_ttf(
            incident=request.incident,
            action=request.action,
            base_confidence=request.baseConfidence,
            ttf_seconds=request.ttfSeconds,
            trend_per_second=request.trendPerSecond,
            metric_name=request.metricName,
        )
    except Exception as e:
        logger.exception("Prediction enrichment failed: %s", e)
        raise HTTPException(status_code=500, detail=f"Prediction error: {e}") from e

    logger.info(
        "Prediction result: id=%s enriched=%.2f urgency=%s",
        result.simulationId,
        result.enrichedConfidence,
        result.urgencyLevel,
    )

    return result
