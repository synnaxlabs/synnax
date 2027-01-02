// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package channel exposes channels to clients of the Core API.
package channel

import (
	"context"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/codec"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the channel API service.
type ServiceConfig struct {
	// DB opens the snapshots that codec lookups read.
	//
	// [REQUIRED]
	DB *gorp.DB
	// RBAC checks whether the subject can retrieve the calculation of each channel that
	// a create returns, and which channels a delete by path finds.
	//
	// [REQUIRED]
	RBAC *rbac.Service
	// Channel stores and retrieves channels.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Calculation finds the calculation that writes each channel.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// Holders maps the holder of each use to the record it stands for, so a use that a
	// task's records hold names the task.
	//
	// [REQUIRED]
	Holders *taskconfig.Holders
	// TaskPoints finds the points of each use that a task holds.
	//
	// [REQUIRED]
	TaskPoints taskconfig.PointsFunc
	// Impact applies channel deletes and the changes they make to the records that hold
	// the channels.
	//
	// [REQUIRED]
	Impact *impact.Service
	// Tree applies dispatched actions and heals the tombstones at the new paths that
	// they give.
	//
	// [REQUIRED]
	Tree *tree.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Calculation = override.Nil(c.Calculation, other.Calculation)
	c.Holders = override.Nil(c.Holders, other.Holders)
	c.TaskPoints = override.Nil(c.TaskPoints, other.TaskPoints)
	c.Impact = override.Nil(c.Impact, other.Impact)
	c.Tree = override.Nil(c.Tree, other.Tree)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("rbac", c.RBAC)
	v.NotNil("channel", c.Channel)
	v.NotNil("calculation", c.Calculation)
	v.NotNil("holders", c.Holders)
	v.NotNil("task_points", c.TaskPoints)
	v.NotNil("impact", c.Impact)
	v.NotNil("tree", c.Tree)
	return v.Error()
}

// Service is the central service for all things Channel related.
type Service struct {
	db           *gorp.DB
	access       *rbac.Service
	internal     *channel.Service
	calculations *calculation.Service
	holders      *taskconfig.Holders
	taskPoints   taskconfig.PointsFunc
	impact       *impact.Service
	tree         *tree.Service
}

func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		db:           cfg.DB,
		access:       cfg.RBAC,
		internal:     cfg.Channel,
		calculations: cfg.Calculation,
		holders:      cfg.Holders,
		taskPoints:   cfg.TaskPoints,
		impact:       cfg.Impact,
		tree:         cfg.Tree,
	}, nil
}

var _ codec.ChannelResolver = (*Service)(nil)

// RetrieveDataTypes implements codec.ChannelResolver, resolving the data types of the
// channels with the given keys so that a dynamic framer codec can resolve channel
// metadata through the API layer. Resolution intentionally bypasses access control, as
// it runs on the per-frame encode/decode hot path.
func (s *Service) RetrieveDataTypes(
	ctx context.Context,
	keys channel.Keys,
) ([]telem.DataType, error) {
	var channels []channel.Channel
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.internal.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			Entries(&channels).
			Exec(ctx, snap)
	}); err != nil {
		return nil, err
	}
	dataTypes := make(map[channel.Key]telem.DataType, len(channels))
	for _, ch := range channels {
		dataTypes[ch.Key()] = ch.DataType
	}
	return lo.Map(keys, func(k channel.Key, _ int) telem.DataType {
		return dataTypes[k]
	}), nil
}

// RetrieveName implements codec.ChannelResolver, resolving the name of the channel with
// the given key, returning an empty string if no channel with the key exists.
func (s *Service) RetrieveName(ctx context.Context, key channel.Key) string {
	var ch channel.Channel
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.internal.NewRetrieve().
			Where(channel.MatchKeys(key)).
			Entry(&ch).
			Exec(ctx, snap)
	}); err != nil {
		return ""
	}
	return ch.Handle
}

// CreateRequest is a request to create a Channel in the cluster.
type CreateRequest struct {
	// Channels is a template for the Channels to create.
	Channels []Channel `json:"channels"`
	// RetrieveIfExists returns the channel at the path of a template in place of the
	// error that its handle is taken.
	RetrieveIfExists bool `json:"retrieve_if_exists"`
	// refused is the validation error for the first channel whose body was an index or
	// named one. A decode sets it, and Create returns it.
	refused error
}

// CreateResponse is the response returned after a set of channels have
// successfully been created in the cluster.
type CreateResponse struct {
	Channels []Channel `json:"channels"`
}

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns, so a create that returns an existing channel needs
// retrieve on it.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Channels, func(ch Channel, _ int) resource.ID {
		return channel.ResourceID(ch.Key)
	})
}

// Replay reads back the channels of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, channel.Key] {
	return bind.Replay[CreateResponse, channel.Key]{
		Index: s.internal.Idempotency(),
		Keys: func(res CreateResponse) []channel.Key {
			return lo.Map(
				res.Channels,
				func(ch Channel, _ int) channel.Key { return ch.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[channel.Key],
		) (CreateResponse, error) {
			var channels []channel.Channel
			if err := s.internal.NewRetrieve().
				Where(channel.MatchKeys(rec.Keys...)).
				Entries(&channels).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			return s.respond(ctx, tx, channels)
		},
	}
}

// Create creates the channels of the request in tx. A create at the path of a deleted
// channel moves the links of displays to the new channel, so it needs update on each
// display.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if req.refused != nil {
		return CreateResponse{}, req.refused
	}
	stored, err := s.translateBackward(req.Channels)
	if err != nil {
		return CreateResponse{}, err
	}
	var opts []channel.CreateOption
	if req.RetrieveIfExists {
		opts = append(opts, channel.RetrieveIfExists())
	}
	if err = s.internal.NewWriter(tx).CreateMany(ctx, &stored, opts...); err != nil {
		return CreateResponse{}, err
	}
	return s.respond(ctx, tx, stored)
}

// respond returns the response to a create of stored.
func (s *Service) respond(
	ctx context.Context,
	tx gorp.Tx,
	stored []channel.Channel,
) (CreateResponse, error) {
	calcs, err := s.calculations.Outputs(ctx, tx, channel.VirtualKeys(stored)...)
	if err != nil {
		return CreateResponse{}, err
	}
	enforcer := s.access.NewEnforcer(tx)
	shown, err := s.shown(calcs, func(ids []resource.ID) (bool, error) {
		err := enforcer.Enforce(ctx, access.Request{
			Subject: auth.GetSubject(ctx),
			Action:  access.ActionRetrieve,
			Objects: ids,
		})
		if errors.Is(err, access.ErrDenied) {
			return false, nil
		}
		return err == nil, err
	})
	if err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{Channels: s.translateForward(stored, calcs, shown)}, nil
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the channels that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, channel.ResourceID)
}

// Retrieve retrieves the channels that the request selects and that the subject can
// retrieve. A channel that the top level of Where names by exact name or path, or that
// an or of key, name, and path lookups names, needs retrieve, as a named key does,
// whatever else the request holds. A project that the subject cannot retrieve fails as
// one that does not exist.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	resChannels, err := s.retrieve(ctx, snap, req)
	if err != nil {
		return RetrieveResponse{}, err
	}
	// The embedded snapshot converts to an interface with no allocation.
	calcs, err := s.calculations.Outputs(
		ctx,
		snap.Snapshot,
		channel.VirtualKeys(resChannels)...,
	)
	if err != nil {
		return RetrieveResponse{}, err
	}
	var shown map[channel.Key]calculation.Calculation
	if len(calcs) > 0 {
		if shown, err = s.shown(calcs, allowedIn(snap)); err != nil {
			return RetrieveResponse{}, err
		}
	}
	res := RetrieveResponse{
		Channels: s.translateForward(resChannels, calcs, shown),
		Seq:      snap.Seq(),
	}
	if req.IncludePath {
		if err = fillPaths(ctx, snap, resChannels, res.Channels); err != nil {
			return RetrieveResponse{}, err
		}
	}
	if req.IncludeUses {
		if err = s.fillUses(ctx, snap, res.Channels); err != nil {
			return RetrieveResponse{}, err
		}
	}
	return res, nil
}

// fillPaths sets the path of each of channels, the API forms of stored, when the
// subject can retrieve every folder on it.
func fillPaths(
	ctx context.Context,
	snap bind.Snapshot,
	stored []channel.Channel,
	channels []Channel,
) error {
	paths, err := channel.Paths(ctx, snap, stored)
	if err != nil {
		return err
	}
	// Each folder is checked once, though many paths pass it.
	checked, allowed := make(set.Set[group.Key]), make(set.Set[group.Key])
	visible := func(g group.Group) bool {
		if !checked.Contains(g.Key) {
			checked.Add(g.Key)
			if snap.Allowed(g.ResourceID()) {
				allowed.Add(g.Key)
			}
		}
		return allowed.Contains(g.Key)
	}
	text := channel.PathTexts(paths)
	for i, p := range paths {
		if lo.EveryBy(p.Folders, visible) {
			channels[i].Path = &text[i]
		}
	}
	return nil
}

// useHolder is a record that holds uses.
type useHolder struct {
	points  map[channel.Key][]taskconfig.Point
	id      resource.ID
	allowed bool
}

// retrieveHolder returns the record that target stands for, with no points when the
// subject cannot retrieve it.
func (s *Service) retrieveHolder(
	ctx context.Context,
	snap bind.Snapshot,
	target gorp.Target,
) (useHolder, error) {
	h := useHolder{id: s.holders.RecordOf(target)}
	if h.allowed = snap.Allowed(h.id); !h.allowed {
		return h, nil
	}
	var err error
	h.points, err = s.taskPoints(ctx, snap.Snapshot, target)
	return h, err
}

// fillUses sets the uses of each channel, leaving out the records and the devices the
// subject cannot retrieve. A channel with no readable uses gets empty uses, so the
// response tells it apart from a channel whose uses were not asked for.
func (s *Service) fillUses(
	ctx context.Context,
	snap bind.Snapshot,
	channels []Channel,
) error {
	keys := lo.Map(channels, func(ch Channel, _ int) channel.Key { return ch.Key })
	uses, err := s.internal.Uses(ctx, snap, keys)
	if err != nil {
		return err
	}
	// Each record and each device is read once, though many channels name it.
	holders := make(map[gorp.Target]useHolder)
	// devices holds nil for a device that the subject cannot retrieve.
	devices := make(map[resource.ID]*resource.ID)
	toPoint := func(p taskconfig.Point, _ int) Point {
		res := Point{Address: p.Address, Names: p.Names, Disabled: p.Disabled}
		if p.Device.IsZero() {
			return res
		}
		device, ok := devices[p.Device]
		if !ok {
			if snap.Allowed(p.Device) {
				device = &p.Device
			}
			devices[p.Device] = device
		}
		res.Device = device
		return res
	}
	total := 0
	for _, u := range uses {
		total += len(u)
	}
	// One array backs the uses of every channel.
	backing := make([]Use, 0, total)
	for i := range channels {
		start := len(backing)
		for _, u := range uses[i] {
			h, ok := holders[u.Holder]
			if !ok {
				if h, err = s.retrieveHolder(ctx, snap, u.Holder); err != nil {
					return err
				}
				holders[u.Holder] = h
			}
			if !h.allowed {
				continue
			}
			backing = append(backing, Use{
				ID:        h.id,
				Direction: u.Direction,
				Points:    lo.Map(h.points[channels[i].Key], toPoint),
			})
		}
		channels[i].Uses = backing[start:len(backing):len(backing)]
	}
	return nil
}

func (s *Service) retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) ([]channel.Channel, error) {
	if req.Strict {
		if err := checkStrict(req); err != nil {
			return nil, err
		}
	}
	if req.Project != nil {
		if err := channel.CheckProject(
			ctx,
			snap,
			snap.Allowed,
			*req.Project,
		); err != nil {
			return nil, err
		}
	}
	if req.Strict {
		return s.lookUp(ctx, snap, req.Project, req.Where)
	}
	var res []channel.Channel
	r := s.visible(snap, req.Project)
	if req.ByPoint {
		r = r.ByPoint()
	}
	q, err := ApplyRetrieve(req, r.Entries(&res))
	if err != nil {
		return nil, err
	}
	// Clients name channels by name or path as they do by key, so a lookup needs
	// retrieve on its channel. Named holds the keys of the top level.
	unkeyed := lo.FromPtr(req.Where)
	unkeyed.Key = nil
	hides := true
	if lookups, _ := lookupsOf(unkeyed); len(lookups) > 0 {
		if hides, err = s.enforceLookups(
			ctx,
			snap,
			req.Project,
			lookups,
		); err != nil {
			return nil, err
		}
	}
	if hides {
		q = q.Where(bind.Filter(snap, channel.Match))
	}
	if err = q.Exec(ctx, snap.Snapshot); err != nil {
		return nil, err
	}
	return res, nil
}

// visible returns a retrieve that reads each path through the folders that the subject
// of snap can see, in unit (channel.Retrieve.InUnit), or in every unit when unit is
// nil.
func (s *Service) visible(snap bind.Snapshot, unit *project.Key) channel.Retrieve {
	r := s.internal.NewRetrieve().Allow(snap.Allowed)
	if unit != nil {
		r = r.InUnit(*unit)
	}
	return r
}

// enforceLookups returns access denied when the subject of snap can retrieve no channel
// that a key, name, or path of lookups finds. A name or a path can find a channel in
// each of several projects, and one that the subject can retrieve answers it. Each
// lookup finds its channels alone, so the denial does not depend on the other matches
// of the where that holds them. It reports whether the lookups find a channel that the
// subject cannot retrieve.
func (s *Service) enforceLookups(
	ctx context.Context,
	snap bind.Snapshot,
	unit *project.Key,
	lookups []channel.Where,
) (hides bool, err error) {
	f, err := channel.MatchWhere(channel.Where{Or: lookups})
	if err != nil {
		return false, validate.PathedError(err, "where")
	}
	var found []channel.Channel
	if err = s.visible(snap, unit).
		SkipMissingKeys().
		Where(f).
		Entries(&found).
		Exec(ctx, snap); err != nil {
		return false, err
	}
	isHidden := func(ch channel.Channel) bool {
		return !snap.Allowed(channel.ResourceID(ch.Key()))
	}
	if !slices.ContainsFunc(found, isHidden) {
		return false, nil
	}
	paths, err := channel.Paths(ctx, snap, found)
	if err != nil {
		return false, err
	}
	texts := channel.PathTexts(paths)
	answered, keyed := make(set.Set[string]), make(set.Set[channel.Key])
	for i, ch := range found {
		if !isHidden(ch) {
			answered.Add(texts[i])
		}
	}
	for _, l := range lookups {
		if l.Key != nil {
			keyed.Add(valuesOf(l.Key.Eq, l.Key.In)...)
		}
	}
	var refused []resource.ID
	for i, ch := range found {
		if isHidden(ch) && (keyed.Contains(ch.Key()) || !answered.Contains(texts[i])) {
			refused = append(refused, channel.ResourceID(ch.Key()))
		}
	}
	return true, snap.Enforce(refused...)
}

// refuseNamed returns the error of the strict lookups that missed with notFound. The
// first lookup that finds no channel through folders that the subject of snap can see
// fails as not found, whatever the other lookups find. Otherwise, it returns access
// denied when the subject cannot retrieve a channel that a lookup finds, and notFound
// when it can. It names no channel that the subject cannot see in the error.
func (s *Service) refuseNamed(
	ctx context.Context,
	snap bind.Snapshot,
	unit *project.Key,
	lookups []lookup,
	notFound error,
) error {
	var hidden []resource.ID
	for _, l := range lookups {
		match := channel.MatchKeys(l.key)
		if l.byPath {
			match = channel.MatchPaths(l.path)
		}
		var found []channel.Channel
		if err := s.visible(snap, unit).
			SkipMissingKeys().
			Where(match).
			Entries(&found).
			Exec(ctx, snap); err != nil {
			return err
		}
		if len(found) == 0 {
			_, err := s.keysOf(ctx, snap, unit, l)
			return err
		}
		// A path can find a channel in each of several projects. One that the subject
		// can retrieve answers the lookup.
		ids := channel.ResourceIDsFromChannels(found)
		if !slices.ContainsFunc(ids, snap.Allowed) {
			hidden = append(hidden, ids...)
		}
	}
	if err := snap.Enforce(hidden...); err != nil {
		return err
	}
	return notFound
}

// checkStrict returns a validation error when the strict retrieve req holds a search
// term, an order, a cursor, or a limit, since a strict retrieve returns each channel
// that it looks up.
func checkStrict(req RetrieveRequest) error {
	for _, f := range []struct {
		path, name string
		set        bool
	}{
		{"search_term", "search term", req.SearchTerm != ""},
		{"order", "order", req.Order != nil},
		{"after", "cursor", req.After != nil},
		{"limit", "limit", req.Limit != nil},
	} {
		if f.set {
			return validate.PathedError(
				validate.Errorf("a strict retrieve takes no %s", f.name),
				f.path,
			)
		}
	}
	return nil
}

// lookup is one channel that a strict retrieve looks up: a key, or a path when byPath
// is set.
type lookup struct {
	key    channel.Key
	path   string
	byPath bool
}

// keysOf returns the key of the channel of each of lookups, in order, as the subject of
// snap sees it. The first lookup that finds no channel returns a query.ErrNotFound
// error, and the first path that finds one in several projects returns a
// query.ErrMultipleFound error. A key finds a channel in any folder and any project.
func (s *Service) keysOf(
	ctx context.Context,
	snap bind.Snapshot,
	unit *project.Key,
	lookups ...lookup,
) (channel.Keys, error) {
	keys := make(channel.Keys, 0, len(lookups))
	for _, l := range lookups {
		if l.byPath {
			found, err := s.internal.KeysByPaths(
				ctx,
				snap,
				snap.Allowed,
				unit,
				[]string{l.path},
			)
			if err != nil {
				return nil, err
			}
			keys = append(keys, found...)
			continue
		}
		exists, err := s.internal.NewRetrieve().
			Where(channel.MatchKeys(l.key)).
			Exists(ctx, snap)
		if err != nil {
			return nil, err
		}
		if !exists || !snap.Allowed(channel.ResourceID(l.key)) {
			return nil, query.Newf(
				query.ErrNotFound, "channel %s does not exist", l.key,
			)
		}
		keys = append(keys, l.key)
	}
	return keys, nil
}

// lookUp returns the channel at each key, name, and path of the strict where, as the
// subject of snap sees them (channel.Service.KeysByPaths): a name is the channel of
// that name at the top level. It returns one channel for each lookup, a repeat
// included, in the order of the branches of the or and, within a branch, its keys, then
// its names, then its paths, so a caller can pair each lookup with its channel. A
// channel that a lookup finds and the subject cannot retrieve fails with access denied,
// and a path through a folder that the subject cannot see fails as not found. A name or
// path at which the subject sees a channel in several projects fails as multiple found.
// It returns a validation error when where holds a match other than a key, name, or
// path, at the top level or as the branches of one or.
func (s *Service) lookUp(
	ctx context.Context,
	snap bind.Snapshot,
	unit *project.Key,
	where *channel.Where,
) ([]channel.Channel, error) {
	lookups, err := strictLookups(lo.FromPtr(where))
	if err != nil {
		return nil, err
	}
	keys, err := s.keysOf(ctx, snap, unit, lookups...)
	if errors.Is(err, query.ErrNotFound) {
		return nil, s.refuseNamed(ctx, snap, unit, lookups, err)
	}
	if err != nil {
		return nil, err
	}
	var found []channel.Channel
	if err = s.internal.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		Entries(&found).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	byKey := lo.KeyBy(found, func(ch channel.Channel) channel.Key { return ch.Key() })
	return lo.Map(keys, func(k channel.Key, _ int) channel.Channel {
		return byKey[k]
	}), nil
}

// strictLookups returns each key, name, and path that a strict where looks up, and a
// validation error when where holds a match other than a key, name, or path.
func strictLookups(where channel.Where) ([]lookup, error) {
	lines, only := lookupsOf(where)
	if !only {
		return nil, validate.PathedError(
			validate.Errorf("a strict retrieve takes only key, name, and path matches"),
			"where",
		)
	}
	var lookups []lookup
	for _, l := range lines {
		if k := l.Key; k != nil {
			for _, key := range valuesOf(k.Eq, k.In) {
				lookups = append(lookups, lookup{key: key})
			}
		}
		if n := l.Handle; n != nil {
			for _, name := range valuesOf(n.Eq, n.In) {
				lookups = append(lookups, lookup{path: name, byPath: true})
			}
		}
		if p := l.Path; p != nil {
			for _, path := range valuesOf(p.Eq, p.In) {
				lookups = append(lookups, lookup{path: path, byPath: true})
			}
		}
	}
	return lookups, nil
}

// valuesOf returns the values of in, then the value of eq when it is set.
func valuesOf[T any](eq *T, in []T) []T {
	if eq == nil {
		return in
	}
	return append(slices.Clone(in), *eq)
}

// lookupsOf returns a where for each line of w that looks up channels: each key, name,
// and path line of its top level, and of the branches of an or whose every branch only
// looks up. It reports whether w holds nothing but those lines, at the top level or in
// an or.
func lookupsOf(w channel.Where) (lines []channel.Where, only bool) {
	top, only := linesOf(w)
	if len(w.Or) == 0 {
		return top, only
	}
	lines = top
	for _, b := range w.Or {
		branch, ok := linesOf(b)
		if !ok {
			return top, false
		}
		lines = append(lines, branch...)
	}
	return lines, w.Key == nil && w.Handle == nil && w.Path == nil && !matchesOther(w)
}

// linesOf returns a where for each of the key, name, and path lines of w that holds a
// value to look up, in that order. It reports whether w has such a line and holds no
// other match, an or included.
func linesOf(w channel.Where) (lines []channel.Where, only bool) {
	if k := w.Key; k != nil && (k.Eq != nil || len(k.In) > 0) {
		lines = append(lines, channel.Where{Key: k})
	}
	if n := w.Handle; n != nil && (n.Eq != nil || len(n.In) > 0) {
		lines = append(lines, channel.Where{Handle: n})
	}
	if p := w.Path; p != nil && (p.Eq != nil || len(p.In) > 0) {
		lines = append(lines, channel.Where{Path: p})
	}
	if n := w.Handle; n != nil && (n.Contains != nil || n.StartsWith != nil ||
		n.Regex != nil || n.CaseInsensitive) {
		return lines, false
	}
	return lines, len(lines) > 0 && len(w.Or) == 0 && !matchesOther(w)
}

// matchesOther reports whether w holds a match other than a key, name, path, or or.
func matchesOther(w channel.Where) bool {
	return len(w.And) > 0 || w.Not != nil || w.Leaseholder != nil ||
		w.DataType != nil || w.Builtin != nil || w.Virtual != nil ||
		w.Calculated != nil || len(w.Groups) > 0 || len(w.Within) > 0 ||
		w.Grouped != nil || w.Used != nil || len(w.Projects) > 0 ||
		len(w.Devices) > 0 || w.Global != nil
}

// translateForward returns the API form of channels. Each channel that a calculation in
// calcs writes is calculated, and has the key of that calculation when shown holds it.
func (s *Service) translateForward(
	channels []channel.Channel,
	calcs map[channel.Key]calculation.Calculation,
	shown map[channel.Key]calculation.Calculation,
) []Channel {
	translated := translateChannelsForward(s.internal, channels)
	for i := range translated {
		_, translated[i].Calculated = calcs[translated[i].Key]
		if c, ok := shown[translated[i].Key]; ok {
			translated[i].Calculation = new(c.Key)
		}
	}
	return translated
}

// shown returns the calculations of calcs that readable allows, given the record and
// every channel it links.
func (s *Service) shown(
	calcs map[channel.Key]calculation.Calculation,
	readable func(ids []resource.ID) (bool, error),
) (map[channel.Key]calculation.Calculation, error) {
	if len(calcs) == 0 {
		return nil, nil
	}
	shown := make(map[channel.Key]calculation.Calculation, len(calcs))
	for output, c := range calcs {
		ids := append(
			[]resource.ID{calculation.ResourceID(c.Key)},
			s.calculations.Channels(c)...,
		)
		ok, err := readable(ids)
		if err != nil {
			return nil, err
		}
		if ok {
			shown[output] = c
		}
	}
	return shown, nil
}

// allowedIn returns a check of whether the subject of snap can retrieve every one of
// ids.
func allowedIn(snap bind.Snapshot) func(ids []resource.ID) (bool, error) {
	return func(ids []resource.ID) (bool, error) {
		return !slices.ContainsFunc(ids, func(id resource.ID) bool {
			return !snap.Allowed(id)
		}), nil
	}
}

func translateChannelsForward(
	svc *channel.Service,
	channels []channel.Channel,
) []Channel {
	translated := make([]Channel, len(channels))
	for i, ch := range channels {
		translated[i] = Channel{
			Key:         ch.Key(),
			Handle:      ch.Handle,
			Leaseholder: svc.Leaseholder(ch.Key()),
			DataType:    ch.DataType,
			Virtual:     ch.Virtual,
			Concurrency: ch.Concurrency(),
			Builtin:     svc.IsBuiltin(ch.Key()),
			Group:       ch.Group,
			Name:        ch.Name,
			Description: ch.Description,
			Project:     ch.Project,
			Unit:        ch.UnitText(),
			Units:       ch.Units,
			UnitKey:     ch.Unit,
		}
	}
	return translated
}

// translateBackward returns the stored form of the channels of a create. It fails with
// a query.ErrNotFound for a leaseholder that is neither the host nor node.KeyFree, and
// with a validation error for a concurrency that the channel cannot have.
func (s *Service) translateBackward(channels []Channel) ([]channel.Channel, error) {
	translated := make([]channel.Channel, len(channels))
	for i, ch := range channels {
		key, err := s.createKey(ch)
		if err != nil {
			return nil, validate.PathedError(err, strconv.Itoa(i), "leaseholder")
		}
		if err = validateConcurrency(ch); err != nil {
			return nil, validate.PathedError(err, strconv.Itoa(i), "concurrency")
		}
		translated[i], err = channel.LabelUnit(channel.Channel{
			RawKey:      key,
			Handle:      ch.Handle,
			DataType:    ch.DataType,
			Virtual:     ch.Virtual,
			Group:       ch.Group,
			Name:        ch.Name,
			Description: ch.Description,
			Project:     ch.Project,
		}, channel.UnlabeledUnit, ch.Unit)
		if err != nil {
			return nil, validate.PathedError(err, strconv.Itoa(i))
		}
	}
	return translated, nil
}

// createKey returns the key that a create gives the channel service for ch: its own
// key, or a request for a free key when its leaseholder is node.KeyFree.
func (s *Service) createKey(ch Channel) (channel.Key, error) {
	if ch.Leaseholder == node.KeyFree {
		if ch.Key.Free() {
			return ch.Key, nil
		}
		return channel.FreeKey, nil
	}
	if ch.Leaseholder != 0 && ch.Leaseholder != s.internal.HostKey() {
		return 0, errors.Wrapf(query.ErrNotFound, "node %d", ch.Leaseholder)
	}
	return ch.Key, nil
}

// validateConcurrency refuses shared concurrency on a channel that stores its samples.
func validateConcurrency(ch Channel) error {
	if !ch.Concurrency.IsValid() {
		return validate.Errorf("%d is not a valid concurrency", ch.Concurrency)
	}
	if ch.Concurrency == control.ConcurrencyShared && !ch.Virtual {
		return validate.Errorf("only virtual channels can have shared concurrency")
	}
	return nil
}

// CountLimitedRequest is a request for the count of the channels that count against the
// license channel limit.
type CountLimitedRequest struct{}

var _ bind.Named = CountLimitedRequest{}

// Named implements bind.Named. The count covers every channel, so it names the channel
// type.
func (CountLimitedRequest) Named() []resource.ID {
	return []resource.ID{{Type: resource.TypeChannel}}
}

// CountLimited returns how many channels count against the license channel limit (not
// built-in, not virtual).
func (s *Service) CountLimited(
	context.Context,
	bind.Snapshot,
	CountLimitedRequest,
) (CountLimitedResponse, error) {
	return CountLimitedResponse{Count: s.internal.CountLimited()}, nil
}

// CountWithin returns how many channels each group of the request holds, with the
// channels of every group under it. It counts only what the subject can retrieve, so a
// group that the subject cannot retrieve counts zero and the others still count.
func (s *Service) CountWithin(
	ctx context.Context,
	snap bind.Snapshot,
	req CountWithinRequest,
) (CountWithinResponse, error) {
	counts, err := s.internal.CountWithin(
		ctx,
		snap.Snapshot,
		snap.Allowed,
		req.Within...,
	)
	return CountWithinResponse{Counts: counts}, err
}

type DeleteRequest struct {
	Keys  channel.Keys `json:"keys"`
	Names []string     `json:"names"`
	// Project is the project to read each of Names in, or nil to read them in every
	// project (channel.Service.KeysByPaths).
	Project *project.Key `json:"project,omitzero"`
}

// DeleteResponse holds the key of each channel that a delete removed.
type DeleteResponse struct {
	// Keys are the keys of the request and the keys of its paths.
	Keys channel.Keys `json:"keys" msgpack:"keys"`
}

// Delete deletes the channels that the request names by key, then those it names by
// path (channel.Service.KeysByPaths) as the subject of ctx sees them, in two impact
// deletes with the default of each record that holds them. It returns the key of each
// channel that it deletes. Deleting a built-in channel is a validation error, and a
// task that uses a channel refuses the delete.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (DeleteResponse, error) {
	named, err := LookUpToAct(
		ctx,
		tx,
		s.access,
		s.internal,
		access.ActionDelete,
		resource.TypeChannel,
		req.Project,
		req.Names,
	)
	if err != nil {
		return DeleteResponse{}, err
	}
	var res DeleteResponse
	for _, keys := range []channel.Keys{req.Keys, named} {
		if len(keys) == 0 {
			continue
		}
		removed, _, err := s.internal.PlanDelete(ctx, tx, keys)
		if err != nil {
			return DeleteResponse{}, err
		}
		if _, err = s.impact.Apply(
			ctx,
			tx,
			channel.ResourceIDsFromKeys(keys),
			impact.ApplyOptions{},
		); err != nil {
			return DeleteResponse{}, err
		}
		res.Keys = append(res.Keys, removed...)
	}
	res.Keys = lo.Uniq(res.Keys)
	return res, nil
}

// LookUpToAct returns the key of the channel at each of paths, read in the project unit
// (channel.Service.KeysByPaths), as the subject of ctx sees snap to take action on the
// resources of type object that have the keys of the channels. A channel counts when
// the subject can retrieve it or take action on its resource of type object. A folder
// counts when the subject can retrieve it or take action on it, and so does a project.
// It returns no keys for no paths.
func LookUpToAct(
	ctx context.Context,
	snap gorp.Snapshot,
	rbacSvc *rbac.Service,
	channels *channel.Service,
	action access.Action,
	object resource.Type,
	unit *project.Key,
	paths []string,
) (channel.Keys, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	rights, err := rbacSvc.NewEnforcer(snap).Rights(ctx, auth.GetSubject(ctx))
	if err != nil {
		return nil, err
	}
	retrieve := rights.Allowed(access.ActionRetrieve)
	act := rights.Allowed(action)
	allowed := func(id resource.ID) bool {
		if retrieve(id) {
			return true
		}
		if id.Type == resource.TypeChannel {
			id.Type = object
		}
		return act(id)
	}
	if unit != nil {
		if err = channel.CheckProject(ctx, snap, allowed, *unit); err != nil {
			return nil, err
		}
	}
	return channels.KeysByPaths(ctx, snap, allowed, unit, paths)
}

// EnforceData returns an error wrapping access.ErrDenied when subject cannot retrieve
// the data of a channel among keys, by the policies in snap. The error names the data
// of a channel only when subject can retrieve the channel. It returns nil for no keys.
func EnforceData(
	ctx context.Context,
	snap gorp.Snapshot,
	rbacSvc *rbac.Service,
	subject resource.ID,
	keys channel.Keys,
) error {
	if len(keys) == 0 {
		return nil
	}
	enforcer := rbacSvc.NewEnforcer(snap)
	err := enforcer.Enforce(ctx, access.Request{
		Subject: subject,
		Action:  access.ActionRetrieve,
		Objects: framer.ResourceIDs(keys),
	})
	if !errors.Is(err, access.ErrDenied) {
		return err
	}
	allowed, aErr := enforcer.Allowed(ctx, subject, access.ActionRetrieve)
	if aErr != nil {
		return aErr
	}
	return bind.Redact(err, func(id resource.ID) bool {
		return allowed(resource.ID{Type: resource.TypeChannel, Key: id.Key})
	})
}

// DispatchRequest carries an action sequence to apply to a single channel.
type DispatchRequest = actions.DispatchRequest[channel.Key, channel.Action]

// DispatchResponse carries the actions that the Core added to a dispatch.
type DispatchResponse = actions.DispatchResponse[channel.Action]

// PrepareDispatch prepares the text part of a dispatch, outside the write lock, for
// DispatchPrepared. It returns an error that wraps access.ErrDenied, and reads no
// channel, when the subject cannot update the channel of req, whether or not it exists.
func (s *Service) PrepareDispatch(
	ctx context.Context,
	req DispatchRequest,
) (*tree.TextPass, error) {
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.enforceUpdate(ctx, snap, req.Key)
	}); err != nil {
		return nil, err
	}
	return s.tree.PrepareDispatch(ctx, req.Key, req.Actions...)
}

// enforceUpdate returns an error that wraps access.ErrDenied when the policies in snap
// do not let the subject update the channel with key.
func (s *Service) enforceUpdate(
	ctx context.Context,
	snap gorp.Snapshot,
	key channel.Key,
) error {
	return s.access.NewEnforcer(snap).Enforce(ctx, access.Request{
		Subject: auth.GetSubject(ctx),
		Action:  access.ActionUpdate,
		Objects: []resource.ID{channel.ResourceID(key)},
	})
}

// Dispatch applies the action sequence to the target channel atomically. When it
// changes a channel's path, it edits the Arc and calculation text that names the old
// path, and heals the tombstone at each new path with the defaults. Subscribers to the
// channel action channel receive the sequence after the transaction commits. Only the
// calculation API edits the expression and the operations of a calculation. Dispatch
// returns the access error of PrepareDispatch before it reads the channel.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	if err := s.enforceUpdate(ctx, tx, req.Key); err != nil {
		return DispatchResponse{}, err
	}
	return s.DispatchPrepared(ctx, tx, req, nil)
}

// DispatchPrepared applies the action sequence as Dispatch does, with the text part
// that PrepareDispatch prepared, or nil.
func (s *Service) DispatchPrepared(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
	pass *tree.TextPass,
) (DispatchResponse, error) {
	computed, err := s.tree.Dispatch(
		ctx,
		tx,
		req.DispatchKey,
		req.Key,
		pass,
		req.Actions...,
	)
	if err != nil {
		return DispatchResponse{}, err
	}
	return DispatchResponse{Actions: computed}, nil
}
