package inteltag

import (
	"bytes"
	_ "embed"
	"encoding/gob"
	"fmt"
	"github.com/klauspost/compress/gzip"
	"io"
)

const maxModelBytes = 32 << 20 // 32 MiB uncompressed ceiling

// modelFile is a model as it is saved: the labels, the transition
// scores, and each feature's scores over the labels.
type modelFile struct {
	Labels []string
	Trans  [][]float32
	W      map[string][]float32
}

// Save writes the model, gzipped.
func (m *Model) Save(w io.Writer) error {
	zw := gzip.NewWriter(w)
	if err := gob.NewEncoder(zw).Encode(modelFile{Labels: m.Labels, Trans: m.Trans, W: m.W}); err != nil {
		return err
	}
	return zw.Close()
}

// Load reads a model Save wrote. The caller sets its Lexicon.
func Load(r io.Reader) (*Model, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	lr := io.LimitReader(zr, maxModelBytes+1)
	var f modelFile
	if err := gob.NewDecoder(lr).Decode(&f); err != nil {
		return nil, err
	}
	if lr.(*io.LimitedReader).N <= 0 {
		return nil, fmt.Errorf("inteltag: model exceeds %d bytes", maxModelBytes)
	}
	L := len(f.Labels)
	if L == 0 {
		return nil, fmt.Errorf("inteltag: model has no labels")
	}
	if len(f.Trans) != L+1 {
		return nil, fmt.Errorf("inteltag: transition rows %d, want %d", len(f.Trans), L+1)
	}
	for i, row := range f.Trans {
		if len(row) != L {
			return nil, fmt.Errorf("inteltag: transition row %d has %d cols, want %d", i, len(row), L)
		}
	}
	for k, w := range f.W {
		if len(w) != L {
			return nil, fmt.Errorf("inteltag: weight %q has %d cols, want %d", k, len(w), L)
		}
	}
	return &Model{Labels: f.Labels, Trans: f.Trans, W: f.W}, nil
}

// The model the site reads with: trained outside this repository on
// synthetic reports only, and replaced by a release like any other
// file. INTEL_TAGGER_WEIGHTS points the site at another one to try.
//
//go:embed tagger.gob.gz
var defaultModel []byte

// Default loads the embedded model.
func Default() (*Model, error) {
	return Load(bytes.NewReader(defaultModel))
}

// TagWith labels a report's text with lex as the name lists, so one
// loaded model can serve readers with different lists at once.
func (m *Model) TagWith(text string, lex Lexicon) []Span {
	toks := Tokenize(text)
	return m.Spans(toks, m.Decode(Features(toks, lex)))
}
