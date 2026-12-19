package module

import "time"

type StockHangar struct {
	LocationID int64
	Division   int32
}

// StockInventory contains only tracked quantities, but lists empty offices too.
type StockInventory struct {
	FetchedAt   time.Time
	Locations   map[int64]bool
	Divisions   [8]string
	Units       map[StockHangar]map[int64]int64
	Unavailable string
}

type PipelineInstaller struct {
	ID   int64
	Name string
	Jobs []PipelineJobOption
}

type PipelineJobOption struct {
	ID        int64
	ProductID int64
	Status    string
}
