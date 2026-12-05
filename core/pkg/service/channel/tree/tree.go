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
	"cmp"
	"context"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	// Channel is the service of the channels in the tree.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Group is the service of the channel folders in the tree.
	//
	// [REQUIRED]
	Group *group.Service
	// RecordOf returns the record that the holder of a reference stands for, as
	// impact.ServiceConfig.RecordOf does.
	//
	// [REQUIRED]
	RecordOf func(holder gorp.Target) resource.ID
	// DB is the store that the text pass reads text from outside the write lock.
	//
	// [REQUIRED]
	DB *gorp.DB
	// TextHolders holds the records that name channels in Arc text, by type. A change
	// of channel paths edits their text.
	//
	// [REQUIRED]
	TextHolders map[resource.Type]TextHolder
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Group = override.Nil(c.Group, other.Group)
	c.RecordOf = override.Nil(c.RecordOf, other.RecordOf)
	c.DB = override.Nil(c.DB, other.DB)
	c.TextHolders = override.Nil(c.TextHolders, other.TextHolders)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New("channel.tree")
	v.NotNil("channel", c.Channel)
	v.NotNil("group", c.Group)
	v.NotNil("record_of", c.RecordOf)
	v.NotNil("db", c.DB)
	v.NotNil("text_holders", c.TextHolders)
	return v.Error()
}

// Service makes the edits of the channel tree.
type Service struct {
	cfg ServiceConfig
	// index holds the reference texts of the text of each holder record.
	index *textIndex
}

// These name the changes of the tree in their tokens, as their API arms do.
const (
	deleteChange      = "delete_groups"
	ungroupChange     = "ungroup_groups"
	moveChange        = "move_channels"
	renameChange      = "rename_channel"
	renameGroupChange = "rename_group"
	moveGroupsChange  = "move_groups"
)

// OpenService opens a Service with the provided configurations. It indexes the text of
// every holder record, so that a plan with no prepared pass lexes under the write lock
// only the records written since.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg, index: newTextIndex()}
	if err = s.Refresh(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// PlanDelete returns the plan of the delete of the channel folders groups, as seen by
// snap, and the token that ApplyDelete checks. Each tombstone in the folders is an
// entry with the effect delete and its path, and offers no choice. An entry whose
// record or path visible hides counts in Plan.Hidden. A group that is not a channel
// folder fails with a validation error.
func (s *Service) PlanDelete(
	ctx context.Context,
	snap gorp.Snapshot,
	groups []group.Key,
	visible func(resource.ID) bool,
) (impact.Plan, error) {
	p, folders, err := s.planDelete(ctx, snap, groups, visible)
	if err != nil {
		return impact.Plan{}, err
	}
	p.Token = impact.Token(deleteChange, folders, p)
	return p, nil
}

// ApplyDelete deletes the channel folders groups and their tombstones in tx. It plans
// the delete in tx, as PlanDelete does, and fails with an impact.PlanChangedError
// before any write when token names another plan. An empty token skips the check, and
// the plan it returns then holds no entries. A folder that still holds a channel or a
// folder that groups does not name fails, as group.Writer.Delete does.
func (s *Service) ApplyDelete(
	ctx context.Context,
	tx gorp.Tx,
	groups []group.Key,
	token string,
	visible func(resource.ID) bool,
) (impact.Plan, error) {
	p, folders, err := s.planDelete(ctx, tx, groups, visible)
	if err != nil {
		return impact.Plan{}, err
	}
	if token != "" {
		if t := impact.Token(deleteChange, folders, p); t != token {
			p.Token = t
			return impact.Plan{}, impact.PlanChangedError{Plan: p}
		}
		p.Token = token
	}
	if err = s.cfg.Group.NewWriter(tx).Delete(ctx, groups...); err != nil {
		return impact.Plan{}, err
	}
	if token == "" {
		return impact.Plan{Records: folders}, nil
	}
	return p, nil
}

// DeleteEntries returns an entry with the effect delete for each tombstone that the
// delete of the channels removed replaces, with the effects that its plan returned.
// Each text-mode Arc and calculated channel whose text binds a removed channel at a
// path that Arc cannot read bare through a bare name gets an entry with the effect keep
// and the note bare_rebind, since that name can bind another channel at the next
// compile. The function bodies of a graph-mode Arc keep their names, as a change to a
// path keeps them. It is the impact.Deleter.Entries of channels.
func (s *Service) DeleteEntries(
	ctx context.Context,
	snap gorp.Snapshot,
	removed []resource.ID,
	effects gorp.DeleteEffects,
	visible func(resource.ID) bool,
) (shown, hidden []impact.Entry, err error) {
	keys, err := channel.KeysFromResourceIDs(removed)
	if err != nil {
		return nil, nil, err
	}
	replaced, err := s.cfg.Channel.Replaced(ctx, snap, keys, effects.Weak)
	if err != nil {
		return nil, nil, err
	}
	if shown, hidden, err = s.entries(
		ctx,
		snap,
		replaced,
		impact.EffectDelete,
		visible,
	); err != nil {
		return nil, nil, err
	}
	rebinds, err := s.rebinds(ctx, snap, keys, removed)
	if err != nil {
		return nil, nil, err
	}
	for _, id := range rebinds {
		e := impact.Entry{
			Record: id,
			Effect: impact.EffectKeep,
			Notes:  []impact.Note{impact.NoteBareRebind},
		}
		if visible != nil && !visible(id) {
			hidden = append(hidden, e)
		} else {
			shown = append(shown, e)
		}
	}
	slices.SortFunc(shown, impact.CompareEntries)
	return shown, hidden, nil
}

// planDelete returns the plan of the delete of groups with no token, and the IDs of the
// folders.
func (s *Service) planDelete(
	ctx context.Context,
	snap gorp.Snapshot,
	groups []group.Key,
	visible func(resource.ID) bool,
) (impact.Plan, []resource.ID, error) {
	_, ids, err := s.channelFolders(ctx, snap, groups)
	if err != nil {
		return impact.Plan{}, nil, err
	}
	tombstones, err := s.cfg.Channel.Tombstones(ctx, snap, groups...)
	if err != nil {
		return impact.Plan{}, nil, err
	}
	shown, hidden, err := s.entries(ctx, snap, tombstones, impact.EffectDelete, visible)
	if err != nil {
		return impact.Plan{}, nil, err
	}
	p := impact.Seen(impact.Plan{Entries: shown}, ids, visible)
	p.Hidden.Delete += uint32(len(hidden))
	return p, ids, nil
}

// channelFolders returns the folders groups and their IDs, as snap sees them. A group
// that is not a channel folder fails with a validation error.
func (s *Service) channelFolders(
	ctx context.Context,
	snap gorp.Snapshot,
	groups []group.Key,
) ([]group.Group, []resource.ID, error) {
	var folders []group.Group
	if err := s.cfg.Group.NewRetrieve().
		Where(group.MatchKeys(groups...)).
		Entries(&folders).
		Exec(ctx, snap); err != nil {
		return nil, nil, err
	}
	ids := make([]resource.ID, len(folders))
	for i, f := range folders {
		if f.Scope != resource.TypeChannel {
			return nil, nil, errors.Wrapf(
				validate.ErrValidation,
				"%s is not a channel folder",
				f.ResourceID(),
			)
		}
		ids[i] = f.ResourceID()
	}
	return folders, ids, nil
}

// entries returns an entry with effect and its path for each tombstone of tombstones,
// sorted by record. hidden holds the entries of the tombstones whose paths hold a
// folder that visible hides, and shown the rest.
func (s *Service) entries(
	ctx context.Context,
	snap gorp.Snapshot,
	tombstones []channel.Tombstone,
	effect impact.Effect,
	visible func(resource.ID) bool,
) (shown, hidden []impact.Entry, err error) {
	if len(tombstones) == 0 {
		return nil, nil, nil
	}
	paths, unseen, err := s.paths(ctx, snap, tombstones, visible)
	if err != nil {
		return nil, nil, err
	}
	shown = make([]impact.Entry, 0, len(tombstones))
	for i, t := range tombstones {
		e := impact.Entry{
			Record: channel.ResourceID(t.Key),
			Effect: effect,
			Path:   &paths[i],
		}
		if unseen != nil && unseen[i] {
			hidden = append(hidden, e)
		} else {
			shown = append(shown, e)
		}
	}
	slices.SortFunc(shown, func(a, b impact.Entry) int {
		return cmp.Compare(a.Record.Key, b.Record.Key)
	})
	return shown, hidden, nil
}

// paths returns the path of each tombstone of tombstones: the names of its folders from
// the top, then its own name, joined by dots. A path stops where group.Paths stops.
// unseen[i] is true when visible hides a folder on the path of tombstones[i], and
// unseen is nil when it hides none.
func (s *Service) paths(
	ctx context.Context,
	snap gorp.Snapshot,
	tombstones []channel.Tombstone,
	visible func(resource.ID) bool,
) (paths []string, unseen []bool, err error) {
	keys := make(set.Set[group.Key])
	for _, t := range tombstones {
		if t.Group != nil {
			keys.Add(*t.Group)
		}
	}
	folders, err := group.Paths(ctx, snap, keys.Slice()...)
	if err != nil {
		return nil, nil, err
	}
	held := make([]channel.Path, len(tombstones))
	for i, t := range tombstones {
		held[i].Name = t.Name
		if t.Group == nil {
			continue
		}
		held[i].Folders = folders[*t.Group]
		if visible == nil {
			continue
		}
		for _, f := range held[i].Folders {
			if !visible(f.ResourceID()) {
				if unseen == nil {
					unseen = make([]bool, len(tombstones))
				}
				unseen[i] = true
				break
			}
		}
	}
	return channel.PathTexts(held), unseen, nil
}
