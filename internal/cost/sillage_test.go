package cost

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sperano/lucarne/contract"
)

// shortTimeout bounds a read Sillage never answers.
const shortTimeout = 50 * time.Millisecond

func TestRunCostUnavailable(t *testing.T) {
	t.Parallel()
	tests := map[string]func(*sillage){
		"resolve fails":       func(s *sillage) { s.statuses["/api/v1/resolve"] = http.StatusInternalServerError },
		"cost fails":          func(s *sillage) { s.statuses[taskCostPath] = http.StatusBadGateway },
		"cost is not JSON":    func(s *sillage) { s.bodies[taskCostPath] = "<html>sign in</html>" },
		"resolve is not JSON": func(s *sillage) { s.bodies["/api/v1/resolve"] = "{" },
		"an unlisted status":  func(s *sillage) { replace(s, `"status": "complete"`, `"status": "free"`) },
		"no status":           func(s *sillage) { replace(s, `"status": "complete",`, ``) },
		"a float amount":      func(s *sillage) { replace(s, `"estimatedUSD": "12.345678"`, `"estimatedUSD": 12.3`) },
		"a negative amount":   func(s *sillage) { replace(s, `"estimatedUSD": "12.345678"`, `"estimatedUSD": "-1"`) },
		"no price version":    func(s *sillage) { replace(s, `"version": "2026-11-22.1",`, ``) },
		"no price date":       func(s *sillage) { replace(s, `"verifiedAt": "2026-11-22",`, ``) },
		"a root of neither":   func(s *sillage) { s.bodies["/api/v1/resolve"] = `{"roots":[{"root":{}}]}` },
		"a dot segment root":  func(s *sillage) { s.bodies["/api/v1/resolve"] = kelosRoot("..") },
		"a one-dot root":      func(s *sillage) { s.bodies["/api/v1/resolve"] = kelosRoot(".") },
		"an empty segment":    func(s *sillage) { s.bodies["/api/v1/resolve"] = kelosRoot("") },
		"a root with a slash": func(s *sillage) { s.bodies["/api/v1/resolve"] = kelosRoot("a/b") },
		"too many notes":      func(s *sillage) { replace(s, `"status": "complete",`, `"status": "complete", "notes": [`+notes()+`],`) },
		"a note longer than allowed": func(s *sillage) {
			replace(s, `"status": "complete",`, `"status": "complete", "notes": ["`+strings.Repeat("n", contract.MaxLabelBytes+1)+`"],`)
		},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSillage(t)
			change(s)
			_, err := s.start(&fakeRuns{}, Config{}).RunCost(t.Context(), key(uidComplete))
			if !errors.Is(err, ErrUnavailable) {
				t.Errorf("err = %v, want ErrUnavailable", err)
			}
		})
	}
}

// replace changes the fixture's task cost.
func replace(s *sillage, old, new string) {
	s.t.Helper()
	if !strings.Contains(s.bodies[taskCostPath], old) {
		s.t.Fatalf("the fixture has no %s", old)
	}
	s.bodies[taskCostPath] = strings.Replace(s.bodies[taskCostPath], old, new, 1)
}

func kelosRoot(cluster string) string {
	return `{"roots":[{"root":{"kelos":{"cluster":"` + cluster + `","namespace":"agents","name":"x"}}}]}`
}

// notes is one note more than a list holds.
func notes() string {
	n := make([]string, contract.MaxCostItems+1)
	for i := range n {
		n[i] = `"note"`
	}
	return strings.Join(n, ",")
}

func TestRunCostRefusesAnAnswerOverTheBound(t *testing.T) {
	t.Parallel()
	s := newSillage(t)
	bound := int64(len(s.bodies[taskCostPath]) - 1)
	_, err := s.start(&fakeRuns{}, Config{MaxResponseBytes: bound}).RunCost(t.Context(), key(uidComplete))
	if !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
	r := s.start(&fakeRuns{}, Config{MaxResponseBytes: bound + 1})
	if _, err := r.RunCost(t.Context(), key(uidComplete)); err != nil {
		t.Errorf("an answer of exactly the bound: %v", err)
	}
}

// hanging answers no request before its client gives up.
type hanging struct{}

func (hanging) ServeHTTP(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }

func TestRunCostGivesUpAfterTheTimeout(t *testing.T) {
	t.Parallel()
	r, err := New(Config{APIURL: newServer(t, hanging{}), Runs: &fakeRuns{}, Timeout: shortTimeout})
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.RunCost(t.Context(), key(uidComplete))
	if !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
}

func TestNewRefusesItsConfig(t *testing.T) {
	t.Parallel()
	tests := map[string]Config{
		"no API URL":          {Runs: &fakeRuns{}},
		"a relative API URL":  {APIURL: "sillage.sillage.svc", Runs: &fakeRuns{}},
		"an API URL query":    {APIURL: "http://sillage.sillage.svc/?a=b", Runs: &fakeRuns{}},
		"a file API URL":      {APIURL: "file:///etc", Runs: &fakeRuns{}},
		"a bad public URL":    {APIURL: "http://sillage.sillage.svc", PublicURL: "javascript:x", Runs: &fakeRuns{}},
		"a public URL anchor": {APIURL: "http://sillage.sillage.svc", PublicURL: "https://s.example.com/#cost", Runs: &fakeRuns{}},
		"no run resolver":     {APIURL: "http://sillage.sillage.svc"},
	}
	for name, cfg := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := New(cfg); err == nil {
				t.Errorf("New(%+v) succeeded", cfg)
			}
		})
	}
}

func newServer(t *testing.T, h http.Handler) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}
