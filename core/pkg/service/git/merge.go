// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package git

import (
	"context"
	"maps"
	"path"
	"slices"
	"sort"

	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/synnaxlabs/x/set"
)

// MergeBase returns the last commit that both a and b come from, or none when their
// histories share no commit. It returns a when b comes from a. It returns an error
// wrapping query.ErrNotFound when the repository does not hold a or b.
func (r Reader) MergeBase(ctx context.Context, a, b Hash) (Hash, error) {
	first, err := r.commit(ctx, a)
	if err != nil {
		return "", err
	}
	second, err := r.commit(ctx, b)
	if err != nil {
		return "", err
	}
	bases, err := first.MergeBase(second)
	if err != nil || len(bases) == 0 {
		return "", err
	}
	return bases[0].Hash.String(), nil
}

// Merge joins the changes of two commits.
type Merge struct {
	// Author is who merges. The name is required.
	Author Author
	// Message says what the merge brings. It is required.
	Message string
	// Base is the commit that Into and From come from, as MergeBase returns it.
	Base Hash
	// Into is the first parent of the merge, whose branch takes the changes.
	Into Hash
	// From is the second parent, whose changes the merge brings.
	From Hash
}

// Merge stores the commit of m and returns its hash. It moves no branch. When m.Into
// or m.From holds the other, it stores no commit and returns that one.
//
// It looks at whole files and joins no lines. When both sides changed a file to
// different content, or one side deleted a file or a folder that the other changed, it
// stores no commit and returns the sorted paths of those files instead.
//
// It returns an error wrapping query.ErrNotFound when the repository does not hold a
// commit of m, and one wrapping validate.ErrValidation when m has no author or no
// message.
func (w Writer) Merge(
	ctx context.Context,
	m Merge,
) (hash Hash, conflicts []string, err error) {
	if err = checkText(m.Author, m.Message).Error(); err != nil {
		return "", nil, err
	}
	into, err := w.commit(ctx, m.Into)
	if err != nil {
		return "", nil, err
	}
	from, err := w.commit(ctx, m.From)
	if err != nil {
		return "", nil, err
	}
	base, err := w.commit(ctx, m.Base)
	if err != nil {
		return "", nil, err
	}
	switch m.Base {
	case m.From:
		return m.Into, nil, nil
	case m.Into:
		return m.From, nil, nil
	}
	join := merger{store: w.store(ctx)}
	root, err := join.folder("", rootOf(base), rootOf(into), rootOf(from), false)
	if err != nil {
		return "", nil, err
	}
	if len(join.conflicts) > 0 {
		slices.Sort(join.conflicts)
		return "", join.conflicts, nil
	}
	if root == (object.TreeEntry{}) {
		if root.Hash, err = join.write(new(object.Tree)); err != nil {
			return "", nil, err
		}
	}
	merged, err := w.writeCommit(
		ctx, m.Author, m.Message, root.Hash, into.Hash, from.Hash,
	)
	if err != nil {
		return "", nil, err
	}
	return merged.String(), nil, nil
}

func rootOf(c *object.Commit) object.TreeEntry {
	return object.TreeEntry{Mode: filemode.Dir, Hash: c.TreeHash}
}

// merger joins trees. A zero entry stands for no file and no folder.
type merger struct {
	store
	conflicts []string
}

// entry returns what is at p after the changes from base to into and from base to from.
// removed says that one side deleted the folder that holds p.
func (m *merger) entry(
	p string,
	base, into, from object.TreeEntry,
	removed bool,
) (object.TreeEntry, error) {
	created := removed && base == object.TreeEntry{}
	switch {
	case into == from:
		return into, nil
	case from == base && !created:
		return into, nil
	case into == base && !created:
		return from, nil
	case isFile(into), isFile(from):
		m.conflicts = append(m.conflicts, p)
		return object.TreeEntry{}, nil
	default:
		return m.folder(p, base, into, from, removed)
	}
}

func isFile(e object.TreeEntry) bool {
	return e != (object.TreeEntry{}) && e.Mode != filemode.Dir
}

// folder is entry for a folder that both sides changed, or that one of them deleted.
func (m *merger) folder(
	p string,
	base, into, from object.TreeEntry,
	removed bool,
) (object.TreeEntry, error) {
	gone := into == object.TreeEntry{} || from == object.TreeEntry{}
	removed = removed || base.Mode == filemode.Dir && gone
	var (
		sides [3]map[string]object.TreeEntry
		names = make(set.Set[string])
	)
	for i, e := range []object.TreeEntry{base, into, from} {
		sides[i] = make(map[string]object.TreeEntry)
		if e.Mode != filemode.Dir {
			continue
		}
		tree, err := m.tree(e.Hash)
		if err != nil {
			return object.TreeEntry{}, err
		}
		for _, child := range tree.Entries {
			sides[i][child.Name] = child
			names.Add(child.Name)
		}
	}
	var joined object.Tree
	for _, name := range slices.Sorted(maps.Keys(names)) {
		e, err := m.entry(
			path.Join(p, name),
			sides[0][name], sides[1][name], sides[2][name],
			removed,
		)
		if err != nil {
			return object.TreeEntry{}, err
		}
		if e != (object.TreeEntry{}) {
			joined.Entries = append(joined.Entries, e)
		}
	}
	if len(m.conflicts) > 0 || len(joined.Entries) == 0 {
		return object.TreeEntry{}, nil
	}
	sort.Sort(object.TreeEntrySorter(joined.Entries))
	hash, err := m.write(&joined)
	return object.TreeEntry{Name: path.Base(p), Mode: filemode.Dir, Hash: hash}, err
}
