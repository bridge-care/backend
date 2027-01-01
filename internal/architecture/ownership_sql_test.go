package architecture

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/bridge-care/backend/internal/testutil"
)

var sqlStart = regexp.MustCompile(`(?is)^\s*(?:SELECT|WITH|INSERT|UPDATE|DELETE|TRUNCATE|ALTER|CREATE|LOCK)\b`)
var sqlNoise = regexp.MustCompile(`(?s)'(?:''|[^'])*'|--[^\n]*|/\*.*?\*/`)
var sqlToken = regexp.MustCompile(`"(?:""|[^"])+"|[a-zA-Z_][a-zA-Z_0-9]*|[(),.;]`)
var cteName = regexp.MustCompile(`(?i)(\bWITH\s+(?:RECURSIVE\s+)?|,\s*)("?[a-z_][a-z_0-9]*"?)\s*(?:\([^()]*\)\s*)?AS\s+(?:(?:NOT\s+)?MATERIALIZED\s+)?\(`)

func sqlTables(query string) []string {
	query = sqlNoise.ReplaceAllString(query, " ")
	if !sqlStart.MatchString(query) {
		return nil
	}
	spans := sqlToken.FindAllStringIndex(query, -1)
	tokens := make([]string, len(spans))
	for i, span := range spans {
		tokens[i] = query[span[0]:span[1]]
	}
	type visibility struct{ start, end int }
	aliases := map[string][]visibility{}
	for _, m := range cteName.FindAllStringSubmatchIndex(query, -1) {
		name := strings.ToLower(strings.Trim(query[m[4]:m[5]], `"`))
		start, end, depth := m[1], len(query), 1
		bodyClosed := false
		for i, span := range spans {
			if span[0] < m[1] {
				continue
			}
			switch tokens[i] {
			case "(":
				depth++
			case ")":
				depth--
				if depth == 0 && !bodyClosed {
					bodyClosed = true
					if !strings.Contains(strings.ToUpper(query[m[2]:m[3]]), "RECURSIVE") {
						start = span[1]
					}
				}
			}
			if depth < 0 || depth == 0 && tokens[i] == ";" {
				end = span[0]
				break
			}
		}
		aliases[name] = append(aliases[name], visibility{start, end})
	}
	from := map[int]bool{}
	depth := 0
	var tables []string
	for i, tok := range tokens {
		key := strings.ToUpper(tok)
		switch key {
		case "(":
			depth++
			continue
		case ")":
			delete(from, depth)
			depth--
			continue
		case "SELECT", "WHERE", "GROUP", "HAVING", "ORDER", "LIMIT", "OFFSET", "FETCH", "FOR", "UNION", "EXCEPT", "INTERSECT", "WINDOW", "RETURNING", "SET", "VALUES", ";":
			delete(from, depth)
			continue
		}
		readPosition := false
		switch key {
		case "FROM":
			if depth > 0 && !from[depth] && i > 0 && strings.EqualFold(tokens[i-1], "DISTINCT") {
				continue
			}
			from[depth] = true
			readPosition = i == 0 || !strings.EqualFold(tokens[i-1], "DELETE")
		case "USING", "JOIN":
			readPosition = true
			if key == "USING" && i+1 < len(tokens) && tokens[i+1] != "(" {
				from[depth] = true
			}
		case ",":
			if !from[depth] {
				continue
			}
			readPosition = true
		case "INTO", "UPDATE":
		case "TABLE":
			if i == 0 {
				continue
			}
			switch strings.ToUpper(tokens[i-1]) {
			case "CREATE", "ALTER", "LOCK", "TRUNCATE":
			default:
				continue
			}
		case "TRUNCATE":
			if i+1 < len(tokens) && strings.EqualFold(tokens[i+1], "TABLE") {
				continue
			}
		default:
			continue
		}
		j := i + 1
		for j < len(tokens) {
			switch strings.ToUpper(tokens[j]) {
			case "ONLY", "LATERAL", "IF", "NOT", "EXISTS":
				j++
				continue
			}
			break
		}
		if j >= len(tokens) || strings.ContainsAny(tokens[j], "(),.;") {
			continue
		}
		table := strings.ToLower(strings.Trim(tokens[j], `"`))
		if j+2 < len(tokens) && tokens[j+1] == "." {
			table = strings.ToLower(strings.Trim(tokens[j+2], `"`))
		} else if readPosition {
			shadowed := false
			for _, scope := range aliases[table] {
				if pos := spans[j][0]; pos >= scope.start && pos < scope.end {
					shadowed = true
					break
				}
			}
			if shadowed {
				continue
			}
		}
		tables = append(tables, table)
	}
	return tables
}

var sqlExceptions = map[string]string{
	"internal/platform/database/seeder.go":            "users user_profiles healthcare_providers service_catalogs provider_services doctor_schedules ambulance_fleets ambulance_coverage_areas reporting_providers notification_users booking_providers consultation_providers ambulance_users",
	"internal/platform/database/identity_baseline.go": "users healthcare_providers uploaded_files booking_users booking_providers consultation_users consultation_providers consultation_files ambulance_users",
	"internal/platform/database/migrator.go":          "schema_migrations",
	"internal/platform/identitycopy":                  "users healthcare_providers uploaded_files booking_users booking_providers consultation_users consultation_providers consultation_files ambulance_users",
	"internal/platform/ordersaga":                     "home_care_bookings consultations ambulance_requests",
	"internal/platform/events/republish.go":           "users healthcare_providers uploaded_files home_care_bookings consultations ambulance_requests ambulance_fleets",
}

type dynamicSQL struct {
	tables map[string]string
	reason string
}

var dynamicTables = map[string]dynamicSQL{
	"internal/platform/events/republish.go":        {map[string]string{"table": sqlExceptions["internal/platform/events/republish.go"]}, "republish routes its fixed set of source snapshots"},
	"internal/platform/identitycopy/projection.go": {map[string]string{"p.table": "booking_users booking_providers consultation_users consultation_providers consultation_files ambulance_users"}, "identity subscriptions construct one projection per local copy"},
	"internal/platform/ordersaga/consumer.go":      {map[string]string{"s.table": sqlExceptions["internal/platform/ordersaga"]}, "payment event handlers use the three built-in order stores"},
	"internal/platform/ordersaga/events.go":        {map[string]string{"s.table": sqlExceptions["internal/platform/ordersaga"]}, "order snapshots select from the three built-in order stores"},
	"internal/platform/ordersaga/maintenance.go":   {map[string]string{"s.table": sqlExceptions["internal/platform/ordersaga"]}, "maintenance runs against the three built-in order stores"},
}

func codeOwner(filename string) string {
	dir := path.Dir(filename)
	switch dir {
	case "internal/domain/auth", "internal/platform/storage":
		return "identity"
	case "internal/platform/events":
		return "shared"
	}
	if parts := strings.Split(dir, "/"); len(parts) >= 2 && parts[0] == "services" {
		return parts[1]
	}
	if strings.HasPrefix(dir, "internal/domain/") {
		return path.Base(dir)
	}
	return ""
}

type sqlReference struct {
	table string
	pos   token.Pos
}

func TestSQLStaysWithinTableOwnership(t *testing.T) {
	owners := ownersByTable(t)
	sources := os.DirFS(testutil.BackendRoot())
	fset := token.NewFileSet()
	packages := map[string]map[string]*ast.File{}
	for _, root := range []string{"internal/domain", "internal/platform", "internal/republish", "cmd/republish", "cmd/seed", "services"} {
		err := fs.WalkDir(sources, root, func(filename string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(filename, ".go") || strings.HasSuffix(filename, "_test.go") {
				return nil
			}
			file, err := parseSource(sources, fset, filename)
			if err != nil {
				return err
			}
			dir := path.Dir(filename)
			if packages[dir] == nil {
				packages[dir] = map[string]*ast.File{}
			}
			packages[dir][filename] = file
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for dir, files := range packages {
		defs := map[string]ast.Expr{}
		for _, file := range files {
			collectConstants(file, defs)
		}
		for filename, file := range files {
			allowed := strings.Fields(sqlExceptions[dir] + " " + sqlExceptions[filename])
			if entry, ok := dynamicTables[filename]; ok && entry.reason == "" {
				t.Errorf("%s: missing reason for dynamic SQL tables", filename)
			}
			for _, ref := range sqlReferences(file, defs, dynamicTables[filename].tables) {
				if ref.table == "__dynamic_table__" {
					t.Errorf("%s: unregistered SQL table expression", fset.Position(ref.pos))
					continue
				}
				owner, known := owners[ref.table]
				if known && owner != "shared" && owner != codeOwner(filename) && !containsTable(allowed, ref.table) {
					t.Errorf("%s: queries %s table %s", fset.Position(ref.pos), owner, ref.table)
				}
			}
		}
	}
}

func containsTable(allowed []string, table string) bool {
	for _, candidate := range allowed {
		if candidate == table {
			return true
		}
	}
	return false
}

func parseSource(sources fs.FS, fset *token.FileSet, filename string) (*ast.File, error) {
	src, err := fs.ReadFile(sources, filename)
	if err != nil {
		return nil, err
	}
	return parser.ParseFile(fset, filename, src, parser.SkipObjectResolution)
}

func collectConstants(file *ast.File, defs map[string]ast.Expr) {
	for _, decl := range file.Decls {
		block, ok := decl.(*ast.GenDecl)
		if !ok || block.Tok != token.CONST {
			continue
		}
		for _, spec := range block.Specs {
			values, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range values.Names {
				if i < len(values.Values) {
					defs[name.Name] = values.Values[i]
				}
			}
		}
	}
}

func sqlReferences(file ast.Node, defs map[string]ast.Expr, dynamic map[string]string) []sqlReference {
	var refs []sqlReference
	ast.Inspect(file, func(n ast.Node) bool {
		if fn, ok := n.(*ast.FuncDecl); ok && fn.Body != nil {
			local := map[string]ast.Expr{}
			for key, value := range defs {
				local[key] = value
			}
			for _, stmt := range fn.Body.List {
				if decl, ok := stmt.(*ast.DeclStmt); ok {
					collectConstants(&ast.File{Decls: []ast.Decl{decl.Decl}}, local)
				}
			}
			refs = append(refs, sqlReferences(fn.Body, local, dynamic)...)
			return false
		}
		expr, ok := n.(ast.Expr)
		if !ok {
			return true
		}
		switch expr := expr.(type) {
		case *ast.BinaryExpr:
			if expr.Op != token.ADD {
				return true
			}
		case *ast.CallExpr:
			if !isSprintf(expr) {
				return true
			}
		case *ast.BasicLit:
			if expr.Kind != token.STRING {
				return true
			}
		default:
			return true
		}
		for _, query := range stringParts(expr, defs, dynamic, 0) {
			for _, table := range sqlTables(query) {
				refs = append(refs, sqlReference{table, n.Pos()})
			}
		}
		return false
	})
	return refs
}

func isSprintf(call *ast.CallExpr) bool {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "Sprintf" {
		return false
	}
	pkg, ok := selector.X.(*ast.Ident)
	return ok && pkg.Name == "fmt" && len(call.Args) > 0
}

func stringParts(expr ast.Expr, defs map[string]ast.Expr, dynamic map[string]string, depth int) []string {
	if depth > 32 {
		return []string{"__dynamic_table__"}
	}
	switch x := expr.(type) {
	case *ast.BasicLit:
		if value, err := strconv.Unquote(x.Value); err == nil {
			return []string{value}
		}
	case *ast.Ident:
		if def := defs[x.Name]; def != nil {
			return stringParts(def, defs, dynamic, depth+1)
		}
		if tables := dynamic[x.Name]; tables != "" {
			return strings.Fields(tables)
		}
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok {
			if tables := dynamic[id.Name+"."+x.Sel.Name]; tables != "" {
				return strings.Fields(tables)
			}
		}
	case *ast.CallExpr:
		if isSprintf(x) {
			formats := stringParts(x.Args[0], defs, dynamic, depth+1)
			values := [][]any{nil}
			for _, arg := range x.Args[1:] {
				var next [][]any
				for _, prefix := range values {
					for _, value := range stringParts(arg, defs, dynamic, depth+1) {
						next = append(next, append(append([]any(nil), prefix...), value))
					}
				}
				values = next
			}
			var queries []string
			for _, format := range formats {
				for _, args := range values {
					queries = append(queries, fmt.Sprintf(format, args...))
				}
			}
			return queries
		}

	case *ast.ParenExpr:
		return stringParts(x.X, defs, dynamic, depth+1)
	case *ast.BinaryExpr:
		if x.Op == token.ADD {
			var parts []string
			for _, left := range stringParts(x.X, defs, dynamic, depth+1) {
				for _, right := range stringParts(x.Y, defs, dynamic, depth+1) {
					parts = append(parts, left+right)
				}
			}
			return parts
		}
	}
	return []string{"__dynamic_table__"}
}

func TestSQLScannerFindsCrossDomainReferences(t *testing.T) {
	owners := ownersByTable(t)
	examples := []struct{ expression, want string }{
		{`"S" + "ELECT id F" + "ROM " + identityTable`, "users"},
		{`"SELECT b.id FROM home_care_bookings b JOIN public.\"users\" u ON TRUE"`, "users"},
		{`"UPDATE users SET is_active=false"`, "users"},
		{`"INSERT INTO users (id) VALUES ($1)"`, "users"},
		{`"DELETE FROM users WHERE id=$1"`, "users"},
		{`"WITH c AS (SELECT id FROM " + identityTable + ") SELECT * FROM c"`, "users"},
		{`"SELECT id FROM home_care_bookings WHERE patient_id IN (SELECT id FROM users)"`, "users"},
		{`"SELECT b.id FROM home_care_bookings b, public.users u WHERE b.patient_id=u.id"`, "users"},
		{`"/* leading note */ -- line note\nSELECT id FROM users"`, "users"},
		{`fmt.Sprintf("SELECT id FROM %s", identityTable)`, "users"},
		{`"WITH users AS (SELECT * FROM home_care_bookings) SELECT * FROM users"`, ""},
		{`"WITH users AS (SELECT * FROM home_care_bookings) UPDATE users SET is_active=false"`, "users"},
		{`"WITH users AS (SELECT * FROM home_care_bookings) INSERT INTO users (id) SELECT id FROM users"`, "users"},
		{`"WITH users AS (SELECT * FROM home_care_bookings) DELETE FROM users"`, "users"},
		{`"WITH users AS (SELECT * FROM home_care_bookings) DELETE FROM home_care_bookings USING users"`, ""},
		{`"WITH users AS (SELECT * FROM home_care_bookings) DELETE FROM home_care_bookings USING public.users"`, "users"},
		{`"WITH users AS (SELECT * FROM home_care_bookings) SELECT * FROM public.users"`, "users"},
		{`"WITH users AS (SELECT * FROM users) SELECT * FROM users"`, "users"},
		{`"SELECT * FROM (WITH users AS (SELECT * FROM home_care_bookings) SELECT * FROM users) b, users"`, "users"},
		{`"SELECT id, users FROM home_care_bookings WHERE id IN (1,2)"`, ""},
		{`"/api/v1/users" + ": read from users"`, ""},
		{`"SELECT 'FROM users' AS users FROM home_care_bookings"`, ""},
	}
	for _, example := range examples {
		file, err := parser.ParseFile(token.NewFileSet(), "example.go", `package booking; const identityTable = "users"; var query = `+example.expression, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		defs := map[string]ast.Expr{}
		collectConstants(file, defs)
		found := ""
		for _, ref := range sqlReferences(file, defs, nil) {
			if owner := owners[ref.table]; owner != "" && owner != "booking" && owner != "shared" {
				found = ref.table
			}
		}
		if found != example.want {
			t.Errorf("%s: found %q want %q", example.expression, found, example.want)
		}
	}
}
