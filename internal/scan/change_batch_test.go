package scan

import (
	"errors"
	"reflect"
	"strconv"
	"testing"
)

func TestChangeBatchCombinesMoveAndOverflow(t *testing.T) {
	var batch ChangeBatch
	take := func() (got []string) {
		if err := batch.Submit(func(paths []string) error { got = paths; return nil }); err != nil {
			t.Fatal(err)
		}
		return got
	}
	batch.Add("old/one.cbz", "new/one.cbz", "new/two.cbz", "new/one.cbz", "root.cbz", "removed")
	if got := take(); !reflect.DeepEqual(got, []string{"new/one.cbz", "new/two.cbz", "old/one.cbz", "removed", "root.cbz"}) {
		t.Fatalf("move paths = %v", got)
	}
	batch.Add("series/one.cbz")
	batch.Add(".")
	batch.Add("other/two.cbz")
	if got := take(); !reflect.DeepEqual(got, []string{"."}) {
		t.Fatalf("reconciliation = %v", got)
	}
	if got := take(); len(got) != 0 {
		t.Fatalf("drained paths = %v", got)
	}
	for _, count := range []int{4096, 4097} {
		for i := 0; i < count; i++ {
			name := strconv.Itoa(i) + ".cbz"
			batch.Add(name, name)
		}
		got := take()
		if count == 4096 && len(got) != count || count == 4097 && !reflect.DeepEqual(got, []string{"."}) {
			t.Fatalf("%d unique paths produced %d entries", count, len(got))
		}
	}
}

func TestChangeBatchRetainsRejectedSubmission(t *testing.T) {
	var batch ChangeBatch
	batch.Add("old/one.cbz")
	busy := errors.New("busy")
	if err := batch.Submit(func([]string) error { return busy }); !errors.Is(err, busy) {
		t.Fatal(err)
	}
	batch.Add("new/one.cbz")
	if err := batch.Submit(func(got []string) error {
		if !reflect.DeepEqual(got, []string{"new/one.cbz", "old/one.cbz"}) {
			t.Fatalf("pending paths = %v", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := batch.Submit(func([]string) error { t.Fatal("submitted empty batch"); return nil }); err != nil {
		t.Fatal(err)
	}
}
