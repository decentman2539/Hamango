package archive

import (
	"encoding/xml"
	"errors"
	"io"
)

type ComicInfo struct {
	Title   string `json:"title"`
	Writer  string `json:"writer"`
	Summary string `json:"summary"`
	Number  string `json:"number"`
}

func (v *Volume) Metadata() (ComicInfo, error) {
	const limit = 1024 * 1024
	if v.metadata == nil {
		return ComicInfo{}, nil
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
	var info ComicInfo
	if err := xml.Unmarshal(raw, &info); err != nil {
		return ComicInfo{}, err
	}
	return info, nil
}
