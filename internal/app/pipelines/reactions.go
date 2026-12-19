package pipelines

import (
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	"evesynapse/internal/logging"
	"evesynapse/internal/pipeline"
)

const reactionsPath = pagePath + "reactions/"

type reactionRow struct {
	Pair                    pipeline.ReactionPair
	ProductName, RawName    string
	NormalProfit, RawProfit string
	UseRaw, StaleChoice     bool
}

type reactionsView struct {
	module.ShellData
	Rows   []reactionRow
	Oldest string
	Notice string
}

func (v *reactionsView) Shell() *module.ShellData { return &v.ShellData }

func (p page) showReactions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	settings, err := p.store.ReprocessingSettings(ctx, p.UserID(ctx))
	if err != nil {
		http.Error(w, "Could not load reaction settings.", http.StatusInternalServerError)
		return
	}
	tx, err := p.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		http.Error(w, "Could not load reaction data.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	catalog, err := pipeline.ReactionCatalog(ctx, tx)
	if err != nil {
		logging.Errorf("pipeline reaction catalog: %v", err)
		http.Error(w, "Reaction data is unavailable or incomplete.", http.StatusServiceUnavailable)
		return
	}
	type choice struct {
		normal, raw int64
		useRaw      bool
	}
	choices := map[int64]choice{}
	rows, err := tx.Query(ctx, `SELECT product_type_id,normal_formula_id,raw_formula_id,use_raw FROM pipeline_reaction_routes WHERE user_id=$1`, p.UserID(ctx))
	if err != nil {
		http.Error(w, "Could not load reaction settings.", http.StatusInternalServerError)
		return
	}
	for rows.Next() {
		var id int64
		var c choice
		if err = rows.Scan(&id, &c.normal, &c.raw, &c.useRaw); err != nil {
			break
		}
		choices[id] = c
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		http.Error(w, "Could not load reaction settings.", http.StatusInternalServerError)
		return
	}
	ids, seen := []int64{}, map[int64]bool{}
	add := func(id int64) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, entry := range catalog {
		add(entry.Pair.ProductID)
		add(entry.Pair.RawProductID)
		for _, list := range [][]pipeline.Ingredient{entry.NormalInputs, entry.RawInputs, entry.RawOutputs} {
			for _, item := range list {
				add(item.TypeID)
			}
		}
	}
	names, values, adjusted := map[int64]string{}, map[int64]float64{}, map[int64]float64{}
	rows, err = tx.Query(ctx, `SELECT t.type_id,t.name,COALESCE(m.mark,0),COALESCE(g.adjusted_price,0),m.updated_at
		FROM sde_types t LEFT JOIN market_item_prices m ON m.type_id=t.type_id AND m.region_id=10000002
		LEFT JOIN guide_prices g ON g.type_id=t.type_id WHERE t.type_id=ANY($1::bigint[])`, ids)
	if err != nil {
		http.Error(w, "Could not load stored prices.", http.StatusInternalServerError)
		return
	}
	var oldest time.Time
	for rows.Next() {
		var id int64
		var name string
		var value, adj float64
		var updated *time.Time
		if err = rows.Scan(&id, &name, &value, &adj, &updated); err != nil {
			break
		}
		names[id] = name
		if value > 0 {
			values[id] = value
			if updated != nil && (oldest.IsZero() || updated.Before(oldest)) {
				oldest = *updated
			}
		}
		if adj > 0 {
			adjusted[id] = adj
		}
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		http.Error(w, "Could not load stored prices.", http.StatusInternalServerError)
		return
	}
	v := reactionsView{ShellData: p.PageShell(ctx)}
	if !oldest.IsZero() {
		v.Oldest = oldest.UTC().Format("2006-01-02 15:04 UTC")
	}
	for _, entry := range catalog {
		pair := entry.Pair
		row := reactionRow{Pair: pair, ProductName: names[pair.ProductID], RawName: names[pair.RawProductID], NormalProfit: "Unavailable", RawProfit: "Unavailable"}
		if row.ProductName == "" {
			row.ProductName = fmt.Sprintf("Type #%d", pair.ProductID)
		}
		if row.RawName == "" {
			row.RawName = fmt.Sprintf("Type #%d", pair.RawProductID)
		}
		if c, ok := choices[pair.ProductID]; ok {
			row.StaleChoice = c.normal != pair.NormalFormula || c.raw != pair.RawFormula
			row.UseRaw = !row.StaleChoice && c.useRaw
		}
		if value, err := pipeline.ValueReaction(entry.NormalInputs, []pipeline.Ingredient{{TypeID: pair.ProductID, Quantity: pair.NormalOutput}}, values, adjusted, 0); err == nil {
			row.NormalProfit = fmt.Sprintf("%.2f%%", value.ProfitRatio*100)
		}
		// The settings page accepts percentages; six fractional digits are
		// sufficient for a transparent bounded integer yield projection.
		yield := int64(math.Round(settings.ScrapYield * 1_000_000))
		outputs, _, err := pipeline.Convert(pipeline.Conversion{InputType: pair.RawProductID, PortionSize: pair.RawPortionSize, Outputs: entry.RawOutputs}, pair.RawOutput, yield, 1_000_000)
		if err == nil {
			if value, err := pipeline.ValueReaction(entry.RawInputs, outputs, values, adjusted, settings.FeeFraction); err == nil {
				row.RawProfit = fmt.Sprintf("%.2f%%", value.ProfitRatio*100)
			}
		}
		v.Rows = append(v.Rows, row)
	}
	if err := tx.Commit(ctx); err != nil {
		http.Error(w, "Could not load reaction data.", http.StatusInternalServerError)
		return
	}
	p.Render(ctx, w, http.StatusOK, "pipeline_reactions.html", &v)
}

func (p page) saveReaction(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	products, normals, raws := r.PostForm["product"], r.PostForm["normal"], r.PostForm["raw"]
	if len(products) != len(normals) || len(products) != len(raws) || len(products) > 1000 {
		http.Error(w, "Invalid reaction choices.", http.StatusBadRequest)
		return
	}
	choices := make([]pipeline.ReactionChoice, 0, len(products))
	for i, value := range products {
		product := positive(value)
		raw := r.PostForm.Get("route_" + value)
		if product == 0 || (raw != "normal" && raw != "raw") {
			http.Error(w, "Select a reaction route.", http.StatusBadRequest)
			return
		}
		choices = append(choices, pipeline.ReactionChoice{ProductID: product, NormalFormula: positive(normals[i]), RawFormula: positive(raws[i]), UseRaw: raw == "raw"})
	}
	err := p.store.SaveReactionChoices(r.Context(), p.UserID(r.Context()), choices)
	if err != nil {
		http.Error(w, "The selected reaction pair is unavailable.", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, reactionsPath, http.StatusSeeOther)
}
