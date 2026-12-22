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
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"golang.org/x/text/unicode/norm"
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
// token holds name, so the plan of one name does not apply another. Each Arc and
// calculation whose text names a path below the folder is an entry with the effect
// update_text, and offers no choice. A record whose text does not parse, or holds a raw
// format string that cannot hold the new path, carries a note. A pick that names an
// entry or that is not a choice, or a group that is not a channel folder, fails with a
// validation error. A name that ApplyRenameGroup would refuse fails as
// group.Service.CheckRename does, so a name whose holder opts.Allowed refuses fails
// only at the apply. pass is what PrepareRenameGroup prepared, or nil.
func (s *Service) PlanRenameGroup(
	ctx context.Context,
	snap gorp.Snapshot,
	key group.Key,
	name string,
	pass *TextPass,
	opts impact.PlanOptions,
) (impact.Plan, error) {
	e := renameEdit(key, name)
	p, _, err := s.planEdit(ctx, snap, e, pass, opts)
	if err != nil {
		return impact.Plan{}, err
	}
	if err = s.cfg.Group.CheckRename(ctx, snap, key, name, opts.Allowed); err != nil {
		return impact.Plan{}, err
	}
	if p.Token, err = s.token(ctx, snap, e.kind, p, e.values...); err != nil {
		return impact.Plan{}, err
	}
	return p, nil
}

// ApplyRenameGroup renames the channel folder key to name in tx, and edits the text
// that names a path below it, as PlanRenameGroup plans. It plans the rename in tx, as
// PlanRenameGroup does, and fails with an impact.PlanChangedError before any write when
// opts.Token names another plan. An empty token skips the check, and the plan it
// returns then holds only the records. A name that a sibling holds or that the folder
// name rule refuses fails, as group.Writer.Rename does.
func (s *Service) ApplyRenameGroup(
	ctx context.Context,
	tx gorp.Tx,
	key group.Key,
	name string,
	pass *TextPass,
	opts impact.ApplyOptions,
) (impact.Plan, error) {
	p, t, err := s.checkEdit(ctx, tx, renameEdit(key, name), pass, opts)
	if err != nil {
		return impact.Plan{}, err
	}
	if err = s.cfg.Group.NewWriter(tx).Rename(ctx, key, name); err != nil {
		return impact.Plan{}, err
	}
	if err = t.apply(ctx, tx, s.cfg.TextHolders); err != nil {
		return impact.Plan{}, err
	}
	return p, nil
}

// PrepareRenameGroup prepares the text part of the plan of the rename of the channel
// folder key to name, outside the write lock, for PlanRenameGroup and ApplyRenameGroup.
func (s *Service) PrepareRenameGroup(
	ctx context.Context,
	key group.Key,
	name string,
) (*TextPass, error) {
	return s.prepareEdit(ctx, renameEdit(key, name))
}

// PlanMoveGroups returns the plan of the move of the channel folders groups into the
// channel folder parent, or to the top for nil, as seen by snap, with the picks of
// opts, and the token that ApplyMoveGroups checks. Each Arc and calculation whose text
// names a path below a moved folder is an entry, as PlanRenameGroup lists it. A pick
// that names an entry or that is not a choice, or a group or parent that is not a
// channel folder, fails with a validation error. A move onto a name that is taken fails
// as group.Service.CheckMove does, so a name whose holder opts.Allowed refuses fails
// only at the apply. pass is what PrepareMoveGroups prepared, or nil.
func (s *Service) PlanMoveGroups(
	ctx context.Context,
	snap gorp.Snapshot,
	groups []group.Key,
	parent *group.Key,
	pass *TextPass,
	opts impact.PlanOptions,
) (impact.Plan, error) {
	e := moveEdit(groups, parent)
	p, _, err := s.planEdit(ctx, snap, e, pass, opts)
	if err != nil {
		return impact.Plan{}, err
	}
	if err = s.cfg.Group.CheckMove(
		ctx, snap, groups, parent, opts.Allowed,
	); err != nil {
		return impact.Plan{}, err
	}
	if p.Token, err = s.token(ctx, snap, e.kind, p, e.values...); err != nil {
		return impact.Plan{}, err
	}
	return p, nil
}

// ApplyMoveGroups moves the channel folders groups into the channel folder parent in
// tx, or to the top for nil, and edits the text that names a path below them, as
// PlanMoveGroups plans. It plans the move in tx, as PlanMoveGroups does, and fails with
// an impact.PlanChangedError before any write when opts.Token names another plan. An
// empty token skips the check, and the plan it returns then holds only the records. A
// move into a folder's own subtree, or onto a name that a sibling holds, fails, as
// group.Writer.SetParent does.
func (s *Service) ApplyMoveGroups(
	ctx context.Context,
	tx gorp.Tx,
	groups []group.Key,
	parent *group.Key,
	pass *TextPass,
	opts impact.ApplyOptions,
) (impact.Plan, error) {
	p, t, err := s.checkEdit(ctx, tx, moveEdit(groups, parent), pass, opts)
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
	if err = t.apply(ctx, tx, s.cfg.TextHolders); err != nil {
		return impact.Plan{}, err
	}
	return p, nil
}

// PrepareMoveGroups prepares the text part of the plan of the move of the channel
// folders groups into parent, outside the write lock, for PlanMoveGroups and
// ApplyMoveGroups.
func (s *Service) PrepareMoveGroups(
	ctx context.Context,
	groups []group.Key,
	parent *group.Key,
) (*TextPass, error) {
	return s.prepareEdit(ctx, moveEdit(groups, parent))
}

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
	holders, err := s.checkTexts(ctx, tx, c, pass)
	if err != nil {
		return err
	}
	_, t, err := mergeTexts(nil, holders, nil)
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

// planEdit returns the plan of e as snap sees it with the picks of opts, with no token,
// and its text part, checked against pass. Its records are the folders of e and the
// parent of a move. A pick that names an entry or that is not a choice, or a group or
// parent that is not a channel folder, fails with a validation error.
func (s *Service) planEdit(
	ctx context.Context,
	snap gorp.Snapshot,
	e folderEdit,
	pass *TextPass,
	opts impact.PlanOptions,
) (impact.Plan, texting, error) {
	chosen, err := impact.NewPicks(opts)
	if err != nil {
		return impact.Plan{}, texting{}, err
	}
	folders, records, err := s.channelFolders(ctx, snap, e.groups)
	if err != nil {
		return impact.Plan{}, texting{}, err
	}
	if e.parent != nil {
		var parent []resource.ID
		_, parent, err = s.channelFolders(ctx, snap, []group.Key{*e.parent})
		if err != nil {
			return impact.Plan{}, texting{}, err
		}
		records = append(records, parent...)
	}
	c, err := s.editPaths(ctx, snap, e, folders)
	if err != nil {
		return impact.Plan{}, texting{}, err
	}
	holders, err := s.checkTexts(ctx, snap, c, pass)
	if err != nil {
		return impact.Plan{}, texting{}, err
	}
	entries, t, err := mergeTexts(nil, holders, &chosen)
	if err != nil {
		return impact.Plan{}, texting{}, err
	}
	return impact.Plan{Records: records, Entries: entries}, t, nil
}

// checkEdit plans e in tx with the picks of opts, as planEdit does, and returns the
// plan that applying e returns and its text part. With an empty token, the plan holds
// only the records. It fails before any write: a pick that planEdit refuses with a
// validation error, and a token that names another plan with an
// impact.PlanChangedError.
func (s *Service) checkEdit(
	ctx context.Context,
	tx gorp.Tx,
	e folderEdit,
	pass *TextPass,
	opts impact.ApplyOptions,
) (impact.Plan, texting, error) {
	p, t, err := s.planEdit(ctx, tx, e, pass, impact.PlanOptions{Picks: opts.Picks})
	if err != nil {
		return impact.Plan{}, texting{}, err
	}
	if opts.Token == "" {
		return impact.Plan{Records: p.Records}, t, nil
	}
	if p, err = s.check(ctx, tx, e.kind, p, opts.Token, e.values...); err != nil {
		return impact.Plan{}, texting{}, err
	}
	return p, t, nil
}

// prepareEdit prepares the text part of the plan of e, outside the write lock.
func (s *Service) prepareEdit(ctx context.Context, e folderEdit) (*TextPass, error) {
	return s.prepare(ctx, func(snap gorp.Snapshot) (change, error) {
		folders, _, err := s.channelFolders(ctx, snap, e.groups)
		if err != nil {
			return change{}, err
		}
		return s.editPaths(ctx, snap, e, folders)
	})
}

// editPaths returns the change of e to folders, as snap sees it.
func (s *Service) editPaths(
	ctx context.Context,
	snap gorp.Snapshot,
	e folderEdit,
	folders []group.Group,
) (change, error) {
	to := make(map[group.Key]string, len(folders))
	if e.kind == renameGroupChange {
		for _, f := range folders {
			dir, err := parentPath(ctx, snap, f.Parent)
			if err != nil {
				return change{}, err
			}
			to[f.Key] = join(dir, norm.NFC.String(e.values[0]))
		}
	} else {
		dir, err := folderPath(ctx, snap, e.parent)
		if err != nil {
			return change{}, err
		}
		for _, f := range folders {
			to[f.Key] = join(dir, f.Name)
		}
	}
	return s.folderPaths(ctx, snap, to, nil)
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
