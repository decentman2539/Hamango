package archive

import (
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestComicInfoCreators(t *testing.T) {
	volume := Volume{metadata: &member{memberSource: openFunc(func() (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(`<ComicInfo><Writer> Ada, 林, ada </Writer><Penciller>林</Penciller><Inker>Ivy</Inker><Colorist>Sol</Colorist><Letterer>Li</Letterer><CoverArtist>Uma</CoverArtist><Editor>Ed</Editor></ComicInfo>`)), nil
	})}}
	info, err := volume.Metadata()
	if err != nil {
		t.Fatal(err)
	}
	want := []Creator{{"writer", "Ada"}, {"writer", "林"}, {"penciller", "林"}, {"inker", "Ivy"}, {"colorist", "Sol"}, {"letterer", "Li"}, {"cover", "Uma"}, {"editor", "Ed"}}
	if got := info.Creators(); !reflect.DeepEqual(got, want) {
		t.Fatalf("creators = %+v, want %+v", got, want)
	}
}
