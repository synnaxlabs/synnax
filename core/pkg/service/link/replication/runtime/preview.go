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
	"cmp"
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/remote"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/telem"
)

// Preview returns what a save of rule would change, and what this Core stores of the
// channels that rule would copy. It asks the other Core nothing and changes nothing. It
// returns the errors of replication.Service.Draft.
func (r *Runtime) Preview(
	ctx context.Context,
	rule replication.Rule,
) (replication.Preview, error) {
	var (
		p    replication.Preview
		keys channel.Keys
	)
	if err := r.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		p, keys, err = r.cfg.Replication.Draft(ctx, snap, rule)
		return err
	}); err != nil || len(keys) == 0 {
		return p, err
	}
	usage, err := r.cfg.Framer.DiskUsage(ctx, keys)
	if err != nil {
		return replication.Preview{}, err
	}
	now := telem.Now()
	recent, err := r.cfg.Framer.DiskUsage(
		ctx, keys, now.Add(-telem.Hour).Range(now),
	)
	if err != nil {
		return replication.Preview{}, err
	}
	for _, key := range keys {
		stored := usage.Channels[cesium.ChannelKey(key)]
		p.Size += stored.Size
		p.LastHour += recent.Channels[cesium.ChannelKey(key)].Size
		if stored.Stored.IsZero() {
			continue
		}
		if p.Oldest == nil || stored.Stored.Start < *p.Oldest {
			p.Oldest = &stored.Stored.Start
		}
	}
	return p, nil
}

// PreviewProjects returns where on the other Core the copies of rule would go: one
// entry for each project here with a channel that rule copies, with the Global tier
// first and the others by name. projects takes the place of the projects that a person
// picked for the link, and nil keeps them. PreviewProjects reads the other Core and
// changes nothing. It returns the errors of replication.Service.ResolveDraft, a
// validation error when projects has a project twice or the link leads back to this
// Core, and an error that wraps link.ErrDown when the link is down.
func (r *Runtime) PreviewProjects(
	ctx context.Context,
	rule replication.Rule,
	projects []replication.ProjectPair,
) ([]replication.ProjectPreview, error) {
	if err := replication.CheckProjects(projects); err != nil {
		return nil, err
	}
	p, err := r.cfg.newPlacementOf(ctx, rule.Link, func(
		snap gorp.Snapshot,
	) (replication.Resolution, error) {
		return r.cfg.Replication.ResolveDraft(ctx, snap, rule)
	})
	if err != nil {
		return nil, err
	}
	if len(p.here) == 0 {
		return []replication.ProjectPreview{}, nil
	}
	if projects != nil {
		p.picked = toPairs(projects)
	}
	there := &there{
		Core: remote.NewCore(r.cfg.Link, rule.Link), here: r.cfg.ClusterKey,
	}
	defer there.Close()
	id, err := there.Identity(ctx)
	if err != nil {
		return nil, err
	}
	if id.ClusterKey == there.here {
		return nil, refusal(errSelf)
	}
	held, err := there.holdings(ctx, id.StoreKey)
	if err != nil {
		return nil, err
	}
	if known, ok := r.progress.find(id.ClusterKey); ok && known.isOf(rule.Link) {
		p.paired = known.pairs()
	}
	if err = there.plan(ctx, p, held, p.here); err != nil {
		return nil, err
	}
	return p.previews(), nil
}

// previews returns what the plan of p does with each project of this Core.
func (p *placement) previews() []replication.ProjectPreview {
	byProject := make(map[project.Key]*replication.ProjectPreview)
	in := make(map[channel.Key]*replication.ProjectPreview, len(p.here))
	for _, c := range p.here {
		here := c.path.Project
		v, ok := byProject[here]
		if !ok {
			v = &replication.ProjectPreview{Name: p.nameOf(here), To: p.previewTo(here)}
			if here != (project.Key{}) {
				v.Project = &here
			}
			byProject[here] = v
		}
		v.Channels++
		in[c.Key()] = v
	}
	for _, t := range p.taken {
		for _, ch := range t.channels {
			v := in[ch]
			v.Taken++
			if v.First == nil {
				v.First = &replication.TakenPath{Path: t.path, Reason: t.reason}
			}
		}
	}
	previews := lo.Map(lo.Values(byProject), func(
		v *replication.ProjectPreview, _ int,
	) replication.ProjectPreview {
		return *v
	})
	slices.SortFunc(previews, func(a, b replication.ProjectPreview) int {
		if a.Project == nil || b.Project == nil {
			return cmp.Compare(lo.Ternary(a.Project == nil, 0, 1),
				lo.Ternary(b.Project == nil, 0, 1))
		}
		return cmp.Or(
			cmp.Compare(a.Name, b.Name),
			cmp.Compare(a.Project.String(), b.Project.String()),
		)
	})
	return previews
}

// previewTo returns where the copies of the project with key here go.
func (p *placement) previewTo(here project.Key) replication.ProjectTarget {
	there, found, gone := p.target(here)
	isMade := lo.ContainsBy(p.projects, func(made project.Project) bool {
		return made.Key == there
	})
	switch {
	case gone:
		return replication.ProjectTarget{Variant: replication.GoneProjectTarget{}}
	case !found || isMade:
		return replication.ProjectTarget{
			Variant: replication.MadeProjectTarget{Name: p.nameOf(here)},
		}
	case there == (project.Key{}):
		return replication.ProjectTarget{Variant: replication.GlobalProjectTarget{}}
	default:
		return replication.ProjectTarget{Variant: replication.ExistingProjectTarget{
			Key: there, Name: p.layout.projects[there],
		}}
	}
}
