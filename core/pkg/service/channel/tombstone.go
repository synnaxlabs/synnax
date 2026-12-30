// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"bytes"
	"cmp"
	"context"
	"maps"
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/types"
)

const (
	tombstoneTableName = "channel_tombstone"
	// tombstoneSpace keeps one tombstone per path apart from the names of live
	// channels, so a tombstone never blocks a create.
	tombstoneSpace = "channel.tombstone"
)

// MirrorTables returns the tables of the records that a channel change writes beside
// the channel: its tombstones, the pending drops of a delete, and the retired clock
// whose event marks a new channel takes. Pass them as bind.ServiceConfig.Mirrors.
func MirrorTables() []string {
	return []string{
		tombstoneTableName, types.Name[PendingDrop](), types.Name[RetiredClock](),
	}
}

// WithoutTombstones returns effects less those on tombstones, and the keys of those
// tombstones. A tombstone is no resource, so the plan of a delete lists it by the key
// of its channel.
func WithoutTombstones(
	effects []gorp.DeleteEffect,
) ([]gorp.DeleteEffect, []Key, error) {
	var (
		rest = make([]gorp.DeleteEffect, 0, len(effects))
		keys []Key
	)
	for _, e := range effects {
		if e.Holder.Table != tombstoneTableName {
			rest = append(rest, e)
			continue
		}
		k, err := ParseKey(e.Holder.Key)
		if err != nil {
			return nil, nil, err
		}
		keys = append(keys, k)
	}
	return rest, keys, nil
}

// tombstonePlace returns the place of the deleted channel of t.
func tombstonePlace(t Tombstone) group.Sibling {
	return placeOf(Channel{Name: t.Name, Group: t.Group, Project: t.Project})
}

type tombstones struct {
	table *gorp.Table[Key, *Tombstone]
	// places keeps one tombstone at each place. Two tiers can each keep one of a name,
	// so it is not an owned index.
	places *gorp.UniqueIndex[Key, *Tombstone, group.Sibling]
	groups *gorp.KeyReference[Key, *Tombstone, group.Key]
	// held is write, bound once so that a delete passes it with no allocation.
	held gorp.HeldFunc[Key, *Channel]
}

func openTombstones(
	ctx context.Context,
	db *gorp.DB,
	ins alamos.Instrumentation,
) (*tombstones, error) {
	t := &tombstones{
		places: gorp.NewUniqueIndex(
			"place",
			tombstoneSpace,
			func(t *Tombstone) (group.Sibling, bool) { return tombstonePlace(*t), true },
		),
		groups: gorp.NewKeyReference(
			gorp.KeyReferenceConfig[Key, *Tombstone, group.Key]{
				Name:     "group",
				Table:    "group",
				OnDelete: gorp.Cascade,
				Kind:     gorp.Place,
				Targets: func(t *Tombstone) []group.Key {
					if t.Group == nil {
						return nil
					}
					return []group.Key{*t.Group}
				},
			},
		),
	}
	projects := gorp.NewKeyReference(
		gorp.KeyReferenceConfig[Key, *Tombstone, uuid.UUID]{
			Name:     "project",
			Table:    "project",
			OnDelete: gorp.Cascade,
			Kind:     gorp.Place,
			Targets: func(t *Tombstone) []uuid.UUID {
				if t.Project == nil {
					return nil
				}
				return []uuid.UUID{*t.Project}
			},
		},
	)
	t.held = t.write
	table, err := gorp.OpenTable(ctx, gorp.TableConfig[Key, *Tombstone]{
		DB:              db,
		Name:            tombstoneTableName,
		Indexes:         []gorp.Index[Key, *Tombstone]{t.places},
		Instrumentation: ins,
		References:      []gorp.Reference[Key, *Tombstone]{t.groups, projects},
	})
	if err != nil {
		return nil, err
	}
	t.table = table
	return t, nil
}

// hasTombstone reports whether a tombstone holds place.
func (s *Service) hasTombstone(
	ctx context.Context,
	snap gorp.Snapshot,
	place group.Sibling,
) (bool, error) {
	return s.tombstones.table.NewRetrieve().
		Where(s.tombstones.places.Filter(place)).
		Exists(ctx, snap)
}

// DeleteTombstones deletes the tombstones of the channels deleted from groups.
func (w Writer) DeleteTombstones(ctx context.Context, groups ...group.Key) error {
	return w.svc.tombstones.table.NewDelete().
		Where(w.svc.tombstones.groups.Filter(groups...)).
		Exec(ctx, w.tx)
}

// write writes a tombstone of c, which a delete removes and a link holds. It replaces
// any tombstone that waits at the path of c.
func (t *tombstones) write(
	ctx context.Context,
	tx gorp.Tx,
	c *Channel,
	_ []gorp.Dependent,
) error {
	if err := t.table.NewDelete().
		Where(t.places.Filter(placeOf(*c))).
		Exec(ctx, tx); err != nil {
		return err
	}
	dead := Tombstone{
		Key:     c.Key(),
		Name:    c.Name,
		Group:   c.Group,
		Labeled: unitText(*c) != "",
	}
	if c.Group == nil {
		dead.Project = c.Project
	}
	return t.table.NewCreate().Entry(&dead).Exec(ctx, tx)
}

// Tombstones returns the tombstones of the channels deleted from groups, as seen by
// snap.
func (s *Service) Tombstones(
	ctx context.Context,
	snap gorp.Snapshot,
	groups ...group.Key,
) ([]Tombstone, error) {
	var out []Tombstone
	if err := gorp.BindValues(s.tombstones.table.NewRetrieve().
		Where(s.tombstones.groups.Filter(groups...)), &out).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return out, nil
}

// TombstonesOf returns the tombstones of the deleted channels with keys, as seen by
// snap. A key with no tombstone fails with query.ErrNotFound.
func (s *Service) TombstonesOf(
	ctx context.Context,
	snap gorp.Snapshot,
	keys ...Key,
) ([]Tombstone, error) {
	var out []Tombstone
	if err := gorp.BindValues(s.tombstones.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Tombstone](keys...)), &out).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return out, nil
}

// Replaced returns the tombstones that the delete of deleted replaces, as seen by snap:
// each waits at the path of a deleted channel that the delete keeps a tombstone of.
// weak holds the weak effects of the delete's plan.
func (s *Service) Replaced(
	ctx context.Context,
	snap gorp.Snapshot,
	deleted []Channel,
	weak []gorp.DeleteEffect,
) ([]Tombstone, error) {
	held := make(set.Set[Key], len(weak))
	for _, e := range weak {
		if e.Target.Table != tableName {
			continue
		}
		k, err := ParseKey(e.Target.Key)
		if err != nil {
			return nil, err
		}
		held.Add(k)
	}
	var places []group.Sibling
	for _, c := range deleted {
		if held.Contains(c.Key()) {
			places = append(places, placeOf(c))
		}
	}
	if len(places) == 0 {
		return nil, nil
	}
	var out []Tombstone
	if err := gorp.BindValues(s.tombstones.table.NewRetrieve().
		Where(s.tombstones.places.Filter(places...)), &out).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return out, nil
}

// MoveTombstones moves the tombstones in each folder that moves names to the folder it
// maps to, or for nil to the top of the tree of its folder, the tree of a project or
// the Core-wide one, and deletes the tombstones that drop instead. A tombstone drops
// when its new path holds a channel, a tombstone, or a tombstone that moved before it,
// in order of folder key, then name. A channel in a folder that moves names counts at
// the folder it maps to. No folder that moves maps to may be a key of moves.
func (w Writer) MoveTombstones(
	ctx context.Context,
	moves map[group.Key]*group.Key,
) error {
	moved, dropped, err := w.svc.tombstoneMoves(ctx, w.tx, moves)
	if err != nil {
		return err
	}
	if len(dropped) > 0 {
		keys := make([]Key, len(dropped))
		for i, t := range dropped {
			keys[i] = t.Key
		}
		if err = w.svc.tombstones.table.NewDelete().
			Where(gorp.MatchKeys[Key, *Tombstone](keys...)).
			Exec(ctx, w.tx); err != nil {
			return err
		}
	}
	if len(moved) == 0 {
		return nil
	}
	return w.svc.tombstones.table.NewCreate().
		Entries(new(lo.ToSlicePtr(moved))).
		Exec(ctx, w.tx)
}

// DroppedTombstones returns the tombstones that MoveTombstones with moves drops, as
// snap sees them.
func (s *Service) DroppedTombstones(
	ctx context.Context,
	snap gorp.Snapshot,
	moves map[group.Key]*group.Key,
) ([]Tombstone, error) {
	_, dropped, err := s.tombstoneMoves(ctx, snap, moves)
	return dropped, err
}

// tombstoneMoves returns the tombstones that MoveTombstones with moves moves, at their
// new folders, and the ones that it drops, as snap sees them.
func (s *Service) tombstoneMoves(
	ctx context.Context,
	snap gorp.Snapshot,
	moves map[group.Key]*group.Key,
) (moved, dropped []Tombstone, err error) {
	dead, err := s.Tombstones(ctx, snap, slices.Collect(maps.Keys(moves))...)
	if err != nil || len(dead) == 0 {
		return nil, nil, err
	}
	slices.SortFunc(dead, func(a, b Tombstone) int {
		if c := bytes.Compare(a.Group[:], b.Group[:]); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	folders, err := movedFolders(ctx, snap, moves)
	if err != nil {
		return nil, nil, err
	}
	targets := make([]group.Sibling, len(dead))
	names := make([]Name, len(dead))
	for i, t := range dead {
		targets[i] = folders.moved(tombstonePlace(t))
		names[i] = t.Name
	}
	var live []Channel
	if err = s.NewRetrieve().
		Where(MatchNames(names...)).
		Entries(&live).
		Exec(ctx, snap); err != nil {
		return nil, nil, err
	}
	taken := make(set.Set[group.Sibling], len(live)+len(dead))
	for _, c := range live {
		taken.Add(folders.moved(placeOf(c)))
	}
	var waiting []Tombstone
	if err = gorp.BindValues(s.tombstones.table.NewRetrieve().
		Where(s.tombstones.places.Filter(targets...)), &waiting).
		Exec(ctx, snap); err != nil {
		return nil, nil, err
	}
	for _, t := range waiting {
		taken.Add(tombstonePlace(t))
	}
	for i, t := range dead {
		if taken.Contains(targets[i]) {
			dropped = append(dropped, t)
			continue
		}
		taken.Add(targets[i])
		t.Group = moves[*t.Group]
		if p := targets[i].Project; p != uuid.Nil() {
			t.Project = &p
		}
		moved = append(moved, t)
	}
	return moved, dropped, nil
}

// folderMoves maps the key of a folder to the place that its members move to, without
// their names.
type folderMoves map[group.Key]group.Sibling

// movedFolders returns the place that the members of each folder of moves move to: the
// folder that it maps to, or for nil the top of the tree of the folder, as snap sees
// it.
func movedFolders(
	ctx context.Context,
	snap gorp.Snapshot,
	moves map[group.Key]*group.Key,
) (folderMoves, error) {
	folders := make(folderMoves, len(moves))
	for from, to := range moves {
		if to != nil {
			folders[from] = group.Sibling{Parent: *to}
			continue
		}
		top, err := group.TopParent(ctx, snap, from)
		if err != nil {
			return nil, err
		}
		var at group.Sibling
		if top != nil && top.Type == resource.TypeProject {
			if at.Project, err = uuid.Parse(top.Key); err != nil {
				return nil, err
			}
		}
		folders[from] = at
	}
	return folders, nil
}

// moved returns the place that a channel or a tombstone at place has after the moves.
func (m folderMoves) moved(place group.Sibling) group.Sibling {
	to, ok := m[place.Parent]
	if !ok {
		return place
	}
	to.Name = place.Name
	return to
}

// Heal heals the channels with keys at their current paths, as a create does, in the
// transaction of w, and leaves each holder that keep accepts on the deleted channel.
// Nil keep leaves none. A caller that moves channels onto tombstone paths calls it,
// since a plain move does not heal. Service.Heal instead starts healing at open and
// heals the built-in channels. Until Service.Heal runs, Heal does nothing.
func (w Writer) Heal(
	ctx context.Context,
	keep func(holder gorp.Target) bool,
	keys ...Key,
) error {
	if len(keys) == 0 {
		return nil
	}
	var channels []Channel
	if err := gorp.BindValues(w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Channel](keys...)), &channels).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	return w.heal(ctx, channels, keep)
}

// heal moves the links that cfg.Retargets accepts from the deleted channel of each
// tombstone at the path of one of channels onto that channel, except those of the
// holders that keep accepts, and deletes those tombstones. Nil keep leaves no holder.
// Until Heal runs, heal does nothing.
func (w Writer) heal(
	ctx context.Context,
	channels []Channel,
	keep func(holder gorp.Target) bool,
) error {
	if !w.svc.healing.Load() {
		return nil
	}
	moves, err := w.takenTombstones(ctx, channels)
	if err != nil || len(moves) == 0 {
		return err
	}
	dead := slices.Collect(maps.Keys(moves))
	if err = w.healUnits(ctx, channels, dead, keep); err != nil {
		return err
	}
	opts := []gorp.RetargetOption{gorp.RetargetFromMissing()}
	if keep != nil {
		opts = append(opts, gorp.RetargetKeep(keep))
	}
	if err = w.Retarget(ctx, moves, w.svc.retargets(), opts...); err != nil {
		return err
	}
	return w.svc.tombstones.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Tombstone](dead...)).
		Exec(ctx, w.tx)
}

// healUnits runs the UnitsLabeled hook of the Service for each deleted channel of dead
// that had no unit, with the unit of the one of channels at its path. It leaves
// the holders that keep accepts.
func (w Writer) healUnits(
	ctx context.Context,
	channels []Channel,
	dead []Key,
	keep func(holder gorp.Target) bool,
) error {
	units := make(map[group.Sibling]string)
	for _, c := range channels {
		if text := unitText(c); text != "" {
			units[placeOf(c)] = text
		}
	}
	if len(units) == 0 {
		return nil
	}
	taken, err := w.svc.TombstonesOf(ctx, w.tx, dead...)
	if err != nil {
		return err
	}
	labels := make(map[Key]UnitLabel, len(taken))
	for _, t := range taken {
		if text := units[tombstonePlace(t)]; text != "" && !t.Labeled {
			labels[t.Key] = UnitLabel{New: text}
		}
	}
	return w.unitsLabeled(ctx, labels, keep)
}

// Retarget moves the holders of each channel in moves, through the references that only
// accepts, onto the channel that moves maps it to, with opts. It deletes no channel,
// and a holder that does not move stays as it is. Retarget returns an error when only
// accepts a reference that cannot move its holders.
func (w Writer) Retarget(
	ctx context.Context,
	moves map[Key]Key,
	only func(gorp.ReferenceID) bool,
	opts ...gorp.RetargetOption,
) error {
	opts = append(opts, gorp.RetargetOnly(only))
	return w.svc.table.Retarget(ctx, w.tx, moves, opts...)
}

// takenTombstones maps the deleted channel of each tombstone at the path of one of
// channels to the channel that holds the path. A channel at a path that no tombstone
// holds allocates nothing.
func (w Writer) takenTombstones(
	ctx context.Context,
	channels []Channel,
) (map[Key]Key, error) {
	var moves map[Key]Key
	for _, c := range channels {
		dead, found, err := w.svc.tombstones.places.Key(
			ctx,
			w.tx,
			placeOf(c),
		)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		if moves == nil {
			moves = make(map[Key]Key, 1)
		}
		moves[dead] = c.Key()
	}
	return moves, nil
}

// retargets returns cfg.Retargets, or a function that accepts no reference when it is
// nil.
func (s *Service) retargets() func(gorp.ReferenceID) bool {
	if s.cfg.Retargets == nil {
		return func(gorp.ReferenceID) bool { return false }
	}
	return s.cfg.Retargets
}

// Heal is the heal of a tombstone by the channel that moves onto its path.
type Heal struct {
	// Channel is the key of the channel that moves onto the path.
	Channel Key
	// Tombstone is the tombstone at the path, which the heal deletes.
	Tombstone Tombstone
	// Holders are the entries that hold the deleted channel through a reference that
	// the heal points at Channel.
	Holders []gorp.Target
	// Kept are the entries that hold the deleted channel through a reference that the
	// heal leaves.
	Kept []gorp.Target
}

// Heals returns the heals that Writer.Heal makes after each channel in moves moves to
// the folder that it maps to, or for nil out of any folder to the top of its tree, and
// each channel in renames takes the name that it maps to, as snap sees them, sorted by
// tombstone key. A channel that keeps its place heals nothing. Until Service.Heal runs,
// Heals returns none.
func (s *Service) Heals(
	ctx context.Context,
	snap gorp.Snapshot,
	moves map[Key]*group.Key,
	renames map[Key]string,
) ([]Heal, error) {
	if !s.healing.Load() || len(moves)+len(renames) == 0 {
		return nil, nil
	}
	arrivals, err := s.arrivals(ctx, snap, moves, renames)
	if err != nil || len(arrivals) == 0 {
		return nil, err
	}
	var taken []Tombstone
	if err = gorp.BindValues(s.tombstones.table.NewRetrieve().
		Where(s.tombstones.places.Filter(slices.Collect(maps.Keys(arrivals))...)),
		&taken).
		Exec(ctx, snap); err != nil || len(taken) == 0 {
		return nil, err
	}
	slices.SortFunc(
		taken,
		func(a, b Tombstone) int { return cmp.Compare(a.Key, b.Key) },
	)
	dead := make([]Key, len(taken))
	for i, t := range taken {
		dead[i] = t.Key
	}
	deps, err := s.table.DependentsEach(ctx, snap, dead)
	if err != nil {
		return nil, err
	}
	only := s.retargets()
	heals := make([]Heal, len(taken))
	for i := range taken {
		h := Heal{
			Channel:   arrivals[tombstonePlace(taken[i])],
			Tombstone: taken[i],
		}
		for _, d := range deps[i] {
			if only(gorp.ReferenceID{Table: d.Holder.Table, Name: d.Reference}) {
				if !slices.Contains(h.Holders, d.Holder) {
					h.Holders = append(h.Holders, d.Holder)
				}
			} else if !slices.Contains(h.Kept, d.Holder) {
				h.Kept = append(h.Kept, d.Holder)
			}
		}
		heals[i] = h
	}
	return heals, nil
}

// arrivals maps the new place of each channel that moves or renames takes off its path
// to the key of that channel.
func (s *Service) arrivals(
	ctx context.Context,
	snap gorp.Snapshot,
	moves map[Key]*group.Key,
	renames map[Key]string,
) (map[group.Sibling]Key, error) {
	keys := slices.Collect(maps.Keys(moves))
	for k := range renames {
		if _, ok := moves[k]; !ok {
			keys = append(keys, k)
		}
	}
	var changing []Channel
	if err := s.NewRetrieve().
		Where(MatchKeys(keys...)).
		Entries(&changing).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	arrivals := make(map[group.Sibling]Key, len(changing))
	for _, c := range changing {
		from := placeOf(c)
		if g, ok := moves[c.Key()]; ok {
			c.Group = g
		}
		if n, ok := renames[c.Key()]; ok {
			c.Name = normalizeName(n)
		}
		if to := placeOf(c); to != from {
			arrivals[to] = c.Key()
		}
	}
	return arrivals, nil
}

// created returns the channels of channels whose keys written holds.
func created(channels []Channel, written Keys) []Channel {
	if len(written) == len(channels) {
		return channels
	}
	keys := set.New(written...)
	out := make([]Channel, 0, len(written))
	for _, c := range channels {
		if keys.Contains(c.Key()) {
			out = append(out, c)
		}
	}
	return out
}

// Heal makes each later create heal at once, then heals each built-in channel at a
// tombstone path. Call it once every table that holds links to channels has opened.
// Until Heal runs, only Writer.Declare may create channels: a channel that another
// create makes before then does not heal.
func (s *Service) Heal(ctx context.Context) error {
	s.healing.Store(true)
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var builtins []Channel
		if err := gorp.BindValues(s.table.NewRetrieve().
			Where(gorp.MatchKeys[Key, *Channel](s.builtins.Load().keys()...)),
			&builtins).
			Exec(ctx, tx); err != nil {
			return err
		}
		return s.NewWriter(tx).heal(ctx, builtins, nil)
	})
}
