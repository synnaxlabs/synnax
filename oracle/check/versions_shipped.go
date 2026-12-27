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
	"cmp"
	"fmt"
	"maps"
	"slices"

	"github.com/synnaxlabs/oracle/analyzer"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/oracle/versions"
)

// Release is the schema tree of a stable release.
type Release struct {
	// Tag names the release, such as core/v0.60.1.
	Tag string
	// Root is a directory that holds the release's schemas directory.
	Root string
}

// checkShipped fails on every version file whose stored types no longer decode the
// data a stable release wrote. It compares filled-in shapes, so a type may move to
// another file or chain, and an enum or union may gain members. A chain that repoRoot
// marks as removed passes. A chain that repoRoot marks as renamed is checked at its new
// path. resolver resolves the current chains, and is nil when there are none.
func checkShipped(
	r *GateReport,
	repoRoot string,
	chains map[string]versions.Chain,
	resolver *versions.Resolver,
	release Release,
) {
	shippedChains, err := versions.Discover(release.Root)
	if err != nil {
		r.fail(Finding{Severity: SeverityError, Message: err.Error()})
		return
	}
	removed, err := versions.Removed(repoRoot)
	if err != nil {
		r.fail(Finding{Severity: SeverityError, Message: err.Error()})
		return
	}
	renamed, err := versions.Renamed(repoRoot)
	if err != nil {
		r.fail(Finding{Severity: SeverityError, Message: err.Error()})
		return
	}
	check := shippedCheck{
		report:  r,
		release: release,
		shipped: versions.NewResolver(
			shippedChains, analyzer.NewStandardFileLoader(release.Root),
		),
		chains:  chains,
		current: resolver,
	}
	for _, livePath := range slices.Sorted(maps.Keys(shippedChains)) {
		if removed.Contains(livePath) {
			continue
		}
		chain := shippedChains[livePath]
		target, isRenamed := renamed[livePath]
		if !isRenamed {
			target = livePath
		} else {
			if _, clash := shippedChains[target]; clash {
				r.fail(Finding{
					Path:     chain.Dir(),
					Severity: SeverityError,
					Message: fmt.Sprintf(
						"%s is renamed to %s, which %s also shipped",
						livePath, target, release.Tag,
					),
				})
				continue
			}
		}
		for _, n := range chain.Numbers {
			check.version(chain, target, n)
		}
	}
}

// shippedCheck compares the version files of a release with the current ones.
type shippedCheck struct {
	report  *GateReport
	release Release
	// shipped resolves the chains of the release.
	shipped *versions.Resolver
	// chains are the current chains, by live path, and current resolves them.
	chains  map[string]versions.Chain
	current *versions.Resolver
}

// version checks version n of chain, a chain of the release, against the same version
// of the current chain at target.
func (c shippedCheck) version(chain versions.Chain, target string, n int) {
	livePath := chain.LivePath()
	current, ok := c.chains[target]
	// The release holds shippedPath. A renamed chain's live file is at the new path.
	shippedPath := chain.FilePath(n) + ".oracle"
	filePath := shippedPath
	if target != livePath && ok {
		filePath = current.FilePath(n) + ".oracle"
	}
	fail := c.report.shippedFail(c.release, filePath, shippedPath, livePath, n)
	if !ok || !slices.Contains(current.Numbers, n) {
		fail("is gone")
		return
	}
	ns, targetNS := versions.DepNS(livePath, n), versions.DepNS(target, n)
	old, now := resolution.NewTable(), resolution.NewTable()
	if err := c.shipped.SurfaceInto(old, livePath, n, ns); err != nil {
		c.report.fail(Finding{
			Path:     filePath,
			Severity: SeverityError,
			Message: fmt.Sprintf(
				"%s at %s: %s",
				shippedPath,
				c.release.Tag,
				err,
			),
		})
		return
	}
	if err := c.current.SurfaceInto(now, target, n, targetNS); err != nil {
		c.report.fail(Finding{
			Path: filePath, Severity: SeverityError, Message: err.Error(),
		})
		return
	}
	compareStored(old, now, ns, targetNS, fail)
}

func (r *GateReport) shippedFail(
	release Release,
	filePath, shippedPath, livePath string,
	n int,
) func(format string, args ...any) {
	hint := fmt.Sprintf(
		"restore %s from %s and change the shape in a new version",
		filePath, release.Tag,
	)
	if shippedPath != filePath {
		hint = fmt.Sprintf(
			"restore %s from %s as %s and change the shape in a new version",
			shippedPath, release.Tag, filePath,
		)
	}
	return func(format string, args ...any) {
		r.fail(Finding{
			Path:     filePath,
			Severity: SeverityError,
			Message: fmt.Sprintf(
				"%s v%d %s, which %s shipped",
				livePath, n, fmt.Sprintf(format, args...), release.Tag,
			),
			FixHint: hint,
		})
	}
}

// compareStored checks each stored type of the old surface in namespace ns against the
// type of the same name in the new surface in namespace nowNS: every type with a codec
// or a migration. A stored type the new surface no longer carries is allowed only when
// the comparison of a stored type that remains reaches it.
func compareStored(
	old, now *resolution.Table,
	ns, nowNS string,
	fail func(format string, args ...any),
) {
	var roots []resolution.Type
	for _, t := range old.TypesInNamespace(ns) {
		if !t.Synthetic && (domain.HasExprFromType(t, "go", "marshal") ||
			domain.HasExprFromType(t, "go", "migrate")) {
			roots = append(roots, t)
		}
	}
	slices.SortFunc(
		roots,
		func(a, b resolution.Type) int { return cmp.Compare(a.Name, b.Name) },
	)
	s := newShapes(old, now)
	var removed []resolution.Type
	for _, t := range roots {
		n, ok := now.Get(nowNS + "." + t.Name)
		if !ok {
			removed = append(removed, t)
			continue
		}
		if reason := s.root(t, n); reason != "" {
			fail("changes the stored shape of %s (%s)", t.Name, reason)
		}
	}
	for _, t := range removed {
		if !s.covered.Contains(t.QualifiedName) {
			fail("removes %s", t.Name)
		}
	}
}
