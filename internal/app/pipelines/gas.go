package pipelines

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/module"
	"evesynapse/internal/logging"
	"evesynapse/internal/pipeline"
)

const gasPath = pagePath + "gas/"

const gasEffectiveYield = "95%"

type gasChoiceRow struct {
	TypeID         int64
	CompressedID   int64
	Name           string
	CompressedName string
	Issue          string
	Yield          string
	Disabled       bool
	Stale          bool
	Compressed     bool
	Uncompressed   bool
}

type gasView struct {
	module.ShellData
	Revision int64
	Rows     []gasChoiceRow
	Notice   string
}

func (v *gasView) Shell() *module.ShellData { return &v.ShellData }

func (p page) loadGasView(ctx context.Context, tx pgx.Tx, user int64) (*gasView, error) {
	settings, err := p.store.LoadMaterialSettings(ctx, tx, user)
	if err != nil {
		return nil, err
	}
	catalog, err := p.store.GasCatalog(ctx, tx)
	if err != nil {
		return nil, err
	}
	rows := make([]gasChoiceRow, 0, len(catalog))
	index := make(map[int64]int, len(catalog))
	for _, pair := range catalog {
		if at, seen := index[pair.TypeID]; seen {
			if rows[at].Issue == "" && pair.Issue != "" {
				rows[at].Issue = pair.Issue
				rows[at].Disabled = true
				rows[at].Compressed, rows[at].Uncompressed, rows[at].Stale = false, true, false
			}
			continue
		}
		name := strings.TrimSpace(pair.Name)
		if name == "" {
			name = "Unavailable gas"
		}
		compressedName := strings.TrimSpace(pair.CompressedName)
		if compressedName == "" {
			compressedName = "Unavailable compressed gas"
		}
		row := gasChoiceRow{
			TypeID: pair.TypeID, CompressedID: pair.CompressedID,
			Name: name, CompressedName: compressedName, Issue: pair.Issue,
			Yield: gasEffectiveYield,
		}
		if pair.Issue != "" {
			row.Disabled, row.Uncompressed = true, true
		} else {
			stored, ok := settings.Compressed[pair.TypeID]
			switch {
			case !ok, stored == 0:
				row.Uncompressed = true
			case stored < 0:
				row.Stale = true
			case stored == pair.CompressedID:
				row.Compressed = true
			default:
				row.Stale = true
			}
		}
		index[pair.TypeID] = len(rows)
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := strings.ToLower(rows[i].Name), strings.ToLower(rows[j].Name)
		if a != b {
			return a < b
		}
		return rows[i].TypeID < rows[j].TypeID
	})
	return &gasView{ShellData: p.PageShell(ctx), Revision: settings.Revision, Rows: rows}, nil
}

func (p page) renderGas(w http.ResponseWriter, r *http.Request, notice string, status int) {
	ctx := r.Context()
	user := p.UserID(ctx)
	tx, err := p.PGPool().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		logging.Errorf("pipeline gas settings snapshot: %v", err)
		http.Error(w, "Could not load gas settings.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	view, err := p.loadGasView(ctx, tx, user)
	if err != nil {
		logging.Errorf("pipeline gas settings: %v", err)
		http.Error(w, "Could not load gas settings.", http.StatusInternalServerError)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("pipeline gas settings commit: %v", err)
		http.Error(w, "Could not load gas settings.", http.StatusInternalServerError)
		return
	}
	view.Notice = notice
	p.Render(ctx, w, status, "pipeline_gas.html", view)
}

func (p page) showGas(w http.ResponseWriter, r *http.Request) {
	if p.UserID(r.Context()) <= 0 {
		http.Error(w, "Sign in required.", http.StatusUnauthorized)
		return
	}
	p.renderGas(w, r, "", http.StatusOK)
}

func parseGasRevision(values url.Values) (int64, error) {
	raw, err := singleFormValue(values, "revision")
	if err != nil {
		return 0, err
	}
	revision := positive(raw)
	if revision <= 0 {
		return 0, fmt.Errorf("invalid revision")
	}
	return revision, nil
}

func parseGasCompressedID(raw string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, fmt.Errorf("missing compressed type")
	}
	id, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || id < 0 {
		return 0, fmt.Errorf("invalid compressed type")
	}
	return id, nil
}

func parseGasChoices(values url.Values) (map[int64]int64, error) {
	normals, compresseds := values["normal"], values["compressed"]
	if len(normals) == 0 || len(normals) != len(compresseds) || len(normals) > 1000 {
		return nil, fmt.Errorf("invalid gas choices")
	}
	choices := make(map[int64]int64, len(normals))
	used := make(map[string]bool, len(normals))
	for i, rawNormal := range normals {
		normalID := positive(strings.TrimSpace(rawNormal))
		if normalID == 0 {
			return nil, fmt.Errorf("invalid gas type")
		}
		if _, duplicate := choices[normalID]; duplicate {
			return nil, fmt.Errorf("duplicate gas type")
		}
		compressedID, err := parseGasCompressedID(compresseds[i])
		if err != nil {
			return nil, err
		}
		key := "gas_" + strconv.FormatInt(normalID, 10)
		if used[key] {
			return nil, fmt.Errorf("duplicate gas choice")
		}
		selected, ok := values[key]
		if !ok || len(selected) != 1 {
			return nil, fmt.Errorf("choose one compression mode for every gas")
		}
		switch strings.TrimSpace(selected[0]) {
		case "compressed":
			if compressedID <= 0 {
				return nil, fmt.Errorf("invalid compressed gas choice")
			}
			choices[normalID] = compressedID
		case "uncompressed":
			choices[normalID] = 0
		default:
			return nil, fmt.Errorf("invalid compression mode")
		}
		used[key] = true
	}
	for key, list := range values {
		if !strings.HasPrefix(key, "gas_") {
			continue
		}
		if !used[key] || len(list) != 1 {
			return nil, fmt.Errorf("invalid gas choice field")
		}
	}
	return choices, nil
}

func (p page) saveGas(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	ctx, user := r.Context(), p.UserID(r.Context())
	if user <= 0 {
		http.Error(w, "Sign in required.", http.StatusUnauthorized)
		return
	}
	revision, err := parseGasRevision(r.PostForm)
	if err != nil {
		p.renderGas(w, r, "Refresh the page and try again.", http.StatusBadRequest)
		return
	}
	choices, err := parseGasChoices(r.PostForm)
	if err != nil {
		p.renderGas(w, r, "Choose Compressed or Uncompressed for every gas, then try again.", http.StatusBadRequest)
		return
	}
	if err := p.store.SaveGasChoices(ctx, user, revision, choices); err != nil {
		if errors.Is(err, pipeline.ErrConflict) {
			p.renderGas(w, r, "The gas catalog or your saved choices changed. Review them and try again.", http.StatusConflict)
			return
		}
		if errors.Is(err, pipeline.ErrNotFound) {
			p.renderGas(w, r, "Sign in again to save gas settings.", http.StatusUnauthorized)
			return
		}
		logging.Errorf("pipeline gas save: %v", err)
		p.renderGas(w, r, "Could not save gas settings.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, gasPath, http.StatusSeeOther)
}
