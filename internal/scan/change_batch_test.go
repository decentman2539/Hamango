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

func TestChangeBatchOverflowWithKnownSubtree(t *testing.T) {
	for _, parentFirst := range []bool{true, false} {
		var pending ChangeBatch
		if parentFirst {
			pending.Add("series")
		}
		for i := range 4096 {
			pending.Add("series/" + strconv.Itoa(i) + ".cbz")
		}
		pending.Add("series", "elsewhere.cbz")
		err := pending.Submit(func(paths []string) error {
			if !reflect.DeepEqual(paths, []string{"elsewhere.cbz", "series"}) {
				t.Fatalf("redundant descendants not removed; parentFirst=%v got %d paths", parentFirst, len(paths))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestChangeBatchLiveCoverageInvalidatesBusySnapshot(t *testing.T) {
	var pending ChangeBatch
	pending.Add("a/1.cbz", "b/2.cbz")
	if err := pending.Submit(func([]string) error { return ErrBusy }); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	pending.Covered([]string{"a"})
	pending.Add("c/3.cbz") // Same size as the rejected batch, different paths.
	if err := pending.Submit(func(paths []string) error {
		if !reflect.DeepEqual(paths, []string{"b/2.cbz", "c/3.cbz"}) {
			t.Fatalf("stale busy snapshot: %v", paths)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	pending.Reconcile()
	pending.Covered([]string{"a"})
	if err := pending.Submit(func(paths []string) error {
		if !reflect.DeepEqual(paths, []string{"."}) {
			t.Fatalf("lost baseline on partial coverage: %v", paths)
		}
		return ErrBusy
	}); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	pending.Covered([]string{"."})
	if err := pending.Submit(func([]string) error { return ErrBusy }); err != nil {
		t.Fatal("baseline should cover pending reconciliation")
	}
}

func BenchmarkChangeBatchRetries(b *testing.B) {
	paths := make([]string, 4096)
	for i := range paths {
		paths[i] = "series/" + strconv.Itoa(i) + ".cbz"
	}
	reject := func([]string) error { return ErrBusy }
	accept := func([]string) error { return nil }
	for _, rejected := range []int{0, 8} {
		b.Run(strconv.Itoa(rejected)+"_busy", func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				var pending ChangeBatch
				pending.Add(paths...)
				for range rejected {
					_ = pending.Submit(reject)
				}
				if err := pending.Submit(accept); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
