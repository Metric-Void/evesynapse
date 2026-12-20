package esi

import (
	"context"
	"net/http"
	"testing"
)

func TestValidCorpSnapshotPayload(t *testing.T) {
	valid := map[string]string{
		SnapCorpInfo:           `{"name":"Fixture Corp","ticker":"FXC"}`,
		SnapCorpMembers:        `[90000001,90000002]`,
		SnapCorpMemberTracking: `[{"character_id":90000001}]`,
		SnapCorpWallets:        `[{"division":1,"balance":42}]`,
		SnapCorpOrders:         `[]`,
		SnapCorpAssets:         `[]`,
		SnapCorpDivisions:      `{"hangar":[],"wallet":[]}`,
		SnapCorpStructures:     `[]`,
		SnapCorpContracts:      `[]`,
		SnapCorpIndustryJobs:   `[]`,
		SnapCorpKillmails:      `[]`,
		CorpJournalKind(3):     `[]`,
		CorpTxnsKind(7):        `[]`,
	}
	for kind, payload := range valid {
		if !ValidCorpSnapshotPayload(kind, []byte(payload)) {
			t.Errorf("%s rejected valid payload %s", kind, payload)
		}
	}
	invalid := []struct {
		kind    string
		payload string
	}{
		{SnapCorpAssets, ``},
		{SnapCorpAssets, `   `},
		{SnapCorpAssets, `null`},
		{SnapCorpAssets, `{}`},
		{SnapCorpAssets, `[`},
		{SnapCorpIndustryJobs, `{"job_id":1}`},
		{SnapCorpIndustryJobs, `null`},
		{SnapCorpDivisions, `[]`},
		{SnapCorpInfo, `[]`},
		{"corp_unknown", `[]`},
		{CorpJournalKind(0), `[]`},
	}
	for _, tc := range invalid {
		if ValidCorpSnapshotPayload(tc.kind, []byte(tc.payload)) {
			t.Errorf("%s accepted invalid payload %q", tc.kind, tc.payload)
		}
	}

	// A valid empty array is a complete snapshot, not a missing one.
	if !ValidCorpSnapshotPayload(SnapCorpIndustryJobs, []byte(" [] \n")) {
		t.Fatal("empty industry jobs array rejected")
	}
}

func TestFetchAllPagesRejectsNullAndNonArrayPages(t *testing.T) {
	fastRetries(t)
	const path = "/corporations/98000001/assets/"
	for _, tc := range []struct {
		name string
		step scriptedStep
	}{
		{"null-single-page", scriptedStep{status: http.StatusOK, header: http.Header{"X-Pages": []string{"1"}}, body: `null`}},
		{"object-single-page", scriptedStep{status: http.StatusOK, header: http.Header{"X-Pages": []string{"1"}}, body: `{"item_id":1}`}},
		{"empty-single-page", scriptedStep{status: http.StatusOK, header: http.Header{"X-Pages": []string{"1"}}, body: ``}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := &scriptedTransport{steps: []scriptedStep{tc.step}}
			c := New(&http.Client{Transport: transport}, nil, nil)
			if _, _, _, _, err := c.fetchAllPagesIfChanged(context.Background(), "tok", path, ""); err == nil {
				t.Fatal("invalid page was accepted")
			}
		})
	}

	t.Run("null-second-page", func(t *testing.T) {
		pages := http.Header{"X-Pages": []string{"2"}}
		transport := &scriptedTransport{steps: []scriptedStep{
			{status: http.StatusOK, header: pages, body: `[{"item_id":1}]`},
			{status: http.StatusOK, header: pages, body: `null`},
		}}
		c := New(&http.Client{Transport: transport}, nil, nil)
		if _, _, _, _, err := c.fetchAllPagesIfChanged(context.Background(), "tok", path, ""); err == nil {
			t.Fatal("null second page was merged as an empty result")
		}
	})
}

func TestFetchAllPagesFailedPageReturnsError(t *testing.T) {
	fastRetries(t)
	pages := http.Header{"X-Pages": []string{"2"}}
	transport := &scriptedTransport{steps: []scriptedStep{
		{status: http.StatusOK, header: pages, body: `[{"item_id":1}]`},
		{status: http.StatusInternalServerError, header: pages, body: `{"error":"boom"}`},
	}}
	c := New(&http.Client{Transport: transport}, nil, nil)
	if _, _, _, _, err := c.fetchAllPagesIfChanged(context.Background(), "tok", pathForCorpJobs(), ""); err == nil {
		t.Fatal("failed second page unexpectedly succeeded")
	}
}

func pathForCorpJobs() string {
	path, _, ok := corpSnapshotPath(98000001, SnapCorpIndustryJobs)
	if !ok {
		panic("corporation industry jobs path is unknown")
	}
	return path
}
