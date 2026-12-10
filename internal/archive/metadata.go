package archive

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

type ComicInfo struct {
	SeriesName  string `json:"archiveSeries,omitempty" xml:"Series"`
	ReleaseDate string `json:"releaseDate" xml:"-"`
	Title       string `json:"title"`
	Writer      string `json:"writer"`
	Penciller   string `json:"penciller,omitempty"`
	Inker       string `json:"inker,omitempty"`
	Colorist    string `json:"colorist,omitempty"`
	Letterer    string `json:"letterer,omitempty"`
	CoverArtist string `json:"coverArtist,omitempty"`
	Editor      string `json:"editor,omitempty"`
	Summary     string `json:"summary"`
	Number      string `json:"number"`
}

type Creator struct {
	Role string `json:"role"`
	Name string `json:"name"`
}

func ValidCreatorRole(role string) bool {
	switch role {
	case "writer", "penciller", "inker", "colorist", "letterer", "cover", "editor":
		return true
	}
	return false
}

func (info ComicInfo) Creators() []Creator {
	creators := []Creator{}
	for _, field := range []struct{ role, names string }{
		{"writer", info.Writer}, {"penciller", info.Penciller}, {"inker", info.Inker},
		{"colorist", info.Colorist}, {"letterer", info.Letterer}, {"cover", info.CoverArtist}, {"editor", info.Editor},
	} {
		seen := make(map[string]bool)
		for _, name := range strings.Split(field.names, ",") {
			name = strings.TrimSpace(name)
			key := strings.ToLower(name)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			creators = append(creators, Creator{Role: field.role, Name: name})
		}
	}
	return creators
}

func (v *Volume) Metadata() (ComicInfo, error) {
	const limit = 1024 * 1024
	if v.metadata == nil {
		return v.bookInfo, nil
	}
	stream, err := v.metadata.Open()
	if err != nil {
		return ComicInfo{}, err
	}
	defer stream.Close()
	raw, err := io.ReadAll(io.LimitReader(stream, limit+1))
	if err != nil {
		return ComicInfo{}, err
	}
	if len(raw) > limit {
		return ComicInfo{}, errors.New("ComicInfo.xml 超出大小限制")
	}
	var info struct {
		ComicInfo
		Year  string
		Month string
		Day   string
	}
	if err := xml.Unmarshal(raw, &info); err != nil {
		return ComicInfo{}, err
	}
	year, _ := strconv.Atoi(strings.TrimSpace(info.Year))
	if year >= 1 && year <= 9999 {
		month, day := strings.TrimSpace(info.Month), strings.TrimSpace(info.Day)
		if month == "" {
			month = "1"
		}
		if day == "" {
			day = "1"
		}
		m, monthErr := strconv.Atoi(month)
		d, dayErr := strconv.Atoi(day)
		if monthErr == nil && dayErr == nil {
			candidate := fmt.Sprintf("%04d-%02d-%02d", year, m, d)
			if _, err := time.Parse(time.DateOnly, candidate); err == nil {
				info.ReleaseDate = candidate
			}
		}
	}
	return info.ComicInfo, nil
}
