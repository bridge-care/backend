package database

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const migrationAdvisoryLockID int64 = 728391045

var ErrMigrationHistory = errors.New("unrecognized migration history")

func RunMigrations(ctx context.Context, pool *pgxpool.Pool, source fs.FS) error {
	return runMigrations(ctx, pool, source, false)
}

func RunServiceMigrations(ctx context.Context, pool *pgxpool.Pool, source fs.FS) error {
	return runMigrations(ctx, pool, source, true)
}

func runMigrations(ctx context.Context, pool *pgxpool.Pool, source fs.FS, requireKnownHistory bool) error {
	upFiles, err := listUpMigrations(source)
	if err != nil {
		return err
	}
	conn, release, err := acquireMigrationConn(ctx, pool)
	if err != nil {
		return err
	}
	defer release()
	if requireKnownHistory {
		if err := checkMigrationHistory(ctx, conn, upFiles); err != nil {
			return err
		}
	}
	if err := ensureMigrationsTable(ctx, conn); err != nil {
		return err
	}
	for _, fileName := range upFiles {
		if err := applyUpMigration(ctx, conn, source, fileName); err != nil {
			return err
		}
	}
	return nil
}

func checkMigrationHistory(ctx context.Context, conn *pgxpool.Conn, upFiles []string) error {
	var exists bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass('schema_migrations') IS NOT NULL`).Scan(&exists); err != nil {
		return err
	}
	var versions []string
	if exists {
		rows, err := conn.Query(ctx, `SELECT version FROM schema_migrations`)
		if err != nil {
			return err
		}
		versions, err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
	}
	if len(versions) == 0 {
		return requireEmptyServiceDatabase(ctx, conn)
	}
	known := make(map[string]bool, len(upFiles))
	for _, file := range upFiles {
		known[strings.TrimSuffix(file, ".up.sql")] = true
	}
	for _, version := range versions {
		if !known[version] {
			return ErrMigrationHistory
		}
	}
	return nil
}

func requireEmptyServiceDatabase(ctx context.Context, conn *pgxpool.Conn) error {
	var hasTables bool
	err := conn.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p', 'f')
		  AND c.oid IS DISTINCT FROM to_regclass('schema_migrations')
		  AND NOT EXISTS (
			SELECT 1 FROM pg_depend d
			WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.objsubid = 0
			  AND d.refclassid = 'pg_extension'::regclass AND d.deptype = 'e'
		  )
	)`).Scan(&hasTables)
	if err != nil {
		return err
	}
	if hasTables {
		return ErrMigrationHistory
	}
	return nil
}

func RollbackMigration(ctx context.Context, pool *pgxpool.Pool, migrationsDir string, steps int) error {
	if steps <= 0 {
		return fmt.Errorf("rollback steps must be positive, got %d", steps)
	}

	conn, release, err := acquireMigrationConn(ctx, pool)
	if err != nil {
		return err
	}
	defer release()

	versions, err := fetchRollbackVersions(ctx, conn, steps)
	if err != nil {
		return err
	}

	dirFS := os.DirFS(migrationsDir)
	for _, version := range versions {
		downFile := version + ".down.sql"
		content, err := fs.ReadFile(dirFS, downFile)
		if err != nil {
			return fmt.Errorf("read rollback file %s error: %w", downFile, err)
		}
		if err := executeMigrationTx(ctx, conn, string(content), version, false); err != nil {
			return fmt.Errorf("rollback migration %s error: %w", version, err)
		}
	}
	return nil
}

func acquireMigrationConn(ctx context.Context, pool *pgxpool.Pool) (*pgxpool.Conn, func(), error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("acquire migration connection error: %w", err)
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationAdvisoryLockID); err != nil {
		conn.Release()
		return nil, nil, fmt.Errorf("acquire migration advisory lock error: %w", err)
	}

	release := func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, "SELECT pg_advisory_unlock($1)", migrationAdvisoryLockID)
		conn.Release()
	}
	return conn, release, nil
}

func ensureMigrationsTable(ctx context.Context, conn *pgxpool.Conn) error {
	query := `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version VARCHAR(100) PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
		)
	`
	if _, err := conn.Exec(ctx, query); err != nil {
		return fmt.Errorf("create schema_migrations table error: %w", err)
	}
	return nil
}

func listUpMigrations(dirFS fs.FS) ([]string, error) {
	entries, err := fs.ReadDir(dirFS, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations directory error: %w", err)
	}

	var upFiles []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".up.sql") {
			upFiles = append(upFiles, entry.Name())
		}
	}
	sort.Strings(upFiles)
	return upFiles, nil
}

func applyUpMigration(ctx context.Context, conn *pgxpool.Conn, dirFS fs.FS, fileName string) error {
	version := strings.TrimSuffix(fileName, ".up.sql")
	var applied bool
	err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)", version).Scan(&applied)
	if err != nil {
		return fmt.Errorf("check migration version %s error: %w", version, err)
	}
	if applied {
		return nil
	}

	content, err := fs.ReadFile(dirFS, fileName)
	if err != nil {
		return fmt.Errorf("read migration file %s error: %w", fileName, err)
	}
	if err := executeMigrationTx(ctx, conn, string(content), version, true); err != nil {
		return fmt.Errorf("execute migration %s error: %w", fileName, err)
	}
	return nil
}

func fetchRollbackVersions(ctx context.Context, conn *pgxpool.Conn, steps int) ([]string, error) {
	rows, err := conn.Query(ctx, "SELECT version FROM schema_migrations ORDER BY version DESC LIMIT $1", steps)
	if err != nil {
		return nil, fmt.Errorf("query applied migrations error: %w", err)
	}
	defer rows.Close()

	var versions []string
	for rows.Next() {
		var version string
		if err := rows.Scan(&version); err != nil {
			return nil, fmt.Errorf("scan migration version error: %w", err)
		}
		versions = append(versions, version)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate migration versions error: %w", err)
	}
	return versions, nil
}

func executeMigrationTx(ctx context.Context, conn *pgxpool.Conn, sqlText string, version string, isUp bool) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin migration transaction error: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '5s'"); err != nil {
		return fmt.Errorf("set lock_timeout error: %w", err)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = '30s'"); err != nil {
		return fmt.Errorf("set statement_timeout error: %w", err)
	}
	if _, err := tx.Exec(ctx, sqlText); err != nil {
		return err
	}

	if isUp {
		_, err = tx.Exec(ctx, "INSERT INTO schema_migrations (version) VALUES ($1)", version)
	} else {
		_, err = tx.Exec(ctx, "DELETE FROM schema_migrations WHERE version = $1", version)
	}
	if err != nil {
		return fmt.Errorf("update schema_migrations error: %w", err)
	}
	return tx.Commit(ctx)
}
