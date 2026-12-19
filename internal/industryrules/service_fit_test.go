package industryrules

import "testing"

func TestValidateServiceFit(t *testing.T) {
	allowed := true
	hull := ServiceFitHull{TypeID: 35825, GroupID: 1404, Slots: 3, CPU: 12000, Power: 800000}
	service := ServiceFitItem{TypeID: 35878, AllowedGroups: map[int64]bool{1404: true},
		MaxTypeFitted: 1, CPU: 300, Power: 60000, SecurityAllowed: &allowed}
	if err := ValidateServiceFit(hull, []ServiceFitItem{service}); err != nil {
		t.Fatal(err)
	}
	capital := service
	capital.TypeID, capital.AllowedGroups, capital.AllowedTypes = 35881, nil, map[int64]bool{35826: true}
	unknownSecurity := service
	unknownSecurity.SecurityAllowed = nil
	for _, services := range [][]ServiceFitItem{{capital}, {service, service}, {unknownSecurity}} {
		if err := ValidateServiceFit(hull, services); err == nil {
			t.Fatalf("invalid service fit accepted: %+v", services)
		}
	}
}
