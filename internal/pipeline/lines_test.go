package pipeline

import (
	"reflect"
	"testing"
)

func TestSplitRuns(t *testing.T) {
	got, err := SplitRuns(23, 10)
	if err != nil || !reflect.DeepEqual(got, []int64{10, 10, 3}) {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, v := range [][2]int64{{-1, 1}, {1, 0}, {100001, 1}} {
		if _, err := SplitRuns(v[0], v[1]); err == nil {
			t.Fatalf("accepted %v", v)
		}
	}
}
