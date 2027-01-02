// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// MatchPaths returns a filter for the channels at paths. A path is the names of the
// folders from the top of a unit that Retrieve.InUnit gives, then the name of the
// channel, joined by '.', in any normal form. A path that no channel is at, or that
// passes a folder that Retrieve.Allow refuses, matches nothing. Each folder and
// channel of a path matches as storage holds it, also while a commit is in flight: each
// segment reads the folder that holds its name, and the filter checks the folder and
// the name of each channel that it decodes.
func MatchPaths(paths ...string) Filter { return matchPaths(nil, paths...) }

// matchPaths returns the filter of MatchPaths. When known is not nil, it holds the keys
// of the folders found at a path, one for each unit, by the path, so the paths of one
// folder read the folder once. A folder in known skips its read and its access check,
// so one map serves only one snapshot, one Retrieve.Allow, and one
// Retrieve.InUnit.
func matchPaths(known map[string][]group.Key, paths ...string) Filter {
	return func(r Retrieve) gorp.Filter[Key, *Channel] {
		return r.indexes.sibling.FilterFunc(func(ctx gorp.Context) (
			[]group.Sibling,
			error,
		) {
			places := make([]group.Sibling, 0, len(paths))
			for _, p := range paths {
				at, err := r.placesAt(ctx, ctx.Snapshot, normalizeName(p), known)
				if err != nil {
					return nil, err
				}
				places = append(places, at...)
			}
			return places, nil
		})
	}
}

// MatchSiblings returns a filter for the channels at places, each a folder and a name
// in any normal form.
func MatchSiblings(places ...group.Sibling) Filter {
	normal := make([]group.Sibling, len(places))
	for i, p := range places {
		p.Name = normalizeName(p.Name)
		normal[i] = p
	}
	return func(r Retrieve) gorp.Filter[Key, *Channel] {
		return r.indexes.sibling.Filter(normal...)
	}
}

// MatchWithin returns a filter for the channels in any of the groups with keys or in
// any group under them. A key with no group matches nothing. A group that
// Retrieve.Allow refuses matches nothing, and the walk does not go below it. The
// filter reads the groups when the query runs, through the snapshot it reads, and then
// matches as MatchGroups does.
func MatchWithin(keys ...group.Key) Filter {
	return func(r Retrieve) gorp.Filter[Key, *Channel] {
		return r.indexes.group.FilterFunc(func(ctx gorp.Context) ([]group.Key, error) {
			return r.groups.Within(ctx, ctx.Snapshot, r.access.allowed, keys...)
		})
	}
}

// CountWithin returns how many channels each group of keys holds, in the order of keys,
// with the channels of every group under it. It counts only what allowed accepts. A key
// counts zero when it has no group or allowed refuses its group, and the walk does not
// go below a refused group. It reads no channel: the keys come from the index of
// groups, which also gives the keys of a commit in flight, so call it with no
// transaction open, as in DB.WithSnapshot.
func (s *Service) CountWithin(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed func(resource.ID) bool,
	keys ...group.Key,
) ([]uint32, error) {
	var (
		counts = make([]uint32, len(keys))
		// held maps each group to its own channels, since an open group and the groups
		// above it all count them.
		held = make(map[group.Key]uint32)
	)
	for i, key := range keys {
		folders, err := s.cfg.Group.Within(ctx, snap, allowed, key)
		if err != nil {
			return nil, err
		}
		for _, folder := range folders {
			count, ok := held[folder]
			if !ok {
				members, err := s.indexes.group.Get(ctx, snap, folder)
				if err != nil {
					return nil, err
				}
				for _, member := range members {
					if allowed(ResourceID(member)) {
						count++
					}
				}
				held[folder] = count
			}
			counts[i] += count
		}
	}
	return counts, nil
}

// placesAt returns each place that path names, as snap sees the units that r reads: the
// last segment, in each folder at the segments before it. A path of one segment names
// the places at the top that an entry holds.
func (r Retrieve) placesAt(
	ctx context.Context,
	snap gorp.Snapshot,
	path string,
	known map[string][]group.Key,
) ([]group.Sibling, error) {
	parent, name, nested := splitPath(path)
	if !nested {
		tops, err := r.topsAt(ctx, snap, name)
		return lo.Map(tops, func(t top, _ int) group.Sibling { return t.place }), err
	}
	folders, err := r.foldersAt(ctx, snap, parent, known)
	return lo.Map(folders, func(f group.Key, _ int) group.Sibling {
		return group.Sibling{Parent: f, Name: name}
	}), err
}

// foldersAt returns the key of the folder at path in each unit that r reads, as snap
// sees it. It leaves out a folder that r does not allow, or that sits in one. When
// known is not nil, foldersAt reads a path from it before snap, and adds each path that
// it finds a folder at.
func (r Retrieve) foldersAt(
	ctx context.Context,
	snap gorp.Snapshot,
	path string,
	known map[string][]group.Key,
) ([]group.Key, error) {
	if folders, ok := known[path]; ok {
		return folders, nil
	}
	holders, err := r.holdersAt(ctx, snap, path, known)
	if err != nil {
		return nil, err
	}
	var folders []group.Key
	for _, h := range holders {
		key, ok, err := r.folderOf(h)
		if err != nil {
			return nil, err
		}
		if ok {
			folders = append(folders, key)
		}
	}
	if known != nil && len(folders) > 0 {
		known[path] = folders
	}
	return folders, nil
}

// holdersAt returns the entry at path in each unit that r reads, as snap sees it. It
// reads the folders on path as foldersAt does.
func (r Retrieve) holdersAt(
	ctx context.Context,
	snap gorp.Snapshot,
	path string,
	known map[string][]group.Key,
) ([]gorp.Target, error) {
	parent, name, nested := splitPath(path)
	if !nested {
		tops, err := r.topsAt(ctx, snap, name)
		return lo.Map(tops, func(t top, _ int) gorp.Target { return t.holder }), err
	}
	folders, err := r.foldersAt(ctx, snap, parent, known)
	if err != nil {
		return nil, err
	}
	var holders []gorp.Target
	for _, f := range folders {
		holder, found, err := r.indexes.sibling.Holder(
			ctx,
			snap,
			group.Sibling{Parent: f, Name: name},
		)
		if err != nil {
			return nil, err
		}
		if found {
			holders = append(holders, holder)
		}
	}
	return holders, nil
}

// top is an entry at the top of a unit.
type top struct {
	holder gorp.Target
	place  group.Sibling
}

// topsAt returns the entry that holds name at the top of each unit that r reads, as
// snap sees it.
func (r Retrieve) topsAt(
	ctx context.Context,
	snap gorp.Snapshot,
	name string,
) ([]top, error) {
	at := group.Sibling{Name: name}
	if unit := r.access.unit; unit != nil {
		if *unit == uuid.Nil() {
			holder, found, err := r.indexes.sibling.Holder(ctx, snap, at)
			if err != nil || !found {
				return nil, err
			}
			return []top{{holder: holder, place: at}}, nil
		}
		at.Project = *unit
	}
	// The entries that refuse a name at the top of a unit are the ones that a record of
	// the unit can read there.
	clashes, err := r.indexes.sibling.Clashes(ctx, snap, at)
	if err != nil {
		return nil, err
	}
	tops := make([]top, 0, len(clashes))
	for _, c := range clashes {
		place, ok := c.Held.(group.Sibling)
		if !ok {
			return nil, errors.Newf("%s holds a %T among channels", c.Holder, c.Held)
		}
		tops = append(tops, top{holder: c.Holder, place: place})
	}
	return tops, nil
}

// folderOf returns the key of holder, and false when holder is a channel or a folder
// that r does not allow.
func (r Retrieve) folderOf(holder gorp.Target) (group.Key, bool, error) {
	switch holder.Table {
	case tableName:
		return group.Key{}, false, nil
	case string(resource.TypeGroup):
		id := resource.ID{Type: resource.TypeGroup, Key: holder.Key}
		key, err := group.KeyFromResourceID(id)
		if err != nil {
			return group.Key{}, false, err
		}
		return key, r.access.allowed == nil || r.access.allowed(id), nil
	default:
		return group.Key{}, false, errors.Newf(
			"%s %s holds a name among channels",
			holder.Table,
			holder.Key,
		)
	}
}

// splitPath returns the path of the folder of path and its last segment, and false when
// path has one segment.
func splitPath(path string) (parent, name string, nested bool) {
	parent, name, nested = strings.CutLast(path, string(PathSeparator))
	if !nested {
		return "", path, false
	}
	return parent, name, true
}

// Place is a place among channels: a folder, nil for the top level, and a name in it.
type Place struct {
	Group *group.Key
	// Missing holds the names of the folders between Group and Name that do not exist.
	Missing []string
	Name    string
}

// VacantPlace returns the place of a new channel at path in the Core-wide part, with
// _2, _3, and so on after the name when a channel, folder, or tombstone holds it. It
// returns false when a folder on path does not exist.
func (s *Service) VacantPlace(
	ctx context.Context,
	snap gorp.Snapshot,
	path string,
) (Place, bool, error) {
	p, err := s.PlaceAt(ctx, snap, uuid.Nil(), path)
	if errors.Is(err, validate.ErrValidation) {
		// PlaceAt refuses only the name of a folder that does not exist.
		return Place{}, false, nil
	}
	if err != nil || len(p.Missing) > 0 {
		return Place{}, false, err
	}
	if p.Name, err = s.FreeName(ctx, snap, nil, p, nil); err != nil {
		return Place{}, false, err
	}
	return p, true, nil
}

// FreeName returns the name that a new channel can take in place p of project, or of
// the Core-wide part when project is nil: the name of p, or the name with _2, _3, and
// so on when a channel, folder, or tombstone holds it. It removes the spaces at the
// ends of the name, and steps over the names of promised, which are in the form that
// FreeName returns.
func (s *Service) FreeName(
	ctx context.Context,
	snap gorp.Snapshot,
	project *uuid.UUID,
	p Place,
	promised set.Set[string],
) (string, error) {
	p.Name = strings.TrimSpace(normalizeName(p.Name))
	if len(p.Missing) > 0 {
		// Only promised can hold a name in a folder that does not exist.
		name := p.Name
		for i := 2; promised.Contains(name); i++ {
			name = fmt.Sprintf("%s_%d", p.Name, i)
		}
		return name, nil
	}
	at := placeOf(Channel{Name: p.Name, Group: p.Group, Project: project})
	if !promised.Contains(p.Name) {
		held, err := s.placeHeld(ctx, snap, at)
		if err != nil || !held {
			return p.Name, err
		}
	}
	return s.freeName(ctx, snap, at, promised)
}

// PlaceAt returns the place of a new channel at path for a record of unit, a project or
// zero for the Core-wide part. The folders of path that do not exist are in Missing. A
// path that ends in a '.' gives a place with no name. PlaceAt returns a validation
// error when a folder that does not exist has a name that no folder can have.
func (s *Service) PlaceAt(
	ctx context.Context,
	snap gorp.Snapshot,
	unit uuid.UUID,
	path string,
) (Place, error) {
	folder, name, nested := splitPath(normalizeName(path))
	p := Place{Name: name}
	r := s.NewRetrieve().InUnit(unit)
	for nested {
		folders, err := r.foldersAt(ctx, snap, folder, nil)
		if err != nil {
			return Place{}, err
		}
		if len(folders) > 0 {
			p.Group = &folders[0]
			break
		}
		folder, name, nested = splitPath(folder)
		if name == "" {
			return Place{}, validate.Errorf("a folder in '%s' has no name", path)
		}
		if err := checkSegment(name); err != nil {
			return Place{}, err
		}
		p.Missing = append(p.Missing, name)
	}
	slices.Reverse(p.Missing)
	return p, nil
}

// MakeFolders returns the folder of a new channel at path for a record of unit, a
// project or zero for the Core-wide part. It creates the folders of path that do not
// exist: each one below the folder before it, and the first at the top of unit when no
// folder is above it.
func (w Writer) MakeFolders(
	ctx context.Context,
	unit uuid.UUID,
	path string,
) (*group.Key, error) {
	at, err := w.svc.PlaceAt(ctx, w.tx, unit, path)
	if err != nil {
		return nil, err
	}
	folders := w.svc.cfg.Group.NewWriter(w.tx)
	for _, name := range at.Missing {
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		switch {
		case at.Group != nil:
			g.Parent = new(group.ResourceID(*at.Group))
		case unit != uuid.Nil():
			g.Parent = &resource.ID{Type: resource.TypeProject, Key: unit.String()}
		}
		if err := folders.Create(ctx, &g); err != nil {
			return nil, err
		}
		at.Group = &g.Key
	}
	return at.Group, nil
}

// Path is where a channel sits: the folders from the top down to its folder, then its
// name.
type Path struct {
	// Project is the project that holds the channel, or zero for the Core-wide part.
	Project uuid.UUID
	Folders group.Path
	Name    string
}

// PathTexts returns the text of each of paths: the names of its folders and of its
// channel, joined by '.'. The texts share one allocation.
func PathTexts(paths []Path) []string {
	n := 0
	for _, p := range paths {
		n += len(p.Name) + len(p.Folders)
		for _, g := range p.Folders {
			n += len(g.Name)
		}
	}
	var b strings.Builder
	b.Grow(n)
	ends := make([]int, len(paths))
	for i, p := range paths {
		for _, g := range p.Folders {
			b.WriteString(g.Name)
			b.WriteByte(PathSeparator)
		}
		b.WriteString(p.Name)
		ends[i] = b.Len()
	}
	all, start := b.String(), 0
	texts := make([]string, len(paths))
	for i, end := range ends {
		texts[i], start = all[start:end], end
	}
	return texts
}

// Paths returns the path of each of channels, as seen by snap. Channels in one folder
// share one group.Path.
func Paths(
	ctx context.Context,
	snap gorp.Snapshot,
	channels []Channel,
) ([]Path, error) {
	var keys []group.Key
	for _, ch := range channels {
		if ch.Group != nil {
			keys = append(keys, *ch.Group)
		}
	}
	folders, err := group.Paths(ctx, snap, lo.Uniq(keys)...)
	if err != nil {
		return nil, err
	}
	paths := make([]Path, len(channels))
	for i, ch := range channels {
		paths[i].Name = ch.Name
		switch {
		case ch.Group != nil:
			paths[i].Folders = folders[*ch.Group]
			paths[i].Project = paths[i].Folders.Project()
		case ch.Project != nil:
			paths[i].Project = *ch.Project
		}
	}
	return paths, nil
}

// PathRename returns how text that a Core wrote while a bare name read a channel in any
// folder reads each channel name (channelv1.PathRename). channels holds each channel
// that snap holds.
func PathRename(
	ctx context.Context,
	snap gorp.Snapshot,
	channels []Channel,
) (*channelv1.Renames, error) {
	texts := make(map[Key]channelv1.TextChannel, len(channels))
	var folded []Channel
	for _, c := range channels {
		texts[c.Key()] = channelv1.TextChannel{Name: c.Name, DataType: c.DataType}
		if c.Group != nil {
			folded = append(folded, c)
		}
	}
	return pathRename(ctx, snap, texts, folded)
}

// ImportRename returns how text in a file from a Core that read a bare name as a
// channel in any folder reads each channel name of channels. channels holds each
// channel that snap holds, in key order. The keys of such a file are another Core's, so
// they cannot pick between channels of one name. A name that one channel holds reads
// it, and a rewrite writes its path as PathRename does. A name that several channels
// hold keeps its text: it binds the top-level channel of the name, or else one of its
// channels in folders only so that the text analyzes, and gets no path.
func ImportRename(
	ctx context.Context,
	snap gorp.Snapshot,
	channels []Channel,
) (*channelv1.Renames, error) {
	holders := make(map[string][]Channel)
	for _, c := range channels {
		holders[c.Name] = append(holders[c.Name], c)
	}
	texts := make(map[Key]channelv1.TextChannel, len(holders))
	var folded []Channel
	for _, hs := range holders {
		c, ok := lo.Find(hs, func(c Channel) bool { return c.Group == nil })
		if !ok {
			c = hs[len(hs)-1]
		}
		texts[c.Key()] = channelv1.TextChannel{Name: c.Name, DataType: c.DataType}
		if len(hs) == 1 && c.Group != nil {
			folded = append(folded, c)
		}
	}
	return pathRename(ctx, snap, texts, folded)
}

// pathRename returns the renames of texts in which each channel of folded reads its
// path.
func pathRename(
	ctx context.Context,
	snap gorp.Snapshot,
	texts map[Key]channelv1.TextChannel,
	folded []Channel,
) (*channelv1.Renames, error) {
	paths, err := Paths(ctx, snap, folded)
	if err != nil {
		return nil, err
	}
	byKey := make(map[Key]string, len(folded))
	for i, path := range PathTexts(paths) {
		byKey[folded[i].Key()] = path
	}
	return channelv1.PathRename(texts, byKey), nil
}

// Visible reports whether a subject that allowed accepts can see each folder of p.
func (p Path) Visible(allowed func(resource.ID) bool) bool {
	return lo.EveryBy(p.Folders, func(g group.Group) bool {
		return allowed(g.ResourceID())
	})
}

// KeysByPaths returns the key of the channel at each of paths, as a subject that
// allowed accepts sees snap, or as anyone sees it when allowed is nil. A path is the
// names of the folders from the top level down and the name of the channel, joined by
// '.', so a path with no '.' is a channel at the top level. The top level is the one of
// the Core-wide part and of project, or of every project when project is nil. Names
// compare in NFC. A channel that allowed refuses is missing, and so is a path through a
// folder that it refuses. The first missing path returns a query.ErrNotFound error that
// names the paths of the channels of its last name that the subject can see. A path at
// which the subject can see channels in several projects returns a
// query.ErrMultipleFound error that names those projects.
func (s *Service) KeysByPaths(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed func(resource.ID) bool,
	project *uuid.UUID,
	paths []string,
) (Keys, error) {
	allowed = allowAll(allowed)
	keys := make(Keys, 0, len(paths))
	for _, path := range paths {
		q := s.NewRetrieve().Allow(allowed)
		if project != nil {
			q = q.InUnit(*project)
		}
		var found []Channel
		if err := q.Where(MatchPaths(path)).
			Entries(&found).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		found = lo.Filter(found, func(ch Channel, _ int) bool {
			return allowed(ch.ResourceID())
		})
		if len(found) == 0 {
			return nil, s.notFound(ctx, snap, allowed, path)
		}
		if len(found) > 1 {
			return nil, multipleFound(ctx, snap, allowed, path, found)
		}
		keys = append(keys, found[0].Key())
	}
	return keys, nil
}

// notFound returns the query.ErrNotFound error of path, which names the path and the
// project of each channel of its last name that a subject that allowed accepts can see.
func (s *Service) notFound(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed func(resource.ID) bool,
	path string,
) error {
	name := path[strings.LastIndexByte(path, PathSeparator)+1:]
	var named []Channel
	if err := s.NewRetrieve().
		Where(MatchNames(normalizeName(name))).
		Entries(&named).
		Exec(ctx, snap); err != nil {
		return err
	}
	named = lo.Filter(named, func(ch Channel, _ int) bool {
		return allowed(ch.ResourceID())
	})
	paths, err := Paths(ctx, snap, named)
	if err != nil {
		return err
	}
	paths = lo.Filter(paths, func(p Path, _ int) bool { return p.Visible(allowed) })
	seen, err := PlaceTexts(ctx, snap, allowed, paths)
	if err != nil {
		return err
	}
	if len(seen) == 0 {
		return query.Newf(query.ErrNotFound, "channel %s does not exist", path)
	}
	slices.Sort(seen)
	return query.Newf(
		query.ErrNotFound,
		"channel %s does not exist. Did you mean %s?",
		path,
		strings.Join(seen, ", "),
	)
}
