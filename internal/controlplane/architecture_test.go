// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package controlplane

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

const (
	modulePrefix            = "github.com/Rain-kl/OpenFlare/"
	controlPlanePrefix      = modulePrefix + "internal/controlplane/"
	openflareAppsPrefix     = modulePrefix + "internal/apps/openflare/"
	legacyRepoImportPath    = modulePrefix + "internal/repository"
	logstoreImportPath      = modulePrefix + "internal/repository/logstore"
	persistenceImportPath   = modulePrefix + "internal/infra/persistence"
	gormImportPath          = "gorm.io/gorm"
	gormClauseImportPath    = "gorm.io/gorm/clause"
	controlPlaneStoreMarker = "/internal/store"
	ginImportPath           = "github.com/gin-gonic/gin"
	responseImportPath      = modulePrefix + "internal/shared/response"
	oauthImportPath         = modulePrefix + "internal/apps/oauth"
	appUserImportPath       = modulePrefix + "internal/apps/user"
	appConfigImportPath     = modulePrefix + "internal/apps/config"
	adminAppsPrefix         = modulePrefix + "internal/apps/admin"
	websocketImportPath     = modulePrefix + "internal/apps/openflare/websocket"
	agentImportPath         = modulePrefix + "internal/apps/openflare/agent"
	pushImportPath          = modulePrefix + "pkg/push"
)

// allowedControlPlaneDeps defines the strict directed acyclic graph across controlplane modules.
var allowedControlPlaneDeps = map[string][]string{
	"node":           {},
	"dns/account":    {},
	"identity":       {},
	"inbox":          {"identity"},
	"compute":        {"node"},
	"pages":          {"identity"},
	"tunnel":         {"node", "compute"},
	"certificate":    {"dns/account"},
	"performance":    {"node"},
	"site":           {"node", "certificate", "pages", "compute", "tunnel"},
	"networkquality": {"node"},
	"security":       {"site"},
	"dns/pointing":   {"dns/account", "site", "node"},
	"dns/smartdns":   {"dns/account", "dns/pointing", "node", "networkquality"},
	"observability":  {"node", "compute", "tunnel"},
	"nodeops":        {"node", "networkquality", "compute", "site", "observability"},
	"publication": {
		"node", "site", "security", "certificate", "pages", "compute",
		"tunnel", "performance", "dns/smartdns", "dns/pointing", "networkquality", "observability",
	},
	"orchestrator": {
		"node", "site", "security", "certificate", "pages", "compute",
		"tunnel", "performance", "dns/account", "dns/pointing", "dns/smartdns",
		"networkquality", "observability", "nodeops", "publication",
	},
}

// allowedLogstoreModules lists controlplane modules permitted to import internal/repository/logstore.
var allowedLogstoreModules = map[string]bool{
	"compute":        true,
	"security":       true,
	"observability":  true,
	"networkquality": true,
	"dns/smartdns":   true,
	"nodeops":        true,
	"publication":    true,
}

type listedPackage struct {
	ImportPath string   `json:"ImportPath"`
	Dir        string   `json:"Dir"`
	GoFiles    []string `json:"GoFiles"`
	Imports    []string `json:"Imports"`
}

func TestArchitectureBoundaries(t *testing.T) {
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	cmd := exec.Command("go", "list", "-json", "./cmd/...", "./internal/...", "./pkg/...", "./tools/...")
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -json: %v", err)
	}
	pkgs, err := decodeListedPackages(out)
	if err != nil {
		t.Fatalf("decode go list output: %v", err)
	}
	violations := checkArchitecture(pkgs, allowedControlPlaneDeps)
	for _, violation := range violations {
		t.Error(violation)
	}
}

func TestArchitectureGuardDetectsViolations(t *testing.T) {
	t.Run("detects controlplane importing global repository", func(t *testing.T) {
		pkgs := []listedPackage{{
			ImportPath: controlPlanePrefix + "compute",
			Imports:    []string{legacyRepoImportPath},
		}}
		violations := checkArchitecture(pkgs, allowedControlPlaneDeps)
		assertContainsViolation(t, violations, "must not import legacy global repository")
	})

	t.Run("detects disallowed cross-module dependency", func(t *testing.T) {
		pkgs := []listedPackage{{
			ImportPath: controlPlanePrefix + "node",
			Imports:    []string{controlPlanePrefix + "site"},
		}}
		violations := checkArchitecture(pkgs, allowedControlPlaneDeps)
		assertContainsViolation(t, violations, `disallowed cross-module import: "node" -> "site"`)
	})

	t.Run("detects cycle in module DAG", func(t *testing.T) {
		cyclic := map[string][]string{
			"a": {"b"},
			"b": {"a"},
		}
		violations := checkAllowedDepsAcyclic(cyclic)
		assertContainsViolation(t, violations, "cycle in allowedControlPlaneDeps")
	})

	t.Run("detects global repository imports from entry points", func(t *testing.T) {
		pkgs := []listedPackage{{
			ImportPath: modulePrefix + "internal/apps/openflare/agent",
			Imports:    []string{legacyRepoImportPath},
		}}
		violations := checkArchitecture(pkgs, allowedControlPlaneDeps)
		assertContainsViolation(t, violations, "must not import legacy global repository")
	})

	t.Run("detects exported gorm.DB and direct db.DB outside internal/store", func(t *testing.T) {
		dir := t.TempDir()
		src := `package foo

import (
	"context"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type BadPort struct {
	Handle *gorm.DB
}

func BadFunc(tx *gorm.DB) error {
	_ = clause.Locking{}
	_ = db.DB(context.Background())
	return tx.Error
}
`
		if err := os.WriteFile(filepath.Join(dir, "seam.go"), []byte(src), 0o600); err != nil {
			t.Fatalf("write temp seam.go: %v", err)
		}
		pkgs := []listedPackage{{
			ImportPath: controlPlanePrefix + "node",
			Dir:        dir,
			GoFiles:    []string{"seam.go"},
			Imports:    []string{persistenceImportPath, gormImportPath, gormClauseImportPath},
		}}
		violations := checkArchitecture(pkgs, allowedControlPlaneDeps)
		assertContainsViolation(t, violations, "must not import gorm.io/gorm/clause")
		assertContainsViolation(t, violations, "must not call db.DB(")
		assertContainsViolation(t, violations, "exported symbol BadPort references gorm.DB")
		assertContainsViolation(t, violations, "exported symbol BadFunc references gorm.DB")
	})

	t.Run("detects apps/openflare persistence leaks outside internal/store", func(t *testing.T) {
		dir := t.TempDir()
		src := `package siteapp

import (
	"context"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func BadAppFunc(tx *gorm.DB) error {
	_ = clause.Locking{}
	_ = db.DB(context.Background())
	return tx.Error
}
`
		if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte(src), 0o600); err != nil {
			t.Fatalf("write temp app.go: %v", err)
		}
		disallowed := []listedPackage{{
			ImportPath: openflareAppsPrefix + "proxy_route",
			Dir:        dir,
			GoFiles:    []string{"app.go"},
			Imports:    []string{persistenceImportPath, gormImportPath, gormClauseImportPath},
		}}
		violations := checkArchitecture(disallowed, allowedControlPlaneDeps)
		assertContainsViolation(t, violations, "must not import gorm.io/gorm/clause")
		assertContainsViolation(t, violations, "must not call db.DB(")
		assertContainsViolation(t, violations, "exported symbol BadAppFunc references gorm.DB")

		allowedStore := []listedPackage{{
			ImportPath: openflareAppsPrefix + "automation/internal/store",
			Dir:        dir,
			GoFiles:    []string{"app.go"},
			Imports:    []string{persistenceImportPath, gormImportPath, gormClauseImportPath},
		}}
		if storeViolations := checkArchitecture(allowedStore, allowedControlPlaneDeps); len(storeViolations) != 0 {
			t.Fatalf("expected internal/store package to be allowed, got %v", storeViolations)
		}
	})

	t.Run("detects TableName ORM methods outside internal/store", func(t *testing.T) {
		dir := t.TempDir()
		src := `package node

type BadModel struct{}

func (BadModel) TableName() string { return "bad_models" }

type badPtrModel struct{}

func (*badPtrModel) TableName() string { return "bad_ptr_models" }
`
		if err := os.WriteFile(filepath.Join(dir, "records.go"), []byte(src), 0o600); err != nil {
			t.Fatalf("write temp records.go: %v", err)
		}
		disallowed := []listedPackage{{
			ImportPath: controlPlanePrefix + "node",
			Dir:        dir,
			GoFiles:    []string{"records.go"},
		}}
		violations := checkArchitecture(disallowed, allowedControlPlaneDeps)
		assertContainsViolation(t, violations, "ORM method (BadModel).TableName() must live in internal/store")
		assertContainsViolation(t, violations, "ORM method (badPtrModel).TableName() must live in internal/store")

		allowedStore := []listedPackage{{
			ImportPath: controlPlanePrefix + "node/internal/store",
			Dir:        dir,
			GoFiles:    []string{"records.go"},
		}}
		if storeViolations := checkArchitecture(allowedStore, allowedControlPlaneDeps); len(storeViolations) != 0 {
			t.Fatalf("expected internal/store package to allow TableName(), got %v", storeViolations)
		}
	})

	t.Run("detects HTTP transport and app layer imports inside controlplane", func(t *testing.T) {
		pkgs := []listedPackage{{
			ImportPath: controlPlanePrefix + "pages",
			Imports: []string{
				ginImportPath,
				responseImportPath,
				oauthImportPath,
				appUserImportPath,
				appConfigImportPath,
				adminAppsPrefix + "/task",
				websocketImportPath,
				agentImportPath,
				pushImportPath,
			},
		}}
		violations := checkArchitecture(pkgs, allowedControlPlaneDeps)
		assertContainsViolation(t, violations, "must not import "+ginImportPath)
		assertContainsViolation(t, violations, "must not import "+responseImportPath)
		assertContainsViolation(t, violations, "must not import "+oauthImportPath)
		assertContainsViolation(t, violations, "must not import "+appUserImportPath)
		assertContainsViolation(t, violations, "must not import "+appConfigImportPath)
		assertContainsViolation(t, violations, "must not import "+adminAppsPrefix+"/task")
		assertContainsViolation(t, violations, "must not import "+websocketImportPath)
		assertContainsViolation(t, violations, "must not import "+agentImportPath)
		assertContainsViolation(t, violations, "must not import "+pushImportPath)
	})
}

func assertContainsViolation(t *testing.T, violations []string, needle string) {
	t.Helper()
	for _, v := range violations {
		if strings.Contains(v, needle) {
			return
		}
	}
	t.Fatalf("expected violation containing %q, got %v", needle, violations)
}

func decodeListedPackages(raw []byte) ([]listedPackage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var pkgs []listedPackage
	for {
		var pkg listedPackage
		if err := dec.Decode(&pkg); err != nil {
			if err == io.EOF {
				return pkgs, nil
			}
			return nil, err
		}
		pkgs = append(pkgs, pkg)
	}
}

func checkArchitecture(pkgs []listedPackage, dag map[string][]string) []string {
	violations := checkAllowedDepsAcyclic(dag)
	for _, pkg := range pkgs {
		if slices.Contains(pkg.Imports, legacyRepoImportPath) {
			violations = append(violations, fmt.Sprintf("%s must not import legacy global repository", pkg.ImportPath))
		}
		switch {
		case strings.HasPrefix(pkg.ImportPath, controlPlanePrefix):
			violations = append(violations, checkControlPlanePackage(pkg, dag)...)
		case strings.HasPrefix(pkg.ImportPath, openflareAppsPrefix) && !isStorePackage(pkg.ImportPath) && pkg.Dir != "":
			violations = append(violations, checkControlPlaneSeamFiles(pkg)...)
		}
	}
	return violations
}

func checkAllowedDepsAcyclic(dag map[string][]string) []string {
	var violations []string
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(dag))
	var nodes []string
	for k := range dag {
		nodes = append(nodes, k)
	}
	sort.Strings(nodes)

	var dfs func(node string, stack []string)
	dfs = func(node string, stack []string) {
		state[node] = visiting
		for _, dep := range dag[node] {
			if _, exists := dag[dep]; !exists {
				violations = append(violations, fmt.Sprintf("allowedControlPlaneDeps[%q] references unknown module %q", node, dep))
				continue
			}
			switch state[dep] {
			case visiting:
				violations = append(violations, fmt.Sprintf("cycle in allowedControlPlaneDeps: %s -> %s", strings.Join(append(stack, dep), " -> "), dep))
			case unvisited:
				dfs(dep, append(stack, dep))
			}
		}
		state[node] = visited
	}
	for _, n := range nodes {
		if state[n] == unvisited {
			dfs(n, []string{n})
		}
	}
	return violations
}

func controlPlaneModule(importPath string) string {
	rest := strings.TrimPrefix(importPath, controlPlanePrefix)
	if rest == "" {
		return ""
	}
	parts := strings.Split(rest, "/")
	if parts[0] == "dns" && len(parts) >= 2 {
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

func isStorePackage(importPath string) bool {
	return strings.Contains(importPath, controlPlaneStoreMarker)
}

func checkControlPlanePackage(pkg listedPackage, dag map[string][]string) []string {
	var violations []string
	mod := controlPlaneModule(pkg.ImportPath)
	allowedDeps, known := dag[mod]
	if !known {
		violations = append(violations, fmt.Sprintf("unknown controlplane module %q in %s", mod, pkg.ImportPath))
	}

	for _, imp := range pkg.Imports {
		if imp == ginImportPath ||
			imp == responseImportPath ||
			imp == oauthImportPath ||
			imp == appUserImportPath ||
			imp == appConfigImportPath ||
			imp == adminAppsPrefix || strings.HasPrefix(imp, adminAppsPrefix+"/") ||
			imp == websocketImportPath ||
			imp == agentImportPath ||
			imp == pushImportPath || strings.HasPrefix(imp, pushImportPath+"/") {
			violations = append(violations, fmt.Sprintf("%s must not import %s", pkg.ImportPath, imp))
		}
		if strings.HasPrefix(imp, legacyRepoImportPath+"/") {
			if imp != logstoreImportPath || !allowedLogstoreModules[mod] {
				violations = append(violations, fmt.Sprintf("%s must not import %s", pkg.ImportPath, imp))
			}
		}
		if strings.HasPrefix(imp, controlPlanePrefix) {
			depMod := controlPlaneModule(imp)
			if depMod != "" && depMod != mod && !slices.Contains(allowedDeps, depMod) {
				violations = append(violations, fmt.Sprintf("disallowed cross-module import: %q -> %q (%s imports %s)", mod, depMod, pkg.ImportPath, imp))
			}
		}
	}

	if !isStorePackage(pkg.ImportPath) && pkg.Dir != "" {
		violations = append(violations, checkControlPlaneSeamFiles(pkg)...)
	}
	return violations
}

func checkControlPlaneSeamFiles(pkg listedPackage) []string {
	var violations []string
	fset := token.NewFileSet()
	for _, fileName := range pkg.GoFiles {
		if strings.HasSuffix(fileName, "_test.go") {
			continue
		}
		fullPath := filepath.Join(pkg.Dir, fileName)
		fileAST, err := parser.ParseFile(fset, fullPath, nil, 0)
		if err != nil {
			violations = append(violations, fmt.Sprintf("parse %s: %v", fullPath, err))
			continue
		}
		gormAliases, dbAliases := collectSeamAliases(fileAST)
		for _, imp := range fileAST.Imports {
			if strings.Trim(imp.Path.Value, `"`) == gormClauseImportPath {
				violations = append(violations, fmt.Sprintf("%s (%s) outside internal/store must not import %s", pkg.ImportPath, fileName, gormClauseImportPath))
			}
		}
		violations = append(violations, inspectControlPlaneFileAST(pkg.ImportPath, fileName, fileAST, gormAliases, dbAliases)...)
	}
	return violations
}

func collectSeamAliases(fileAST *ast.File) (gormAliases, dbAliases map[string]bool) {
	gormAliases = make(map[string]bool)
	dbAliases = make(map[string]bool)
	for _, imp := range fileAST.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		name := ""
		if imp.Name != nil {
			name = imp.Name.Name
		}
		switch path {
		case gormImportPath:
			if name == "" {
				name = "gorm"
			}
			if name != "_" && name != "." {
				gormAliases[name] = true
			}
		case persistenceImportPath:
			if name == "" {
				name = "db"
			}
			if name != "_" && name != "." {
				dbAliases[name] = true
			}
		}
	}
	return gormAliases, dbAliases
}

func inspectControlPlaneFileAST(pkgPath, fileName string, fileAST *ast.File, gormAliases, dbAliases map[string]bool) []string {
	var violations []string
	if len(dbAliases) > 0 {
		ast.Inspect(fileAST, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			ident, ok := sel.X.(*ast.Ident)
			if ok && dbAliases[ident.Name] && sel.Sel.Name == "DB" {
				violations = append(violations, fmt.Sprintf("%s (%s) outside internal/store must not call %s.DB(", pkgPath, fileName, ident.Name))
			}
			return true
		})
	}
	for _, decl := range fileAST.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv != nil && d.Name.Name == "TableName" && isTableNameSignature(d.Type) {
				if recvName := receiverTypeName(d.Recv); recvName != "" {
					violations = append(violations, fmt.Sprintf("%s (%s): ORM method (%s).TableName() must live in internal/store", pkgPath, fileName, recvName))
				}
			}
			if len(gormAliases) > 0 {
				hasRecv := d.Recv != nil && nodeContainsGormDB(d.Recv, gormAliases)
				if ast.IsExported(d.Name.Name) && (hasRecv || nodeContainsGormDB(d.Type, gormAliases)) {
					violations = append(violations, fmt.Sprintf("%s (%s): exported symbol %s references gorm.DB", pkgPath, fileName, d.Name.Name))
				}
			}
		case *ast.GenDecl:
			if len(gormAliases) == 0 {
				continue
			}
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if ast.IsExported(s.Name.Name) && s.Type != nil && nodeContainsGormDB(s.Type, gormAliases) {
						violations = append(violations, fmt.Sprintf("%s (%s): exported symbol %s references gorm.DB", pkgPath, fileName, s.Name.Name))
					}
				case *ast.ValueSpec:
					hasType := s.Type != nil && nodeContainsGormDB(s.Type, gormAliases)
					for _, ident := range s.Names {
						if ast.IsExported(ident.Name) && (hasType || exprListContainsGormDB(s.Values, gormAliases)) {
							violations = append(violations, fmt.Sprintf("%s (%s): exported symbol %s references gorm.DB", pkgPath, fileName, ident.Name))
						}
					}
				}
			}
		}
	}
	return violations
}

func isTableNameSignature(ft *ast.FuncType) bool {
	if ft == nil || (ft.Params != nil && ft.Params.NumFields() > 0) || ft.Results == nil || ft.Results.NumFields() != 1 {
		return false
	}
	id, ok := ft.Results.List[0].Type.(*ast.Ident)
	return ok && id.Name == "string"
}

func receiverTypeName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	expr := recv.List[0].Type
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name
		}
	case *ast.IndexListExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id.Name
		}
	}
	return ""
}

func exprListContainsGormDB(exprs []ast.Expr, gormAliases map[string]bool) bool {
	for _, expr := range exprs {
		if expr != nil && nodeContainsGormDB(expr, gormAliases) {
			return true
		}
	}
	return false
}

func nodeContainsGormDB(root ast.Node, gormAliases map[string]bool) bool {
	if root == nil {
		return false
	}
	found := false
	ast.Inspect(root, func(node ast.Node) bool {
		if found {
			return false
		}
		sel, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		ident, ok := sel.X.(*ast.Ident)
		if ok && gormAliases[ident.Name] && sel.Sel.Name == "DB" {
			found = true
			return false
		}
		return true
	})
	return found
}
