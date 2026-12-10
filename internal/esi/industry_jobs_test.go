package esi

import "testing"

func TestCorporationIndustryJobsSnapshotPath(t *testing.T) {
	path, paginated, ok := corpSnapshotPath(98000001, SnapCorpIndustryJobs)
	if !ok || !paginated || path != "/corporations/98000001/industry/jobs/?include_completed=true" {
		t.Fatalf("corporation jobs route: %q paginated %v known %v", path, paginated, ok)
	}
	if got := withPageParam(path, 2); got != "/corporations/98000001/industry/jobs/?include_completed=true&page=2" {
		t.Fatalf("completed-jobs flag lost while paginating: %q", got)
	}
}

func TestIndustryJobOccupiesSlot(t *testing.T) {
	for _, status := range []string{"active", "paused", "ready", "delivered", "cancelled", "reverted"} {
		job := IndustryJob{Status: status}
		want := status == "active" || status == "paused" || status == "ready"
		if job.OccupiesSlot() != want {
			t.Errorf("status %q occupies slot = %v, want %v", status, job.OccupiesSlot(), want)
		}
	}
}
