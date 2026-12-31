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
	"io/fs"
	"maps"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// The Core is the committer of each commit, which it writes for the author.
const (
	coreName  = "Synnax Core"
	coreEmail = "core@synnax.local"
)

// Change is a change of files to commit. Each path starts at the root of the repository
// and uses slashes.
type Change struct {
	// Author is who made the change. The name is required.
	Author Author
	// Message says what changed. It is required.
	Message string
	// Files holds the new content of each file to write, by its path. A file holds at
	// most 10 MB.
	Files map[string]string
	// Removed are the paths of the files to remove. A path with no file has no effect,
	// and Commit writes a path that is also in Files.
	Removed []string
}

// validate returns a validation error when c names no author, has no message, or holds
// a bad path.
func (c Change) validate() error {
	v := checkText(c.Author, c.Message)
	for _, p := range slices.Sorted(maps.Keys(c.Files)) {
		v.Exec(func() error { return checkPath("files", p) })
	}
	for _, p := range c.Removed {
		v.Exec(func() error { return checkPath("removed", p) })
	}
	return v.Error()
}

// checkText returns a Validator that holds an error when author has no name or message
// is empty.
func checkText(author Author, message string) *validate.Validator {
	v := validate.New()
	v.NotEmptyString("author.name", cleanSignature(author.Name))
	v.NotEmptyString("message", strings.TrimSpace(message))
	return v
}

// checkPath returns a validation error on field unless p is a clean UTF-8 path below
// the root with no part named .git.
func checkPath(field, p string) error {
	if fs.ValidPath(p) && p != "." && !strings.ContainsRune(p, 0) &&
		!slices.ContainsFunc(strings.Split(p, "/"), func(name string) bool {
			return strings.EqualFold(name, ".git")
		}) {
		return nil
	}
	return validate.PathedError(
		validate.Errorf("%q is not a valid path", p), field,
	)
}

// Writer writes to the repository in one transaction.
type Writer struct {
	Reader
	tx    gorp.Tx
	clock xtime.Clock
}

// Commit commits c on the head of branch, moves branch to the new commit, and returns
// its hash. The commit keeps each file that c does not name. When c leaves every file
// as it is, Commit makes no commit and returns the head.
//
// Commit makes branch only in an empty repository. It returns an error wrapping
// query.ErrNotFound when the repository has other branches but not this one, because a
// commit with no parent shares no history to merge. It returns an error wrapping
// validate.ErrValidation when c or the name of branch is not valid, when c needs a file
// and a folder at one path, or when the first commit would hold no file.
func (w Writer) Commit(ctx context.Context, branch string, c Change) (Hash, error) {
	ref := plumbing.NewBranchReferenceName(branch)
	if err := ref.Validate(); err != nil {
		return "", validate.PathedError(
			validate.Errorf("%q is not a name that Git accepts", branch), "branch",
		)
	}
	if err := c.validate(); err != nil {
		return "", err
	}
	head, err := w.parent(ctx, branch)
	if err != nil {
		return "", err
	}
	s := w.store(ctx)
	var (
		base    *object.Tree
		parents []plumbing.Hash
	)
	if head != "" {
		parent, err := w.commit(ctx, head)
		if err != nil {
			return "", err
		}
		if base, err = s.tree(parent.TreeHash); err != nil {
			return "", err
		}
		parents = []plumbing.Hash{parent.Hash}
	}
	tree, err := s.writeRoot(base, c)
	if err != nil {
		return "", err
	}
	if base != nil && tree == base.Hash {
		return head, nil
	}
	hash, err := w.writeCommit(ctx, c.Author, c.Message, tree, parents...)
	if err != nil {
		return "", err
	}
	moved := Ref{Name: ref.String(), Hash: hash.String()}
	if err = w.refs.NewCreate().Entry(&moved).Exec(ctx, w.tx); err != nil {
		return "", err
	}
	return moved.Hash, nil
}

// writeCommit stores a commit that the Core makes for author, and returns its hash.
func (w Writer) writeCommit(
	ctx context.Context,
	author Author,
	message string,
	tree plumbing.Hash,
	parents ...plumbing.Hash,
) (plumbing.Hash, error) {
	when := w.clock.Now().UTC()
	return w.store(ctx).write(&object.Commit{
		Author: object.Signature{
			Name:  cleanSignature(author.Name),
			Email: cleanSignature(author.Email),
			When:  when,
		},
		Committer:    object.Signature{Name: coreName, Email: coreEmail, When: when},
		Message:      message,
		TreeHash:     tree,
		ParentHashes: parents,
	})
}

// parent returns the head of branch, or no hash in an empty repository.
func (w Writer) parent(ctx context.Context, branch string) (Hash, error) {
	head, err := w.Head(ctx, branch)
	if !errors.Is(err, query.ErrNotFound) {
		return head, err
	}
	used, existsErr := w.refs.NewRetrieve().Exists(ctx, w.tx)
	if existsErr != nil {
		return "", existsErr
	}
	if used {
		return "", err
	}
	return "", nil
}

func (w Writer) store(ctx context.Context) store {
	s := w.Reader.store(ctx)
	s.tx = w.tx
	return s
}

// cleanSignature drops the characters that separate the parts of a signature. A line
// break in a name could add a line to the header of the commit.
func cleanSignature(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' || r == '<' || r == '>' {
			return -1
		}
		return r
	}, s))
}

// folder is the change of one folder of a tree.
type folder struct {
	// removed are the names of the files to remove.
	removed []string
	// files holds the new content of files by name.
	files map[string]string
	// folders holds the changes of folders by name.
	folders map[string]*folder
}

func newFolder(c Change) *folder {
	root := &folder{}
	for p, content := range c.Files {
		f, name := root.at(p)
		if f.files == nil {
			f.files = make(map[string]string)
		}
		f.files[name] = content
	}
	for _, p := range c.Removed {
		if _, ok := c.Files[p]; !ok {
			f, name := root.at(p)
			f.removed = append(f.removed, name)
		}
	}
	return root
}

// at returns the folder that holds the file at p, and the name of the file.
func (f *folder) at(p string) (*folder, string) {
	name, rest, ok := strings.Cut(p, "/")
	if !ok {
		return f, name
	}
	child, ok := f.folders[name]
	if !ok {
		child = &folder{}
		if f.folders == nil {
			f.folders = make(map[string]*folder)
		}
		f.folders[name] = child
	}
	return child.at(rest)
}

// writeRoot stores the tree of base with the changes of c, and returns its hash. A nil
// base is an empty repository.
func (s store) writeRoot(base *object.Tree, c Change) (plumbing.Hash, error) {
	hash, empty, err := s.writeFolder(base, newFolder(c), "")
	if err != nil || !empty {
		return hash, err
	}
	if base == nil {
		return plumbing.ZeroHash, validate.PathedError(
			validate.Errorf("the first commit needs a file"), "files",
		)
	}
	// Git leaves out each empty folder but the root.
	return s.write(new(object.Tree))
}

// writeFolder stores the tree of base with the changes of f, and returns its hash. A
// nil base is an empty folder. p is the path of the folder. It stores nothing and
// reports empty when no file is left, since Git stores no empty folder.
func (s store) writeFolder(
	base *object.Tree,
	f *folder,
	p string,
) (hash plumbing.Hash, empty bool, err error) {
	entries := make(map[string]object.TreeEntry)
	if base != nil {
		for _, e := range base.Entries {
			entries[e.Name] = e
		}
	}
	for _, name := range f.removed {
		if e, ok := entries[name]; ok && e.Mode != filemode.Dir {
			delete(entries, name)
		}
	}
	for name, child := range f.folders {
		if err = s.changeFolder(entries, name, child, path.Join(p, name)); err != nil {
			return plumbing.ZeroHash, false, err
		}
	}
	for name, content := range f.files {
		if err = s.changeFile(entries, name, content, path.Join(p, name)); err != nil {
			return plumbing.ZeroHash, false, err
		}
	}
	if len(entries) == 0 {
		return plumbing.ZeroHash, true, nil
	}
	tree := object.Tree{Entries: slices.Collect(maps.Values(entries))}
	sort.Sort(object.TreeEntrySorter(tree.Entries))
	hash, err = s.write(&tree)
	return hash, false, err
}

func (s store) write(o object.Object) (plumbing.Hash, error) {
	encoded := s.NewEncodedObject()
	if err := o.Encode(encoded); err != nil {
		return plumbing.ZeroHash, err
	}
	return s.SetEncodedObject(encoded)
}

// changeFolder writes the changes of the folder with name to entries. p is its path.
func (s store) changeFolder(
	entries map[string]object.TreeEntry,
	name string,
	f *folder,
	p string,
) error {
	var base *object.Tree
	e, ok := entries[name]
	if ok && e.Mode == filemode.Dir {
		var err error
		if base, err = s.tree(e.Hash); err != nil {
			return err
		}
	}
	hash, empty, err := s.writeFolder(base, f, p)
	if err != nil {
		return err
	}
	if ok && base == nil {
		if empty {
			return nil
		}
		return newClashError(p)
	}
	if empty {
		delete(entries, name)
		return nil
	}
	entries[name] = object.TreeEntry{Name: name, Mode: filemode.Dir, Hash: hash}
	return nil
}

// changeFile writes the file with name to entries. p is its path.
func (s store) changeFile(
	entries map[string]object.TreeEntry,
	name, content, p string,
) error {
	mode := filemode.Regular
	if e, ok := entries[name]; ok {
		if e.Mode == filemode.Dir {
			return newClashError(p)
		}
		if e.Mode == filemode.Executable {
			mode = filemode.Executable
		}
	}
	o := new(plumbing.MemoryObject)
	o.SetType(plumbing.BlobObject)
	if _, err := o.Write([]byte(content)); err != nil {
		return err
	}
	hash, err := s.SetEncodedObject(o)
	if err != nil {
		return errors.Wrapf(err, "cannot store %q", p)
	}
	entries[name] = object.TreeEntry{Name: name, Mode: mode, Hash: hash}
	return nil
}

func newClashError(p string) error {
	return validate.PathedError(
		validate.Errorf("%q cannot be both a file and a folder", p), "files",
	)
}
