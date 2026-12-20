package pipelines

import (
	"fmt"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	"evesynapse/internal/logging"
	"evesynapse/internal/pipeline"
)

const reprocessingPath = "/industry/reprocessing/"

// legacyReprocessingPath keeps shared links to the old pipeline settings
// location working. The canonical page and nav entry live at reprocessingPath.
const legacyReprocessingPath = pagePath + "reprocessing/"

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
	ctx, user := r.Context(), p.UserID(r.Context())
	tx, err := p.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		logging.Errorf("pipeline reprocessing settings snapshot: %v", err)
		http.Error(w, "Could not load reprocessing settings.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	settings, err := pipeline.LoadReprocessingSettings(ctx, tx, user)
	if err != nil {
		logging.Errorf("pipeline reprocessing settings: %v", err)
		http.Error(w, "Could not load reprocessing settings.", http.StatusInternalServerError)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("pipeline reprocessing settings commit: %v", err)
		http.Error(w, "Could not load reprocessing settings.", http.StatusInternalServerError)
		return
	}
	v := reprocessingView{ShellData: p.PageShell(ctx), Settings: settings, Notice: notice,
		OrePct:   percentText(settings.OreYield),
		ScrapPct: percentText(settings.ScrapYield),
		FeePct:   percentText(settings.FeeFraction)}
	if notice != "" {
		v.OrePct, v.ScrapPct, v.FeePct = r.PostForm.Get("ore_yield"), r.PostForm.Get("scrap_yield"), r.PostForm.Get("fee")
		for name, dst := range map[string]*bool{
			"ores": &v.Settings.Ores, "gas": &v.Settings.CompressedGas, "ice": &v.Settings.Ice,
			"unrefined": &v.Settings.UnrefinedReactions, "moon": &v.Settings.MoonOres,
		} {
			if on, err := optionalSwitch(r.PostForm, name); err == nil {
				*dst = on
			}
		}
	}
	p.Render(ctx, w, status, "pipeline_reprocessing.html", &v)
}

func percentText(fraction float64) string {
	pct := math.Round(fraction*100*1e6) / 1e6
	if pct == 0 {
		pct = 0 // avoid "-0"
	}
	return strconv.FormatFloat(pct, 'f', -1, 64)
}

// singleFormValue returns the one submitted value for a form field. Missing
// or repeated scalar fields are malformed rather than first-wins.
func singleFormValue(values url.Values, name string) (string, error) {
	got, ok := values[name]
	if !ok || len(got) != 1 {
		return "", fmt.Errorf("invalid form value")
	}
	return got[0], nil
}

// optionalSwitch reads one independent checkbox: absent is off and the only
// accepted present value is the form's documented "1". Other values or
// duplicate submissions are malformed.
func optionalSwitch(values url.Values, name string) (bool, error) {
	got, ok := values[name]
	if !ok {
		return false, nil
	}
	if len(got) != 1 || got[0] != "1" {
		return false, fmt.Errorf("invalid switch value")
	}
	return true, nil
}

// percentage parses a decimal percentage string into an exact 0..1 fraction
// before converting once to float64. Dividing the float64 percentage by 100
// would introduce binary error (90.6% -> 0.9059999999999999) and change later
// integer floors.
func percentage(raw string) (float64, error) {
	trimmed := strings.TrimSpace(raw)
	value, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 100 {
		return 0, fmt.Errorf("invalid percentage")
	}
	rat, ok := new(big.Rat).SetString(trimmed)
	if !ok {
		return 0, fmt.Errorf("invalid percentage")
	}
	rat.Mul(rat, big.NewRat(1, 100))
	fraction, _ := rat.Float64()
	if math.IsNaN(fraction) || math.IsInf(fraction, 0) || fraction < 0 || fraction > 1 {
		return 0, fmt.Errorf("invalid percentage")
	}
	return fraction, nil
}

func (p page) saveReprocessing(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	oreRaw, e0 := singleFormValue(r.PostForm, "ore_yield")
	scrapRaw, e1 := singleFormValue(r.PostForm, "scrap_yield")
	feeRaw, e2 := singleFormValue(r.PostForm, "fee")
	if e0 != nil || e1 != nil || e2 != nil {
		p.renderReprocessing(w, r, "Enter percentages from 0 to 100.", http.StatusBadRequest)
		return
	}
	ore, e1 := percentage(oreRaw)
	scrap, e2 := percentage(scrapRaw)
	fee, e3 := percentage(feeRaw)
	if e1 != nil || e2 != nil || e3 != nil {
		p.renderReprocessing(w, r, "Enter percentages from 0 to 100.", http.StatusBadRequest)
		return
	}
	// The five conversion switches are independent: each checkbox maps only
	// to its own stored setting, and unchecked means off.
	ores, s1 := optionalSwitch(r.PostForm, "ores")
	gas, s2 := optionalSwitch(r.PostForm, "gas")
	ice, s3 := optionalSwitch(r.PostForm, "ice")
	unrefined, s4 := optionalSwitch(r.PostForm, "unrefined")
	moon, s5 := optionalSwitch(r.PostForm, "moon")
	if s1 != nil || s2 != nil || s3 != nil || s4 != nil || s5 != nil {
		p.renderReprocessing(w, r, "Select valid conversion switches.", http.StatusBadRequest)
		return
	}
	err := p.store.SaveReprocessingSettings(r.Context(), p.UserID(r.Context()), pipeline.ReprocessingSettings{
		OreYield: ore, ScrapYield: scrap, FeeFraction: fee,
		Ores: ores, CompressedGas: gas, Ice: ice, UnrefinedReactions: unrefined, MoonOres: moon,
	})
	if err != nil {
		logging.Errorf("pipeline reprocessing save: %v", err)
		p.renderReprocessing(w, r, "Could not save settings.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, reprocessingPath, http.StatusSeeOther)
}
