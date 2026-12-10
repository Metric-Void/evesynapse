package module

import "evesynapse/internal/esi"

// IndustryJobsState is the current account's selected installers' jobs,
// merged from personal and authorized corporation snapshots. Each job ID
// occurs once. Notes explain missing sources; Loaded means at least one
// source supplied data for the character, not that every source is complete.
type IndustryJobsState struct {
	ByCharacter map[int64]esi.IndustryJobs
	Loaded      map[int64]bool
	Notes       []string
}
