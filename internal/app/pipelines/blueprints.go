package pipelines

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
	"evesynapse/internal/pipeline"
)

const defaultsPath = pagePath + "blueprints/"

type defaultsView struct {
	module.ShellData
	Defaults   []pipeline.BlueprintDefault
	Facilities []db.UserIndustryFacility
	Selected   pipeline.BlueprintDefault
	FacilityID int64
	Editing    bool
	Notice     string
}

func (v *defaultsView) Shell() *module.ShellData { return &v.ShellData }

func (p page) showDefaults(w http.ResponseWriter, r *http.Request) {
	p.renderDefaults(w, r, "", http.StatusOK)
}

func (p page) renderDefaults(w http.ResponseWriter, r *http.Request, notice string, status int) {
	ctx := r.Context()
	user := p.UserID(ctx)
	defaults, err := p.store.ListBlueprintDefaults(ctx, user)
	if err != nil {
		logging.Errorf("pipeline blueprint settings: %v", err)
		http.Error(w, "Could not load blueprint settings.", http.StatusInternalServerError)
		return
	}
	facilities, err := p.DB().ListUserIndustryFacilities(ctx, user)
	if err != nil {
		logging.Errorf("pipeline blueprint facilities: %v", err)
		http.Error(w, "Could not load blueprint settings.", http.StatusInternalServerError)
		return
	}
	v := defaultsView{ShellData: p.PageShell(ctx), Defaults: defaults, Facilities: facilities, Notice: notice,
		Selected: pipeline.BlueprintDefault{RecipeKind: "blueprint", MakeProduct: true, MaxRunsPerLine: 1}}
	id, kind := positive(r.URL.Query().Get("recipe")), r.URL.Query().Get("kind")
	for _, d := range defaults {
		if d.RecipeID == id && d.RecipeKind == kind {
			v.Selected, v.Editing = d, true
			break
		}
	}
	if id != 0 && !v.Editing {
		http.NotFound(w, r)
		return
	}
	if notice != "" && r.PostForm.Get("action") == "save" {
		v.Selected.RecipeKind = r.PostForm.Get("kind")
		v.Selected.RecipeID = positive(r.PostForm.Get("recipe_id"))
		v.Selected.MakeProduct = r.PostForm.Get("make") == "make"
		if n, err := strconv.ParseInt(r.PostForm.Get("me"), 10, 32); err == nil {
			v.Selected.MaterialEfficiency = int32(n)
		}
		if n, err := strconv.ParseInt(r.PostForm.Get("te"), 10, 32); err == nil {
			v.Selected.TimeEfficiency = int32(n)
		}
		v.Selected.MaxRunsPerLine = positive(r.PostForm.Get("max_runs"))
		v.Selected.FacilityID, _ = optionalID(r.PostForm.Get("facility"))
		v.Selected.DecryptorTypeID, _ = optionalID(r.PostForm.Get("decryptor"))
	}
	if v.Selected.FacilityID != nil {
		v.FacilityID = *v.Selected.FacilityID
	}
	p.Render(ctx, w, status, "pipeline_blueprints.html", &v)
}

func optionalID(raw string) (*int64, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	id := positive(raw)
	if id == 0 {
		return nil, fmt.Errorf("invalid ID")
	}
	return &id, nil
}

func (p page) saveDefaults(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	ctx, user := r.Context(), p.UserID(r.Context())
	id, kind := positive(r.PostForm.Get("recipe_id")), r.PostForm.Get("kind")
	var err error
	switch r.PostForm.Get("action") {
	case "save":
		var me, te int64
		me, err = strconv.ParseInt(r.PostForm.Get("me"), 10, 32)
		if err != nil {
			break
		}
		te, err = strconv.ParseInt(r.PostForm.Get("te"), 10, 32)
		if err != nil {
			break
		}
		var facility, decryptor *int64
		facility, err = optionalID(r.PostForm.Get("facility"))
		if err != nil {
			break
		}
		decryptor, err = optionalID(r.PostForm.Get("decryptor"))
		if err != nil {
			break
		}
		makeChoice := r.PostForm.Get("make")
		if makeChoice != "make" && makeChoice != "buy" {
			err = fmt.Errorf("invalid make/buy")
			break
		}
		err = p.store.SaveBlueprintDefault(ctx, user, pipeline.BlueprintDefault{
			RecipeKind: kind, RecipeID: id, MakeProduct: makeChoice == "make",
			MaterialEfficiency: int32(me), TimeEfficiency: int32(te), MaxRunsPerLine: positive(r.PostForm.Get("max_runs")),
			FacilityID: facility, DecryptorTypeID: decryptor,
		})
	case "delete":
		err = p.store.DeleteBlueprintDefault(ctx, user, kind, id)
	default:
		http.Error(w, "Invalid action.", http.StatusBadRequest)
		return
	}
	if err != nil {
		p.renderDefaults(w, r, "Could not save these settings. Check the recipe, values, decryptor and facility ownership.", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, defaultsPath, http.StatusSeeOther)
}
