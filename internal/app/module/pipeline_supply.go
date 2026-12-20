package module

// PipelineSupplySummary is the selected physical and incoming production
// supply after one non-recursive conversion pass. StockUnits and IncomingUnits
// are always separate pools and must never be combined into one mixed total.
// Complete is false when a selected source is unauthorized, unreadable,
// stale/uncertain, or some selected input could not be represented. Notes
// explains those conditions without exposing raw private inventory data.
type PipelineSupplySummary struct {
	StockUnits    int64
	IncomingUnits int64
	Notes         []string
	Complete      bool
}
