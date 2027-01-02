package architecture

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bridge-care/backend/internal/platform/database"
	"github.com/bridge-care/backend/internal/testutil"
	"github.com/bridge-care/backend/services/notification"
	"github.com/bridge-care/backend/services/reporting"
)

func TestServiceSchemasMatchOwnedTables(t *testing.T) {
	mono := testutil.SetupIsolatedTestEnv(t)
	for _, name := range []string{"notification", "reporting", "payment", "ambulance", "consultation", "booking", "identity"} {
		t.Run(name, func(t *testing.T) {
			pool := openServiceDatabase(t, mono, name)
			tables := strings.Fields(tableOwners[name] + " " + tableOwners["shared"])
			got := schemaRows(t, pool, `SELECT c.relname::text FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='public' AND c.relkind IN ('r','p')
 AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid='pg_class'::regclass AND d.objid=c.oid AND d.refclassid='pg_extension'::regclass AND d.deptype='e') ORDER BY 1`, nil)
			if name == "ambulance" {
				extensions := schemaRows(t, pool, `SELECT extname::text FROM pg_extension ORDER BY extname`, nil)
				if want := []string{"plpgsql", "postgis", "uuid-ossp"}; !reflect.DeepEqual(want, extensions) {
					t.Errorf("unexpected extensions: got %v, want %v", extensions, want)
				}
			}
			if len(got) != len(tables) {
				t.Errorf("unexpected tables: %v", got)
			}
			for _, table := range tables {
				for kind, query := range schemaQueries {
					want, got := schemaRows(t, mono.PGPool, query, table), schemaRows(t, pool, query, table)
					if !reflect.DeepEqual(want, got) {
						t.Errorf("%s %s: got %v, want %v", table, kind, got, want)
					}
				}
			}
		})
	}
}

func openServiceDatabase(t *testing.T, mono *testutil.TestEnv, name string) *pgxpool.Pool {
	t.Helper()
	pool := createServiceTestDatabase(t, mono, name)
	if err := database.RunServiceMigrations(t.Context(), pool, serviceMigrations[name]); err != nil {
		t.Fatal(err)
	}
	return pool
}

func createServiceTestDatabase(t *testing.T, mono *testutil.TestEnv, name string) *pgxpool.Pool {
	t.Helper()
	pool, _ := testutil.CreateDatabase(t, mono, name)
	return pool
}

var serviceMigrations = map[string]fs.FS{
	"notification": notification.Migrations(),
	"reporting":    reporting.Migrations(),
	"payment":      os.DirFS(filepath.Join(testutil.BackendRoot(), "services/payment/migrations")),
	"ambulance":    os.DirFS(filepath.Join(testutil.BackendRoot(), "services/ambulance/migrations")),
	"consultation": os.DirFS(filepath.Join(testutil.BackendRoot(), "services/consultation/migrations")),
	"identity":     os.DirFS(filepath.Join(testutil.BackendRoot(), "services/identity/migrations")),
	"booking":      os.DirFS(filepath.Join(testutil.BackendRoot(), "services/booking/migrations")),
}

var schemaQueries = map[string]string{
	"columns": `SELECT jsonb_build_array(a.attname, format_type(a.atttypid,a.atttypmod), a.attnotnull, a.attidentity, a.attgenerated, pg_get_expr(d.adbin,d.adrelid))::text
 FROM pg_attribute a LEFT JOIN pg_attrdef d ON (d.adrelid,d.adnum)=(a.attrelid,a.attnum)
 WHERE a.attrelid=to_regclass('public.' || $1) AND a.attnum>0 AND NOT a.attisdropped ORDER BY a.attnum`,
	"constraints": `SELECT jsonb_build_array(conname,convalidated,pg_get_constraintdef(oid))::text FROM pg_constraint WHERE conrelid=to_regclass('public.' || $1) ORDER BY conname`,
	"indexes":     `SELECT indexdef FROM pg_indexes WHERE schemaname='public' AND tablename=$1 ORDER BY indexname`,
	"enums": `WITH RECURSIVE types(oid) AS (
  SELECT atttypid FROM pg_attribute WHERE attrelid=to_regclass('public.' || $1) AND attnum>0 AND NOT attisdropped
  UNION SELECT COALESCE(NULLIF(t.typbasetype,0),t.typelem) FROM pg_type t JOIN types d ON t.oid=d.oid WHERE t.typbasetype<>0 OR t.typelem<>0
 ) SELECT jsonb_build_array(n.nspname,t.typname,e.enumlabel)::text FROM types d JOIN pg_type t ON t.oid=d.oid
 JOIN pg_enum e ON e.enumtypid=t.oid JOIN pg_namespace n ON n.oid=t.typnamespace ORDER BY n.nspname,t.typname,e.enumsortorder`,
	"triggers": `SELECT jsonb_build_array(t.tgname,t.tgenabled,pg_get_triggerdef(t.oid),pg_get_functiondef(t.tgfoid))::text
 FROM pg_trigger t WHERE t.tgrelid=to_regclass('public.' || $1) AND NOT t.tgisinternal ORDER BY t.tgname`,
	"extensions": `WITH RECURSIVE target(oid) AS (SELECT to_regclass('public.' || $1)),
 roots(classid,objid) AS (
  SELECT 'pg_class'::regclass::oid,oid::oid FROM target
  UNION SELECT 'pg_type'::regclass, a.atttypid FROM pg_attribute a JOIN target t ON a.attrelid=t.oid WHERE a.attnum>0 AND NOT a.attisdropped
  UNION SELECT 'pg_attrdef'::regclass, d.oid FROM pg_attrdef d JOIN target t ON d.adrelid=t.oid
  UNION SELECT 'pg_constraint'::regclass, c.oid FROM pg_constraint c JOIN target t ON c.conrelid=t.oid
  UNION SELECT 'pg_class'::regclass, i.indexrelid FROM pg_index i JOIN target t ON i.indrelid=t.oid
  UNION SELECT 'pg_trigger'::regclass, g.oid FROM pg_trigger g JOIN target t ON g.tgrelid=t.oid
 ), dependencies(classid,objid) AS (
  SELECT classid,objid FROM roots
  UNION SELECT d.refclassid,d.refobjid FROM pg_depend d JOIN dependencies r ON (d.classid,d.objid)=(r.classid,r.objid)
 ) SELECT jsonb_build_array(e.extname,e.extversion,n.nspname)::text FROM dependencies d JOIN pg_extension e ON d.objid=e.oid
 JOIN pg_namespace n ON n.oid=e.extnamespace WHERE d.classid='pg_extension'::regclass ORDER BY e.extname`,
}

func schemaRows(t *testing.T, pool *pgxpool.Pool, query string, arg any) []string {
	t.Helper()
	var args []any
	if arg != nil {
		args = append(args, arg)
	}
	rows, err := pool.Query(t.Context(), query, args...)
	if err != nil {
		t.Fatal(err)
	}
	values, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return values
}

func TestServiceMigrationRejectsMonolithHistory(t *testing.T) {
	mono := testutil.SetupIsolatedTestEnv(t)
	for name, source := range serviceMigrations {
		if err := database.RunServiceMigrations(t.Context(), mono.PGPool, source); !errors.Is(err, database.ErrMigrationHistory) {
			t.Errorf("%s: expected history rejection before DDL: %v", name, err)
		}
	}
	reportDB := openServiceDatabase(t, mono, "reporting")
	if err := database.RunServiceMigrations(t.Context(), reportDB, notification.Migrations()); !errors.Is(err, database.ErrMigrationHistory) {
		t.Fatalf("expected rejection of another service at version 000001: %v", err)
	}
	var touched bool
	if err := reportDB.QueryRow(t.Context(), `SELECT to_regclass('notification_users') IS NOT NULL`).Scan(&touched); err != nil || touched {
		t.Fatalf("wrong database received notification DDL: %v, %v", touched, err)
	}
}

func TestSchemaComparisonDetectsEnumTriggerAndExtensionDrift(t *testing.T) {
	mono := testutil.SetupIsolatedTestEnv(t)
	service := openServiceDatabase(t, mono, "reporting")
	exec := func(pool *pgxpool.Pool, statement string) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	for _, pool := range []*pgxpool.Pool{mono.PGPool, service} {
		exec(pool, `CREATE TYPE drift_status AS ENUM ('FIRST','SECOND'); CREATE TABLE drift_items(id int, state drift_status); CREATE FUNCTION drift_trigger() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END;'; CREATE TRIGGER drift_before BEFORE INSERT ON drift_items FOR EACH ROW EXECUTE FUNCTION drift_trigger();`)
	}
	for _, kind := range []string{"enums", "triggers", "extensions"} {
		if query := schemaQueries[kind]; query != "" && !reflect.DeepEqual(schemaRows(t, mono.PGPool, query, "drift_items"), schemaRows(t, service, query, "drift_items")) {
			t.Fatalf("%s differs before applying drift", kind)
		}
	}
	assertDifference := func(kind string) {
		t.Helper()
		query, ok := schemaQueries[kind]
		if !ok {
			t.Errorf("missing comparison for %s", kind)
			return
		}
		if reflect.DeepEqual(schemaRows(t, mono.PGPool, query, "drift_items"), schemaRows(t, service, query, "drift_items")) {
			t.Errorf("%s drift not detected", kind)
		}
	}
	exec(service, `ALTER TYPE drift_status ADD VALUE 'THIRD' BEFORE 'SECOND'`)
	assertDifference("enums")
	exec(mono.PGPool, `ALTER TYPE drift_status ADD VALUE 'THIRD' AFTER 'SECOND'`)
	assertDifference("enums")
	exec(service, `CREATE OR REPLACE FUNCTION drift_trigger() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NULL; END;'`)
	assertDifference("triggers")
	exec(service, `CREATE OR REPLACE FUNCTION drift_trigger() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END;'; DROP TRIGGER drift_before ON drift_items; CREATE TRIGGER drift_before AFTER INSERT ON drift_items FOR EACH ROW EXECUTE FUNCTION drift_trigger();`)
	assertDifference("triggers")
	exec(service, `CREATE EXTENSION IF NOT EXISTS btree_gist; ALTER TABLE drift_items ADD EXCLUDE USING gist (id WITH =);`)
	assertDifference("extensions")
}

func TestServiceMigrationRequiresHistoryForExistingTables(t *testing.T) {
	env := testutil.SetupIsolatedTestEnv(t)
	initial := fstest.MapFS{"000001_guard.up.sql": &fstest.MapFile{Data: []byte("CREATE TABLE guard_owned (id integer PRIMARY KEY)")}}
	for _, tc := range []struct{ name, ddl string }{
		{"guard_no_history", `CREATE TABLE foreign_data (id integer)`},
		{"guard_empty_history", `CREATE TABLE foreign_data (id integer); CREATE TABLE schema_migrations (version varchar(100) PRIMARY KEY)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := createServiceTestDatabase(t, env, tc.name)
			if _, err := pool.Exec(t.Context(), tc.ddl); err != nil {
				t.Fatal(err)
			}
			if err := database.RunServiceMigrations(t.Context(), pool, initial); !errors.Is(err, database.ErrMigrationHistory) {
				t.Errorf("expected history rejection: %v", err)
			}
			var created, hasHistory bool
			if err := pool.QueryRow(t.Context(), `SELECT to_regclass('public.guard_owned') IS NOT NULL, to_regclass('public.schema_migrations') IS NOT NULL`).Scan(&created, &hasHistory); err != nil || created || hasHistory != (tc.name == "guard_empty_history") {
				t.Fatalf("migration DDL ran on foreign database: created=%v history=%v error=%v", created, hasHistory, err)
			}
		})
	}
	for _, name := range []string{"guard_empty", "guard_postgis"} {
		t.Run(name, func(t *testing.T) {
			pool := createServiceTestDatabase(t, env, name)
			if name == "guard_postgis" {
				if _, err := pool.Exec(t.Context(), `CREATE EXTENSION IF NOT EXISTS postgis`); err != nil {
					t.Fatal(err)
				}
			}
			if err := database.RunServiceMigrations(t.Context(), pool, initial); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(t.Context(), `INSERT INTO guard_owned (id) VALUES (1)`); err != nil {
				t.Fatal(err)
			}
			next := fstest.MapFS{"000001_guard.up.sql": initial["000001_guard.up.sql"], "000002_guard.up.sql": &fstest.MapFile{Data: []byte("ALTER TABLE guard_owned ADD COLUMN label text NOT NULL DEFAULT 'preserved'")}}
			if err := database.RunServiceMigrations(t.Context(), pool, next); err != nil {
				t.Fatal(err)
			}
			var label string
			if err := pool.QueryRow(t.Context(), `SELECT label FROM guard_owned WHERE id=1`).Scan(&label); err != nil || label != "preserved" {
				t.Fatalf("existing data did not survive upgrade: %q, %v", label, err)
			}
		})
	}
}
