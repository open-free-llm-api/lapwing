package cloud

import (
	"database/sql"
	"encoding/json"
	"time"
)

type persistedSession struct {
	AutoSync       bool   `json:"auto_sync"`
	CatalogClaimed bool   `json:"catalog_claimed"`
	CatalogVersion string `json:"catalog_version,omitempty"`
	Token          string `json:"token"`
	UserID         string `json:"user_id,omitempty"`
	Email          string `json:"email,omitempty"`
	Name           string `json:"name,omitempty"`
	AvatarURL      string `json:"avatar_url,omitempty"`
	IsPro          bool   `json:"is_pro"`
	Plan           string `json:"plan,omitempty"`
	PlanExpiresAt  string `json:"plan_expires_at,omitempty"`
	LastSyncAt     int64  `json:"last_sync_at,omitempty"`
	ETag           string `json:"etag,omitempty"`
}

func initSessionSchema(db *sql.DB) error {
	if db == nil {
		return nil
	}
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS cloud_session (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		payload TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	)`)
	return err
}

func loadSessionFromDB(db *sql.DB) Session {
	if db == nil {
		return Session{}
	}
	if err := initSessionSchema(db); err != nil {
		return Session{}
	}
	var raw string
	if err := db.QueryRow(`SELECT payload FROM cloud_session WHERE id = 1`).Scan(&raw); err != nil || raw == "" {
		return Session{}
	}
	var ps persistedSession
	if err := json.Unmarshal([]byte(raw), &ps); err != nil || ps.Token == "" {
		return Session{}
	}
	return Session{
		LoggedIn: true,
		AutoSync: ps.AutoSync, CatalogClaimed: ps.CatalogClaimed, CatalogVersion: ps.CatalogVersion,
		Token:         ps.Token,
		UserID:        ps.UserID,
		Email:         ps.Email,
		Name:          ps.Name,
		AvatarURL:     ps.AvatarURL,
		IsPro:         ps.IsPro,
		Plan:          ps.Plan,
		PlanExpiresAt: ps.PlanExpiresAt,
		LastSyncAt:    ps.LastSyncAt,
		ETag:          ps.ETag,
	}
}

func saveSessionToDB(db *sql.DB, sess Session) error {
	if db == nil {
		return nil
	}
	if err := initSessionSchema(db); err != nil {
		return err
	}
	if !sess.LoggedIn || sess.Token == "" {
		_, err := db.Exec(`DELETE FROM cloud_session WHERE id = 1`)
		return err
	}
	ps := persistedSession{
		AutoSync: sess.AutoSync, CatalogClaimed: sess.CatalogClaimed, CatalogVersion: sess.CatalogVersion,
		Token:         sess.Token,
		UserID:        sess.UserID,
		Email:         sess.Email,
		Name:          sess.Name,
		AvatarURL:     sess.AvatarURL,
		IsPro:         sess.IsPro,
		Plan:          sess.Plan,
		PlanExpiresAt: sess.PlanExpiresAt,
		LastSyncAt:    sess.LastSyncAt,
		ETag:          sess.ETag,
	}
	b, err := json.Marshal(ps)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO cloud_session (id, payload, updated_at) VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET payload = excluded.payload, updated_at = excluded.updated_at`,
		string(b), time.Now().Unix(),
	)
	return err
}

func clearSessionFromDB(db *sql.DB) error {
	if db == nil {
		return nil
	}
	if err := initSessionSchema(db); err != nil {
		return err
	}
	_, err := db.Exec(`DELETE FROM cloud_session WHERE id = 1`)
	return err
}

// The public directory version belongs to local configuration, not the login session.
func initCatalogState(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS cloud_catalog_state (id INTEGER PRIMARY KEY CHECK(id=1), version TEXT NOT NULL)`)
	return err
}
func loadCatalogVersion(db *sql.DB) string {
	if db == nil || initCatalogState(db) != nil {
		return ""
	}
	var version string
	_ = db.QueryRow(`SELECT version FROM cloud_catalog_state WHERE id=1`).Scan(&version)
	return version
}
func saveCatalogVersion(db *sql.DB, version string) error {
	if err := initCatalogState(db); err != nil {
		return err
	}
	_, err := db.Exec(`INSERT INTO cloud_catalog_state(id,version) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET version=excluded.version`, version)
	return err
}
