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
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// Writer sets and removes avatars in one transaction. It makes no access check: the
// caller authorizes the change.
type Writer struct {
	svc *Service
	tx  gorp.Tx
}

// Set stores img as the picture of subject, replacing any avatar it holds. The
// transaction fails to commit when subject does not exist.
func (w Writer) Set(ctx context.Context, subject resource.ID, img Image) error {
	return w.put(ctx, subject, func(b Base) AvatarVariant {
		return UploadedAvatar{Base: b, Image: img.data}
	})
}

// Remove records that subject wants no picture, replacing any avatar it holds. The
// transaction fails to commit when subject does not exist.
func (w Writer) Remove(ctx context.Context, subject resource.ID) error {
	return w.put(ctx, subject, func(b Base) AvatarVariant {
		return RemovedAvatar{Base: b}
	})
}

// Reset deletes the avatar of subject, which can hold none. The next login of subject
// through a provider then copies the provider's picture.
func (w Writer) Reset(ctx context.Context, subject resource.ID) error {
	return w.svc.table.NewDelete().
		Where(MatchSubjects(subject)(w.svc.NewRetrieve())).
		Exec(ctx, w.tx)
}

// put stores the variant that build makes as the one avatar of subject. An avatar that
// it replaces keeps its key.
func (w Writer) put(
	ctx context.Context,
	subject resource.ID,
	build func(Base) AvatarVariant,
) error {
	var current Avatar
	err := w.svc.NewRetrieve().
		Where(MatchSubjects(subject)).
		Entry(&current).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		return w.svc.table.NewCreate().Entry(&Avatar{
			Variant: build(Base{Key: uuid.New(), Subject: subject}),
		}).Exec(ctx, w.tx)
	}
	if err != nil {
		return err
	}
	return w.svc.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Avatar](current.Base().Key)).
		Change(func(_ gorp.Context, a *Avatar) *Avatar {
			a.Variant = build(a.Base())
			return a
		}).
		Exec(ctx, w.tx)
}
