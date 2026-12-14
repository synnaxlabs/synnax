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
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
	"golang.org/x/text/unicode/norm"
)

// TextHolder reads, analyzes, and edits the text of one type of record that names
// channels in Arc text, such as a text-mode Arc or a calculation.
type TextHolder struct {
	// Written returns the records whose text a commit changed after since, each record
	// that the transaction snap reads through has written so far, and the stamp now.
	// Only a zero since reads the records of snap, and returns every record that holds
	// text. Called under a snapshot or the write lock, its answer agrees with what snap
	// reads.
	Written func(
		ctx context.Context,
		snap gorp.Snapshot,
		since uint64,
	) (ids []resource.ID, now uint64, err error)
	// Read returns the text of the record id as snap sees it, and false when snap holds
	// no text for it.
	Read func(
		ctx context.Context,
		snap gorp.Snapshot,
		id resource.ID,
	) (string, bool, error)
	// Analyze parses and analyzes src, the text of the record id, against snap, records
	// each lookup in lookups, and returns the scope at a line and column and whether
	// src parses. For src that does not parse, every position gets a root that holds
	// only the channels.
	Analyze func(
		ctx context.Context,
		snap gorp.Snapshot,
		lookups *resolver.Lookups,
		id resource.ID,
		src string,
	) (scopeAt func(line, column int) *symbol.Symbol, parsed bool, err error)
	// Edit applies edits to the text of the record id in tx, through the record's
	// action log.
	Edit func(ctx context.Context, tx gorp.Tx, id resource.ID, edits []text.Edit) error
}

// pathMove is the path of a channel before and after a change, as dotted text, and the
// new text of a bare reference to it, empty when a bare reference keeps its text.
type pathMove struct{ from, to, bare string }

// change is what a change does to the paths that text names.
type change struct {
	// channels maps to its move each live channel whose path changes on its own, and
	// each channel that Arc cannot read by its path below a folder of prefixes.
	channels map[channel.Key]pathMove
	// prefixes maps the path of each folder whose path changes to its new path. Every
	// channel below it moves with it.
	prefixes map[string]string
	// tombstones maps the path of each tombstone that the change moves to its new path.
	tombstones map[string]string
	// rebind maps the name of each channel that the change affects whose path before or
	// after holds a segment that Arc cannot read bare to the keys of those channels.
	rebind map[string]set.Set[channel.Key]
}

// equal reports whether c and o make the same change.
func (c change) equal(o change) bool {
	return maps.Equal(c.channels, o.channels) &&
		maps.Equal(c.prefixes, o.prefixes) &&
		maps.Equal(c.tombstones, o.tombstones) &&
		maps.EqualFunc(c.rebind, o.rebind, set.Set[channel.Key].Equal)
}

// empty reports whether c changes no path and watches no name.
func (c change) empty() bool {
	return len(c.channels) == 0 &&
		len(c.prefixes) == 0 &&
		len(c.tombstones) == 0 &&
		len(c.rebind) == 0
}

// addRebind adds key to the keys that rebind maps name to, and returns rebind, as
// append does.
func addRebind(
	rebind map[string]set.Set[channel.Key],
	name string,
	key channel.Key,
) map[string]set.Set[channel.Key] {
	if rebind == nil {
		rebind = make(map[string]set.Set[channel.Key])
	}
	if rebind[name] == nil {
		rebind[name] = make(set.Set[channel.Key])
	}
	rebind[name].Add(key)
	return rebind
}

// prefixed returns the new path of path when it sits below a folder that c moves.
func (c change) prefixed(path string) (string, bool) {
	best := ""
	for from := range c.prefixes {
		if len(from) > len(best) && strings.HasPrefix(path, from+".") {
			best = from
		}
	}
	if best == "" {
		return "", false
	}
	return join(c.prefixes[best], path[len(best)+1:]), true
}

// to returns the new text of ref, which binds ch, or nil when no symbol takes it, as
// text.EditPaths asks.
func (c change) to(ref text.Reference, ch *symbol.Symbol) (string, bool) {
	dotted := ref.Name.Tail != ""
	if ch != nil {
		if m, ok := c.channels[channel.Key(ch.ID)]; ok {
			if !dotted {
				return m.bare, m.bare != ""
			}
			return m.to, true
		}
		if !dotted {
			return "", false
		}
		return c.prefixed(ref.Name.String())
	}
	if !dotted {
		return "", false
	}
	to, ok := c.tombstones[ref.Name.String()]
	return to, ok
}

// touches returns a function that reports whether a holder whose text holds the
// reference texts refs can take an entry from c. It reads each ref in constant time in
// the count of channels that c moves.
func (c change) touches() func(refs []string) bool {
	moved := make(set.Set[string], len(c.channels))
	for _, m := range c.channels {
		moved.Add(m.from)
		if m.bare != "" {
			moved.Add(lastSegment(m.from))
		}
	}
	return func(refs []string) bool {
		for _, r := range refs {
			if _, ok := c.rebind[r]; ok {
				return true
			}
			if _, ok := c.tombstones[r]; ok {
				return true
			}
			if moved.Contains(r) {
				return true
			}
			if _, ok := c.prefixed(r); ok {
				return true
			}
		}
		return false
	}
}

// lastSegment returns the name of the channel at path.
func lastSegment(path string) string {
	if _, name, ok := strings.CutLast(path, "."); ok {
		return name
	}
	return path
}

// textIndex holds the reference texts of the text of every holder record, as of the
// stamp of each holder type. It is safe for concurrent use. Its mutex is never held
// across a read of the store.
type textIndex struct {
	mu     sync.Mutex
	stamps map[resource.Type]uint64
	refs   map[resource.ID][]string
}

func newTextIndex() *textIndex {
	return &textIndex{
		stamps: make(map[resource.Type]uint64),
		refs:   make(map[resource.ID][]string),
	}
}

// stamp returns the stamp of the holder type t, zero when the index never read it.
func (x *textIndex) stamp(t resource.Type) uint64 {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.stamps[t]
}

// swap sets the reference texts of each record of refs, removing a record whose texts
// are nil, and the stamp of t, when now is newer than the stamp of t.
func (x *textIndex) swap(t resource.Type, now uint64, refs map[resource.ID][]string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if now <= x.stamps[t] {
		return
	}
	for id, r := range refs {
		if r == nil {
			delete(x.refs, id)
			continue
		}
		x.refs[id] = r
	}
	x.stamps[t] = now
}

// touched returns the records whose reference texts match, and the stamp of each holder
// type that those texts are current to. It reads both under one lock, so a caller that
// plans the records written since the stamps misses no record that a concurrent refresh
// moves into the index.
func (x *textIndex) touched(
	match func(refs []string) bool,
) ([]resource.ID, map[resource.Type]uint64) {
	x.mu.Lock()
	defer x.mu.Unlock()
	var ids []resource.ID
	for id, refs := range x.refs {
		if match(refs) {
			ids = append(ids, id)
		}
	}
	return ids, maps.Clone(x.stamps)
}

// referenceTexts returns the distinct texts of the references of src, lexed with cfg.
func referenceTexts(src string, cfg parser.Config) []string {
	refs := text.References(src, cfg)
	texts := make([]string, 0, len(refs))
	for _, r := range refs {
		texts = append(texts, r.Name.String())
	}
	slices.Sort(texts)
	return slices.Compact(texts)
}

// textConfig returns the config that the text of every holder lexes with.
func (s *Service) textConfig() parser.Config {
	return parser.Config{AllowDashedNames: !s.cfg.Channel.ShouldValidateNames()}
}

// Refresh brings the reference index of the text of every holder record up to date. It
// reads each holder's written records and their texts in one short snapshot, and lexes
// them after the snapshot ends, so it holds no lock while it lexes. The first call
// lexes every record; later calls lex only the records written since.
func (s *Service) Refresh(ctx context.Context) error {
	cfg := s.textConfig()
	for t, h := range s.cfg.TextHolders {
		since := s.index.stamp(t)
		var (
			now   uint64
			texts = make(map[resource.ID]*string)
		)
		if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			ids, n, err := h.Written(ctx, snap, since)
			if err != nil {
				return err
			}
			now = n
			for _, id := range ids {
				src, ok, err := h.Read(ctx, snap, id)
				if err != nil {
					return err
				}
				if ok {
					texts[id] = &src
				} else {
					texts[id] = nil
				}
			}
			return nil
		}); err != nil {
			return err
		}
		refs := make(map[resource.ID][]string, len(texts))
		for id, src := range texts {
			if src == nil {
				refs[id] = nil
				continue
			}
			refs[id] = referenceTexts(*src, cfg)
		}
		s.index.swap(t, now, refs)
	}
	return nil
}

// holderText is the text plan of one holder record.
type holderText struct {
	// lookups records the channel lookups of the analysis of src.
	lookups *resolver.Lookups
	// edits are the edits that the plan makes to src.
	edits []text.Edit
	// notes are what the plan notes about the record, sorted.
	notes []impact.Note
}

// TextPass is the text part of a plan, prepared outside the write lock so that the plan
// or apply under the lock redoes only what changed since. With a nil TextPass, the plan
// or apply reads and plans under the lock each record that the reference index finds.
type TextPass struct {
	change  change
	stamps  map[resource.Type]uint64
	holders map[resource.ID]holderText
}

// prepare refreshes the index, computes the change with compute outside the write lock,
// and plans the text of each holder record that the change touches.
func (s *Service) prepare(
	ctx context.Context,
	compute func(snap gorp.Snapshot) (change, error),
) (*TextPass, error) {
	if err := s.Refresh(ctx); err != nil {
		return nil, err
	}
	p := &TextPass{}
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		p.change, err = compute(snap)
		return err
	}); err != nil {
		return nil, err
	}
	if p.change.empty() {
		return p, nil
	}
	var ids []resource.ID
	ids, p.stamps = s.index.touched(p.change.touches())
	var err error
	if p.holders, err = s.planTexts(ctx, s.cfg.DB, p.change, ids); err != nil {
		return nil, err
	}
	return p, nil
}

// planTexts plans the text of each record of ids for c, against snap.
func (s *Service) planTexts(
	ctx context.Context,
	snap gorp.Snapshot,
	c change,
	ids []resource.ID,
) (map[resource.ID]holderText, error) {
	holders := make(map[resource.ID]holderText, len(ids))
	for _, id := range ids {
		h, ok, err := s.planText(ctx, snap, c, id)
		if err != nil {
			return nil, err
		}
		if ok {
			holders[id] = h
		}
	}
	return holders, nil
}

// planText plans the text of the record id for c, against snap. It returns false when
// snap holds no text for id.
func (s *Service) planText(
	ctx context.Context,
	snap gorp.Snapshot,
	c change,
	id resource.ID,
) (holderText, bool, error) {
	h := s.cfg.TextHolders[id.Type]
	src, ok, err := h.Read(ctx, snap, id)
	if err != nil || !ok {
		return holderText{}, false, err
	}
	return s.planSource(ctx, snap, c, id, src)
}

// planSource plans src, the text of the record id, for c, against snap.
func (s *Service) planSource(
	ctx context.Context,
	snap gorp.Snapshot,
	c change,
	id resource.ID,
	src string,
) (holderText, bool, error) {
	cfg := s.textConfig()
	ht := holderText{lookups: &resolver.Lookups{}}
	scopeAt, parsed, err := s.cfg.TextHolders[id.Type].Analyze(
		ctx,
		snap,
		ht.lookups,
		id,
		src,
	)
	if err != nil {
		return holderText{}, false, err
	}
	var refused []text.Reference
	if ht.edits, refused, err = text.EditPaths(
		ctx,
		src,
		cfg,
		scopeAt,
		parsed,
		c.to,
	); err != nil {
		return holderText{}, false, err
	}
	notes := make(set.Set[impact.Note])
	if len(refused) > 0 {
		notes.Add(impact.NoteUnreadablePath)
	}
	if !parsed {
		notes.Add(impact.NoteUnparsed)
	}
	rebinds, err := rebound(ctx, scopeAt, text.References(src, cfg), c.rebind)
	if err != nil {
		return holderText{}, false, err
	}
	if rebinds {
		notes.Add(impact.NoteBareRebind)
	}
	ht.notes = slices.Sorted(maps.Keys(notes))
	return ht, true, nil
}

// checkTexts returns the text plan of c against tx, under the write lock, from p. It
// plans again each holder written since p's stamps, the writes of tx included, and each
// holder of p whose lookups changed. When p is nil or p's change differs from c, it
// takes the index's stamps instead, and plans each other holder that the index finds
// for c.
func (s *Service) checkTexts(
	ctx context.Context,
	tx gorp.Snapshot,
	c change,
	p *TextPass,
) (map[resource.ID]holderText, error) {
	if c.empty() {
		return nil, nil
	}
	holders, stamps, touched := s.startTexts(c, p)
	written, err := s.planWritten(ctx, tx, c, holders, stamps)
	if err != nil {
		return nil, err
	}
	if err = s.planChanged(ctx, tx, c, holders); err != nil {
		return nil, err
	}
	for _, id := range touched {
		if written.Contains(id) {
			continue
		}
		ht, ok, err := s.planText(ctx, tx, c, id)
		if err != nil {
			return nil, err
		}
		if ok {
			holders[id] = ht
		}
	}
	return holders, nil
}

// startTexts returns the holders that p planned and p's stamps when p plans c, and
// otherwise no holders, the index's stamps, and the records that the index finds for c.
func (s *Service) startTexts(
	c change,
	p *TextPass,
) (map[resource.ID]holderText, map[resource.Type]uint64, []resource.ID) {
	if p != nil && p.change.equal(c) {
		return maps.Clone(p.holders), p.stamps, nil
	}
	ids, stamps := s.index.touched(c.touches())
	return make(map[resource.ID]holderText), stamps, ids
}

// planWritten plans again in holders, against tx, each record written since stamps, and
// returns the records that it read.
func (s *Service) planWritten(
	ctx context.Context,
	tx gorp.Snapshot,
	c change,
	holders map[resource.ID]holderText,
	stamps map[resource.Type]uint64,
) (set.Set[resource.ID], error) {
	cfg := s.textConfig()
	touches := c.touches()
	written := make(set.Set[resource.ID])
	for t, h := range s.cfg.TextHolders {
		ids, _, err := h.Written(ctx, tx, stamps[t])
		if err != nil {
			return nil, err
		}
		written.Add(ids...)
		for _, id := range ids {
			delete(holders, id)
			src, ok, err := h.Read(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			if !ok || !touches(referenceTexts(src, cfg)) {
				continue
			}
			if holders[id], _, err = s.planSource(ctx, tx, c, id, src); err != nil {
				return nil, err
			}
		}
	}
	return written, nil
}

// planChanged plans again in holders, against tx, each record whose lookups changed.
func (s *Service) planChanged(
	ctx context.Context,
	tx gorp.Snapshot,
	c change,
	holders map[resource.ID]holderText,
) error {
	for id, ht := range holders {
		same, err := ht.lookups.Unchanged(ctx, tx)
		if err != nil {
			return err
		}
		if same {
			continue
		}
		if holders[id], _, err = s.planText(ctx, tx, c, id); err != nil {
			return err
		}
	}
	return nil
}

// texting is the text part of a plan, and the records whose edits applying it writes.
type texting struct {
	holders map[resource.ID]holderText
	edited  set.Set[resource.ID]
}

// mergeTexts returns entries with an entry for each record of holders with an edit or a
// note, sorted by record with a record's text entry last, and the text part of the
// plan. A record with an edit takes update_text, and a record with only notes keeps its
// text. Neither offers a choice, so a pick of chosen leaves them, and fails with a
// validation error when no other entry of its record offers it.
func mergeTexts(
	entries []impact.Entry,
	holders map[resource.ID]holderText,
	chosen *impact.Picks,
) ([]impact.Entry, texting, error) {
	var (
		texts  = make([]impact.Entry, 0, len(holders))
		edited = make(set.Set[resource.ID])
	)
	for id, ht := range holders {
		effect := impact.EffectKeep
		switch {
		case len(ht.edits) > 0:
			edited.Add(id)
			effect = impact.EffectUpdateText
		case len(ht.notes) == 0:
			continue
		}
		texts = append(texts, impact.Entry{Record: id, Effect: effect, Notes: ht.notes})
	}
	all := slices.Concat(entries, texts)
	slices.SortStableFunc(all, impact.CompareEntries)
	if chosen != nil {
		if err := chosen.Check(all); err != nil {
			return nil, texting{}, err
		}
	}
	return all, texting{holders: holders, edited: edited}, nil
}

// apply writes the edits of each record that t edits in tx through holders, in record
// order. Gorp records each edit as derived, since it follows from the change and is not
// a write that the request asked for.
func (t texting) apply(
	ctx context.Context,
	tx gorp.Tx,
	holders map[resource.Type]TextHolder,
) error {
	ids := t.edited.Slice()
	slices.SortFunc(ids, func(a, b resource.ID) int {
		return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.Key, b.Key))
	})
	for _, id := range ids {
		if err := gorp.Derive(tx, func() error {
			return holders[id.Type].Edit(ctx, tx, id, t.holders[id].edits)
		}); err != nil {
			return err
		}
	}
	return nil
}

// readable reports whether Arc reads each segment of path bare.
func (s *Service) readable(path string) bool {
	_, ok := parser.ChannelText(
		path,
		s.textConfig(),
		func(string) bool { return false },
	)
	return ok
}

// folderPath returns the dotted path of the folder with key, or "" for none.
func folderPath(
	ctx context.Context,
	snap gorp.Snapshot,
	key *group.Key,
) (string, error) {
	if key == nil {
		return "", nil
	}
	paths, err := group.Paths(ctx, snap, *key)
	if err != nil {
		return "", err
	}
	names := make([]string, len(paths[*key]))
	for i, g := range paths[*key] {
		names[i] = g.Name
	}
	return strings.Join(names, "."), nil
}

// join returns the path of name in the folder at path, "" for the top.
func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// renamePaths returns the change of the rename of the channel key to name, as snap sees
// it. A bare reference to the channel takes its new path. When Arc cannot read that
// path, the reference keeps its text and takes the unreadable_path note.
func (s *Service) renamePaths(
	ctx context.Context,
	snap gorp.Snapshot,
	key channel.Key,
	name string,
) (change, error) {
	var ch channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, snap); err != nil {
		return change{}, err
	}
	name = norm.NFC.String(name)
	if name == ch.Name {
		return change{}, nil
	}
	dir, err := folderPath(ctx, snap, ch.Group)
	if err != nil {
		return change{}, err
	}
	m := pathMove{from: join(dir, ch.Name), to: join(dir, name)}
	m.bare = m.to
	c := change{channels: map[channel.Key]pathMove{key: m}}
	if !s.readable(m.from) || !s.readable(m.to) {
		c.rebind = addRebind(c.rebind, ch.Name, key)
	}
	return c, nil
}

// movePaths returns the change of the move of the channels keys to the folder to, or to
// the top for nil, with each index that a moved channel takes along, as snap sees it. A
// bare reference to a channel that the move puts in a folder takes the channel's new
// path. When Arc cannot read that path, the reference keeps its text and takes the
// unreadable_path note.
func (s *Service) movePaths(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []channel.Key,
	to *group.Key,
) (change, error) {
	moves := make(map[channel.Key]*group.Key, len(keys))
	for _, k := range keys {
		moves[k] = to
	}
	moving, err := s.cfg.Channel.Moving(ctx, snap, moves)
	if err != nil {
		return change{}, err
	}
	var channels []channel.Channel
	if err = s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(slices.Collect(maps.Keys(moving))...)).
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return change{}, err
	}
	dirs := make(map[group.Key]string)
	dirOf := func(k *group.Key) (string, error) {
		if k == nil {
			return "", nil
		}
		if d, ok := dirs[*k]; ok {
			return d, nil
		}
		d, err := folderPath(ctx, snap, k)
		dirs[*k] = d
		return d, err
	}
	c := change{channels: make(map[channel.Key]pathMove, len(channels))}
	for _, ch := range channels {
		from, err := dirOf(ch.Group)
		if err != nil {
			return change{}, err
		}
		next, err := dirOf(moving[ch.Key()])
		if err != nil {
			return change{}, err
		}
		m := pathMove{from: join(from, ch.Name), to: join(next, ch.Name)}
		if m.from == m.to {
			continue
		}
		if next != "" {
			m.bare = m.to
		}
		c.channels[ch.Key()] = m
	}
	return c, nil
}

// folderPaths returns the change of moving each folder of to to the path that it maps
// to, with every channel and tombstone below it, as snap sees it. dropped holds the
// tombstones that the change deletes instead of moving. A bare reference to a channel
// below takes the channel's new path when the channel stays in a folder. When Arc
// cannot read that path, the reference keeps its text and takes the unreadable_path
// note.
func (s *Service) folderPaths(
	ctx context.Context,
	snap gorp.Snapshot,
	to map[group.Key]string,
	dropped set.Set[channel.Key],
) (change, error) {
	c := change{prefixes: make(map[string]string, len(to))}
	for k, next := range to {
		from, err := folderPath(ctx, snap, &k)
		if err != nil {
			return change{}, err
		}
		if from == next {
			continue
		}
		c.prefixes[from] = next
	}
	if len(c.prefixes) == 0 {
		return change{}, nil
	}
	below, err := s.subtree(ctx, snap, slices.Collect(maps.Keys(to)))
	if err != nil {
		return change{}, err
	}
	tombstones, err := s.cfg.Channel.Tombstones(ctx, snap, below...)
	if err != nil {
		return change{}, err
	}
	paths, err := s.paths(ctx, snap, tombstones)
	if err != nil {
		return change{}, err
	}
	for i, t := range tombstones {
		if dropped.Contains(t.Key) {
			continue
		}
		if next, ok := c.prefixed(paths[i]); ok {
			if c.tombstones == nil {
				c.tombstones = make(map[string]string)
			}
			c.tombstones[paths[i]] = next
		}
	}
	var members []channel.Channel
	if err = s.cfg.Channel.NewRetrieve().
		Where(channel.MatchGroups(below...)).
		Entries(&members).
		Exec(ctx, snap); err != nil {
		return change{}, err
	}
	memberPaths, err := channel.Paths(ctx, snap, members)
	if err != nil {
		return change{}, err
	}
	for i, from := range channel.PathTexts(memberPaths) {
		next, ok := c.prefixed(from)
		if !ok || s.readable(from) {
			continue
		}
		m := pathMove{from: from, to: next}
		if lastSegment(next) != next {
			m.bare = next
		}
		if c.channels == nil {
			c.channels = make(map[channel.Key]pathMove)
		}
		c.channels[members[i].Key()] = m
	}
	return c, nil
}

// subtree returns the keys of groups and of every folder below them, as snap sees them.
// It reads each folder once, as a folder of a stored cycle sits below itself.
func (s *Service) subtree(
	ctx context.Context,
	snap gorp.Snapshot,
	groups []group.Key,
) ([]group.Key, error) {
	all, passed := slices.Clone(groups), set.New(groups...)
	for level := groups; len(level) > 0; {
		var children []group.Group
		if err := s.cfg.Group.NewRetrieve().
			Where(group.MatchParents(group.ResourceIDs(level)...)).
			Entries(&children).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		level = level[:0:0]
		for _, g := range children {
			if !passed.Contains(g.Key) {
				passed.Add(g.Key)
				level = append(level, g.Key)
			}
		}
		all = append(all, level...)
	}
	return all, nil
}

// rebinds returns, sorted, each holder record whose text holds a bare reference that
// Arc binds, at its scope, to one of deleted at a path that Arc cannot read bare, as
// snap sees it. It reads the index, lexes under the caller's lock only the records
// written since the index's stamps, and analyzes only the records whose text holds such
// a name. It reads no path when no text can name one of deleted.
func (s *Service) rebinds(
	ctx context.Context,
	snap gorp.Snapshot,
	deleted []channel.Channel,
) ([]resource.ID, error) {
	deletedNames := make(set.Set[string], len(deleted))
	for _, ch := range deleted {
		deletedNames.Add(ch.Name)
	}
	touched, stamps := s.index.touched(func(refs []string) bool {
		return slices.ContainsFunc(refs, deletedNames.Contains)
	})
	var written []resource.ID
	for t, h := range s.cfg.TextHolders {
		ids, _, err := h.Written(ctx, snap, stamps[t])
		if err != nil {
			return nil, err
		}
		written = append(written, ids...)
	}
	if len(touched) == 0 && len(written) == 0 {
		return nil, nil
	}
	paths, err := channel.Paths(ctx, snap, deleted)
	if err != nil {
		return nil, err
	}
	names := s.unreadableNames(deleted, paths)
	if len(names) == 0 {
		return nil, nil
	}
	candidates := set.New(touched...)
	candidates.Add(written...)
	cfg := s.textConfig()
	var out []resource.ID
	for id := range candidates {
		if found, err := s.rebindsRecord(ctx, snap, cfg, id, names); err != nil {
			return nil, err
		} else if found {
			out = append(out, id)
		}
	}
	slices.SortFunc(out, func(a, b resource.ID) int {
		return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.Key, b.Key))
	})
	return out, nil
}

// rebindsRecord reports whether the text of the holder record id, as snap sees it,
// holds a bare reference that Arc binds to a channel of the keys that names maps its
// name to. It analyzes the text only when a bare reference holds such a name.
func (s *Service) rebindsRecord(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg parser.Config,
	id resource.ID,
	names map[string]set.Set[channel.Key],
) (bool, error) {
	h := s.cfg.TextHolders[id.Type]
	src, ok, err := h.Read(ctx, snap, id)
	if err != nil || !ok {
		return false, err
	}
	refs := text.References(src, cfg)
	if !slices.ContainsFunc(refs, func(r text.Reference) bool {
		_, named := names[r.Name.Head]
		return r.Name.Tail == "" && named
	}) {
		return false, nil
	}
	scopeAt, _, err := h.Analyze(ctx, snap, &resolver.Lookups{}, id, src)
	if err != nil {
		return false, err
	}
	return rebound(ctx, scopeAt, refs, names)
}

// unreadableNames maps the name of each of channels whose path, at the same index in
// paths, Arc cannot read bare to the keys of those channels.
func (s *Service) unreadableNames(
	channels []channel.Channel,
	paths []channel.Path,
) map[string]set.Set[channel.Key] {
	names := make(map[string]set.Set[channel.Key])
	for i, p := range paths {
		if s.readable(channel.PathTexts([]channel.Path{p})[0]) {
			continue
		}
		if names[p.Name] == nil {
			names[p.Name] = make(set.Set[channel.Key])
		}
		names[p.Name].Add(channels[i].Key())
	}
	return names
}

// rebound reports whether a bare reference of refs binds, at its scope, a channel of
// the keys that names maps its name to: a key match, so a local or a parameter of that
// name does not count.
func rebound(
	ctx context.Context,
	scopeAt func(line, column int) *symbol.Symbol,
	refs []text.Reference,
	names map[string]set.Set[channel.Key],
) (bool, error) {
	for _, r := range refs {
		keys, ok := names[r.Name.Head]
		if r.Name.Tail != "" || !ok {
			continue
		}
		ch, _, err := text.Bind(ctx, scopeAt(r.Line, r.Column), r.Name)
		if err != nil {
			return false, err
		}
		if ch != nil && keys.Contains(channel.Key(ch.ID)) {
			return true, nil
		}
	}
	return false, nil
}
