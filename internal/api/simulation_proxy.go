package api

import (
	"io"
	"net/http"
	"strings"
)

func (s *Server) handleSimulationSimulate(w http.ResponseWriter, r *http.Request) {
	s.forwardSimulationRequest(w, r, "/api/v1/simulate")
}

func (s *Server) handleSimulationPredict(w http.ResponseWriter, r *http.Request) {
	s.forwardSimulationRequest(w, r, "/api/v1/predict")
}

func (s *Server) forwardSimulationRequest(w http.ResponseWriter, r *http.Request, path string) {
	if s.simulationURL == "" {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "simulation URL is not configured"})
		return
	}

	url := strings.TrimRight(s.simulationURL, "/") + path
	proxyReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, url, r.Body)
	if err != nil {
		s.writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create simulation request"})
		return
	}
	proxyReq.Header.Set("Content-Type", "application/json")

	resp, err := s.httpClient.Do(proxyReq)
	if err != nil {
		s.writeJSON(w, http.StatusBadGateway, map[string]string{"error": "simulation service unreachable", "details": err.Error()})
		return
	}
	defer resp.Body.Close()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
