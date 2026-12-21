package pipeline

import (
	"math"
	"strconv"
	"strings"
)

// MaxGrossLines bounds the addressable plan lines in one job. Exceeding it is
// an error rather than a silently truncated shopping list.
const MaxGrossLines = 2000

// Layout is one job's gross plan: aggregate rows, selected routes, logical
// work lines and the dependency graph that produced them.
type Layout struct {
	Rows               []Requirement
	Routes             []Route
	IntermediateRoutes []Route
	Lines              []GrossLine
	Steps              []Step
	Edges              []Edge
	Science            []ScienceRequirement
}

// Step is one gross production job group. Its key matches the StepKey of the
// gross lines it owns. Need/Output/Surplus describe the whole step; Runs is
// the total runs across its lines.
type Step struct {
	Key             string
	TargetID        int64
	ProductID       int64
	RecipeID        int64
	Runs            int64
	Output          int64
	Need            int64
	Surplus         int64
	MaxRunsPerLine  int64
	ME              int64
	TE              int64
	Seconds         int64
	DecryptorID     int64
	OriginID        int64
	Kind            string
	Source          string
	MESource        string
	TESource        string
	CapSource       string
	DecryptorSource string
	OriginSource    string
	ScienceMode     string
	Site            Site
	Root            bool
	TargetIDs       []int64
	// Unrefined is set when this step produces the logical normal product
	// through its paired unrefined formula plus instantaneous reprocessing.
	// Pair retains the logical normal product/formula identity while RecipeID
	// is the actual raw formula that runs.
	Unrefined *UnrefinedBatch
}

// Edge is one consumption dependency. An empty ProducerKey means the input is
// bought; DestinationID is the consuming step's production site.
type Edge struct {
	ConsumerKey   string
	ProducerKey   string
	ProductID     int64
	Quantity      int64
	DestinationID int64
	Science       bool
	// LineQuantities are the consumer step's actual per-line rounded input
	// quantities summed into Quantity, in that step's line order. They are
	// omitted for science edges and for synthetic fixtures without line data.
	LineQuantities []int64
}

// GrossLine is one addressable gross production line. Output is the line's
// total output units (Runs times the recipe's output per run). TargetID is
// zero for shared intermediate made lines.
type GrossLine struct {
	StepKey   string
	LineKey   string
	Signature string
	ProductID int64
	TargetID  int64
	Slot      int64
	Runs      int64
	Output    int64
	Seconds   int64
}

// lineConfig is only the canonical signature input; no calculation engine
// state lives here anymore.
type lineConfig struct {
	Route              Route
	Recipe             Recipe
	FactorNumerator    int64
	FactorDenominator  int64
	MaxRunsPerLine     int64
	BaseSeconds        int64
	MaterialEfficiency int64
	TimeEfficiency     int64
	Decryptor          int64 // -1 none, 0 explicit no decryptor, >0 type ID
}

func checkedMul(a, b int64) (int64, bool) {
	if a < 0 || b < 0 || (a != 0 && b > math.MaxInt64/a) {
		return 0, false
	}
	return a * b, true
}

func rootStepKey(targetID int64) string {
	return "target:" + strconv.FormatInt(targetID, 10)
}

func lineKey(slot int64) string {
	return "slot:" + strconv.FormatInt(slot, 10)
}

func decryptorSetting(decryptor int64) string {
	if decryptor < 0 {
		return "none"
	}
	return strconv.FormatInt(decryptor, 10)
}

// signature is deliberately derived only from recipe, split and settings.
// Position, names, prices, priorities, SDE durations and wall-clock time are
// excluded so manual progress survives unrelated edits but not a definition
// change or re-split.
func rootSignature(cfg lineConfig, runsPerLine, lines int64) string {
	return strings.Join([]string{
		"gross:v1",
		"root",
		"product=" + strconv.FormatInt(cfg.Recipe.ProductID, 10),
		"recipe=" + cfg.Route.Kind + ":" + strconv.FormatInt(cfg.Route.RecipeID, 10),
		"per_run=" + strconv.FormatInt(cfg.Recipe.Output, 10),
		"me=" + strconv.FormatInt(cfg.MaterialEfficiency, 10),
		"te=" + strconv.FormatInt(cfg.TimeEfficiency, 10),
		"factor=" + strconv.FormatInt(cfg.FactorNumerator, 10) + "/" + strconv.FormatInt(cfg.FactorDenominator, 10),
		"decryptor=" + decryptorSetting(cfg.Decryptor),
		"runs_per_line=" + strconv.FormatInt(runsPerLine, 10),
		"lines=" + strconv.FormatInt(lines, 10),
	}, ";")
}

func intermediateSignature(cfg lineConfig, runs int64) string {
	return strings.Join([]string{
		"gross:v1",
		"intermediate",
		"product=" + strconv.FormatInt(cfg.Recipe.ProductID, 10),
		"recipe=" + cfg.Route.Kind + ":" + strconv.FormatInt(cfg.Route.RecipeID, 10),
		"per_run=" + strconv.FormatInt(cfg.Recipe.Output, 10),
		"me=" + strconv.FormatInt(cfg.MaterialEfficiency, 10),
		"te=" + strconv.FormatInt(cfg.TimeEfficiency, 10),
		"factor=" + strconv.FormatInt(cfg.FactorNumerator, 10) + "/" + strconv.FormatInt(cfg.FactorDenominator, 10),
		"decryptor=" + decryptorSetting(cfg.Decryptor),
		"max_runs=" + strconv.FormatInt(cfg.MaxRunsPerLine, 10),
		"runs=" + strconv.FormatInt(runs, 10),
	}, ";")
}
