// Copyright 2026 Synnax Labs, Inc.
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
	"net/http"
	"slices"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/internal/host"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/internal/pack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

const (
	// attempts is how often a fetch or a push tries when the branch or the remote
	// changes meanwhile.
	attempts = 3
	// batchObjects and batchSize bound one transaction, because each one stops every
	// other write to the metadata of the Core. Only the one with the commits is larger.
	batchObjects = 500
	batchSize    = 4 * telem.Megabyte
)

// fetcher fetches the remote. It is not safe for concurrent use, so Service.Run, each
// push, and each call of Service.FetchCommits have their own.
type fetcher struct {
	*Service
	token   cachedToken
	expiry  cachedExpiry
	refused refusal
}

// refusal is a commit that is too large to fetch. The Core does not download it again
// at each interval.
type refusal struct {
	url, head string
	err       error
}

// Run fetches the remote when it starts, at each interval, and when the remote changes,
// until ctx ends, then returns nil. The status of the remote says why a fetch failed,
// and the next one tries again.
func (s *Service) Run(ctx context.Context) error {
	changed := make(chan struct{}, 1)
	stopObserving := s.table.Observe().OnChange(
		func(context.Context, gorp.TxReader[Key, *Remote]) {
			select {
			case changed <- struct{}{}:
			default:
			}
		},
	)
	defer stopObserving()
	ticks, stopTicker := s.cfg.NewTicker(s.cfg.Interval)
	defer stopTicker()
	f := &fetcher{Service: s}
	for {
		if err := f.fetch(ctx); err != nil && ctx.Err() == nil {
			s.cfg.L.Error("failed to follow the Git remote", zap.Error(err))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-changed:
		case <-ticks:
		}
	}
}

// fetch brings the branch of the remote up to date and writes the status of the remote.
// It returns an error only when it cannot read the remote or write the status.
func (f *fetcher) fetch(ctx context.Context) error {
	var (
		t      target
		exists bool
		head   git.Hash
		err    error
	)
	for range attempts {
		if t, exists, err = f.read(ctx); err == nil && exists {
			client, closeClient := f.newClient(t)
			if head, err = f.update(ctx, client, t); err == nil {
				f.updateExpiry(ctx, client, t)
			}
			closeClient()
		}
		if !errors.Is(err, git.ErrMoved) {
			break
		}
	}
	if !exists || ctx.Err() != nil {
		return err
	}
	if err != nil {
		f.cfg.L.Warn(
			"failed to fetch the Git remote",
			zap.String("branch", t.remote.Branch),
			zap.Error(err),
		)
	}
	return f.writeStatus(ctx, t.remote, f.newStatus(t.remote, head, err))
}

// newClient returns a client for the host of t, or nil for a remote over SSH, and a
// function that closes its connections.
func (s *Service) newClient(t target) (client *http.Client, closeClient func()) {
	if t.tls == nil {
		return nil, func() {}
	}
	client = host.NewClient(t.tls, host.Dialer{Silence: s.cfg.Silence})
	return client, client.CloseIdleConnections
}

// update fetches the remote of t once. It returns the commit that the branch holds now,
// or none for a repository with no commit, and git.ErrMoved when another write moved
// the branch or changed the remote.
func (f *fetcher) update(
	ctx context.Context,
	client *http.Client,
	t target,
) (head git.Hash, err error) {
	session, err := f.connect(
		ctx, client, t, host.Read, host.OpenSSH, host.OpenHTTPS,
	)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Combine(err, session.Close()) }()
	if head, err = session.Head(t.remote.Branch); err != nil || head == "" ||
		head == t.head {
		return head, err
	}
	if f.refused.url == t.remote.URL && f.refused.head == head {
		return "", f.refused.err
	}
	if err = f.download(ctx, session, head); err != nil {
		if errors.Is(err, pack.ErrTooLarge) {
			f.refused = refusal{url: t.remote.URL, head: head, err: err}
		}
		return "", err
	}
	if err = f.follow(ctx, t, head); err != nil {
		return "", err
	}
	return head, nil
}

// download stores the objects that head reaches and that the Core lacks.
func (f *fetcher) download(
	ctx context.Context,
	session *host.Session,
	head string,
) (err error) {
	haves, err := f.haves(ctx)
	if err != nil || slices.Contains(haves, head) {
		return err
	}
	r, err := session.Pack(ctx, head, haves)
	if err != nil {
		return err
	}
	p, err := pack.Open(r, f.cfg.limits())
	if err = errors.Combine(err, r.Close()); err != nil {
		if p != nil {
			err = errors.Combine(err, p.Close())
		}
		return err
	}
	defer func() { err = errors.Combine(err, p.Close()) }()
	external, err := p.External()
	if err != nil {
		return err
	}
	missing, err := f.cfg.Git.NewReader(f.cfg.DB).Missing(
		ctx,
		lo.Map(external.Slice(), func(h plumbing.Hash, _ int) git.Hash {
			return h.String()
		})...,
	)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return errors.Newf("the host left out the object %s", missing[0])
	}
	return f.store(ctx, p)
}

// haves returns commits that the Core holds with everything they reach, for the host to
// leave out. It names each branch, then commits with growing gaps back to the first
// one, so a branch that went another way downloads only what follows the common part.
func (f *fetcher) haves(ctx context.Context) ([]git.Hash, error) {
	r := f.cfg.Git.NewReader(f.cfg.DB)
	heads, err := r.Heads(ctx)
	if err != nil {
		return nil, err
	}
	var haves []git.Hash
	for _, hash := range lo.Uniq(heads) {
		for depth, next := 0, 0; ; depth++ {
			if depth == next {
				haves = append(haves, hash)
				next = 2*next + 1
			}
			commit, err := r.Retrieve(ctx, hash)
			if err != nil {
				return nil, err
			}
			if len(commit.Parents) == 0 {
				break
			}
			hash = commit.Parents[0]
		}
	}
	return haves, nil
}

// store stores the objects of p in parts. The commits go last, in one transaction, so
// the Core never holds a commit without everything that it reaches.
func (f *fetcher) store(ctx context.Context, p *pack.Pack) error {
	var (
		batch, commits []plumbing.EncodedObject
		size           telem.Size
	)
	write := func() error {
		defer func() { batch, size = batch[:0], 0 }()
		return f.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return f.cfg.Git.NewWriter(tx).Store(ctx, batch...)
		})
	}
	for o, err := range p.Objects() {
		if err != nil {
			return err
		}
		if o.Type() == plumbing.CommitObject {
			commits = append(commits, o)
			continue
		}
		batch = append(batch, o)
		size += telem.Size(o.Size())
		if len(batch) < batchObjects && size < batchSize {
			continue
		}
		if err := write(); err != nil {
			return err
		}
	}
	batch = append(batch, commits...)
	return write()
}

// follow moves the branch to head when the remote is still the one of t.
func (f *fetcher) follow(ctx context.Context, t target, head git.Hash) error {
	pushed, err := f.pushed(ctx, t, head)
	if err != nil {
		return err
	}
	return f.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		now, err := f.current(ctx, tx, t.remote.Key)
		if err != nil {
			return err
		}
		if now.URL != t.remote.URL || now.Branch != t.remote.Branch {
			return git.ErrMoved
		}
		w := f.cfg.Git.NewWriter(tx)
		if err = w.Follow(ctx, t.remote.Branch, t.head, head); err != nil ||
			pushed == "" {
			return err
		}
		return w.Reset(ctx, t.remote.Branch, pushed, head)
	})
}

// pushed returns the commit of the Core's own branch when head holds it and the branch
// would not follow by itself, as when the Core stopped before it stored a push.
func (f *fetcher) pushed(
	ctx context.Context,
	t target,
	head git.Hash,
) (git.Hash, error) {
	r := f.cfg.Git.NewReader(f.cfg.DB)
	own, err := r.Head(ctx, t.remote.Branch)
	if errors.Is(err, query.ErrNotFound) {
		return "", nil
	}
	if err != nil || own == t.head {
		return "", err
	}
	base, err := r.MergeBase(ctx, own, head)
	if err != nil || base != own {
		return "", err
	}
	return own, nil
}

// current returns the remote under key as snap holds it, or none after a delete.
func (s *Service) current(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
) (r Remote, err error) {
	err = s.NewRetrieve().Where(MatchKeys(key)).Entry(&r).Exec(ctx, snap)
	if errors.Is(err, query.ErrNotFound) {
		return Remote{}, nil
	}
	return r, err
}
