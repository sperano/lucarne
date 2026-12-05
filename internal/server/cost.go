package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/sperano/lucarne/contract"
	"github.com/sperano/lucarne/internal/cost"
)

// CostReader reads a run's estimated cost; *cost.Reader is one.
type CostReader interface {
	RunCost(ctx context.Context, key contract.RunKey) (contract.RunCost, error)
}

var _ CostReader = (*cost.Reader)(nil)

// Messages of the cost endpoint's errors; the error itself, which can name
// Sillage's address, is only logged.
const (
	costNotFoundMessage    = "Sillage holds no cost of this run: it has not seen the run yet"
	costUnavailableMessage = "Sillage's cost of this run could not be read"
)

// cost answers GET /api/v1/runs/{cluster}/{namespace}/{taskUID}/cost: the
// run's estimated cost, as Sillage reports it. A server that reads no cost
// answers 204: costs are optional, and an error status would be a console
// error on every finished run's page.
func (s *server) cost(w http.ResponseWriter, r *http.Request) {
	if _, err := runKey(r); err == nil && s.costs == nil {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	key, ok := s.servedRunKey(w, r)
	if !ok {
		return
	}
	c, err := s.costs.RunCost(r.Context(), key)
	switch {
	case err == nil:
		s.writeJSON(w, http.StatusOK, c)
	case errors.Is(err, cost.ErrNotFound):
		s.writeError(w, http.StatusNotFound, contract.ErrorCostNotFound, costNotFoundMessage)
	case errors.Is(err, cost.ErrUnavailable):
		s.writeError(w, http.StatusServiceUnavailable, contract.ErrorUnavailable, costUnavailableMessage)
		s.logger.Warn("serve cost", "run", key.LinkPath(), "error", err)
	default:
		s.runError(w, r, key, err)
	}
}
