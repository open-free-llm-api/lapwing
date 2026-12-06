package telemetry

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	secretKeyInstallID       = "telemetry_install_id"
	secretKeyLastHeartbeatAt = "telemetry_last_heartbeat_at"
)

type store struct {
	mu              sync.Mutex
	db              *sql.DB
	installID       string
	loadedFromDB    bool
	schemaReady     bool
	lastHeartbeatAt int64
}

func newStore(db *sql.DB) *store {
	s := &store{db: db}
	if db != nil {
		if ensureSecretsTable(db) == nil {
			s.schemaReady = true
		}
	}
	return s
}

func (s *store) ensureSchemaLocked() error {
	if s.db == nil || s.schemaReady {
		return nil
	}
	if err := ensureSecretsTable(s.db); err != nil {
		return err
	}
	s.schemaReady = true
	return nil
}

func ensureSecretsTable(db *sql.DB) error {
	if db == nil {
		return nil
	}
	_, err := db.Exec(`
	CREATE TABLE IF NOT EXISTS gateway_secrets (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	);`)
	return err
}

func (s *store) attachDB(db *sql.DB) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.db = db
	s.loadedFromDB = false
	s.schemaReady = false
	if db != nil {
		if ensureSecretsTable(db) == nil {
			s.schemaReady = true
		}
	}
}

func (s *store) getOrCreateInstallID(nowUnix int64) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db != nil {
		if s.loadedFromDB && IsValidUUID(s.installID) {
			return s.installID, nil
		}
		_ = s.ensureSchemaLocked()
		var existing string
		if err := s.db.QueryRow(`SELECT value FROM gateway_secrets WHERE key = ?`, secretKeyInstallID).Scan(&existing); err == nil {
			existing = strings.TrimSpace(existing)
			if IsValidUUID(existing) {
				s.installID = existing
				s.loadedFromDB = true
				return existing, nil
			}
		}
		if IsValidUUID(s.installID) {
			if err := upsertSecret(s.db, secretKeyInstallID, s.installID, nowUnix); err == nil {
				s.loadedFromDB = true
				return s.installID, nil
			}
		}
		fresh, err := NewUUIDv4()
		if err != nil {
			return "", err
		}
		if err := upsertSecret(s.db, secretKeyInstallID, fresh, nowUnix); err != nil {
			// Fall back to in-memory ID if DB write temporarily fails.
			s.installID = fresh
			return fresh, nil
		}
		s.installID = fresh
		s.loadedFromDB = true
		return fresh, nil
	}

	if IsValidUUID(s.installID) {
		return s.installID, nil
	}
	fresh, err := NewUUIDv4()
	if err != nil {
		return "", err
	}
	s.installID = fresh
	return fresh, nil
}

func (s *store) resetInstallID(nowUnix int64) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	fresh, err := NewUUIDv4()
	if err != nil {
		return "", err
	}
	if s.db != nil {
		if err := s.ensureSchemaLocked(); err != nil {
			return "", err
		}
		if err := upsertSecret(s.db, secretKeyInstallID, fresh, nowUnix); err != nil {
			return "", err
		}
		s.loadedFromDB = true
	}
	s.installID = fresh
	return fresh, nil
}

func (s *store) getLastHeartbeatAt() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db != nil {
		var raw string
		if err := s.db.QueryRow(`SELECT value FROM gateway_secrets WHERE key = ?`, secretKeyLastHeartbeatAt).Scan(&raw); err == nil {
			if ts, parseErr := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); parseErr == nil && ts > 0 {
				s.lastHeartbeatAt = ts
				return ts
			}
		}
	}
	return s.lastHeartbeatAt
}

func (s *store) setLastHeartbeatAt(ts int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.lastHeartbeatAt = ts
	if s.db != nil {
		if err := s.ensureSchemaLocked(); err != nil {
			return err
		}
		return upsertSecret(s.db, secretKeyLastHeartbeatAt, strconv.FormatInt(ts, 10), ts)
	}
	return nil
}

func upsertSecret(db *sql.DB, key, value string, nowUnix int64) error {
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}
	_, err := db.Exec(`
		INSERT INTO gateway_secrets (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at
	`, key, value, nowUnix)
	return err
}

// NewUUIDv4 generates a random RFC 4122 version 4 UUID using crypto/rand.
func NewUUIDv4() (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// IsValidUUID validates standard 36-character lowercase/uppercase hyphenated UUID syntax.
func IsValidUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
