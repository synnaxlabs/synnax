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

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/internal/host"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"go.uber.org/zap"
)

// FetchCommits downloads each commit of hashes that the Core lacks, with everything
// that it reaches. A commit needs no branch on the host. FetchCommits returns, by hash,
// why it could not fetch a commit and what a person can do now. When ctx ends, it says
// so for each commit that is left. It returns an error wrapping query.ErrNotFound when
// the Core has no remote.
func (s *Service) FetchCommits(
	ctx context.Context,
	hashes ...git.Hash,
) (map[git.Hash]string, error) {
	t, exists, err := s.read(ctx)
	if !exists {
		if err == nil {
			err = errors.Wrap(query.ErrNotFound, "the Core has no Git remote")
		}
		return nil, err
	}
	var client *http.Client
	if t.tls != nil {
		client = host.NewClient(t.tls, host.Dialer{Silence: s.cfg.Silence})
		defer client.CloseIdleConnections()
	}
	var (
		f        = &fetcher{Service: s}
		failures = make(map[git.Hash]string)
		// refused holds for every commit that is left. It starts as the error in the
		// credential of the remote.
		refused = err
	)
	for _, hash := range lo.Uniq(hashes) {
		// The download of an earlier commit can bring this one.
		missing, err := s.cfg.Git.NewReader(s.cfg.DB).Missing(ctx, hash)
		if err != nil {
			return nil, err
		}
		if len(missing) == 0 {
			continue
		}
		// Over SSH, a session downloads one pack.
		var session *host.Session
		if refused == nil {
			session, refused = f.connect(ctx, client, t)
		}
		failure := refused
		if failure == nil {
			failure = errors.Combine(f.download(ctx, session, hash), session.Close())
		}
		if failure == nil {
			continue
		}
		s.cfg.L.Warn(
			"failed to fetch a commit from the Git remote",
			zap.String("commit", hash),
			zap.Error(failure),
		)
		failures[hash] = describeCommit(failure)
	}
	return failures, nil
}
