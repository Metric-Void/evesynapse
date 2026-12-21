package pipeline

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

type scienceTestOrigin struct {
	BlueprintID, ProductBlueprintID, Runs int64
	Probability                           float64
	Name                                  string
	GroupID                               int64
}

type scienceTestBlueprint struct {
	ID                          int64
	IsReaction                  bool
	MaxProductionLimit, Copying int64
	Invention                   int64
}

type scienceTestActivity struct {
	ID       int64
	Activity string
	Seconds  int64
}

type scienceTestMaterial struct {
	OriginID, TypeID, Quantity int64
}

type scienceTestDecryptor struct {
	ID                   int64
	Name                 string
	Probability          float64
	ME, TE, Runs         float64
	ProbabilityMissing   bool
	MaterialDeltaMissing bool
	TimeDeltaMissing     bool
	RunsDeltaMissing     bool
}

type scienceTestData struct {
	origins    []scienceTestOrigin
	blueprints []scienceTestBlueprint
	activities []scienceTestActivity
	materials  []scienceTestMaterial
	decryptors []scienceTestDecryptor
}

func fixtureScienceData() *scienceTestData {
	return &scienceTestData{
		origins: []scienceTestOrigin{
			{691, 11401, 1, .30, "Rifter Blueprint", 105},
			{30752, 29985, 20, .26, "Intact Hull Section", 997},
			{30753, 29985, 10, .21, "Malfunctioning Hull Section", 997},
			{30754, 29985, 3, .14, "Wrecked Hull Section", 997},
			{40001, 91001, 1, .50, "Reaction Source", 0},
		},
		blueprints: []scienceTestBlueprint{
			{ID: 691, MaxProductionLimit: 30, Copying: 4800, Invention: 63900},
			{ID: 11401, MaxProductionLimit: 1, Copying: 96000},
			{ID: 29985, MaxProductionLimit: 1, Copying: 192000},
			{ID: 40001, IsReaction: true, MaxProductionLimit: 10, Copying: 4800, Invention: 1000},
		},
		activities: []scienceTestActivity{
			{691, "copying", 4800}, {691, "invention", 63900},
			{30752, "invention", 3600}, {30753, "invention", 3600}, {30754, "invention", 3600},
			{40001, "copying", 4800}, {40001, "invention", 1000},
		},
		materials: []scienceTestMaterial{
			{691, 20172, 2}, {691, 20424, 2},
			{30752, 20412, 3}, {30752, 20424, 3},
			{30753, 20412, 3}, {30753, 20424, 3},
			{30754, 20412, 3}, {30754, 20424, 3},
			{40001, 20172, 1},
		},
		decryptors: []scienceTestDecryptor{
			{ID: 34201, Name: "Accelerant Decryptor", Probability: 1.2, ME: 2, TE: 10, Runs: 1},
		},
	}
}

type scienceTestRows struct {
	pgx.Rows
	rows [][]any
	next int
}

func newScienceTestRows(rows [][]any) *scienceTestRows {
	return &scienceTestRows{rows: rows, next: -1}
}

func (r *scienceTestRows) Close()     {}
func (r *scienceTestRows) Err() error { return nil }
func (r *scienceTestRows) Next() bool {
	r.next++
	return r.next < len(r.rows)
}
func (r *scienceTestRows) Scan(dest ...any) error {
	if r.next < 0 || r.next >= len(r.rows) {
		return fmt.Errorf("scan called without current row")
	}
	row := r.rows[r.next]
	if len(dest) != len(row) {
		return fmt.Errorf("scan destination count %d does not match columns %d", len(dest), len(row))
	}
	for i, target := range dest {
		value := row[i]
		switch out := target.(type) {
		case *int64:
			v, ok := value.(int64)
			if !ok {
				return fmt.Errorf("column %d is not int64", i)
			}
			*out = v
		case *float64:
			v, ok := value.(float64)
			if !ok {
				return fmt.Errorf("column %d is not float64", i)
			}
			*out = v
		case *string:
			v, ok := value.(string)
			if !ok {
				return fmt.Errorf("column %d is not string", i)
			}
			*out = v
		case *bool:
			v, ok := value.(bool)
			if !ok {
				return fmt.Errorf("column %d is not bool", i)
			}
			*out = v
		case **float64:
			if value == nil {
				*out = nil
				continue
			}
			v, ok := value.(float64)
			if !ok {
				return fmt.Errorf("column %d is not nullable float64", i)
			}
			*out = &v
		default:
			return fmt.Errorf("unsupported scan destination %T", target)
		}
	}
	return nil
}

type scienceTestTx struct {
	pgx.Tx
	data    *scienceTestData
	queries map[string]int
}

func newScienceTestTx(data *scienceTestData) *scienceTestTx {
	return &scienceTestTx{data: data, queries: make(map[string]int)}
}

func (tx *scienceTestTx) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	switch {
	case strings.Contains(sql, "FROM sde_invention i"):
		tx.queries["origins"]++
		rows := make([][]any, 0, len(tx.data.origins))
		for _, o := range tx.data.origins {
			rows = append(rows, []any{o.BlueprintID, o.ProductBlueprintID, o.Runs, o.Probability, o.Name, o.GroupID})
		}
		return newScienceTestRows(rows), nil
	case strings.Contains(sql, "FROM sde_blueprints WHERE blueprint_type_id=ANY"):
		tx.queries["blueprints"]++
		rows := make([][]any, 0, len(tx.data.blueprints))
		for _, b := range tx.data.blueprints {
			rows = append(rows, []any{b.ID, b.IsReaction, b.MaxProductionLimit, b.Copying, b.Invention})
		}
		return newScienceTestRows(rows), nil
	case strings.Contains(sql, "FROM sde_blueprint_activities"):
		tx.queries["activities"]++
		rows := make([][]any, 0, len(tx.data.activities))
		for _, a := range tx.data.activities {
			rows = append(rows, []any{a.ID, a.Activity, a.Seconds})
		}
		return newScienceTestRows(rows), nil
	case strings.Contains(sql, "FROM sde_invention_materials"):
		tx.queries["materials"]++
		rows := make([][]any, 0, len(tx.data.materials))
		for _, m := range tx.data.materials {
			rows = append(rows, []any{m.OriginID, m.TypeID, m.Quantity})
		}
		return newScienceTestRows(rows), nil
	case strings.Contains(sql, "LEFT JOIN sde_type_attributes"):
		tx.queries["decryptors"]++
		rows := make([][]any, 0, len(tx.data.decryptors))
		for _, d := range tx.data.decryptors {
			row := []any{d.ID, d.Name}
			var probability, me, te, runs any = d.Probability, d.ME, d.TE, d.Runs
			if d.ProbabilityMissing {
				probability = nil
			}
			if d.MaterialDeltaMissing {
				me = nil
			}
			if d.TimeDeltaMissing {
				te = nil
			}
			if d.RunsDeltaMissing {
				runs = nil
			}
			rows = append(rows, append(row, probability, me, te, runs))
		}
		return newScienceTestRows(rows), nil
	default:
		return nil, fmt.Errorf("unexpected science query: %s", sql)
	}
}

func scienceNear(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-6*math.Max(1, math.Abs(want)) {
		t.Fatalf("%s = %.9f, want %.9f", name, got, want)
	}
}

func scienceMaterialsByType(materials []ScienceMaterial) map[int64]ScienceMaterial {
	out := make(map[int64]ScienceMaterial, len(materials))
	for _, material := range materials {
		out[material.TypeID] = material
	}
	return out
}

func scienceRowFor(t *testing.T, layout *Layout, typeID int64) Requirement {
	t.Helper()
	for _, row := range layout.Rows {
		if row.TypeID == typeID {
			return row
		}
	}
	t.Fatalf("missing layout row for %d: %+v", typeID, layout.Rows)
	return Requirement{}
}

func scienceEdges(layout *Layout) []Edge {
	var out []Edge
	for _, edge := range layout.Edges {
		if edge.Science {
			out = append(out, edge)
		}
	}
	return out
}

func TestAttachScienceJaguarAutoAndDecryptorParallel(t *testing.T) {
	data := fixtureScienceData()
	tx := newScienceTestTx(data)
	layout := &Layout{
		Rows: []Requirement{{TypeID: 34, Intermediate: 100}},
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 11400, RecipeID: 11401, Kind: "blueprint",
			ScienceMode: "", ME: 2, TE: 4}},
		Edges: []Edge{{ConsumerKey: "target:1", ProductID: 34, Quantity: 100}},
		Lines: []GrossLine{{StepKey: "target:1", LineKey: "slot:0", ProductID: 11400, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), tx, layout); err != nil {
		t.Fatal(err)
	}
	if tx.queries["origins"] != 1 || tx.queries["blueprints"] != 1 || tx.queries["activities"] != 1 ||
		tx.queries["materials"] != 1 || tx.queries["decryptors"] != 0 {
		t.Fatalf("queries were not batched once per source: %+v", tx.queries)
	}
	if len(layout.Science) != 1 {
		t.Fatalf("science = %+v", layout.Science)
	}
	req := layout.Science[0]
	if req.StepKey != "target:1" || req.Mode != "invent" || req.Warning != "" ||
		req.ProductID != 11400 || req.RecipeID != 11401 || req.OriginID != 691 || req.DecryptorID != 0 ||
		req.Relic || !req.CanCopy {
		t.Fatalf("Jaguar science identity = %+v", req)
	}
	scienceNear(t, "base probability", req.BaseProbability, .30)
	scienceNear(t, "probability multiplier", req.ProbabilityMultiplier, 1)
	scienceNear(t, "probability", req.Probability, .30)
	scienceNear(t, "expected attempts", req.ExpectedAttempts, 10.0/3.0)
	if req.Attempts != 4 || req.RunsPerCopy != 1 || req.RequiredCopies != 1 || req.SpareRuns != 0 ||
		req.SourceRuns != 4 || req.CopySeconds != 0 || req.InventionSeconds != 4*63900 ||
		req.ME != 2 || req.TE != 4 {
		t.Fatalf("Jaguar science quantities = %+v", req)
	}
	scienceNear(t, "expected successes", req.ExpectedSuccesses, 1.2)
	materials := scienceMaterialsByType(req.Materials)
	if len(materials) != 2 {
		t.Fatalf("Jaguar materials = %+v", req.Materials)
	}
	for _, id := range []int64{20172, 20424} {
		material := materials[id]
		if material.PerAttempt != 2 || material.Quantity != 8 {
			t.Fatalf("Jaguar material %d = %+v", id, material)
		}
		scienceNear(t, fmt.Sprintf("material %d expected", id), material.Expected, 2*10.0/3.0)
	}
	if _, ok := materials[691]; ok {
		t.Fatal("source blueprint copy appeared as a market material")
	}
	edges := scienceEdges(layout)
	if len(edges) != 2 || len(layout.Edges) != 3 {
		t.Fatalf("science edges = %+v all = %+v", edges, layout.Edges)
	}
	for _, edge := range edges {
		if edge.ConsumerKey != "target:1" || edge.ProducerKey != "" || edge.DestinationID != 0 ||
			edge.Quantity != 8 || (edge.ProductID != 20172 && edge.ProductID != 20424) {
			t.Fatalf("science edge = %+v", edge)
		}
	}
	if row := scienceRowFor(t, layout, 34); row.Intermediate != 100 {
		t.Fatalf("existing row changed: %+v", row)
	}
	if row := scienceRowFor(t, layout, 20172); row.Intermediate != 8 {
		t.Fatalf("datacore row = %+v", row)
	}
	if row := scienceRowFor(t, layout, 20424); row.Intermediate != 8 {
		t.Fatalf("datacore row = %+v", row)
	}

	// Two simultaneous lines with a two-run copy need two physical copies and
	// six whole attempts; the existing manufacturing row overlaps one input.
	parallel := &Layout{
		Rows: []Requirement{{TypeID: 20172, Intermediate: 5}},
		Steps: []Step{{Key: "target:2", TargetID: 2, ProductID: 11400, RecipeID: 11401, Kind: "blueprint",
			DecryptorID: 34201, ME: 4, TE: 14}},
		Edges: []Edge{{ConsumerKey: "target:2", ProductID: 20172, Quantity: 5, DestinationID: 9}},
		Lines: []GrossLine{
			{StepKey: "target:2", LineKey: "slot:0", ProductID: 11400, TargetID: 2, Runs: 1},
			{StepKey: "target:2", LineKey: "slot:1", ProductID: 11400, TargetID: 2, Runs: 1},
		},
	}
	tx = newScienceTestTx(data)
	if err := attachScience(context.Background(), tx, parallel); err != nil {
		t.Fatal(err)
	}
	if tx.queries["decryptors"] != 1 {
		t.Fatalf("decryptor query count = %d", tx.queries["decryptors"])
	}
	req = parallel.Science[0]
	scienceNear(t, "Accelerant probability", req.Probability, .36)
	scienceNear(t, "Accelerant multiplier", req.ProbabilityMultiplier, 1.2)
	scienceNear(t, "Accelerant expected attempts", req.ExpectedAttempts, 2/.36)
	scienceNear(t, "Accelerant expected successes", req.ExpectedSuccesses, 2.16)
	if req.RunsPerCopy != 2 || req.RequiredCopies != 2 || req.SpareRuns != 2 || req.Attempts != 6 ||
		req.SourceRuns != 6 || req.CopySeconds != 0 || req.InventionSeconds != 6*63900 ||
		req.ME != 4 || req.TE != 14 {
		t.Fatalf("parallel science quantities = %+v", req)
	}
	materials = scienceMaterialsByType(req.Materials)
	if len(materials) != 3 || materials[34201].Quantity != 6 || materials[34201].PerAttempt != 1 ||
		materials[20172].Quantity != 12 || materials[20424].Quantity != 12 {
		t.Fatalf("parallel materials = %+v", req.Materials)
	}
	scienceNear(t, "decryptor expected", materials[34201].Expected, 2/.36)
	if _, ok := materials[691]; ok {
		t.Fatal("source blueprint copy appeared as a parallel material")
	}
	if row := scienceRowFor(t, parallel, 20172); row.Intermediate != 17 {
		t.Fatalf("overlapping datacore row = %+v, want 17", row)
	}
	if len(parallel.Edges) != 4 || len(scienceEdges(parallel)) != 3 {
		t.Fatalf("parallel edges = %+v", parallel.Edges)
	}
}

func TestAttachScienceUsesActualGrossLineRuns(t *testing.T) {
	data := fixtureScienceData()
	layout := &Layout{
		Steps: []Step{{Key: "intermediate:11400:blueprint:11401:branch", ProductID: 11400, RecipeID: 11401,
			Kind: "blueprint", DecryptorID: 34201}},
		Lines: []GrossLine{
			{StepKey: "intermediate:11400:blueprint:11401:branch", Runs: 3},
			{StepKey: "intermediate:11400:blueprint:11401:branch", Runs: 1},
		},
	}
	if err := attachScience(context.Background(), newScienceTestTx(data), layout); err != nil {
		t.Fatal(err)
	}
	req := layout.Science[0]
	// Per line: ceil(3/2)=2 and ceil(1/2)=1 copies, never pooled ceil(4/2)=2.
	if req.RequiredCopies != 3 || req.SpareRuns != 2 || req.RunsPerCopy != 2 || req.Attempts != 9 ||
		req.SourceRuns != 9 || req.InventionSeconds != 9*63900 {
		t.Fatalf("variable line science = %+v", req)
	}
	scienceNear(t, "variable expected attempts", req.ExpectedAttempts, 3/.36)
	scienceNear(t, "variable expected successes", req.ExpectedSuccesses, 9*.36)
	materials := scienceMaterialsByType(req.Materials)
	if materials[20172].Quantity != 18 || materials[20172].PerAttempt != 2 || materials[34201].Quantity != 9 {
		t.Fatalf("variable materials = %+v", req.Materials)
	}
}

func TestAttachScienceRawInventionEfficiencyAndEffectiveStepOverride(t *testing.T) {
	data := fixtureScienceData()
	layout := &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 11400, RecipeID: 11401, Kind: "blueprint",
			ME: 5, TE: 9}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 11400, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(data), layout); err != nil {
		t.Fatal(err)
	}
	req := layout.Science[0]
	if req.ME != 2 || req.TE != 4 || req.EffectiveME != 5 || req.EffectiveTE != 9 {
		t.Fatalf("base raw/effective efficiency = %+v", req)
	}

	layout = &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 11400, RecipeID: 11401, Kind: "blueprint",
			DecryptorID: 34201, ME: 5, TE: 9}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 11400, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(data), layout); err != nil {
		t.Fatal(err)
	}
	req = layout.Science[0]
	if req.ME != 4 || req.TE != 14 || req.EffectiveME != 5 || req.EffectiveTE != 9 {
		t.Fatalf("decryptor raw/effective efficiency = %+v", req)
	}
}

func TestAttachScienceTenguRelicOrigins(t *testing.T) {
	data := fixtureScienceData()
	tx := newScienceTestTx(data)
	layout := &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 29984, RecipeID: 29985, Kind: "blueprint"}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 29984, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), tx, layout); err != nil {
		t.Fatal(err)
	}
	if len(layout.Science) != 1 {
		t.Fatalf("Tengu ambiguous science = %+v", layout.Science)
	}
	req := layout.Science[0]
	if req.Warning == "" || !strings.Contains(req.Warning, "Multiple invention origins") ||
		req.Relic != true || req.CanCopy || req.OriginID != 0 || req.Mode != "" ||
		req.Attempts != 0 || len(req.Materials) != 0 || len(scienceEdges(layout)) != 0 || len(layout.Rows) != 0 {
		t.Fatalf("Tengu ambiguous requirement = %+v edges=%+v rows=%+v", req, layout.Edges, layout.Rows)
	}

	// Explicit intact relic.
	layout = &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 29984, RecipeID: 29985, Kind: "blueprint", OriginID: 30752}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 29984, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(data), layout); err != nil {
		t.Fatal(err)
	}
	req = layout.Science[0]
	if req.Mode != "invent" || req.OriginID != 30752 || !req.Relic || req.CanCopy || req.Warning != "" {
		t.Fatalf("Intact identity = %+v", req)
	}
	if req.RunsPerCopy != 20 || req.RequiredCopies != 1 || req.SpareRuns != 19 || req.Attempts != 4 ||
		req.SourceRuns != 0 || req.InventionSeconds != 4*3600 || req.ME != 2 || req.TE != 4 {
		t.Fatalf("Intact quantities = %+v", req)
	}
	scienceNear(t, "Intact probability", req.Probability, .26)
	scienceNear(t, "Intact expected attempts", req.ExpectedAttempts, 1/.26)
	scienceNear(t, "Intact expected successes", req.ExpectedSuccesses, 4*.26)
	materials := scienceMaterialsByType(req.Materials)
	if len(materials) != 3 || materials[20412].Quantity != 12 || materials[20424].Quantity != 12 ||
		materials[30752].PerAttempt != 1 || materials[30752].Quantity != 4 {
		t.Fatalf("Intact materials = %+v", req.Materials)
	}
	scienceNear(t, "relic expected", materials[30752].Expected, 1/.26)
	if len(scienceEdges(layout)) != 3 {
		t.Fatalf("Intact edges = %+v", layout.Edges)
	}

	// Wrecked relic with Accelerant on two parallel lines.
	layout = &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 29984, RecipeID: 29985, Kind: "blueprint",
			OriginID: 30754, DecryptorID: 34201}},
		Lines: []GrossLine{
			{StepKey: "target:1", ProductID: 29984, TargetID: 1, Runs: 1},
			{StepKey: "target:1", ProductID: 29984, TargetID: 1, Runs: 1},
		},
	}
	if err := attachScience(context.Background(), newScienceTestTx(data), layout); err != nil {
		t.Fatal(err)
	}
	req = layout.Science[0]
	scienceNear(t, "Wrecked probability", req.Probability, .168)
	scienceNear(t, "Wrecked expected attempts", req.ExpectedAttempts, 2/.168)
	scienceNear(t, "Wrecked expected successes", req.ExpectedSuccesses, 12*.168)
	if req.RunsPerCopy != 4 || req.RequiredCopies != 2 || req.SpareRuns != 6 || req.Attempts != 12 ||
		req.SourceRuns != 0 || req.InventionSeconds != 12*3600 || req.ME != 4 || req.TE != 14 {
		t.Fatalf("Wrecked quantities = %+v", req)
	}
	materials = scienceMaterialsByType(req.Materials)
	if len(materials) != 4 || materials[20412].Quantity != 36 || materials[20424].Quantity != 36 ||
		materials[34201].Quantity != 12 || materials[30754].Quantity != 12 || materials[30754].PerAttempt != 1 {
		t.Fatalf("Wrecked materials = %+v", req.Materials)
	}
	scienceNear(t, "Wrecked decryptor expected", materials[34201].Expected, 2/.168)
	scienceNear(t, "Wrecked relic expected", materials[30754].Expected, 2/.168)

	// A relic cannot be copied.
	layout = &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 29984, RecipeID: 29985, Kind: "blueprint",
			OriginID: 30752, ScienceMode: "copy"}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 29984, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(data), layout); err != nil {
		t.Fatal(err)
	}
	req = layout.Science[0]
	if req.Mode != "copy" || !req.Relic || req.CanCopy || !strings.Contains(req.Warning, "copied") ||
		req.Attempts != 0 || len(req.Materials) != 0 || len(scienceEdges(layout)) != 0 {
		t.Fatalf("relic copy mode = %+v", req)
	}
}

func TestAttachScienceCopyExistingAndMissingData(t *testing.T) {
	data := fixtureScienceData()
	// Copy mode plans one-run source copies and their work seconds.
	layout := &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 11400, RecipeID: 11401, Kind: "blueprint",
			ScienceMode: "copy"}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 11400, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(data), layout); err != nil {
		t.Fatal(err)
	}
	req := layout.Science[0]
	if req.Mode != "copy" || req.OriginID != 691 || !req.CanCopy || req.Warning != "" ||
		req.SourceRuns != 4 || req.CopySeconds != 4*4800 || req.InventionSeconds != 4*63900 ||
		req.Attempts != 4 || req.RunsPerCopy != 1 {
		t.Fatalf("copy mode requirement = %+v", req)
	}
	if materials := scienceMaterialsByType(req.Materials); len(materials) != 2 || materials[691].TypeID != 0 {
		t.Fatalf("copy mode materials = %+v", req.Materials)
	}
	if len(scienceEdges(layout)) != 2 {
		t.Fatalf("copy mode edges = %+v", layout.Edges)
	}

	// Existing output copies skip calculation, sourcing and consumables.
	layout = &Layout{
		Rows: []Requirement{{TypeID: 34, Intermediate: 100}},
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 11400, RecipeID: 11401, Kind: "blueprint",
			ScienceMode: "existing", ME: 5, TE: 9}},
		Edges: []Edge{{ConsumerKey: "target:1", ProductID: 34, Quantity: 100}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 11400, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(data), layout); err != nil {
		t.Fatal(err)
	}
	req = layout.Science[0]
	if req.Mode != "existing" || req.OriginID != 691 || req.Warning != "" || req.Attempts != 0 ||
		req.RequiredCopies != 0 || req.RunsPerCopy != 0 || req.SourceRuns != 0 || req.CopySeconds != 0 ||
		req.InventionSeconds != 0 || req.ME != 5 || req.TE != 9 || req.EffectiveME != 5 || req.EffectiveTE != 9 ||
		len(req.Materials) != 0 ||
		len(scienceEdges(layout)) != 0 || len(layout.Rows) != 1 || len(layout.Edges) != 1 {
		t.Fatalf("existing requirement = %+v", req)
	}

	// Reconcile the source gate: even a metadata-less published origin with
	// valid chance/materials gets gross Buy edges and science-only rows.
	noMetadataOverlap := fixtureScienceData()
	noMetadataOverlap.blueprints = noMetadataOverlap.blueprints[1:]
	noMetadataOverlap.activities = noMetadataOverlap.activities[2:]
	layout = &Layout{
		Rows:  []Requirement{{TypeID: 20172, Intermediate: 5}},
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 11400, RecipeID: 11401, Kind: "blueprint"}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 11400, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(noMetadataOverlap), layout); err != nil {
		t.Fatal(err)
	}
	if len(scienceEdges(layout)) != 2 {
		t.Fatalf("metadata-less Buy edges = %+v", layout.Edges)
	}
	// Overlapping science quantities aggregate into the existing gross row
	// exactly like metadata-backed origins; a new row is added when absent.
	if row := scienceRowFor(t, layout, 20172); row.Intermediate != 13 {
		t.Fatalf("aggregated gross row = %+v, want 13", row)
	}
	if row := scienceRowFor(t, layout, 20424); row.Intermediate != 8 {
		t.Fatalf("new science-only row = %+v", row)
	}

	// Missing invention materials fail closed: warn without imaginary numbers,
	// material rows or edges.
	noMaterials := fixtureScienceData()
	noMaterials.materials = nil
	layout = &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 11400, RecipeID: 11401, Kind: "blueprint"}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 11400, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(noMaterials), layout); err != nil {
		t.Fatal(err)
	}
	req = layout.Science[0]
	if !strings.Contains(req.Warning, "materials") || req.Attempts != 0 || req.InventionSeconds != 0 ||
		req.Probability != 0 || req.BaseProbability != 0 || req.RequiredCopies != 0 ||
		len(req.Materials) != 0 || len(scienceEdges(layout)) != 0 || len(layout.Rows) != 0 {
		t.Fatalf("missing materials requirement = %+v edges=%+v rows=%+v", req, layout.Edges, layout.Rows)
	}

	// Missing invention time alone still exposes confirmed chance, attempts
	// and consumables on every view; only the unknown duration is suppressed.
	noTime := fixtureScienceData()
	noTime.blueprints[0].Invention = 0
	for i := range noTime.activities {
		if noTime.activities[i].ID == 691 && noTime.activities[i].Activity == "invention" {
			noTime.activities = append(noTime.activities[:i], noTime.activities[i+1:]...)
			break
		}
	}
	layout = &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 11400, RecipeID: 11401, Kind: "blueprint"}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 11400, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(noTime), layout); err != nil {
		t.Fatal(err)
	}
	req = layout.Science[0]
	if !strings.Contains(req.Warning, "time") || req.InventionSeconds != 0 || req.Attempts != 4 ||
		req.Probability != .30 || len(req.Materials) != 2 || len(scienceEdges(layout)) != 2 ||
		len(layout.Rows) != 2 {
		t.Fatalf("missing time requirement = %+v edges=%+v rows=%+v", req, layout.Edges, layout.Rows)
	}

	// Unavailable decryptor attributes are an explicit warning, not neutral
	// modifiers.
	badDecryptor := fixtureScienceData()
	badDecryptor.decryptors[0].RunsDeltaMissing = true
	layout = &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 11400, RecipeID: 11401, Kind: "blueprint",
			DecryptorID: 34201}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 11400, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(badDecryptor), layout); err != nil {
		t.Fatal(err)
	}
	req = layout.Science[0]
	if !strings.Contains(req.Warning, "decryptor") || req.Attempts != 0 || len(req.Materials) != 0 ||
		len(scienceEdges(layout)) != 0 {
		t.Fatalf("unavailable decryptor requirement = %+v", req)
	}

	// Copy mode with unknown source copy runs keeps invention quantities but
	// reports the missing copying constraint without fabricating copy seconds.
	noCopyRuns := fixtureScienceData()
	noCopyRuns.blueprints[0].MaxProductionLimit = 0
	layout = &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 11400, RecipeID: 11401, Kind: "blueprint",
			ScienceMode: "copy"}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 11400, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(noCopyRuns), layout); err != nil {
		t.Fatal(err)
	}
	req = layout.Science[0]
	if !strings.Contains(req.Warning, "copy runs") || req.CopySeconds != 0 || req.Attempts != 4 ||
		req.SourceRuns != 4 || len(req.Materials) != 2 || len(scienceEdges(layout)) != 2 {
		t.Fatalf("copy runs unavailable requirement = %+v", req)
	}

	// A reaction source is never copyable even when malformed activity rows
	// pretend it has copying time.
	layout = &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 92001, RecipeID: 91001, Kind: "blueprint",
			OriginID: 40001, ScienceMode: "copy"}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 92001, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(data), layout); err != nil {
		t.Fatal(err)
	}
	req = layout.Science[0]
	if req.CanCopy || !strings.Contains(req.Warning, "copied") || req.Attempts != 0 ||
		len(req.Materials) != 0 || len(scienceEdges(layout)) != 0 {
		t.Fatalf("reaction source copy mode = %+v", req)
	}

	// A valid published origin with an invention edge, chance and materials is
	// sufficient without blueprint/activity metadata: keep the estimate, warn
	// about unknown time, and do not assume the source can be copied.
	noMetadata := fixtureScienceData()
	noMetadata.blueprints = noMetadata.blueprints[1:]
	noMetadata.activities = noMetadata.activities[2:]
	layout = &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 11400, RecipeID: 11401, Kind: "blueprint"}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 11400, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(noMetadata), layout); err != nil {
		t.Fatal(err)
	}
	req = layout.Science[0]
	if req.OriginID != 691 || req.Mode != "invent" || req.CanCopy || req.Relic ||
		!strings.Contains(req.Warning, "time") || req.InventionSeconds != 0 || req.CopySeconds != 0 ||
		req.Attempts != 4 || req.RunsPerCopy != 1 || req.RequiredCopies != 1 ||
		req.SourceRuns != 4 || len(req.Materials) != 2 || len(scienceEdges(layout)) != 2 ||
		len(layout.Rows) != 2 {
		t.Fatalf("source metadata missing = %+v edges=%+v rows=%+v", req, layout.Edges, layout.Rows)
	}

	// A selected origin that is missing or unpublished stays fail-closed.
	missingOrigin := fixtureScienceData()
	missingOrigin.origins = missingOrigin.origins[1:]
	layout = &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 11400, RecipeID: 11401, Kind: "blueprint",
			OriginID: 691}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 11400, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(missingOrigin), layout); err != nil {
		t.Fatal(err)
	}
	req = layout.Science[0]
	if !strings.Contains(req.Warning, "origin is unavailable") || req.Attempts != 0 ||
		req.BaseProbability != 0 || len(req.Materials) != 0 || len(scienceEdges(layout)) != 0 || len(layout.Rows) != 0 {
		t.Fatalf("unpublished selected origin = %+v edges=%+v rows=%+v", req, layout.Edges, layout.Rows)
	}

	// A missing or invalid chance fails closed: no chance, attempts or rows.
	badChance := fixtureScienceData()
	badChance.origins[0].Probability = 0
	layout = &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 11400, RecipeID: 11401, Kind: "blueprint"}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 11400, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(badChance), layout); err != nil {
		t.Fatal(err)
	}
	req = layout.Science[0]
	if !strings.Contains(req.Warning, "probability") || req.Probability != 0 || req.BaseProbability != 0 ||
		req.Attempts != 0 || len(req.Materials) != 0 || len(scienceEdges(layout)) != 0 || len(layout.Rows) != 0 {
		t.Fatalf("missing chance = %+v edges=%+v rows=%+v", req, layout.Edges, layout.Rows)
	}

	// A non-inventable blueprint produces no science row and no consumables.
	layout = &Layout{
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 587, RecipeID: 691, Kind: "blueprint"}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 587, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(data), layout); err != nil {
		t.Fatal(err)
	}
	if len(layout.Science) != 0 || len(layout.Edges) != 0 || len(layout.Rows) != 0 {
		t.Fatalf("non-inventable science = %+v", layout.Science)
	}

	// Checked aggregation overflow is a failure, not a truncated purchase row.
	overflow := &Layout{
		Rows:  []Requirement{{TypeID: 20172, Intermediate: math.MaxInt64}},
		Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 11400, RecipeID: 11401, Kind: "blueprint"}},
		Lines: []GrossLine{{StepKey: "target:1", ProductID: 11400, TargetID: 1, Runs: 1}},
	}
	if err := attachScience(context.Background(), newScienceTestTx(data), overflow); err == nil ||
		!strings.Contains(err.Error(), "overflow") {
		t.Fatalf("science row overflow error = %v", err)
	}
}

func TestScienceReferenceFactsSharedPassesMatchStandalone(t *testing.T) {
	data := fixtureScienceData()
	makeLayout := func(includeRelic bool, runs ...int64) *Layout {
		layout := &Layout{
			Rows: []Requirement{{TypeID: 20172, Intermediate: 2}},
			Steps: []Step{{Key: "target:1", TargetID: 1, ProductID: 11400, RecipeID: 11401,
				Kind: "blueprint", DecryptorID: 34201, ME: 4, TE: 14}},
		}
		for i, run := range runs {
			layout.Lines = append(layout.Lines, GrossLine{StepKey: "target:1", LineKey: lineKey(int64(i)),
				ProductID: 11400, TargetID: 1, Runs: run})
		}
		if includeRelic {
			layout.Steps = append(layout.Steps, Step{Key: "intermediate:29984", ProductID: 29984, RecipeID: 29985,
				Kind: "blueprint", OriginID: 30752, ME: 2, TE: 4})
			layout.Lines = append(layout.Lines, GrossLine{StepKey: "intermediate:29984", LineKey: "slot:0",
				ProductID: 29984, Runs: 1})
		}
		return layout
	}
	buildPair := func(includeRelic bool, runs ...int64) (*Layout, *Layout) {
		standalone := makeLayout(includeRelic, runs...)
		tx := newScienceTestTx(data)
		if err := attachScience(context.Background(), tx, standalone); err != nil {
			t.Fatal(err)
		}
		if tx.queries["origins"] != 1 || tx.queries["blueprints"] != 1 || tx.queries["activities"] != 1 ||
			tx.queries["materials"] != 1 || tx.queries["decryptors"] != 1 {
			t.Fatalf("standalone queries = %+v", tx.queries)
		}
		return standalone, makeLayout(includeRelic, runs...)
	}

	grossStandalone, gross := buildPair(true, 3, 1)
	stockStandalone, stock := buildPair(false, 2)
	liveStandalone, live := buildPair(false, 1, 1)

	sharedTx := newScienceTestTx(data)
	facts, err := loadScienceReferenceFacts(context.Background(), sharedTx, gross)
	if err != nil {
		t.Fatal(err)
	}
	for _, layout := range []*Layout{gross, stock, live} {
		if err := attachScienceFacts(layout, facts); err != nil {
			t.Fatal(err)
		}
	}
	wantQueries := map[string]int{"origins": 1, "blueprints": 1, "activities": 1, "materials": 1, "decryptors": 1}
	if !reflect.DeepEqual(sharedTx.queries, wantQueries) {
		t.Fatalf("shared reference queries = %+v, want %+v", sharedTx.queries, wantQueries)
	}
	for name, pair := range map[string][2]*Layout{
		"gross": {grossStandalone, gross},
		"stock": {stockStandalone, stock},
		"live":  {liveStandalone, live},
	} {
		if !reflect.DeepEqual(pair[0], pair[1]) {
			t.Fatalf("%s shared science differs from standalone:\nstandalone=%+v\nshared=%+v",
				name, pair[0], pair[1])
		}
	}

	// Each pass keeps its own line budgets and quantities while the gross
	// layout carries a superset of blueprint steps.
	if len(gross.Science) != 2 || len(stock.Science) != 1 || len(live.Science) != 1 {
		t.Fatalf("science counts gross=%d stock=%d live=%d",
			len(gross.Science), len(stock.Science), len(live.Science))
	}
	wantAttempts := []int64{9, 3, 6}
	for i, layout := range []*Layout{gross, stock, live} {
		req := layout.Science[0]
		if req.StepKey != "target:1" || req.Attempts != wantAttempts[i] || req.RequiredCopies == 0 ||
			scienceMaterialsByType(req.Materials)[20172].Quantity != wantAttempts[i]*2 ||
			scienceMaterialsByType(req.Materials)[34201].Quantity != wantAttempts[i] {
			t.Fatalf("pass %d science = %+v", i, req)
		}
	}

	// Facts loaded from a narrower pass cannot silently cover a wider layout.
	partialTx := newScienceTestTx(data)
	partialFacts, err := loadScienceReferenceFacts(context.Background(), partialTx, makeLayout(false, 1))
	if err != nil {
		t.Fatal(err)
	}
	if err := attachScienceFacts(makeLayout(true, 1), partialFacts); err == nil ||
		!strings.Contains(err.Error(), "do not cover") {
		t.Fatalf("uncovered blueprint error = %v", err)
	}
	noDecryptor := makeLayout(false, 1)
	noDecryptor.Steps[0].DecryptorID = 0
	noDecryptorFacts, err := loadScienceReferenceFacts(context.Background(), newScienceTestTx(data), noDecryptor)
	if err != nil {
		t.Fatal(err)
	}
	if err := attachScienceFacts(makeLayout(false, 1), noDecryptorFacts); err == nil ||
		!strings.Contains(err.Error(), "decryptor") {
		t.Fatalf("uncovered decryptor error = %v", err)
	}
}
