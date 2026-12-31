package access

import (
	"database/sql"
)

// ShelfPreferences stores the last stable sort chosen by an account at each
// catalog level. The values are intentionally account-wide: a library list
// shares its preference with every other library, and a volume list shares it
// with every series.
type ShelfPreferences struct {
	SeriesSort string `json:"seriesSort"`
	VolumeSort string `json:"volumeSort"`
}

// ShelfPreferences returns defaults when the account has not chosen a sort.
func (a *Accounts) ShelfPreferences(user int64) (ShelfPreferences, error) {
	var preferences ShelfPreferences
	err := a.credentials.QueryRow(`SELECT series_sort,volume_sort
FROM shelf_preferences WHERE user_id=?`, user).Scan(&preferences.SeriesSort, &preferences.VolumeSort)
	if err == sql.ErrNoRows {
		return ShelfPreferences{VolumeSort: "series"}, nil
	}
	return preferences, err
}

// SetShelfPreferences replaces both catalog sort values for an account.
func (a *Accounts) SetShelfPreferences(user int64, preferences ShelfPreferences) error {
	_, err := a.db.Exec(`INSERT INTO shelf_preferences(user_id,series_sort,volume_sort)
SELECT id,?,? FROM users WHERE id=?
ON CONFLICT(user_id) DO UPDATE SET series_sort=excluded.series_sort,volume_sort=excluded.volume_sort`,
		preferences.SeriesSort, preferences.VolumeSort, user)
	return err
}
