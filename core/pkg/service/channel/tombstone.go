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

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
)

const (
	tombstoneTableName = "channel_tombstone"
	// tombstoneSpace keeps one tombstone per path apart from the names of live
	// channels, so a tombstone never blocks a create.
	tombstoneSpace = "channel.tombstone"
	// rewiresReference is the name of the reference of the rewires of a channel and of
	// a tombstone.
	rewiresReference = "rewires.from"
)

// MirrorTables returns the tables of the records that a channel change writes beside
// the channel: its tombstones, and the pending drops of a delete. Pass them as
// bind.ServiceConfig.Mirrors.
func MirrorTables() []string {
	return []string{tombstoneTableName, types.Name[PendingDrop]()}
}

// path is the folder and the name of a channel.
type path struct {
	group group.Key
	name  string
}

func tombstonePath(t *Tombstone) (path, bool) { return pathOf(t.Name, t.Group), true }

// pathOf returns the path of the channel named name in the folder g.
func pathOf(name string, g *group.Key) path {
	p := path{name: name}
	if g != nil {
		p.group = *g
	}
	return p
}

type tombstones struct {
	table  *gorp.Table[Key, Tombstone]
	paths  *gorp.UniqueIndex[Key, Tombstone, path]
	groups *gorp.KeyReference[Key, Tombstone, group.Key]
	// held is write, bound once so that a delete passes it with no allocation.
	held gorp.HeldFunc[Key, Channel]
}

func openTombstones(
	ctx context.Context,
	db *gorp.DB,
	ins alamos.Instrumentation,
) (*tombstones, error) {
	t := &tombstones{
		paths: gorp.NewUniqueIndex("path", tombstoneSpace, tombstonePath),
		groups: gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, Tombstone, group.Key]{
			Name:     "group",
			Table:    "group",
			OnDelete: gorp.Restrict,
			Kind:     gorp.Place,
			Targets: func(t *Tombstone) []group.Key {
				if t.Group == nil {
					return nil
				}
				return []group.Key{*t.Group}
			},
		}),
	}
	t.held = t.write
	table, err := gorp.OpenTable(ctx, gorp.TableConfig[Key, Tombstone]{
		DB:              db,
		Name:            tombstoneTableName,
		Indexes:         []gorp.Index[Key, Tombstone]{t.paths},
		Instrumentation: ins,
		References: []gorp.Reference[Key, Tombstone]{
			t.groups,
			gorp.NewKeyReference(gorp.KeyReferenceConfig[Key, Tombstone, Key]{
				Name:     rewiresReference,
				Table:    tableName,
				OnDelete: gorp.Weak,
				Kind:     gorp.Use,
				Targets:  func(t *Tombstone) []Key { return rewireTargets(t.Rewires) },
			}),
		},
	})
	if err != nil {
		return nil, err
	}
	t.table = table
	return t, nil
}

func rewireTargets(rewires []Rewire) []Key {
	var targets []Key
	for _, r := range rewires {
		if r.From != 0 {
			targets = append(targets, r.From)
		}
	}
	return targets
}

// hasTombstone reports whether a tombstone holds the path of name in the folder g.
func (w Writer) hasTombstone(
	ctx context.Context,
	name string,
	g *group.Key,
) (bool, error) {
	_, found, err := w.svc.tombstones.paths.Key(ctx, w.tx, pathOf(name, g))
	return found, err
}

// DeleteTombstones deletes the tombstones of the channels deleted from groups.
func (w Writer) DeleteTombstones(ctx context.Context, groups ...group.Key) error {
	return w.svc.tombstones.table.NewDelete().
		Where(w.svc.tombstones.groups.Filter(groups...)).
		Exec(ctx, w.tx)
}

// write writes a tombstone of c, which a delete removes, when a link other than a
// rewires entry holds c. The tombstone takes the rewires of c and a gap entry. It
// replaces a tombstone that waits at the path of c, keeping the entries of the waiting
// one that end before the new list starts.
func (t *tombstones) write(
	ctx context.Context,
	tx gorp.Tx,
	c Channel,
	held []gorp.Dependent,
) error {
	if !slices.ContainsFunc(held, func(d gorp.Dependent) bool { return !isRewire(d) }) {
		return nil
	}
	next := Tombstone{
		Key:     c.Key(),
		Name:    c.Name,
		Group:   c.Group,
		Rewires: withGap(c.Rewires, telem.Now()),
	}
	p, _ := tombstonePath(&next)
	var waiting []Tombstone
	if err := t.table.NewRetrieve().
		Where(t.paths.Filter(p)).
		Entries(&waiting).
		Exec(ctx, tx); err != nil {
		return err
	}
	if len(waiting) > 0 {
		keys := make([]Key, len(waiting))
		for i, w := range waiting {
			next.Rewires = after(w.Rewires, next.Rewires)
			keys[i] = w.Key
		}
		if err := t.table.NewDelete().
			Where(gorp.MatchKeys[Key, Tombstone](keys...)).
			Exec(ctx, tx); err != nil {
			return err
		}
	}
	return t.table.NewCreate().Entry(&next).Exec(ctx, tx)
}

func isRewire(d gorp.Dependent) bool {
	return d.Reference == rewiresReference &&
		(d.Holder.Table == tableName || d.Holder.Table == tombstoneTableName)
}

// withGap returns rewires with a gap entry that ends at now, or just after the last
// entry when that is later, so each at rises. A gap at the end of rewires grows to the
// new end, so gaps next to each other merge.
func withGap(rewires []Rewire, now telem.TimeStamp) []Rewire {
	out := slices.Clone(rewires)
	at := now
	if n := len(out); n > 0 {
		next := out[n-1].At
		if next < telem.TimeStampMax {
			next++
		}
		at = max(at, next)
		if out[n-1].From == 0 {
			out[n-1].At = at
			return out
		}
	}
	return append(out, Rewire{At: at})
}

// after returns next behind the entries of prev that end before next starts, oldest
// first. The rest of prev drops. A gap that ends those entries merges into a gap that
// starts next.
func after(prev, next []Rewire) []Rewire {
	n := 0
	for n < len(prev) && prev[n].At < next[0].At {
		n++
	}
	if n > 0 && prev[n-1].From == 0 && next[0].From == 0 {
		n--
	}
	return append(slices.Clone(prev[:n]), next...)
}

// Tombstones returns the tombstones of the channels deleted from groups, as seen by
// snap.
func (s *Service) Tombstones(
	ctx context.Context,
	snap gorp.Snapshot,
	groups ...group.Key,
) ([]Tombstone, error) {
	var out []Tombstone
	if err := s.tombstones.table.NewRetrieve().
		Where(s.tombstones.groups.Filter(groups...)).
		Entries(&out).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return out, nil
}

// Replaced returns the tombstones that the delete of keys replaces, as seen by snap:
// each waits at the path of a deleted channel that the delete keeps a tombstone of.
// weak holds the weak effects of the delete's plan.
func (s *Service) Replaced(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
	weak []gorp.DeleteEffect,
) ([]Tombstone, error) {
	var (
		kept     Keys
		deleting = set.New(keys...)
		seen     = make(set.Set[Key], len(keys))
	)
	for _, e := range weak {
		if e.Target.Table != tableName || isRewire(e.Dependent) {
			continue
		}
		k, err := ParseKey(e.Target.Key)
		if err != nil {
			return nil, err
		}
		if deleting.Contains(k) && !seen.Contains(k) {
			seen.Add(k)
			kept = append(kept, k)
		}
	}
	if len(kept) == 0 {
		return nil, nil
	}
	var deleted []Channel
	if err := s.NewRetrieve().
		Where(MatchKeys(kept...)).
		Entries(&deleted).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	paths := make([]path, len(deleted))
	for i, c := range deleted {
		paths[i] = pathOf(c.Name, c.Group)
	}
	var out []Tombstone
	if err := s.tombstones.table.NewRetrieve().
		Where(s.tombstones.paths.Filter(paths...)).
		Entries(&out).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return out, nil
}

// MoveTombstones moves the tombstones in each folder that moves names to the folder it
// maps to, or out of any folder for nil, and deletes the tombstones that drop instead.
// A tombstone drops when its new path holds a channel, a tombstone, or a tombstone that
// moved before it, in order of folder key, then name. A channel in a folder that moves
// names counts at the folder it maps to. No folder that moves maps to may be a key of
// moves.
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
			Where(gorp.MatchKeys[Key, Tombstone](keys...)).
			Exec(ctx, w.tx); err != nil {
			return err
		}
	}
	if len(moved) == 0 {
		return nil
	}
	return w.svc.tombstones.table.NewCreate().Entries(&moved).Exec(ctx, w.tx)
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
	targets := make([]path, len(dead))
	names := make([]Name, len(dead))
	for i, t := range dead {
		targets[i] = pathOf(t.Name, movedGroup(t.Group, moves))
		names[i] = t.Name
	}
	var live []Channel
	if err = s.NewRetrieve().
		Where(MatchNames(names...)).
		Entries(&live).
		Exec(ctx, snap); err != nil {
		return nil, nil, err
	}
	taken := make(set.Set[path], len(live)+len(dead))
	for _, c := range live {
		taken.Add(pathOf(c.Name, movedGroup(c.Group, moves)))
	}
	var waiting []Tombstone
	if err = s.tombstones.table.NewRetrieve().
		Where(s.tombstones.paths.Filter(targets...)).
		Entries(&waiting).
		Exec(ctx, snap); err != nil {
		return nil, nil, err
	}
	for i := range waiting {
		p, _ := tombstonePath(&waiting[i])
		taken.Add(p)
	}
	for i, t := range dead {
		if taken.Contains(targets[i]) {
			dropped = append(dropped, t)
			continue
		}
		taken.Add(targets[i])
		t.Group = movedGroup(t.Group, moves)
		moved = append(moved, t)
	}
	return moved, dropped, nil
}

// movedGroup returns the folder that g moves to under moves, or g when moves does not
// name it.
func movedGroup(g *group.Key, moves map[group.Key]*group.Key) *group.Key {
	if g == nil {
		return nil
	}
	if to, ok := moves[*g]; ok {
		return to
	}
	return g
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
	if err := w.svc.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Channel](keys...)).
		Entries(&channels).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	return w.heal(ctx, channels, keep)
}

// heal moves the links that cfg.Retargets accepts from the deleted channel of each
// tombstone at the path of one of channels onto that channel, except those of the
// holders that keep accepts, and deletes those tombstones. Nil keep leaves no holder. A
// tombstone's list drops, since before a rewire it holds only gaps. Until Heal runs,
// heal does nothing.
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
	opts := []gorp.RetargetOption{
		gorp.RetargetOnly(w.svc.retargets()),
		gorp.RetargetFromMissing(),
	}
	if keep != nil {
		opts = append(opts, gorp.RetargetKeep(keep))
	}
	if err = w.svc.table.Retarget(ctx, w.tx, moves, opts...); err != nil {
		return err
	}
	dead := make([]Key, 0, len(moves))
	for k := range moves {
		dead = append(dead, k)
	}
	return w.svc.tombstones.table.NewDelete().
		Where(gorp.MatchKeys[Key, Tombstone](dead...)).
		Exec(ctx, w.tx)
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
		dead, found, err := w.svc.tombstones.paths.Key(
			ctx,
			w.tx,
			pathOf(c.Name, c.Group),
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
// the folder that it maps to, or out of any folder for nil, and each channel in renames
// takes the name that it maps to, as snap sees them, sorted by tombstone key. An index
// that a moved channel takes along, as Writer.Apply moves it, counts as moved to the
// same folder. A channel that keeps its path heals nothing. Until Service.Heal runs,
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
	if err = s.tombstones.table.NewRetrieve().
		Where(s.tombstones.paths.Filter(slices.Collect(maps.Keys(arrivals))...)).
		Entries(&taken).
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
		p, _ := tombstonePath(&taken[i])
		h := Heal{Channel: arrivals[p], Tombstone: taken[i]}
		for _, d := range deps[i] {
			if isRewire(d) {
				continue
			}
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

// Displaced returns the keys of the free indexes that Writer.SetGroup deletes when it
// moves each channel in moves to the folder that it maps to, or out of any folder for
// nil, as snap sees them, sorted. A calculated channel that takes its index along
// deletes each free index at the index's new path that no record holds and that is not
// a key of moves.
func (s *Service) Displaced(
	ctx context.Context,
	snap gorp.Snapshot,
	moves map[Key]*group.Key,
) (Keys, error) {
	if len(moves) == 0 {
		return nil, nil
	}
	keys := slices.Collect(maps.Keys(moves))
	var moving []Channel
	if err := s.NewRetrieve().
		Where(MatchKeys(keys...)).
		Entries(&moving).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	moved := set.New(keys...)
	gone := make(set.Set[Key])
	for _, c := range moving {
		from := c.Group
		c.Group = moves[c.Key()]
		takes, err := s.takesIndex(ctx, snap, c.Key(), from, c)
		if err != nil {
			return nil, err
		}
		if !takes {
			continue
		}
		at, err := s.displaced(ctx, snap, c, moved)
		if err != nil {
			return nil, err
		}
		gone.Add(at...)
	}
	return slices.Sorted(maps.Keys(gone)), nil
}

// displaced returns the keys of the free indexes at the new path of the index that ch,
// a calculated channel, takes along, as snap sees them: each that no record holds and
// that moved does not contain.
func (s *Service) displaced(
	ctx context.Context,
	snap gorp.Snapshot,
	ch Channel,
	moved set.Set[Key],
) (Keys, error) {
	var idx Channel
	if err := s.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, Channel](ch.Index())).
		Entry(&idx).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	var atPath []Channel
	if err := s.NewRetrieve().
		Where(MatchSiblings(siblingOf(ch.Group, idx.Name))).
		Entries(&atPath).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	var gone Keys
	for _, c := range atPath {
		if c.Key() == idx.Key() || moved.Contains(c.Key()) || !isFreeIndex(c) {
			continue
		}
		deps, err := s.table.Dependents(ctx, snap, c.Key())
		if err != nil {
			return nil, err
		}
		if len(deps) == 0 {
			gone = append(gone, c.Key())
		}
	}
	return gone, nil
}

// arrivals maps the new path of each channel that moves or renames takes off its path,
// and of each index that a moved channel takes along, to the key of that channel or
// index.
func (s *Service) arrivals(
	ctx context.Context,
	snap gorp.Snapshot,
	moves map[Key]*group.Key,
	renames map[Key]string,
) (map[path]Key, error) {
	keys := slices.Collect(maps.Keys(moves))
	for k := range renames {
		if _, ok := moves[k]; !ok {
			keys = append(keys, k)
		}
	}
	var moving []Channel
	if err := s.NewRetrieve().
		Where(MatchKeys(keys...)).
		Entries(&moving).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	to := maps.Clone(moves)
	var taken Keys
	for _, c := range moving {
		g, moved := moves[c.Key()]
		if !moved {
			continue
		}
		from := c.Group
		c.Group = g
		takes, err := s.takesIndex(ctx, snap, c.Key(), from, c)
		if err != nil {
			return nil, err
		}
		if !takes {
			continue
		}
		if _, ok := moves[c.Index()]; !ok {
			taken = append(taken, c.Index())
		}
		to[c.Index()] = c.Group
	}
	if len(taken) > 0 {
		var indexes []Channel
		if err := s.NewRetrieve().
			Where(MatchKeys(taken...)).
			Entries(&indexes).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		moving = append(moving, indexes...)
	}
	arrivals := make(map[path]Key, len(moving))
	for _, c := range moving {
		g, moved := to[c.Key()]
		if !moved {
			g = c.Group
		}
		name := c.Name
		if n, ok := renames[c.Key()]; ok {
			name = normalizeName(n)
		}
		if name != c.Name || !sameGroup(c.Group, g) {
			arrivals[pathOf(name, g)] = c.Key()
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
	return s.db.WithTx(ctx, func(tx gorp.Tx) error {
		var builtIns []Channel
		if err := s.table.NewRetrieve().
			Where(gorp.MatchKeys[Key, Channel](s.builtIns.Load().keys()...)).
			Entries(&builtIns).
			Exec(ctx, tx); err != nil {
			return err
		}
		return s.NewWriter(tx).heal(ctx, builtIns, nil)
	})
}
