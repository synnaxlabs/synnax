// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package retired converts programs that use the time channels of v0.62, which the
// upgrade to v0.63 retires: a time belongs to its data channels, and a program reads it
// with time.of. The package reads no store.
package retired

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// User is a data channel that a retired time channel timed.
type User struct {
	// Key is the key of the data channel.
	Key channel.Key
	// Path is the path of the data channel.
	Path string
	// Last is the time of its last sample, or 0 when it has none.
	Last telem.TimeStamp
}

// Channel is a time channel that goes.
type Channel struct {
	// Key is the key of the time channel.
	Key channel.Key
	// Path is the path that programs name it by.
	Path string
	// Users are the data channels that it timed.
	Users []User
	// Extra is the path of the channel that takes the times that a program writes with
	// no data.
	Extra string
	// Stays is true when the channel only stops timing Users: a task writes it, or it
	// has samples and Users have none. A program can still read and write it. Extra is
	// then its new path, or empty when it keeps Path.
	Stays bool
}

// Source returns the data channel whose times stand in for those of c in a program that
// reads the channels in reads: the user with the lowest key among them, else the user
// with the latest sample, by the lowest key on a tie. It returns false when c has no
// user.
func (c Channel) Source(reads set.Set[channel.Key]) (User, bool) {
	if len(c.Users) == 0 {
		return User{}, false
	}
	return slices.MinFunc(c.Users, func(a, b User) int {
		inA, inB := reads.Contains(a.Key), reads.Contains(b.Key)
		switch {
		case inA && !inB:
			return -1
		case inB && !inA:
			return 1
		case !inA && a.Last != b.Last:
			return cmp.Compare(b.Last, a.Last)
		}
		return cmp.Compare(a.Key, b.Key)
	}), true
}

// Program is an Arc or a calculation.
type Program struct {
	// Sources are the texts of the program: the text of an Arc, the body of each graph
	// function, or the expression of a calculation.
	Sources []channelv1.Source
	// Graph is the graph of a graph Arc, whose function of index i has the body
	// Sources[j] with Index i. It is nil for any other program.
	Graph *graph.Graph
}

// Facts are what Convert knows about the cluster.
type Facts struct {
	// Channels holds each time channel that goes, by its key.
	Channels map[channel.Key]Channel
	// Names resolves the paths of all channels, and still those of Channels.
	Names symbol.Resolver
	// Ambient holds the global symbols beside the channels.
	Ambient []*symbol.Symbol
}

// Site is a place in the converted program.
type Site struct {
	// Source is the index of the text in Program.Sources, or -1 for a graph node.
	Source int
	// Function is the key of the graph function that holds the text, if any.
	Function string
	// Node is the key of the graph node, if any.
	Node string
	// Line counts from 1, and Column counts characters from 0.
	Line, Column int
}

// Read is a read of a retired channel that now takes the time of a data channel.
type Read struct {
	Site
	// Channel is the channel that goes.
	Channel Channel
	// Source is the data channel whose times the program reads now.
	Source User
}

// Apart reports whether the last samples show that Channel also timed another user than
// Source at other times, which the program no longer reads.
func (r Read) Apart() bool {
	return slices.ContainsFunc(r.Channel.Users, r.apart)
}

func (r Read) apart(u User) bool { return u.Last != r.Source.Last }

// other returns a user of Channel besides Source, one that is apart if there is one.
func (r Read) other() (User, bool) {
	if u, ok := lo.Find(r.Channel.Users, r.apart); ok {
		return u, true
	}
	return lo.Find(r.Channel.Users, func(u User) bool { return u.Key != r.Source.Key })
}

// Write is a data channel that a program writes beside its time.
type Write struct {
	User
	// Copy is the path of the channel that the program copies to the data channel in a
	// plain flow, or empty when it writes the data channel in another way.
	Copy string
}

// Stop is a use of a retired channel that Convert leaves in place, so the program does
// not compile until a person changes it.
type Stop struct {
	Site
	// Channel is the channel that goes.
	Channel Channel
	// Input is true when a function takes the channel as an input and only reads it.
	Input bool
	// Writes are the data channels of Channel that the program writes too. With none,
	// the use is one that no replacement fits.
	Writes []Write
	// Source is the data channel whose times stand in for those of Channel.
	Source User
	// Authority are the data channels whose levels a person must set in the place of
	// the level of Channel. It is empty for a use that sets no level.
	Authority []User
}

// Limit is a level that a program gives a data channel and that its time channel, which
// the program does not name, limited in v0.62. No text keeps the lower level, or a
// module that the program imports could raise it. The program compiles, so it goes on.
type Limit struct {
	Site
	// User is the data channel.
	User User
	// Level is the level of User in v0.62 before any call, or -1 when Site is a call.
	Level int
	// Imported is true when the text has Level, but a call in a module that the program
	// imports could raise it in v0.62.
	Imported bool
}

// Result is what Convert made of a program.
type Result struct {
	// Program is the converted program.
	Program Program
	// Parsed is false when a text of the program does not parse. Program is then as it
	// was.
	Parsed bool
	// Reads are the reads that Convert replaced.
	Reads []Read
	// Extra are the retired channels whose writes now go to Channel.Extra. A graph node
	// that writes one still holds its key: move it with Retarget once the new channel
	// has a key.
	Extra []Channel
	// Stops are the uses that stay.
	Stops []Stop
	// Stays are the reads of a channel that stays with fewer times.
	Stays []Stop
	// Limits are the levels that a person must check.
	Limits []Limit
}

// Convert returns program with each use of a channel in facts replaced, as long as the
// meaning stays: a read becomes time.of of a data channel, a level of control authority
// goes to the data channels that the channel timed, and a write goes to Channel.Extra
// when the program writes none of those data channels. When it writes one, each write
// stays, and Result.Stops names it. A channel with no user stays everywhere. Convert
// changes nothing that program holds, and returns the error of a lookup that fails.
func Convert(ctx context.Context, program Program, facts Facts) (Result, error) {
	unchanged := Result{Program: program}
	c := newConverter(facts)
	texts, ok, err := c.readAll(ctx, program)
	if err != nil || !ok {
		return unchanged, err
	}
	nodes := c.nodes(program.Graph)
	use := newUse(texts, nodes)
	levels := newAuthority(texts, nodes)
	res := Result{Program: program, Parsed: true}
	plans := make(map[channel.Key]plan)
	for _, key := range slices.Sorted(maps.Keys(facts.Channels)) {
		ch := facts.Channels[key]
		if p, ok := use.plan(ch); ok {
			p.levels = levels.plan(ch, lo.Filter(ch.Users, func(u User, _ int) bool {
				return use.writes.Contains(u.Key) || levels.sets(u.Key)
			}))
			plans[key] = p
			if p.extra && ch.Extra != "" {
				res.Extra = append(res.Extra, ch)
			}
		}
	}
	res.Program.Sources = slices.Clone(program.Sources)
	outs := make([]rewritten, len(texts))
	for i, t := range texts {
		if outs[i], err = c.convert(ctx, t, plans, levels, &res); err != nil {
			return unchanged, err
		}
		res.Program.Sources[i].Text = outs[i].out
	}
	for i, t := range texts {
		t.move(&res, outs[i])
	}
	if program.Graph != nil {
		g := convertGraph(*program.Graph, nodes, plans, levels, &res)
		for _, src := range res.Program.Sources {
			if src.Form == channelv1.FormBody && src.Index < len(g.Functions) {
				g.Functions[src.Index].Body.Raw = src.Text
			}
		}
		res.Program.Graph = &g
	}
	return res, nil
}

// Held returns the channels that program writes or gives a level when it sets a level,
// and none for another program or for one that does not parse. In v0.62, the time
// channel of a data channel limited the level of the data channel in such a program,
// also when the program does not name the time channel, so Facts.Channels must have the
// time channels of all that Held returns. Held does not use Facts.Channels.
func Held(
	ctx context.Context, program Program, facts Facts,
) (set.Set[channel.Key], error) {
	if !program.setsLevel() {
		return nil, nil
	}
	c := newConverter(facts)
	texts, ok, err := c.readAll(ctx, program)
	if err != nil || !ok {
		return nil, err
	}
	nodes := c.nodes(program.Graph)
	held, levels := newUse(texts, nodes).writes, newAuthority(texts, nodes)
	for key := range levels.entries {
		held.Add(key)
	}
	for _, c := range levels.calls {
		held.Add(c.key)
	}
	// The key of a call for every channel.
	held.Remove(0)
	return held, nil
}

// setsLevel reports whether a text of p can hold an authority block or a call of
// set_authority, or a node of its graph is one.
func (p Program) setsLevel() bool {
	if slices.ContainsFunc(p.Sources, func(src channelv1.Source) bool {
		return strings.Contains(src.Text, "authority")
	}) {
		return true
	}
	if p.Graph == nil {
		return false
	}
	return slices.ContainsFunc(p.Graph.Nodes, func(n graph.Node) bool {
		function, _ := p.Graph.Inputs[n.Key][typeKey].(string)
		return function == setAuthority || function == controlSetAuthority
	})
}

// newConverter returns the converter of programs under facts.
func newConverter(facts Facts) converter {
	c := converter{facts: facts, names: names{Resolver: facts.Names}}
	c.names.extra = make(map[string]*symbol.Symbol, len(facts.Channels))
	for _, ch := range facts.Channels {
		if ch.Extra != "" {
			c.names.extra[ch.Extra] = &symbol.Symbol{
				Name: ch.Extra,
				Kind: symbol.KindChannel,
				Type: types.Chan(types.TimeStamp()),
				ID:   int(ch.Key),
			}
		}
	}
	return c
}

// readAll reads each text of program, or returns false when one does not parse.
func (c converter) readAll(
	ctx context.Context, program Program,
) ([]*source, bool, error) {
	texts := make([]*source, len(program.Sources))
	for i, src := range program.Sources {
		t, ok, err := c.read(ctx, i, src)
		if err != nil || !ok {
			return nil, false, err
		}
		texts[i] = t
	}
	return texts, true, nil
}

// names resolves the channels of Facts and the paths of the channels that the upgrade
// creates.
type names struct {
	symbol.Resolver
	extra map[string]*symbol.Symbol
}

// Resolve implements symbol.Resolver.
func (n names) Resolve(ctx context.Context, name string) (*symbol.Symbol, error) {
	if sym, ok := n.extra[name]; ok {
		return sym, nil
	}
	return n.Resolver.Resolve(ctx, name)
}

// plan is what happens to the uses of a retired channel in one program.
type plan struct {
	channel Channel
	// source is the data channel whose times stand in for those of the channel.
	source User
	// extra is true when the writes go to Channel.Extra.
	extra bool
	// writes are the data channels of the channel that the program writes too.
	writes []Write
	// indirect is true when the program writes the channel, but no use names it as the
	// target of a write, so each use can be one.
	indirect bool
	// levels is what happens to the levels that the program gives the channel.
	levels levelPlan
}

// stays reports whether a use of the channel, which reads it when reads is true, goes
// on with the channel itself.
func (p plan) stays(reads bool) bool {
	return p.channel.Stays && (p.extra || reads && !p.indirect)
}

// use is what a whole program reads and writes.
type use struct {
	reads, writes set.Set[channel.Key]
	// targets holds the channels that a use names as the target of a write.
	targets set.Set[channel.Key]
	// commands holds the channels whose authority a call sets.
	commands set.Set[channel.Key]
	// copies counts the writes of a channel by the path that a plain flow copies to it,
	// with "" for each other write.
	copies map[channel.Key]map[string]int
}

func newUse(texts []*source, nodes []nodeUse) use {
	u := use{
		reads:    make(set.Set[channel.Key]),
		writes:   make(set.Set[channel.Key]),
		targets:  make(set.Set[channel.Key]),
		commands: make(set.Set[channel.Key]),
		copies:   make(map[channel.Key]map[string]int),
	}
	write := func(k channel.Key, from string) {
		u.writes.Add(k)
		u.targets.Add(k)
		if u.copies[k] == nil {
			u.copies[k] = make(map[string]int)
		}
		u.copies[k][from]++
	}
	for _, t := range texts {
		for k := range t.writes {
			u.writes.Add(k)
		}
		for _, s := range t.sites {
			switch s.role {
			case roleWrite:
				write(s.key, s.from)
			case roleCommand:
				u.commands.Add(s.key)
			case roleRead, roleTimeOf:
				u.reads.Add(s.key)
			case roleAuthority:
			default:
			}
		}
	}
	for _, n := range nodes {
		switch n.role {
		case roleWrite:
			write(n.key, "")
		case roleRead, roleTimeOf:
			u.reads.Add(n.key)
		case roleAuthority, roleCommand:
		default:
		}
	}
	return u
}

// plan returns what happens to the uses of ch, or false when they stay.
func (u use) plan(ch Channel) (plan, bool) {
	source, ok := ch.Source(u.reads)
	if !ok {
		return plan{}, false
	}
	p := plan{channel: ch, source: source}
	// A call that sets the authority of a channel counts as a write of it.
	if !u.writes.Contains(ch.Key) || u.onlyCommanded(ch.Key) {
		return p, true
	}
	p.indirect = !u.targets.Contains(ch.Key)
	for _, user := range ch.Users {
		if u.writes.Contains(user.Key) && !u.onlyCommanded(user.Key) {
			p.writes = append(p.writes, Write{User: user, Copy: u.copyOf(user.Key)})
		}
	}
	slices.SortFunc(p.writes, func(a, b Write) int { return cmp.Compare(a.Key, b.Key) })
	p.extra = len(p.writes) == 0 && (!p.indirect || ch.Stays)
	return p, true
}

// onlyCommanded reports whether k counts as written only since a call sets its
// authority.
func (u use) onlyCommanded(k channel.Key) bool {
	return u.commands.Contains(k) && !u.targets.Contains(k)
}

// copyOf returns the path of the one channel that plain flows copy to k, or "" when
// anything else writes k too.
func (u use) copyOf(k channel.Key) string {
	if len(u.copies[k]) != 1 {
		return ""
	}
	for from := range u.copies[k] {
		return from
	}
	return ""
}
