package app

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"evesynapse/internal/esi"
)

func TestMyContractsMultiCharacter(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Pilot A")
	seedCharacter(t, q, user.ID, fixtureCharB, "Pilot B")
	if _, err := conn.ExecContext(ctx, `INSERT INTO sde_stations (station_id, name, system_id) VALUES (60003760, 'Fixture Station', 30000142)`); err != nil {
		t.Fatal(err)
	}
	shared := esi.Contract{ContractID: 111, IssuerID: fixtureCharA, AssigneeID: fixtureCharB, Title: "Shared contract", Type: "item_exchange", StartLocationID: 60003760}
	onlyB := esi.Contract{ContractID: 222, IssuerID: fixtureCharB, Title: "Second contract", Type: "item_exchange"}
	seedSnapshot(t, q, fixtureCharA, esi.SnapContracts, []esi.Contract{shared})
	seedSnapshot(t, q, fixtureCharB, esi.SnapContracts, []esi.Contract{shared, onlyB})
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Pilot A")
	get := func(path string) string {
		t.Helper()
		code, body := getPage(t, app, cookie, path)
		if code != http.StatusOK {
			t.Fatalf("%s: %d", path, code)
		}
		return body
	}
	body := get("/contracts/")
	mustContain(t, "all contracts", body, "All characters", "Shared contract", "Second contract")
	if strings.Count(body, `>Shared contract</a>`) != 1 {
		t.Fatal("shared contract was not deduplicated")
	}
	body = get(fmt.Sprintf("/contracts/?scope=%d&contract=111", fixtureCharA))
	mustContain(t, "selected contract", body, "Shared contract", "Set up at", "Fixture Station")
	if strings.Contains(body, "Second contract") {
		t.Fatal("unselected character's contract appeared")
	}
	body = get(fmt.Sprintf("/contracts/?scope=%d&show=assigned", fixtureCharB))
	mustContain(t, "assigned", body, "Shared contract")
	if strings.Contains(body, ">Second contract</a>") {
		t.Fatal("issued-only contract appeared in assigned filter")
	}
	body = get("/contracts/?scope=none")
	if strings.Contains(body, ">Shared contract</a>") {
		t.Fatal("none scope contains contracts")
	}
}
