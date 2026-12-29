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
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/types"
)

// remoteName is the name of the one remote of the repository, as git clone calls it.
const remoteName = "origin"

// ErrMoved is returned when a branch no longer holds the commit that a caller read.
var ErrMoved = errors.New("the branch moved")

// MirrorTables returns the tables of the branches and the objects. A delete or another
// address of the remote removes the branches beside it, and a restore commits beside
// the records that it writes. Pass it as part of bind.ServiceConfig.Mirrors.
func MirrorTables() []string {
	return []string{types.Name[Ref](), types.Name[Object]()}
}

func remoteRef(branch string) string {
	return plumbing.NewRemoteReferenceName(remoteName, branch).String()
}

// RemoteHead returns the hash of the commit that branch of the remote held at the last
// fetch. It returns an error wrapping query.ErrNotFound when no fetch brought it.
func (r Reader) RemoteHead(ctx context.Context, branch string) (Hash, error) {
	hash, err := r.ref(ctx, remoteRef(branch))
	if err == nil && hash == "" {
		err = errors.Wrapf(query.ErrNotFound, "no fetch brought the branch %q", branch)
	}
	return hash, err
}

// Heads returns the commit that each branch holds, those of the remote included.
func (r Reader) Heads(ctx context.Context) ([]Hash, error) {
	var refs []*Ref
	if err := r.refs.NewRetrieve().Entries(&refs).Exec(ctx, r.snap); err != nil {
		return nil, err
	}
	hashes := make([]Hash, len(refs))
	for i, ref := range refs {
		hashes[i] = ref.Hash
	}
	return hashes, nil
}

// Missing returns the hashes that name no object of the repository.
func (r Reader) Missing(ctx context.Context, hashes ...Hash) ([]Hash, error) {
	var missing []Hash
	for _, h := range hashes {
		exists, err := r.objects.NewRetrieve().
			Where(gorp.MatchKeys[Hash, *Object](h)).
			Exists(ctx, r.snap)
		if err != nil {
			return nil, err
		}
		if !exists {
			missing = append(missing, h)
		}
	}
	return missing, nil
}

// Store stores each object that the repository does not hold yet. An object with no ref
// that reaches it does no harm, so a caller can store many objects in several
// transactions and move the ref in the last one. Store a commit only with or after
// everything that it reaches, so that the repository holds no commit in part.
func (w Writer) Store(ctx context.Context, objects ...plumbing.EncodedObject) error {
	s := w.store(ctx)
	for _, o := range objects {
		if _, err := s.SetEncodedObject(o); err != nil {
			return err
		}
	}
	return nil
}

// Follow records that branch of the remote moved from one commit to another. An empty
// from says that no fetch brought the branch before. The branch of the Core with the
// same name moves too when it held the same commit as the remote. If not, it has a
// commit that the remote lacks, and stays.
//
// Follow returns ErrMoved when the branch of the remote does not hold from. It returns
// an error wrapping query.ErrNotFound when the repository does not hold the commit to.
func (w Writer) Follow(ctx context.Context, branch string, from, to Hash) error {
	if _, err := w.Retrieve(ctx, to); err != nil {
		return err
	}
	remote := remoteRef(branch)
	held, err := w.ref(ctx, remote)
	if err != nil {
		return err
	}
	if held != from {
		return errors.Wrapf(ErrMoved, "ref %s", remote)
	}
	local := plumbing.NewBranchReferenceName(branch).String()
	own, err := w.ref(ctx, local)
	if err != nil {
		return err
	}
	moved := []*Ref{{Name: remote, Hash: to}}
	if own == from {
		moved = append(moved, &Ref{Name: local, Hash: to})
	}
	return w.refs.NewCreate().Entries(&moved).Exec(ctx, w.tx)
}

// Reset moves branch of the Core from one commit to another. A branch that no longer
// holds from stays, because a caller read it before somebody committed on it. Reset
// returns an error wrapping query.ErrNotFound when the repository does not hold to.
func (w Writer) Reset(ctx context.Context, branch string, from, to Hash) error {
	if _, err := w.Retrieve(ctx, to); err != nil {
		return err
	}
	name := plumbing.NewBranchReferenceName(branch).String()
	held, err := w.ref(ctx, name)
	if err != nil || held == "" || held != from {
		return err
	}
	return w.refs.NewCreate().Entry(&Ref{Name: name, Hash: to}).Exec(ctx, w.tx)
}

// Forget removes the branches of the remote, for a Core that no longer follows it. It
// removes the branch of the Core too when it holds the same commit. A branch with a
// commit that the remote lacks stays, so nobody loses a commit.
func (w Writer) Forget(ctx context.Context) error {
	var refs []*Ref
	if err := w.refs.NewRetrieve().Entries(&refs).Exec(ctx, w.tx); err != nil {
		return err
	}
	var names []string
	followed := make(map[string]Hash)
	for _, ref := range refs {
		if branch, ok := strings.CutPrefix(ref.Name, remoteRef("")); ok {
			names = append(names, ref.Name)
			followed[plumbing.NewBranchReferenceName(branch).String()] = ref.Hash
		}
	}
	for _, ref := range refs {
		if followed[ref.Name] == ref.Hash {
			names = append(names, ref.Name)
		}
	}
	return w.refs.NewDelete().
		Where(gorp.MatchKeys[string, *Ref](names...)).
		Exec(ctx, w.tx)
}
