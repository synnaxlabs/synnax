// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package ginkgosuite finds the Go packages whose test files hold Ginkgo specs but no
// RunSpecs call. go test never runs the specs of such a package, and a parallel Ginkgo
// run waits on them until it times out.
package ginkgosuite

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// Finding is a package directory with Ginkgo specs and no suite.
type Finding struct {
	// Dir is the directory of the package.
	Dir string
	// Spec is the position of the first spec in the directory.
	Spec token.Position
}

// String returns the finding as a compiler-style message.
func (f Finding) String() string {
	return fmt.Sprintf(
		"%s: the package in %s has Ginkgo specs but no RunSpecs call, so its specs "+
			"never run; add a suite file that calls RunSpecs",
		f.Spec, f.Dir,
	)
}

const (
	ginkgoPath = "github.com/onsi/ginkgo/v2"
	runSpecs   = "RunSpecs"
)

// specNodes are the Ginkgo calls that add a spec or a container of specs.
var specNodes = func() set.Set[string] {
	nodes := make(set.Set[string])
	for _, name := range []string{
		"Describe", "Context", "When", "It", "Specify", "DescribeTable",
		"DescribeTableSubtree",
	} {
		for _, prefix := range []string{"", "F", "P", "X"} {
			nodes.Add(prefix + name)
		}
	}
	return nodes
}()

// Check walks the directory tree under root and returns a finding for each package
// whose test files call Ginkgo spec nodes but never RunSpecs. The internal and
// external test packages of a directory build into one test binary, so a RunSpecs call
// in either counts for both. Check skips the files and directories that the go command
// ignores (testdata, vendor, and names that start with "." or "_") and nested modules.
func Check(root string) ([]Finding, error) {
	var findings []Finding
	err := filepath.WalkDir(root, func(dir string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		if dir != root {
			if skipDir(d.Name()) {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
				return filepath.SkipDir
			}
		}
		finding, found, err := checkDir(dir)
		if found {
			findings = append(findings, finding)
		}
		return err
	})
	return findings, err
}

func skipDir(name string) bool {
	return name == "testdata" || name == "vendor" || ignored(name)
}

// ignored reports whether the go command ignores the file or directory name.
func ignored(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

func checkDir(dir string) (Finding, bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return Finding{}, false, err
	}
	var (
		fset      = token.NewFileSet()
		firstSpec token.Pos
		hasSuite  bool
	)
	for _, e := range entries {
		if e.IsDir() || ignored(e.Name()) || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		name := filepath.Join(dir, e.Name())
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			return Finding{}, false, errors.Wrapf(err, "parse %s", name)
		}
		qualifier, ok := ginkgoQualifier(file)
		if !ok {
			continue
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch name := calleeName(call, qualifier); {
			case name == runSpecs:
				hasSuite = true
			case specNodes.Contains(name) && !firstSpec.IsValid():
				firstSpec = call.Pos()
			}
			return true
		})
	}
	if hasSuite || !firstSpec.IsValid() {
		return Finding{}, false, nil
	}
	return Finding{Dir: dir, Spec: fset.Position(firstSpec)}, true, nil
}

// ginkgoQualifier returns the name that file imports Ginkgo under, "." for a dot
// import, and false when file does not import Ginkgo.
func ginkgoQualifier(file *ast.File) (string, bool) {
	for _, imp := range file.Imports {
		if path, err := strconv.Unquote(imp.Path.Value); err != nil ||
			path != ginkgoPath {
			continue
		}
		if imp.Name == nil {
			return "ginkgo", true
		}
		return imp.Name.Name, imp.Name.Name != "_"
	}
	return "", false
}

// calleeName returns the name of the Ginkgo function that call calls, or "" when call
// does not call a function of the Ginkgo import.
func calleeName(call *ast.CallExpr, qualifier string) string {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		if qualifier == "." {
			return fn.Name
		}
	case *ast.SelectorExpr:
		if x, ok := fn.X.(*ast.Ident); ok && x.Name == qualifier {
			return fn.Sel.Name
		}
	}
	return ""
}
