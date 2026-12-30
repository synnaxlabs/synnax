// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package copy

import (
	"context"
	"slices"
	"sync"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/writer"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

const (
	checkPath           = "/api/v1/connectivity/check"
	channelRetrievePath = "/api/v1/channel/retrieve"
	channelCreatePath   = "/api/v1/channel/create"
	channelDispatchPath = "/api/v1/channel/dispatch"
	groupRetrievePath   = "/api/v1/group/retrieve"
	groupCreatePath     = "/api/v1/group/create"
	projectRetrievePath = "/api/v1/project/retrieve"
	projectCreatePath   = "/api/v1/project/create"
	timesWithDataPath   = "/api/v1/frame/times-with-data"
	deletePath          = "/api/v1/frame/delete"
	// createSize is how many channels one call creates.
	createSize = 500
)

// The messages of the routes of the other Core, with the fields that a copy uses.
type (
	checkResponse struct {
		ClusterKey uuid.UUID `json:"cluster_key"`
	}
	thereChannel struct {
		Key         channel.Key     `json:"key"`
		Name        string          `json:"name"`
		DataType    telem.DataType  `json:"data_type"`
		Description string          `json:"description"`
		Group       *group.Key      `json:"group,omitempty"`
		Project     *project.Key    `json:"project,omitempty"`
		Origin      *channel.Origin `json:"origin,omitempty"`
	}
	channelRetrieveRequest struct {
		Where      *channel.Where `json:"where,omitempty"`
		OriginCore *uuid.UUID     `json:"origin_core,omitempty"`
	}
	channels struct {
		Channels []thereChannel `json:"channels"`
	}
	channelDispatchRequest struct {
		Key     channel.Key      `json:"key"`
		Actions []channel.Action `json:"actions"`
	}
	groupRetrieveRequest struct {
		Where group.Where `json:"where"`
	}
	groups struct {
		Groups []group.Group `json:"groups"`
	}
	projects struct {
		Projects []project.Project `json:"projects"`
	}
	timesWithDataRequest struct {
		Key    channel.Key     `json:"key"`
		Bounds telem.TimeRange `json:"bounds"`
	}
	timesWithDataResponse struct {
		TimeRanges []telem.TimeRange `json:"time_ranges"`
	}
	deleteRequest struct {
		Keys   channel.Keys    `json:"keys"`
		Bounds telem.TimeRange `json:"bounds"`
	}
)

// place returns the place of ch.
func (ch thereChannel) place() group.Sibling {
	at := group.Sibling{Name: ch.Name}
	if ch.Group != nil {
		at.Parent = *ch.Group
	} else {
		at.Project = lo.FromPtr(ch.Project)
	}
	return at
}

// there calls the other Core of a link. It logs in for the first call, and again after
// the session ended. It is safe for concurrent use.
type there struct {
	link    *link.Service
	key     link.Key
	mu      sync.Mutex
	session *link.Session
	// here is the cluster key of this Core.
	here uuid.UUID
}

var _ engine.Remote = (*there)(nil)

func (t *there) open(ctx context.Context) (*link.Session, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.session == nil {
		session, err := t.link.Session(ctx, t.key)
		if err != nil {
			return nil, err
		}
		t.session = session
	}
	return t.session, nil
}

// check forgets session when err says that it ended.
func (t *there) check(session *link.Session, err error) {
	if !errors.IsAny(err, auth.ErrInvalidToken, auth.ErrExpiredToken) {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.session == session {
		t.session = nil
	}
}

// close logs out.
func (t *there) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.session != nil {
		t.session.Close()
		t.session = nil
	}
}

func (t *there) send[RQ, RS any](
	ctx context.Context,
	path string,
	req RQ,
) (res RS, err error) {
	session, err := t.open(ctx)
	if err != nil {
		return res, err
	}
	res, err = session.Send[RQ, RS](ctx, path, req)
	t.check(session, err)
	return res, err
}

// Stream implements engine.Remote.
func (t *there) Stream(
	ctx context.Context,
	path string,
	codec http.Codec,
) (freighter.ClientStream[writer.Request, writer.Response], error) {
	session, err := t.open(ctx)
	if err != nil {
		return nil, err
	}
	stream, err := session.Stream[writer.Request, writer.Response](ctx, path, codec)
	t.check(session, err)
	return stream, err
}

// TimesWithData implements engine.Remote.
func (t *there) TimesWithData(
	ctx context.Context,
	key channel.Key,
	tr telem.TimeRange,
) ([]telem.TimeRange, error) {
	res, err := t.send[timesWithDataRequest, timesWithDataResponse](
		ctx, timesWithDataPath, timesWithDataRequest{Key: key, Bounds: tr},
	)
	return res.TimeRanges, err
}

// DeleteTimeRange implements engine.Remote.
func (t *there) DeleteTimeRange(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
) error {
	_, err := t.send[deleteRequest, struct{}](
		ctx, deletePath, deleteRequest{Keys: keys, Bounds: tr},
	)
	return err
}

// cluster returns the cluster key of the other Core.
func (t *there) cluster(ctx context.Context) (uuid.UUID, error) {
	res, err := t.send[struct{}, checkResponse](ctx, checkPath, struct{}{})
	return res.ClusterKey, err
}

// copies returns the copies of the channels of this Core, by the key here.
func (t *there) copies(ctx context.Context) (map[channel.Key]thereChannel, error) {
	res, err := t.send[channelRetrieveRequest, channels](
		ctx, channelRetrievePath, channelRetrieveRequest{OriginCore: &t.here},
	)
	if err != nil {
		return nil, err
	}
	return lo.KeyBy(
		res.Channels,
		func(ch thereChannel) channel.Key { return ch.Origin.Channel },
	), nil
}

// layout returns the projects and the folders of channels of the other Core.
func (t *there) layout(ctx context.Context) (*layout, error) {
	held, err := t.send[struct{}, projects](ctx, projectRetrievePath, struct{}{})
	if err != nil {
		return nil, err
	}
	folders, err := t.send[groupRetrieveRequest, groups](
		ctx, groupRetrievePath, groupRetrieveRequest{Where: group.Where{
			Scope: &filter.Set[resource.Type]{
				In: []resource.Type{resource.TypeChannel},
			},
		}},
	)
	if err != nil {
		return nil, err
	}
	return newLayout(held.Projects, folders.Groups), nil
}

// siblings returns the channels in the folders with keys in and those in no folder.
func (t *there) siblings(
	ctx context.Context,
	in []group.Key,
) ([]thereChannel, error) {
	where := []channel.Where{{Grouped: new(false)}}
	if len(in) > 0 {
		where = append(where, channel.Where{Groups: in})
	}
	res, err := t.send[channelRetrieveRequest, channels](
		ctx,
		channelRetrievePath,
		channelRetrieveRequest{Where: &channel.Where{Or: where}},
	)
	return res.Channels, err
}

// plan makes p hold what the other Core lacks: the copies of the channels in unknown
// that are not in copies, with their folders and projects, and the new names of the
// copies whose channels have one.
func (t *there) plan(
	ctx context.Context,
	p *placement,
	copies map[channel.Key]thereChannel,
	unknown []copied,
) (err error) {
	if p.layout, err = t.layout(ctx); err != nil {
		return err
	}
	missing := lo.Reject(unknown, func(c copied, _ int) bool {
		return lo.HasKey(copies, c.Key())
	})
	renames := lo.FilterMap(p.here, func(c copied, _ int) (rename, bool) {
		held, ok := copies[c.Key()]
		return rename{held: held, name: c.Name}, ok && held.Name != c.Name
	})
	if len(missing) == 0 && len(renames) == 0 {
		return nil
	}
	in := p.folderKeys(missing)
	for _, r := range renames {
		if folder := r.held.Group; folder != nil {
			in = append(in, *folder)
		}
	}
	siblings, err := t.siblings(ctx, lo.Uniq(in))
	if err != nil {
		return err
	}
	for _, ch := range siblings {
		p.layout.addChannel(ch)
	}
	p.rename(renames)
	for _, c := range missing {
		p.place(c)
	}
	return nil
}

// create makes what p plans. What the other Core refuses goes to the taken paths of p,
// with the channels in it, and create goes on with the rest.
func (t *there) create(ctx context.Context, p *placement) error {
	// refused holds the path and the reason of each project and folder that is not
	// there, by its key.
	refused := make(map[uuid.UUID]TakenPath)
	for _, made := range p.projects {
		_, err := t.send[projects, projects](
			ctx, projectCreatePath, projects{Projects: []project.Project{made}},
		)
		if err != nil && !errors.IsAny(err, validate.ErrValidation, access.ErrDenied) {
			return err
		}
		if err != nil {
			refused[made.Key] = p.refusal(made.Name, err)
			delete(p.layout.projects, made.Key)
		}
	}
	for _, level := range p.folders {
		open := lo.Filter(level, func(g group.Group, _ int) bool {
			above, ok := refused[inside(placeOf(g))]
			if ok {
				refused[g.Key] = above
			}
			return !ok
		})
		if err := halve(open, func(part []group.Group) error {
			_, err := t.send[groups, groups](ctx, groupCreatePath, groups{Groups: part})
			return err
		}, func(g group.Group, err error) {
			refused[g.Key] = p.refusal(p.layout.path(placeOf(g)), err)
		}); err != nil {
			return err
		}
	}
	made := p.channels
	p.channels = nil
	open := lo.Filter(made, func(ch thereChannel, _ int) bool {
		above, ok := refused[inside(ch.place())]
		if ok {
			p.take(above.Path, ch.Origin.Channel, above.Reason)
		}
		return !ok
	})
	return t.createChannels(ctx, p, open)
}

// createChannels creates made, and keeps in p those that the other Core took. It stops
// at the limit of the license there.
func (t *there) createChannels(
	ctx context.Context,
	p *placement,
	made []thereChannel,
) error {
	for part := range slices.Chunk(made, createSize) {
		if err := halve(part, func(part []thereChannel) error {
			if p.unlicensed > 0 {
				p.unlicensed += len(part)
				return nil
			}
			if _, err := t.send[channels, channels](
				ctx, channelCreatePath, channels{Channels: part},
			); err != nil {
				return err
			}
			p.channels = append(p.channels, part...)
			return nil
		}, func(ch thereChannel, err error) {
			if errors.Is(err, license.ErrTooMany) {
				p.unlicensed++
				return
			}
			refusal := p.refusal(p.layout.path(ch.place()), err)
			p.take(refusal.Path, ch.Origin.Channel, refusal.Reason)
		}); err != nil {
			return err
		}
	}
	return nil
}

// halve sends items in one call. When the other Core refuses the call, halve sends each
// half on its own, down to the items at fault, which go to refused.
func halve[T any](
	items []T,
	send func([]T) error,
	refused func(T, error),
) error {
	if len(items) == 0 {
		return nil
	}
	err := send(items)
	if err == nil || !errors.IsAny(err, validate.ErrValidation, license.ErrTooMany) {
		return err
	}
	if len(items) == 1 {
		refused(items[0], err)
		return nil
	}
	middle := len(items) / 2
	if err = halve(items[:middle], send, refused); err != nil {
		return err
	}
	return halve(items[middle:], send, refused)
}

// update gives the copies the names that p plans, and the data type and the description
// of their channels. A copy that does not differ gets no call. A name that the other
// Core refuses goes to the taken paths of p.
func (t *there) update(
	ctx context.Context,
	p *placement,
	copies map[channel.Key]thereChannel,
) error {
	for _, r := range p.renames {
		err := t.edit(ctx, r.held.Key, channel.NewRenameAction(
			channel.RenamePayload{Name: r.name},
		))
		if err != nil && !errors.Is(err, validate.ErrValidation) {
			return err
		}
		if err != nil {
			at := r.held.place()
			at.Name = r.name
			refusal := p.refusal(p.layout.path(at), err)
			p.take(refusal.Path, r.held.Origin.Channel, refusal.Reason)
		}
	}
	for _, ch := range p.here {
		held, ok := copies[ch.Key()]
		if !ok {
			continue
		}
		var edits []channel.Action
		if held.DataType != ch.DataType {
			edits = append(edits, setAction("data_type", ch.DataType))
		}
		if held.Description != ch.Description {
			edits = append(edits, setAction("description", ch.Description))
		}
		if len(edits) == 0 {
			continue
		}
		if err := t.edit(ctx, held.Key, edits...); err != nil {
			return err
		}
	}
	return nil
}

func (t *there) edit(
	ctx context.Context,
	key channel.Key,
	edits ...channel.Action,
) error {
	_, err := t.send[channelDispatchRequest, struct{}](
		ctx, channelDispatchPath, channelDispatchRequest{Key: key, Actions: edits},
	)
	return err
}

func setAction(field string, value any) channel.Action {
	return channel.NewSetAction(channel.SetPayload{Path: []string{field}, Value: value})
}
