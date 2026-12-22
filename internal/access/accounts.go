package access

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/mail"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type User struct {
	KeyID       int64           `json:"-"`
	ID          int64           `json:"id"`
	Email       string          `json:"email"`
	Permissions map[string]bool `json:"permissions,omitempty"`
	Download    bool            `json:"download"`
	Disabled    bool            `json:"disabled,omitempty"`
	Admin       bool            `json:"admin"`
}
type Accounts struct{ db, credentials *sql.DB }

func New(db *sql.DB) (*Accounts, error) {
	return NewWithCredentialReader(db, db)
}

// NewWithCredentialReader uses a separate pool for read-only request authentication.
func NewWithCredentialReader(db, credentials *sql.DB) (*Accounts, error) {
	// Never recycle deleted identities: delayed writes and retained audit
	// records must not become visible to a new reader with the same email.
	const users = `CREATE TABLE IF NOT EXISTS users(
 id INTEGER PRIMARY KEY AUTOINCREMENT,email TEXT UNIQUE NOT NULL,password BLOB NOT NULL,
 admin INTEGER NOT NULL,download INTEGER NOT NULL DEFAULT 1,disabled INTEGER NOT NULL DEFAULT 0);`
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(users + keySchema + `
 CREATE TABLE IF NOT EXISTS sessions(hash BLOB PRIMARY KEY,user_id INTEGER NOT NULL,expires INTEGER NOT NULL);
 CREATE TABLE IF NOT EXISTS library_permissions(user_id INTEGER NOT NULL,library_id TEXT NOT NULL,allowed INTEGER NOT NULL,PRIMARY KEY(user_id,library_id));`); err != nil {
		return nil, err
	}
	var present, download bool
	if err = tx.QueryRow("SELECT max(name='disabled'),max(name='download') FROM pragma_table_info('users')").Scan(&present, &download); err != nil {
		return nil, err
	}
	if !present {
		column := "1"
		if download {
			column = "download"
		}
		if _, err = tx.Exec("ALTER TABLE users RENAME TO old_users;" + users +
			"INSERT INTO users(id,email,password,admin,download) SELECT id,email,password,admin," + column + " FROM old_users; DROP TABLE old_users;"); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	if err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('api_keys') WHERE name='created_at')").Scan(&present); err != nil {
		return nil, err
	}
	if !present {
		if _, err = db.Exec("ALTER TABLE api_keys ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0"); err != nil {
			return nil, err
		}
	}
	return &Accounts{db: db, credentials: credentials}, nil
}
func (a *Accounts) Unclaimed() (bool, error) {
	var empty bool
	err := a.db.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM users)").Scan(&empty)
	return empty, err
}
func validPassword(password string) bool { return len(password) >= 8 && len(password) <= 72 }

func (a *Accounts) Create(email, password string, claim bool) error {
	_, err := a.CreateWithID(email, password, claim)
	return err
}

func (a *Accounts) CreateWithID(email, password string, claim bool) (int64, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || !validPassword(password) {
		return 0, errors.New("邮箱或密码格式无效")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return 0, err
	}
	result, err := a.db.Exec("INSERT INTO users(email,password,admin) SELECT ?,?,? WHERE NOT ? OR NOT EXISTS(SELECT 1 FROM users)", email, hash, claim, claim)
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n != 1 {
		return 0, errors.New("管理员已创建")
	}
	return result.LastInsertId()
}

const SessionLifetime = 30 * 24 * time.Hour

func (a *Accounts) Login(email, password string) (string, error) {
	var hash []byte
	var id int64
	err := a.db.QueryRow("SELECT id,password FROM users WHERE disabled=0 AND email=?", strings.ToLower(strings.TrimSpace(email))).Scan(&id, &hash)
	if err != nil || bcrypt.CompareHashAndPassword(hash, []byte(password)) != nil {
		return "", errors.New("邮箱或密码错误")
	}
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	digest := sha256.Sum256([]byte(token))
	result, err := a.db.Exec("INSERT INTO sessions(hash,user_id,expires) SELECT ?,id,? FROM users WHERE disabled=0 AND id=? AND password=?", digest[:], time.Now().Add(SessionLifetime).Unix(), id, hash)
	if err != nil {
		return "", err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if count == 0 {
		return "", errors.New("密码已更改")
	}
	return token, nil
}
func (a *Accounts) Resolve(token string) (User, error) {
	digest := sha256.Sum256([]byte(token))
	return a.readUser(a.credentials.QueryRow("SELECT u.id,u.email,u.admin,u.download,0 FROM users u JOIN sessions s ON s.user_id=u.id WHERE u.disabled=0 AND s.hash=? AND s.expires>?", digest[:], time.Now().Unix()))
}

func (a *Accounts) readUser(row *sql.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Email, &u.Admin, &u.Download, &u.KeyID)
	if err == nil && !u.Admin {
		u.Permissions, err = readPermissions(a.credentials, u.ID)
	}
	return u, err
}
func (a *Accounts) Logout(token string) error {
	digest := sha256.Sum256([]byte(token))
	_, err := a.db.Exec("DELETE FROM sessions WHERE hash=?", digest[:])
	return err
}

var ErrPasswordChange = errors.New("当前密码不正确，或新密码长度不符合要求")

func (a *Accounts) ChangePassword(id int64, current, replacement string) error {
	if !validPassword(replacement) {
		return ErrPasswordChange
	}
	var previous []byte
	if err := a.db.QueryRow("SELECT password FROM users WHERE id=?", id).Scan(&previous); err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword(previous, []byte(current)) != nil {
		return ErrPasswordChange
	}
	return a.replacePassword(id, previous, replacement)
}

var ErrPasswordLength = errors.New("新密码须为 8 至 72 字节")

func (a *Accounts) ResetReaderPassword(id int64, replacement string) error {
	if !validPassword(replacement) {
		return ErrPasswordLength
	}
	var previous []byte
	if err := a.db.QueryRow("SELECT password FROM users WHERE id=? AND admin=0", id).Scan(&previous); err != nil {
		return err
	}
	return a.replacePassword(id, previous, replacement)
}

func (a *Accounts) replacePassword(id int64, previous []byte, replacement string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(replacement), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.Exec("UPDATE users SET password=? WHERE id=? AND password=?", hash, id, previous)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrPasswordChange
	}
	if _, err := tx.Exec("DELETE FROM sessions WHERE user_id=?", id); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *Accounts) RemoveLibraryPermissions(tx *sql.Tx, id string) error {
	_, err := tx.Exec("DELETE FROM library_permissions WHERE library_id=?", id)
	return err
}

func (a *Accounts) SetDisabled(id int64, disabled bool) error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = tx.QueryRow("UPDATE users SET disabled=? WHERE id=? AND admin=0 RETURNING id", disabled, id).Scan(&id); err != nil {
		return err
	}
	if disabled {
		if _, err = tx.Exec("DELETE FROM sessions WHERE user_id=?", id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteReader shares the account transaction with the owners of personal data.
func (a *Accounts) DeleteReader(id int64, removeProgress, removeMarks func(*sql.Tx, int64) error) error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = tx.QueryRow("DELETE FROM users WHERE id=? AND admin=0 RETURNING id", id).Scan(&id); err != nil {
		return err
	}
	for _, table := range []string{"sessions", "api_keys", "library_permissions"} {
		if _, err = tx.Exec("DELETE FROM "+table+" WHERE user_id=?", id); err != nil {
			return err
		}
	}
	if err = removeProgress(tx, id); err != nil {
		return err
	}
	if err = removeMarks(tx, id); err != nil {
		return err
	}
	return tx.Commit()
}
