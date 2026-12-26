package catalog

import (
	"context"
	"errors"
	"testing"
)

func TestCompareVisualPages(t *testing.T) {
	_, lib, _, left, right := recommendationFixture(t)
	a, _ := lib.Lookup(left)
	b, _ := lib.Lookup(right)
	a.Pages = 5
	b.Pages = 4
	a.ads, _ = newMask([]int{2}, a.Pages)
	probe := testWorkPages(func(ctx context.Context, book Book, n int) ([]byte, error) {
		if book.ID == left {
			switch n {
			case 1:
				return workImage(11, 4, false), nil
			case 2:
				t.Error("sampled ad")
			case 3:
				return workImage(78, 4, false), nil
			case 4:
				return nil, errors.New("bad page")
			}
			return workImage(123, 4, false), nil
		}
		switch n {
		case 1:
			return workImage(11, 7, false), nil
		case 2:
			return workImage(78, 6, true), nil
		}
		return workImage(211, 5, false), nil
	})
	result, err := lib.ComparePages(context.Background(), a, b, probe)
	if err != nil {
		t.Fatal(err)
	}
	if result.Left.Pages != 4 || result.Left.Comparable != 3 || len(result.Left.Failed) != 1 || result.Left.Failed[0] != 4 ||
		len(result.Matches) != 2 || result.Matches[0].OtherPage != 1 || result.Matches[1].Page != 3 ||
		result.Matches[1].OtherPage != 2 || result.Matches[1].Similarity < .835 || result.Matches[1].DifferentBits == 0 {
		t.Fatalf("%+v", result)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = lib.ComparePages(ctx, a, b, probe); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestCompareVisualCache(t *testing.T) {
	_, lib, _, left, right := recommendationFixture(t)
	a, _ := lib.Lookup(left)
	b, _ := lib.Lookup(right)
	a.Pages, b.Pages = 3, 3
	reads := map[string]int{}
	probe := testWorkPages(func(ctx context.Context, book Book, n int) ([]byte, error) {
		reads[book.ID]++
		if book.ID == left && reads[left] == 1 {
			return nil, errors.New("temporary read failure")
		}
		return workImage(31*n, 4, false), nil
	})
	for i, want := range []int{2, 3, 3} {
		got, err := lib.ComparePages(context.Background(), a, b, probe)
		if err != nil || got.Matched != want || got.Left.reused != (i == 2) || got.Right.reused != (i > 0) {
			t.Fatal(got, err)
		}
	}
	if reads[left] != 6 || reads[right] != 3 {
		t.Fatal("expected only the failed volume to be retried", reads)
	}
	b.ads, _ = newMask([]int{2}, b.Pages)
	got, err := lib.ComparePages(context.Background(), b, a, probe)
	if err != nil || got.Matched != 2 || got.Matches[1].Page != 3 || reads[right] != 5 || reads[left] != 6 {
		t.Fatal("ad page changed", got, reads, err)
	}
}

func TestAlignVisualPages(t *testing.T) {
	// A weak inserted match must not take the place of the following exact one.
	page := func(number, bits int) numberedPrint {
		var p pagePrint
		for i := 0; i < bits; i++ {
			p[i/8] |= 1 << (i % 8)
		}
		return numberedPrint{number, p}
	}
	ctx := context.Background()
	left := []numberedPrint{page(1, 60), page(3, 160)}
	right := []numberedPrint{page(1, 62), page(2, 60), page(3, 160+editionDistance)}
	got, err := alignPages(ctx, left, right)
	if err != nil || len(got) != 2 || got[0].OtherPage != 2 || got[1].DifferentBits != editionDistance {
		t.Fatal(got, err)
	}
	got, err = alignPages(ctx, left, []numberedPrint{page(1, 160), page(2, 60)})
	if err != nil || len(got) != 1 {
		t.Fatal("crossed pages", got, err)
	}
	got, err = alignPages(ctx, left[:1], []numberedPrint{page(1, 61+editionDistance)})
	if err != nil || len(got) != 0 {
		t.Fatal("above edition distance", got, err)
	}
}
