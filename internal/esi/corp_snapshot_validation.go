package esi

import (
	"bytes"

	json "github.com/goccy/go-json"
)

// ValidCorpSnapshotPayload reports whether payload is a non-null, decodable
// top-level value of the shape the corporation endpoint kind returns. It lets
// the verified fetch and sibling-copy paths reject a malformed or empty
// response before replacing a previously trusted generation; a valid empty
// array still passes.
func ValidCorpSnapshotPayload(kind string, payload []byte) bool {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	var out any
	switch kind {
	case SnapCorpInfo:
		out = new(Corporation)
	case SnapCorpMembers:
		out = new(CorpMembers)
	case SnapCorpMemberTracking:
		out = new(CorpMemberTrackings)
	case SnapCorpWallets:
		out = new(CorpWallets)
	case SnapCorpOrders:
		out = new(CorpOrders)
	case SnapCorpAssets:
		out = new([]Asset)
	case SnapCorpDivisions:
		out = new(CorpDivisions)
	case SnapCorpStructures:
		out = new(CorpStructures)
	case SnapCorpContracts:
		out = new(Contracts)
	case SnapCorpIndustryJobs:
		out = new(IndustryJobs)
	case SnapCorpKillmails:
		out = new([]KillmailRef)
	default:
		if _, ok := parseDivisionKind(kind, SnapCorpJournalPrefix); ok {
			out = new(CorpJournal)
		} else if _, ok := parseDivisionKind(kind, SnapCorpTxnsPrefix); ok {
			out = new(CorpWalletTransactions)
		} else {
			return false
		}
	}
	return json.Unmarshal(trimmed, out) == nil
}
