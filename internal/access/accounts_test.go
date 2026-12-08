package access

import (
	"database/sql"
	_ "github.com/mattn/go-sqlite3"
	"testing"
)

func TestClaimAndLogin(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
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
