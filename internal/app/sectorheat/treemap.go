package sectorheat

import (
	"math"
	"sort"
)

// rect is one laid-out box in the layout's own units.
type rect struct{ X, Y, W, H float64 }

// squarify lays weights out in r as a squarified treemap (Bruls,
// Huijsing and van Wijk): rows of boxes along the shorter side, each
// row closed when adding the next box would make the worst aspect
// ratio in it worse. The result is in the input's order; weights at or
// under zero get an empty box. Ties keep their input order, so one set
// of weights always lays out the same way.
func squarify(weights []float64, r rect) []rect {
	out := make([]rect, len(weights))
	idx := make([]int, 0, len(weights))
	total := 0.0
	for i, w := range weights {
		if w > 0 {
			idx = append(idx, i)
			total += w
		}
	}
	if total <= 0 || r.W <= 0 || r.H <= 0 {
		return out
	}
	sort.SliceStable(idx, func(a, b int) bool { return weights[idx[a]] > weights[idx[b]] })
	scale := r.W * r.H / total
	areas := make([]float64, len(idx))
	for k, i := range idx {
		areas[k] = weights[i] * scale
	}
	free := r
	start := 0
	for start < len(areas) {
		side := math.Min(free.W, free.H)
		end := start + 1
		for end < len(areas) && worst(areas[start:end+1], side) <= worst(areas[start:end], side) {
			end++
		}
		row := areas[start:end]
		sum := 0.0
		for _, a := range row {
			sum += a
		}
		if free.W >= free.H {
			// A column on the left, as wide as the row needs.
			colW := sum / free.H
			y := free.Y
			for k, a := range row {
				h := a / colW
				out[idx[start+k]] = rect{X: free.X, Y: y, W: colW, H: h}
				y += h
			}
			free.X += colW
			free.W -= colW
		} else {
			// A row along the top, as tall as the row needs.
			rowH := sum / free.W
			x := free.X
			for k, a := range row {
				w := a / rowH
				out[idx[start+k]] = rect{X: x, Y: free.Y, W: w, H: rowH}
				x += w
			}
			free.Y += rowH
			free.H -= rowH
		}
		start = end
	}
	return out
}

// worst is the largest aspect ratio among a row's boxes laid along a
// side of the given length.
func worst(row []float64, side float64) float64 {
	sum, lo, hi := 0.0, math.Inf(1), 0.0
	for _, a := range row {
		sum += a
		lo = math.Min(lo, a)
		hi = math.Max(hi, a)
	}
	if sum <= 0 || lo <= 0 {
		return math.Inf(1)
	}
	s2, sum2 := side*side, sum*sum
	return math.Max(s2*hi/sum2, sum2/(s2*lo))
}
