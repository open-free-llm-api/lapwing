package metrics

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestCloseDrainsQueue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stats.db")
	m, err := InitMetrics(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		m.Record("p", "m", 1, 1, 0, 0, nil)
	}
	m.Close()
	m.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err = db.QueryRow("SELECT COUNT(*) FROM requests").Scan(&n); err != nil || n != 20 {
		t.Fatalf("count=%d err=%v", n, err)
	}
}
