package authtest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// CallerCheckException is a function that may tell callers apart by hand, and why.
type CallerCheckException struct {
	// File is relative to the root, with slashes.
	File string
	// Function is the name of the function, without the receiver.
	Function string
	Reason   string
}

var (
	amrNames      = regexp.MustCompile(`(?i)^(auth_?methods|amr)$`)
	clientIDNames = regexp.MustCompile(`(?i)^client_?id$`)
	platformNames = regexp.MustCompile(`(?i)^(is_?)?platform(_?tenant)?(_?id)?$`)
	identityNames = regexp.MustCompile(`(?i)^(tenant_?id|tid|id|caller|trail|actor|tenant)$`)
	skippedFolder = regexp.MustCompile(`^(\..+|vendor|testdata|node_modules)$`)
)

// FindCallerChecks reads the Go code under root and answers "<file>:<line>: <function> <what it does>" for each place
// that decides who calls by itself, which only kumi-auth may do (ADR 42): a comparison of amr, of the client_id of the
// token, or of the platform tenant. The tests are left out. An exception without a reason, or that no code needs any
// more, is also a finding. A service runs it in a test and expects none.
func FindCallerChecks(root string, exceptions ...CallerCheckException) ([]string, error) {
	checks, err := findChecksUnder(root)
	if err != nil {
		return nil, fmt.Errorf("authtest: read the code: %w", err)
	}
	var findings []string
	used := make([]bool, len(exceptions))
	for _, check := range checks {
		allowed := slices.IndexFunc(exceptions, func(e CallerCheckException) bool { return e.File == check.file && e.Function == check.function })
		if allowed >= 0 {
			used[allowed] = true
			continue
		}
		findings = append(findings, fmt.Sprintf("%s:%d: %s %s: declare callers in x-kumi-scopes, or list the exception with its reason",
			check.file, check.line, check.function, check.what))
	}
	for i, exception := range exceptions {
		if !used[i] {
			findings = append(findings, fmt.Sprintf("%s: the exception of %s has nothing to except: take it out", exception.File, exception.Function))
		} else if strings.TrimSpace(exception.Reason) == "" {
			findings = append(findings, fmt.Sprintf("%s: the exception of %s needs a reason", exception.File, exception.Function))
		}
	}
	return findings, nil
}

type callerCheck struct {
	file     string
	function string
	what     string
	line     int
}

func findChecksUnder(root string) ([]callerCheck, error) {
	var checks []callerCheck
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir() && path != root && skippedFolder.MatchString(entry.Name()):
			return filepath.SkipDir
		case entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go"):
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		found, err := findChecksInFile(path)
		for _, check := range found {
			check.file = filepath.ToSlash(relative)
			checks = append(checks, check)
		}
		return err
	})
	return checks, err
}

func findChecksInFile(path string) ([]callerCheck, error) {
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var checks []callerCheck
	for _, declaration := range file.Decls {
		function := "the package"
		if f, ok := declaration.(*ast.FuncDecl); ok {
			function = f.Name.Name
		}
		ast.Inspect(declaration, func(node ast.Node) bool {
			if what := describeCheck(node); what != "" {
				checks = append(checks, callerCheck{function: function, what: what, line: files.Position(node.Pos()).Line})
			}
			return true
		})
	}
	return checks, nil
}

func describeCheck(node ast.Node) string {
	switch n := node.(type) {
	case *ast.BinaryExpr:
		if n.Op == token.EQL || n.Op == token.NEQ {
			return describeComparison(n.X, n.Y)
		}
	case *ast.CallExpr:
		if isSearch(n) && slices.ContainsFunc(n.Args, func(arg ast.Expr) bool { return amrNames.MatchString(readName(arg)) }) {
			return "looks into amr"
		}
	}
	return ""
}

// describeComparison leaves out a check for empty, which validates a value rather than telling callers apart, except of
// amr, whose absence is what told an app.
func describeComparison(x, y ast.Expr) string {
	left, right := readName(x), readName(y)
	isEither := func(names *regexp.Regexp) bool { return names.MatchString(left) || names.MatchString(right) }
	switch {
	case isEither(amrNames):
		return "compares amr"
	case isEmpty(x) || isEmpty(y):
		return ""
	case isEither(clientIDNames):
		return "compares the client_id"
	case platformNames.MatchString(left) && identityNames.MatchString(right), identityNames.MatchString(left) && platformNames.MatchString(right):
		return "compares the platform tenant"
	}
	return ""
}

func isSearch(call *ast.CallExpr) bool {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	return ok && readName(selector.X) == "slices" && (strings.HasPrefix(selector.Sel.Name, "Contains") || strings.HasPrefix(selector.Sel.Name, "Index"))
}

// readName answers the last name of an expression: ClientID for claims.ClientID and for app.ClientID().
func readName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	case *ast.CallExpr:
		return readName(e.Fun)
	case *ast.ParenExpr:
		return readName(e.X)
	}
	return ""
}

func isEmpty(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.BasicLit:
		return e.Value == `""` || e.Value == "0"
	case *ast.Ident:
		return e.Name == "nil"
	}
	return false
}
