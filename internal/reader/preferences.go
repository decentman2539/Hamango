package reader

import (
	"database/sql"
	"errors"
)

type Preferences struct {
	Swipe     bool   `json:"swipe"`
	Direction string `json:"direction"`
	Scale     string `json:"scale"`
}

var ErrPreferences = errors.New("无效的阅读设置")

func (p *Progress) Preferences(user int64) (Preferences, error) {
	var value Preferences
	err := p.db.QueryRow("SELECT direction,scale,swipe FROM reader_preferences WHERE user_id=?", user).Scan(&value.Direction, &value.Scale, &value.Swipe)
	if errors.Is(err, sql.ErrNoRows) {
		return Preferences{Direction: "ltr", Scale: "screen"}, nil
	}
	return value, err
}

func (p *Progress) SetPreferences(user int64, value Preferences) error {
	if value.Direction != "ltr" && value.Direction != "rtl" {
		return ErrPreferences
	}
	switch value.Scale {
	case "screen", "width", "original":
	default:
		return ErrPreferences
	}
	_, err := p.db.Exec(`INSERT INTO reader_preferences(user_id,direction,scale,swipe) VALUES(?,?,?,?)
 ON CONFLICT(user_id) DO UPDATE SET direction=excluded.direction,scale=excluded.scale,swipe=excluded.swipe`, user, value.Direction, value.Scale, value.Swipe)
	return err
}
