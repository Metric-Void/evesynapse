package app

import (
	"evesynapse/internal/app/module"
)

// humanizeEnum renders an ESI snake_case enum readably
// ("market_escrow" -> "market escrow").
func humanizeEnum(s string) string { return module.HumanizeEnum(s) }

func idString(id int64) string { return module.IDString(id) }

// srpPolicyMax is the longest text a corporation's SRP policy can be (the
// Ship Replacement module's own limit repeats it).
const srpPolicyMax = 2000
