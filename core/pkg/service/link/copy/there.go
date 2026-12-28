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
	"strconv"
	"strings"
	"sync"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/writer"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	xuuid "github.com/synnaxlabs/x/uuid"
)

const (
	checkPath           = "/api/v1/connectivity/check"
	channelRetrievePath = "/api/v1/channel/retrieve"
	channelCreatePath   = "/api/v1/channel/create"
	channelDispatchPath = "/api/v1/channel/dispatch"
	groupRetrievePath   = "/api/v1/group/retrieve"
	groupCreatePath     = "/api/v1/group/create"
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

// folder is a folder of copies on the other Core. Its parent has the zero key at the
// top.
type folder struct {
	key, parent group.Key
	name        string
}

// place is a channel here with the folders that hold its copy, from the top down.
type place struct {
	channel.Channel
	folders []folder
}

// in returns the folder that holds the copy.
func (p place) in() group.Key { return p.folders[len(p.folders)-1].key }

// names holds the names that are taken in each folder of the other Core. The zero key
// is the top, with the top of each project: a name at the top of Global is free in all.
type names map[group.Key]set.Set[string]

func (n names) add(in group.Key, name string) {
	if n[in] == nil {
		n[in] = make(set.Set[string])
	}
	n[in].Add(name)
}

// take returns name, or name with the first number that is free in the folder with key
// in, and takes it.
func (n names) take(in group.Key, name string) string {
	free := name
	for i := 1; n[in].Contains(free); i++ {
		free = name + " (" + strconv.Itoa(i) + ")"
	}
	n.add(in, free)
	return free
}

// rename gives the copy with name old in the folder with key in the wanted name, and
// returns the name that it gets. A copy that already has the wanted name with a number
// keeps it while the wanted name is taken.
func (n names) rename(in group.Key, old, wanted string) string {
	n[in].Remove(old)
	if n[in].Contains(wanted) && isNumbered(old, wanted) {
		n.add(in, old)
		return old
	}
	return n.take(in, wanted)
}

// isNumbered reports whether name is wanted with a number, as take makes it.
func isNumbered(name, wanted string) bool {
	number, ok := strings.CutPrefix(name, wanted+" (")
	if !ok {
		return false
	}
	number, ok = strings.CutSuffix(number, ")")
	_, err := strconv.Atoi(number)
	return ok && err == nil
}

// names returns the names in every folder of channels there, those of the channels only
// in the folders with keys in and at the top. held holds the keys of the folders.
func (t *there) names(
	ctx context.Context,
	in []group.Key,
) (taken names, held set.Set[group.Key], err error) {
	res, err := t.send[groupRetrieveRequest, groups](
		ctx, groupRetrievePath, groupRetrieveRequest{Where: group.Where{
			Scope: &filter.Set[resource.Type]{
				In: []resource.Type{resource.TypeChannel},
			},
		}},
	)
	if err != nil {
		return nil, nil, err
	}
	taken, held = make(names), make(set.Set[group.Key])
	for _, g := range res.Groups {
		held.Add(g.Key)
		var parent group.Key
		if g.Parent != nil && g.Parent.Type == resource.TypeGroup {
			if parent, err = group.KeyFromResourceID(*g.Parent); err != nil {
				return nil, nil, err
			}
		}
		taken.add(parent, g.Name)
	}
	siblings, err := t.send[channelRetrieveRequest, channels](
		ctx, channelRetrievePath, channelRetrieveRequest{Where: &channel.Where{
			Or: []channel.Where{{Groups: in}, {Grouped: new(false)}},
		}},
	)
	if err != nil {
		return nil, nil, err
	}
	for _, ch := range siblings.Channels {
		taken.add(lo.FromPtr(ch.Group), ch.Name)
	}
	return taken, held, nil
}

// create makes the copy of each of places, and the folders that the other Core does not
// hold. A name that is taken there gets a number.
func (t *there) create(ctx context.Context, places []place) error {
	taken, held, err := t.names(ctx, lo.Uniq(lo.Map(
		places, func(p place, _ int) group.Key { return p.in() },
	)))
	if err != nil {
		return err
	}
	var missing []group.Group
	for _, p := range places {
		for _, f := range p.folders {
			if held.Contains(f.key) {
				continue
			}
			held.Add(f.key)
			g := group.Group{
				Key:   f.key,
				Name:  taken.take(f.parent, f.name),
				Scope: resource.TypeChannel,
			}
			if f.parent != (group.Key{}) {
				g.Parent = new(group.ResourceID(f.parent))
			}
			missing = append(missing, g)
		}
	}
	if len(missing) > 0 {
		if _, err = t.send[groups, groups](
			ctx, groupCreatePath, groups{Groups: missing},
		); err != nil {
			return err
		}
	}
	for part := range slices.Chunk(places, createSize) {
		if _, err = t.send[channels, channels](
			ctx, channelCreatePath, channels{Channels: lo.Map(
				part, func(p place, _ int) thereChannel {
					return thereChannel{
						Name:        taken.take(p.in(), p.Name),
						DataType:    p.DataType,
						Description: p.Description,
						Group:       new(p.in()),
						Origin: &channel.Origin{
							Core: t.here, Channel: p.Key(),
						},
					}
				},
			)},
		); err != nil {
			return err
		}
	}
	return nil
}

// update gives each of copies the name, data type, and description of its channel in
// here, with one call for each copy that differs. A name that is taken there gets a
// number. Of two channels that swapped their names, one gets its name at the next
// update.
func (t *there) update(
	ctx context.Context,
	here []copied,
	copies map[channel.Key]thereChannel,
) error {
	changed := lo.Filter(here, func(ch copied, _ int) bool {
		held, ok := copies[ch.Key()]
		return ok && (held.Name != ch.Name || held.DataType != ch.DataType ||
			held.Description != ch.Description)
	})
	if len(changed) == 0 {
		return nil
	}
	taken, _, err := t.names(ctx, lo.Uniq(lo.Map(
		changed, func(ch copied, _ int) group.Key {
			return lo.FromPtr(copies[ch.Key()].Group)
		},
	)))
	if err != nil {
		return err
	}
	for _, ch := range changed {
		held := copies[ch.Key()]
		in := lo.FromPtr(held.Group)
		var edits []channel.Action
		if name := taken.rename(in, held.Name, ch.Name); name != held.Name {
			edits = append(edits, channel.NewRenameAction(
				channel.RenamePayload{Name: name},
			))
		}
		if held.DataType != ch.DataType {
			edits = append(edits, setAction("data_type", ch.DataType))
		}
		if held.Description != ch.Description {
			edits = append(edits, setAction("description", ch.Description))
		}
		if len(edits) == 0 {
			continue
		}
		if _, err := t.send[channelDispatchRequest, struct{}](
			ctx, channelDispatchPath, channelDispatchRequest{
				Key: held.Key, Actions: edits,
			},
		); err != nil {
			return err
		}
	}
	return nil
}

func setAction(field string, value any) channel.Action {
	return channel.NewSetAction(channel.SetPayload{Path: []string{field}, Value: value})
}

// placeOf returns the place of the copy of c, whose project has the name project. The
// first folder has the cluster key of this Core as its key, and name as its name. Every
// other key comes from that one, so a folder that people move there stays the folder of
// its channels.
func (t *there) placeOf(c copied, name, project string) place {
	p := place{
		Channel: c.Channel,
		folders: []folder{{key: t.here, name: folderName(name)}},
	}
	add := func(key uuid.UUID, name string) {
		p.folders = append(p.folders, folder{
			key: xuuid.NewV5(t.here, key.String()), parent: p.in(), name: name,
		})
	}
	if c.path.Project != (uuid.UUID{}) {
		add(c.path.Project, folderName(project))
	}
	for _, g := range c.path.Folders {
		add(g.Key, g.Name)
	}
	return p
}

// folderName returns name as a folder of channels can have it. A '.' separates the
// parts of a path.
func folderName(name string) string { return strings.ReplaceAll(name, ".", "_") }
