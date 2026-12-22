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
	"time"

	"evesynapse/internal/app/module"
	"evesynapse/internal/logging"
	"evesynapse/internal/pipeline"
)

// hangarsPath is the canonical hangar source settings page. The old pipeline
// path stays a handler for shared links and legacy form posts.
const hangarsPath = "/industry/hangars/"

const legacyHangarsPath = pagePath + "hangars/"

type hangarOwner struct {
	Kind      string
	ID        int64
	Name      string
	Divisions [8]string // division labels (1..7 for corporation hangars)

	// Asset feed and tree.
	Ready         bool
	FetchedAt     time.Time
	FetchedAtText string
	Notice        string
	Unresolved    int
	Nodes         []hangarNode
	Matrix        []hangarMatrixRow

	// Production/job feed and tree.
	JobReady         bool
	JobFetchedAt     time.Time
	JobFetchedAtText string
	JobNotice        string
	Jobs             []hangarNode
}

type hangarNode struct {
	Key      string
	Parent   string
	Label    string
	Detail   string
	Depth    int
	Leaf     bool
	Checked  bool
	Partial  bool
	Dormant  bool
	Disabled bool
}

type hangarMatrixRow struct {
	LocationID   int64
	LocationName string
	Cells        []hangarNode
}

type hangarsView struct {
	module.ShellData
	Revision int64
	Notice   string
	Search   string
	Summary  module.PipelineSupplySummary
	Owners   []hangarOwner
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

func assetBranchKey(location, branch int64) string {
	return fmt.Sprintf("branch:%d:%d", location, branch)
}

func parseAssetBranchKey(raw string) (int64, int64, bool) {
	rest, ok := strings.CutPrefix(raw, "branch:")
	if !ok {
		return 0, 0, false
	}
	loc, branch, ok := strings.Cut(rest, ":")
	if !ok {
		return 0, 0, false
	}
	locationID, branchID := positive(loc), positive(branch)
	if locationID == 0 || branchID == 0 || branchID == locationID {
		return 0, 0, false
	}
	return locationID, branchID, true
}

func jobOwnerKey(ownerID int64) string { return fmt.Sprintf("owner:%d", ownerID) }
func jobInstallerKey(id int64) string  { return fmt.Sprintf("installer:%d", id) }
func jobOutputKey(installer, facility, output int64) string {
	return fmt.Sprintf("output:%d:%d:%d", installer, facility, output)
}
func jobLeafKey(id int64) string { return fmt.Sprintf("job:%d", id) }

func parseSingleIDKey(raw, prefix string) (int64, bool) {
	rest, ok := strings.CutPrefix(raw, prefix)
	if !ok || rest == "" || strings.Contains(rest, ":") {
		return 0, false
	}
	id := positive(rest)
	if id == 0 || strconv.FormatInt(id, 10) != rest {
		return 0, false
	}
	return id, true
}

func parseJobOutputKey(raw string) (int64, int64, int64, bool) {
	rest, ok := strings.CutPrefix(raw, "output:")
	if !ok {
		return 0, 0, 0, false
	}
	parts := strings.Split(rest, ":")
	if len(parts) != 3 {
		return 0, 0, 0, false
	}
	var vals [3]int64
	for i, part := range parts {
		if part == "" {
			return 0, 0, 0, false
		}
		if part == "0" {
			vals[i] = 0
			continue
		}
		id := positive(part)
		if id == 0 || strconv.FormatInt(id, 10) != part {
			return 0, 0, 0, false
		}
		vals[i] = id
	}
	if vals[0] == 0 && vals[1] == 0 && vals[2] == 0 {
		return 0, 0, 0, false
	}
	return vals[0], vals[1], vals[2], true
}

func sourceJobRuleScore(rule pipeline.SourceJobRule) int {
	level := 0
	if rule.InstallerID > 0 {
		level = 1
	}
	if rule.FacilityID > 0 || rule.OutputID > 0 {
		level = 2
	}
	score := level * 100
	if rule.InstallerID > 0 {
		score++
	}
	if rule.FacilityID > 0 {
		score += 2
	}
	if rule.OutputID > 0 {
		score += 4
	}
	return score
}

// sourceJobRuleEffective resolves the most specific matching production rule
// using the same wildcard and specificity ordering as the selected-jobs
// integrator: owner (0,0,0) < installer < facility/output.
func sourceJobRuleEffective(rules []pipeline.SourceJobRule, installerID, facilityID, outputID int64) (bool, bool) {
	bestScore := -1
	included := false
	found := false
	for _, rule := range rules {
		if rule.InstallerID != 0 && rule.InstallerID != installerID {
			continue
		}
		if rule.FacilityID != 0 && rule.FacilityID != facilityID {
			continue
		}
		if rule.OutputID != 0 && rule.OutputID != outputID {
			continue
		}
		score := sourceJobRuleScore(rule)
		if !found || score > bestScore {
			bestScore, included, found = score, rule.Included, true
		}
	}
	return included, found
}

type sourceRuleChoice int

const (
	sourceRuleNone sourceRuleChoice = iota
	sourceRuleInclude
	sourceRuleExclude
)

// canonicalRuleChoice persists only the difference between a node's effective
// checked state and its immediate parent's effective checked state. A checked
// node under an unchecked parent needs an include rule; an unchecked node
// under a checked parent needs an exclusion; inherited states need no rule.
// Explicit exclusions that are already saved (including legacy and dormant
// ones) survive while the node remains unchecked.
func canonicalRuleChoice(checked, parentChecked, savedInclude, savedExclude, feed bool) sourceRuleChoice {
	if !feed {
		if checked {
			return sourceRuleInclude
		}
		if savedExclude {
			return sourceRuleExclude
		}
		return sourceRuleNone
	}
	if checked {
		if parentChecked {
			return sourceRuleNone
		}
		return sourceRuleInclude
	}
	if parentChecked {
		return sourceRuleExclude
	}
	if savedExclude {
		return sourceRuleExclude
	}
	return sourceRuleNone
}

type jobRuleTuple struct {
	installerID int64
	facilityID  int64
	outputID    int64
}

func (t jobRuleTuple) rule(included bool) pipeline.SourceJobRule {
	return pipeline.SourceJobRule{InstallerID: t.installerID, FacilityID: t.facilityID, OutputID: t.outputID, Included: included}
}

func sourceJobRuleTuple(rule pipeline.SourceJobRule) jobRuleTuple {
	return jobRuleTuple{installerID: rule.InstallerID, facilityID: rule.FacilityID, outputID: rule.OutputID}
}

func visibleJobRuleTuple(raw string) (jobRuleTuple, bool) {
	switch {
	case strings.HasPrefix(raw, "owner:"):
		return jobRuleTuple{}, true
	case strings.HasPrefix(raw, "installer:"):
		inst, ok := parseSingleIDKey(raw, "installer:")
		if !ok {
			return jobRuleTuple{}, false
		}
		return jobRuleTuple{installerID: inst}, true
	case strings.HasPrefix(raw, "output:"):
		inst, facility, output, ok := parseJobOutputKey(raw)
		if !ok {
			return jobRuleTuple{}, false
		}
		return jobRuleTuple{installerID: inst, facilityID: facility, outputID: output}, true
	}
	return jobRuleTuple{}, false
}

func jobRuleNodeKey(ownerID int64, rule pipeline.SourceJobRule) string {
	if rule.InstallerID == 0 && rule.FacilityID == 0 && rule.OutputID == 0 {
		return jobOwnerKey(ownerID)
	}
	if rule.InstallerID > 0 && rule.FacilityID == 0 && rule.OutputID == 0 {
		return jobInstallerKey(rule.InstallerID)
	}
	return jobOutputKey(rule.InstallerID, rule.FacilityID, rule.OutputID)
}

func hangarTimeText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

func hangarCountUnitsText(n int64, singular, plural string) string {
	if n <= 0 {
		return plural + " unavailable"
	}
	if n == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %s", n, plural)
}

// hangarJobUnitsDetail describes the total output quantity. Quantity is
// already total (runs x output per run); never render it as a multiplication.
func hangarJobUnitsDetail(runs, quantity int64) string {
	return hangarCountUnitsText(runs, "run", "runs") + " · " + hangarCountUnitsText(quantity, "unit", "units")
}

func hangarJobLeafDetail(status string, jobID, runs, quantity int64, endDate time.Time) string {
	status = strings.TrimSpace(status)
	if status == "" {
		status = "unknown"
	}
	parts := []string{status}
	if jobID > 0 {
		parts = append(parts, fmt.Sprintf("#%d", jobID))
	}
	parts = append(parts, hangarJobUnitsDetail(runs, quantity))
	if !endDate.IsZero() {
		parts = append(parts, "ends "+hangarTimeText(endDate))
	}
	return strings.Join(parts, " · ")
}

func hangarOutputGroupDetail(label, facility string, jobs int) string {
	label, facility = strings.TrimSpace(label), strings.TrimSpace(facility)
	var parts []string
	if facility != "" && facility != label {
		parts = append(parts, facility)
	}
	if jobs > 0 {
		if jobs == 1 {
			parts = append(parts, "1 job")
		} else {
			parts = append(parts, fmt.Sprintf("%d jobs", jobs))
		}
	}
	return strings.Join(parts, " · ")
}

// pipelineJobFeedSource is the owner-level job feed metadata form exposed by
// the application when available; the handler falls back to
// PipelineJobInstallers for builders without it.
type pipelineJobFeedSource interface {
	PipelineJobFeed(ctx context.Context, userID int64, corporate bool, ownerID int64) ([]module.PipelineInstaller, time.Time, string, bool, error)
}

func (p page) pipelineJobFeedFor(ctx context.Context, userID int64, corporate bool, ownerID int64) ([]module.PipelineInstaller, time.Time, string, bool, error) {
	if feed, ok := p.Deps.(pipelineJobFeedSource); ok {
		return feed.PipelineJobFeed(ctx, userID, corporate, ownerID)
	}
	installers, ready, err := p.PipelineJobInstallers(ctx, userID, corporate, ownerID)
	return installers, time.Time{}, "", ready, err
}

func (p page) showHangars(w http.ResponseWriter, r *http.Request) {
	p.renderHangars(w, r, "", http.StatusOK)
}

func (p page) renderHangars(w http.ResponseWriter, r *http.Request, notice string, status int) {
	ctx, user := r.Context(), p.UserID(r.Context())
	revision, _, err := p.store.List(ctx, user)
	if err != nil {
		logging.Errorf("pipeline hangars: queue snapshot: %v", err)
		http.Error(w, "Could not load hangar settings.", http.StatusInternalServerError)
		return
	}
	chars, err := p.DB().ListCharactersByUser(ctx, user)
	if err != nil {
		logging.Errorf("pipeline hangars: characters: %v", err)
		http.Error(w, "Could not load hangar settings.", http.StatusInternalServerError)
		return
	}
	corps, err := p.DB().ListWorkingCharacterCorporationsByUser(ctx, user)
	if err != nil {
		logging.Errorf("pipeline hangars: corporations: %v", err)
		http.Error(w, "Could not load hangar settings.", http.StatusInternalServerError)
		return
	}
	savedOwners := map[hangarOwnerKey]bool{}
	rows, err := p.PGPool().Query(ctx, `SELECT DISTINCT owner_kind,owner_id FROM (
		SELECT owner_kind,owner_id FROM pipeline_hangar_sources WHERE user_id=$1
		UNION SELECT owner_kind,owner_id FROM pipeline_asset_branches WHERE user_id=$1
		UNION SELECT owner_kind,owner_id FROM pipeline_job_sources WHERE user_id=$1
		UNION SELECT owner_kind,owner_id FROM pipeline_job_rules WHERE user_id=$1
		UNION SELECT owner_kind,owner_id FROM pipeline_job_inclusions WHERE user_id=$1
		UNION SELECT owner_kind,owner_id FROM pipeline_job_exclusions WHERE user_id=$1
	) AS sources WHERE owner_id > 0 AND owner_kind IN ('character','corporation')`, user)
	if err != nil {
		logging.Errorf("pipeline hangars: saved owners: %v", err)
		http.Error(w, "Could not load hangar settings.", http.StatusInternalServerError)
		return
	}
	for rows.Next() {
		var key hangarOwnerKey
		if err = rows.Scan(&key.kind, &key.id); err != nil {
			break
		}
		savedOwners[key] = true
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		logging.Errorf("pipeline hangars: saved owners: %v", err)
		http.Error(w, "Could not load hangar settings.", http.StatusInternalServerError)
		return
	}

	var keys []hangarOwnerKey
	names := map[hangarOwnerKey]string{}
	addOwner := func(key hangarOwnerKey, name string) {
		if key.id <= 0 || key.kind == "" {
			return
		}
		if _, ok := names[key]; ok {
			return
		}
		keys = append(keys, key)
		names[key] = name
	}
	for _, ch := range chars {
		addOwner(hangarOwnerKey{"character", ch.CharacterID}, ch.Name)
	}
	for _, corp := range corps {
		key := hangarOwnerKey{"corporation", corp.CorporationID}
		name := p.CorpDisplayName(ctx, key.id)
		if name == "" {
			name = fmt.Sprintf("Corporation #%d", key.id)
		}
		addOwner(key, name)
	}
	for key := range savedOwners {
		if _, ok := names[key]; ok {
			continue
		}
		name := p.CorpDisplayName(ctx, key.id)
		if key.kind == "character" || name == "" {
			name = fmt.Sprintf("%s #%d", key.kind, key.id)
		}
		addOwner(key, name)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}
		if names[keys[i]] != names[keys[j]] {
			return names[keys[i]] < names[keys[j]]
		}
		return keys[i].id < keys[j].id
	})

	summary, err := p.PipelineSupplySummary(ctx, user)
	if err != nil {
		logging.Errorf("pipeline hangars: supply summary: %v", err)
		http.Error(w, "Could not load selected supply summary.", http.StatusInternalServerError)
		return
	}
	v := hangarsView{
		ShellData: p.PageShell(ctx),
		Revision:  revision,
		Notice:    notice,
		Search:    strings.TrimSpace(r.URL.Query().Get("q")),
		Summary:   summary,
	}
	for _, key := range keys {
		rules, err := p.store.LoadSourceRules(ctx, user, key.kind, key.id)
		if errors.Is(err, pipeline.ErrNotFound) {
			rules = pipeline.SourceRules{}
		} else if err != nil {
			logging.Errorf("pipeline hangars: load source rules: %v", err)
			http.Error(w, "Could not load hangar settings.", http.StatusInternalServerError)
			return
		}
		corporate := key.kind == "corporation"
		opts, err := p.PipelineAssetOptions(ctx, user, corporate, key.id)
		if err != nil {
			logging.Errorf("pipeline hangars: asset options: %v", err)
			http.Error(w, "Could not load hangar settings.", http.StatusInternalServerError)
			return
		}
		installers, jobFetchedAt, jobNotice, jobsReady, err := p.pipelineJobFeedFor(ctx, user, corporate, key.id)
		if err != nil {
			logging.Errorf("pipeline hangars: job installers: %v", err)
			http.Error(w, "Could not load job sources.", http.StatusInternalServerError)
			return
		}
		v.Owners = append(v.Owners, p.hangarOwnerView(ctx, key, names[key], corporate, rules, opts, installers, jobFetchedAt, jobNotice, jobsReady))
	}
	p.Render(ctx, w, status, "pipeline_hangars.html", &v)
}

type hangarDraft struct {
	key       string
	parent    string
	label     string
	detail    string
	order     int
	rule      bool
	effective bool
	dormant   bool
	disabled  bool
	children  []*hangarDraft
	checked   bool
	partial   bool
}

func draftsHaveCycle(d *hangarDraft, parent *hangarDraft, drafts map[string]*hangarDraft) bool {
	seen := map[string]bool{d.key: true}
	for cur := parent; cur != nil; {
		if seen[cur.key] {
			return true
		}
		seen[cur.key] = true
		if cur.parent == "" {
			break
		}
		next, ok := drafts[cur.parent]
		if !ok {
			break
		}
		cur = next
	}
	return false
}

func finalizeHangarDrafts(drafts map[string]*hangarDraft) ([]hangarNode, map[string]hangarNode) {
	var roots []*hangarDraft
	for _, d := range drafts {
		d.children = nil
	}
	keys := make([]string, 0, len(drafts))
	for key := range drafts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		d := drafts[key]
		if d.parent == "" || d.parent == d.key {
			d.parent = ""
			roots = append(roots, d)
			continue
		}
		parent, ok := drafts[d.parent]
		if !ok || draftsHaveCycle(d, parent, drafts) {
			d.parent = ""
			roots = append(roots, d)
			continue
		}
		parent.children = append(parent.children, d)
	}
	sortDrafts := func(list []*hangarDraft) {
		sort.Slice(list, func(i, j int) bool {
			if list[i].order != list[j].order {
				return list[i].order < list[j].order
			}
			return list[i].key < list[j].key
		})
	}
	sortDrafts(roots)
	for _, d := range drafts {
		sortDrafts(d.children)
	}
	var finalize func(*hangarDraft) bool
	finalize = func(d *hangarDraft) bool {
		childAny := false
		for _, child := range d.children {
			if finalize(child) {
				childAny = true
			}
		}
		d.checked = d.effective
		d.partial = len(d.children) > 0 && !d.checked && childAny
		return d.checked || childAny
	}
	for _, root := range roots {
		finalize(root)
	}
	nodes := make([]hangarNode, 0, len(drafts))
	byKey := make(map[string]hangarNode, len(drafts))
	var emit func(*hangarDraft, int)
	emit = func(d *hangarDraft, depth int) {
		node := hangarNode{
			Key: d.key, Parent: d.parent, Label: d.label, Detail: d.detail, Depth: depth,
			Leaf: len(d.children) == 0, Checked: d.checked, Partial: d.partial,
			Dormant: d.dormant, Disabled: d.disabled,
		}
		nodes = append(nodes, node)
		byKey[node.Key] = node
		for _, child := range d.children {
			emit(child, depth+1)
		}
	}
	for _, root := range roots {
		emit(root, 0)
	}
	return nodes, byKey
}

func (p page) placeDisplayName(ctx context.Context, locationID int64, fallback string) string {
	if name := strings.TrimSpace(fallback); name != "" {
		return name
	}
	if name, ok := p.CachedPlaceName(ctx, locationID); ok && strings.TrimSpace(name) != "" {
		return name
	}
	return fmt.Sprintf("Location #%d", locationID)
}

func (p page) hangarOwnerView(ctx context.Context, key hangarOwnerKey, name string, corporate bool, rules pipeline.SourceRules, opts module.PipelineAssetOptions, installers []module.PipelineInstaller, jobFetchedAt time.Time, jobNotice string, jobsReady bool) hangarOwner {
	o := hangarOwner{Kind: key.kind, ID: key.id, Name: name, JobReady: jobsReady}
	o.Ready = opts.Ready
	o.FetchedAt = opts.FetchedAt
	o.FetchedAtText = hangarTimeText(opts.FetchedAt)
	o.Notice = strings.TrimSpace(opts.Notice)
	o.Unresolved = opts.Unresolved
	if !o.Ready && o.Notice == "" {
		o.Notice = "Asset access or a verified snapshot is unavailable. Existing selections are retained until you clear them."
	}

	feedCells := map[string]bool{}
	feedBranches := map[string]module.PipelineAssetBranch{}
	byCell := map[string][]module.PipelineAssetBranch{}
	feedLocations := map[int64]bool{}
	locName := map[int64]string{}
	rootName := map[string]string{}
	if opts.Ready {
		for _, branch := range opts.Branches {
			if branch.LocationID <= 0 {
				continue
			}
			division := branch.Division
			if corporate {
				if division < 1 || division > 7 {
					continue
				}
			} else if division != 0 {
				continue
			}
			feedLocations[branch.LocationID] = true
			if locName[branch.LocationID] == "" && branch.LocationName != "" {
				locName[branch.LocationID] = branch.LocationName
			}
			cellKey := cellValue(branch.LocationID, division)
			if branch.BranchID == 0 && branch.Name != "" {
				rootName[cellKey] = branch.Name
				if corporate && division >= 1 && division <= 7 {
					o.Divisions[division] = strings.TrimSpace(branch.Name)
				}
			}
			if corporate {
				for d := int32(1); d <= 7; d++ {
					feedCells[cellValue(branch.LocationID, d)] = true
				}
			} else {
				feedCells[cellValue(branch.LocationID, 0)] = true
			}
			if branch.BranchID > 0 && branch.BranchID != branch.LocationID {
				branchKey := assetBranchKey(branch.LocationID, branch.BranchID)
				if _, exists := feedBranches[branchKey]; !exists {
					feedBranches[branchKey] = branch
					byCell[cellKey] = append(byCell[cellKey], branch)
				}
			}
		}
	}
	savedCells := map[string]pipeline.SourceCell{}
	for _, cell := range rules.Cells {
		savedCells[cellValue(cell.LocationID, cell.Division)] = cell
	}
	savedBranches := map[string]pipeline.SourceBranch{}
	for _, branch := range rules.Branches {
		savedBranches[assetBranchKey(branch.LocationID, branch.BranchID)] = branch
	}
	locations := map[int64]bool{}
	for loc := range feedLocations {
		locations[loc] = true
	}
	for _, cell := range rules.Cells {
		locations[cell.LocationID] = true
	}
	for _, branch := range rules.Branches {
		locations[branch.LocationID] = true
	}
	var locationIDs []int64
	displayNames := map[int64]string{}
	for loc := range locations {
		if loc <= 0 {
			continue
		}
		locationIDs = append(locationIDs, loc)
		displayNames[loc] = p.placeDisplayName(ctx, loc, locName[loc])
	}
	sort.Slice(locationIDs, func(i, j int) bool {
		a, b := locationIDs[i], locationIDs[j]
		if displayNames[a] != displayNames[b] {
			return displayNames[a] < displayNames[b]
		}
		return a < b
	})

	assetDrafts := map[string]*hangarDraft{}
	order := 0
	for _, loc := range locationIDs {
		divisions := []int32{0}
		if corporate {
			divisions = []int32{1, 2, 3, 4, 5, 6, 7}
		}
		for _, division := range divisions {
			cellKey := cellValue(loc, division)
			branches := byCell[cellKey]
			_, savedCell := savedCells[cellKey]
			feedCell := feedCells[cellKey]
			if !feedCell && !savedCell && len(branches) == 0 {
				continue
			}
			detail := strings.TrimSpace(rootName[cellKey])
			if detail == "" {
				detail = "Hangar"
				if corporate {
					detail = fmt.Sprintf("Division %d", division)
				}
			}
			cellDraft := &hangarDraft{
				key: cellKey, parent: "", label: displayNames[loc], detail: detail,
				order: order, rule: savedCell, effective: savedCell,
				dormant: !feedCell && (savedCell || len(branches) > 0),
			}
			order++
			assetDrafts[cellKey] = cellDraft

			// Build the feed branch tree under this cell. BranchID is an
			// asset item ID; ParentID == 0 means hanging directly in the cell.
			byBranchID := map[int64]module.PipelineAssetBranch{}
			for _, branch := range branches {
				if _, ok := byBranchID[branch.BranchID]; ok {
					continue
				}
				byBranchID[branch.BranchID] = branch
			}
			childrenByParent := map[int64][]module.PipelineAssetBranch{}
			for _, branch := range byBranchID {
				parentID := branch.ParentID
				if parentID == branch.BranchID {
					parentID = 0
				}
				if parentID != 0 {
					if _, ok := byBranchID[parentID]; !ok {
						parentID = 0
					}
				}
				childrenByParent[parentID] = append(childrenByParent[parentID], branch)
			}
			sortBranchList := func(list []module.PipelineAssetBranch) {
				sort.Slice(list, func(i, j int) bool {
					if list[i].Name != list[j].Name {
						return list[i].Name < list[j].Name
					}
					return list[i].BranchID < list[j].BranchID
				})
			}
			sortBranchList(childrenByParent[0])
			var addBranch func(parentKey string, parentEff bool, branch module.PipelineAssetBranch, visited map[int64]bool, childOrder int)
			addBranch = func(parentKey string, parentEff bool, branch module.PipelineAssetBranch, visited map[int64]bool, childOrder int) {
				if visited[branch.BranchID] {
					return
				}
				visited[branch.BranchID] = true
				branchKey := assetBranchKey(loc, branch.BranchID)
				if _, exists := assetDrafts[branchKey]; exists {
					return
				}
				rule, hasRule := savedBranches[branchKey]
				eff := parentEff
				if hasRule {
					eff = rule.Included
				}
				label := strings.TrimSpace(branch.Name)
				if label == "" {
					label = fmt.Sprintf("Container #%d", branch.BranchID)
				}
				detail := "Empty"
				if branch.Quantity > 0 {
					detail = fmt.Sprintf("Quantity %d", branch.Quantity)
				}
				assetDrafts[branchKey] = &hangarDraft{
					key: branchKey, parent: parentKey, label: label, detail: detail,
					order: childOrder, rule: hasRule && rule.Included, effective: eff,
				}
				children := childrenByParent[branch.BranchID]
				children = append([]module.PipelineAssetBranch(nil), children...)
				sortBranchList(children)
				for i, child := range children {
					addBranch(branchKey, eff, child, visited, i)
				}
			}
			visited := map[int64]bool{}
			for i, branch := range childrenByParent[0] {
				addBranch(cellKey, savedCell, branch, visited, i)
			}
		}
	}

	// Dormant saved branch rules are visible and clearable even when the
	// current feed is empty or unavailable.
	dormantOrder := order + 1_000_000
	for _, branch := range rules.Branches {
		branchKey := assetBranchKey(branch.LocationID, branch.BranchID)
		if _, ok := feedBranches[branchKey]; ok {
			continue
		}
		if _, ok := assetDrafts[branchKey]; ok {
			continue
		}
		loc := branch.LocationID
		if loc <= 0 {
			continue
		}
		if _, ok := displayNames[loc]; !ok {
			locationIDs = append(locationIDs, loc)
			displayNames[loc] = p.placeDisplayName(ctx, loc, "")
		}
		division := int32(0)
		if corporate {
			division = 1
			for d := int32(1); d <= 7; d++ {
				if _, ok := savedCells[cellValue(loc, d)]; ok {
					division = d
					break
				}
			}
		}
		cellKey := cellValue(loc, division)
		if _, ok := assetDrafts[cellKey]; !ok {
			_, savedCell := savedCells[cellKey]
			detail := strings.TrimSpace(rootName[cellKey])
			if detail == "" {
				detail = "Hangar"
				if corporate {
					detail = fmt.Sprintf("Division %d", division)
				}
			}
			assetDrafts[cellKey] = &hangarDraft{
				key: cellKey, parent: "", label: displayNames[loc], detail: detail,
				order: dormantOrder, rule: savedCell, effective: savedCell, dormant: true,
			}
			dormantOrder++
		}
		assetDrafts[branchKey] = &hangarDraft{
			key: branchKey, parent: cellKey, label: fmt.Sprintf("Container #%d", branch.BranchID),
			detail: "Saved rule (not in current feed)", order: dormantOrder,
			rule: branch.Included, effective: branch.Included, dormant: true,
		}
		dormantOrder++
	}

	nodes, nodeByKey := finalizeHangarDrafts(assetDrafts)
	o.Nodes = nodes
	sort.Slice(locationIDs, func(i, j int) bool {
		a, b := locationIDs[i], locationIDs[j]
		if displayNames[a] != displayNames[b] {
			return displayNames[a] < displayNames[b]
		}
		return a < b
	})

	// Corporation location x division matrix. Every division 1..7 is shown
	// for each known location; cells with no feed or saved rule are disabled.
	if corporate {
		for _, loc := range locationIDs {
			if loc <= 0 {
				continue
			}
			row := hangarMatrixRow{LocationID: loc, LocationName: displayNames[loc]}
			for d := int32(1); d <= 7; d++ {
				cellKey := cellValue(loc, d)
				if node, ok := nodeByKey[cellKey]; ok {
					row.Cells = append(row.Cells, node)
					continue
				}
				_, savedCell := savedCells[cellKey]
				row.Cells = append(row.Cells, hangarNode{
					Key: cellKey, Label: displayNames[loc], Detail: fmt.Sprintf("Division %d", d),
					Leaf: true, Checked: savedCell, Disabled: !feedCells[cellKey] && !savedCell,
					Dormant: !feedLocations[loc], Depth: 0,
					Parent: "",
				})
			}
			o.Matrix = append(o.Matrix, row)
		}
	}

	// ---- production tree ----
	o.JobFetchedAt, o.JobNotice = hangarJobFeedInfo(installers, jobFetchedAt, jobNotice, jobsReady)
	o.JobFetchedAtText = hangarTimeText(o.JobFetchedAt)

	insts := append([]module.PipelineInstaller(nil), installers...)
	sort.Slice(insts, func(i, j int) bool {
		if insts[i].Name != insts[j].Name {
			return insts[i].Name < insts[j].Name
		}
		return insts[i].ID < insts[j].ID
	})
	feedInstallerKeys := map[string]bool{}
	feedOutputKeys := map[string]bool{}
	feedJobKeys := map[string]bool{}
	outputJobs := map[string][]module.PipelineJobOption{}
	outputLabel := map[string]string{}
	outputDetail := map[string]string{}
	installerJobs := map[int64][]module.PipelineJobOption{}
	for _, installer := range insts {
		if installer.ID <= 0 {
			continue
		}
		ik := jobInstallerKey(installer.ID)
		feedInstallerKeys[ik] = true
		jobs := append([]module.PipelineJobOption(nil), installer.Jobs...)
		sort.Slice(jobs, func(i, j int) bool {
			if jobs[i].ProductName != jobs[j].ProductName {
				return jobs[i].ProductName < jobs[j].ProductName
			}
			return jobs[i].ID < jobs[j].ID
		})
		installerJobs[installer.ID] = jobs
		for _, job := range jobs {
			if job.ID <= 0 {
				continue
			}
			jk := jobLeafKey(job.ID)
			feedJobKeys[jk] = true
			ok := jobOutputKey(installer.ID, job.FacilityID, job.OutputID)
			feedOutputKeys[ok] = true
			outputJobs[ok] = append(outputJobs[ok], job)
			if _, exists := outputLabel[ok]; !exists {
				output := strings.TrimSpace(job.OutputName)
				product := strings.TrimSpace(job.ProductName)
				facility := strings.TrimSpace(job.FacilityName)
				if output == "" {
					output = product
				}
				if output == "" {
					if job.OutputID > 0 {
						output = fmt.Sprintf("Output #%d", job.OutputID)
					} else {
						output = "Output"
					}
				}
				if facility == "" {
					facility = fmt.Sprintf("Facility #%d", job.FacilityID)
				}
				outputLabel[ok] = output
				outputDetail[ok] = facility
			}
		}
	}
	savedRules := map[string]pipeline.SourceJobRule{}
	for _, rule := range rules.Jobs {
		savedRules[jobRuleNodeKey(key.id, rule)] = rule
	}
	savedJobState := map[int64]bool{}
	for _, jobID := range rules.IncludedJobs {
		savedJobState[jobID] = true
	}
	for _, jobID := range rules.ExcludedJobs {
		savedJobState[jobID] = false
	}

	ownerKey := jobOwnerKey(key.id)
	ownerEff, _ := sourceJobRuleEffective(rules.Jobs, 0, 0, 0)
	hasJobTree := jobsReady || len(insts) > 0 || len(rules.Jobs) > 0 || len(rules.IncludedJobs) > 0 || len(rules.ExcludedJobs) > 0
	jobDrafts := map[string]*hangarDraft{}
	ensureOwnerDraft := func() *hangarDraft {
		if d, ok := jobDrafts[ownerKey]; ok {
			return d
		}
		d := &hangarDraft{
			key: ownerKey, parent: "", label: name, detail: "All production",
			order: 0, rule: ownerEff, effective: ownerEff,
			dormant: !jobsReady,
		}
		jobDrafts[ownerKey] = d
		return d
	}
	if hasJobTree {
		ensureOwnerDraft()
	}
	ensureInstallerDraft := func(installerID int64, installerName string) *hangarDraft {
		ensureOwnerDraft()
		ik := jobInstallerKey(installerID)
		if d, ok := jobDrafts[ik]; ok {
			return d
		}
		eff, _ := sourceJobRuleEffective(rules.Jobs, installerID, 0, 0)
		d := &hangarDraft{
			key: ik, parent: ownerKey, label: installerName, detail: "",
			order: 1, rule: eff, effective: eff,
			dormant: !feedInstallerKeys[ik],
		}
		jobDrafts[ik] = d
		return d
	}
	for instOrder, installer := range insts {
		if installer.ID <= 0 {
			continue
		}
		installerName := strings.TrimSpace(installer.Name)
		if installerName == "" {
			installerName = fmt.Sprintf("Pilot #%d", installer.ID)
		}
		instDraft := ensureInstallerDraft(installer.ID, installerName)
		instDraft.order = instOrder
		instDraft.dormant = false
		// Build output groups in deterministic order.
		var outputKeys []string
		for _, job := range installerJobs[installer.ID] {
			if job.ID <= 0 {
				continue
			}
			ok := jobOutputKey(installer.ID, job.FacilityID, job.OutputID)
			if !containsString(outputKeys, ok) {
				outputKeys = append(outputKeys, ok)
			}
		}
		sort.Slice(outputKeys, func(i, j int) bool {
			li, lj := outputLabel[outputKeys[i]], outputLabel[outputKeys[j]]
			if li != lj {
				return li < lj
			}
			return outputKeys[i] < outputKeys[j]
		})
		for outOrder, ok := range outputKeys {
			_, facilityID, outputID, _ := parseJobOutputKey(ok)
			eff, hasRule := sourceJobRuleEffective(rules.Jobs, installer.ID, facilityID, outputID)
			if !hasRule {
				eff = instDraft.effective
			}
			detail := hangarOutputGroupDetail(outputLabel[ok], outputDetail[ok], len(outputJobs[ok]))
			jobDrafts[ok] = &hangarDraft{
				key: ok, parent: instDraft.key, label: outputLabel[ok], detail: detail,
				order: outOrder, rule: hasRule && eff, effective: eff,
			}
			jobs := append([]module.PipelineJobOption(nil), outputJobs[ok]...)
			sort.Slice(jobs, func(i, j int) bool { return jobs[i].ID < jobs[j].ID })
			for jobOrder, job := range jobs {
				jk := jobLeafKey(job.ID)
				if _, exists := jobDrafts[jk]; exists {
					continue
				}
				product := strings.TrimSpace(job.ProductName)
				if product == "" {
					product = strings.TrimSpace(job.OutputName)
				}
				if product == "" {
					if job.ProductID > 0 {
						product = fmt.Sprintf("Type #%d", job.ProductID)
					} else {
						product = fmt.Sprintf("Job #%d", job.ID)
					}
				}
				leafEff := eff
				if state, ok := savedJobState[job.ID]; ok {
					leafEff = state
				}
				jobDrafts[jk] = &hangarDraft{
					key: jk, parent: ok, label: product,
					detail: hangarJobLeafDetail(job.Status, job.ID, job.Runs, job.Quantity, job.EndDate),
					order:  jobOrder, effective: leafEff,
				}
			}
		}
	}

	// Dormant saved production rules and one-off job selections.
	for _, rule := range rules.Jobs {
		nodeKey := jobRuleNodeKey(key.id, rule)
		if _, ok := jobDrafts[nodeKey]; ok {
			continue
		}
		if nodeKey == ownerKey {
			ensureOwnerDraft()
			continue
		}
		if strings.HasPrefix(nodeKey, "installer:") && feedInstallerKeys[nodeKey] {
			continue
		}
		if strings.HasPrefix(nodeKey, "output:") && feedOutputKeys[nodeKey] {
			continue
		}
		if strings.HasPrefix(nodeKey, "installer:") {
			id, _ := parseSingleIDKey(nodeKey, "installer:")
			ensureOwnerDraft()
			jobDrafts[nodeKey] = &hangarDraft{
				key: nodeKey, parent: ownerKey, label: fmt.Sprintf("Pilot #%d", id),
				detail: "Saved rule (not in current feed)", order: 1000 + int(id%100000),
				rule: rule.Included, effective: rule.Included, dormant: true,
			}
			continue
		}
		if inst, facility, output, ok := parseJobOutputKey(nodeKey); ok {
			parent := ownerKey
			if inst > 0 {
				ik := jobInstallerKey(inst)
				ensureInstallerDraft(inst, fmt.Sprintf("Pilot #%d", inst))
				if d, exists := jobDrafts[ik]; exists {
					d.dormant = !feedInstallerKeys[ik]
					parent = ik
				}
			}
			_ = facility
			_ = output
			jobDrafts[nodeKey] = &hangarDraft{
				key: nodeKey, parent: parent,
				label:  fmt.Sprintf("Facility #%d / Output #%d", facility, output),
				detail: "Saved rule (not in current feed)", order: 2000,
				rule: rule.Included, effective: rule.Included, dormant: true,
			}
		}
	}
	var dormantJobIDs []int64
	for jobID := range savedJobState {
		if !feedJobKeys[jobLeafKey(jobID)] {
			dormantJobIDs = append(dormantJobIDs, jobID)
		}
	}
	sort.Slice(dormantJobIDs, func(i, j int) bool { return dormantJobIDs[i] < dormantJobIDs[j] })
	for i, jobID := range dormantJobIDs {
		jk := jobLeafKey(jobID)
		if _, ok := jobDrafts[jk]; ok {
			continue
		}
		ensureOwnerDraft()
		state := savedJobState[jobID]
		jobDrafts[jk] = &hangarDraft{
			key: jk, parent: ownerKey, label: fmt.Sprintf("Job #%d", jobID),
			detail: "Saved job rule (not in current feed)", order: 3000 + i,
			effective: state, dormant: true,
		}
	}
	if len(jobDrafts) > 0 {
		ensureOwnerDraft()
	}
	jobNodes, _ := finalizeHangarDrafts(jobDrafts)
	o.Jobs = jobNodes
	return o
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func hangarJobFeedInfo(installers []module.PipelineInstaller, fetchedAt time.Time, notice string, ready bool) (time.Time, string) {
	var oldest time.Time
	if !fetchedAt.IsZero() {
		oldest = fetchedAt
	}
	var notices []string
	seenNotice := map[string]bool{}
	if notice = strings.TrimSpace(notice); notice != "" {
		seenNotice[notice] = true
		notices = append(notices, notice)
	}
	for _, installer := range installers {
		if !installer.FetchedAt.IsZero() && (oldest.IsZero() || installer.FetchedAt.Before(oldest)) {
			oldest = installer.FetchedAt
		}
		if text := strings.TrimSpace(installer.Notice); text != "" && !seenNotice[text] {
			seenNotice[text] = true
			notices = append(notices, text)
		}
	}
	if !ready {
		fallback := "Job access or a verified snapshot is unavailable. Existing selections are retained until you clear them."
		if len(notices) == 0 || !strings.Contains(strings.Join(notices, " "), "Existing selections are retained") {
			notices = append(notices, fallback)
		}
	}
	return oldest, strings.Join(notices, " · ")
}

// ---- saving ----

const hangarBatchAction = "batch"

type hangarSelectionError struct {
	text   string
	notice bool
}

func (e *hangarSelectionError) Error() string { return e.text }

func hangarSelectionBadRequest(text string) *hangarSelectionError {
	return &hangarSelectionError{text: text}
}

func hangarSelectionUnavailable(text string) *hangarSelectionError {
	return &hangarSelectionError{text: text, notice: true}
}

func (p page) writeHangarSelectionError(w http.ResponseWriter, r *http.Request, err *hangarSelectionError) {
	if err.notice {
		p.renderHangars(w, r, err.text, http.StatusBadRequest)
		return
	}
	http.Error(w, err.text, http.StatusBadRequest)
}

func (p page) saveHangars(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form.", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(r.PostForm.Get("action")) == hangarBatchAction {
		p.saveHangarsBatch(w, r)
		return
	}
	ctx, user := r.Context(), p.UserID(r.Context())
	kind := r.PostForm.Get("owner_kind")
	id := positive(r.PostForm.Get("owner_id"))
	revision := positive(r.PostForm.Get("revision"))
	if id == 0 || revision == 0 || (kind != "character" && kind != "corporation") {
		http.Error(w, "Invalid hangar owner.", http.StatusBadRequest)
		return
	}
	corporate := kind == "corporation"
	production := r.PostForm.Get("source") == "jobs"
	clear := r.PostForm.Get("clear") == "1"

	current, err := p.store.LoadSourceRules(ctx, user, kind, id)
	if errors.Is(err, pipeline.ErrNotFound) {
		current = pipeline.SourceRules{}
	} else if err != nil {
		logging.Errorf("pipeline hangars: load current rules: %v", err)
		http.Error(w, "Could not save hangar settings.", http.StatusInternalServerError)
		return
	}

	var opts module.PipelineAssetOptions
	var installers []module.PipelineInstaller
	var feedReady bool
	if production {
		installers, _, _, feedReady, err = p.pipelineJobFeedFor(ctx, user, corporate, id)
		if err != nil {
			logging.Errorf("pipeline hangars: verify job access: %v", err)
			http.Error(w, "Could not verify job access.", http.StatusInternalServerError)
			return
		}
	} else {
		opts, err = p.PipelineAssetOptions(ctx, user, corporate, id)
		if err != nil {
			logging.Errorf("pipeline hangars: verify asset access: %v", err)
			http.Error(w, "Could not verify hangar access.", http.StatusInternalServerError)
			return
		}
		feedReady = opts.Ready
	}

	if clear {
		updated := current
		if production {
			updated.Jobs = nil
			updated.IncludedJobs = nil
			updated.ExcludedJobs = nil
		} else {
			updated.Cells = nil
			updated.Branches = nil
		}
		p.finishSourceSave(w, r, user, revision, kind, id, production, updated)
		return
	}

	if production {
		p.saveProductionRules(w, r, user, revision, kind, id, corporate, current, installers, feedReady)
		return
	}
	p.saveAssetRules(w, r, user, revision, kind, id, corporate, current, opts)
}

func (p page) finishSourceSave(w http.ResponseWriter, r *http.Request, user, revision int64, kind string, id int64, production bool, rules pipeline.SourceRules) {
	ctx := r.Context()
	err := p.store.SaveSourceRules(ctx, user, revision, kind, id, production, rules)
	if errors.Is(err, pipeline.ErrConflict) || errors.Is(err, pipeline.ErrSourceUnavailable) {
		p.renderHangars(w, r, "The queue or sources changed. Review and try again.", http.StatusConflict)
		return
	}
	if err != nil {
		logging.Errorf("pipeline hangars: save source rules: %v", err)
		if production {
			http.Error(w, "Could not save job sources.", http.StatusInternalServerError)
		} else {
			http.Error(w, "Could not save hangar settings.", http.StatusInternalServerError)
		}
		return
	}
	http.Redirect(w, r, hangarsPath, http.StatusSeeOther)
}

type hangarBatchOwner struct {
	key         hangarOwnerKey
	assets      bool
	jobs        bool
	clear       bool
	clearAssets bool
	clearJobs   bool
	values      map[string][]string
}

func parseHangarBatchFieldName(raw string) (string, int64, string, bool) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return "", 0, "", false
	}
	kind, idText, field := parts[0], parts[1], parts[2]
	if kind != "character" && kind != "corporation" {
		return "", 0, "", false
	}
	id := positive(idText)
	if id == 0 || strconv.FormatInt(id, 10) != idText {
		return "", 0, "", false
	}
	switch field {
	case "assets", "jobs", "source", "clear", "clear_assets", "clear_jobs",
		"visible_node", "included_node", "cell", "installer", "visible_job", "included_job":
		return kind, id, field, true
	}
	return "", 0, "", false
}

// hangarBatchFormError is an internal validation error for a batch hangar
// form post. Error() stays lower-case and unpunctuated; display() restores the
// sentence shown at the HTTP boundary.
type hangarBatchFormError string

func (e hangarBatchFormError) Error() string { return string(e) }

func (e hangarBatchFormError) display() string {
	text := string(e)
	if text == "" {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:] + "."
}

// parseHangarBatchPostForm reads the owner-scoped fields of an atomic batch
// save. Explicit source markers (kind.ID.assets / kind.ID.jobs, or the
// kind.ID.source alias) decide which owner/source sides are changed; all other
// owners/sources remain untouched. Fields for a source without its marker are
// rejected instead of guessing or default-clearing.
func parseHangarBatchPostForm(form url.Values) (int64, []*hangarBatchOwner, error) {
	revision := positive(form.Get("revision"))
	if revision == 0 {
		return 0, nil, hangarBatchFormError("invalid batch revision")
	}
	byKey := map[hangarOwnerKey]*hangarBatchOwner{}
	keys := make([]string, 0, len(form))
	for key := range form {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, raw := range keys {
		if raw == "action" || raw == "revision" {
			continue
		}
		if !strings.Contains(raw, ".") {
			// Non-owner-scoped fields are not part of batch mode (and can
			// never default-clear anything here).
			continue
		}
		kind, id, field, ok := parseHangarBatchFieldName(raw)
		if !ok {
			return 0, nil, hangarBatchFormError("invalid batch field")
		}
		key := hangarOwnerKey{kind: kind, id: id}
		owner := byKey[key]
		if owner == nil {
			owner = &hangarBatchOwner{key: key, values: map[string][]string{}}
			byKey[key] = owner
		}
		switch field {
		case "assets":
			owner.assets = true
		case "jobs":
			owner.jobs = true
		case "source":
			for _, value := range form[raw] {
				switch value {
				case "assets":
					owner.assets = true
				case "jobs":
					owner.jobs = true
				default:
					return 0, nil, hangarBatchFormError("invalid batch source")
				}
			}
		case "clear":
			owner.clear = true
		case "clear_assets":
			owner.clearAssets = true
		case "clear_jobs":
			owner.clearJobs = true
		case "visible_node", "included_node", "cell", "installer", "visible_job", "included_job":
			owner.values[field] = append(owner.values[field], form[raw]...)
		}
	}
	owners := make([]*hangarBatchOwner, 0, len(byKey))
	for _, owner := range byKey {
		owners = append(owners, owner)
	}
	sort.Slice(owners, func(i, j int) bool {
		if owners[i].key.kind != owners[j].key.kind {
			return owners[i].key.kind < owners[j].key.kind
		}
		return owners[i].key.id < owners[j].key.id
	})
	for _, owner := range owners {
		if owner.clearAssets && !owner.assets {
			return 0, nil, hangarBatchFormError("missing assets source marker")
		}
		if owner.clearJobs && !owner.jobs {
			return 0, nil, hangarBatchFormError("missing jobs source marker")
		}
		if owner.clear {
			if !owner.assets && !owner.jobs {
				return 0, nil, hangarBatchFormError("missing source marker")
			}
			if owner.assets && owner.jobs {
				return 0, nil, hangarBatchFormError("ambiguous batch clear")
			}
		}
		if _, ok := owner.values["cell"]; ok && !owner.assets {
			return 0, nil, hangarBatchFormError("missing assets source marker")
		}
		for _, field := range []string{"installer", "visible_job", "included_job"} {
			if _, ok := owner.values[field]; ok && !owner.jobs {
				return 0, nil, hangarBatchFormError("missing jobs source marker")
			}
		}
		if _, ok := owner.values["visible_node"]; ok && !owner.assets && !owner.jobs {
			return 0, nil, hangarBatchFormError("missing source marker")
		}
		if _, ok := owner.values["included_node"]; ok && !owner.assets && !owner.jobs {
			return 0, nil, hangarBatchFormError("missing source marker")
		}
	}
	return revision, owners, nil
}

func isJobNodeKey(raw string) bool {
	return strings.HasPrefix(raw, "owner:") || strings.HasPrefix(raw, "installer:") ||
		strings.HasPrefix(raw, "output:") || strings.HasPrefix(raw, "job:")
}

func (p page) saveHangarsBatch(w http.ResponseWriter, r *http.Request) {
	ctx, user := r.Context(), p.UserID(r.Context())
	revision, owners, err := parseHangarBatchPostForm(r.PostForm)
	if err != nil {
		var formErr hangarBatchFormError
		if errors.As(err, &formErr) {
			http.Error(w, formErr.display(), http.StatusBadRequest)
		} else {
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
		return
	}
	var changes []pipeline.SourceRuleChange
	for _, owner := range owners {
		kind, id := owner.key.kind, owner.key.id
		corporate := kind == "corporation"
		visibleRaw := owner.values["visible_node"]
		includedRaw := owner.values["included_node"]
		var assetVisible, jobVisible, assetIncluded, jobIncluded []string
		switch {
		case owner.assets && owner.jobs:
			for _, raw := range visibleRaw {
				if isJobNodeKey(raw) {
					jobVisible = append(jobVisible, raw)
				} else {
					assetVisible = append(assetVisible, raw)
				}
			}
			for _, raw := range includedRaw {
				if isJobNodeKey(raw) {
					jobIncluded = append(jobIncluded, raw)
				} else {
					assetIncluded = append(assetIncluded, raw)
				}
			}
		case owner.assets:
			assetVisible, assetIncluded = visibleRaw, includedRaw
		case owner.jobs:
			jobVisible, jobIncluded = visibleRaw, includedRaw
		}
		assetClear := owner.clearAssets || (owner.clear && owner.assets && !owner.jobs)
		jobClear := owner.clearJobs || (owner.clear && owner.jobs && !owner.assets)
		cellRaw := owner.values["cell"]
		installerRaw := owner.values["installer"]
		visibleJobRaw := owner.values["visible_job"]
		includedJobRaw := owner.values["included_job"]

		assetNodesActive := len(assetVisible) > 0 || len(assetIncluded) > 0
		assetCellsActive := !assetNodesActive && len(cellRaw) > 0
		assetActive := owner.assets && (assetClear || assetNodesActive || assetCellsActive)
		jobNodesActive := len(jobVisible) > 0 || len(jobIncluded) > 0
		jobLegacyActive := !jobNodesActive && (len(installerRaw) > 0 || len(visibleJobRaw) > 0 || len(includedJobRaw) > 0)
		jobActive := owner.jobs && (jobClear || jobNodesActive || jobLegacyActive)
		if !assetActive && !jobActive {
			// A marker with no selection fields and no clear is a no-op:
			// existing selections are preserved, never default-cleared.
			continue
		}

		current, err := p.store.LoadSourceRules(ctx, user, kind, id)
		if errors.Is(err, pipeline.ErrNotFound) {
			current = pipeline.SourceRules{}
		} else if err != nil {
			logging.Errorf("pipeline hangars: batch load current rules: %v", err)
			http.Error(w, "Could not save hangar settings.", http.StatusInternalServerError)
			return
		}

		if assetActive {
			var updated pipeline.SourceRules
			change := pipeline.SourceRuleChange{Kind: kind, OwnerID: id, Production: false}
			switch {
			case assetClear:
				updated = current
				updated.Cells = nil
				updated.Branches = nil
			case assetNodesActive:
				opts, err := p.PipelineAssetOptions(ctx, user, corporate, id)
				if err != nil {
					logging.Errorf("pipeline hangars: verify asset access: %v", err)
					http.Error(w, "Could not verify hangar access.", http.StatusInternalServerError)
					return
				}
				var serr *hangarSelectionError
				updated, serr = validateHangarAssetNodes(corporate, opts, current, assetVisible, assetIncluded)
				if serr != nil {
					p.writeHangarSelectionError(w, r, serr)
					return
				}
				change.FeedReady = opts.Ready
				if opts.Ready {
					change.SnapshotFetchedAt = opts.FetchedAt
				}
			case assetCellsActive:
				opts, err := p.PipelineAssetOptions(ctx, user, corporate, id)
				if err != nil {
					logging.Errorf("pipeline hangars: verify asset access: %v", err)
					http.Error(w, "Could not verify hangar access.", http.StatusInternalServerError)
					return
				}
				var serr *hangarSelectionError
				updated, serr = validateHangarLegacyAssetCells(corporate, opts, current, cellRaw)
				if serr != nil {
					p.writeHangarSelectionError(w, r, serr)
					return
				}
				change.FeedReady = opts.Ready
				if opts.Ready {
					change.SnapshotFetchedAt = opts.FetchedAt
				}
			}
			change.Rules = pipeline.SourceRules{Cells: updated.Cells, Branches: updated.Branches}
			changes = append(changes, change)
		}

		if jobActive {
			var updated pipeline.SourceRules
			change := pipeline.SourceRuleChange{Kind: kind, OwnerID: id, Production: true}
			switch {
			case jobClear:
				updated = current
				updated.Jobs = nil
				updated.IncludedJobs = nil
				updated.ExcludedJobs = nil
			case jobNodesActive:
				installers, jobAt, _, ready, err := p.pipelineJobFeedFor(ctx, user, corporate, id)
				if err != nil {
					logging.Errorf("pipeline hangars: verify job access: %v", err)
					http.Error(w, "Could not verify job access.", http.StatusInternalServerError)
					return
				}
				var serr *hangarSelectionError
				updated, serr = validateHangarProductionNodes(id, corporate, ready, installers, current, jobVisible, jobIncluded)
				if serr != nil {
					p.writeHangarSelectionError(w, r, serr)
					return
				}
				change.FeedReady = ready
				if ready {
					change.SnapshotFetchedAt = jobAt
				}
			case jobLegacyActive:
				installers, jobAt, _, ready, err := p.pipelineJobFeedFor(ctx, user, corporate, id)
				if err != nil {
					logging.Errorf("pipeline hangars: verify job access: %v", err)
					http.Error(w, "Could not verify job access.", http.StatusInternalServerError)
					return
				}
				var serr *hangarSelectionError
				updated, serr = validateHangarLegacyJobs(id, corporate, ready, installers, current, installerRaw, visibleJobRaw, includedJobRaw)
				if serr != nil {
					p.writeHangarSelectionError(w, r, serr)
					return
				}
				change.FeedReady = ready
				if ready {
					change.SnapshotFetchedAt = jobAt
				}
			}
			change.Rules = pipeline.SourceRules{Jobs: updated.Jobs, IncludedJobs: updated.IncludedJobs, ExcludedJobs: updated.ExcludedJobs}
			changes = append(changes, change)
		}
	}

	if len(changes) == 0 {
		http.Redirect(w, r, hangarsPath, http.StatusSeeOther)
		return
	}
	err = p.store.SaveSourceRulesBatch(ctx, user, revision, changes)
	if errors.Is(err, pipeline.ErrConflict) || errors.Is(err, pipeline.ErrSourceUnavailable) {
		p.renderHangars(w, r, "The queue or sources changed. Review and try again.", http.StatusConflict)
		return
	}
	if err != nil {
		logging.Errorf("pipeline hangars: batch save source rules: %v", err)
		http.Error(w, "Could not save hangar settings.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, hangarsPath, http.StatusSeeOther)
}

func assetFeedAllowlist(opts module.PipelineAssetOptions, corporate bool) (map[string]bool, map[string]module.PipelineAssetBranch) {
	cells := map[string]bool{}
	branches := map[string]module.PipelineAssetBranch{}
	if !opts.Ready {
		return cells, branches
	}
	for _, branch := range opts.Branches {
		if branch.LocationID <= 0 {
			continue
		}
		division := branch.Division
		if corporate {
			if division < 1 || division > 7 {
				continue
			}
			for d := int32(1); d <= 7; d++ {
				cells[cellValue(branch.LocationID, d)] = true
			}
		} else {
			if division != 0 {
				continue
			}
			cells[cellValue(branch.LocationID, 0)] = true
		}
		if branch.BranchID > 0 && branch.BranchID != branch.LocationID {
			key := assetBranchKey(branch.LocationID, branch.BranchID)
			if _, ok := branches[key]; !ok {
				branches[key] = branch
			}
		}
	}
	return cells, branches
}

func validateHangarAssetNodes(corporate bool, opts module.PipelineAssetOptions, current pipeline.SourceRules, visibleRaw, includedRaw []string) (pipeline.SourceRules, *hangarSelectionError) {
	feedCells, feedBranches := assetFeedAllowlist(opts, corporate)
	savedCells := map[string]pipeline.SourceCell{}
	for _, cell := range current.Cells {
		savedCells[cellValue(cell.LocationID, cell.Division)] = cell
	}
	savedBranches := map[string]pipeline.SourceBranch{}
	for _, branch := range current.Branches {
		savedBranches[assetBranchKey(branch.LocationID, branch.BranchID)] = branch
	}

	visible := map[string]bool{}
	visibleKeys := make([]string, 0, len(visibleRaw))
	syntheticCells := map[string]bool{}
	if !opts.Ready {
		// A dormant saved branch whose cell is no longer saved is rendered under
		// a synthetic parent cell; it may appear in visible_node (never in
		// included_node) so the saved branch can still be reviewed/cleared.
		for _, branch := range current.Branches {
			if branch.LocationID <= 0 {
				continue
			}
			division := int32(0)
			if corporate {
				division = 1
			}
			syntheticCells[cellValue(branch.LocationID, division)] = true
		}
	}
	for _, raw := range visibleRaw {
		if raw == "" || visible[raw] {
			return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid hangar selection.")
		}
		if strings.HasPrefix(raw, "branch:") {
			loc, branch, ok := parseAssetBranchKey(raw)
			if !ok {
				return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid hangar selection.")
			}
			key := assetBranchKey(loc, branch)
			if raw != key {
				return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid hangar selection.")
			}
			if _, ok := feedBranches[key]; !ok {
				if _, saved := savedBranches[key]; !saved {
					return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid or unavailable hangar.")
				}
			}
		} else {
			loc, div, ok := parseCell(raw, corporate)
			if !ok {
				return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid hangar selection.")
			}
			key := cellValue(loc, div)
			if raw != key {
				return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid hangar selection.")
			}
			if !feedCells[key] {
				if _, saved := savedCells[key]; !saved && !syntheticCells[key] {
					return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid or unavailable hangar.")
				}
			}
		}
		visible[raw] = true
		visibleKeys = append(visibleKeys, raw)
	}
	included := map[string]bool{}
	for _, raw := range includedRaw {
		if raw == "" || included[raw] || !visible[raw] {
			return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid hangar selection.")
		}
		included[raw] = true
	}
	if !opts.Ready {
		for key := range included {
			if _, ok := savedCells[key]; ok {
				continue
			}
			if _, ok := savedBranches[key]; ok {
				continue
			}
			return pipeline.SourceRules{}, hangarSelectionUnavailable("Access is unavailable; existing selections were not changed.")
		}
	}
	updated := canonicalAssetSourceRules(visibleKeys, included, corporate, feedCells, feedBranches, savedCells, savedBranches)
	return updated, nil
}

func validateHangarLegacyAssetCells(corporate bool, opts module.PipelineAssetOptions, current pipeline.SourceRules, rawCells []string) (pipeline.SourceRules, *hangarSelectionError) {
	feedCells, _ := assetFeedAllowlist(opts, corporate)
	savedCells := map[string]pipeline.SourceCell{}
	for _, cell := range current.Cells {
		savedCells[cellValue(cell.LocationID, cell.Division)] = cell
	}
	if !opts.Ready {
		if len(rawCells) > 0 {
			return pipeline.SourceRules{}, hangarSelectionUnavailable("Access is unavailable; existing selections were not changed.")
		}
		// Never default-clear root cells when the feed is unavailable/revoked.
		return current, nil
	}
	seen := map[string]bool{}
	var cells []pipeline.SourceCell
	for _, raw := range rawCells {
		loc, div, ok := parseCell(raw, corporate)
		if !ok || seen[raw] {
			return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid or unavailable hangar.")
		}
		key := cellValue(loc, div)
		if !feedCells[key] {
			if _, saved := savedCells[key]; !saved {
				return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid or unavailable hangar.")
			}
		}
		seen[raw] = true
		cells = append(cells, pipeline.SourceCell{LocationID: loc, Division: div})
	}
	sort.Slice(cells, func(i, j int) bool {
		if cells[i].LocationID != cells[j].LocationID {
			return cells[i].LocationID < cells[j].LocationID
		}
		return cells[i].Division < cells[j].Division
	})
	updated := current
	updated.Cells = cells
	return updated, nil
}

func (p page) saveAssetRules(w http.ResponseWriter, r *http.Request, user, revision int64, kind string, id int64, corporate bool, current pipeline.SourceRules, opts module.PipelineAssetOptions) {
	_, hasVisible := r.PostForm["visible_node"]
	_, hasIncluded := r.PostForm["included_node"]
	newForm := r.PostForm.Get("source") == "assets" || hasVisible || hasIncluded

	if !newForm {
		// Legacy cell form. Empty cell selection clears root cells while
		// preserving branch rules just as the old page only replaced cells,
		// but an unavailable/revoked feed never default-clears saved cells.
		updated, serr := validateHangarLegacyAssetCells(corporate, opts, current, r.PostForm["cell"])
		if serr != nil {
			p.writeHangarSelectionError(w, r, serr)
			return
		}
		p.finishSourceSave(w, r, user, revision, kind, id, false, updated)
		return
	}

	updated, serr := validateHangarAssetNodes(corporate, opts, current, r.PostForm["visible_node"], r.PostForm["included_node"])
	if serr != nil {
		p.writeHangarSelectionError(w, r, serr)
		return
	}
	p.finishSourceSave(w, r, user, revision, kind, id, false, updated)
}

// canonicalAssetBranches persists only branch differences against the
// immediate parent's effective checked state. Checked branches inherit a
// checked cell/branch by default (no redundant rows), unchecked branches under
// a checked parent become exclusions, and explicit saved exclusions/dormant
// rules are preserved while unchecked.
func canonicalAssetBranches(visibleKeys []string, included map[string]bool, feedBranches map[string]module.PipelineAssetBranch, savedBranches map[string]pipeline.SourceBranch) []pipeline.SourceBranch {
	visible := make(map[string]bool, len(visibleKeys))
	for _, raw := range visibleKeys {
		visible[raw] = true
	}
	var out []pipeline.SourceBranch
	for _, raw := range visibleKeys {
		if !strings.HasPrefix(raw, "branch:") {
			continue
		}
		loc, branch, ok := parseAssetBranchKey(raw)
		if !ok {
			continue
		}
		key := assetBranchKey(loc, branch)
		saved, hadSaved := savedBranches[key]
		_, feedNode := feedBranches[key]
		parentChecked := false
		if feedNode {
			parent := assetParentKey(key, feedBranches)
			parentChecked = parent != "" && visible[parent] && included[parent]
		}
		choice := canonicalRuleChoice(included[key], parentChecked, hadSaved && saved.Included, hadSaved && !saved.Included, feedNode)
		switch choice {
		case sourceRuleInclude:
			out = append(out, pipeline.SourceBranch{LocationID: loc, BranchID: branch, Included: true})
		case sourceRuleExclude:
			out = append(out, pipeline.SourceBranch{LocationID: loc, BranchID: branch, Included: false})
		}
	}
	return out
}

// canonicalAssetSourceRules returns the complete asset side after
// canonicalizing visible choices against immediate parent state while
// preserving saved rules that were not rendered in this form.
func canonicalAssetSourceRules(visibleKeys []string, included map[string]bool, corporate bool, feedCells map[string]bool, feedBranches map[string]module.PipelineAssetBranch, savedCells map[string]pipeline.SourceCell, savedBranches map[string]pipeline.SourceBranch) pipeline.SourceRules {
	visible := make(map[string]bool, len(visibleKeys))
	for _, raw := range visibleKeys {
		visible[raw] = true
	}
	updated := pipeline.SourceRules{}
	for key, cell := range savedCells {
		if !visible[key] {
			updated.Cells = append(updated.Cells, cell)
		}
	}
	for key, branch := range savedBranches {
		if !visible[key] {
			updated.Branches = append(updated.Branches, branch)
		}
	}
	for _, raw := range visibleKeys {
		if strings.HasPrefix(raw, "branch:") {
			continue
		}
		loc, div, _ := parseCell(raw, corporate)
		if included[raw] {
			updated.Cells = append(updated.Cells, pipeline.SourceCell{LocationID: loc, Division: div})
		}
	}
	updated.Branches = append(updated.Branches, canonicalAssetBranches(visibleKeys, included, feedBranches, savedBranches)...)
	sort.Slice(updated.Cells, func(i, j int) bool {
		if updated.Cells[i].LocationID != updated.Cells[j].LocationID {
			return updated.Cells[i].LocationID < updated.Cells[j].LocationID
		}
		return updated.Cells[i].Division < updated.Cells[j].Division
	})
	sort.Slice(updated.Branches, func(i, j int) bool {
		if updated.Branches[i].LocationID != updated.Branches[j].LocationID {
			return updated.Branches[i].LocationID < updated.Branches[j].LocationID
		}
		return updated.Branches[i].BranchID < updated.Branches[j].BranchID
	})
	return updated
}

func assetParentKey(key string, feedBranches map[string]module.PipelineAssetBranch) string {
	if !strings.HasPrefix(key, "branch:") {
		return ""
	}
	loc, branch, ok := parseAssetBranchKey(key)
	if !ok {
		return ""
	}
	branchRow, ok := feedBranches[key]
	if !ok {
		return ""
	}
	if branchRow.ParentID > 0 && branchRow.ParentID != branch {
		parentKey := assetBranchKey(loc, branchRow.ParentID)
		if _, ok := feedBranches[parentKey]; ok {
			return parentKey
		}
	}
	return cellValue(loc, branchRow.Division)
}

func jobFeedAllowlist(installers []module.PipelineInstaller, ownerID int64, corporate bool, ready bool) (map[string]bool, map[string]bool, map[string]bool, bool) {
	installerKeys := map[string]bool{}
	outputKeys := map[string]bool{}
	jobKeys := map[string]bool{}
	if !ready {
		return installerKeys, outputKeys, jobKeys, false
	}
	for _, installer := range installers {
		if installer.ID <= 0 || (!corporate && installer.ID != ownerID) {
			continue
		}
		installerKeys[jobInstallerKey(installer.ID)] = true
		for _, job := range installer.Jobs {
			if job.ID <= 0 {
				continue
			}
			jobKeys[jobLeafKey(job.ID)] = true
			outputKeys[jobOutputKey(installer.ID, job.FacilityID, job.OutputID)] = true
		}
	}
	return installerKeys, outputKeys, jobKeys, true
}

// canonicalProductionSourceRules canonicalizes visible production choices
// against each node's immediate parent effective checked state while
// preserving saved rules and one-off job states not rendered in the form.
// Inherited checks are not duplicated as one-off inclusions; unchecked
// internal nodes under a checked parent persist exclusions so reloads and
// future jobs keep the reader's choice.
func canonicalProductionSourceRules(ownerID int64, corporate, ready bool, visibleKeys []string, included map[string]bool, installers []module.PipelineInstaller, feedInstallers, feedOutputs, feedJobs map[string]bool, current pipeline.SourceRules) pipeline.SourceRules {
	savedRules := map[jobRuleTuple]pipeline.SourceJobRule{}
	for _, rule := range current.Jobs {
		savedRules[sourceJobRuleTuple(rule)] = rule
	}
	savedJobState := map[int64]bool{}
	for _, jobID := range current.IncludedJobs {
		savedJobState[jobID] = true
	}
	for _, jobID := range current.ExcludedJobs {
		savedJobState[jobID] = false
	}
	visible := make(map[string]bool, len(visibleKeys))
	for _, raw := range visibleKeys {
		visible[raw] = true
	}
	ownerKey := jobOwnerKey(ownerID)
	jobParent := map[string]string{}
	for _, installer := range installers {
		if installer.ID <= 0 || (!corporate && installer.ID != ownerID) {
			continue
		}
		ik := jobInstallerKey(installer.ID)
		jobParent[ik] = ownerKey
		for _, job := range installer.Jobs {
			if job.ID <= 0 {
				continue
			}
			ok := jobOutputKey(installer.ID, job.FacilityID, job.OutputID)
			jobParent[ok] = ik
			jobParent[jobLeafKey(job.ID)] = ok
		}
	}
	for raw := range feedOutputs {
		if _, ok := jobParent[raw]; !ok {
			inst, _, _, _ := parseJobOutputKey(raw)
			if inst > 0 {
				jobParent[raw] = jobInstallerKey(inst)
			} else {
				jobParent[raw] = ownerKey
			}
		}
	}
	effectiveIncluded := func(key string) bool {
		return visible[key] && included[key]
	}
	visibleRuleTuples := map[jobRuleTuple]bool{}
	visibleJobIDs := map[int64]bool{}
	for _, raw := range visibleKeys {
		if tuple, ok := visibleJobRuleTuple(raw); ok {
			visibleRuleTuples[tuple] = true
		} else if jobID, ok := parseSingleIDKey(raw, "job:"); ok {
			visibleJobIDs[jobID] = true
		}
	}
	ruleMap := map[jobRuleTuple]pipeline.SourceJobRule{}
	for _, rule := range current.Jobs {
		tuple := sourceJobRuleTuple(rule)
		if visibleRuleTuples[tuple] {
			continue
		}
		ruleMap[tuple] = rule
	}
	addRule := func(tuple jobRuleTuple, ruleIncluded bool) {
		if _, exists := ruleMap[tuple]; exists {
			return
		}
		ruleMap[tuple] = tuple.rule(ruleIncluded)
	}
	includedSet, excludedSet := map[int64]bool{}, map[int64]bool{}
	for _, jobID := range current.IncludedJobs {
		if !visibleJobIDs[jobID] {
			includedSet[jobID] = true
		}
	}
	for _, jobID := range current.ExcludedJobs {
		if !visibleJobIDs[jobID] {
			excludedSet[jobID] = true
		}
	}
	for _, raw := range visibleKeys {
		checked := included[raw]
		switch {
		case strings.HasPrefix(raw, "owner:"):
			tuple := jobRuleTuple{}
			saved, hadSaved := savedRules[tuple]
			choice := canonicalRuleChoice(checked, false, hadSaved && saved.Included, hadSaved && !saved.Included, ready)
			if choice == sourceRuleInclude {
				addRule(tuple, true)
			} else if choice == sourceRuleExclude {
				addRule(tuple, false)
			}
		case strings.HasPrefix(raw, "installer:"):
			inst, _ := parseSingleIDKey(raw, "installer:")
			tuple := jobRuleTuple{installerID: inst}
			saved, hadSaved := savedRules[tuple]
			parentChecked := effectiveIncluded(jobParent[raw])
			choice := canonicalRuleChoice(checked, parentChecked, hadSaved && saved.Included, hadSaved && !saved.Included, feedInstallers[raw])
			if choice == sourceRuleInclude {
				addRule(tuple, true)
			} else if choice == sourceRuleExclude {
				addRule(tuple, false)
			}
		case strings.HasPrefix(raw, "output:"):
			inst, facility, output, _ := parseJobOutputKey(raw)
			tuple := jobRuleTuple{installerID: inst, facilityID: facility, outputID: output}
			saved, hadSaved := savedRules[tuple]
			parentKey := jobParent[raw]
			if parentKey == "" {
				if inst > 0 {
					parentKey = jobInstallerKey(inst)
				} else {
					parentKey = ownerKey
				}
			}
			parentChecked := effectiveIncluded(parentKey)
			choice := canonicalRuleChoice(checked, parentChecked, hadSaved && saved.Included, hadSaved && !saved.Included, feedOutputs[raw])
			if choice == sourceRuleInclude {
				addRule(tuple, true)
			} else if choice == sourceRuleExclude {
				addRule(tuple, false)
			}
		case strings.HasPrefix(raw, "job:"):
			jobID, _ := parseSingleIDKey(raw, "job:")
			state, hadState := savedJobState[jobID]
			parentKey := jobParent[raw]
			if parentKey == "" {
				parentKey = ownerKey
			}
			parentChecked := effectiveIncluded(parentKey)
			choice := canonicalRuleChoice(checked, parentChecked, hadState && state, hadState && !state, feedJobs[raw])
			delete(includedSet, jobID)
			delete(excludedSet, jobID)
			if choice == sourceRuleInclude {
				includedSet[jobID] = true
			} else if choice == sourceRuleExclude {
				excludedSet[jobID] = true
			}
		}
	}
	updated := pipeline.SourceRules{}
	for _, rule := range ruleMap {
		updated.Jobs = append(updated.Jobs, rule)
	}
	sort.Slice(updated.Jobs, func(i, j int) bool {
		if updated.Jobs[i].InstallerID != updated.Jobs[j].InstallerID {
			return updated.Jobs[i].InstallerID < updated.Jobs[j].InstallerID
		}
		if updated.Jobs[i].FacilityID != updated.Jobs[j].FacilityID {
			return updated.Jobs[i].FacilityID < updated.Jobs[j].FacilityID
		}
		return updated.Jobs[i].OutputID < updated.Jobs[j].OutputID
	})
	for jobID := range includedSet {
		updated.IncludedJobs = append(updated.IncludedJobs, jobID)
	}
	for jobID := range excludedSet {
		updated.ExcludedJobs = append(updated.ExcludedJobs, jobID)
	}
	sort.Slice(updated.IncludedJobs, func(i, j int) bool { return updated.IncludedJobs[i] < updated.IncludedJobs[j] })
	sort.Slice(updated.ExcludedJobs, func(i, j int) bool { return updated.ExcludedJobs[i] < updated.ExcludedJobs[j] })
	return updated
}

func validateHangarProductionNodes(ownerID int64, corporate, ready bool, installers []module.PipelineInstaller, current pipeline.SourceRules, visibleRaw, includedRaw []string) (pipeline.SourceRules, *hangarSelectionError) {
	feedInstallers, feedOutputs, feedJobs, _ := jobFeedAllowlist(installers, ownerID, corporate, ready)
	savedRules := map[jobRuleTuple]pipeline.SourceJobRule{}
	for _, rule := range current.Jobs {
		savedRules[sourceJobRuleTuple(rule)] = rule
	}
	savedJobState := map[int64]bool{}
	for _, jobID := range current.IncludedJobs {
		savedJobState[jobID] = true
	}
	for _, jobID := range current.ExcludedJobs {
		savedJobState[jobID] = false
	}

	visible := map[string]bool{}
	var visibleKeys []string
	hasSavedProduction := len(current.Jobs) > 0 || len(current.IncludedJobs) > 0 || len(current.ExcludedJobs) > 0
	savedInstallerParents := map[int64]bool{}
	for _, rule := range current.Jobs {
		if rule.InstallerID > 0 {
			savedInstallerParents[rule.InstallerID] = true
		}
	}
	for _, raw := range visibleRaw {
		if raw == "" || visible[raw] {
			return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid job source selection.")
		}
		allowed := false
		switch {
		case strings.HasPrefix(raw, "owner:"):
			owner, ok := parseSingleIDKey(raw, "owner:")
			if !ok || owner != ownerID {
				return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid job source selection.")
			}
			if ready {
				allowed = true
			} else if _, saved := savedRules[jobRuleTuple{}]; saved {
				allowed = true
			} else if hasSavedProduction {
				// Synthetic owner root rendered above dormant saved rules.
				allowed = true
			}
		case strings.HasPrefix(raw, "installer:"):
			inst, ok := parseSingleIDKey(raw, "installer:")
			if !ok || (!corporate && inst != ownerID) {
				return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid job source selection.")
			}
			if feedInstallers[raw] {
				allowed = true
			} else if _, saved := savedRules[jobRuleTuple{installerID: inst}]; saved {
				allowed = true
			} else if !ready && savedInstallerParents[inst] {
				// Synthetic installer parent rendered above a saved output rule.
				allowed = true
			}
		case strings.HasPrefix(raw, "output:"):
			inst, facility, output, ok := parseJobOutputKey(raw)
			if !ok || (!corporate && inst != 0 && inst != ownerID) {
				return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid job source selection.")
			}
			if feedOutputs[raw] {
				allowed = true
			} else if _, saved := savedRules[jobRuleTuple{installerID: inst, facilityID: facility, outputID: output}]; saved {
				allowed = true
			}
		case strings.HasPrefix(raw, "job:"):
			jobID, ok := parseSingleIDKey(raw, "job:")
			if !ok {
				return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid job source selection.")
			}
			if feedJobs[raw] {
				allowed = true
			} else if _, saved := savedJobState[jobID]; saved {
				allowed = true
			}
		default:
			return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid job source selection.")
		}
		if !allowed {
			return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid or unavailable job source.")
		}
		visible[raw] = true
		visibleKeys = append(visibleKeys, raw)
	}
	included := map[string]bool{}
	for _, raw := range includedRaw {
		if raw == "" || included[raw] || !visible[raw] {
			return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid job source selection.")
		}
		included[raw] = true
	}
	if !ready {
		for raw := range included {
			saved := false
			switch {
			case strings.HasPrefix(raw, "owner:"):
				_, saved = savedRules[jobRuleTuple{}]
			case strings.HasPrefix(raw, "installer:"):
				inst, _ := parseSingleIDKey(raw, "installer:")
				_, saved = savedRules[jobRuleTuple{installerID: inst}]
			case strings.HasPrefix(raw, "output:"):
				inst, facility, output, _ := parseJobOutputKey(raw)
				_, saved = savedRules[jobRuleTuple{installerID: inst, facilityID: facility, outputID: output}]
			case strings.HasPrefix(raw, "job:"):
				jobID, _ := parseSingleIDKey(raw, "job:")
				_, saved = savedJobState[jobID]
			}
			if !saved {
				return pipeline.SourceRules{}, hangarSelectionUnavailable("Job access is unavailable; existing selections were not changed.")
			}
		}
	}
	updated := canonicalProductionSourceRules(ownerID, corporate, ready, visibleKeys, included, installers, feedInstallers, feedOutputs, feedJobs, current)
	return updated, nil
}

func validateHangarLegacyJobs(ownerID int64, corporate, ready bool, installers []module.PipelineInstaller, current pipeline.SourceRules, installerRaw, visibleJobRaw, includedJobRaw []string) (pipeline.SourceRules, *hangarSelectionError) {
	feedInstallers, _, feedJobs, _ := jobFeedAllowlist(installers, ownerID, corporate, ready)
	installerAllowed := map[int64]bool{}
	for key := range feedInstallers {
		if inst, ok := parseSingleIDKey(key, "installer:"); ok {
			installerAllowed[inst] = true
		}
	}
	for _, rule := range current.Jobs {
		if rule.InstallerID > 0 && rule.FacilityID == 0 && rule.OutputID == 0 {
			installerAllowed[rule.InstallerID] = true
		}
	}
	if !ready && len(installerRaw) > 0 {
		return pipeline.SourceRules{}, hangarSelectionUnavailable("Job access is unavailable; existing selections were not changed.")
	}
	selectedInstallers := map[int64]bool{}
	for _, raw := range installerRaw {
		inst := positive(raw)
		if inst == 0 || !installerAllowed[inst] || (!corporate && inst != ownerID) {
			return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid or unavailable installer.")
		}
		selectedInstallers[inst] = true
	}
	availableJobs := map[int64]bool{}
	for key := range feedJobs {
		if jobID, ok := parseSingleIDKey(key, "job:"); ok {
			availableJobs[jobID] = true
		}
	}
	visibleJobs := map[int64]bool{}
	for _, raw := range visibleJobRaw {
		jobID := positive(raw)
		if jobID == 0 || visibleJobs[jobID] || !availableJobs[jobID] {
			return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid or unavailable job.")
		}
		visibleJobs[jobID] = true
	}
	includedJobs := map[int64]bool{}
	for _, raw := range includedJobRaw {
		jobID := positive(raw)
		if jobID == 0 || !visibleJobs[jobID] || includedJobs[jobID] {
			return pipeline.SourceRules{}, hangarSelectionBadRequest("Invalid job selection.")
		}
		includedJobs[jobID] = true
	}
	if !ready {
		// Never default-clear saved production rules when access is revoked.
		return current, nil
	}
	updated := current
	var rules []pipeline.SourceJobRule
	for _, rule := range current.Jobs {
		// Keep owner and facility/output rules; replace installer-level
		// selections as the legacy form did.
		if rule.InstallerID > 0 && rule.FacilityID == 0 && rule.OutputID == 0 {
			continue
		}
		rules = append(rules, rule)
	}
	var selectedIDs []int64
	for inst := range selectedInstallers {
		selectedIDs = append(selectedIDs, inst)
	}
	sort.Slice(selectedIDs, func(i, j int) bool { return selectedIDs[i] < selectedIDs[j] })
	for _, inst := range selectedIDs {
		rules = append(rules, pipeline.SourceJobRule{InstallerID: inst, Included: true})
	}
	sort.Slice(rules, func(i, j int) bool {
		if rules[i].InstallerID != rules[j].InstallerID {
			return rules[i].InstallerID < rules[j].InstallerID
		}
		if rules[i].FacilityID != rules[j].FacilityID {
			return rules[i].FacilityID < rules[j].FacilityID
		}
		return rules[i].OutputID < rules[j].OutputID
	})
	updated.Jobs = rules
	included := map[int64]bool{}
	var includedIDs, excludedIDs []int64
	for _, jobID := range current.IncludedJobs {
		if visibleJobs[jobID] {
			continue
		}
		included[jobID] = true
		includedIDs = append(includedIDs, jobID)
	}
	for _, jobID := range current.ExcludedJobs {
		if visibleJobs[jobID] {
			continue
		}
		excludedIDs = append(excludedIDs, jobID)
	}
	var visibleIDs []int64
	for jobID := range visibleJobs {
		visibleIDs = append(visibleIDs, jobID)
	}
	sort.Slice(visibleIDs, func(i, j int) bool { return visibleIDs[i] < visibleIDs[j] })
	for _, jobID := range visibleIDs {
		if includedJobs[jobID] {
			if !included[jobID] {
				includedIDs = append(includedIDs, jobID)
				included[jobID] = true
			}
		} else {
			excludedIDs = append(excludedIDs, jobID)
		}
	}
	sort.Slice(includedIDs, func(i, j int) bool { return includedIDs[i] < includedIDs[j] })
	sort.Slice(excludedIDs, func(i, j int) bool { return excludedIDs[i] < excludedIDs[j] })
	updated.IncludedJobs = includedIDs
	updated.ExcludedJobs = excludedIDs
	return updated, nil
}

func (p page) saveProductionRules(w http.ResponseWriter, r *http.Request, user, revision int64, kind string, id int64, corporate bool, current pipeline.SourceRules, installers []module.PipelineInstaller, ready bool) {
	_, hasVisible := r.PostForm["visible_node"]
	_, hasIncluded := r.PostForm["included_node"]
	newForm := hasVisible || hasIncluded

	if !newForm {
		updated, serr := validateHangarLegacyJobs(id, corporate, ready, installers, current, r.PostForm["installer"], r.PostForm["visible_job"], r.PostForm["included_job"])
		if serr != nil {
			p.writeHangarSelectionError(w, r, serr)
			return
		}
		p.finishSourceSave(w, r, user, revision, kind, id, true, updated)
		return
	}

	updated, serr := validateHangarProductionNodes(id, corporate, ready, installers, current, r.PostForm["visible_node"], r.PostForm["included_node"])
	if serr != nil {
		p.writeHangarSelectionError(w, r, serr)
		return
	}
	p.finishSourceSave(w, r, user, revision, kind, id, true, updated)
}
