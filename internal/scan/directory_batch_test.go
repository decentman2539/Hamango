package scan

import (
	"errors"
	"reflect"
	"testing"
)

func TestDirectoryBatchCombinesMoveAndOverflow(t *testing.T) {
	var batch DirectoryBatch
	take := func() (got []string) {
		if err := batch.Submit(func(dirs []string) error { got = dirs; return nil }); err != nil {
			t.Fatal(err)
		}
		return got
	}
	batch.Add("old/one.cbz", "new/one.cbz", "new/two.cbz")
	if got := take(); !reflect.DeepEqual(got, []string{"new", "old"}) {
		t.Fatalf("move directories = %v", got)
	}
	batch.Add("series/one.cbz")
	batch.Reconcile()
	batch.Add("other/two.cbz")
	if got := take(); !reflect.DeepEqual(got, []string{"."}) {
		t.Fatalf("overflow directories = %v", got)
	}
	if got := take(); len(got) != 0 {
		t.Fatalf("drained directories = %v", got)
	}
}

func TestDirectoryBatchRetainsRejectedSubmission(t *testing.T) {
	var batch DirectoryBatch
	batch.Add("old/one.cbz")
	busy := errors.New("busy")
	if err := batch.Submit(func([]string) error { return busy }); !errors.Is(err, busy) {
		t.Fatal(err)
	}
	batch.Add("new/one.cbz")
	if err := batch.Submit(func(got []string) error {
		if !reflect.DeepEqual(got, []string{"new", "old"}) {
			t.Fatalf("pending directories = %v", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := batch.Submit(func([]string) error { t.Fatal("submitted empty batch"); return nil }); err != nil {
		t.Fatal(err)
	}
}
