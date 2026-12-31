// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types

import (
	"maps"
	"slices"

	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	"github.com/synnaxlabs/oracle/plugin/go/internal/versioning"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/oracle/versions"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// chainPredecessors resolves the alias split from explicitly managed version chains. A
// chain's current file enumerates the split directly: its alias lines alias, its full
// declarations define. Types whose live declarations carry omit fields always define —
// the frozen counterpart is persisted-only, so the two can never be the same Go type.
func chainPredecessors(
	req *plugin.Request,
) (map[string]predecessor, error) {
	preds := make(map[string]predecessor)
	entries, err := chainEntries(req)
	if err != nil {
		return nil, err
	}
	for origPath, e := range entries {
		if e.ended || e.version == e.chain.First() {
			continue
		}
		f, err := req.Versions.File(e.livePath, e.version)
		if err != nil {
			return nil, err
		}
		prev, _ := e.chain.Predecessor(e.version)
		defs, err := predecessorAliases(req, e.livePath, f, prev)
		if err != nil {
			return nil, err
		}
		aliased := make(set.Set[string], len(defs))
		names := make(map[string]string, len(defs))
		for name, def := range defs {
			aliased.Add(e.resource + "." + name)
			names[e.resource+"."+name] = naming.GetGoName(def.Type)
		}
		preds[versioning.VersionedPath(origPath, e.version)] = predecessor{
			path:    versioning.VersionedPath(origPath, prev),
			aliased: aliased,
			names:   names,
		}
	}
	return preds, nil
}

// predecessorAliases maps each alias line of f to its definition in the surface of
// f's predecessor prev. A Go alias names the predecessor package, so an alias line must
// resolve to the definer that prev carries.
func predecessorAliases(
	req *plugin.Request,
	livePath string,
	f *versions.File,
	prev int,
) (map[string]versions.Definition, error) {
	prevSurf, err := req.Versions.Surface(livePath, prev)
	if err != nil {
		return nil, err
	}
	surf, err := req.Versions.Surface(livePath, f.N)
	if err != nil {
		return nil, err
	}
	defs := make(map[string]versions.Definition, len(f.Aliases))
	for name := range f.Aliases {
		def, ok := prevSurf[name]
		if !ok {
			return nil, errors.Newf(
				"%s v%d aliases %s, which v%d does not carry",
				livePath, f.N, name, prev,
			)
		}
		got := surf[name].Type.QualifiedName
		if got != def.Type.QualifiedName {
			return nil, errors.Newf(
				"%s v%d aliases %s to %s, but v%d carries %s as %s",
				livePath, f.N, name, got, prev, name, def.Type.QualifiedName,
			)
		}
		defs[name] = def
	}
	return defs, nil
}

// chainOrders maps every current version package to its version file's declaration
// order. A frozen package renders in that order, so a current package renders in it too
// and a freeze never moves a declaration.
func chainOrders(
	req *plugin.Request,
) (map[string]map[string]int, error) {
	orders := make(map[string]map[string]int)
	entries, err := chainEntries(req)
	if err != nil {
		return nil, err
	}
	for origPath, e := range entries {
		if e.ended {
			continue
		}
		f, err := req.Versions.File(e.livePath, e.version)
		if err != nil {
			return nil, err
		}
		order := make(map[string]int, len(f.Order))
		for i, name := range f.Order {
			order[e.resource+"."+name] = i
		}
		orders[versioning.VersionedPath(origPath, e.version)] = order
	}
	return orders, nil
}

// chainEntry pairs a versioned Go output path with its resource and chain.
type chainEntry struct {
	resource string
	livePath string
	version  int
	chain    versions.Chain
	// ended marks a chain whose last version file is a tombstone: every real
	// version is frozen and no current package exists.
	ended bool
}

// chainEntries maps every chain-covered versioned Go output path to its
// resource, current version, and chain.
func chainEntries(
	req *plugin.Request,
) (map[string]chainEntry, error) {
	out := make(map[string]chainEntry)
	if req.Versions == nil {
		return out, nil
	}
	for livePath, chain := range req.Versions.Chains() {
		goPath, ok, err := memberGoPath(req, livePath, chain)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		ended, err := req.Versions.Ended(livePath)
		if err != nil {
			return nil, err
		}
		out[goPath] = chainEntry{
			resource: chain.Resource,
			livePath: livePath,
			version:  chain.Current(),
			chain:    chain,
			ended:    ended,
		}
	}
	return out, nil
}

// liveType returns livePath's live declaration of name.
func liveType(
	req *plugin.Request, livePath, name string,
) (resolution.Type, bool) {
	for _, t := range req.Resolutions.Types {
		if t.FilePath == livePath+".oracle" && t.Name == name {
			return t, true
		}
	}
	return resolution.Type{}, false
}

// memberGoPath returns the @go output path a chain's surface members occupy in the
// live table. An ended chain's tombstone surface is empty, so the walk falls back
// through earlier versions to the live schema's output path. With no live schema, the
// tombstone's own @go output names the path.
func memberGoPath(
	req *plugin.Request,
	livePath string,
	chain versions.Chain,
) (string, bool, error) {
	for _, v := range slices.Backward(chain.Numbers) {
		surf, err := req.Versions.Surface(livePath, v)
		if err != nil {
			return "", false, err
		}
		if len(surf) == 0 {
			continue
		}
		for _, t := range req.Resolutions.Types {
			if t.FilePath != livePath+".oracle" {
				continue
			}
			if _, member := surf[t.Name]; !member {
				continue
			}
			if p := output.GetPath(t, "go"); p != "" {
				return p, true, nil
			}
		}
		break
	}
	return tombstoneGoPath(req, livePath, chain)
}

// tombstoneGoPath returns the @go output path an ended chain's tombstone names. It
// locates the frozen packages of a chain whose live schema is gone.
func tombstoneGoPath(
	req *plugin.Request,
	livePath string,
	chain versions.Chain,
) (string, bool, error) {
	f, err := req.Versions.File(livePath, chain.Current())
	if err != nil || !f.Tombstone() {
		return "", false, err
	}
	return f.GoOutput, f.GoOutput != "", nil
}

// chainFrozenFiles regenerates every frozen version package of every chain: for each
// version k below current, the package at <path>/versions/vk is emitted from the
// chain's surface at k — full declarations for types defined at k, predecessor aliases
// for the rest. A frozen package renders what the same version rendered as current, so
// a mint moves nothing in it.
func chainFrozenFiles(
	req *plugin.Request,
	filename string,
	embedded set.Set[string],
) ([]plugin.File, error) {
	entries, err := chainEntries(req)
	if err != nil {
		return nil, err
	}
	var files []plugin.File
	for _, origPath := range slices.Sorted(maps.Keys(entries)) {
		e := entries[origPath]
		for _, k := range e.chain.Numbers {
			if k >= e.version {
				break
			}
			file, err := frozenFile(
				req,
				origPath,
				e.livePath,
				k,
				filename,
				embedded,
			)
			if err != nil {
				return nil, err
			}
			if file.Path != "" {
				files = append(files, file)
			}
		}
	}
	return files, nil
}

// ChainPath locates one chain-covered versioned output path.
type ChainPath struct {
	// LivePath is the resource's live import path ("schemas/x/telem").
	LivePath string
	// Current is the chain's current version. For an ended chain it is the
	// tombstone: every version below it is frozen, and no package generates
	// for it.
	Current int
	// Numbers holds the chain's declared versions, ascending.
	Numbers []int
	// Ended marks a chain whose last version file is a tombstone.
	Ended bool
}

// ChainPaths maps every chain-covered versioned Go output path to its chain.
func ChainPaths(
	req *plugin.Request,
) (map[string]ChainPath, error) {
	entries, err := chainEntries(req)
	if err != nil {
		return nil, err
	}
	out := make(map[string]ChainPath, len(entries))
	for origPath, e := range entries {
		out[origPath] = ChainPath{
			LivePath: e.livePath,
			Current:  e.version,
			Numbers:  e.chain.Numbers,
			Ended:    e.ended,
		}
	}
	return out, nil
}

// ChainFrozenTable builds the resolution table for one frozen version package:
// livePath's surface at k under its DepNS namespace, transitive pinned surfaces
// alongside, and @go output annotations resolving every type to its frozen versions/vN
// directory. The returned namespace qualifies the package's own types.
func ChainFrozenTable(
	req *plugin.Request,
	origPath, livePath string,
	k int,
) (*resolution.Table, string, error) {
	ns := versions.DepNS(livePath, k)
	table := resolution.NewTable()
	if err := req.Versions.SurfaceInto(table, livePath, k, ns); err != nil {
		return nil, "", err
	}
	if err := annotateOutputs(req, table, origPath, livePath); err != nil {
		return nil, "", err
	}
	return table, ns, nil
}

// frozenFile emits one frozen version package's type file.
func frozenFile(
	req *plugin.Request,
	origPath, livePath string,
	k int,
	filename string,
	embedded set.Set[string],
) (plugin.File, error) {
	f, err := req.Versions.File(livePath, k)
	if err != nil {
		return plugin.File{}, err
	}
	table, ns, err := ChainFrozenTable(req, origPath, livePath, k)
	if err != nil {
		return plugin.File{}, err
	}
	pred := predecessor{}
	if prev, has := f.Chain.Predecessor(k); has {
		if _, err := predecessorAliases(req, livePath, f, prev); err != nil {
			return plugin.File{}, err
		}
		pred = predecessor{
			path:    versioning.VersionedPath(origPath, prev),
			aliased: make(set.Set[string], len(f.Aliases)),
		}
		for name := range f.Aliases {
			pred.aliased.Add(ns + "." + name)
		}
	}
	// The frozen surface table registers sorted, so the version file's declaration
	// order passes to the generator explicitly.
	order := make(map[string]int, len(f.Order))
	for i, name := range f.Order {
		order[ns+"."+name] = i
	}
	vkPath := versioning.VersionedPath(origPath, k)
	out := goFile{
		outputPath: vkPath,
		table:      table,
		repoRoot:   req.RepoRoot,
		pred:       pred,
		closure:    PersistedClosure(table),
		order:      order,
		embedded:   embedded,
	}
	for _, name := range f.Order {
		t, ok := table.Get(ns + "." + name)
		if ok && !t.Synthetic && pred.declares(t) {
			out.addDecl(t)
		}
	}
	// A fully hand-written frozen package (every declaration @go hand) keeps its
	// historical files; there is nothing to generate.
	if len(out.structs)+len(out.enums)+len(out.typeDefs)+len(out.unions) == 0 {
		return plugin.File{}, nil
	}
	content, err := generateGoFile(out)
	if err != nil {
		return plugin.File{}, errors.Wrapf(err, "frozen package %s", vkPath)
	}
	return plugin.File{Path: vkPath + "/" + filename, Content: content}, nil
}

// annotateOutputs assigns a @go output to every namespaced type in a frozen emission
// table, resolving each to its versions/vN directory. A hand-written type lives there
// too, since hand-ness is version-local.
func annotateOutputs(
	req *plugin.Request,
	table *resolution.Table,
	origPath, ownLive string,
) error {
	for i := range table.Types {
		t := &table.Types[i]
		lp, v, ok := versions.ParseDepNS(t.Namespace)
		if !ok {
			continue
		}
		goRoot := origPath
		if lp != ownLive {
			var err error
			if goRoot, err = dependencyGoRoot(req, t, lp, v, ownLive); err != nil {
				return err
			}
		}
		withGoOutput(t, versioning.VersionedPath(goRoot, v))
	}
	return nil
}

// dependencyGoRoot returns the Go root of the type t that a frozen table pins from
// version v of the dependency livePath, and gives t the live @go name when v is
// current.
func dependencyGoRoot(
	req *plugin.Request,
	t *resolution.Type,
	livePath string,
	v int,
	ownLive string,
) (string, error) {
	goRoot, ok, err := versionedGoRoot(req, livePath)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.Newf(
			"%s pins %s, which has no versioned Go output: neither its live "+
				"schema nor its tombstone names a @go output",
			ownLive, livePath,
		)
	}
	current, err := isCurrentVersion(req, livePath, v)
	if err != nil {
		return "", err
	}
	// Only the current package renders from the live file, so only a pin of it takes
	// the live @go output and name. A frozen package declares every member at the
	// chain root under its version file's name.
	if lt, has := liveType(req, livePath, t.Name); current && has {
		if p := output.GetPath(lt, "go"); p != "" {
			goRoot = p
		}
		if n := domain.GetStringFromType(lt, "go", "name"); n != "" {
			withGoName(t, n)
		}
	}
	return goRoot, nil
}

// isCurrentVersion reports whether v is the current version of livePath's chain.
func isCurrentVersion(
	req *plugin.Request, livePath string, v int,
) (bool, error) {
	chain, ok := req.Versions.Chains()[livePath]
	if !ok || chain.Current() != v {
		return false, nil
	}
	ended, err := req.Versions.Ended(livePath)
	if err != nil {
		return false, err
	}
	return !ended, nil
}

// versionedGoRoot finds the @go output path a chain's versions directories append to:
// the path the chain's current-surface members name, the tombstone's @go output for an
// ended chain with no live schema, or the plain output of a chainless dependency.
func versionedGoRoot(
	req *plugin.Request, livePath string,
) (string, bool, error) {
	if chain, ok := req.Versions.Chains()[livePath]; ok {
		return memberGoPath(req, livePath, chain)
	}
	for _, t := range req.Resolutions.Types {
		if t.FilePath != livePath+".oracle" {
			continue
		}
		if p := output.GetPath(t, "go"); p != "" {
			return p, true, nil
		}
	}
	return "", false, nil
}

// withGoOutput replaces the type's @go output expression, cloning the shared domain
// maps first.
func withGoOutput(t *resolution.Type, path string) {
	withGoExpr(t, goStringExpr("output", path))
}

// withGoName overrides the type's generated Go identifier.
func withGoName(t *resolution.Type, name string) {
	withGoExpr(t, goStringExpr("name", name))
}

func goStringExpr(name, value string) resolution.Expression {
	return resolution.Expression{
		Name: name,
		Values: []resolution.ExpressionValue{
			{Kind: resolution.ValueKindString, StringValue: value},
		},
	}
}

func withGoExpr(t *resolution.Type, expr resolution.Expression) {
	domains := maps.Clone(t.Domains)
	if domains == nil {
		domains = make(map[string]resolution.Domain)
	}
	dom := domains["go"]
	dom.Name = "go"
	exprs := make(resolution.Expressions, 0, len(dom.Expressions)+1)
	for _, e := range dom.Expressions {
		if e.Name != expr.Name {
			exprs = append(exprs, e)
		}
	}
	exprs = append(exprs, expr)
	dom.Expressions = exprs
	domains["go"] = dom
	t.Domains = domains
}

// allEmbeddedTypes returns the embeddedTypes of the live table, the current version
// table, and every frozen version table, since a later version can embed a type that
// an earlier package declares.
func allEmbeddedTypes(
	req *plugin.Request,
	current *resolution.Table,
) (set.Set[string], error) {
	tables := []*resolution.Table{req.Resolutions, current}
	entries, err := chainEntries(req)
	if err != nil {
		return nil, err
	}
	for origPath, e := range entries {
		for _, k := range e.chain.Numbers {
			if k >= e.version {
				break
			}
			table, _, err := ChainFrozenTable(req, origPath, e.livePath, k)
			if err != nil {
				return nil, err
			}
			tables = append(tables, table)
		}
	}
	return embeddedTypes(tables...), nil
}
