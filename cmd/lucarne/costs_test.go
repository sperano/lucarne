package main

import (
	"log/slog"
	"testing"

	"github.com/sperano/lucarne/contract"
	"github.com/sperano/lucarne/internal/cost"
	"github.com/sperano/lucarne/internal/stream/streamtest"
)

func TestNewCosts(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.DiscardHandler)
	runs := streamtest.NewSource(contract.PhaseSucceeded, contract.RunnerClaudeCode)
	t.Run("off without an API URL", func(t *testing.T) {
		t.Parallel()
		for _, urls := range []sillageURLs{{}, {public: "https://sillage.example.com"}} {
			costs, err := newCosts(urls, runs, logger)
			if err != nil || costs != nil {
				t.Errorf("newCosts(%+v) = %v, %v; want nil, nil", urls, costs, err)
			}
		}
	})
	t.Run("a reader with an API URL", func(t *testing.T) {
		t.Parallel()
		costs, err := newCosts(sillageURLs{api: "http://sillage.sillage.svc"}, runs, logger)
		if _, ok := costs.(*cost.Reader); err != nil || !ok {
			t.Errorf("newCosts = %T, %v; want a *cost.Reader", costs, err)
		}
	})
	t.Run("a bad URL", func(t *testing.T) {
		t.Parallel()
		for _, urls := range []sillageURLs{{api: "sillage"}, {api: "http://sillage.sillage.svc", public: "ftp://x"}} {
			costs, err := newCosts(urls, runs, logger)
			if err == nil || costs != nil {
				t.Errorf("newCosts(%+v) = %v, %v; want an error and no reader", urls, costs, err)
			}
		}
	})
}
