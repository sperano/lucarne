package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/sperano/lucarne/contract"
	"github.com/sperano/lucarne/internal/cost"
	"github.com/sperano/lucarne/internal/kube"
	"github.com/sperano/lucarne/internal/stream"
	"github.com/sperano/lucarne/internal/stream/streamtest"
)

// sillageTaskCost is a Sillage cost.TaskCost of one run, streamtest's.
const sillageTaskCost = `{"root":{"task":{"instance":"tracker.example.com","id":7}},` +
	`"prices":{"version":"2026-11-22.1","verifiedAt":"2026-11-22"},` +
	`"assumptions":[{"code":"list-prices","text":"Standard list prices."}],` +
	`"total":{"status":"complete","estimatedUSD":"2.500000","categories":[]},` +
	`"runs":[{"key":{"cluster":"c","namespace":"` + streamtest.Namespace + `","uid":"` + streamtest.TaskUID + `"},` +
	`"final":true,"status":"complete","estimatedUSD":"2.500000",` +
	`"categories":[{"category":"output","tokens":100000,"estimatedUSD":"2.500000"}]}]}`

// costPath is the cost endpoint of streamtest's run.
var costPath = streamtest.Key.SnapshotPath() + contract.CostPath

// fakeCosts answers every run with err.
type fakeCosts struct{ err error }

func (f fakeCosts) RunCost(context.Context, contract.RunKey) (contract.RunCost, error) {
	return contract.RunCost{}, f.err
}

// costServer serves streamtest's finished run, with costs.
func costServer(t *testing.T, costs CostReader) http.Handler {
	t.Helper()
	hub, err := stream.New(stream.Config{Source: streamtest.NewSource(contract.PhaseSucceeded, contract.RunnerClaudeCode),
		Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hub.Close)
	return New(builtAssets(), Options{Runs: hub, Costs: costs, Logger: slog.New(slog.DiscardHandler)})
}

// fakeSillage serves sillageTaskCost as the only story.
func fakeSillage(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/resolve":
			fmt.Fprint(w, `{"roots":[{"root":{"task":{"instance":"tracker.example.com","id":7}}}]}`)
		case "/api/v1/cost/task/tracker.example.com/7":
			fmt.Fprint(w, sillageTaskCost)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestCostServesSillagesEstimate(t *testing.T) {
	t.Parallel()
	reader, err := cost.New(cost.Config{APIURL: fakeSillage(t), PublicURL: "https://sillage.example.com",
		Runs: streamtest.NewSource(contract.PhaseSucceeded, contract.RunnerClaudeCode)})
	if err != nil {
		t.Fatal(err)
	}
	res := get(t, costServer(t, reader), costPath)
	data := body(t, res)
	if res.StatusCode != http.StatusOK || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("GET %s = %d %s", costPath, res.StatusCode, data)
	}
	if err := contract.Validate(contract.DefRunCost, []byte(data)); err != nil {
		t.Fatal(err)
	}
	var got contract.RunCost
	if err := json.Unmarshal([]byte(data), &got); err != nil {
		t.Fatal(err)
	}
	want := contract.RunCost{
		Schema: contract.SchemaVersion, Final: true,
		Run:          contract.CostEstimate{Status: contract.CostComplete, EstimatedUSD: "2.500000", Notes: []string{}},
		Categories:   []contract.CostCategory{{Category: "output", Tokens: 100000, EstimatedUSD: "2.500000"}},
		Total:        contract.CostEstimate{Status: contract.CostComplete, EstimatedUSD: "2.500000", Notes: []string{}},
		Runs:         1,
		Prices:       contract.CostPrices{Version: "2026-11-22.1", VerifiedAt: "2026-11-22"},
		Assumptions:  []contract.CostAssumption{{Code: "list-prices", Text: "Standard list prices."}},
		BreakdownURL: "https://sillage.example.com/task/tracker.example.com/7#cost",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cost =\n%+v\nwant\n%+v", got, want)
	}
}

func TestCostErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		costs  CostReader
		path   string
		status int
		code   contract.ErrorCode
	}{
		{"not found", fakeCosts{fmt.Errorf("%w: %s", cost.ErrNotFound, secret)}, costPath,
			http.StatusNotFound, contract.ErrorCostNotFound},
		{"unavailable", fakeCosts{fmt.Errorf("%w: %s", cost.ErrUnavailable, secret)}, costPath,
			http.StatusServiceUnavailable, contract.ErrorUnavailable},
		{"a run not readable here", fakeCosts{fmt.Errorf("%w: %s", kube.ErrRunNotFound, secret)}, costPath,
			http.StatusNotFound, contract.ErrorRunNotFound},
		{"the Kubernetes API down", fakeCosts{fmt.Errorf("%w: %s", kube.ErrUnavailable, secret)}, costPath,
			http.StatusServiceUnavailable, contract.ErrorUnavailable},
		{"a bad key", fakeCosts{}, contract.RunsPath + "/example/agents/not-a-uid/cost",
			http.StatusBadRequest, contract.ErrorInvalidRunKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res := get(t, costServer(t, tt.costs), tt.path)
			wantErrorResponse(t, res, tt.status, tt.code)
		})
	}
}

func TestCostWithoutSillageIsNoContent(t *testing.T) {
	t.Parallel()
	for _, h := range []http.Handler{costServer(t, nil), New(builtAssets(), Options{Logger: slog.New(slog.DiscardHandler)})} {
		res := get(t, h, costPath)
		if data := body(t, res); res.StatusCode != http.StatusNoContent || data != "" || res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s = %d %q, want 204 and no body", costPath, res.StatusCode, data)
		}
	}
	res := get(t, costServer(t, nil), contract.RunsPath+"/example/agents/not-a-uid/cost")
	wantErrorResponse(t, res, http.StatusBadRequest, contract.ErrorInvalidRunKey)
}

func TestCostWithoutACluster(t *testing.T) {
	t.Parallel()
	h := New(builtAssets(), Options{Costs: fakeCosts{}, Logger: slog.New(slog.DiscardHandler)})
	wantErrorResponse(t, get(t, h, costPath), http.StatusNotImplemented, contract.ErrorNotImplemented)
}

// wantErrorResponse checks that res is a valid ErrorResponse of status and
// code that does not quote the error behind it.
func wantErrorResponse(t *testing.T, res *http.Response, status int, code contract.ErrorCode) {
	t.Helper()
	data := body(t, res)
	if err := contract.Validate(contract.DefErrorResponse, []byte(data)); err != nil {
		t.Fatalf("%s: %v", data, err)
	}
	var got contract.ErrorResponse
	if err := json.Unmarshal([]byte(data), &got); err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != status || got.Error.Code != code {
		t.Errorf("answer %d %s, want %d %s", res.StatusCode, got.Error.Code, status, code)
	}
	if strings.Contains(data, secret) {
		t.Errorf("%s quotes the error", data)
	}
}
