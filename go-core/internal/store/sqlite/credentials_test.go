package sqlite

import (
	"context"
	"testing"
)

func TestCredentialBytesKeepSQLiteTextStorage(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	site := testSite(t, st, "opaque")
	password := []byte("v1:opaque-password")
	session := []byte("v1:opaque-session")
	if err := st.UpdateSitePassword(ctx, site.ID, password); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSession(ctx, site.ID, session, "Bearer"); err != nil {
		t.Fatal(err)
	}
	var p, s, a string
	if err := st.db.QueryRowContext(ctx, `SELECT typeof(password_enc),typeof(session_enc),typeof(access_token) FROM sites WHERE id=?`, site.ID).Scan(&p, &s, &a); err != nil {
		t.Fatal(err)
	}
	if p != "text" || s != "text" || a != "text" {
		t.Fatalf("credential storage class changed: %s %s %s", p, s, a)
	}
	got, err := st.GetSite(ctx, site.ID)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.PasswordEnc) != string(password) || string(got.SessionEnc) != string(session) || len(got.AccessToken) != 0 {
		t.Fatal("opaque credentials changed")
	}
	if err := st.SaveSession(ctx, site.ID, nil, ""); err != nil {
		t.Fatal(err)
	}
	got, err = st.GetSite(ctx, site.ID)
	if err != nil || len(got.SessionEnc) != 0 {
		t.Fatal("empty credential not preserved", err)
	}
}
