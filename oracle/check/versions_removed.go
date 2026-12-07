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
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/oracle/versions"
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
	found, err := goStringLiterals(repoRoot, slices.Collect(maps.Keys(wanted)))
	if err != nil {
		r.fail(Finding{Severity: SeverityError, Message: err.Error()})
		return
	}
	for _, k := range slices.Sorted(maps.Keys(wanted)) {
		if found[k] {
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

// goStringLiterals reports which of keys a non-test Go file under root holds as a
// quoted string literal.
func goStringLiterals(root string, keys []string) (map[string]bool, error) {
	found := make(map[string]bool, len(keys))
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root &&
				(strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, k := range keys {
			if !found[k] && bytes.Contains(src, []byte(strconv.Quote(k))) {
				found[k] = true
			}
		}
		return nil
	})
	return found, err
}
