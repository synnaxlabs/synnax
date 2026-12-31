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

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
)

// Author is who made a commit. A commit leaves out control characters and angle
// brackets, because a line break or a bracket ends a field in Git.
type Author struct {
	// Name is the name that Git shows.
	Name string
	// Email is the email address, which can be empty.
	Email string
}

// Commit is one commit of the repository.
type Commit struct {
	// Hash names the commit.
	Hash Hash
	// Parents are the commits that this one follows: none for the first, and more than
	// one for a merge.
	Parents []Hash
	// Author is who made the change.
	Author Author
	// Message says what changed.
	Message string
	// Time is when the author made the change, to the second.
	Time telem.TimeStamp
}

// Reader reads the branches, commits, and files of the repository.
type Reader struct {
	tables
	snap gorp.Snapshot
}

// Head returns the hash of the commit at the head of branch. It returns an error
// wrapping query.ErrNotFound when the repository has no such branch.
func (r Reader) Head(ctx context.Context, branch string) (Hash, error) {
	hash, err := r.ref(ctx, plumbing.NewBranchReferenceName(branch).String())
	if err == nil && hash == "" {
		err = errors.Wrapf(query.ErrNotFound, "no branch has the name %q", branch)
	}
	return hash, err
}

// ref returns the hash that the ref with name holds, or none when there is no such ref.
func (r Reader) ref(ctx context.Context, name string) (Hash, error) {
	var stored Ref
	entry := &stored
	err := r.refs.NewRetrieve().
		Where(gorp.MatchKeys[string, *Ref](name)).
		Entry(&entry).
		Exec(ctx, r.snap)
	if errors.Is(err, query.ErrNotFound) {
		return "", nil
	}
	return entry.Hash, err
}

// Retrieve returns the commit with hash. It returns an error wrapping query.ErrNotFound
// when the repository does not hold it.
func (r Reader) Retrieve(ctx context.Context, hash Hash) (Commit, error) {
	c, err := r.commit(ctx, hash)
	if err != nil {
		return Commit{}, err
	}
	parents := make([]Hash, len(c.ParentHashes))
	for i, p := range c.ParentHashes {
		parents[i] = p.String()
	}
	return Commit{
		Hash:    hash,
		Parents: parents,
		Author:  Author{Name: c.Author.Name, Email: c.Author.Email},
		Message: c.Message,
		Time:    telem.NewTimeStamp(c.Author.When),
	}, nil
}

// Files returns the content of each file in folder and below it, as the commit with
// hash holds them, by the path of the file from the root. An empty folder names the
// root. The result is empty when the commit has no such folder. It leaves out links and
// submodules, which no file of a configuration tree is. It returns an error wrapping
// query.ErrNotFound when the repository does not hold the commit, and one wrapping
// validate.ErrValidation when folder or a path in the commit is not valid.
func (r Reader) Files(
	ctx context.Context,
	hash Hash,
	folder string,
) (map[string]string, error) {
	s, files := r.store(ctx), make(map[string]string)
	at, err := r.findFolder(ctx, hash, folder)
	if err != nil {
		return nil, err
	}
	if at.IsZero() {
		return files, nil
	}
	if err = s.readFolder(files, at, folder); err != nil {
		return nil, err
	}
	return files, nil
}

// ChildFiles returns the content of the file with name in each folder that is directly
// in folder, by the name of the folder that holds the file. An empty folder names the
// root. The result leaves out a folder with no such file, and is empty when the commit
// does not have folder. ChildFiles returns the errors of Files.
func (r Reader) ChildFiles(
	ctx context.Context,
	hash Hash,
	folder, name string,
) (map[string]string, error) {
	s, files := r.store(ctx), make(map[string]string)
	at, err := r.findFolder(ctx, hash, folder)
	if err != nil {
		return nil, err
	}
	if at.IsZero() {
		return files, nil
	}
	parent, err := s.tree(at)
	if err != nil {
		return nil, err
	}
	for _, child := range parent.Entries {
		if child.Mode != filemode.Dir {
			continue
		}
		tree, err := s.tree(child.Hash)
		if err != nil {
			return nil, err
		}
		for _, e := range tree.Entries {
			if e.Name != name || !isRegular(e.Mode) {
				continue
			}
			if files[child.Name], err = s.readFile(e.Hash); err != nil {
				return nil, err
			}
		}
	}
	return files, nil
}

// findFolder returns the hash of folder as the commit with hash holds it, or no hash
// when the commit has no such folder. An empty folder names the root.
func (r Reader) findFolder(
	ctx context.Context,
	hash Hash,
	folder string,
) (plumbing.Hash, error) {
	if folder != "" {
		if err := checkPath("folder", folder); err != nil {
			return plumbing.ZeroHash, err
		}
	}
	c, err := r.commit(ctx, hash)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	return findFolder(r.store(ctx).tree, c.TreeHash, folder)
}

func (r Reader) store(ctx context.Context) store {
	return store{ctx: ctx, tables: r.tables, snap: r.snap}
}

func (r Reader) commit(ctx context.Context, hash Hash) (*object.Commit, error) {
	notFound := func() error {
		return errors.Wrapf(
			query.ErrNotFound,
			"the repository does not hold the commit %q",
			hash,
		)
	}
	if !plumbing.IsHash(hash) {
		return nil, notFound()
	}
	c, err := object.GetCommit(r.store(ctx), plumbing.NewHash(hash))
	if errors.Is(err, plumbing.ErrObjectNotFound) {
		return nil, notFound()
	}
	return c, err
}

// readFolder adds each file of the tree with hash to files. p is the path of the tree.
// It fails on an object that is gone, because a file left out would read as a deleted
// one. The walker of go-git ends there with no error.
func (s store) readFolder(files map[string]string, hash plumbing.Hash, p string) error {
	tree, err := s.tree(hash)
	if err != nil {
		return err
	}
	for _, e := range tree.Entries {
		at := e.Name
		if p != "" {
			at = p + "/" + e.Name
		}
		if err = checkPath("files", at); err != nil {
			return err
		}
		if e.Mode == filemode.Dir {
			err = s.readFolder(files, e.Hash, at)
		} else if isRegular(e.Mode) {
			files[at], err = s.readFile(e.Hash)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s store) readFile(hash plumbing.Hash) (string, error) {
	o, err := s.EncodedObject(plumbing.BlobObject, hash)
	if err != nil {
		return "", errors.Wrapf(err, "read file %s", hash)
	}
	content, err := read(o)
	if err != nil {
		return "", err
	}
	return string(content), nil
}

func (s store) tree(hash plumbing.Hash) (*object.Tree, error) {
	tree, err := object.GetTree(s, hash)
	return tree, errors.Wrapf(err, "read folder %s", hash)
}

func isRegular(m filemode.FileMode) bool {
	return m == filemode.Regular || m == filemode.Executable || m == filemode.Deprecated
}
