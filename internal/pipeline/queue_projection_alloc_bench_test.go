package pipeline

import (
	"fmt"
	"testing"
	"time"
)

type queueProjectionBenchJob struct {
	jobID   int64
	demands []planAllocationDemand
	lookups []int64
}

func queueProjectionBenchFixture() ([]SupplyLot, []queueProjectionBenchJob) {
	const (
		lotCount  = 100_000
		typeCount = 250
		locCount  = 25
		jobCount  = 20
		baseTime  = int64(1_800_000_000)
	)
	supply := make([]SupplyLot, 0, lotCount)
	base := time.Unix(baseTime, 0).UTC()
	for i := 0; i < lotCount; i++ {
		typeID := int64(1 + i%typeCount)
		locIndex := (i / typeCount) % locCount
		locationID := int64(1000 + locIndex*10)
		quantity := int64(100 + i%7)
		lot := SupplyLot{
			TypeID: typeID, LocationID: locationID, Quantity: quantity,
		}
		if i%5 < 3 {
			lot.Kind = Hangar
			lot.OwnerKind = "character"
			lot.OwnerID = int64(100 + i%11)
			lot.HangarID = int64(200 + i%13)
			lot.DivisionID = int64(1 + i%7)
			lot.SiteID = locationID
			lot.SourceLots = []StockConversionSource{{
				LotID: int64(1 + i%1000), Quantity: quantity,
			}}
		} else {
			lot.Kind = Production
			lot.ETA = base.Add(time.Duration(i%17) * time.Hour)
			lot.SourceJobs = []ProductionConversionSource{{
				JobID: int64(10_000 + i), Quantity: quantity,
			}}
			lot.Evidence = []SupplyEvidence{{
				JobID: int64(10_000 + i), InstallerID: int64(500 + i%23), Status: "active",
			}}
		}
		supply = append(supply, lot)
	}
	jobs := make([]queueProjectionBenchJob, 0, jobCount)
	for j := 0; j < jobCount; j++ {
		var demands []planAllocationDemand
		var lookups []int64
		for k := 0; k < 5; k++ {
			typeID := int64(1 + (j*7+k*3)%typeCount)
			locIndex := (j*3 + k) % locCount
			locationID := int64(1000 + locIndex*10)
			demands = append(demands, planAllocationDemand{
				ProductID: typeID, Quantity: 500,
				DestinationSiteID: int64(50 + locIndex), DestinationLocationID: locationID,
				ConsumerKey: fmt.Sprintf("target:%d:%d", j, k),
				StepKey:     fmt.Sprintf("step:%d:%d", j, k),
				TargetIDs:   []int64{int64(j*10 + k)},
			})
			lookups = append(lookups, typeID)
		}
		jobs = append(jobs, queueProjectionBenchJob{jobID: int64(100 + j), demands: demands, lookups: lookups})
	}
	return supply, jobs
}

func BenchmarkQueueSupply20Jobs100k(b *testing.B) {
	supply, jobs := queueProjectionBenchFixture()
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		allocator, err := newQueueSupplyAllocator(supply)
		if err != nil {
			b.Fatal(err)
		}
		var reservationCount int
		for _, job := range jobs {
			stockOnly := allocator.cloneHangarOnly()
			if _, _, err := stockOnly.allocateDemands(job.jobID, job.demands, false); err != nil {
				b.Fatal(err)
			}
			_, reservations, err := allocator.allocateDemands(job.jobID, job.demands, true)
			if err != nil {
				b.Fatal(err)
			}
			reservationCount += len(reservations)
			for _, typeID := range job.lookups {
				_ = allocator.remainingType(typeID)
			}
		}
		if reservationCount == 0 {
			b.Fatal("expected reservations")
		}
	}
}
