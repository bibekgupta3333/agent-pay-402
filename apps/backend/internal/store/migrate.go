package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// migrationLockID is the pg_advisory_lock key held while migrating (docs/data-model.md §1).
const migrationLockID int64 = 4020001

// ErrChecksumMismatch means an already-applied migration file was edited. Fix forward with a new file.
var ErrChecksumMismatch = errors.New("applied migration was edited")

// ErrBadMigrationName means a .sql file does not follow NNNN_name.sql or a version is duplicated.
var ErrBadMigrationName = errors.New("bad migration file name")

const createSchemaMigrations = `
CREATE TABLE IF NOT EXISTS schema_migrations (
  version    INT PRIMARY KEY,
  name       TEXT NOT NULL,
  checksum   BYTEA NOT NULL,
  applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
)`

// Migration is one embedded SQL file.
type Migration struct {
	Version  int
	Name     string
	SQL      string
	Checksum [sha256.Size]byte
}

var migrationName = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.sql$`)

// ParseName splits "0001_init.sql" into (1, "init"). It is pure.
func ParseName(file string) (version int, name string, err error) {
	m := migrationName.FindStringSubmatch(file)
	if m == nil {
		return 0, "", fmt.Errorf("%q (want NNNN_name.sql): %w", file, ErrBadMigrationName)
	}
	version, _ = strconv.Atoi(m[1])
	if version == 0 {
		return 0, "", fmt.Errorf("%q: version 0 is reserved: %w", file, ErrBadMigrationName)
	}
	return version, m[2], nil
}

// LoadMigrations reads every *.sql file at the root of fsys, sorted by version.
// Non-.sql files (README.md, embed.go) are ignored.
func LoadMigrations(fsys fs.FS) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	var out []Migration
	seen := map[int]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		version, name, err := ParseName(e.Name())
		if err != nil {
			return nil, err
		}
		if prev, dup := seen[version]; dup {
			return nil, fmt.Errorf("%q and %q share version %d: %w", prev, e.Name(), version, ErrBadMigrationName)
		}
		seen[version] = e.Name()
		body, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", e.Name(), err)
		}
		out = append(out, Migration{Version: version, Name: name, SQL: string(body), Checksum: sha256.Sum256(body)})
	}
	slices.SortFunc(out, func(a, b Migration) int { return a.Version - b.Version })
	return out, nil
}

// Migrator applies embedded migrations forward-only (D-29, D-44 expand/contract).
type Migrator struct {
	pool *pgxpool.Pool
	fsys fs.FS
	log  *slog.Logger
}

// NewMigrator builds a Migrator over fsys (normally migrations.FS). A nil log discards output.
func NewMigrator(pool *pgxpool.Pool, fsys fs.FS, log *slog.Logger) *Migrator {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Migrator{pool: pool, fsys: fsys, log: log}
}

// LatestVersion is the highest version in fsys: what this binary was built for (D-44 readiness).
func (m *Migrator) LatestVersion() (int, error) {
	ms, err := LoadMigrations(m.fsys)
	if err != nil || len(ms) == 0 {
		return 0, err
	}
	return ms[len(ms)-1].Version, nil
}

// Migrate applies every pending migration in version order, each in its own transaction together with
// its schema_migrations row, while holding a session advisory lock so concurrent instances serialise.
// Applied files are skipped; an applied file whose checksum changed is refused with ErrChecksumMismatch
// before anything new is applied. It returns how many migrations it applied.
func (m *Migrator) Migrate(ctx context.Context) (int, error) {
	ms, err := LoadMigrations(m.fsys)
	if err != nil {
		return 0, err
	}
	conn, err := m.pool.Acquire(ctx)
	if err != nil {
		return 0, fmt.Errorf("acquire conn: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationLockID); err != nil {
		return 0, fmt.Errorf("advisory lock: %w", err)
	}
	defer func() {
		if _, err := conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", migrationLockID); err != nil {
			// Closing the session releases the lock; the pool discards the closed conn.
			_ = conn.Conn().Close(context.WithoutCancel(ctx))
		}
	}()

	if _, err := conn.Exec(ctx, createSchemaMigrations); err != nil {
		return 0, fmt.Errorf("create schema_migrations: %w", err)
	}
	applied, err := appliedChecksums(ctx, conn.Conn())
	if err != nil {
		return 0, err
	}
	if err := verifyApplied(ms, applied); err != nil {
		return 0, err
	}

	count := 0
	for _, mig := range ms {
		if _, done := applied[mig.Version]; done {
			continue
		}
		if err := applyOne(ctx, conn.Conn(), mig); err != nil {
			return count, err
		}
		m.log.InfoContext(ctx, "migration applied", "version", mig.Version, "name", mig.Name)
		count++
	}
	return count, nil
}

// verifyApplied refuses to run if any applied file in ms has been edited. Pure.
func verifyApplied(ms []Migration, applied map[int][]byte) error {
	for _, mig := range ms {
		sum, ok := applied[mig.Version]
		if ok && !bytes.Equal(sum, mig.Checksum[:]) {
			return fmt.Errorf("%04d_%s.sql: checksum %s, applied %s (add a new migration instead): %w",
				mig.Version, mig.Name, hex.EncodeToString(mig.Checksum[:8]), hex.EncodeToString(sum[:min(8, len(sum))]), ErrChecksumMismatch)
		}
	}
	return nil
}

func appliedChecksums(ctx context.Context, conn *pgx.Conn) (map[int][]byte, error) {
	rows, err := conn.Query(ctx, "SELECT version, checksum FROM schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	out := map[int][]byte{}
	var (
		version int
		sum     []byte
	)
	_, err = pgx.ForEachRow(rows, []any{&version, &sum}, func() error {
		out[version] = slices.Clone(sum)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan schema_migrations: %w", err)
	}
	return out, nil
}

func applyOne(ctx context.Context, conn *pgx.Conn, mig Migration) error {
	err := pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		// No arguments: pgx uses the simple protocol, so a file may hold many statements.
		if _, err := tx.Exec(ctx, mig.SQL); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			"INSERT INTO schema_migrations (version, name, checksum) VALUES ($1, $2, $3)",
			mig.Version, mig.Name, mig.Checksum[:])
		return err
	})
	if err != nil {
		return fmt.Errorf("apply %04d_%s.sql: %w", mig.Version, mig.Name, err)
	}
	return nil
}

// Querier is the one method SchemaVersion needs; *pgxpool.Pool, *pgx.Conn and pgx.Tx satisfy it.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// SchemaVersion returns the highest applied migration version, or 0 if schema_migrations does not
// exist yet. Pods are ready only when this is at or above their LatestVersion (D-44).
func SchemaVersion(ctx context.Context, q Querier) (int, error) {
	// Two queries: a missing table cannot be referenced even in an untaken CASE branch.
	var exists bool
	if err := q.QueryRow(ctx, "SELECT to_regclass('schema_migrations') IS NOT NULL").Scan(&exists); err != nil {
		return 0, fmt.Errorf("schema version: %w", err)
	}
	if !exists {
		return 0, nil
	}
	var v int
	if err := q.QueryRow(ctx, "SELECT COALESCE(max(version), 0) FROM schema_migrations").Scan(&v); err != nil {
		return 0, fmt.Errorf("schema version: %w", err)
	}
	return v, nil
}
