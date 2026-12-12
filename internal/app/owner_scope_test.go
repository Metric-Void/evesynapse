package app

import "testing"

func TestOwnerScope(t *testing.T) {
	owners := []assetOwner{{Kind: "character", ID: 1, Name: "Pilot"}, {Kind: "corp", ID: 1, Name: "Corporation"}}
	for _, tc := range []struct {
		raw        string
		char, corp bool
		param      string
	}{
		{"", true, true, ""},
		{"1", true, false, "1"},
		{"corp:1", false, true, "corp:1"},
		{"1,corp:1", true, true, "1,corp:1"},
		{"none", false, false, "none"},
		{"corp:999", false, false, "none"},
	} {
		scope := parseOwnerScope(tc.raw, owners)
		if scope.has(owners[0]) != tc.char || scope.has(owners[1]) != tc.corp || scope.param(owners) != tc.param {
			t.Errorf("%q parsed as %+v, param %q", tc.raw, scope, scope.param(owners))
		}
	}
}
