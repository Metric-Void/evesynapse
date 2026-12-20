package pipeline

import (
	"fmt"
	"math"

	"evesynapse/internal/esi"
)

// ProductionRecipe is a verified SDE product for an ESI blueprint or formula.
type ProductionRecipe struct {
	BlueprintID int64
	ProductID   int64
	PerRun      int64
	Reaction    bool
}

// ProductionLot preserves the ESI job identity alongside its expected output.
// OwnerKind and OwnerID are optional: callers that know the selected source
// owner should populate them so incoming conversion pools only compatible
// owner/site/type quantities. Zero values mean the owner is not known.
type ProductionLot struct {
	JobID     int64
	Lot       Lot
	OwnerKind string
	OwnerID   int64
}

// ProductionLots converts selected unfinished jobs (active, ready or paused)
// to expected supply. Callers must provide only authorized snapshots,
// deduplicate competing snapshots by newest observation, and resolve output
// locations to selected sites. Unknown recipes, sites and non-production
// activities are not counted. They are returned as job IDs for visible
// incompleteness; terminal jobs are excluded.
func ProductionLots(jobs esi.IndustryJobs, installers map[int64]bool, recipes map[int64]ProductionRecipe, sites map[int64]int64) ([]ProductionLot, []int64, error) {
	var output []ProductionLot
	var unavailable []int64
	seen := make(map[int64]bool)
	for _, job := range jobs {
		if !installers[job.InstallerID] {
			continue
		}
		if job.JobID <= 0 || seen[job.JobID] {
			return nil, nil, fmt.Errorf("invalid or duplicate industry job ID %d", job.JobID)
		}
		seen[job.JobID] = true
		if job.Status == "delivered" || job.Status == "cancelled" || job.Status == "reverted" {
			continue
		}
		if job.Status != "active" && job.Status != "ready" && job.Status != "paused" {
			unavailable = append(unavailable, job.JobID)
			continue
		}
		recipe, ok := recipes[job.BlueprintTypeID]
		site := sites[job.OutputLocationID]
		if !ok || recipe.BlueprintID != job.BlueprintTypeID || recipe.ProductID <= 0 || recipe.PerRun <= 0 ||
			job.Runs <= 0 || site <= 0 ||
			(job.ProductTypeID != 0 && job.ProductTypeID != recipe.ProductID) ||
			(!recipe.Reaction && job.ActivityID != 1) ||
			(recipe.Reaction && job.ActivityID != 9 && job.ActivityID != 11) {
			unavailable = append(unavailable, job.JobID)
			continue
		}
		if job.Runs > math.MaxInt64/recipe.PerRun {
			return nil, nil, fmt.Errorf("industry job %d output overflow", job.JobID)
		}
		output = append(output, ProductionLot{
			JobID: job.JobID,
			Lot:   Lot{TypeID: recipe.ProductID, LocationID: site, Kind: Production, Quantity: job.Runs * recipe.PerRun},
		})
	}
	return output, unavailable, nil
}
