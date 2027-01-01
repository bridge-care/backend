package testutil

import (
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func CreateDatabase(t *testing.T, env *TestEnv, name string) (*pgxpool.Pool, string) {
	t.Helper()
	if _, err := env.PGPool.Exec(t.Context(), "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	dsn, err := url.Parse(env.DatabaseURL)
	if err != nil {
		t.Fatal("invalid test postgres URL")
	}
	dsn.Path = "/" + name
	pool, err := pgxpool.New(t.Context(), dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, dsn.String()
}
