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
	"maps"
	"slices"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
	"golang.org/x/text/unicode/norm"
)

// place is where a channel or a folder sits: the project whose top its path starts at,
// zero for the top of the Core-wide part, and its path as dotted text.
type place struct {
	project project.Key
	path    string
}

// in returns the place of name in the folder at p.
func (p place) in(name string) place {
	p.path = join(p.path, name)
	return p
}

// named reports whether the text of a record of the project reader, zero for a
// Core-wide record, can name p: text names the channels of its own project and the
// Core-wide ones.
func (p place) named(reader project.Key) bool {
	return p.project == uuid.Nil() || p.project == reader
}

// placeMove is a place before and after a change.
type placeMove struct{ from, to place }

// changes is what a change does to the places of channels. It is not safe for
// concurrent use.
type changes struct {
	// channels maps to its move each live channel whose place changes on its own.
	channels map[channel.Key]placeMove
	// folders maps to its move each folder whose place changes. Every channel below it
	// moves with it.
	folders map[group.Key]placeMove
	// tombstones maps the place of each tombstone that the change moves to its new
	// place.
	tombstones map[place]place
	// gone holds each channel in a folder that loses its name.
	gone names
	// read holds each answer of c.of.
	read map[readers]change
}

// readers is the project of a record before and after a change, zero for the Core-wide
// part.
type readers struct{ before, after project.Key }

func (c *changes) equal(o *changes) bool {
	return maps.Equal(c.channels, o.channels) &&
		maps.Equal(c.folders, o.folders) &&
		maps.Equal(c.tombstones, o.tombstones) &&
		maps.EqualFunc(c.gone, o.gone, set.Set[channel.Key].Equal)
}

// empty reports whether c moves nothing.
func (c *changes) empty() bool {
	return len(c.channels) == 0 && len(c.folders) == 0 && len(c.tombstones) == 0
}

// of returns what c does to the paths that the text of a record of r names. It holds
// only the moves from a place that the record can name before c to one that it can name
// after c. Text that names another place stays as it is, so the next compile of the
// record names the path that it lost.
func (c *changes) of(r readers) change {
	if held, ok := c.read[r]; ok {
		return held
	}
	edits := func(m placeMove) bool {
		return m.from.path != m.to.path && m.from.named(r.before) && m.to.named(r.after)
	}
	held := change{
		channels:   make(map[channel.Key]string),
		prefixes:   make(map[string]string),
		tombstones: make(map[string]string),
		gone:       c.gone,
	}
	for k, m := range c.channels {
		if edits(m) {
			held.channels[k] = m.to.path
		}
	}
	for _, m := range c.folders {
		if edits(m) {
			held.prefixes[m.from.path] = m.to.path
		}
	}
	for from, to := range c.tombstones {
		if edits(placeMove{from: from, to: to}) {
			held.tombstones[from.path] = to.path
		}
	}
	if c.read == nil {
		c.read = make(map[readers]change)
	}
	c.read[r] = held
	return held
}

// above returns the move of the folder of c that is closest to the end of path, and the
// place that a channel name in the folder at path takes with it. It returns false when
// c moves no folder of path.
func (c *changes) above(path group.Path, name string) (place, bool) {
	for i, g := range slices.Backward(path) {
		m, ok := c.folders[g.Key]
		if !ok {
			continue
		}
		to := m.to
		for _, below := range path[i+1:] {
			to = to.in(below.Name)
		}
		return to.in(name), true
	}
	return place{}, false
}

// touches returns a function that reports whether a holder whose text holds the
// reference texts refs can take an entry from c, in any project. It reads each ref in
// constant time in the count of channels that c moves.
func (c *changes) touches() func(refs []string) bool {
	moved := make(set.Set[string], len(c.channels)+len(c.tombstones)+len(c.gone))
	for _, m := range c.channels {
		moved.Add(m.from.path)
	}
	for from := range c.tombstones {
		moved.Add(from.path)
	}
	for name := range c.gone {
		moved.Add(name)
	}
	folders := make([]string, 0, len(c.folders))
	for _, m := range c.folders {
		folders = append(folders, m.from.path+".")
	}
	return func(refs []string) bool {
		return slices.ContainsFunc(refs, func(r string) bool {
			return moved.Contains(r) || slices.ContainsFunc(
				folders,
				func(folder string) bool { return strings.HasPrefix(r, folder) },
			)
		})
	}
}

// change is what a change does to the paths that the text of one record names.
type change struct {
	// channels maps to its new path each live channel whose path changes on its own.
	channels map[channel.Key]string
	// prefixes maps the path of each folder whose path changes to its new path. Every
	// channel below it moves with it.
	prefixes map[string]string
	// tombstones maps the path of each tombstone that the change moves to its new path.
	tombstones map[string]string
	// gone holds each channel in a folder that loses its name.
	gone names
}

// empty reports whether c leaves the text of the record as it is, with no note.
func (c change) empty() bool {
	return len(c.channels) == 0 &&
		len(c.prefixes) == 0 &&
		len(c.tombstones) == 0 &&
		len(c.gone) == 0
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

// to returns the new path of ref, which binds ch, or nil when no symbol takes it, as
// text.EditPaths asks.
func (c change) to(ref text.Reference, ch *symbol.Symbol) (string, bool) {
	path := ref.Name.String()
	if ch == nil {
		to, ok := c.tombstones[path]
		return to, ok
	}
	if to, ok := c.channels[channel.Key(ch.ID)]; ok {
		return to, true
	}
	return c.prefixed(path)
}

// join returns the path of name in the folder at path, "" for the top.
func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// placeOf returns the place of the folder at path.
func placeOf(path group.Path) place {
	p := place{project: path.Project()}
	for _, g := range path {
		p = p.in(g.Name)
	}
	return p
}

// folderPlace returns the place of the folder with key, as snap sees it.
func folderPlace(
	ctx context.Context,
	snap gorp.Snapshot,
	key group.Key,
) (place, error) {
	paths, err := group.Paths(ctx, snap, key)
	if err != nil {
		return place{}, err
	}
	return placeOf(paths[key]), nil
}

// parentPlace returns the place that holds the folders whose parent is parent, as snap
// sees it: a folder, the top of a project, or the top of the Core-wide part for nil.
func parentPlace(
	ctx context.Context,
	snap gorp.Snapshot,
	parent *resource.ID,
) (place, error) {
	switch {
	case parent != nil && parent.Type == resource.TypeGroup:
		k, err := group.KeyFromResourceID(*parent)
		if err != nil {
			return place{}, err
		}
		return folderPlace(ctx, snap, k)
	case parent != nil && parent.Type == resource.TypeProject:
		k, err := project.KeyFromResourceID(*parent)
		return place{project: k}, err
	default:
		return place{}, nil
	}
}

// channelEdit is a channel before and after a change.
type channelEdit struct{ prev, next channel.Channel }

// channelPaths returns the change of edits, as snap sees it.
func (s *Service) channelPaths(
	ctx context.Context,
	snap gorp.Snapshot,
	edits ...channelEdit,
) (*changes, error) {
	folders := make(map[group.Key]place)
	at := func(ch channel.Channel) (place, error) {
		if ch.Group == nil {
			return place{project: lo.FromPtr(ch.Project), path: ch.Name}, nil
		}
		folder, ok := folders[*ch.Group]
		if !ok {
			var err error
			if folder, err = folderPlace(ctx, snap, *ch.Group); err != nil {
				return place{}, err
			}
			folders[*ch.Group] = folder
		}
		return folder.in(ch.Name), nil
	}
	c := &changes{channels: make(map[channel.Key]placeMove, len(edits))}
	for _, e := range edits {
		from, err := at(e.prev)
		if err != nil {
			return nil, err
		}
		to, err := at(e.next)
		if err != nil {
			return nil, err
		}
		if from == to {
			continue
		}
		c.channels[e.prev.Key()] = placeMove{from: from, to: to}
		if e.prev.Group != nil && e.prev.Name != e.next.Name {
			if c.gone == nil {
				c.gone = make(names)
			}
			c.gone.add(e.prev)
		}
	}
	return c, nil
}

// renamePaths returns the change of the rename of the channel key to name, as snap sees
// it.
func (s *Service) renamePaths(
	ctx context.Context,
	snap gorp.Snapshot,
	key channel.Key,
	name string,
) (*changes, error) {
	var ch channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	next := ch
	next.Name = norm.NFC.String(name)
	return s.channelPaths(ctx, snap, channelEdit{prev: ch, next: next})
}

// movePaths returns the change of the move of the channels keys to the folder to, or
// for nil out of any folder to the top of the tree of each, as snap sees it.
func (s *Service) movePaths(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []channel.Key,
	to *group.Key,
) (*changes, error) {
	var channels []channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	edits := make([]channelEdit, len(channels))
	for i, ch := range channels {
		edits[i] = channelEdit{prev: ch, next: ch}
		edits[i].next.Group = to
	}
	return s.channelPaths(ctx, snap, edits...)
}

// folderPaths returns the change of moving each folder of to to the place that it maps
// to, with every channel and tombstone below it, as snap sees it. dropped holds the
// tombstones that the change deletes instead of moving.
func (s *Service) folderPaths(
	ctx context.Context,
	snap gorp.Snapshot,
	to map[group.Key]place,
	dropped set.Set[channel.Key],
) (*changes, error) {
	c := &changes{folders: make(map[group.Key]placeMove, len(to))}
	for k, next := range to {
		from, err := folderPlace(ctx, snap, k)
		if err != nil {
			return nil, err
		}
		if from != next {
			c.folders[k] = placeMove{from: from, to: next}
		}
	}
	if len(c.folders) == 0 {
		return c, nil
	}
	below, err := s.subtree(ctx, snap, slices.Collect(maps.Keys(to)))
	if err != nil {
		return nil, err
	}
	tombstones, err := s.cfg.Channel.Tombstones(ctx, snap, below...)
	if err != nil {
		return nil, err
	}
	paths, err := s.paths(ctx, snap, tombstones)
	if err != nil {
		return nil, err
	}
	c.tombstones = make(map[place]place)
	for i, t := range tombstones {
		if dropped.Contains(t.Key) {
			continue
		}
		if next, ok := c.above(paths[i].Folders, t.Name); ok {
			c.tombstones[placeOf(paths[i].Folders).in(t.Name)] = next
		}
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

// names maps channel names to the keys of the channels that hold them.
type names map[string]set.Set[channel.Key]

// add adds ch to n.
func (n names) add(ch channel.Channel) {
	if n[ch.Name] == nil {
		n[ch.Name] = make(set.Set[channel.Key])
	}
	n[ch.Name].Add(ch.Key())
}

// references returns the references of src that hold a name of n without a folder, bare
// or in quotes.
func (n names) references(src string) []text.Reference {
	if len(n) == 0 {
		return nil
	}
	return slices.DeleteFunc(
		text.References(src, parser.Config{}),
		func(r text.Reference) bool {
			_, ok := n[r.Name.String()]
			return !ok
		},
	)
}
