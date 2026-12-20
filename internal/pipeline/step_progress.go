package pipeline

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strconv"
	"strings"
)

// StepProgressLines collapses the advisory gross production lines into one
// manual-progress entry per step, preserving first-seen order. Suggested
// split counts, line caps and per-slot work are deliberately not identity:
// a re-split with the same total runs keeps the same aggregate signature.
func StepProgressLines(lines []GrossLine) []GrossLine {
	if len(lines) == 0 {
		return nil
	}
	type aggregate struct {
		stepKey      string
		rawSignature string
		productID    int64
		targetID     int64
		runs         int64
		output       int64
		seconds      int64
	}
	groups := make([]aggregate, 0, len(lines))
	indexByStep := make(map[string]int, len(lines))
	for _, line := range lines {
		index, ok := indexByStep[line.StepKey]
		if !ok {
			indexByStep[line.StepKey] = len(groups)
			groups = append(groups, aggregate{
				stepKey:      line.StepKey,
				rawSignature: line.Signature,
				productID:    line.ProductID,
				targetID:     line.TargetID,
				runs:         line.Runs,
				output:       line.Output,
				seconds:      line.Seconds,
			})
			continue
		}
		step := &groups[index]
		step.runs = stepSum(step.runs, line.Runs)
		step.output = stepSum(step.output, line.Output)
		step.seconds = stepSum(step.seconds, line.Seconds)
	}
	out := make([]GrossLine, len(groups))
	for i, group := range groups {
		out[i] = GrossLine{
			StepKey:   group.stepKey,
			LineKey:   "step",
			Signature: stepProgressSignature(group.stepKey, group.rawSignature, group.runs),
			ProductID: group.productID,
			TargetID:  group.targetID,
			Slot:      0,
			Runs:      group.runs,
			Output:    group.output,
			Seconds:   group.seconds,
		}
	}
	return out
}

func stepSum(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	if b < 0 && a < math.MinInt64-b {
		return math.MinInt64
	}
	return a + b
}

func stepProgressSignature(stepKey, rawSignature string, totalRuns int64) string {
	tokens := make([]string, 0, 16)
	if rawSignature != "" {
		for _, token := range strings.Split(rawSignature, ";") {
			token = strings.TrimSpace(token)
			if token == "" {
				continue
			}
			key, _, hasValue := strings.Cut(token, "=")
			if hasValue && stepSignatureKeyExcluded(key) {
				continue
			}
			tokens = append(tokens, token)
		}
	}
	if len(tokens) == 0 {
		tokens = append(tokens, "gross:v1", "step="+stepKey)
	}
	tokens = append(tokens, "runs_total="+strconv.FormatInt(totalRuns, 10))
	signature := strings.Join(tokens, ";")
	if len(signature) > 512 {
		sum := sha256.Sum256([]byte(signature))
		return "gross-step:v1:" + hex.EncodeToString(sum[:])
	}
	return signature
}

// stepSignatureKeyExcluded drops the per-line split fields present in current
// gross line signatures; the aggregate signature records total runs instead.
func stepSignatureKeyExcluded(key string) bool {
	switch strings.TrimSpace(key) {
	case "runs_per_line", "lines", "max_runs", "runs":
		return true
	}
	return false
}
