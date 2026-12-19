package pipelines

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"evesynapse/internal/app/module"
	"evesynapse/internal/logging"
)

const hangarsPath = pagePath + "hangars/"

type hangarOwner struct {
	Kind        string
	ID          int64
	Name        string
	Unavailable string
	Locations   []hangarLocation
	Divisions   [8]string
	Installers  []jobInstaller
	JobsReady   bool
}
type jobInstaller struct {
	ID      int64
	Name    string
	Checked bool
	Jobs    []jobOption
}
type jobOption struct {
	ID      int64
	Product string
	Status  string
	Checked bool
}
type hangarLocation struct {
	ID    int64
	Name  string
	Cells []hangarCell
}
type hangarCell struct {
	Value   string
	Checked bool
}
type hangarsView struct {
	module.ShellData
	Revision int64
	Owners   []hangarOwner
	Notice   string
}

func (v *hangarsView) Shell() *module.ShellData { return &v.ShellData }

type hangarOwnerKey struct {
	kind string
	id   int64
}

func cellValue(location int64, division int32) string {
	return fmt.Sprintf("%d:%d", location, division)
}

func parseCell(raw string, corporate bool) (int64, int32, bool) {
	loc, div, ok := strings.Cut(raw, ":")
	if !ok {
		return 0, 0, false
	}
	id := positive(loc)
	n, err := strconv.ParseInt(div, 10, 32)
	if id == 0 || err != nil || (!corporate && n != 0) || (corporate && (n < 1 || n > 7)) {
		return 0, 0, false
	}
	return id, int32(n), true
}

func (p page) showHangars(w http.ResponseWriter, r *http.Request) {
	p.renderHangars(w, r, "", http.StatusOK)
}

func (p page) renderHangars(w http.ResponseWriter, r *http.Request, notice string, status int) {
	ctx, user := r.Context(), p.UserID(r.Context())
	revision, _, err := p.store.List(ctx, user)
	if err != nil {
		http.Error(w, "Could not load hangar settings.", http.StatusInternalServerError)
		return
	}
	chars, err := p.DB().ListCharactersByUser(ctx, user)
	if err != nil {
		http.Error(w, "Could not load hangar settings.", http.StatusInternalServerError)
		return
	}
	corps, err := p.DB().ListWorkingCharacterCorporationsByUser(ctx, user)
	if err != nil {
		http.Error(w, "Could not load hangar settings.", http.StatusInternalServerError)
		return
	}
	selected := map[hangarOwnerKey]map[string]bool{}
	selectedJobs := map[hangarOwnerKey]map[int64]bool{}
	excludedJobs := map[hangarOwnerKey]map[int64]bool{}
	rows, err := p.PGPool().Query(ctx, `SELECT owner_kind,owner_id,location_id,division FROM pipeline_hangar_sources WHERE user_id=$1`, user)
	if err != nil {
		http.Error(w, "Could not load hangar settings.", http.StatusInternalServerError)
		return
	}
	for rows.Next() {
		var key hangarOwnerKey
		var loc int64
		var div int32
		if err = rows.Scan(&key.kind, &key.id, &loc, &div); err != nil {
			break
		}
		if selected[key] == nil {
			selected[key] = map[string]bool{}
		}
		selected[key][cellValue(loc, div)] = true
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		http.Error(w, "Could not load hangar settings.", http.StatusInternalServerError)
		return
	}
	rows, err = p.PGPool().Query(ctx, `SELECT owner_kind,owner_id,installer_id FROM pipeline_job_sources WHERE user_id=$1`, user)
	if err != nil {
		http.Error(w, "Could not load job sources.", http.StatusInternalServerError)
		return
	}
	for rows.Next() {
		var key hangarOwnerKey
		var installer int64
		if err = rows.Scan(&key.kind, &key.id, &installer); err != nil {
			break
		}
		if selectedJobs[key] == nil {
			selectedJobs[key] = map[int64]bool{}
		}
		selectedJobs[key][installer] = true
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		http.Error(w, "Could not load job sources.", http.StatusInternalServerError)
		return
	}
	rows, err = p.PGPool().Query(ctx, `SELECT owner_kind,owner_id,job_id FROM pipeline_job_exclusions WHERE user_id=$1`, user)
	if err != nil {
		http.Error(w, "Could not load job sources.", http.StatusInternalServerError)
		return
	}
	for rows.Next() {
		var key hangarOwnerKey
		var jobID int64
		if err = rows.Scan(&key.kind, &key.id, &jobID); err != nil {
			break
		}
		if excludedJobs[key] == nil {
			excludedJobs[key] = map[int64]bool{}
		}
		excludedJobs[key][jobID] = true
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		http.Error(w, "Could not load job sources.", http.StatusInternalServerError)
		return
	}
	var keys []hangarOwnerKey
	names := map[hangarOwnerKey]string{}
	for _, ch := range chars {
		key := hangarOwnerKey{"character", ch.CharacterID}
		keys = append(keys, key)
		names[key] = ch.Name
	}
	for _, corp := range corps {
		key := hangarOwnerKey{"corporation", corp.CorporationID}
		if _, ok := names[key]; !ok {
			keys = append(keys, key)
			names[key] = p.CorpDisplayName(ctx, key.id)
		}
	}
	for key := range selected {
		if _, ok := names[key]; !ok {
			keys = append(keys, key)
			names[key] = fmt.Sprintf("%s #%d", key.kind, key.id)
		}
	}
	for key := range selectedJobs {
		if _, ok := names[key]; !ok {
			keys = append(keys, key)
			names[key] = fmt.Sprintf("%s #%d", key.kind, key.id)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}
		return names[keys[i]] < names[keys[j]] || (names[keys[i]] == names[keys[j]] && keys[i].id < keys[j].id)
	})
	v := hangarsView{ShellData: p.PageShell(ctx), Revision: revision, Notice: notice}
	for _, key := range keys {
		o := hangarOwner{Kind: key.kind, ID: key.id, Name: names[key]}
		inv, err := p.StockInventory(ctx, user, key.kind == "corporation", key.id, map[int64]bool{})
		if err != nil {
			logging.Errorf("pipeline hangars: inventory: %v", err)
			http.Error(w, "Could not load hangar settings.", http.StatusInternalServerError)
			return
		}
		o.Unavailable, o.Divisions = inv.Unavailable, inv.Divisions
		installers, ready, err := p.PipelineJobInstallers(ctx, user, key.kind == "corporation", key.id)
		if err != nil {
			logging.Errorf("pipeline installers: %v", err)
			http.Error(w, "Could not load job sources.", http.StatusInternalServerError)
			return
		}
		o.JobsReady = ready
		seenInstallers := map[int64]bool{}
		var productIDs []int64
		for _, installer := range installers {
			for _, job := range installer.Jobs {
				if job.ProductID > 0 {
					productIDs = append(productIDs, job.ProductID)
				}
			}
		}
		productNames := p.CachedTypeNames(ctx, productIDs)
		for _, installer := range installers {
			seenInstallers[installer.ID] = true
			entry := jobInstaller{ID: installer.ID, Name: installer.Name, Checked: selectedJobs[key][installer.ID]}
			for _, job := range installer.Jobs {
				product := "Unknown product"
				if job.ProductID > 0 {
					product = fmt.Sprintf("Type #%d", job.ProductID)
				}
				if name := productNames[job.ProductID]; name != "" {
					product = name
				}
				entry.Jobs = append(entry.Jobs, jobOption{ID: job.ID, Product: product, Status: job.Status, Checked: !excludedJobs[key][job.ID]})
			}
			o.Installers = append(o.Installers, entry)
		}
		for id := range selectedJobs[key] {
			if !seenInstallers[id] {
				o.Installers = append(o.Installers, jobInstaller{ID: id, Name: fmt.Sprintf("Pilot #%d (saved)", id), Checked: true})
			}
		}
		sort.Slice(o.Installers, func(i, j int) bool {
			return o.Installers[i].Name < o.Installers[j].Name || (o.Installers[i].Name == o.Installers[j].Name && o.Installers[i].ID < o.Installers[j].ID)
		})
		locations := map[int64]bool{}
		for id := range inv.Locations {
			locations[id] = true
		}
		for cell := range selected[key] {
			id, _, ok := parseCell(cell, key.kind == "corporation")
			if ok {
				locations[id] = true
			}
		}
		var ids []int64
		for id := range locations {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		for _, id := range ids {
			name, ok := p.CachedPlaceName(ctx, id)
			if !ok || name == "" {
				name = fmt.Sprintf("Location #%d", id)
			}
			location := hangarLocation{ID: id, Name: name}
			start, end := int32(0), int32(0)
			if key.kind == "corporation" {
				start, end = 1, 7
			}
			for div := start; div <= end; div++ {
				value := cellValue(id, div)
				location.Cells = append(location.Cells, hangarCell{Value: value, Checked: selected[key][value]})
			}
			o.Locations = append(o.Locations, location)
		}
		v.Owners = append(v.Owners, o)
	}
	p.Render(ctx, w, status, "pipeline_hangars.html", &v)
}

func (p page) saveHangars(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	if r.PostForm.Get("source") == "jobs" {
		p.saveJobSources(w, r)
		return
	}
	ctx, user := r.Context(), p.UserID(r.Context())
	kind, id := r.PostForm.Get("owner_kind"), positive(r.PostForm.Get("owner_id"))
	revision := positive(r.PostForm.Get("revision"))
	if id == 0 || revision == 0 || (kind != "character" && kind != "corporation") {
		http.Error(w, "Invalid hangar owner.", http.StatusBadRequest)
		return
	}
	// Read-time authorization remains mandatory. The save also refuses new
	// selections unless the current verified snapshot identifies the site.
	inv, err := p.StockInventory(ctx, user, kind == "corporation", id, map[int64]bool{})
	if err != nil {
		http.Error(w, "Could not verify hangar access.", http.StatusInternalServerError)
		return
	}
	if inv.Unavailable != "" && len(r.PostForm["cell"]) > 0 {
		p.renderHangars(w, r, "Access is unavailable; existing selections were not changed.", http.StatusBadRequest)
		return
	}
	tx, err := p.PGPool().Begin(ctx)
	if err != nil {
		http.Error(w, "Could not save hangar settings.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var owner int64
	if err = tx.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, user).Scan(&owner); err != nil {
		http.Error(w, "Could not save hangar settings.", http.StatusInternalServerError)
		return
	}
	if _, err = tx.Exec(ctx, `INSERT INTO pipeline_queues(user_id) VALUES($1) ON CONFLICT DO NOTHING`, user); err != nil {
		http.Error(w, "Could not save hangar settings.", http.StatusInternalServerError)
		return
	}
	var current int64
	if err = tx.QueryRow(ctx, `SELECT revision FROM pipeline_queues WHERE user_id=$1`, user).Scan(&current); err != nil || current != revision {
		p.renderHangars(w, r, "The queue or sources changed. Review and try again.", http.StatusConflict)
		return
	}
	previous := map[string]bool{}
	rows, err := tx.Query(ctx, `SELECT location_id,division FROM pipeline_hangar_sources WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, user, kind, id)
	if err != nil {
		http.Error(w, "Could not save hangar settings.", http.StatusInternalServerError)
		return
	}
	for rows.Next() {
		var loc int64
		var div int32
		if err = rows.Scan(&loc, &div); err != nil {
			break
		}
		previous[cellValue(loc, div)] = true
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		http.Error(w, "Could not save hangar settings.", http.StatusInternalServerError)
		return
	}
	seen := map[string]bool{}
	for _, cell := range r.PostForm["cell"] {
		loc, _, ok := parseCell(cell, kind == "corporation")
		if !ok || seen[cell] || (!inv.Locations[loc] && !previous[cell]) {
			http.Error(w, "Invalid or unavailable hangar.", http.StatusBadRequest)
			return
		}
		seen[cell] = true
	}
	if _, err = tx.Exec(ctx, `DELETE FROM pipeline_hangar_sources WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, user, kind, id); err != nil {
		http.Error(w, "Could not save hangar settings.", http.StatusInternalServerError)
		return
	}
	for cell := range seen {
		loc, div, _ := parseCell(cell, kind == "corporation")
		if _, err = tx.Exec(ctx, `INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division) VALUES($1,$2,$3,$4,$5)`, user, kind, id, loc, div); err != nil {
			http.Error(w, "Could not save hangar settings.", http.StatusInternalServerError)
			return
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, user); err != nil {
		http.Error(w, "Could not save hangar settings.", http.StatusInternalServerError)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		http.Error(w, "Could not save hangar settings.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, hangarsPath, http.StatusSeeOther)
}

func (p page) saveJobSources(w http.ResponseWriter, r *http.Request) {
	ctx, user := r.Context(), p.UserID(r.Context())
	kind, id, revision := r.PostForm.Get("owner_kind"), positive(r.PostForm.Get("owner_id")), positive(r.PostForm.Get("revision"))
	if id == 0 || revision == 0 || (kind != "character" && kind != "corporation") {
		http.Error(w, "Invalid job source.", http.StatusBadRequest)
		return
	}
	installers, ready, err := p.PipelineJobInstallers(ctx, user, kind == "corporation", id)
	if err != nil {
		http.Error(w, "Could not verify job access.", http.StatusInternalServerError)
		return
	}
	if !ready && len(r.PostForm["installer"]) > 0 {
		p.renderHangars(w, r, "Job access is unavailable; existing selections were not changed.", http.StatusBadRequest)
		return
	}
	allowed := map[int64]bool{}
	availableJobs := map[int64]bool{}
	for _, installer := range installers {
		allowed[installer.ID] = true
		for _, job := range installer.Jobs {
			availableJobs[job.ID] = true
		}
	}
	tx, err := p.PGPool().Begin(ctx)
	if err != nil {
		http.Error(w, "Could not save job sources.", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var owner int64
	if err = tx.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, user).Scan(&owner); err != nil {
		http.Error(w, "Could not save job sources.", http.StatusInternalServerError)
		return
	}
	if _, err = tx.Exec(ctx, `INSERT INTO pipeline_queues(user_id) VALUES($1) ON CONFLICT DO NOTHING`, user); err != nil {
		http.Error(w, "Could not save job sources.", http.StatusInternalServerError)
		return
	}
	var current int64
	if err = tx.QueryRow(ctx, `SELECT revision FROM pipeline_queues WHERE user_id=$1`, user).Scan(&current); err != nil || current != revision {
		p.renderHangars(w, r, "The queue or sources changed. Review and try again.", http.StatusConflict)
		return
	}
	rows, err := tx.Query(ctx, `SELECT installer_id FROM pipeline_job_sources WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, user, kind, id)
	if err != nil {
		http.Error(w, "Could not save job sources.", http.StatusInternalServerError)
		return
	}
	for rows.Next() {
		var previous int64
		if err = rows.Scan(&previous); err != nil {
			break
		}
		allowed[previous] = true
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		http.Error(w, "Could not save job sources.", http.StatusInternalServerError)
		return
	}
	selected := map[int64]bool{}
	for _, raw := range r.PostForm["installer"] {
		installer := positive(raw)
		if installer == 0 || !allowed[installer] || selected[installer] || (kind == "character" && installer != id) {
			http.Error(w, "Invalid or unavailable installer.", http.StatusBadRequest)
			return
		}
		selected[installer] = true
	}
	visibleJobs := map[int64]bool{}
	for _, raw := range r.PostForm["visible_job"] {
		job := positive(raw)
		if job == 0 || !availableJobs[job] || visibleJobs[job] {
			http.Error(w, "Invalid or unavailable job.", http.StatusBadRequest)
			return
		}
		visibleJobs[job] = true
	}
	includedJobs := map[int64]bool{}
	for _, raw := range r.PostForm["included_job"] {
		job := positive(raw)
		if !visibleJobs[job] || includedJobs[job] {
			http.Error(w, "Invalid job selection.", http.StatusBadRequest)
			return
		}
		includedJobs[job] = true
	}
	if _, err = tx.Exec(ctx, `DELETE FROM pipeline_job_sources WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, user, kind, id); err != nil {
		http.Error(w, "Could not save job sources.", http.StatusInternalServerError)
		return
	}
	for installer := range selected {
		if _, err = tx.Exec(ctx, `INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id) VALUES($1,$2,$3,$4)`, user, kind, id, installer); err != nil {
			http.Error(w, "Could not save job sources.", http.StatusInternalServerError)
			return
		}
	}
	for job := range visibleJobs {
		if includedJobs[job] {
			_, err = tx.Exec(ctx, `DELETE FROM pipeline_job_exclusions WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3 AND job_id=$4`, user, kind, id, job)
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO pipeline_job_exclusions(user_id,owner_kind,owner_id,job_id)
				VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, user, kind, id, job)
		}
		if err != nil {
			http.Error(w, "Could not save job sources.", http.StatusInternalServerError)
			return
		}
	}
	if !ready && len(selected) == 0 {
		if _, err = tx.Exec(ctx, `DELETE FROM pipeline_job_exclusions WHERE user_id=$1 AND owner_kind=$2 AND owner_id=$3`, user, kind, id); err != nil {
			http.Error(w, "Could not save job sources.", http.StatusInternalServerError)
			return
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, user); err != nil {
		http.Error(w, "Could not save job sources.", http.StatusInternalServerError)
		return
	}
	if err = tx.Commit(ctx); err != nil {
		http.Error(w, "Could not save job sources.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, hangarsPath, http.StatusSeeOther)
}
