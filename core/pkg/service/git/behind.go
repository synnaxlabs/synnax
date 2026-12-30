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
	"slices"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
)

// Folder is the files of one folder as a commit holds them.
type Folder struct {
	// Commit is the hash of the commit.
	Commit Hash
	// Path is the path of the folder from the root. Empty for the root.
	Path string
	// Ignore reports whether an entry of the folder does not count, by its name. Nil
	// counts each one. It does not see the entries of the folders below.
	Ignore func(name string, isFolder bool) bool
}

// Distance is how far a branch went from the files of a Folder.
type Distance struct {
	// Exists reports whether the head of the branch has the folder.
	Exists bool
	// Held reports whether the branch held the files, or the commit that holds them.
	Held bool
	// Changes is how many changes of the folder the branch got since then. A merge is
	// one change, and so is a delete. It is zero when the head holds the same files, or
	// when Held is false.
	Changes int
}

// Behind returns how far the branch with head went from each of folders. It follows the
// first parent of each commit, so the changes of a merged branch count as one.
//
// It returns an error wrapping query.ErrNotFound when the repository does not hold
// head. A Folder whose commit or files it does not hold is not Held.
func (r Reader) Behind(
	ctx context.Context,
	head Hash,
	folders ...Folder,
) ([]Distance, error) {
	tip, err := r.commit(ctx, head)
	if err != nil {
		return nil, err
	}
	var (
		h         = r.history(ctx)
		distances = make([]Distance, len(folders))
		open      []*search
		atHead    = h.root(tip)
	)
	for i, f := range folders {
		s := &search{folder: f, distance: &distances[i]}
		if s.now, err = atHead.version(f, version{}); err != nil {
			return nil, err
		}
		s.distance.Exists = !s.now.counted.IsZero()
		c, err := r.commit(ctx, f.Commit)
		if errors.Is(err, query.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		s.commit = c.Hash
		held, err := h.root(c).version(f, s.now)
		if errors.Is(err, plumbing.ErrObjectNotFound) {
			// A fetch stores a commit before its files, and it can stop in between.
			continue
		} else if err != nil {
			return nil, err
		}
		if s.want = held.counted; !s.want.IsZero() {
			open = append(open, s)
		}
	}
	line, open, err := h.walk(tip, open)
	if err != nil {
		return nil, err
	}
	if len(open) > 0 {
		if err = h.findMerged(line, open); err != nil {
			return nil, err
		}
	}
	return distances, nil
}

// Version returns a hash of the entries of f that count. Two folders with the same
// files have the same version. It is empty when the commit has no such folder, or when
// no entry of the folder counts. It returns an error wrapping query.ErrNotFound when
// the repository does not hold the commit, or a folder that Version has to read.
func (r Reader) Version(ctx context.Context, f Folder) (Hash, error) {
	c, err := r.commit(ctx, f.Commit)
	if err != nil {
		return "", err
	}
	v, err := r.store(ctx).root(c).version(f, version{})
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		// A fetch stores a commit before its files, and it can stop in between.
		return "", errors.Wrapf(
			query.ErrNotFound,
			"the repository does not hold each folder of %s",
			f.Commit,
		)
	} else if err != nil {
		return "", err
	}
	if v.counted.IsZero() || v.counted == emptyTree {
		return "", nil
	}
	return v.counted.String(), nil
}

// emptyTree is the hash of a tree with no entry.
var emptyTree = plumbing.ComputeHash(plumbing.TreeObject, nil)

// search looks for the last commit of a branch that held the version of a folder.
type search struct {
	folder   Folder
	distance *Distance
	// commit holds the entries want.
	commit plumbing.Hash
	want   plumbing.Hash
	// now is the version at the commit that the walk is at.
	now version
	// changed are the places in the walk of the commits that changed the folder.
	changed []int
}

// history reads the commits of a repository, each at most once.
type history struct {
	store
	commits map[plumbing.Hash]*object.Commit
}

func (r Reader) history(ctx context.Context) history {
	return history{
		store:   r.store(ctx),
		commits: make(map[plumbing.Hash]*object.Commit),
	}
}

func (h history) commit(hash plumbing.Hash) (*object.Commit, error) {
	if c, ok := h.commits[hash]; ok {
		return c, nil
	}
	if err := h.ctx.Err(); err != nil {
		return nil, err
	}
	c, err := object.GetCommit(h.store, hash)
	if err != nil {
		return nil, errors.Wrapf(err, "read commit %s", hash)
	}
	h.commits[hash] = c
	return c, nil
}

// walk goes from tip over the first parents until each of open found its version. It
// returns the commits of the walk and the searches that found none.
func (h history) walk(
	tip *object.Commit,
	open []*search,
) (line []plumbing.Hash, _ []*search, err error) {
	for c := tip; ; {
		open = slices.DeleteFunc(open, func(s *search) bool {
			if s.now.counted != s.want {
				return false
			}
			s.distance.Held = true
			s.distance.Changes = len(s.changed)
			return true
		})
		line = append(line, c.Hash)
		if len(open) == 0 || len(c.ParentHashes) == 0 {
			return line, open, nil
		}
		if c, err = h.commit(c.ParentHashes[0]); err != nil {
			return nil, nil, err
		}
		root := h.root(c)
		for _, s := range open {
			before, err := root.version(s.folder, s.now)
			if err != nil {
				return nil, nil, err
			}
			if before.counted != s.now.counted {
				s.changed = append(s.changed, len(line)-1)
			}
			s.now = before
		}
	}
}

// findMerged answers each of open whose commit the branch holds only through a merge
// that also changed the folder. The changes count from where the two histories meet.
// line holds the first parents of the branch, from its head.
func (h history) findMerged(line []plumbing.Hash, open []*search) error {
	branch, err := h.ancestors(line[0])
	if err != nil {
		return err
	}
	for _, s := range open {
		if !branch.Contains(s.commit) {
			continue
		}
		own, err := h.ancestors(s.commit)
		if err != nil {
			return err
		}
		changes := len(s.changed)
		if fork := slices.IndexFunc(line, own.Contains); fork >= 0 {
			changes, _ = slices.BinarySearch(s.changed, fork)
		}
		s.distance.Held = true
		s.distance.Changes = max(changes, 1)
	}
	return nil
}

// ancestors returns hash and each commit that it reaches over any parent.
func (h history) ancestors(hash plumbing.Hash) (set.Set[plumbing.Hash], error) {
	reached := set.New(hash)
	for next := []plumbing.Hash{hash}; len(next) > 0; {
		c, err := h.commit(next[len(next)-1])
		if err != nil {
			return nil, err
		}
		next = next[:len(next)-1]
		for _, p := range c.ParentHashes {
			if !reached.Contains(p) {
				reached.Add(p)
				next = append(next, p)
			}
		}
	}
	return reached, nil
}

func (s store) root(c *object.Commit) root {
	return root{store: s, hash: c.TreeHash, trees: make(map[plumbing.Hash]*object.Tree)}
}

// root reads the folders of one commit, each at most once.
type root struct {
	store
	hash  plumbing.Hash
	trees map[plumbing.Hash]*object.Tree
}

func (r root) tree(hash plumbing.Hash) (*object.Tree, error) {
	if tree, ok := r.trees[hash]; ok {
		return tree, nil
	}
	tree, err := r.store.tree(hash)
	if err != nil {
		return nil, err
	}
	r.trees[hash] = tree
	return tree, nil
}

// version is what a commit holds of a Folder. It is zero when the commit has no such
// folder.
type version struct {
	// folder is the hash of the whole folder.
	folder plumbing.Hash
	// counted is a hash of the entries that count.
	counted plumbing.Hash
}

// version returns the version of f. It reads the entries of the folder only when last,
// another version of f, has a different folder.
func (r root) version(f Folder, last version) (version, error) {
	hash, err := findFolder(r.tree, r.hash, f.Path)
	if err != nil {
		return version{}, err
	}
	if hash == last.folder {
		return last, nil
	}
	if hash.IsZero() || f.Ignore == nil {
		return version{folder: hash, counted: hash}, nil
	}
	tree, err := r.tree(hash)
	if err != nil {
		return version{}, err
	}
	rest := object.Tree{Entries: slices.DeleteFunc(
		slices.Clone(tree.Entries),
		func(e object.TreeEntry) bool {
			return f.Ignore(e.Name, e.Mode == filemode.Dir)
		},
	)}
	var o plumbing.MemoryObject
	if err = rest.Encode(&o); err != nil {
		return version{}, err
	}
	return version{folder: hash, counted: o.Hash()}, nil
}

// findFolder returns the hash of the folder at p below the folder with hash root, or
// the zero hash when there is none. An empty p names root itself.
func findFolder(
	read func(plumbing.Hash) (*object.Tree, error),
	root plumbing.Hash,
	p string,
) (plumbing.Hash, error) {
	if p == "" {
		return root, nil
	}
	at := root
	for name := range strings.SplitSeq(p, "/") {
		tree, err := read(at)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		i := slices.IndexFunc(tree.Entries, func(e object.TreeEntry) bool {
			return e.Name == name && e.Mode == filemode.Dir
		})
		if i < 0 {
			return plumbing.ZeroHash, nil
		}
		at = tree.Entries[i].Hash
	}
	return at, nil
}
