package pipeline

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Queue projection modes match Definition.Mode. Build-new jobs ignore hangar
// stock for their final root commitments but may still use selected incoming
// production; stock-target jobs reserve both physical and incoming supply.
const (
	ProjectionModeBuildNew    = "build_new"
	ProjectionModeStockTarget = "stock_target"
)

// StepSupplyQuantities reports one pass's quantity accounting for a logical
// gross step. Requested, allocated hangar, allocated incoming, remaining,
// scheduled runs/output, batch excess and remaining pool are always distinct;
// no field is inferred from a mixed stock total.
type StepSupplyQuantities struct {
	StepKey           string
	Requested         int64
	AllocatedHangar   int64
	AllocatedIncoming int64
	Allocated         int64
	Remaining         int64
	Runs              int64
	Output            int64
	BatchExcess       int64
	Lines             int64
	LineRuns          []int64
	LeftInPool        int64
	Consumers         []StepDemandQuantities
}

// StepDemandQuantities reports how the demand group for one consuming step
// was allocated. DestinationSiteID is the saved facility identity used by
// Layout.Edges; DestinationLocationID is the mapped physical location used
// for on-site matching and shipping.
type StepDemandQuantities struct {
	ConsumerKey           string
	TargetIDs             []int64
	DestinationSiteID     int64
	DestinationLocationID int64
	Requested             int64
	AllocatedHangar       int64
	AllocatedIncoming     int64
	Remaining             int64
	Science               bool
}

// StepProjection joins gross definition identity with live and stock-only
// re-expansion quantities. Steps is keyed by the gross StepKey, and remains
// complete even when a pass fully covers a step and schedules zero lines.
type StepProjection struct {
	StepKey    string
	TargetID   int64
	TargetIDs  []int64
	ProductID  int64
	RecipeID   int64
	Kind       string
	Root       bool
	SiteID     int64
	LocationID int64

	Gross            StepSupplyQuantities
	Live             StepSupplyQuantities
	StockOnly        StepSupplyQuantities
	StockOnlyCovered bool
	FinishEligible   bool
	FinishReason     string
	// StartableRuns is the maximum number of the live residual suggestion's
	// runs supported by pre-job physical hangar supply for this step's actual
	// immediate ingredients, capped at Live.Runs. CanStartSplit is true when
	// at least one whole suggested line (including a real shorter remainder)
	// fits; CanStartAll is true when Live.Runs > 0 and the complete live split
	// fits. Zero live runs are never startable.
	StartableRuns int64
	CanStartSplit bool
	CanStartAll   bool
}

// FinishStep is one gross make step's stock-only Finish eligibility. Bought
// rows are not represented because they have no make step. Reason is empty
// when eligible and a concise user-facing blocker otherwise.
type FinishStep struct {
	StepKey  string
	Eligible bool
	Reason   string
}

// BoughtQuantities reports one bought leaf's live demand, stock/incoming
// allocation and remaining purchase quantity. Bought rows have no make step
// and are never Finish-eligible candidates.
type BoughtQuantities struct {
	TypeID            int64
	Requested         int64
	AllocatedHangar   int64
	AllocatedIncoming int64
	Allocated         int64
	Remaining         int64
	LeftInPool        int64
	Consumers         []StepDemandQuantities
}

// QueueReservation is one positive live allocation from a physical or incoming
// supply lot to a consumer. JobID is the current pipeline job; PriorJobID is
// the latest earlier pipeline job that consumed the same source lot, if any.
// No ESI job is ever mapped to a suggested production line.
type QueueReservation struct {
	JobID                 int64
	PriorJobID            int64
	StepKey               string
	ConsumerKey           string
	TargetIDs             []int64
	TypeID                int64
	Quantity              int64
	SourceKind            SupplyKind
	SourceID              int64
	SourceLocationID      int64
	SourceSiteID          int64
	DestinationSiteID     int64
	DestinationLocationID int64
	NeedsShipping         bool
	LocationUnknown       bool
	OwnerKind             string
	OwnerID               int64
	HangarID              int64
	DivisionID            int64
	Converted             bool
	Category              ReprocessingCategory
	SourceLots            []StockConversionSource
	SourceJobs            []ProductionConversionSource
	Evidence              []SupplyEvidence
	ETA                   time.Time
}

// QueuePoolUsage is one earlier job's aggregated use of a supply pool. It is
// exposed per job as PriorUsage so explanations can name the previous job that
// reserved units before the current job.
type QueuePoolUsage struct {
	JobID      int64
	TypeID     int64
	LocationID int64
	Kind       SupplyKind
	Quantity   int64
}

// QueuePoolBalance reports initial, prior-use, current-use and remaining
// quantities for one type/site/kind pool after the current job's live pass.
type QueuePoolBalance struct {
	TypeID            int64
	LocationID        int64
	Kind              SupplyKind
	InitialQuantity   int64
	PriorUsed         int64
	UsedByJob         int64
	RemainingQuantity int64
}

// JobProjection contains the three re-expanded passes for one saved job in
// queue order, plus accessible gross-step quantities, Finish eligibility,
// detailed live reservations, prior-job usage and remaining pool balances.
// For a saved plan (Job.Saved), Live and Reservations describe the plan's
// isolated use of the stock left after the entire production queue; it shares
// that remaining stock with other saved plans, reserves nothing from it, and
// its PriorUsage lists the queued jobs that consumed the same pools.
type JobProjection struct {
	JobID        int64
	Mode         string
	Gross        Layout
	StockOnly    Layout
	Live         Layout
	Steps        map[string]StepProjection
	StepOrder    []string
	FinishSteps  []FinishStep
	Bought       []BoughtQuantities
	Reservations []QueueReservation
	PriorUsage   []QueuePoolUsage
	PoolBalances []QueuePoolBalance
}

// ProjectQueue expands every supplied job three times: gross with no supply,
// stock-only with a discarded copy of remaining hangar stock (no incoming),
// and live consuming the shared queue pool. Input order is preserved in the
// result regardless of queued/saved positions. Queued jobs always reserve in
// their relative order first, carrying hangar, incoming and prior-use details
// forward. Each saved plan (Job.Saved) then starts independently from the same
// post-queue state, including remaining incoming lots, without reserving or
// leaking prior-use marks to any other saved plan. The caller supplies
// authorized, converted supply lots with their provenance; physical hangar
// and incoming production pools remain distinct.
func (s Store) ProjectQueue(ctx context.Context, tx pgx.Tx, userID int64, jobs []Job, supply []SupplyLot) ([]JobProjection, error) {
	return projectQueue(ctx, tx, userID, jobs, supply, s.ResolveSite, s.ResolveInventionSite)
}

// QueuePageProjection is the reduced queue projection used by the page read
// path. Selected is the complete projection for the selected job, or nil when
// no job is selected. StepLines holds each job's aggregated gross step lines
// (StepProgressLines(gross.Lines)) in the same order as the supplied jobs.
type QueuePageProjection struct {
	Selected  *JobProjection
	StepLines [][]GrossLine
}

// ProjectQueuePage projects the queue only as far as one page render needs:
// jobs before selectedJobID still reserve their exact live lots (including
// science consumables) and carry prior usage forward, the selected job gets
// the complete projection, and later jobs only expand gross work for progress
// marks. When the selected job is a saved plan, every queued job reserving
// supply is processed first and other saved plans only expand gross work.
// Ordering and validation errors match ProjectQueue, which remains the
// complete projection for other callers. StepLines stays aligned with the
// supplied input order in both cases.
func (s Store) ProjectQueuePage(ctx context.Context, tx pgx.Tx, userID int64, jobs []Job, supply []SupplyLot, selectedJobID int64) (QueuePageProjection, error) {
	return projectQueuePage(ctx, tx, userID, jobs, supply, selectedJobID, s.ResolveSite, s.ResolveInventionSite)
}
