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
	ID        int64
	Name      string
	FetchedAt time.Time
	Notice    string
	Jobs      []PipelineJobOption
}

type PipelineJobOption struct {
	ID           int64
	ProductID    int64
	Status       string
	FacilityID   int64
	OutputID     int64
	Runs         int64
	Quantity     int64
	ProductName  string
	FacilityName string
	OutputName   string
	EndDate      time.Time
}

// PipelineAssetBranch is one selectable asset scope. BranchID 0 is the site
// root for a personal hangar (including eligible descendants by default) and
// the division root for a corporation. Personal nested container branches use
// the container's stable item ID.
type PipelineAssetBranch struct {
	LocationID   int64
	LocationName string
	Division     int32
	BranchID     int64
	ParentID     int64
	Name         string
	Quantity     int64
}

// PipelineAssetOptions lists selectable asset branches for one authorized
// owner. Ready is false when access or a verified snapshot is unavailable.
type PipelineAssetOptions struct {
	Ready      bool
	FetchedAt  time.Time
	Notice     string
	Unresolved int
	Branches   []PipelineAssetBranch
}
