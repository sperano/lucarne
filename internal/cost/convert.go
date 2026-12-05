package cost

import "github.com/sperano/lucarne/contract"

// convert is the RunCost of run in its task's cost tc: the run's own
// estimate and categories, the task's total over all its runs, the price
// table and the assumptions, as Sillage gave them. The caller checks the
// result against the schema.
func convert(tc taskCost, run runCost) contract.RunCost {
	return contract.RunCost{
		Schema:      contract.SchemaVersion,
		Final:       run.Final,
		Run:         estimate(run.breakdown),
		Categories:  nonNil(run.Categories),
		Total:       estimate(tc.Total),
		Runs:        int64(len(tc.Runs)),
		Prices:      contract.CostPrices{Version: tc.Prices.Version, VerifiedAt: tc.Prices.VerifiedAt},
		Assumptions: nonNil(tc.Assumptions),
	}
}

// estimate is b's status, amount and notes. An unknown estimate keeps no
// amount: it is never shown as one.
func estimate(b breakdown) contract.CostEstimate {
	e := contract.CostEstimate{Status: b.Status, EstimatedUSD: b.EstimatedUSD, Notes: nonNil(b.Notes)}
	if e.Status == contract.CostUnknown {
		e.EstimatedUSD = ""
	}
	return e
}

// nonNil is s, or an empty slice for nil: the schema requires the lists.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
