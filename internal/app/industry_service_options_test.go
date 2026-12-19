package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func seedServiceOptionsSDE(t *testing.T, app *Application) {
	t.Helper()
	_, err := app.pool.Exec(context.Background(), `INSERT INTO sde_groups(group_id,name,category_id) VALUES
		(1404,'Complex',65),(1414,'Refinery',65),(999,'Service',66);
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(35825,'Raitaru',1404,1),(35835,'Athanor',1414,1),
		(35878,'Manufacturing Plant',999,1),(35879,'Security Restricted Service',999,1);
		INSERT INTO sde_attribute_types(attribute_id,name) VALUES
		(1299,'canFitShipGroup02'),(30,'power'),(50,'cpu'),(1970,'restricted'),(2431,'max');
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(35825,2056,3),(35825,48,400),(35825,11,800000),
		(35835,2056,3),(35835,48,400),(35835,11,800000),
		(35878,50,100),(35878,30,100),(35878,1299,1404),(35878,2431,1),
		(35879,50,100),(35879,30,100),(35879,1299,1404),(35879,2431,1),(35879,1970,1);
		INSERT INTO sde_type_effects(type_id,effect_id) VALUES(35878,6306),(35879,6306);
		INSERT INTO sde_industry_lines(line_id,activity_id,name,base_material,base_time) VALUES(175,1,'Basic',1,1);
		INSERT INTO sde_industry_installation_lines(type_id,line_id) VALUES(35878,175),(35879,175);
		INSERT INTO sde_systems(system_id,name,region_id,security) VALUES
		(30009901,'High Test',10000002,0.9),(30009902,'Null Test',10000002,-0.5)`)
	if err != nil {
		t.Fatal(err)
	}
}

func decodeServiceOptions(t *testing.T, code int, body string) []industryServiceChoice {
	t.Helper()
	if code != http.StatusOK {
		t.Fatalf("status %d: %s", code, body)
	}
	if strings.TrimSpace(body) == "null" {
		t.Fatalf("body is null, want JSON array")
	}
	var out []industryServiceChoice
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode %q: %v", body, err)
	}
	return out
}

func TestIndustryServiceOptionsEndpoint(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedServiceOptionsSDE(t, app)
	ch := seedCharacter(t, q, user.ID, fixtureCharA, "Pilot")
	cookie := sessionCookie(t, app, user.ID, ch.CharacterID, ch.Name)

	// High-security system: restricted service is offered but disabled.
	code, body := getPage(t, app, cookie, "/industry/structures/services/options?hull=35825&system=High+Test")
	got := decodeServiceOptions(t, code, body)
	if len(got) != 2 {
		t.Fatalf("high system choices %+v", got)
	}
	if got[0].ID != 35878 || got[0].Name != "Manufacturing Plant" || got[0].Disabled || got[0].Warning != "" || got[0].Selected {
		t.Fatalf("unrestricted choice unexpected: %+v", got[0])
	}
	if got[1].ID != 35879 || !got[1].Disabled || got[1].Warning == "" || got[1].Selected {
		t.Fatalf("high-security restriction not applied: %+v", got[1])
	}

	// Blank and unresolved systems fall back to high security conservatively.
	for _, path := range []string{
		"/industry/structures/services/options?hull=35825",
		"/industry/structures/services/options?hull=35825&system=",
		"/industry/structures/services/options?hull=35825&system=No+Such+System",
		"/industry/structures/services/options?hull=35825&system=999999999",
	} {
		code, body = getPage(t, app, cookie, path)
		choices := decodeServiceOptions(t, code, body)
		if len(choices) != 2 || !choices[1].Disabled {
			t.Fatalf("%s did not fall back to high security: %+v", path, choices)
		}
	}

	// Null-security system (by name and numeric ID) allows the restricted service.
	for _, path := range []string{
		"/industry/structures/services/options?hull=35825&system=Null+Test",
		"/industry/structures/services/options?hull=35825&system=30009902",
	} {
		code, body = getPage(t, app, cookie, path)
		choices := decodeServiceOptions(t, code, body)
		if len(choices) != 2 || choices[1].Disabled || choices[1].Warning != "" {
			t.Fatalf("%s did not resolve null security: %+v", path, choices)
		}
	}

	// A valid refinery hull with no matching services returns [] rather than null.
	code, body = getPage(t, app, cookie, "/industry/structures/services/options?hull=35835&system=High+Test")
	found := decodeServiceOptions(t, code, body)
	if found == nil || len(found) != 0 {
		t.Fatalf("empty refinery choices = %+v, want empty array", found)
	}

	// Unsupported and malformed hulls are rejected.
	for _, path := range []string{
		"/industry/structures/services/options",
		"/industry/structures/services/options?hull=abc",
		"/industry/structures/services/options?hull=0",
		"/industry/structures/services/options?hull=587",
	} {
		code, _ = getPage(t, app, cookie, path)
		if code != http.StatusBadRequest {
			t.Fatalf("%s status %d, want 400", path, code)
		}
	}

	// The endpoint requires a signed-in session.
	req := httptest.NewRequest(http.MethodGet, "/industry/structures/services/options?hull=35825", nil)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("signed-out status %d, want 303", rec.Code)
	}
}
