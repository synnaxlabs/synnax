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
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// folderEdit is a rename or a move of channel folders.
type folderEdit struct {
	// kind names the edit in its token, as its API arm does.
	kind string
	// groups are the folders that the edit changes.
	groups []group.Key
	// parent is the folder that a move puts groups in, or nil for none.
	parent *group.Key
	// values are what the edit holds beyond its records, for its token.
	values []string
}

// renameEdit returns the rename of the folder key to name.
func renameEdit(key group.Key, name string) folderEdit {
	return folderEdit{
		kind:   renameGroupChange,
		groups: []group.Key{key},
		values: []string{name},
	}
}

// moveEdit returns the move of groups into parent, or to the top for nil. Its token
// holds the parent apart from the groups, so a move of a folder into a folder and a
// move of both to the top differ.
func moveEdit(groups []group.Key, parent *group.Key) folderEdit {
	var to string
	if parent != nil {
		to = parent.String()
	}
	return folderEdit{
		kind:   moveGroupsChange,
		groups: groups,
		parent: parent,
		values: []string{to},
	}
}

// PlanRenameGroup returns the plan of the rename of the channel folder key to name, as
// seen by snap, with the picks of opts, and the token that ApplyRenameGroup checks. The
// token holds name, so the plan of one name does not apply another. A rename changes no
// stored path, so the plan lists no entries, and a pick reaches none. A pick that is
// not a choice, or a group that is not a channel folder, fails with a validation error.
func (s *Service) PlanRenameGroup(
	ctx context.Context,
	snap gorp.Snapshot,
	key group.Key,
	name string,
	opts impact.PlanOptions,
) (impact.Plan, error) {
	if _, err := impact.NewPicks(opts); err != nil {
		return impact.Plan{}, err
	}
	return s.planEdit(ctx, snap, renameEdit(key, name), opts.Visible)
}

// ApplyRenameGroup renames the channel folder key to name in tx, as PlanRenameGroup
// plans. It plans the rename in tx, as PlanRenameGroup does, and fails with an
// impact.PlanChangedError before any write when opts.Token names another plan. An empty
// token skips the check, and the plan it returns then holds only the records. A name
// that a sibling holds or that the folder name rule refuses fails, as
// group.Writer.Rename does.
func (s *Service) ApplyRenameGroup(
	ctx context.Context,
	tx gorp.Tx,
	key group.Key,
	name string,
	opts impact.ApplyOptions,
) (impact.Plan, error) {
	p, err := s.checkEdit(ctx, tx, renameEdit(key, name), opts)
	if err != nil {
		return impact.Plan{}, err
	}
	if err = s.cfg.Group.NewWriter(tx).Rename(ctx, key, name); err != nil {
		return impact.Plan{}, err
	}
	return p, nil
}

// PlanMoveGroups returns the plan of the move of the channel folders groups into the
// channel folder parent, or to the top for nil, as seen by snap, with the picks of
// opts, and the token that ApplyMoveGroups checks. A move changes no stored path, so
// the plan lists no entries, and a pick reaches none. A pick that is not a choice, or a
// group or parent that is not a channel folder, fails with a validation error.
func (s *Service) PlanMoveGroups(
	ctx context.Context,
	snap gorp.Snapshot,
	groups []group.Key,
	parent *group.Key,
	opts impact.PlanOptions,
) (impact.Plan, error) {
	if _, err := impact.NewPicks(opts); err != nil {
		return impact.Plan{}, err
	}
	return s.planEdit(ctx, snap, moveEdit(groups, parent), opts.Visible)
}

// ApplyMoveGroups moves the channel folders groups into the channel folder parent in
// tx, or to the top for nil, as PlanMoveGroups plans. It plans the move in tx, as
// PlanMoveGroups does, and fails with an impact.PlanChangedError before any write when
// opts.Token names another plan. An empty token skips the check, and the plan it
// returns then holds only the records. A move into a folder's own subtree, or onto a
// name that a sibling holds, fails, as group.Writer.SetParent does.
func (s *Service) ApplyMoveGroups(
	ctx context.Context,
	tx gorp.Tx,
	groups []group.Key,
	parent *group.Key,
	opts impact.ApplyOptions,
) (impact.Plan, error) {
	p, err := s.checkEdit(ctx, tx, moveEdit(groups, parent), opts)
	if err != nil {
		return impact.Plan{}, err
	}
	var to *resource.ID
	if parent != nil {
		to = new(group.ResourceID(*parent))
	}
	if err = s.cfg.Group.NewWriter(tx).SetParent(ctx, to, groups...); err != nil {
		return impact.Plan{}, err
	}
	return p, nil
}

// DispatchGroup applies acts to the channel folder with key in tx, as
// group.Writer.Apply does, with dispatchKey on their broadcast. A group that is not a
// channel folder fails with a validation error.
func (s *Service) DispatchGroup(
	ctx context.Context,
	tx gorp.Tx,
	dispatchKey string,
	key group.Key,
	acts ...group.Action,
) error {
	if _, _, err := s.channelFolders(ctx, tx, []group.Key{key}); err != nil {
		return err
	}
	return s.cfg.Group.NewWriter(tx).
		WithDispatchKey(dispatchKey).
		Apply(ctx, key, acts...)
}

// planEdit returns the plan of e as snap sees it, with its token. Its records are the
// folders of e and the parent of a move. A group or parent that is not a channel folder
// fails with a validation error.
func (s *Service) planEdit(
	ctx context.Context,
	snap gorp.Snapshot,
	e folderEdit,
	visible func(resource.ID) bool,
) (impact.Plan, error) {
	_, records, err := s.channelFolders(ctx, snap, e.groups)
	if err != nil {
		return impact.Plan{}, err
	}
	if e.parent != nil {
		var parent []resource.ID
		_, parent, err = s.channelFolders(ctx, snap, []group.Key{*e.parent})
		if err != nil {
			return impact.Plan{}, err
		}
		records = append(records, parent...)
	}
	p := impact.Seen(impact.Plan{}, records, visible)
	p.Token = impact.Token(e.kind, p.Records, p, e.values...)
	return p, nil
}

// checkEdit plans e in tx with the picks of opts, as planEdit does, and returns the
// plan that applying e returns. It fails before any write: a pick that is not a choice
// with a validation error, and a token that names another plan with an
// impact.PlanChangedError.
func (s *Service) checkEdit(
	ctx context.Context,
	tx gorp.Tx,
	e folderEdit,
	opts impact.ApplyOptions,
) (impact.Plan, error) {
	if _, err := impact.NewPicks(impact.PlanOptions{
		Picks:   opts.Picks,
		Hidden:  opts.Hidden,
		Visible: opts.Visible,
	}); err != nil {
		return impact.Plan{}, err
	}
	p, err := s.planEdit(ctx, tx, e, opts.Visible)
	if err != nil {
		return impact.Plan{}, err
	}
	if opts.Token == "" {
		return impact.Plan{Records: p.Records}, nil
	}
	if p.Token != opts.Token {
		return impact.Plan{}, impact.PlanChangedError{Plan: p}
	}
	return p, nil
}
