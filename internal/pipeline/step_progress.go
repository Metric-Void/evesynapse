package pipeline

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strings"
)

// StepProgressLines collapses the advisory gross production lines into one
// manual-progress entry per step, preserving first-seen order. Suggested
// split counts, line caps, per-slot work and the total quantity are
// deliberately not identity: a re-split or quantity-only edit keeps the same
// aggregate signature so manual progress survives it.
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
			Signature: stepProgressSignature(group.stepKey, group.rawSignature),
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

func stepProgressSignature(stepKey, rawSignature string) string {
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
	signature := strings.Join(tokens, ";")
	if len(signature) > 512 {
		sum := sha256.Sum256([]byte(signature))
		return "gross-step:v1:" + hex.EncodeToString(sum[:])
	}
	return signature
}

// stepSignatureKeyExcluded drops the per-line split and quantity fields present
// in current gross line signatures. Quantity is not part of a step definition:
// changing only how many runs are needed must keep the same manual progress.
func stepSignatureKeyExcluded(key string) bool {
	switch strings.TrimSpace(key) {
	case "runs_per_line", "lines", "max_runs", "runs", "runs_total":
		return true
	}
	return false
}

// StepSignatureMatches reports whether stored identifies the current step
// definition. Current aggregate signatures omit quantity. Rows written before
// that correction appended runs_total=<N>; that token is the only difference
// recognised as the same definition so existing jobs keep their manual marks
// on read without rewriting stored rows. Route, recipe, ME/TE, factor, site,
// origin and other definition changes still do not match. Oversized legacy
// signatures were hashed together with runs_total, so they cannot be reduced
// to their definition and are preserved as history rather than classified
// against a current step.
func StepSignatureMatches(current, stored string) bool {
	if current == "" || stored == "" {
		return false
	}
	if current == stored {
		return true
	}
	if strings.HasPrefix(current, "gross-step:v1:") || strings.HasPrefix(stored, "gross-step:v1:") {
		return false
	}
	storedBase, hadQuantity := stepSignatureWithoutQuantity(stored)
	if !hadQuantity {
		return false
	}
	currentBase, _ := stepSignatureWithoutQuantity(current)
	return storedBase == currentBase
}

func stepSignatureWithoutQuantity(signature string) (string, bool) {
	tokens := make([]string, 0, 16)
	hadQuantity := false
	for _, raw := range strings.Split(signature, ";") {
		token := strings.TrimSpace(raw)
		if token == "" {
			continue
		}
		key, _, hasValue := strings.Cut(token, "=")
		if hasValue && strings.TrimSpace(key) == "runs_total" {
			hadQuantity = true
			continue
		}
		tokens = append(tokens, token)
	}
	return strings.Join(tokens, ";"), hadQuantity
}
