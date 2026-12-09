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
	Summary     string `json:"summary"`
	Number      string `json:"number"`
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
