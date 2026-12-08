package reader

import (
	"database/sql"
	"errors"
)

type Preferences struct {
	Direction string `json:"direction"`
	Scale     string `json:"scale"`
}

var ErrPreferences = errors.New("无效的阅读设置")

func (p *Progress) Preferences(user int64) (Preferences, error) {
	var value Preferences
	err := p.db.QueryRow("SELECT direction,scale FROM reader_preferences WHERE user_id=?", user).Scan(&value.Direction, &value.Scale)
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
	_, err := p.db.Exec(`INSERT INTO reader_preferences(user_id,direction,scale) VALUES(?,?,?)
 ON CONFLICT(user_id) DO UPDATE SET direction=excluded.direction,scale=excluded.scale`, user, value.Direction, value.Scale)
	return err
}
