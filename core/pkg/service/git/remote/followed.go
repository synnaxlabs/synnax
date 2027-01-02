// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remote

import (
	"context"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// Followed is the branch that the Core follows.
type Followed struct {
	Remote Remote
	// Own is the head of the branch in the Core, and Theirs the one on the host as the
	// last fetch left it. Theirs is empty when the repository has no commit, and then
	// Own is empty until the Core makes the first one.
	Own, Theirs git.Hash
}

// Followed returns the branch that the Core follows. It fetches when no fetch brought
// the branch yet, because only the host knows whether the repository is empty. It
// returns an error wrapping query.ErrNotFound when the Core has no remote.
func (s *Service) Followed(ctx context.Context) (Followed, error) {
	return s.followed(ctx, func(t target) bool { return t.head == "" })
}

// Fetch fetches the branch that the Core follows, then returns it. It returns an error
// wrapping query.ErrNotFound when the Core has no remote, and one that says what a
// person can do now when the fetch fails.
func (s *Service) Fetch(ctx context.Context) (Followed, error) {
	f, err := s.followed(ctx, func(target) bool { return true })
	if next := fix(err); next != "" && !errors.Is(err, git.ErrMoved) {
		err = errors.Wrap(err, strings.TrimSuffix(next, "."))
	}
	return f, err
}

// followed returns the branch that the Core follows. It fetches first when stale says
// so of the remote.
func (s *Service) followed(
	ctx context.Context,
	stale func(target) bool,
) (f Followed, err error) {
	fetch := fetcher{Service: s}
	for range attempts {
		var (
			t      target
			exists bool
		)
		if t, exists, err = s.read(ctx); err != nil {
			return Followed{}, err
		}
		if !exists {
			return Followed{}, errNoRemote
		}
		f = Followed{Remote: t.remote, Theirs: t.head}
		if stale(t) {
			client, closeClient := s.newClient(t)
			f.Theirs, err = fetch.update(ctx, client, t)
			closeClient()
		}
		if err == nil {
			f, err = s.Reread(ctx, s.cfg.DB, f)
		}
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, git.ErrMoved) {
			break
		}
	}
	return Followed{}, err
}

// Reread returns f as snap holds it. It returns git.ErrMoved when the Core follows
// another repository or branch now, or none.
func (s *Service) Reread(
	ctx context.Context,
	snap gorp.Snapshot,
	f Followed,
) (Followed, error) {
	now, err := s.current(ctx, snap, f.Remote.Key)
	if err != nil {
		return Followed{}, err
	}
	next, r := Followed{Remote: now}, s.cfg.Git.NewReader(snap)
	for _, ref := range []struct {
		head *git.Hash
		read func(context.Context, string) (git.Hash, error)
	}{{&next.Theirs, r.RemoteHead}, {&next.Own, r.Head}} {
		*ref.head, err = ref.read(ctx, now.Branch)
		if err != nil && !errors.Is(err, query.ErrNotFound) {
			return Followed{}, err
		}
	}
	if now.URL != f.Remote.URL || now.Branch != f.Remote.Branch ||
		next.Theirs == "" && f.Theirs != "" {
		return Followed{}, errors.Wrap(git.ErrMoved, "the Git remote changed")
	}
	return next, nil
}

// CatchUp moves the branch of the Core to a commit that also holds the one of the
// remote, with a merge by author when both have commits that the other lacks. It
// returns f with the new head. When both changed the same files, or share no commit,
// the branch stays. f is what tx holds.
func (s *Service) CatchUp(
	ctx context.Context,
	tx gorp.Tx,
	f Followed,
	author git.Author,
) (Followed, error) {
	if f.Own == f.Theirs || f.Own == "" || f.Theirs == "" {
		return f, nil
	}
	w := s.cfg.Git.NewWriter(tx)
	base, err := w.MergeBase(ctx, f.Own, f.Theirs)
	if err != nil {
		return Followed{}, err
	}
	if base == "" {
		return f, nil
	}
	to, conflicts, err := w.Merge(ctx, mergeOf(f, base, author))
	if err != nil {
		return Followed{}, err
	}
	if len(conflicts) > 0 {
		return f, nil
	}
	if err = w.Reset(ctx, f.Remote.Branch, f.Own, to); err != nil {
		return Followed{}, err
	}
	f.Own = to
	return f, nil
}

// mergeOf returns the merge of the Core's own branch into the one of the remote.
func mergeOf(f Followed, base git.Hash, author git.Author) git.Merge {
	return git.Merge{
		Author:  author,
		Message: "Merge changes from Synnax into " + f.Remote.Branch,
		Base:    base,
		Into:    f.Theirs,
		From:    f.Own,
	}
}
