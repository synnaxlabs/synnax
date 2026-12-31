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
	"io"
	"net/http"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/internal/host"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

const (
	// branchPrefix starts the name of each branch that a push makes.
	branchPrefix = "synnax/"
	// branchDigits is how many digits of the hash of its commit end that name.
	branchDigits = 10
)

var errSettings = errors.New("the settings of the Git remote changed during the push")

// Taken is a push that the followed branch took.
type Taken struct {
	// From is the commit that the branch held before. Empty for its first commit.
	From git.Hash
	// To is the commit that the branch holds now.
	To git.Hash
	// Folder is the folder of the configuration in the repository.
	Folder string
}

// Push fetches the remote, then sends it the commits of the Core that it lacks. When
// the remote has commits that the Core lacks, author merges the two first. When both
// sides changed the same files, or the host refuses to move the branch, the commits go
// to a new branch, and the Core's own branch returns to the head of the remote's.
//
// Once the followed branch took the commits, Push calls record in the transaction that
// moves the branches of the Core. When that fails, the commits stay on the host.
//
// Push returns an error wrapping query.ErrNotFound when the Core has no remote, and one
// wrapping git.ErrMoved when others keep moving the branch.
func (s *Service) Push(
	ctx context.Context,
	author git.Author,
	record func(context.Context, gorp.Tx, Taken) error,
) (Push, error) {
	t, exists, err := s.read(ctx)
	if err != nil {
		return Push{}, err
	}
	if !exists {
		return Push{}, errors.Wrap(query.ErrNotFound, "the Core has no Git remote")
	}
	p := pusher{Service: s, author: author, record: record}
	start := t.remote
	for range attempts {
		result, err := p.push(ctx, t)
		if err == nil {
			return Push{Variant: result}, nil
		}
		if !errors.Is(err, git.ErrMoved) {
			return Push{}, err
		}
		if t, _, err = s.read(ctx); err != nil {
			return Push{}, err
		}
		if !hasSameSettings(t.remote, start) {
			return Push{}, errSettings
		}
	}
	return Push{}, errors.Wrapf(
		git.ErrMoved, "others kept changing %q on the host", start.Branch,
	)
}

func hasSameSettings(a, b Remote) bool {
	return a.URL == b.URL && a.Branch == b.Branch && a.Folder == b.Folder
}

// pusher makes one push.
type pusher struct {
	fetcher
	author git.Author
	record func(context.Context, gorp.Tx, Taken) error
}

// push tries once. It returns git.ErrMoved when somebody moved the branch on the host.
func (p *pusher) push(ctx context.Context, t target) (PushVariant, error) {
	client, closeClient := p.newClient(t)
	defer closeClient()
	head, err := p.update(ctx, client, t)
	if err != nil {
		return nil, err
	}
	own, err := p.cfg.Git.NewReader(p.cfg.DB).Head(ctx, t.remote.Branch)
	if errors.Is(err, query.ErrNotFound) {
		return UpToDatePush{}, nil
	}
	if err != nil {
		return nil, err
	}
	to, conflicts, err := p.join(ctx, t, head, own)
	switch {
	case err != nil:
		return nil, err
	case to == head:
		return UpToDatePush{}, nil
	case to == "":
		branch, err := p.pushBranch(ctx, client, t, head, own)
		if err != nil {
			return nil, err
		}
		return ConflictPush{PushBranch: branch, Files: conflicts}, nil
	}
	a, err := p.send(ctx, client, t, head, host.Move{
		Branch: t.remote.Branch, From: head, To: to,
	})
	if err != nil {
		return nil, err
	}
	if a.Moved {
		if err = p.storeTaken(ctx, t, own, Taken{
			From: head, To: to, Folder: t.remote.Folder,
		}); err != nil {
			return nil, err
		}
		return PushedPush{Commit: to}, nil
	}
	// A host also refuses a branch that somebody moved during the push.
	t.head = head
	now, err := p.update(ctx, client, t)
	if err == nil && now != head {
		err = git.ErrMoved
	}
	if err != nil {
		return nil, err
	}
	branch, err := p.pushBranch(ctx, client, t, head, own)
	if err != nil {
		return nil, err
	}
	return RefusedPush{PushBranch: branch, Message: wordsOf(a)}, nil
}

// join returns a commit with the changes of head, the branch on the host, and of own,
// the branch of the Core. That is one of the two when it holds the other, and a merge
// when not. It returns no commit when both changed the same files, which it returns, or
// when the two share no commit.
func (p *pusher) join(
	ctx context.Context,
	t target,
	head, own git.Hash,
) (to git.Hash, conflicts []string, err error) {
	if head == "" {
		return own, nil, nil
	}
	base, err := p.cfg.Git.NewReader(p.cfg.DB).MergeBase(ctx, own, head)
	switch {
	case err != nil, base == "":
		return "", nil, err
	case base == own:
		return head, nil, nil
	case base == head:
		return own, nil, nil
	}
	if err = p.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		to, conflicts, err = p.cfg.Git.NewWriter(tx).Merge(ctx, git.Merge{
			Author:  p.author,
			Message: "Merge changes from Synnax into " + t.remote.Branch,
			Base:    base,
			Into:    head,
			From:    own,
		})
		return err
	}); err != nil {
		return "", nil, err
	}
	return to, conflicts, nil
}

// send asks the host to make the move m. The host holds the commit held, so the push
// leaves out what that reaches. It returns git.ErrMoved when the branch does not hold
// m.From.
func (p *pusher) send(
	ctx context.Context,
	client *http.Client,
	t target,
	held git.Hash,
	m host.Move,
) (a host.Answer, err error) {
	defer func() {
		// The fetch before it could read the repository with this credential.
		if errors.IsAny(err, host.ErrCredential, host.ErrRepository) {
			err = errors.Wrap(err, writeRight(t.remote))
		}
	}()
	session, err := p.connect(
		ctx, client, t, host.Write, host.OpenSSHPush, host.OpenHTTPSPush,
	)
	if err != nil {
		return host.Answer{}, err
	}
	defer func() { err = errors.Combine(err, session.Close()) }()
	switch session.Head(m.Branch) {
	case m.To:
		return host.Answer{Moved: true}, nil
	case m.From:
	default:
		return host.Answer{}, git.ErrMoved
	}
	m.Pack = func(w io.Writer) error {
		return p.cfg.Git.NewReader(p.cfg.DB).WritePack(ctx, w, m.To, held)
	}
	return session.Push(ctx, m)
}

// writeRight says which right the credential of r needs before the Core can push.
func writeRight(r Remote) string {
	switch r.Auth.Variant.(type) {
	case GithubAppAuth:
		return "a push needs a GitHub App with the repository permission " +
			"`Contents: Read and write`"
	case GitlabTokenAuth:
		return "a push needs a GitLab token with the scope `write_repository`"
	case SSHAuth:
		return "a push needs an SSH key with write access"
	default:
		return "a push needs a token with write access"
	}
}

// wordsOf returns why the host refused a branch, in its own words.
func wordsOf(a host.Answer) string {
	if a.Words == "" {
		return a.Status
	}
	return a.Status + ": " + a.Words
}

// pushBranch sends own to a new branch of the host, whose followed branch holds head.
// Then it moves the Core's own branch back to that one.
func (p *pusher) pushBranch(
	ctx context.Context,
	client *http.Client,
	t target,
	head, own git.Hash,
) (PushBranch, error) {
	branch := PushBranch{Branch: branchPrefix + own[:branchDigits]}
	a, err := p.send(ctx, client, t, head, host.Move{Branch: branch.Branch, To: own})
	if errors.Is(err, git.ErrMoved) {
		return PushBranch{}, errors.Newf(
			"the host has other commits on the branch %q", branch.Branch,
		)
	}
	if err != nil {
		return PushBranch{}, err
	}
	if !a.Moved {
		return PushBranch{}, errors.Newf(
			"the host refused the new branch %q: %s", branch.Branch, wordsOf(a),
		)
	}
	_, isGitHub := t.remote.Auth.Variant.(GithubAppAuth)
	if page := host.PullRequestURL(
		t.url, isGitHub, t.remote.Branch, branch.Branch, a.Words,
	); page != "" {
		branch.PullRequestURL = &page
	}
	if err = p.finish(ctx, t, func(ctx context.Context, tx gorp.Tx) error {
		w := p.cfg.Git.NewWriter(tx)
		now, err := w.RemoteHead(ctx, t.remote.Branch)
		if errors.Is(err, query.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return w.Reset(ctx, t.remote.Branch, own, now)
	}); err != nil {
		return PushBranch{}, err
	}
	return branch, nil
}

// storeTaken moves the branches of the Core that held taken.From and own, and records
// taken. A fetch or a commit can move them first, and then they stay.
func (p *pusher) storeTaken(
	ctx context.Context,
	t target,
	own git.Hash,
	taken Taken,
) error {
	return p.finish(ctx, t, func(ctx context.Context, tx gorp.Tx) error {
		w := p.cfg.Git.NewWriter(tx)
		err := w.Follow(ctx, t.remote.Branch, taken.From, taken.To)
		if err != nil && !errors.Is(err, git.ErrMoved) {
			return err
		}
		if err = w.Reset(ctx, t.remote.Branch, own, taken.To); err != nil {
			return err
		}
		return p.record(ctx, tx, taken)
	})
}

// finish runs f in a transaction when the remote still has the settings of t. The host
// has the commits by then, so finish goes on when the caller hangs up.
func (p *pusher) finish(
	ctx context.Context,
	t target,
	f func(context.Context, gorp.Tx) error,
) error {
	ctx = context.WithoutCancel(ctx)
	return p.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		now, err := p.current(ctx, tx, t.remote.Key)
		if err != nil {
			return err
		}
		if !hasSameSettings(now, t.remote) {
			return errSettings
		}
		return f(ctx, tx)
	})
}
