// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime

import (
	"context"
	"maps"
	"slices"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// holder is what has a name on the other Core: a folder of channels, or a channel.
type holder struct {
	// folder is the key of the folder, and zero for a channel.
	folder  group.Key
	channel thereChannel
}

// layout is what the other Core holds, as far as copies can meet it.
type layout struct {
	// projects holds the name of each project.
	projects map[project.Key]string
	groups   map[group.Key]group.Group
	held     map[group.Sibling]holder
	// tops holds a project that has each name at its top.
	tops map[string]project.Key
}

func newLayout(projects []project.Project, groups []group.Group) *layout {
	l := &layout{
		projects: make(map[project.Key]string, len(projects)),
		groups:   make(map[group.Key]group.Group, len(groups)),
		held:     make(map[group.Sibling]holder),
		tops:     make(map[string]project.Key),
	}
	for _, p := range projects {
		l.projects[p.Key] = p.Name
	}
	for _, g := range groups {
		l.addFolder(g)
	}
	return l
}

func (l *layout) addFolder(g group.Group) {
	l.groups[g.Key] = g
	l.hold(placeOf(g), holder{folder: g.Key})
}

func (l *layout) addChannel(ch thereChannel) { l.hold(ch.place(), holder{channel: ch}) }

func (l *layout) hold(at group.Sibling, h holder) {
	l.held[at] = h
	if at.Project != (project.Key{}) {
		l.tops[at.Name] = at.Project
	}
}

func (l *layout) rename(ch thereChannel, name string) {
	at := ch.place()
	delete(l.held, at)
	// Another project can have the name too. Then the other Core refuses a Global one.
	if l.tops[at.Name] == at.Project {
		delete(l.tops, at.Name)
	}
	ch.Name = name
	l.addChannel(ch)
}

// placeOf returns the place of g. A parent of an unknown type counts as the top of
// Global.
func placeOf(g group.Group) group.Sibling {
	at := group.Sibling{Name: g.Name}
	if g.Parent == nil {
		return at
	}
	key, err := uuid.Parse(g.Parent.Key)
	if err != nil {
		return at
	}
	if g.Parent.Type == resource.TypeGroup {
		at.Parent = key
	}
	if g.Parent.Type == resource.TypeProject {
		at.Project = key
	}
	return at
}

// inside returns the key of the folder or the project that holds at directly, and the
// zero key at the top of Global.
func inside(at group.Sibling) uuid.UUID {
	if at.Parent != (group.Key{}) {
		return at.Parent
	}
	return at.Project
}

// path returns the names from the project of at down to its own, joined by '.'.
func (l *layout) path(at group.Sibling) string {
	names := []string{at.Name}
	// A Core of 0.62 could store a folder inside itself, so the walk has an end.
	for range l.groups {
		if at.Parent == (group.Key{}) {
			break
		}
		at = placeOf(l.groups[at.Parent])
		names = append(names, at.Name)
	}
	if at.Project != (project.Key{}) {
		names = append(names, l.projects[at.Project])
	}
	slices.Reverse(names)
	return strings.Join(names, ".")
}

// placement is what the start of a copy does on the other Core.
type placement struct {
	// seq is the number of the last commit that the placement reads.
	seq uint64
	// hasRules is false when the link has no policy and only reads samples back.
	hasRules bool
	// namesNothing is true when the link has policies whose targets are all deleted.
	namesNothing bool
	// here are the channels that a policy copies.
	here []copied
	// stored holds the key of each channel of this Core.
	stored set.Set[channel.Key]
	// destination is what holds for all copies there.
	destination replication.Destination
	// core is the cluster key of this Core.
	core uuid.UUID
	// there is the name of the other Core.
	there string
	// names holds the name of each project of this Core.
	names map[project.Key]string
	// picked holds the projects there that a person chose, and paired those that a
	// start found or made before, by the project here.
	picked, paired map[project.Key]project.Key
	layout         *layout
	// projects, folders, channels, and renames are what to make there. Each folder
	// comes after the one that holds it, at the level of its depth.
	projects []project.Project
	folders  [][]group.Group
	channels []thereChannel
	// renames are in the order in which each name is free.
	renames []rename
	taken   []takenPath
	// takenAt holds the index in taken of each path.
	takenAt map[string]int
	// unlicensed counts the channels that the license of the other Core refused.
	unlicensed int
	// isStale is true once the other Core refused something as invalid, though it was
	// free in layout.
	isStale bool
}

// takenPath is a path on the other Core that a copy needs and cannot have.
type takenPath struct {
	// isMissing is true when one of channels has no copy there, so that its samples
	// wait. Otherwise only a name or a description there is old.
	isMissing bool
	// path has the name of its project first. It is that of a folder when the folder
	// cannot be there.
	path string
	// channels are the channels on this Core that cannot use the path.
	channels channel.Keys
	// reason says what has the path, and what a person can do.
	reason string
}

// rename is a new name of a copy on the other Core.
type rename struct {
	held thereChannel
	name string
}

// target returns the project there that gets the channels of the project with key here,
// and the zero key for Global. gone is true when a person must pick another one, and
// found is false when the start must make it.
func (p *placement) target(here project.Key) (there project.Key, found, gone bool) {
	there, found = p.picked[here]
	if !found && here == (project.Key{}) {
		return there, true, false
	}
	if !found {
		there, found = p.paired[here]
	}
	if found {
		_, found = p.layout.projects[there]
		return there, found, !found
	}
	there, found = lo.FindKey(p.layout.projects, p.names[here])
	return there, found, false
}

// nameOf returns the name on the screen of the project with key here.
func (p *placement) nameOf(here project.Key) string {
	if here == (project.Key{}) {
		return "Global"
	}
	return p.names[here]
}

// newPlacement returns a placement of what the policies of the link with key copy,
// which plans nothing yet.
func (c Config) newPlacement(ctx context.Context, key link.Key) (*placement, error) {
	p := &placement{core: c.ClusterKey, takenAt: make(map[string]int)}
	var projects []project.Project
	if err := c.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		var l link.Link
		if err = c.Link.NewRetrieve().
			Where(link.MatchKeys(key)).
			Entry(&l).
			Exec(ctx, snap); err != nil {
			return err
		}
		p.there = l.Name
		if p.destination, err = c.Replication.Destination(ctx, snap, key); err != nil {
			return err
		}
		res, err := c.Replication.Resolve(ctx, snap, key)
		if err != nil {
			return err
		}
		p.hasRules, p.stored, p.seq = res.HasRules, res.Stored, gorp.SeqOf(snap)
		p.namesNothing = res.NamesNothing
		p.here = lo.Map(res.Copied, func(ch replication.Copied, _ int) copied {
			return newCopied(ch)
		})
		return c.Project.NewRetrieve().Entries(&projects).Exec(ctx, snap)
	}); err != nil {
		return nil, err
	}
	p.picked = toPairs(p.destination.Projects)
	p.names = lo.SliceToMap(projects, func(p project.Project) (project.Key, string) {
		return p.Key, p.Name
	})
	return p, nil
}

// isSame reports whether the copy that before started goes on with the channels of p,
// apart from their names, descriptions, and units. A copy keeps its place, so another
// path here only matters while a path there is taken: it can free that one.
func (p *placement) isSame(before *placement) bool {
	return p.hasRules == before.hasRules && p.namesNothing == before.namesNothing &&
		p.destination.From == before.destination.From &&
		p.destination.KeepDeleted == before.destination.KeepDeleted &&
		maps.Equal(p.picked, before.picked) &&
		slices.EqualFunc(p.here, before.here, func(a, b copied) bool {
			return a.Key() == b.Key() && a.every == b.every &&
				a.aggregation == b.aggregation && a.DataType == b.DataType
		}) && (len(before.taken) == 0 || slices.Equal(p.paths(), before.paths()))
}

// isNamed reports whether each channel of p has the name, the description, and the
// units that it has in before, which holds the same channels.
func (p *placement) isNamed(before *placement) bool {
	return slices.EqualFunc(p.here, before.here, func(a, b copied) bool {
		return a.Name == b.Name && a.Description == b.Description &&
			a.Unit == b.Unit && maps.Equal(a.Units, b.Units)
	})
}

// paths returns the path here of each channel to copy.
func (p *placement) paths() []string {
	paths := channel.PathTexts(
		lo.Map(p.here, func(c copied, _ int) channel.Path { return c.path }),
	)
	for i, c := range p.here {
		paths[i] = p.nameOf(c.path.Project) + "." + paths[i]
	}
	return paths
}

// pairs returns the pairs of before, with each project that the start found or made. A
// pair stays when its project is gone there, so that nothing makes the project again.
func (p *placement) pairs() map[project.Key]project.Key {
	pairs := make(map[project.Key]project.Key, len(p.paired))
	maps.Copy(pairs, p.paired)
	for _, c := range p.here {
		here := c.path.Project
		if _, ok := p.picked[here]; ok || here == (project.Key{}) {
			continue
		}
		if there, found, _ := p.target(here); found {
			pairs[here] = there
		}
	}
	return pairs
}

// folderKeys returns the keys of the folders there that the copies of channels pass.
func (p *placement) folderKeys(channels []copied) []group.Key {
	keys := make(set.Set[group.Key])
	for _, c := range channels {
		there, found, _ := p.target(c.path.Project)
		at := group.Sibling{Project: there}
		for _, f := range c.path.Folders {
			at.Name = f.Name
			held, ok := p.layout.held[at]
			if !found || !ok {
				break
			}
			keys.Add(held.folder)
			at = group.Sibling{Parent: held.folder}
		}
	}
	return slices.Collect(maps.Keys(keys))
}

// place plans the copy of c, and the project and the folders that it needs.
func (p *placement) place(c copied) {
	there, found, gone := p.target(c.path.Project)
	if gone {
		p.take(p.nameOf(c.path.Project), c.Key(), "The project for these channels is "+
			"gone on "+p.there+", or the user of the link cannot see it. Pick "+
			"another project for them.")
		return
	}
	if !found {
		there = uuid.New()
		made := project.Project{Key: there, Name: p.names[c.path.Project]}
		p.layout.projects[there] = made.Name
		p.projects = append(p.projects, made)
	}
	at := group.Sibling{Project: there}
	for depth, f := range c.path.Folders {
		at.Name = f.Name
		folder, ok := p.enter(at, depth, c.Key())
		if !ok {
			return
		}
		at = group.Sibling{Parent: folder}
	}
	at.Name = c.Name
	if !p.isFree(at, c.Key(), ", or pick another project for them") {
		return
	}
	made := thereChannel{
		Name:        c.Name,
		DataType:    c.DataType,
		Description: c.Description,
		Origin:      &channel.Origin{Core: p.core, Channel: c.Key()},
		Reduced:     c.isReduced(),
		UnitKey:     c.Unit,
		Units:       c.Units,
	}
	if at.Parent != (group.Key{}) {
		made.Group = &at.Parent
	} else if at.Project != (project.Key{}) {
		made.Project = &at.Project
	}
	p.layout.addChannel(made)
	p.channels = append(p.channels, made)
}

// enter returns the key of the folder at the place at, and plans the folder when it is
// missing. It returns false when the channel with key ch cannot have the folder.
func (p *placement) enter(
	at group.Sibling,
	depth int,
	ch channel.Key,
) (group.Key, bool) {
	if held := p.layout.held[at]; held.folder != (group.Key{}) {
		return held.folder, true
	}
	if !p.isFree(at, ch, ", or pick another project for them") {
		return group.Key{}, false
	}
	made := group.Group{
		Key: uuid.New(), Name: at.Name, Scope: resource.TypeChannel,
	}
	if at.Parent != (group.Key{}) {
		made.Parent = new(group.ResourceID(at.Parent))
	} else if at.Project != (project.Key{}) {
		made.Parent = new(project.ResourceID(at.Project))
	}
	p.layout.addFolder(made)
	for len(p.folders) <= depth {
		p.folders = append(p.folders, nil)
	}
	p.folders[depth] = append(p.folders[depth], made)
	return made.Key, true
}

// rename plans renames. A copy keeps its place, and it keeps its name while something
// else there has the new one. A rename can free the name of an earlier one, so rename
// tries again until nothing more gets free.
func (p *placement) rename(renames []rename) {
	for {
		blocked := lo.Reject(renames, func(r rename, _ int) bool {
			at := r.held.place()
			at.Name = r.name
			if p.clash(at) != "" {
				return false
			}
			p.layout.rename(r.held, r.name)
			p.renames = append(p.renames, r)
			return true
		})
		if len(blocked) == len(renames) {
			break
		}
		renames = blocked
	}
	for _, r := range renames {
		at := r.held.place()
		at.Name = r.name
		p.isFree(
			at, r.held.Origin.Channel,
			". Until then the copy has the name "+r.held.Name,
		)
	}
}

// isFree returns true when nothing there stops a name at the place at. Otherwise the
// channel with key ch cannot have the path, and help ends what a person can do.
func (p *placement) isFree(at group.Sibling, ch channel.Key, help string) bool {
	why := p.clash(at)
	if why != "" {
		p.take(p.layout.path(at), ch, why+" Rename or move it on "+p.there+help+".")
	}
	return why == ""
}

// clash returns what stops a name at the place at, and nothing for a free one. A name
// at the top of Global is at the top of no project.
func (p *placement) clash(at group.Sibling) string {
	held, ok := p.layout.held[at]
	switch {
	case ok && held.folder != (group.Key{}):
		return "A folder has this path."
	case ok && held.channel.Origin == nil:
		return "A channel of " + p.there + " has this path."
	case ok && held.channel.Origin.Core != p.core:
		return "The copy of a channel of another Core has this path."
	case ok && !p.stored.Contains(held.channel.Origin.Channel):
		return "The copy of a channel that this Core no longer has is at this path."
	case ok:
		return "The copy of another channel of this Core has this path."
	case at.Parent != (group.Key{}):
		return ""
	case at.Project != (project.Key{}):
		if _, ok = p.layout.held[group.Sibling{Name: at.Name}]; ok {
			return "Global has this name at its top, so no project can use it."
		}
	default:
		if in, ok := p.layout.tops[at.Name]; ok {
			return "The project " + p.layout.projects[in] +
				" has this name at its top, so Global cannot use it."
		}
	}
	return ""
}

// refusal returns the taken path of what the other Core refused with err, and sets
// isStale when another look at that Core can help.
func (p *placement) refusal(path string, err error) takenPath {
	p.isStale = p.isStale || errors.Is(err, validate.ErrValidation)
	return takenPath{
		path: path,
		reason: p.there + " refused it: " + err.Error() + ". Change it there, or " +
			"pick another project for them.",
	}
}

// waiting returns the channels that wait for a path.
func (p *placement) waiting() set.Set[channel.Key] {
	waiting := make(set.Set[channel.Key])
	for _, t := range p.taken {
		waiting.Add(t.channels...)
	}
	return waiting
}

// take adds the channel with key ch to those that cannot use path.
func (p *placement) take(path string, ch channel.Key, reason string) {
	if i, ok := p.takenAt[path]; ok {
		p.taken[i].channels = append(p.taken[i].channels, ch)
		return
	}
	p.takenAt[path] = len(p.taken)
	p.taken = append(
		p.taken, takenPath{path: path, channels: channel.Keys{ch}, reason: reason},
	)
}
