package access

import (
	"crypto/sha256"
	"database/sql"
	_ "github.com/mattn/go-sqlite3"
	"testing"
)

func TestClaimAndLogin(t *testing.T) {
	db := accountsDB(t)
	db.SetMaxOpenConns(1)
	accounts, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.Create("admin@example.test", "test password", true); err != nil {
		t.Fatal(err)
	}
	if err := accounts.Create("second@example.test", "test password", true); err == nil {
		t.Fatal("repeated claim")
	}
	if err := accounts.Create("reader@example.test", "test password", false); err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.Login("reader@example.test", "wrong"); err == nil {
		t.Fatal("accepted invalid password")
	}
	token, err := accounts.Login("reader@example.test", "test password")
	if err != nil {
		t.Fatal(err)
	}
	user, err := accounts.Resolve(token)
	if err != nil || user.Admin {
		t.Fatal(user, err)
	}
	if err := accounts.Logout(token); err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.Resolve(token); err == nil {
		t.Fatal("logged-out session accepted")
	}
}

func TestChangePasswordRevokesSessions(t *testing.T) {
	db := accountsDB(t)
	db.SetMaxOpenConns(1)
	accounts, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	const email = "reader@example.test"
	if err := accounts.Create(email, "old password", false); err != nil {
		t.Fatal(err)
	}
	token, err := accounts.Login(email, "old password")
	if err != nil {
		t.Fatal(err)
	}
	u, err := accounts.Resolve(token)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.ChangePassword(u.ID, "wrong password", "new password"); err == nil {
		t.Fatal("accepted incorrect current password")
	}
	if _, err := accounts.Resolve(token); err != nil {
		t.Fatal(err)
	}
	if err := accounts.ChangePassword(u.ID, "old password", "new password"); err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.Resolve(token); err == nil {
		t.Fatal("old session accepted")
	}
	if _, err := accounts.Login(email, "old password"); err == nil {
		t.Fatal("old password accepted")
	}
	if _, err := accounts.Login(email, "new password"); err != nil {
		t.Fatal(err)
	}
}

func TestResetReaderPassword(t *testing.T) {
	db := accountsDB(t)
	db.SetMaxOpenConns(1)
	accounts, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct {
		email string
		admin bool
	}{{"admin@example.test", true}, {"reader@example.test", false}} {
		if err := accounts.Create(entry.email, "original password", entry.admin); err != nil {
			t.Fatal(err)
		}
	}
	adminToken, err := accounts.Login("admin@example.test", "original password")
	if err != nil {
		t.Fatal(err)
	}
	readerToken, err := accounts.Login("reader@example.test", "original password")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := accounts.Resolve(adminToken)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := accounts.Resolve(readerToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.ResetReaderPassword(admin.ID, "replacement password"); err == nil {
		t.Fatal("reset administrator")
	}
	if err := accounts.ResetReaderPassword(reader.ID, "short"); err == nil {
		t.Fatal("accepted short password")
	}
	if _, err := accounts.Resolve(readerToken); err != nil {
		t.Fatal(err)
	}
	if err := accounts.ResetReaderPassword(reader.ID, "replacement password"); err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.Resolve(readerToken); err == nil {
		t.Fatal("reader session survived")
	}
	if _, err := accounts.Resolve(adminToken); err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.Login(reader.Email, "replacement password"); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadPermissionIsIndependentOfLibraryAccess(t *testing.T) {
	db := accountsDB(t)
	db.SetMaxOpenConns(1)
	accounts, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = accounts.Create("reader@example.test", "initial password", false); err != nil {
		t.Fatal(err)
	}
	token, err := accounts.Login("reader@example.test", "initial password")
	if err != nil {
		t.Fatal(err)
	}
	user, err := accounts.Resolve(token)
	if err != nil || !user.Download {
		t.Fatal(user, err)
	}
	for _, enabled := range []bool{false, true} {
		if err = accounts.SetDownload(user.ID, enabled); err != nil {
			t.Fatal(err)
		}
		user, err = accounts.Resolve(token)
		if err != nil || user.Download != enabled || !user.CanRead("A0000001") || user.CanRead("B0000002") {
			t.Fatal(user, err)
		}
		readers, err := accounts.Readers()
		if err != nil || len(readers) != 1 || readers[0].Download != enabled {
			t.Fatal(readers, err)
		}
	}
}

func TestKeyUpgradePreservesIssuedCredentials(t *testing.T) {
	db := accountsDB(t)
	db.SetMaxOpenConns(1)
	digest := sha256.Sum256([]byte("existing-test-credential"))
	if _, err := db.Exec(`CREATE TABLE api_keys(id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL, label TEXT NOT NULL, hash BLOB UNIQUE NOT NULL);
 INSERT INTO api_keys(user_id,label,hash) VALUES(1,'Tablet',?)`, digest[:]); err != nil {
		t.Fatal(err)
	}
	a, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Create("reader@example.test", "test password", false); err != nil {
		t.Fatal(err)
	}
	a, err = New(db)
	if err != nil {
		t.Fatal(err)
	}
	user, err := a.ResolveKey("existing-test-credential")
	if err != nil || user.ID != 1 {
		t.Fatal("issued credential lost", err)
	}
	keys, err := a.Keys(user.ID)
	if err != nil || len(keys) != 1 || keys[0] != (APIKey{ID: 1, Label: "Tablet"}) {
		t.Fatal("unexpected legacy key metadata", err)
	}
}

func TestAPIKeyOwnershipAndRevocation(t *testing.T) {
	db := accountsDB(t)
	db.SetMaxOpenConns(1)
	a, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Create("reader@example.test", "test password", false); err != nil {
		t.Fatal(err)
	}
	key, err := a.CreateKey(1, "Tablet")
	if err != nil {
		t.Fatal(err)
	}
	if err = a.DeleteKey(2, key.ID); err == nil {
		t.Fatal("deleted another user's key")
	}
	u, err := a.ResolveKey(key.Secret)
	if err != nil || u.ID != 1 || u.Admin {
		t.Fatal(u, err)
	}
	list, err := a.Keys(1)
	if err != nil || len(list) != 1 || list[0].Secret != "" || list[0].CreatedAt <= 0 || list[0].CreatedAt != key.CreatedAt {
		t.Fatal("invalid key list", err)
	}
	if err = a.DeleteKey(1, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = a.ResolveKey(key.Secret); err == nil {
		t.Fatal("revoked key accepted")
	}
}

func accountsDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec("CREATE TABLE library_roots(id TEXT PRIMARY KEY,is_primary INTEGER); INSERT INTO library_roots VALUES('A0000001',1),('B0000002',0)"); err != nil {
		t.Fatal(err)
	}
	return db
}
