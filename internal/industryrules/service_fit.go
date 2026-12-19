package industryrules

import (
	"fmt"
	"math"
)

// ServiceFitHull and ServiceFitItem are explicit fitting facts. SecurityAllowed
// must be established separately from SDE security restrictions.
type ServiceFitHull struct {
	TypeID, GroupID, Slots int64
	CPU, Power             float64
}

type ServiceFitItem struct {
	TypeID          int64
	AllowedTypes    map[int64]bool
	AllowedGroups   map[int64]bool
	MaxTypeFitted   int64
	CPU, Power      float64
	SecurityAllowed *bool
}

// ValidateServiceFit verifies only declared fitting assumptions; it does
// not assert that a service is online or that a line supports a product.
func ValidateServiceFit(hull ServiceFitHull, services []ServiceFitItem) error {
	validResource := func(v float64) bool { return v >= 0 && !math.IsNaN(v) && !math.IsInf(v, 0) }
	if hull.TypeID <= 0 || hull.GroupID <= 0 || hull.Slots < 0 || int64(len(services)) > hull.Slots ||
		!validResource(hull.CPU) || !validResource(hull.Power) {
		return fmt.Errorf("invalid or unavailable service slot facts")
	}
	counts := map[int64]int64{}
	var cpu, power float64
	for _, service := range services {
		if service.TypeID <= 0 || service.MaxTypeFitted < 0 || !validResource(service.CPU) || !validResource(service.Power) ||
			(len(service.AllowedTypes) == 0 && len(service.AllowedGroups) == 0) ||
			(!service.AllowedTypes[hull.TypeID] && !service.AllowedGroups[hull.GroupID]) ||
			service.SecurityAllowed == nil || !*service.SecurityAllowed {
			return fmt.Errorf("service compatibility unavailable or invalid")
		}
		counts[service.TypeID]++
		cpu, power = cpu+service.CPU, power+service.Power
		if !validResource(cpu) || !validResource(power) || cpu > hull.CPU || power > hull.Power {
			return fmt.Errorf("service fitting exceeds resources")
		}
	}
	for _, service := range services {
		if service.MaxTypeFitted > 0 && counts[service.TypeID] > service.MaxTypeFitted {
			return fmt.Errorf("service type fitting limit exceeded")
		}
	}
	return nil
}
