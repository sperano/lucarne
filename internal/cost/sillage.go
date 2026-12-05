package cost

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/sperano/lucarne/contract"
)

// The parts of Sillage's API this package reads.
const (
	resolvePath   = "api/v1/resolve"
	resolveParam  = "url"
	costPath      = "api/v1/cost"
	taskSegment   = "task"
	kelosSegment  = "kelos"
	jsonMediaType = "application/json"
)

// resolveResponse is Sillage's api.ResolveResponse: the stories that hold
// a run, most recently active first.
type resolveResponse struct {
	Roots []rootSummary `json:"roots"`
}

// rootSummary is Sillage's store.RootSummary, of which only the root is
// read.
type rootSummary struct {
	Root root `json:"root"`
}

// root is Sillage's model.Root: a Vikunja task, or a Kelos Task no task
// started.
type root struct {
	Task *struct {
		Instance string `json:"instance"`
		ID       int64  `json:"id"`
	} `json:"task,omitempty"`
	Kelos *struct {
		Cluster   string `json:"cluster"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
	} `json:"kelos,omitempty"`
}

// segments are root's path segments, as Sillage's API and UI both name a
// story: task/<instance>/<id> or kelos/<cluster>/<namespace>/<name>; none
// for a root that is neither.
func (r root) segments() []string {
	switch {
	case r.Task != nil:
		return []string{taskSegment, r.Task.Instance, strconv.FormatInt(r.Task.ID, 10)}
	case r.Kelos != nil:
		return []string{kelosSegment, r.Kelos.Cluster, r.Kelos.Namespace, r.Kelos.Name}
	}
	return nil
}

// taskCost is the part of Sillage's cost.TaskCost a RunCost shows.
type taskCost struct {
	Root   root `json:"root"`
	Prices struct {
		Version    string `json:"version"`
		VerifiedAt string `json:"verifiedAt"`
	} `json:"prices"`
	Assumptions []contract.CostAssumption `json:"assumptions"`
	Total       breakdown                 `json:"total"`
	Runs        []runCost                 `json:"runs"`
}

// run is the entry of runs[] of key's Task, by UID and namespace.
func (t taskCost) run(key contract.RunKey) (runCost, bool) {
	for _, r := range t.Runs {
		if r.Key.UID == key.TaskUID && r.Key.Namespace == key.Namespace {
			return r, true
		}
	}
	return runCost{}, false
}

// runCost is the part of Sillage's cost.RunCost a RunCost shows.
type runCost struct {
	Key struct {
		Namespace string `json:"namespace"`
		UID       string `json:"uid"`
	} `json:"key"`
	Final bool `json:"final"`
	breakdown
}

// breakdown is the part of Sillage's cost.Breakdown a RunCost shows.
type breakdown struct {
	Status       contract.CostStatus     `json:"status"`
	EstimatedUSD string                  `json:"estimatedUSD"`
	Notes        []string                `json:"notes"`
	Categories   []contract.CostCategory `json:"categories"`
}

// resolve names the stories that hold key's run.
func (r *Reader) resolve(ctx context.Context, key contract.RunKey) ([]rootSummary, error) {
	u := r.api.JoinPath(resolvePath)
	u.RawQuery = url.Values{resolveParam: {key.Namespace + "/" + key.TaskUID}}.Encode()
	var out resolveResponse
	if err := r.get(ctx, u, &out); err != nil {
		return nil, err
	}
	return out.Roots, nil
}

// taskCost reads the cost of root's story.
func (r *Reader) taskCost(ctx context.Context, root root) (taskCost, error) {
	u, err := withSegments(r.api.JoinPath(costPath), root.segments())
	if err != nil {
		return taskCost{}, err
	}
	var out taskCost
	err = r.get(ctx, u, &out)
	return out, err
}

// withSegments is base with segments appended to its path, each escaped:
// ErrUnavailable for none, or for one that is empty, a dot segment or
// holds a slash, which would name another path.
func withSegments(base *url.URL, segments []string) (*url.URL, error) {
	if len(segments) == 0 {
		return nil, fmt.Errorf("%w: a story with neither a task nor a Kelos Task", ErrUnavailable)
	}
	u := *base
	raw := u.EscapedPath()
	for _, s := range segments {
		if s == "" || s == "." || s == ".." || strings.Contains(s, "/") {
			return nil, fmt.Errorf("%w: %q is not a path segment", ErrUnavailable, s)
		}
		u.Path += "/" + s
		raw += "/" + url.PathEscape(s)
	}
	u.RawPath = raw
	return &u, nil
}

// get decodes the JSON answer to a GET of u into v: ErrNotFound for a 404,
// ErrUnavailable for any other failure, ctx's error when it ended.
func (r *Reader) get(ctx context.Context, u *url.URL, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	req.Header.Set("Accept", jsonMediaType)
	resp, err := r.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("%w: %s answered %d", ErrUnavailable, u.Path, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, r.maxBytes+1))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if int64(len(body)) > r.maxBytes {
		return fmt.Errorf("%w: %s answered more than %d bytes", ErrUnavailable, u.Path, r.maxBytes)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrUnavailable, u.Path, err)
	}
	return nil
}
