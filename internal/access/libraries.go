package access

import "database/sql"

func (u User) CanRead(library string) bool {
	return u.Admin || u.Permissions[library]
}

func (a *Accounts) permissions(user int64) (map[string]bool, error) {
	return readPermissions(a.db, user)
}

func readPermissions(db *sql.DB, user int64) (map[string]bool, error) {
	rows, err := db.Query(`SELECT l.id, COALESCE(p.allowed, l.is_primary)
 FROM library_roots l LEFT JOIN library_permissions p ON p.library_id=l.id AND p.user_id=?
 WHERE l.is_primary=1 OR p.allowed IS NOT NULL`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	permissions := map[string]bool{}
	for rows.Next() {
		var id string
		var allowed bool
		if err := rows.Scan(&id, &allowed); err != nil {
			return nil, err
		}
		permissions[id] = allowed
	}
	return permissions, rows.Err()
}

const readerQuery = "SELECT id,email,download,disabled,jpeg FROM users LEFT JOIN user_avatars ON user_id=id WHERE admin=0"

func (a *Accounts) Reader(id int64) (User, error) {
	var u User
	err := a.db.QueryRow(readerQuery+" AND id=?", id).Scan(&u.ID, &u.Email, &u.Download, &u.Disabled, &u.Avatar)
	if err == nil {
		u.Permissions, err = a.permissions(id)
	}
	return u, err
}

func (a *Accounts) Readers() ([]User, error) {
	rows, err := a.db.Query(readerQuery + " ORDER BY email")
	if err != nil {
		return nil, err
	}
	var users = []User{}
	for rows.Next() {
		var user User
		if err := rows.Scan(&user.ID, &user.Email, &user.Download, &user.Disabled, &user.Avatar); err != nil {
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

func (a *Accounts) SetLibraryPermissions(user int64, changes map[string]bool) error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int64
	if err := tx.QueryRow("SELECT id FROM users WHERE id=? AND admin=0", user).Scan(&id); err != nil {
		return err
	}
	for library, allowed := range changes {
		result, err := tx.Exec(`INSERT INTO library_permissions(user_id,library_id,allowed) SELECT ?,id,? FROM library_roots WHERE id=?
 ON CONFLICT(user_id,library_id) DO UPDATE SET allowed=excluded.allowed`, user, allowed, library)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return sql.ErrNoRows
		}
	}
	return tx.Commit()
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
