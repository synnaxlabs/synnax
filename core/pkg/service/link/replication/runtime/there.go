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
	"io"
	"slices"
	"sync"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/readback"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/remote"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/writer"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sync/errgroup"
)

const (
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
	thereChannel struct {
		Key         channel.Key     `json:"key"`
		Name        string          `json:"name"`
		DataType    telem.DataType  `json:"data_type"`
		Description string          `json:"description"`
		Group       *group.Key      `json:"group,omitempty"`
		Project     *project.Key    `json:"project,omitempty"`
		Origin      *channel.Origin `json:"origin,omitempty"`
		// UnitKey and Units are the unit and the units of the channel, by key.
		UnitKey channel.UnitKey            `json:"unit_key"`
		Units   map[channel.UnitKey]string `json:"units,omitzero"`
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

// hasLostUnit reports whether here, the channel of ch, lost its unit. No channel goes
// back to having none, so this Core was then rebuilt from a backup without the unit.
func (ch thereChannel) hasLostUnit(here channel.Channel) bool {
	return here.Unit == channel.UnlabeledUnit && here.UnitText() == "" &&
		ch.UnitKey != channel.UnlabeledUnit
}

// mirror returns what gives ch the units of here, and false when ch has them. A copy
// keeps its unit when here lost it.
func (ch thereChannel) mirror(
	here channel.Channel,
) (units channel.MirrorUnitsPayload, needed bool) {
	units = channel.MirrorUnitsPayload{Unit: here.Unit, Units: here.Units}
	if ch.hasLostUnit(here) {
		units.Unit = ch.UnitKey
		units.Units = lo.Assign(
			map[channel.UnitKey]string{ch.UnitKey: ch.Units[ch.UnitKey]}, here.Units,
		)
	}
	for key, text := range units.Units {
		if held, ok := ch.Units[key]; !ok || held != text {
			return units, true
		}
	}
	return units, ch.UnitKey != units.Unit
}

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

// there is the other Core of a link.
type there struct {
	*remote.Core
	// here is the cluster key of this Core.
	here uuid.UUID
	// onSend and onReceive get the bytes of samples that go to the other Core and that
	// come back from it.
	onSend, onReceive func(telem.Size)
}

var (
	_ engine.Remote   = (*there)(nil)
	_ readback.Remote = (*there)(nil)
)

// Stream implements engine.Remote.
func (t *there) Stream(
	ctx context.Context,
	path string,
	codec http.Codec,
) (freighter.ClientStream[writer.Request, writer.Response], error) {
	return t.Core.Stream[writer.Request, writer.Response](
		ctx, path, countedCodec{Codec: codec, count: t.onSend},
	)
}

// Download implements readback.Remote.
func (t *there) Download(
	ctx context.Context,
	path, contentType string,
	req readback.ReadRequest,
) (io.ReadCloser, error) {
	body, err := t.Core.Download(ctx, path, contentType, req)
	if err != nil {
		return nil, err
	}
	return countedBody{ReadCloser: body, count: t.onReceive}, nil
}

// TimesWithData implements engine.Remote and readback.Remote.
func (t *there) TimesWithData(
	ctx context.Context,
	key channel.Key,
	tr telem.TimeRange,
) ([]telem.TimeRange, error) {
	res, err := t.Send[timesWithDataRequest, timesWithDataResponse](
		ctx, timesWithDataPath, timesWithDataRequest{Key: key, Bounds: tr},
	)
	return res.TimeRanges, err
}

// timesOf returns all times for which the other Core stores samples of the copies of
// keys, by the channel here. copies must hold each of keys.
func (t *there) timesOf(
	ctx context.Context,
	copies map[channel.Key]thereChannel,
	keys channel.Keys,
) (map[channel.Key][]telem.TimeRange, error) {
	var (
		mu    sync.Mutex
		times = make(map[channel.Key][]telem.TimeRange, len(keys))
	)
	asks, ctx := errgroup.WithContext(ctx)
	asks.SetLimit(engine.MaxAsks)
	for _, key := range keys {
		asks.Go(func() error {
			ranges, err := t.TimesWithData(ctx, copies[key].Key, telem.TimeRangeMax)
			if err != nil {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			times[key] = ranges
			return nil
		})
	}
	return times, asks.Wait()
}

// DeleteTimeRange implements engine.Remote.
func (t *there) DeleteTimeRange(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
) error {
	_, err := t.Send[deleteRequest, struct{}](
		ctx, deletePath, deleteRequest{Keys: keys, Bounds: tr},
	)
	return err
}

// copies returns the copies of the channels of this Core, by the key here.
func (t *there) copies(ctx context.Context) (map[channel.Key]thereChannel, error) {
	res, err := t.Send[channelRetrieveRequest, channels](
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
	held, err := t.Send[struct{}, projects](ctx, projectRetrievePath, struct{}{})
	if err != nil {
		return nil, err
	}
	folders, err := t.Send[groupRetrieveRequest, groups](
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

// holdings is what the other Core holds, as far as a start of the copy needs it.
type holdings struct {
	// store is the key of its data store, which is another one after a rebuild.
	store string
	// copies holds the copies of the channels of this Core, by the key here.
	copies map[channel.Key]thereChannel
	layout *layout
}

// holdings returns what the other Core holds, whose data store has the key store.
func (t *there) holdings(ctx context.Context, store string) (holdings, error) {
	copies, err := t.copies(ctx)
	if err != nil {
		return holdings{}, err
	}
	l, err := t.layout(ctx)
	if err != nil {
		return holdings{}, err
	}
	return holdings{store: store, copies: copies, layout: l}, nil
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
	res, err := t.Send[channelRetrieveRequest, channels](
		ctx,
		channelRetrievePath,
		channelRetrieveRequest{Where: &channel.Where{Or: where}},
	)
	return res.Channels, err
}

// plan makes p hold what the other Core, which holds held, lacks: the copies of the
// channels in unknown, with their folders and projects, and the new names of the copies
// whose channels have one.
func (t *there) plan(
	ctx context.Context,
	p *placement,
	held holdings,
	unknown []copied,
) error {
	p.layout = held.layout
	missing := lo.Reject(unknown, func(c copied, _ int) bool {
		return lo.HasKey(held.copies, c.Key())
	})
	renames := lo.FilterMap(p.here, func(c copied, _ int) (rename, bool) {
		ch, ok := held.copies[c.Key()]
		return rename{held: ch, name: c.Name}, ok && ch.Name != c.Name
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

// makeCopies makes what the other Core, which holds held, lacks of p, and gives the
// copies there the name, data type, and description of their channel. unknown holds the
// channels whose copy it must make. Something else can take a path after the look at
// held, so makeCopies looks once more when the other Core refuses one.
func (t *there) makeCopies(
	ctx context.Context,
	p *placement,
	held holdings,
	unknown []copied,
) error {
	if err := t.tryCopies(ctx, p, held, unknown); err != nil || !p.isStale {
		return err
	}
	held, err := t.holdings(ctx, held.store)
	if err != nil {
		return err
	}
	made := p.channels
	p.projects, p.folders, p.channels, p.renames = nil, nil, nil, nil
	p.taken, p.takenAt, p.unlicensed = nil, make(map[string]int), 0
	if err = t.tryCopies(ctx, p, held, unknown); err != nil {
		return err
	}
	p.channels = append(made, p.channels...)
	return nil
}

// tryCopies does what makeCopies does, with one look at the other Core.
func (t *there) tryCopies(
	ctx context.Context,
	p *placement,
	held holdings,
	unknown []copied,
) error {
	if err := t.plan(ctx, p, held, unknown); err != nil {
		return err
	}
	if err := t.update(ctx, p, held.copies); err != nil {
		return err
	}
	if err := t.create(ctx, p); err != nil {
		return err
	}
	for i, at := range p.taken {
		p.taken[i].isMissing = lo.SomeBy(at.channels, func(ch channel.Key) bool {
			return !lo.HasKey(held.copies, ch)
		})
	}
	return nil
}

// create makes what p plans. What the other Core refuses goes to the taken paths of p,
// with the channels in it, and create goes on with the rest.
func (t *there) create(ctx context.Context, p *placement) error {
	// refused holds the path and the reason of each project and folder that is not
	// there, by its key.
	refused := make(map[uuid.UUID]takenPath)
	for _, made := range p.projects {
		_, err := t.Send[projects, projects](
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
		if err := halve(open, func(g group.Group) uuid.UUID {
			return inside(placeOf(g))
		}, func(part []group.Group) error {
			_, err := t.Send[groups, groups](ctx, groupCreatePath, groups{Groups: part})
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
			p.take(above.path, ch.Origin.Channel, above.reason)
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
		if err := halve(part, func(ch thereChannel) uuid.UUID {
			return inside(ch.place())
		}, func(part []thereChannel) error {
			if p.unlicensed > 0 {
				p.unlicensed += len(part)
				return nil
			}
			if _, err := t.Send[channels, channels](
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
			p.take(refusal.path, ch.Origin.Channel, refusal.reason)
		}); err != nil {
			return err
		}
	}
	return nil
}

// halve sends items in one call. When the other Core refuses the call, halve sends each
// half on its own, down to the items at fault, which go to refused. What the user of
// the link lacks the right to make in a folder or a project, it lacks for each item
// that has the same key in, so those need one call.
func halve[T any](
	items []T,
	in func(T) uuid.UUID,
	send func([]T) error,
	refused func(T, error),
) error {
	if len(items) == 0 {
		return nil
	}
	err := send(items)
	if errors.Is(err, access.ErrDenied) {
		places := lo.PartitionBy(items, in)
		if len(places) == 1 {
			for _, item := range items {
				refused(item, err)
			}
			return nil
		}
		for _, part := range places {
			if err = halve(part, in, send, refused); err != nil {
				return err
			}
		}
		return nil
	}
	if err == nil || !errors.IsAny(err, validate.ErrValidation, license.ErrTooMany) {
		return err
	}
	if len(items) == 1 {
		refused(items[0], err)
		return nil
	}
	middle := len(items) / 2
	if err = halve(items[:middle], in, send, refused); err != nil {
		return err
	}
	return halve(items[middle:], in, send, refused)
}

// update gives the copies the names that p plans, and the data type and the description
// of their channels. It notes on a copy that gets fewer samples or other values that it
// does, so that no read-back takes them for the samples. A copy that does not differ
// gets no call. A name or a description that the other Core refuses goes to the taken
// paths of p. A data type or a note that it refuses is an error, since the copy cannot
// hold the values then.
func (t *there) update(
	ctx context.Context,
	p *placement,
	copies map[channel.Key]thereChannel,
) error {
	for _, r := range p.renames {
		err := t.edit(ctx, r.held.Key, channel.NewRenameAction(
			channel.RenamePayload{Name: r.name},
		))
		if err != nil && !errors.IsAny(err, validate.ErrValidation, access.ErrDenied) {
			return err
		}
		if err != nil {
			at := r.held.place()
			at.Name = r.name
			refusal := p.refusal(p.layout.path(at), err)
			p.take(refusal.path, r.held.Origin.Channel, refusal.reason)
		}
	}
	for _, ch := range p.here {
		held, ok := copies[ch.Key()]
		if !ok {
			continue
		}
		var edits []channel.Action
		if held.DataType != ch.DataType {
			edits = append(edits, setAction(ch.DataType, "data_type"))
		}
		if held.Description != ch.Description {
			edits = append(edits, setAction(ch.Description, "description"))
		}
		marks := ch.marks(*held.Origin)
		edits = append(edits, marks...)
		if len(edits) == 0 {
			continue
		}
		err := t.edit(ctx, held.Key, edits...)
		if err != nil && (held.DataType != ch.DataType || len(marks) > 0 ||
			!errors.IsAny(err, validate.ErrValidation, access.ErrDenied)) {
			return err
		}
		if err != nil {
			refusal := p.refusal(p.layout.path(held.place()), err)
			p.take(refusal.path, ch.Key(), refusal.reason)
		}
	}
	return nil
}

// mirrorUnits gives the copy of each of channels its units, so that it can hold samples
// in each of them. A copy that has them gets no call. It returns why the other Core
// refused the units, by the channel here.
func (t *there) mirrorUnits(
	ctx context.Context,
	channels []channel.Channel,
	copies map[channel.Key]thereChannel,
) (map[channel.Key]string, error) {
	var (
		mu      sync.Mutex
		refused = make(map[channel.Key]string)
	)
	edits, ctx := errgroup.WithContext(ctx)
	edits.SetLimit(engine.MaxAsks)
	for _, ch := range channels {
		held, ok := copies[ch.Key()]
		if !ok {
			continue
		}
		units, needed := held.mirror(ch)
		if !needed {
			continue
		}
		edits.Go(func() error {
			err := t.edit(ctx, held.Key, channel.NewMirrorUnitsAction(units))
			if !errors.IsAny(err, validate.ErrValidation, access.ErrDenied) {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			refused[ch.Key()] = err.Error()
			return nil
		})
	}
	return refused, edits.Wait()
}

func (t *there) edit(
	ctx context.Context,
	key channel.Key,
	edits ...channel.Action,
) error {
	_, err := t.Send[channelDispatchRequest, struct{}](
		ctx, channelDispatchPath, channelDispatchRequest{Key: key, Actions: edits},
	)
	return err
}

func setAction(value any, path ...string) channel.Action {
	return channel.NewSetAction(channel.SetPayload{Path: path, Value: value})
}

// marks returns what makes origin, that of the copy, say that the copy gets samples in
// the detail d, or nothing when it does.
func (d detail) marks(origin channel.Origin) []channel.Action {
	var (
		edits  []channel.Action
		marked = d.mark(origin)
	)
	if lo.FromPtr(marked.Rate) != lo.FromPtr(origin.Rate) {
		edits = append(edits, setAction(*marked.Rate, "origin", "rate"))
	}
	if marked.Reduced != origin.Reduced {
		edits = append(edits, setAction(true, "origin", "reduced"))
	}
	return edits
}
