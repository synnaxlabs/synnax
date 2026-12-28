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
	"cmp"
	"context"
	"net/http"
	"time"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/internal/host"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/internal/pack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

const (
	// expiryWarning is how long before a token expires that the status becomes a
	// warning, as for a certificate.
	expiryWarning = 30 * telem.Day
	// expiryInterval is how often the Core asks when a token expires.
	expiryInterval = telem.Hour
	dateLayout     = "January 2, 2006"
)

// cachedExpiry is when a GitLab token expires, or the zero time for never and for a
// host that does not say.
type cachedExpiry struct {
	url, token string
	asked      telem.TimeStamp
	expires    time.Time
}

// updateExpiry asks GitLab when the token of t expires, at most once in each
// expiryInterval. A host that does not say costs the warning and not the fetch.
func (f *fetcher) updateExpiry(ctx context.Context, client *http.Client, t target) {
	if _, ok := t.remote.Auth.Variant.(GitlabTokenAuth); !ok {
		f.expiry = cachedExpiry{}
		return
	}
	now, token := f.cfg.Now(), string(t.secret)
	if f.expiry.url == t.remote.URL && f.expiry.token == token &&
		now < f.expiry.asked.Add(expiryInterval) {
		return
	}
	expires, err := host.GitLabExpiry(ctx, client, t.url, token)
	if err != nil {
		f.cfg.L.Warn("GitLab did not say when the token expires", zap.Error(err))
	}
	f.expiry = cachedExpiry{
		url:     t.remote.URL,
		token:   token,
		asked:   now,
		expires: expires,
	}
}

// newStatus returns the status of r after a fetch that found head, or none in a
// repository with no commit, or ended with err.
func (f *fetcher) newStatus(r Remote, head git.Hash, err error) status.Status[any] {
	now := f.cfg.Now()
	s := status.Status[any]{
		Owner:       new(r.ResourceID()),
		Name:        r.URL,
		Time:        now,
		Variant:     status.VariantSuccess,
		Message:     "Fetched " + r.Branch,
		Description: "The Core has the newest commit of the branch.",
	}
	if err != nil {
		s.Variant = status.VariantError
		s.Message = "Failed to fetch " + r.Branch
		s.Description = describe(err)
		return s
	}
	if head == "" {
		s.Description = "The repository has no commit yet."
	}
	expires := f.expiry.expires
	if expires.IsZero() ||
		now < telem.NewTimeStamp(expires).Add(-expiryWarning) {
		return s
	}
	s.Variant = status.VariantWarning
	s.Message = "Access token expires soon"
	s.Description = "The GitLab token expires on " + expires.Format(dateLayout) +
		". Make a new one before then, and set it on the secret of the remote."
	return s
}

// describe says why a fetch failed and what to do now.
func describe(err error) string {
	return cmp.Or(fix(err), "The Core tries again on its own.") +
		" The error was: " + err.Error()
}

// describeCommit says why the fetch of one commit failed and what to do now.
func describeCommit(err error) string {
	next := cmp.Or(fix(err), "Try again later.")
	if errors.Is(err, host.ErrCommit) {
		next = "The host does not give this commit. Either it no longer has it, or it " +
			"gives only commits at the head of a branch. Push the commit to a branch " +
			"of its own, then try again."
	}
	return next + " The error was: " + err.Error()
}

// fix says what a person does about err, or "" when nothing is known.
func fix(err error) string {
	for _, c := range []struct {
		cause error
		fix   string
	}{
		{host.ErrCredential, "The host refused the credential. Check that it did not " +
			"expire, that the secret holds the right value, and that it may read the " +
			"repository."},
		{host.ErrRepository, "The host found no repository at this address. Check " +
			"the address, and that the credential may read the repository."},
		{host.ErrBranch, "The repository does not have this branch. Create it on the " +
			"host, or set another branch on the remote."},
		{host.ErrHostKey, "The host has another key than the one on the remote. If " +
			"the host got a new key, set that key on the remote. If not, do not " +
			"connect: another computer answers for the host."},
		{host.ErrRedirect, "The host sent the Core to another address. Set that " +
			"address on the remote."},
		{host.ErrCertificate, "The Core does not trust the certificate of the host. " +
			"If the host has a certificate authority of its own, set it as the " +
			"`server_trust` of the remote."},
		{host.ErrSilent, "The host does not answer. Check the network between the " +
			"Core and the host."},
		{pack.ErrTooLarge, "The repository is too large for the Core, now or in an " +
			"older commit. Use a repository that holds only configuration."},
		{host.ErrUnsupported, "Synnax can fetch from GitHub, GitLab, and Bitbucket " +
			"Cloud. This host needs a part of the Git protocol that the Core does not " +
			"speak yet, as Azure DevOps and AWS CodeCommit do."},
		{git.ErrMoved, "Other writes kept changing the branch during the fetch. The " +
			"Core tries again on its own."},
	} {
		if errors.Is(err, c.cause) {
			return c.fix
		}
	}
	return ""
}

// writeStatus writes next when it says something new and the Core still has r.
func (s *Service) writeStatus(
	ctx context.Context,
	r Remote,
	next status.Status[any],
) error {
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		exists, err := s.NewRetrieve().Where(MatchKeys(r.Key)).Exists(ctx, tx)
		if err != nil || !exists {
			return err
		}
		var prev status.Status[any]
		err = s.cfg.Status.NewRetrieve[any]().
			Where(status.MatchOwners[any](r.ResourceID())).
			Entry(&prev).
			Exec(ctx, tx)
		if err != nil && !errors.Is(err, query.ErrNotFound) {
			return err
		}
		if err == nil && next.Variant == prev.Variant && next.Name == prev.Name &&
			next.Message == prev.Message && next.Description == prev.Description {
			return nil
		}
		return s.cfg.Status.NewWriter(tx).Set(ctx, &next)
	})
}
