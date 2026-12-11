package esi

// CorpDivisions is GET /corporations/{id}/divisions/. Hangar names
// correspond to CorpSAG1 through CorpSAG7 in the assets payload.
type CorpDivisions struct {
	Hangar []CorpDivision `json:"hangar"`
	Wallet []CorpDivision `json:"wallet"`
}

type CorpDivision struct {
	Division int64  `json:"division"`
	Name     string `json:"name"`
}
