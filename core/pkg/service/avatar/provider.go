// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package avatar

import (
	"bytes"
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth/oidc"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/types"
	"go.uber.org/zap"
)

// maxQueued is how many pictures can wait for Run to copy them.
const maxQueued = 64

// download is a picture that Run copies.
type download struct {
	link    oidc.Link
	account oidc.Account
}

// newLinkReference returns the reference from a provider's picture to the link that
// brought it, so the picture is deleted with the link.
func newLinkReference() *gorp.KeyReference[Key, *Avatar, oidc.LinkKey] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, *Avatar, oidc.LinkKey]{
		Name:     "link",
		Table:    types.Name[oidc.Link](),
		OnDelete: gorp.Cascade,
		Kind:     gorp.Use,
		Targets: func(a *Avatar) []oidc.LinkKey {
			if v, ok := a.Variant.(ProviderAvatar); ok {
				return []oidc.LinkKey{v.Link}
			}
			return nil
		},
	})
}

// CopyPicture queues the picture of account for Run to give to the user of link. It
// returns at once, so a login never waits for a picture. When the queue is full it
// drops the picture, and the next login of the user tries again.
func (s *Service) CopyPicture(link oidc.Link, account oidc.Account) {
	select {
	case s.downloads <- download{link: link, account: account}:
	default:
		s.cfg.L.Warn(
			"too many provider pictures to copy, dropped one",
			zap.Stringer("user", link.User),
		)
	}
}

// Run copies the queued provider pictures, one at a time, until ctx ends. A second Run,
// or a Run after Close, returns an error.
func (s *Service) Run(ctx context.Context) error {
	if err := s.guard.Begin(); err != nil {
		return err
	}
	defer s.guard.End()
	for {
		select {
		case <-ctx.Done():
			return nil
		case d := <-s.downloads:
			if err := s.copy(ctx, d); err != nil && ctx.Err() == nil {
				s.cfg.L.Warn(
					"failed to copy a provider picture",
					zap.Stringer("user", d.link.User),
					zap.String("provider", d.account.Provider),
					zap.Error(err),
				)
			}
		}
	}
}

// copy gives the user of d the picture that its account has at the provider. It keeps
// the choice of a user who uploaded or removed a picture.
func (s *Service) copy(ctx context.Context, d download) error {
	if _, chosen, err := s.current(ctx, s.cfg.DB, d.link); err != nil || chosen {
		return err
	}
	data, err := d.account.DownloadPicture(ctx)
	missing := errors.Is(err, oidc.ErrNoPicture)
	if err != nil && !missing {
		return err
	}
	var img Image
	if !missing {
		if img, err = s.Prepare(ctx, data); err != nil {
			return err
		}
	}
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		// The user can choose a picture during the download.
		held, chosen, err := s.current(ctx, tx, d.link)
		if err != nil || chosen {
			return err
		}
		w := s.NewWriter(tx)
		subject := user.ResourceID(d.link.User)
		if missing {
			if held == nil || held.Link != d.link.Key {
				return nil
			}
			return w.Reset(ctx, subject)
		}
		if held != nil && held.Link == d.link.Key && bytes.Equal(held.Image, img.data) {
			return nil
		}
		return w.put(ctx, subject, func(b Base) AvatarVariant {
			return ProviderAvatar{Base: b, Image: img.data, Link: d.link.Key}
		})
	})
}

// current returns the provider's picture that the user of link holds, or nil when it
// holds none. chosen is true when the user uploaded or removed a picture.
func (s *Service) current(
	ctx context.Context,
	tx gorp.Tx,
	link oidc.Link,
) (held *ProviderAvatar, chosen bool, err error) {
	var a Avatar
	err = s.NewRetrieve().
		Where(MatchSubjects(user.ResourceID(link.User))).
		Entry(&a).
		Exec(ctx, tx)
	if errors.Is(err, query.ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if v, ok := a.Variant.(ProviderAvatar); ok {
		return &v, false, nil
	}
	return nil, true, nil
}
