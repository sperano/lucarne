package cost

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sperano/lucarne/contract"
	"github.com/sperano/lucarne/internal/kube"
)

const (
	cluster   = "homelab"
	namespace = "agents"
	// The runs of the fixture's task, three of them of one Task name.
	uidPartial  = "00000000-0000-4000-8000-0000000301aa"
	uidComplete = "00000000-0000-4000-8000-0000000301ab"
	uidUnknown  = "00000000-0000-4000-8000-0000000301ac"
	uidNone     = "00000000-0000-4000-8000-0000000301ad"
	uidAbsent   = "00000000-0000-4000-8000-0000000301ff"

	taskCostPath = "/api/v1/cost/task/tracker.example.com/301"
	publicURL    = "https://sillage.example.com"
	breakdownURL = publicURL + "/task/tracker.example.com/301#cost"
)

// fakeRuns resolves every key, or fails with err, and counts its calls.
type fakeRuns struct {
	err   error
	calls atomic.Int64
}

func (f *fakeRuns) Run(_ context.Context, key contract.RunKey) (kube.Run, error) {
	f.calls.Add(1)
	if f.err != nil {
		return kube.Run{}, f.err
	}
	return kube.Run{Run: contract.Run{Key: key, Phase: contract.PhaseSucceeded}}, nil
}

// sillage is a fake Sillage API: each path answers its body, any other a
// 404; it records the resolve queries.
type sillage struct {
	t        *testing.T
	bodies   map[string]string
	statuses map[string]int
	resolved atomic.Value
	requests atomic.Int64
}

func newSillage(t *testing.T) *sillage {
	t.Helper()
	data, err := os.ReadFile("testdata/task-cost.json")
	if err != nil {
		t.Fatal(err)
	}
	return &sillage{t: t, statuses: map[string]int{}, bodies: map[string]string{
		"/api/v1/resolve": `{"kind":"kelos-task","roots":[{"root":{"task":{"instance":"tracker.example.com","id":301}},` +
			`"title":"Widgets","lastActivity":"2026-11-23T09:20:00Z"}]}`,
		taskCostPath: string(data),
	}}
}

func (s *sillage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.requests.Add(1)
	if r.URL.Path == "/api/v1/resolve" {
		s.resolved.Store(r.URL.Query().Get("url"))
	}
	if status, ok := s.statuses[r.URL.Path]; ok {
		w.WriteHeader(status)
		return
	}
	body, ok := s.bodies[r.URL.Path]
	if !ok {
		http.Error(w, `{"title":"not found"}`, http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, body)
}

// start serves s and returns a Reader of it with runs and cfg's other
// settings.
func (s *sillage) start(runs RunResolver, cfg Config) *Reader {
	s.t.Helper()
	srv := httptest.NewServer(s)
	s.t.Cleanup(srv.Close)
	cfg.APIURL, cfg.Runs = srv.URL+"/", runs
	r, err := New(cfg)
	if err != nil {
		s.t.Fatal(err)
	}
	return r
}

func key(uid string) contract.RunKey {
	return contract.RunKey{Cluster: cluster, Namespace: namespace, TaskUID: uid}
}

func assumptions() []contract.CostAssumption {
	return []contract.CostAssumption{
		{Code: "api-equivalent", Text: "An estimate at public API list prices, not what was billed."},
		{Code: "list-prices", Text: "Standard list prices: no batch, volume or negotiated discount."},
	}
}

func total() contract.CostEstimate {
	return contract.CostEstimate{Status: contract.CostPartial, EstimatedUSD: "18.886400",
		Notes: []string{"cache-write-ttl-unknown", "in-progress"}}
}

func TestRunCostPicksTheRunByUIDAmongRunsOfOneName(t *testing.T) {
	t.Parallel()
	s := newSillage(t)
	got, err := s.start(&fakeRuns{}, Config{PublicURL: publicURL}).RunCost(t.Context(), key(uidComplete))
	if err != nil {
		t.Fatal(err)
	}
	want := contract.RunCost{
		Schema: contract.SchemaVersion,
		Final:  true,
		Run:    contract.CostEstimate{Status: contract.CostComplete, EstimatedUSD: "12.345678", Notes: []string{}},
		Categories: []contract.CostCategory{
			{Category: "cacheRead", Tokens: 2360000, EstimatedUSD: "0.641400"},
			{Category: "output", Tokens: 200000, EstimatedUSD: "11.704278"},
		},
		Total:        total(),
		Runs:         4,
		Prices:       contract.CostPrices{Version: "2026-11-22.1", VerifiedAt: "2026-11-22"},
		Assumptions:  assumptions(),
		BreakdownURL: breakdownURL,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("RunCost =\n%+v\nwant\n%+v", got, want)
	}
	if q := s.resolved.Load(); q != namespace+"/"+uidComplete {
		t.Errorf("resolve url = %v, want %s/%s", q, namespace, uidComplete)
	}
}

func TestRunCostOfEachStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		uid   string
		final bool
		run   contract.CostEstimate
		cats  []contract.CostCategory
	}{
		{uidPartial, true, contract.CostEstimate{Status: contract.CostPartial, EstimatedUSD: "1.000000",
			Notes: []string{"failed-run-may-lose-unsent-events"}}, []contract.CostCategory{
			{Category: "uncachedInput", Tokens: 200000, EstimatedUSD: "0.800000"},
			{Category: "cacheWriteUnknownTTL", Tokens: 4000, Unpriced: true},
			{Category: "output", Tokens: 10000, EstimatedUSD: "0.200000"},
		}},
		{uidUnknown, false, contract.CostEstimate{Status: contract.CostUnknown,
			Notes: []string{"in-progress", "no-usage-events"}}, []contract.CostCategory{}},
		{uidNone, true, contract.CostEstimate{Status: contract.CostNone, Notes: []string{}}, []contract.CostCategory{}},
	}
	r := newSillage(t).start(&fakeRuns{}, Config{})
	for _, tt := range tests {
		t.Run(string(tt.run.Status), func(t *testing.T) {
			t.Parallel()
			got, err := r.RunCost(t.Context(), key(tt.uid))
			if err != nil {
				t.Fatal(err)
			}
			if got.Final != tt.final || !reflect.DeepEqual(got.Run, tt.run) || !reflect.DeepEqual(got.Categories, tt.cats) {
				t.Errorf("final %v run %+v categories %+v, want final %v run %+v categories %+v",
					got.Final, got.Run, got.Categories, tt.final, tt.run, tt.cats)
			}
			if got.BreakdownURL != "" {
				t.Errorf("breakdown URL %q without a public URL", got.BreakdownURL)
			}
		})
	}
}

func TestRunCostDropsTheAmountOfAnUnknownEstimate(t *testing.T) {
	t.Parallel()
	s := newSillage(t)
	s.bodies[taskCostPath] = strings.Replace(s.bodies[taskCostPath],
		`"status": "unknown",`, `"status": "unknown", "estimatedUSD": "3.000000",`, 1)
	got, err := s.start(&fakeRuns{}, Config{}).RunCost(t.Context(), key(uidUnknown))
	if err != nil {
		t.Fatal(err)
	}
	if got.Run.Status != contract.CostUnknown || got.Run.EstimatedUSD != "" {
		t.Errorf("run = %+v, want unknown without an amount", got.Run)
	}
}

func TestRunCostOfAKelosRootLinksItsPage(t *testing.T) {
	t.Parallel()
	s := newSillage(t)
	s.bodies["/api/v1/resolve"] = `{"kind":"kelos-task","roots":[{"root":{"kelos":` +
		`{"cluster":"cluster a","namespace":"agents","name":"img-widgets-1"}}}]}`
	s.bodies["/api/v1/cost/kelos/cluster a/agents/img-widgets-1"] = strings.Replace(s.bodies[taskCostPath],
		`"task": { "instance": "tracker.example.com", "id": 301 }`,
		`"kelos": {"cluster":"cluster a","namespace":"agents","name":"img-widgets-1"}`, 1)
	got, err := s.start(&fakeRuns{}, Config{PublicURL: publicURL + "/"}).RunCost(t.Context(), key(uidNone))
	if err != nil {
		t.Fatal(err)
	}
	if want := publicURL + "/kelos/cluster%20a/agents/img-widgets-1#cost"; got.BreakdownURL != want {
		t.Errorf("breakdown URL %q, want %q", got.BreakdownURL, want)
	}
}

func TestRunCostNotFound(t *testing.T) {
	t.Parallel()
	tests := map[string]func(*sillage){
		"no story holds the run": func(s *sillage) { delete(s.bodies, "/api/v1/resolve") },
		"its story has no cost":  func(s *sillage) { delete(s.bodies, taskCostPath) },
		"no root":                func(s *sillage) { s.bodies["/api/v1/resolve"] = `{"kind":"kelos-task","roots":[]}` },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSillage(t)
			change(s)
			_, err := s.start(&fakeRuns{}, Config{}).RunCost(t.Context(), key(uidComplete))
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("err = %v, want ErrNotFound", err)
			}
		})
	}
	t.Run("the story does not list the run", func(t *testing.T) {
		t.Parallel()
		_, err := newSillage(t).start(&fakeRuns{}, Config{}).RunCost(t.Context(), key(uidAbsent))
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
	t.Run("the UID is listed in another namespace", func(t *testing.T) {
		t.Parallel()
		k := key(uidComplete)
		k.Namespace = "other"
		_, err := newSillage(t).start(&fakeRuns{}, Config{}).RunCost(t.Context(), k)
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
}

// taskRoots is a resolve answer naming the stories of tasks ids, in order.
func taskRoots(ids ...int) string {
	roots := make([]string, len(ids))
	for i, id := range ids {
		roots[i] = fmt.Sprintf(`{"root":{"task":{"instance":"tracker.example.com","id":%d}}}`, id)
	}
	return `{"kind":"kelos-task","roots":[` + strings.Join(roots, ",") + `]}`
}

// otherTaskCostPath is the cost path of task 302, a story other than the
// fixture's.
const otherTaskCostPath = "/api/v1/cost/task/tracker.example.com/302"

func TestRunCostLooksInTheNextStory(t *testing.T) {
	t.Parallel()
	tests := map[string]func(*sillage){
		"when the first has no cost":      func(s *sillage) {},
		"when the first cannot be read":   func(s *sillage) { s.statuses[otherTaskCostPath] = http.StatusBadGateway },
		"when the first does not list it": func(s *sillage) { s.bodies[otherTaskCostPath] = `{"runs":[]}` },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSillage(t)
			s.bodies["/api/v1/resolve"] = taskRoots(302, 301)
			change(s)
			got, err := s.start(&fakeRuns{}, Config{PublicURL: publicURL}).RunCost(t.Context(), key(uidComplete))
			if err != nil {
				t.Fatal(err)
			}
			if got.BreakdownURL != breakdownURL || got.Run.EstimatedUSD != "12.345678" {
				t.Errorf("got %s at %q, want the fixture's run at %q", got.Run.EstimatedUSD, got.BreakdownURL, breakdownURL)
			}
		})
	}
}

func TestRunCostTakesTheFirstStoryThatListsIt(t *testing.T) {
	t.Parallel()
	const otherEstimate = "7.654321"
	s := newSillage(t)
	s.bodies["/api/v1/resolve"] = taskRoots(302, 301)
	other := strings.Replace(s.bodies[taskCostPath], `"id": 301 }`, `"id": 302 }`, 1)
	s.bodies[otherTaskCostPath] = strings.Replace(other, `"12.345678"`, `"`+otherEstimate+`"`, 1)
	got, err := s.start(&fakeRuns{}, Config{PublicURL: publicURL}).RunCost(t.Context(), key(uidComplete))
	if err != nil {
		t.Fatal(err)
	}
	const want = publicURL + "/task/tracker.example.com/302#cost"
	if got.BreakdownURL != want || got.Run.EstimatedUSD != otherEstimate {
		t.Errorf("got %s at %q, want %s at %q", got.Run.EstimatedUSD, got.BreakdownURL, otherEstimate, want)
	}
}

func TestRunCostOfStoriesThatDoNotListTheRun(t *testing.T) {
	t.Parallel()
	t.Run("one cannot be read: unavailable, not missing", func(t *testing.T) {
		t.Parallel()
		s := newSillage(t)
		s.bodies["/api/v1/resolve"] = taskRoots(302, 301)
		s.statuses[otherTaskCostPath] = http.StatusBadGateway
		_, err := s.start(&fakeRuns{}, Config{}).RunCost(t.Context(), key(uidAbsent))
		if !errors.Is(err, ErrUnavailable) {
			t.Errorf("err = %v, want ErrUnavailable", err)
		}
	})
	t.Run("past the bound on stories read", func(t *testing.T) {
		t.Parallel()
		s := newSillage(t)
		ids := make([]int, maxRoots+1)
		for i := range maxRoots {
			ids[i] = 1000 + i
		}
		ids[maxRoots] = 301
		s.bodies["/api/v1/resolve"] = taskRoots(ids...)
		_, err := s.start(&fakeRuns{}, Config{}).RunCost(t.Context(), key(uidComplete))
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
		if n, want := s.requests.Load(), int64(1+maxRoots); n != want {
			t.Errorf("Sillage got %d requests, want %d: the resolve and %d stories", n, want, maxRoots)
		}
	})
}

func TestRunCostOfARunThisServerCannotReadAsksNoSillage(t *testing.T) {
	t.Parallel()
	s := newSillage(t)
	runs := &fakeRuns{err: fmt.Errorf("%w: not allowlisted", kube.ErrRunNotFound)}
	_, err := s.start(runs, Config{}).RunCost(t.Context(), key(uidComplete))
	if !errors.Is(err, kube.ErrRunNotFound) {
		t.Errorf("err = %v, want kube.ErrRunNotFound", err)
	}
	if n := s.requests.Load(); n != 0 {
		t.Errorf("Sillage got %d requests, want none", n)
	}
}
