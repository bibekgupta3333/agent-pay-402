package store

import (
	"crypto/sha256"
	"errors"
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

func TestVerifyAppliedDetectsEdit(t *testing.T) {
	ms := []Migration{{Version: 1, Name: "a", Checksum: sha256.Sum256([]byte("new"))}}
	old := sha256.Sum256([]byte("old"))
	if err := verifyApplied(ms, map[int][]byte{1: old[:]}); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("err = %v, want ErrChecksumMismatch", err)
	}
	same := ms[0].Checksum
	if err := verifyApplied(ms, map[int][]byte{1: same[:]}); err != nil {
		t.Fatalf("unchanged file refused: %v", err)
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
