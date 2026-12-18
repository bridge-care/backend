package database

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

func RunMigrations(ctx context.Context, pool *pgxpool.Pool, migrationsDir string) error {
	dirFS := os.DirFS(migrationsDir)
	entries, err := fs.ReadDir(dirFS, ".")
	if err != nil {
		return fmt.Errorf("read migrations directory error: %w", err)
	}

	var upFiles []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".up.sql") {
			upFiles = append(upFiles, entry.Name())
		}
	}
	sort.Strings(upFiles)

	for _, fileName := range upFiles {
		content, err := fs.ReadFile(dirFS, fileName)
		if err != nil {
			return fmt.Errorf("read migration file %s error: %w", fileName, err)
		}

		_, err = pool.Exec(ctx, string(content))
		if err != nil {
			return fmt.Errorf("execute migration %s error: %w", fileName, err)
		}
	}

	return nil
}
