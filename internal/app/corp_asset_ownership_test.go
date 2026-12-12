package app

import (
	"testing"

	"evesynapse/internal/esi"
)

func TestCorpAssetPlaces(t *testing.T) {
	const station int64 = 60003760
	const structure int64 = 1022734985671
	items := []esi.Asset{
		{ItemID: 3, LocationID: 2, LocationType: "item", LocationFlag: "Cargo"},
		{ItemID: 2, LocationID: 1, LocationType: "item", LocationFlag: "CorpSAG2"},
		{ItemID: 1, TypeID: 27, LocationID: station, LocationType: "item", LocationFlag: "OfficeFolder"},
		{ItemID: 4, LocationID: station, LocationType: "station", LocationFlag: "CorpHangar1"},
		{ItemID: 5, LocationID: structure, LocationType: "structure", LocationFlag: "CorpDeliveries"},
		{ItemID: 6, LocationID: structure, LocationType: "structure", LocationFlag: "CorporationGoalDeliveries"},
		{ItemID: 7, LocationID: station, LocationType: "station", LocationFlag: "Unknown"},
		{ItemID: 8, LocationID: 9, LocationType: "item", LocationFlag: "Cargo"},
		{ItemID: 9, LocationID: 8, LocationType: "item", LocationFlag: "Cargo"},
		{ItemID: 10, LocationID: 10, LocationType: "item", LocationFlag: "CorpSAG1"},
		{ItemID: 11, LocationID: 7777, LocationType: "item", LocationFlag: "CorpSAG1"},
	}
	got := corpAssetPlaces(items)
	want := map[int64]corpAssetPlace{
		2: {station, "station", "2"},
		3: {station, "station", "2"},
		4: {station, "station", "1"},
		5: {structure, "structure", "delivery"},
		6: {structure, "structure", "projects"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %v; want %v", got, want)
	}
	for id, expected := range want {
		if got[id] != expected {
			t.Errorf("item %d: got %+v, want %+v", id, got[id], expected)
		}
	}
}

func TestCorpAssetSettingsOverrides(t *testing.T) {
	const station int64 = 60003760
	const other int64 = 60008494
	s := corpAssetSettings{
		Wallets:      map[int64]bool{2: true, 8: true},
		AllLocations: map[int64]bool{station: true},
		AllDivisions: map[string]bool{"3": true},
		Cells:        map[int64]map[string]bool{station: {"1": true}},
	}
	p := func(loc int64, div string) corpAssetPlace {
		return corpAssetPlace{LocationID: loc, LocationType: "station", Division: div}
	}
	if s.includesWallet(2) || s.includesHangar(p(station, "1")) {
		t.Fatal("disabled corporation included")
	}
	s.Enabled = true
	if !s.includesWallet(2) || s.includesWallet(1) || s.includesWallet(8) {
		t.Fatal("wallet selection or division validation failed")
	}
	if !s.includesHangar(p(station, "2")) || !s.includesHangar(p(other, "3")) {
		t.Fatal("row or column override failed")
	}
	if s.includesHangar(p(other, "2")) || s.includesHangar(p(station, "other")) {
		t.Fatal("unselected or unknown division included")
	}
	delete(s.AllLocations, station)
	if !s.includesHangar(p(station, "1")) || s.includesHangar(p(station, "2")) || !s.includesHangar(p(station, "3")) {
		t.Fatal("clearing row override did not preserve individual and column choices")
	}
	delete(s.AllDivisions, "3")
	if s.includesHangar(p(station, "3")) || !s.includesHangar(p(station, "1")) {
		t.Fatal("clearing column override did not restore individual choices")
	}
}
