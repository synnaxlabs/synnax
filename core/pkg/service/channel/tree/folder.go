// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tree

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"golang.org/x/text/unicode/norm"
)

// DispatchGroup applies acts to the channel folder with key in tx, as
// group.Writer.Apply does, with dispatchKey on their broadcast. When the actions change
// the folder's path, it edits the text that names a path below the folder, as an apply
// of the rename or move with no picks does. pass is what PrepareDispatchGroup prepared,
// or nil. A group that is not a channel folder fails with a validation error.
func (s *Service) DispatchGroup(
	ctx context.Context,
	tx gorp.Tx,
	dispatchKey string,
	key group.Key,
	pass *TextPass,
	acts ...group.Action,
) error {
	c, err := s.dispatchPaths(ctx, tx, key, acts)
	if err != nil {
		return err
	}
	_, t, err := s.mergeTexts(ctx, tx, c, pass, nil, nil)
	if err != nil {
		return err
	}
	if err = s.cfg.Group.NewWriter(tx).
		WithDispatchKey(dispatchKey).
		Apply(ctx, key, acts...); err != nil {
		return err
	}
	return t.apply(ctx, tx, s.cfg.TextHolders)
}

// PrepareDispatchGroup prepares the text part of DispatchGroup's apply of acts to the
// channel folder key, outside the write lock. It returns nil for a group that does not
// exist or is not a channel folder, which DispatchGroup's caller then refuses or writes
// another way.
func (s *Service) PrepareDispatchGroup(
	ctx context.Context,
	key group.Key,
	acts ...group.Action,
) (*TextPass, error) {
	var g group.Group
	err := s.cfg.Group.NewRetrieve().
		Where(group.MatchKeys(key)).
		Entry(&g).
		Exec(ctx, s.cfg.DB)
	if errors.Is(err, query.ErrNotFound) ||
		(err == nil && g.Scope != resource.TypeChannel) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.prepare(ctx, func(snap gorp.Snapshot) (change, error) {
		return s.dispatchPaths(ctx, snap, key, acts)
	})
}

// dispatchPaths returns the change of the apply of acts to the channel folder key, as
// snap sees it. A group that is not a channel folder fails with a validation error.
func (s *Service) dispatchPaths(
	ctx context.Context,
	snap gorp.Snapshot,
	key group.Key,
	acts []group.Action,
) (change, error) {
	folders, _, err := s.channelFolders(ctx, snap, []group.Key{key})
	if err != nil {
		return change{}, err
	}
	next, err := group.Reduce(folders[0], acts...)
	if err != nil {
		return change{}, err
	}
	dir, err := parentPath(ctx, snap, next.Parent)
	if err != nil {
		return change{}, err
	}
	return s.folderPaths(
		ctx,
		snap,
		map[group.Key]string{key: join(dir, norm.NFC.String(next.Name))},
		nil,
	)
}

// parentPath returns the dotted path of the folder that parent names, or "" when parent
// names no folder.
func parentPath(
	ctx context.Context,
	snap gorp.Snapshot,
	parent *resource.ID,
) (string, error) {
	if parent == nil || parent.Type != resource.TypeGroup {
		return "", nil
	}
	k, err := group.KeyFromResourceID(*parent)
	if err != nil {
		return "", err
	}
	return folderPath(ctx, snap, &k)
}
