// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package replication

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// placed is a rule at one of its targets, with its Except as a set.
type placed struct {
	Rule
	// target is the zero ID for everything.
	target resource.ID
	except set.Set[resource.ID]
}

// byTarget holds the rules of one link by their target. The zero ID stands for the
// whole Core.
type byTarget map[resource.ID]placed

func newByTarget(rules []Rule) byTarget {
	at := make(byTarget, len(rules))
	for _, r := range rules {
		p := placed{Rule: r, except: set.New(r.Except...)}
		if r.Everything {
			at[p.target] = p
		}
		for _, p.target = range r.Targets {
			at[p.target] = p
		}
	}
	return at
}

// holdersOf returns the project and the folders that hold the channel at path.
func holdersOf(path channel.Path) []resource.ID {
	ids := make([]resource.ID, 0, len(path.Folders)+1)
	if path.Project != uuid.Nil() {
		ids = append(ids, project.ResourceID(path.Project))
	}
	for _, g := range path.Folders {
		ids = append(ids, group.ResourceID(g.Key))
	}
	return ids
}

// leavesOut reports whether Except of r, the nearest rule to ch at path, names ch or a
// part between the target and ch. A move can put an entry of Except above the target,
// where it says nothing about the target.
func (r placed) leavesOut(ch channel.Channel, path channel.Path) bool {
	if len(r.except) == 0 {
		return false
	}
	below := append(holdersOf(path), ch.ResourceID())
	if !r.target.IsZero() {
		below = below[slices.Index(below, r.target)+1:]
	}
	return slices.ContainsFunc(below, r.except.Contains)
}

// outcome returns what rules do with ch at path.
func (s *Service) outcome(
	rules byTarget,
	ch channel.Channel,
	path channel.Path,
) (Outcome, Rule) {
	r, ok := channel.Nearest(rules, ch, path)
	if !ok {
		return Outcome{Variant: UncoveredOutcome{}}, Rule{}
	}
	if r.leavesOut(ch, path) {
		return Outcome{Variant: LeftOutOutcome{Rule: r.Key}}, r.Rule
	}
	_, named := rules[ch.ResourceID()]
	if why := s.whyNot(ch, path, named); why != "" {
		return Outcome{Variant: RefusedOutcome{Reason: why}}, r.Rule
	}
	return Outcome{Variant: CopiedOutcome{Rule: r.Key}}, r.Rule
}

// whyNot returns why no rule copies ch at path, and nothing when one can. A rule copies
// a channel that a Core service made only when it names the channel.
func (s *Service) whyNot(ch channel.Channel, path channel.Path, named bool) string {
	switch {
	case s.cfg.IsMetric(ch), s.isInMetrics(path.Folders):
		return "It is a metric of this Core, and metrics stay on their Core."
	case ch.Virtual:
		return "It is virtual, so it has no stored samples."
	case ch.Origin != nil && ch.Origin.Core != s.cfg.ClusterKey:
		return "It is a copy of a channel of another Core. Copy it from that Core."
	case !named && s.cfg.Channel.IsBuiltin(ch.Key()):
		return "Synnax made it for its own work. " +
			"A policy for this channel alone copies it."
	default:
		return ""
	}
}

// isInMetrics reports whether path is in the metrics folder of this Core.
func (s *Service) isInMetrics(path group.Path) bool {
	return slices.ContainsFunc(path, func(g group.Group) bool {
		return g.Key == s.cfg.MetricsFolder()
	})
}

// Copied is a channel that a rule copies.
type Copied struct {
	channel.Channel
	// Path is where the channel sits.
	Path channel.Path
	// Rule is the key of the rule that copies the channel.
	Rule Key
	// Samples is in what detail the other Core gets the samples.
	Samples Samples
}

// Resolution is what the rules of a link copy.
type Resolution struct {
	// Copied are the channels that a rule copies.
	Copied []Copied
	// Stored holds the key of each channel of this Core.
	Stored set.Set[channel.Key]
	// HasRules is false when the link has no rule.
	HasRules bool
	// NamesNothing is true when the link has rules, but all their targets are deleted.
	NamesNothing bool
}

// Resolve returns what the rules of the link with the given key copy, as seen by snap.
func (s *Service) Resolve(
	ctx context.Context,
	snap gorp.Snapshot,
	key link.Key,
) (Resolution, error) {
	stored, err := s.rulesOf(ctx, snap, key)
	if err != nil {
		return Resolution{}, err
	}
	return s.resolve(ctx, snap, stored)
}

// ResolveDraft returns what r alone would copy after a save, as seen by snap. It stores
// nothing. r takes the place of the stored rule of its policy, and the other rules of
// its link keep what they are nearer to. ResolveDraft returns the validation errors
// that a save of r returns.
func (s *Service) ResolveDraft(
	ctx context.Context,
	snap gorp.Snapshot,
	r Rule,
) (Resolution, error) {
	others, own, err := s.draft(ctx, snap, r)
	if err != nil {
		return Resolution{}, err
	}
	if err = s.checkDraft(ctx, snap, r, own); err != nil {
		return Resolution{}, err
	}
	r.Key = uuid.New()
	res, err := s.resolve(ctx, snap, append(others, r))
	res.Copied = lo.Filter(res.Copied, func(c Copied, _ int) bool {
		return c.Rule == r.Key
	})
	return res, err
}

// PreviewPaths returns the path of each channel that r alone would copy after a save,
// as seen by snap: one answer for each of projects, in their order, where nil is the
// Global
// tier. It returns the errors of ResolveDraft.
func (s *Service) PreviewPaths(
	ctx context.Context,
	snap gorp.Snapshot,
	r Rule,
	projects []*project.Key,
) ([]ProjectPaths, error) {
	res, err := s.ResolveDraft(ctx, snap, r)
	if err != nil {
		return nil, err
	}
	paths := make(map[project.Key][]channel.Path)
	for _, c := range res.Copied {
		paths[c.Path.Project] = append(paths[c.Path.Project], c.Path)
	}
	return lo.Map(projects, func(p *project.Key, _ int) ProjectPaths {
		return ProjectPaths{
			Project: p, Paths: channel.PathTexts(paths[lo.FromPtr(p)]),
		}
	}), nil
}

// draft returns the stored rules of the link of r, split into those that stay after a
// save of r and those that r takes the place of.
func (s *Service) draft(
	ctx context.Context,
	snap gorp.Snapshot,
	r Rule,
) (others, own []Rule, err error) {
	stored, err := s.rulesOf(ctx, snap, r.Link)
	others, own = lo.FilterReject(stored, func(o Rule, _ int) bool {
		return o.Policy != r.Policy
	})
	return others, own, err
}

// resolve returns what stored, the rules of one link, copy.
func (s *Service) resolve(
	ctx context.Context,
	snap gorp.Snapshot,
	stored []Rule,
) (Resolution, error) {
	channels, paths, err := s.channels(ctx, snap)
	if err != nil {
		return Resolution{}, err
	}
	res := Resolution{
		Stored:       set.New(channel.KeysFromChannels(channels)...),
		HasRules:     len(stored) > 0,
		NamesNothing: len(stored) > 0 && lo.EveryBy(stored, copiesNothing),
	}
	rules := newByTarget(stored)
	for i, ch := range channels {
		out, r := s.outcome(rules, ch, paths[i])
		if _, ok := out.Variant.(CopiedOutcome); ok {
			res.Copied = append(res.Copied, Copied{
				Channel: ch, Path: paths[i], Rule: r.Key, Samples: r.Samples,
			})
		}
	}
	return res, nil
}

// rulesOf returns the rules of the link with the given key.
func (s *Service) rulesOf(
	ctx context.Context,
	snap gorp.Snapshot,
	key link.Key,
) ([]Rule, error) {
	var rules []Rule
	err := s.NewRetrieve().Where(MatchLinks(key)).Entries(&rules).Exec(ctx, snap)
	return rules, err
}

// channels returns each channel of this Core with its path.
func (s *Service) channels(
	ctx context.Context,
	snap gorp.Snapshot,
) ([]channel.Channel, []channel.Path, error) {
	var channels []channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, nil, err
	}
	paths, err := channel.Paths(ctx, snap, channels)
	return channels, paths, err
}

// Applied returns what the rules of each of links do with each of the channels with
// keys, as seen by snap: the channels in the order of storage, and the links of each
// one in the order of links. It returns an error that wraps query.ErrNotFound when a
// channel does not exist.
func (s *Service) Applied(
	ctx context.Context,
	snap gorp.Snapshot,
	links []link.Key,
	keys ...channel.Key,
) ([]Applied, error) {
	var channels []channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	paths, err := channel.Paths(ctx, snap, channels)
	if err != nil {
		return nil, err
	}
	var rules []Rule
	if err := s.NewRetrieve().
		Where(MatchLinks(links...)).
		Entries(&rules).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	byLink := lo.MapValues(
		lo.GroupBy(rules, func(r Rule) link.Key { return r.Link }),
		func(rules []Rule, _ link.Key) byTarget { return newByTarget(rules) },
	)
	applied := make([]Applied, 0, len(channels)*len(links))
	for i, ch := range channels {
		for _, l := range links {
			out, _ := s.outcome(byLink[l], ch, paths[i])
			applied = append(
				applied, Applied{Channel: ch.Key(), Link: l, Outcome: out},
			)
		}
	}
	return applied, nil
}

// Covers returns those of the channels with keys that a rule of the link with the given
// key copies, as seen by snap. It leaves out a channel that does not exist.
func (s *Service) Covers(
	ctx context.Context,
	snap gorp.Snapshot,
	key link.Key,
	keys ...channel.Key,
) (channel.Keys, error) {
	stored, err := s.rulesOf(ctx, snap, key)
	if err != nil || len(stored) == 0 {
		return nil, err
	}
	var channels []channel.Channel
	if err = s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	paths, err := channel.Paths(ctx, snap, channels)
	if err != nil {
		return nil, err
	}
	rules := newByTarget(stored)
	covered := make(channel.Keys, 0, len(channels))
	for i, ch := range channels {
		out, _ := s.outcome(rules, ch, paths[i])
		if _, ok := out.Variant.(CopiedOutcome); ok {
			covered = append(covered, ch.Key())
		}
	}
	return covered, nil
}

// Draft returns what a save of r would change, as seen by snap, without the sizes, and
// the channels that r would copy. It stores nothing. r takes the place of the stored
// rule of its policy. Draft returns the validation errors that a save of r returns.
func (s *Service) Draft(
	ctx context.Context,
	snap gorp.Snapshot,
	r Rule,
) (Preview, channel.Keys, error) {
	others, own, err := s.draft(ctx, snap, r)
	if err != nil {
		return Preview{}, nil, err
	}
	if err = s.checkDraft(ctx, snap, r, own); err != nil {
		return Preview{}, nil, err
	}
	// A key that no stored rule has tells the channels of r from those of the others.
	r.Key = uuid.New()
	channels, paths, err := s.channels(ctx, snap)
	if err != nil {
		return Preview{}, nil, err
	}
	var (
		now     = newByTarget(slices.Concat(others, own))
		then    = newByTarget(append(others, r))
		changes = make(map[Key]*Change)
		p       Preview
		keys    channel.Keys
	)
	for i, ch := range channels {
		before, today := s.outcome(now, ch, paths[i])
		after, next := s.outcome(then, ch, paths[i])
		_, isCopied := before.Variant.(CopiedOutcome)
		_, stays := after.Variant.(CopiedOutcome)
		if isCopied && !stays {
			p.Stopped++
		}
		if !stays || next.Key != r.Key {
			continue
		}
		keys = append(keys, ch.Key())
		var way Change
		if isCopied {
			way.Rule, way.Samples = &today.Key, &today.Samples
		}
		c, ok := changes[lo.FromPtr(way.Rule)]
		if !ok {
			c = &way
			changes[lo.FromPtr(way.Rule)] = c
		}
		c.Channels++
	}
	for _, c := range changes {
		p.Changes = append(p.Changes, *c)
	}
	// The channels that no rule copies now come first.
	slices.SortFunc(p.Changes, func(a, b Change) int {
		return cmp.Compare(lo.FromPtr(a.Rule).String(), lo.FromPtr(b.Rule).String())
	})
	p.Nearer, err = nearer(ctx, snap, r, others)
	return p, keys, err
}

// checkDraft returns the error that a save of r in place of own returns.
func (s *Service) checkDraft(
	ctx context.Context,
	snap gorp.Snapshot,
	r Rule,
	own []Rule,
) error {
	if err := s.check(ctx, snap, r, own...); err != nil {
		return err
	}
	if _, err := retrieve[link.Key, link.Link](ctx, snap, r.Link); err != nil {
		return validate.PathedError(refused(err, link.ResourceID(r.Link)), "link")
	}
	for i, id := range r.Targets {
		if _, err := targetName(ctx, snap, id); err != nil {
			return validate.PathedError(refused(err, id), "targets", strconv.Itoa(i))
		}
	}
	return nil
}

// refused returns err as the store returns it from a save when err says that the record
// with id does not exist.
func refused(err error, id resource.ID) error {
	if !errors.Is(err, query.ErrNotFound) {
		return err
	}
	return errors.Wrapf(
		validate.ErrValidation, "%s %s does not exist", id.Type, id.Key,
	)
}

// nearer returns the keys of those of rules with a target inside one of r.
func nearer(
	ctx context.Context,
	snap gorp.Snapshot,
	r Rule,
	rules []Rule,
) ([]Key, error) {
	parts, err := partsOf(ctx, snap, lo.FlatMap(
		rules, func(o Rule, _ int) []resource.ID { return o.Targets },
	)...)
	if err != nil {
		return nil, err
	}
	targets := set.New(r.Targets...)
	return lo.FilterMap(rules, func(o Rule, _ int) (Key, bool) {
		return o.Key, slices.ContainsFunc(o.Targets, func(id resource.ID) bool {
			return r.Everything ||
				slices.ContainsFunc(parts[id].holders, targets.Contains)
		})
	}), nil
}

// part is a channel, a folder, or a project that a rule can name.
type part struct {
	// holders are the project and the folders that hold it.
	holders []resource.ID
	// scope is the type of the records in a folder.
	scope resource.Type
}

// partsOf returns the part with each of ids, as seen by snap. It leaves out those that
// do not exist.
func partsOf(
	ctx context.Context,
	snap gorp.Snapshot,
	ids ...resource.ID,
) (map[resource.ID]part, error) {
	var (
		channels channel.Keys
		groups   []group.Key
		projects []project.Key
	)
	for _, id := range ids {
		if id.Type == resource.TypeChannel {
			key, err := channel.ParseKey(id.Key)
			if err != nil {
				return nil, err
			}
			channels = append(channels, key)
			continue
		}
		key, err := resource.ParseUUIDKey(id)
		if err != nil {
			return nil, err
		}
		if id.Type == resource.TypeGroup {
			groups = append(groups, key)
		} else {
			projects = append(projects, key)
		}
	}
	parts := make(map[resource.ID]part, len(ids))
	if err := addChannels(ctx, snap, parts, channels); err != nil {
		return nil, err
	}
	if err := addFolders(ctx, snap, parts, groups); err != nil {
		return nil, err
	}
	stored, err := existing[project.Key, project.Project](ctx, snap, projects)
	if err != nil {
		return nil, err
	}
	for _, p := range stored {
		parts[project.ResourceID(p.Key)] = part{}
	}
	return parts, nil
}

// addChannels adds to parts those of the channels with keys that exist.
func addChannels(
	ctx context.Context,
	snap gorp.Snapshot,
	parts map[resource.ID]part,
	keys channel.Keys,
) error {
	stored, err := existing[channel.Key, channel.Channel](ctx, snap, keys)
	if err != nil {
		return err
	}
	paths, err := channel.Paths(ctx, snap, stored)
	if err != nil {
		return err
	}
	for i, ch := range stored {
		parts[ch.ResourceID()] = part{holders: holdersOf(paths[i])}
	}
	return nil
}

// addFolders adds to parts those of the groups with keys that exist.
func addFolders(
	ctx context.Context,
	snap gorp.Snapshot,
	parts map[resource.ID]part,
	keys []group.Key,
) error {
	stored, err := existing[group.Key, group.Group](ctx, snap, keys)
	if err != nil {
		return err
	}
	paths, err := group.Paths(ctx, snap, lo.Map(
		stored, func(g group.Group, _ int) group.Key { return g.Key },
	)...)
	if err != nil {
		return err
	}
	for _, g := range stored {
		path := paths[g.Key]
		parts[group.ResourceID(g.Key)] = part{
			holders: holdersOf(channel.Path{
				Project: path.Project(), Folders: path[:len(path)-1],
			}),
			scope: g.Scope,
		}
	}
	return nil
}
