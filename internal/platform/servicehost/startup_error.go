package servicehost

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"regexp"
	"syscall"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/nats-io/nats.go"
	goredis "github.com/redis/go-redis/v9"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/platform/redis"
)

var sqlState = regexp.MustCompile(`^[A-Z0-9]{5}$`)

func startupFailure(stage string, err error) error {
	return fmt.Errorf("%s: %s", stage, startupCause(err))
}

func startupCause(err error) string {
	var pg *pgconn.PgError
	var pgConfig *pgconn.ParseConfigError
	var dns *net.DNSError
	var urlErr *url.Error
	var certificate *tls.CertificateVerificationError
	var network net.Error
	switch {
	case errors.Is(err, database.ErrMigrationHistory):
		return database.ErrMigrationHistory.Error()
	case errors.As(err, &pg) && sqlState.MatchString(pg.Code):
		return "PostgreSQL SQLSTATE " + pg.Code
	case errors.As(err, &pgConfig):
		return "invalid PostgreSQL connection settings"
	case errors.Is(err, redis.ErrInvalidConnectionSettings):
		return redis.ErrInvalidConnectionSettings.Error()
	case errors.Is(err, nats.ErrAuthorization), goredis.HasErrorPrefix(err, "WRONGPASS"), goredis.HasErrorPrefix(err, "NOAUTH"):
		return "authentication rejected"
	case errors.Is(err, nats.ErrNoServers):
		return "no NATS servers available"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, context.DeadlineExceeded), pgconn.Timeout(err):
		return "connection or operation timed out"
	case errors.Is(err, context.Canceled):
		return "startup canceled"
	case errors.As(err, &dns):
		return "DNS resolution failed"
	case errors.As(err, &certificate):
		return "TLS certificate verification failed"
	case errors.As(err, &network) && network.Timeout():
		return "network timeout"
	case errors.As(err, &urlErr):
		return "endpoint URL or connection is invalid"
	case errors.Is(err, fs.ErrNotExist):
		return "migration file or directory not found"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	default:
		return "unexpected initialization error"
	}
}
