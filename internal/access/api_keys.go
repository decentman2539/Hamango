package access

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
)

const keySchema = `CREATE TABLE IF NOT EXISTS api_keys(
 id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL, label TEXT NOT NULL, created_at INTEGER NOT NULL DEFAULT 0, hash BLOB UNIQUE NOT NULL);
 CREATE INDEX IF NOT EXISTS keys_by_owner ON api_keys(user_id,id);`

type APIKey struct {
	ID        int64  `json:"id"`
	Label     string `json:"label"`
	CreatedAt int64  `json:"createdAt,omitempty"`
	Secret    string `json:"key,omitempty"`
}

var ErrKeyLabel = errors.New("请输入 1 至 128 字节的密钥名称")

func (a *Accounts) CreateKey(user int64, label string) (APIKey, error) {
	key := APIKey{Label: strings.TrimSpace(label)}
	if key.Label == "" || len(key.Label) > 128 {
		return APIKey{}, ErrKeyLabel
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return APIKey{}, err
	}
	key.Secret = "hamango_" + base64.RawURLEncoding.EncodeToString(raw[:])
	digest := sha256.Sum256([]byte(key.Secret))
	err := a.db.QueryRow("INSERT INTO api_keys(user_id,label,hash,created_at) SELECT id,?,?,unixepoch() FROM users WHERE id=? AND disabled=0 RETURNING id,created_at", key.Label, digest[:], user).Scan(&key.ID, &key.CreatedAt)
	if err != nil {
		return APIKey{}, err
	}
	return key, nil
}
func (a *Accounts) Keys(user int64) ([]APIKey, error) {
	rows, err := a.db.Query("SELECT id,label,created_at FROM api_keys WHERE user_id=? ORDER BY id", user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []APIKey{}
	for rows.Next() {
		var key APIKey
		if err := rows.Scan(&key.ID, &key.Label, &key.CreatedAt); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}
func (a *Accounts) DeleteKey(user, id int64) error {
	result, err := a.db.Exec("DELETE FROM api_keys WHERE user_id=? AND id=?", user, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return sql.ErrNoRows
	}
	return err
}
func (a *Accounts) ResolveKey(secret string) (User, error) {
	hash := sha256.Sum256([]byte(secret))
	return a.readUser(a.credentials.QueryRow("SELECT u.id,u.email,u.admin,u.download,k.id FROM users u JOIN api_keys k ON k.user_id=u.id WHERE u.disabled=0 AND k.hash=?", hash[:]))
}
