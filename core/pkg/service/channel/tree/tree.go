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

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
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
	// Retention is the service of the retention rules, which go with their folders.
	//
	// [REQUIRED]
	Retention *retention.Service
	// Replication is the service of the replication rules, which go with their folders.
	//
	// [REQUIRED]
	Replication *replication.Service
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
	c.Retention = override.Nil(c.Retention, other.Retention)
	c.Replication = override.Nil(c.Replication, other.Replication)
	c.RecordOf = override.Nil(c.RecordOf, other.RecordOf)
	c.DB = override.Nil(c.DB, other.DB)
	c.TextHolders = override.Nil(c.TextHolders, other.TextHolders)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("channel", c.Channel)
	v.NotNil("group", c.Group)
	v.NotNil("retention", c.Retention)
	v.NotNil("replication", c.Replication)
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
	moveToTierChange  = "move_to_tier"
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
// entry with the effect delete and its path, and offers no choice. The retention and
// replication rules of each folder are entries with the effect delete. A group that is
// not a channel folder fails with a validation error.
func (s *Service) PlanDelete(
	ctx context.Context,
	snap gorp.Snapshot,
	groups []group.Key,
) (impact.Plan, error) {
	p, err := s.planDelete(ctx, snap, groups)
	if err != nil {
		return impact.Plan{}, err
	}
	if p.Token, err = s.token(ctx, snap, deleteChange, p); err != nil {
		return impact.Plan{}, err
	}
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
) (impact.Plan, error) {
	p, err := s.planDelete(ctx, tx, groups)
	if err != nil {
		return impact.Plan{}, err
	}
	if p, err = s.check(ctx, tx, deleteChange, p, token); err != nil {
		return impact.Plan{}, err
	}
	if err = s.cfg.Group.NewWriter(tx).Delete(ctx, groups...); err != nil {
		return impact.Plan{}, err
	}
	if token == "" {
		return impact.Plan{Records: p.Records}, nil
	}
	return p, nil
}

// DeleteEntries returns an entry with the effect delete for each tombstone that the
// delete of the channels removed replaces, with the effects that its plan returned.
// Each Arc and calculation that keeps a removed channel in a folder, and whose text
// still uses its bare name, gets an entry with the effect keep and the note
// bare_rebind, since that name can bind another channel once the channel is gone. It is
// the impact.Deleter.Entries of channels.
func (s *Service) DeleteEntries(
	ctx context.Context,
	snap gorp.Snapshot,
	removed []resource.ID,
	effects gorp.DeleteEffects,
) ([]impact.Entry, error) {
	keys, err := channel.KeysFromResourceIDs(removed)
	if err != nil {
		return nil, err
	}
	var deleted []channel.Channel
	if err = s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&deleted).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	replaced, err := s.cfg.Channel.Replaced(ctx, snap, deleted, effects.Weak)
	if err != nil {
		return nil, err
	}
	entries, err := s.entries(ctx, snap, replaced, impact.EffectDelete)
	if err != nil {
		return nil, err
	}
	rebinds, err := s.deleteRebinds(ctx, snap, deleted, effects.Weak)
	if err != nil {
		return nil, err
	}
	for _, id := range rebinds {
		entries = append(entries, impact.Entry{
			Record: id,
			Effect: impact.EffectKeep,
			Notes:  []impact.Note{impact.NoteBareRebind},
		})
	}
	slices.SortFunc(entries, impact.CompareEntries)
	return entries, nil
}

// TombstoneEntries returns an entry with the effect delete and its path for the
// tombstone of each deleted channel of keys. A key with no tombstone fails with
// query.ErrNotFound.
func (s *Service) TombstoneEntries(
	ctx context.Context,
	snap gorp.Snapshot,
	keys ...channel.Key,
) ([]impact.Entry, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	tombstones, err := s.cfg.Channel.TombstonesOf(ctx, snap, keys...)
	if err != nil {
		return nil, err
	}
	return s.entries(ctx, snap, tombstones, impact.EffectDelete)
}

// planDelete returns the plan of the delete of groups with no token. Its records are
// the folders.
func (s *Service) planDelete(
	ctx context.Context,
	snap gorp.Snapshot,
	groups []group.Key,
) (impact.Plan, error) {
	_, ids, err := s.channelFolders(ctx, snap, groups)
	if err != nil {
		return impact.Plan{}, err
	}
	tombstones, err := s.cfg.Channel.Tombstones(ctx, snap, groups...)
	if err != nil {
		return impact.Plan{}, err
	}
	entries, err := s.entries(ctx, snap, tombstones, impact.EffectDelete)
	if err != nil {
		return impact.Plan{}, err
	}
	rules, err := s.folderRules(ctx, snap, ids)
	if err != nil {
		return impact.Plan{}, err
	}
	entries = append(entries, rules...)
	slices.SortFunc(entries, impact.CompareEntries)
	return impact.Plan{Records: ids, Entries: entries}, nil
}

// folderRules returns an entry with the effect delete for each retention and
// replication rule whose target is one of folders.
func (s *Service) folderRules(
	ctx context.Context,
	snap gorp.Snapshot,
	folders []resource.ID,
) ([]impact.Entry, error) {
	var rules []retention.Rule
	if err := s.cfg.Retention.NewRetrieve().
		Where(retention.MatchTargets(folders...)).
		Entries(&rules).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	var copies []replication.Rule
	if err := s.cfg.Replication.NewRetrieve().
		Where(replication.MatchTargets(folders...)).
		Entries(&copies).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	entries := make([]impact.Entry, 0, len(rules)+len(copies))
	for _, r := range rules {
		entries = append(entries, impact.Entry{
			Record: retention.ResourceID(r.Key), Effect: impact.EffectDelete,
		})
	}
	for _, r := range copies {
		entries = append(entries, impact.Entry{
			Record: replication.ResourceID(r.Key), Effect: impact.EffectDelete,
		})
	}
	return entries, nil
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
// sorted by record.
func (s *Service) entries(
	ctx context.Context,
	snap gorp.Snapshot,
	tombstones []channel.Tombstone,
	effect impact.Effect,
) ([]impact.Entry, error) {
	if len(tombstones) == 0 {
		return nil, nil
	}
	paths, err := tombstonePaths(ctx, snap, tombstones)
	if err != nil {
		return nil, err
	}
	texts := channel.PathTexts(paths)
	entries := make([]impact.Entry, len(tombstones))
	for i, t := range tombstones {
		entries[i] = impact.Entry{
			Record: channel.ResourceID(t.Key),
			Effect: effect,
			Path:   &texts[i],
		}
	}
	slices.SortFunc(entries, func(a, b impact.Entry) int {
		return cmp.Compare(a.Record.Key, b.Record.Key)
	})
	return entries, nil
}

// tombstonePaths returns the path of each tombstone of tombstones. A path stops where
// group.Paths stops.
func tombstonePaths(
	ctx context.Context,
	snap gorp.Snapshot,
	tombstones []channel.Tombstone,
) ([]channel.Path, error) {
	return channel.Paths(ctx, snap, lo.Map(
		tombstones,
		func(t channel.Tombstone, _ int) channel.Channel {
			return channel.Channel{Name: t.Name, Group: t.Group, Project: t.Project}
		},
	))
}

// token returns impact.Token of p, the plan of a change of kind, with values and the
// current place of each record of p, as snap sees them.
func (s *Service) token(
	ctx context.Context,
	snap gorp.Snapshot,
	kind string,
	p impact.Plan,
	values ...string,
) (string, error) {
	places, err := s.recordPlaces(ctx, snap, p.Records)
	if err != nil {
		return "", err
	}
	return impact.Token(kind, p.Records, p, slices.Concat(values, places)...), nil
}

// check returns p when token is empty. Otherwise it sets the token of p to its token as
// tx sees it, as token does, and fails with an impact.PlanChangedError that holds p
// when token names another plan.
func (s *Service) check(
	ctx context.Context,
	tx gorp.Tx,
	kind string,
	p impact.Plan,
	token string,
	values ...string,
) (impact.Plan, error) {
	if token == "" {
		return p, nil
	}
	var err error
	if p.Token, err = s.token(ctx, tx, kind, p, values...); err != nil {
		return impact.Plan{}, err
	}
	if p.Token != token {
		return impact.Plan{}, impact.PlanChangedError{Plan: p}
	}
	return p, nil
}

// recordPlaces returns the current project and path of each of records, each a channel
// or a channel folder, as snap sees them, in the order of impact.SortedRecords. A
// record of Global has the zero project.
func (s *Service) recordPlaces(
	ctx context.Context,
	snap gorp.Snapshot,
	records []resource.ID,
) ([]string, error) {
	var (
		sorted              = impact.SortedRecords(records)
		paths               = make([]channel.Path, len(sorted))
		keys                []channel.Key
		folders             []group.Key
		channelAt, folderAt []int
	)
	for i, r := range sorted {
		if r.Type == resource.TypeChannel {
			k, err := channel.ParseKey(r.Key)
			if err != nil {
				return nil, err
			}
			keys, channelAt = append(keys, k), append(channelAt, i)
			continue
		}
		k, err := group.KeyFromResourceID(r)
		if err != nil {
			return nil, err
		}
		folders, folderAt = append(folders, k), append(folderAt, i)
	}
	byKey, err := s.retrieve(ctx, snap, keys)
	if err != nil {
		return nil, err
	}
	channels := make([]channel.Channel, len(keys))
	for i, k := range keys {
		channels[i] = byKey[k]
	}
	held, err := channel.Paths(ctx, snap, channels)
	if err != nil {
		return nil, err
	}
	for i, p := range held {
		paths[channelAt[i]] = p
	}
	above, err := group.Paths(ctx, snap, folders...)
	if err != nil {
		return nil, err
	}
	for i, k := range folders {
		p := above[k]
		last := len(p) - 1
		paths[folderAt[i]] = channel.Path{
			Project: p.Project(),
			Folders: p[:last],
			Name:    p[last].Name,
		}
	}
	places := make([]string, 0, 2*len(paths))
	for i, text := range channel.PathTexts(paths) {
		places = append(places, paths[i].Project.String(), text)
	}
	return places, nil
}

// retrieve returns the channels with keys by key, as snap sees them.
func (s *Service) retrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []channel.Key,
) (map[channel.Key]channel.Channel, error) {
	var channels []channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	byKey := make(map[channel.Key]channel.Channel, len(channels))
	for _, c := range channels {
		byKey[c.Key()] = c
	}
	return byKey, nil
}
