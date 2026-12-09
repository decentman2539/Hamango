package access

import "database/sql"

func (u User) CanRead(library int64) bool {
	if u.Admin {
		return true
	}
	if granted, exists := u.Permissions[library]; exists {
		return granted
	}
	return library == 1
}

func (a *Accounts) permissions(user int64) (map[int64]bool, error) {
	return readPermissions(a.db, user)
}

func readPermissions(db *sql.DB, user int64) (map[int64]bool, error) {
	rows, err := db.Query("SELECT library_id,allowed FROM library_permissions WHERE user_id=?", user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	permissions := map[int64]bool{}
	for rows.Next() {
		var id int64
		var allowed bool
		if err := rows.Scan(&id, &allowed); err != nil {
			return nil, err
		}
		permissions[id] = allowed
	}
	return permissions, rows.Err()
}

func (a *Accounts) Readers() ([]User, error) {
	rows, err := a.db.Query("SELECT id,email,download FROM users WHERE admin=0 ORDER BY email")
	if err != nil {
		return nil, err
	}
	var users = []User{}
	for rows.Next() {
		var user User
		if err := rows.Scan(&user.ID, &user.Email, &user.Download); err != nil {
			rows.Close()
			return nil, err
		}
		users = append(users, user)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range users {
		users[i].Permissions, err = a.permissions(users[i].ID)
		if err != nil {
			return nil, err
		}
	}
	return users, nil
}

func (a *Accounts) SetPermission(user, library int64, allowed bool) error {
	result, err := a.db.Exec(`INSERT INTO library_permissions(user_id,library_id,allowed) SELECT id,?,? FROM users WHERE id=? AND admin=0
 ON CONFLICT(user_id,library_id) DO UPDATE SET allowed=excluded.allowed`, library, allowed, user)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

func (a *Accounts) SetDownload(user int64, allowed bool) error {
	result, err := a.db.Exec("UPDATE users SET download=? WHERE id=? AND admin=0", allowed, user)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}
