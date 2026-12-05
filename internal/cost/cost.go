package cost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/sperano/lucarne/contract"
	"github.com/sperano/lucarne/internal/kube"
)

const (
	// DefaultTimeout bounds the reads of one RunCost when Config.Timeout
	// is zero.
	DefaultTimeout = 10 * time.Second
	// DefaultMaxResponseBytes bounds each of Sillage's answers when
	// Config.MaxResponseBytes is zero. A task's cost lists every run with
	// its attempts, models and threads.
	DefaultMaxResponseBytes = 8 << 20
	// maxRoots bounds the stories looked in for one run: a run belongs to
	// one story, so more is an anomaly not worth more requests.
	maxRoots = 4
	// costAnchor is the fragment of Sillage's story page that shows the
	// cost breakdown.
	costAnchor = "#cost"
)

var (
	// ErrNotFound is a run Sillage holds no cost of: no story holds it, or
	// its story does not list it yet.
	ErrNotFound = errors.New("cost: Sillage holds no cost of this run")
	// ErrUnavailable is a cost that could not be read: Sillage did not
	// answer, failed, or answered what the contract cannot hold.
	ErrUnavailable = errors.New("cost: Sillage's cost could not be read")
)

// RunResolver resolves a run key to its Task within the configured cluster
// and namespace allowlist; *kube.Source is one.
type RunResolver interface {
	Run(ctx context.Context, key contract.RunKey) (kube.Run, error)
}

var _ RunResolver = (*kube.Source)(nil)

// Config is where a Reader reads costs from.
type Config struct {
	// APIURL is the base URL of Sillage's API, such as
	// http://sillage.sillage.svc. Required.
	APIURL string
	// PublicURL is the base URL of Sillage's UI, which RunCost.BreakdownURL
	// links to; empty leaves the link out.
	PublicURL string
	// Runs checks that a run is one this server may read before Sillage is
	// asked about it. Required.
	Runs RunResolver
	// Client sends the requests; nil means a new http.Client.
	Client *http.Client
	// Timeout bounds the reads of one RunCost; zero means DefaultTimeout.
	Timeout time.Duration
	// MaxResponseBytes bounds each answer; zero means
	// DefaultMaxResponseBytes.
	MaxResponseBytes int64
}

// Reader reads runs' costs from Sillage.
type Reader struct {
	api, public *url.URL
	runs        RunResolver
	client      *http.Client
	timeout     time.Duration
	maxBytes    int64
}

// New returns a Reader of cfg.
func New(cfg Config) (*Reader, error) {
	api, err := baseURL(cfg.APIURL)
	if err != nil {
		return nil, fmt.Errorf("cost: Sillage API URL: %w", err)
	}
	var public *url.URL
	if cfg.PublicURL != "" {
		if public, err = baseURL(cfg.PublicURL); err != nil {
			return nil, fmt.Errorf("cost: Sillage public URL: %w", err)
		}
	}
	if cfg.Runs == nil {
		return nil, errors.New("cost: a run resolver is required")
	}
	r := &Reader{api: api, public: public, runs: cfg.Runs, client: cfg.Client,
		timeout: cfg.Timeout, maxBytes: cfg.MaxResponseBytes}
	if r.client == nil {
		r.client = &http.Client{}
	}
	if r.timeout <= 0 {
		r.timeout = DefaultTimeout
	}
	if r.maxBytes <= 0 {
		r.maxBytes = DefaultMaxResponseBytes
	}
	return r, nil
}

// baseURL parses an absolute http or https URL with a host and no query
// or fragment, without its trailing slashes.
func baseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%q is not an http or https base URL", raw)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

// RunCost is the cost of key's run: the kube errors of a run this server
// cannot read, ErrNotFound, ErrUnavailable, or ctx's error.
func (r *Reader) RunCost(ctx context.Context, key contract.RunKey) (contract.RunCost, error) {
	if _, err := r.runs.Run(ctx, key); err != nil {
		return contract.RunCost{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	roots, err := r.resolve(ctx, key)
	if err != nil {
		return contract.RunCost{}, err
	}
	return r.firstListing(ctx, key, roots[:min(len(roots), maxRoots)])
}

// firstListing is the RunCost of key's run in the first of roots' stories
// that lists it. A story that cannot be read does not hide a later one
// that lists the run; when none does, its error wins over ErrNotFound,
// since that story may have been the run's.
func (r *Reader) firstListing(ctx context.Context, key contract.RunKey, roots []rootSummary) (contract.RunCost, error) {
	notListed := ErrNotFound
	for _, root := range roots {
		tc, err := r.taskCost(ctx, root.Root)
		switch {
		case errors.Is(err, ErrNotFound):
			continue
		case err != nil:
			notListed = err
			continue
		}
		if run, ok := tc.run(key); ok {
			return r.runCost(tc, run)
		}
	}
	return contract.RunCost{}, notListed
}

// runCost is the contract's RunCost of run in tc, checked against the
// schema.
func (r *Reader) runCost(tc taskCost, run runCost) (contract.RunCost, error) {
	out := convert(tc, run)
	if r.public != nil {
		page, err := withSegments(r.public, tc.Root.segments())
		if err != nil {
			return contract.RunCost{}, err
		}
		out.BreakdownURL = page.String() + costAnchor
	}
	body, err := json.Marshal(out)
	if err != nil {
		return contract.RunCost{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if err := contract.Validate(contract.DefRunCost, body); err != nil {
		return contract.RunCost{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return out, nil
}
