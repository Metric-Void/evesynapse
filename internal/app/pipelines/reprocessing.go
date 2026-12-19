package pipelines

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"evesynapse/internal/app/module"
	"evesynapse/internal/logging"
	"evesynapse/internal/pipeline"
)

const reprocessingPath = pagePath + "reprocessing/"

type reprocessingView struct {
	module.ShellData
	Settings                 pipeline.ReprocessingSettings
	OrePct, ScrapPct, FeePct string
	Notice                   string
}

func (v *reprocessingView) Shell() *module.ShellData { return &v.ShellData }

func (p page) showReprocessing(w http.ResponseWriter, r *http.Request) {
	p.renderReprocessing(w, r, "", http.StatusOK)
}

func (p page) renderReprocessing(w http.ResponseWriter, r *http.Request, notice string, status int) {
	ctx := r.Context()
	settings, err := p.store.ReprocessingSettings(ctx, p.UserID(ctx))
	if err != nil {
		logging.Errorf("pipeline reprocessing settings: %v", err)
		http.Error(w, "Could not load reprocessing settings.", http.StatusInternalServerError)
		return
	}
	v := reprocessingView{ShellData: p.PageShell(ctx), Settings: settings, Notice: notice,
		OrePct:   strconv.FormatFloat(settings.OreYield*100, 'f', -1, 64),
		ScrapPct: strconv.FormatFloat(settings.ScrapYield*100, 'f', -1, 64),
		FeePct:   strconv.FormatFloat(settings.FeeFraction*100, 'f', -1, 64)}
	if notice != "" {
		v.OrePct, v.ScrapPct, v.FeePct = r.PostForm.Get("ore_yield"), r.PostForm.Get("scrap_yield"), r.PostForm.Get("fee")
		v.Settings.Ores = r.PostForm.Get("ores") == "1"
		v.Settings.CompressedGas = r.PostForm.Get("gas") == "1"
		v.Settings.Ice = r.PostForm.Get("ice") == "1"
		v.Settings.UnrefinedReactions = r.PostForm.Get("unrefined") == "1"
		v.Settings.MoonOres = r.PostForm.Get("moon") == "1"
	}
	p.Render(ctx, w, status, "pipeline_reprocessing.html", &v)
}

func percentage(raw string) (float64, error) {
	value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 100 {
		return 0, fmt.Errorf("invalid percentage")
	}
	return value / 100, nil
}

func (p page) saveReprocessing(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	ore, e1 := percentage(r.PostForm.Get("ore_yield"))
	scrap, e2 := percentage(r.PostForm.Get("scrap_yield"))
	fee, e3 := percentage(r.PostForm.Get("fee"))
	if e1 != nil || e2 != nil || e3 != nil {
		p.renderReprocessing(w, r, "Enter percentages from 0 to 100.", http.StatusBadRequest)
		return
	}
	err := p.store.SaveReprocessingSettings(r.Context(), p.UserID(r.Context()), pipeline.ReprocessingSettings{
		OreYield: ore, ScrapYield: scrap, FeeFraction: fee,
		Ores: r.PostForm.Get("ores") == "1", CompressedGas: r.PostForm.Get("gas") == "1",
		Ice: r.PostForm.Get("ice") == "1", UnrefinedReactions: r.PostForm.Get("unrefined") == "1", MoonOres: r.PostForm.Get("moon") == "1",
	})
	if err != nil {
		logging.Errorf("pipeline reprocessing save: %v", err)
		p.renderReprocessing(w, r, "Could not save settings.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, reprocessingPath, http.StatusSeeOther)
}
