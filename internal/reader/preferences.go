package reader

import (
	"database/sql"
	"errors"
)

type Preferences struct {
	Animate          bool   `json:"animate"`
	AlwaysFullscreen bool   `json:"alwaysFullscreen"`
	SidePadding      int    `json:"sidePadding"`
	PageGap          int    `json:"pageGap"`
	ContinuousScale  string `json:"continuousScale"`
	PagedLayout      string `json:"pagedLayout"`
	Layout           string `json:"layout"`
	Background       string `json:"background"`
	Swipe            bool   `json:"swipe"`
	Direction        string `json:"direction"`
	Scale            string `json:"scale"`
}

var ErrPreferences = errors.New("无效的阅读设置")

func (p *Progress) Preferences(user int64) (Preferences, error) {
	var value Preferences
	err := p.reads.QueryRow("SELECT direction,scale,swipe,background,layout,paged_layout,continuous_scale,page_gap,side_padding,animate,always_fullscreen FROM reader_preferences WHERE user_id=?", user).Scan(&value.Direction, &value.Scale, &value.Swipe, &value.Background, &value.Layout, &value.PagedLayout, &value.ContinuousScale, &value.PageGap, &value.SidePadding, &value.Animate, &value.AlwaysFullscreen)
	if errors.Is(err, sql.ErrNoRows) {
		return Preferences{Direction: "ltr", Scale: "screen", Background: "black", Layout: "single", PagedLayout: "single", ContinuousScale: "width"}, nil
	}
	if value.Layout != "webtoon" {
		value.PagedLayout = value.Layout
	}
	return value, err
}

func (p *Progress) SetPreferences(user int64, value Preferences) error {
	if value.Direction != "ltr" && value.Direction != "rtl" && value.Direction != "vertical" {
		return ErrPreferences
	}
	switch value.Scale {
	case "screen", "width", "height", "original":
	default:
		return ErrPreferences
	}
	switch value.Background {
	case "black", "gray", "white":
	default:
		return ErrPreferences
	}
	if value.Layout == "" {
		value.Layout = "single"
	}
	switch value.Layout {
	case "single", "cover", "paired", "webtoon":
	default:
		return ErrPreferences
	}
	if value.PagedLayout == "" {
		value.PagedLayout = "single"
	}
	switch value.PagedLayout {
	case "single", "cover", "paired":
	default:
		return ErrPreferences
	}
	if value.Layout != "webtoon" {
		value.PagedLayout = value.Layout
	}
	if value.ContinuousScale == "" {
		value.ContinuousScale = "width"
	}
	if value.ContinuousScale != "width" && value.ContinuousScale != "original" {
		return ErrPreferences
	}
	if value.PageGap < 0 || value.PageGap > 15 || value.PageGap%5 != 0 {
		return ErrPreferences
	}
	if value.SidePadding < 0 || value.SidePadding > 40 || value.SidePadding%5 != 0 {
		return ErrPreferences
	}
	_, err := p.db.Exec(`INSERT INTO reader_preferences(user_id,direction,scale,swipe,background,layout,paged_layout,continuous_scale,page_gap,side_padding,animate,always_fullscreen) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(user_id) DO UPDATE SET direction=excluded.direction,scale=excluded.scale,swipe=excluded.swipe,background=excluded.background,layout=excluded.layout,paged_layout=excluded.paged_layout,continuous_scale=excluded.continuous_scale,page_gap=excluded.page_gap,side_padding=excluded.side_padding,animate=excluded.animate,always_fullscreen=excluded.always_fullscreen`, user, value.Direction, value.Scale, value.Swipe, value.Background, value.Layout, value.PagedLayout, value.ContinuousScale, value.PageGap, value.SidePadding, value.Animate, value.AlwaysFullscreen)
	return err
}
