package store

import (
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/migrations"
)

func TestParseName(t *testing.T) {
	cases := []struct {
		file    string
		version int
		name    string
		ok      bool
	}{
		{"0001_init.sql", 1, "init", true},
		{"0042_seed_catalog.sql", 42, "seed_catalog", true},
		{"0000_zero.sql", 0, "", false},
		{"1_init.sql", 0, "", false},
		{"0001-init.sql", 0, "", false},
		{"0001_Init.sql", 0, "", false},
		{"0001_init.SQL", 0, "", false},
	}
	for _, tc := range cases {
		v, n, err := ParseName(tc.file)
		if tc.ok != (err == nil) || v != tc.version || n != tc.name {
			t.Errorf("ParseName(%q) = %d, %q, %v", tc.file, v, n, err)
		}
		if err != nil && !errors.Is(err, ErrBadMigrationName) {
			t.Errorf("ParseName(%q) err = %v, want ErrBadMigrationName", tc.file, err)
		}
	}
}

func TestLoadMigrationsSortsAndIgnoresNonSQL(t *testing.T) {
	fsys := fstest.MapFS{
		"0002_b.sql": {Data: []byte("SELECT 2;")},
		"0001_a.sql": {Data: []byte("SELECT 1;")},
		"README.md":  {Data: []byte("docs")},
		"embed.go":   {Data: []byte("package migrations")},
	}
	ms, err := LoadMigrations(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 || ms[0].Version != 1 || ms[1].Version != 2 {
		t.Fatalf("got %+v", ms)
	}
	if ms[0].Checksum != sha256.Sum256([]byte("SELECT 1;")) {
		t.Fatal("checksum is not sha256 of the file")
	}
}

func TestLoadMigrationsRejectsDuplicatesAndBadNames(t *testing.T) {
	for name, fsys := range map[string]fstest.MapFS{
		"duplicate": {"0001_a.sql": {Data: []byte("x")}, "0001_b.sql": {Data: []byte("y")}},
		"bad name":  {"init.sql": {Data: []byte("x")}},
	} {
		if _, err := LoadMigrations(fsys); !errors.Is(err, ErrBadMigrationName) {
			t.Errorf("%s: err = %v, want ErrBadMigrationName", name, err)
		}
	}
}

func TestLoadMigrationsRejectsGaps(t *testing.T) {
	for name, fsys := range map[string]fstest.MapFS{
		"gap":           {"0001_a.sql": {Data: []byte("x")}, "0003_c.sql": {Data: []byte("y")}},
		"missing first": {"0002_b.sql": {Data: []byte("x")}},
	} {
		if _, err := LoadMigrations(fsys); !errors.Is(err, ErrMigrationGap) {
			t.Errorf("%s: err = %v, want ErrMigrationGap", name, err)
		}
	}
}

func applied(ms ...Migration) map[int]appliedRow {
	out := map[int]appliedRow{}
	for _, m := range ms {
		out[m.Version] = appliedRow{name: m.Name, checksum: m.Checksum[:]}
	}
	return out
}

func mig(v int, name, body string) Migration {
	return Migration{Version: v, Name: name, SQL: body, Checksum: sha256.Sum256([]byte(body))}
}

func TestVerifyAppliedDetectsEdit(t *testing.T) {
	orig := mig(1, "a", "old")
	if err := verifyApplied([]Migration{mig(1, "a", "new")}, applied(orig)); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("edited body: err = %v, want ErrChecksumMismatch", err)
	}
	if err := verifyApplied([]Migration{mig(1, "renamed", "old")}, applied(orig)); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("renamed file: err = %v, want ErrChecksumMismatch", err)
	}
	if err := verifyApplied([]Migration{orig, mig(2, "b", "x")}, applied(orig)); err != nil {
		t.Fatalf("unchanged file refused: %v", err)
	}
}

func TestVerifyAppliedRefusesOutOfOrder(t *testing.T) {
	m1, m2, m3 := mig(1, "a", "1"), mig(2, "b", "2"), mig(3, "c", "3")
	// 0001 and 0003 applied (e.g. by another branch's binary), 0002 pending: refuse.
	if err := verifyApplied([]Migration{m1, m2, m3}, applied(m1, m3)); !errors.Is(err, ErrOutOfOrder) {
		t.Fatalf("err = %v, want ErrOutOfOrder", err)
	}
	// Applied versions this binary does not know (a newer release) are fine: expand/contract (D-44).
	if err := verifyApplied([]Migration{m1, m2}, applied(m1, m2, m3)); err != nil {
		t.Fatalf("newer schema refused: %v", err)
	}
}

func TestEmbeddedMigrationsParse(t *testing.T) {
	ms, err := LoadMigrations(migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) == 0 || ms[0].Version != 1 {
		t.Fatalf("embedded migrations = %+v, want 0001 first", ms)
	}
	for i, m := range ms {
		if m.Version != i+1 {
			t.Fatalf("gap in migration versions at %04d", m.Version)
		}
	}
}

func TestPurchaseUnknownMigrationStateConstraint(t *testing.T) {
	ms, err := LoadMigrations(migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if m.Version != 6 {
			continue
		}
		if m.Name != "purchase_unknown" || !strings.Contains(m.SQL, "'PENDING', 'UNKNOWN', 'SETTLED'") {
			t.Fatalf("migration 0006 does not define the purchase state contract: %s", m.SQL)
		}
		return
	}
	t.Fatal("migration 0006_purchase_unknown.sql is missing")
}
