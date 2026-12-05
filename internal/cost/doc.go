// Package cost reads a run's estimated API-equivalent cost from Sillage,
// which prices the agents' usage at the providers' public list prices, and
// answers it as a contract.RunCost.
//
// Sillage's API has no authentication of its own, so the server reads it
// (in-cluster) and the browser never does. A run is looked up by its Task
// UID: GET /api/v1/resolve?url=<namespace>/<uid> names the stories that
// hold it (a Vikunja task's, or a Kelos Task's no task started), then
// GET /api/v1/cost/task/<instance>/<id> or
// GET /api/v1/cost/kelos/<cluster>/<namespace>/<name> prices the story, and
// the run is the entry of runs[] whose key has that UID, in the first of
// those stories that lists it (a story that cannot be read does not hide
// a later one; when none lists the run, its failure wins over not found).
// Sillage's
// /api/v1/cost/kelos/... route alone would not do: it serves only the
// stories of Kelos Tasks no task started, never a task's runs. Names
// repeat across restarts, so a run is never picked by name, and its figure
// is Sillage's run entry as it is, never a sum of attempts, models or
// threads.
//
// What Sillage answers is bounded (Config.Timeout, Config.MaxResponseBytes)
// and checked against the contract's schema: an answer that does not fit
// is ErrUnavailable, as is any failure to read it. Nothing is ever turned
// into a zero.
package cost
