// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package check

import (
	"bytes"
	"fmt"
	"go/scanner"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/oracle/versions"
	"github.com/synnaxlabs/x/set"
)

// removedKey is a migration key that a `@removed` expression names.
type removedKey struct {
	path, enum, member string
}

// checkRemovedMigrations fails each migration key that a `@removed` expression of a
// version file names when no Go file under repoRoot, tests aside, holds it as a string
// literal. The key is the evidence that a Core migration deletes the member's stored
// values.
func checkRemovedMigrations(
	r *GateReport,
	repoRoot string,
	resolver *versions.Resolver,
	chains map[string]versions.Chain,
) {
	wanted := make(map[string][]removedKey)
	for _, livePath := range slices.Sorted(maps.Keys(chains)) {
		chain := chains[livePath]
		for _, n := range chain.Numbers {
			f, err := resolver.File(livePath, n)
			if err != nil {
				// checkChain reports the file that does not resolve.
				continue
			}
			for _, t := range f.Defined {
				for member, keys := range resolution.RemovedMembers(t) {
					for _, k := range keys {
						wanted[k] = append(wanted[k], removedKey{
							path:   chain.FilePath(n) + ".oracle",
							enum:   t.Name,
							member: member,
						})
					}
				}
			}
		}
	}
	if len(wanted) == 0 {
		return
	}
	keys := set.New(slices.Collect(maps.Keys(wanted))...)
	found, err := goStringLiterals(repoRoot, keys)
	if err != nil {
		r.fail(Finding{Severity: SeverityError, Message: err.Error()})
		return
	}
	for _, k := range slices.Sorted(maps.Keys(wanted)) {
		if found.Contains(k) {
			continue
		}
		for _, at := range wanted[k] {
			r.fail(Finding{
				Path:     at.path,
				Severity: SeverityError,
				Message: fmt.Sprintf(
					"enum %s removes member %s with migration %q, but no Go file "+
						"declares that migration key",
					at.enum, at.member, k,
				),
				FixHint: "name the key of the Core migration that deletes the " +
					"member's stored values",
			})
		}
	}
}

// goStringLiterals returns the members of keys that a non-test Go file under root holds
// as a string literal. Comments do not count.
func goStringLiterals(root string, keys set.Set[string]) (set.Set[string], error) {
	found := make(set.Set[string], len(keys))
	fsys := os.DirFS(root)
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != "." &&
				(strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
				return fs.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(slices.Collect(maps.Keys(keys)), func(k string) bool {
			return bytes.Contains(src, []byte(k))
		}) {
			// Most files hold no key, so they skip the scan.
			return nil
		}
		var s scanner.Scanner
		file := token.NewFileSet().AddFile(path, -1, len(src))
		s.Init(file, src, nil, 0)
		for {
			_, tok, lit := s.Scan()
			if tok == token.EOF {
				return nil
			}
			if tok != token.STRING {
				continue
			}
			if v, err := strconv.Unquote(lit); err == nil && keys.Contains(v) {
				found.Add(v)
			}
		}
	})
	return found, err
}
