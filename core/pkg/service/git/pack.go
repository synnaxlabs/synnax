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
	"io"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// WritePack writes a Git pack to out with the commit to and each object that it
// reaches, for a repository that holds the commit have with everything that it reaches.
// It leaves out what that repository holds, but for a file that moved. An empty have
// leaves out nothing. It returns an error wrapping query.ErrNotFound when this
// repository does not hold one of the two.
func (r Reader) WritePack(ctx context.Context, out io.Writer, to, have Hash) error {
	tip, err := r.commit(ctx, to)
	if err != nil {
		return err
	}
	var (
		h    = r.history(ctx)
		held = make(set.Set[plumbing.Hash])
	)
	if have != "" {
		c, err := r.commit(ctx, have)
		if err != nil {
			return err
		}
		if held, err = h.ancestors(c.Hash); err != nil {
			return err
		}
	}
	objects := collector{store: h.store, seen: make(set.Set[plumbing.Hash])}
	for next := []plumbing.Hash{tip.Hash}; len(next) > 0; {
		hash := next[len(next)-1]
		next = next[:len(next)-1]
		if held.Contains(hash) || !objects.add(hash) {
			continue
		}
		c, err := h.commit(hash)
		if err != nil {
			return err
		}
		var before plumbing.Hash
		if len(c.ParentHashes) > 0 {
			parent, err := h.commit(c.ParentHashes[0])
			if err != nil {
				return err
			}
			before = parent.TreeHash
		}
		if err = objects.addTree(c.TreeHash, before); err != nil {
			return err
		}
		next = append(next, c.ParentHashes...)
	}
	_, err = packfile.NewEncoder(out, h.store, false).Encode(objects.hashes, 0)
	return errors.Wrap(err, "write a pack")
}

// collector collects the hashes of objects, each once.
type collector struct {
	store
	seen   set.Set[plumbing.Hash]
	hashes []plumbing.Hash
}

// add reports whether hash is new.
func (c *collector) add(hash plumbing.Hash) bool {
	if c.seen.Contains(hash) {
		return false
	}
	c.seen.Add(hash)
	c.hashes = append(c.hashes, hash)
	return true
}

// addTree adds the tree with hash and what it holds, but for each entry that the tree
// before holds at the same path. A zero before holds nothing.
func (c *collector) addTree(hash, before plumbing.Hash) error {
	if hash == before || !c.add(hash) {
		return nil
	}
	tree, err := c.tree(hash)
	if err != nil {
		return err
	}
	old := make(map[string]object.TreeEntry)
	if !before.IsZero() {
		t, err := c.tree(before)
		if err != nil {
			return err
		}
		for _, e := range t.Entries {
			old[e.Name] = e
		}
	}
	for _, e := range tree.Entries {
		was := old[e.Name]
		switch {
		case e.Hash == was.Hash, e.Mode == filemode.Submodule:
		case e.Mode == filemode.Dir:
			if was.Mode != filemode.Dir {
				was.Hash = plumbing.ZeroHash
			}
			if err = c.addTree(e.Hash, was.Hash); err != nil {
				return err
			}
		default:
			c.add(e.Hash)
		}
	}
	return nil
}
