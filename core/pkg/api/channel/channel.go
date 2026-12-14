// Copyright 2026 Synnax Labs, Inc.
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
	"encoding/binary"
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
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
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
	// RBAC checks that the subject can read the inputs of each calculated channel that
	// a create writes.
	//
	// [REQUIRED]
	RBAC *rbac.Service
	// Channel stores and retrieves channels.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Status stores and retrieves statuses.
	//
	// [REQUIRED]
	Status *status.Service
	// Calculation stores the calculation of each channel that the API gives an
	// expression.
	//
	// [REQUIRED]
	Calculation *calculation.Service
	// Holders maps the holder of each use to the record it stands for, so a use that a
	// task's records hold names the task.
	//
	// [REQUIRED]
	Holders *taskconfig.Holders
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
	c.Status = override.Nil(c.Status, other.Status)
	c.Calculation = override.Nil(c.Calculation, other.Calculation)
	c.Holders = override.Nil(c.Holders, other.Holders)
	c.Impact = override.Nil(c.Impact, other.Impact)
	c.Tree = override.Nil(c.Tree, other.Tree)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New("api.channel")
	v.NotNil("db", c.DB)
	v.NotNil("rbac", c.RBAC)
	v.NotNil("channel", c.Channel)
	v.NotNil("status", c.Status)
	v.NotNil("calculation", c.Calculation)
	v.NotNil("holders", c.Holders)
	v.NotNil("impact", c.Impact)
	v.NotNil("tree", c.Tree)
	return v.Error()
}

// Service is the central service for all things Channel related.
type Service struct {
	db           *gorp.DB
	access       *rbac.Service
	internal     *channel.Service
	status       *status.Service
	calculations *calculation.Service
	holders      *taskconfig.Holders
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
		status:       cfg.Status,
		calculations: cfg.Calculation,
		holders:      cfg.Holders,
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
	return ch.Name
}

// CreateRequest is a request to create a Channel in the cluster.
type CreateRequest struct {
	// Channels is a template for the Channels to create.
	Channels             []Channel `json:"channels"`
	RetrieveIfNameExists bool      `json:"retrieve_if_name_exists"`
}

// CreateResponse is the response returned after a set of channels have
// successfully been created in the cluster.
type CreateResponse struct {
	Channels []Channel `json:"channels"`
	// inputs are the calculation inputs whose data the create checked.
	inputs channel.Keys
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
		Seal: func(res CreateResponse) []byte { return encodeKeys(res.inputs) },
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[channel.Key],
		) (CreateResponse, error) {
			inputs, err := decodeKeys(rec.Data)
			if err != nil {
				return CreateResponse{}, err
			}
			var channels []channel.Channel
			if err = s.internal.NewRetrieve().
				Where(channel.MatchKeys(rec.Keys...)).
				Entries(&channels).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			if err = EnforceData(
				ctx,
				tx,
				s.access,
				auth.GetSubject(ctx),
				inputs,
			); err != nil {
				return CreateResponse{}, err
			}
			return s.respond(ctx, tx, channels, inputs)
		},
	}
}

// errBadKeys is returned when the sealed inputs of a channel create do not decode.
var errBadKeys = errors.New("[channel] - sealed calculation inputs do not decode")

// encodeKeys returns keys as four little-endian bytes each, or nil for no keys.
func encodeKeys(keys channel.Keys) []byte {
	if len(keys) == 0 {
		return nil
	}
	b := make([]byte, 0, 4*len(keys))
	for _, k := range keys {
		b = binary.LittleEndian.AppendUint32(b, uint32(k))
	}
	return b
}

// decodeKeys returns the keys that encodeKeys wrote to b.
func decodeKeys(b []byte) (channel.Keys, error) {
	if len(b)%4 != 0 {
		return nil, errBadKeys
	}
	if len(b) == 0 {
		return nil, nil
	}
	keys := make(channel.Keys, len(b)/4)
	for i := range keys {
		keys[i] = channel.Key(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return keys, nil
}

// Create creates the channels of the request in tx. A create at the path of a deleted
// channel moves the links of displays to the new channel, so it needs update on each
// display. An error names a channel that allowed refuses only when the request names
// that channel.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	allowed bind.Retrievable,
	req CreateRequest,
) (CreateResponse, error) {
	translated := translateChannelsBackward(req.Channels)
	var (
		outputs   channel.Keys
		unsaved   []calculation.Unsaved
		unsavedAt []int
	)
	for i, ch := range req.Channels {
		if ch.Expression != "" {
			ops, err := calculation.FromChannelOperations(ch.Operations)
			if err != nil {
				return CreateResponse{}, validate.PathedError(
					err,
					strconv.Itoa(i),
					"operations",
				)
			}
			unsaved = append(unsaved, calculation.Unsaved{
				Output:     translated[i],
				Expression: ch.Expression,
				Operations: ops,
			})
			unsavedAt = append(unsavedAt, i)
		} else if ch.Key.LocalKey() != 0 {
			outputs = append(outputs, translated[i].Key())
		}
	}
	inputs, err := s.calculations.Inputs(ctx, tx, outputs, unsaved)
	if err != nil {
		return CreateResponse{}, err
	}
	if err = EnforceData(
		ctx,
		tx,
		s.access,
		auth.GetSubject(ctx),
		inputs,
	); err != nil {
		return CreateResponse{}, err
	}
	stored, err := s.createChannels(
		ctx,
		tx,
		allowed,
		translated,
		unsaved,
		unsavedAt,
		req.RetrieveIfNameExists,
	)
	if err != nil {
		return CreateResponse{}, err
	}
	return s.respond(ctx, tx, stored, inputs)
}

// respond returns the response to a create of stored, with inputs as the calculation
// inputs whose data the create checked.
func (s *Service) respond(
	ctx context.Context,
	tx gorp.Tx,
	stored []channel.Channel,
	inputs channel.Keys,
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
	if len(inputs) == 0 {
		inputs = nil
	}
	return CreateResponse{
		Channels: s.translateForward(stored, calcs, shown),
		inputs:   inputs,
	}, nil
}

// statusOwners returns the owner of the status of each of channels: the calculation
// that writes it, or the channel itself.
func statusOwners(
	channels []channel.Channel,
	calcs map[channel.Key]calculation.Calculation,
) []resource.ID {
	owners := make([]resource.ID, len(channels))
	for i, ch := range channels {
		owners[i] = channel.ResourceID(ch.Key())
		if c, ok := calcs[ch.Key()]; ok {
			owners[i] = calculation.ResourceID(c.Key)
		}
	}
	return owners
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
// whatever else the request holds.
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
	if req.IncludeStatus {
		// A hidden calculation shows no status: its status names what it reads.
		owners := statusOwners(resChannels, shown)
		statuses, err := s.status.Join[struct{}](ctx, snap, owners)
		if err != nil {
			return RetrieveResponse{}, err
		}
		for i, st := range statuses {
			res.Channels[i].Status = st
		}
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

// fillUses sets the uses of each channel, leaving out the records the subject cannot
// retrieve. A channel with no readable uses gets empty uses, so the response tells it
// apart from a channel whose uses were not asked for.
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
	type holder struct {
		id      resource.ID
		allowed bool
	}
	holders := make(map[gorp.Target]holder)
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
				h.id = s.holders.RecordOf(u.Holder)
				h.allowed = snap.Allowed(h.id)
				holders[u.Holder] = h
			}
			if h.allowed {
				backing = append(backing, Use{ID: h.id, Direction: u.Direction})
			}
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
	if req.Where != nil {
		where := channel.NormalizeWhere(*req.Where)
		req.Where = &where
	}
	lookups := exactLookups(req.Where)
	if req.Where != nil && hasVirtual(*req.Where) {
		outputs, err := s.outputs(ctx, snap)
		if err != nil {
			return nil, err
		}
		where := withOldVirtual(*req.Where, outputs)
		req.Where = &where
	}
	var res []channel.Channel
	if req.Strict {
		if err := checkStrict(req); err != nil {
			return nil, err
		}
		return s.lookUp(ctx, snap, req.Where)
	}
	q, err := ApplyRetrieve(
		req,
		s.internal.NewRetrieve().AllowFolders(snap.Allowed).Entries(&res),
	)
	if err != nil {
		return nil, err
	}
	if len(lookups) > 0 {
		if err = s.enforceLookups(ctx, snap, lookups); err != nil {
			return nil, err
		}
	} else {
		q = q.Where(bind.Filter(snap, channel.Match))
	}
	if err = q.Exec(ctx, snap.Snapshot); err != nil {
		return nil, err
	}
	return res, nil
}

// outputs returns the output of every calculation, whether or not the subject of snap
// can retrieve the calculation. A channel that the subject cannot retrieve stays out of
// a retrieve through the channel access filter.
func (s *Service) outputs(
	ctx context.Context,
	snap bind.Snapshot,
) ([]channel.Key, error) {
	var calcs []calculation.Calculation
	if err := s.calculations.NewRetrieve().Entries(&calcs).Exec(ctx, snap); err != nil {
		return nil, err
	}
	return lo.Map(calcs, func(c calculation.Calculation, _ int) channel.Key {
		return c.Output
	}), nil
}

// hasVirtual reports whether w or a child of w filters on virtual.
func hasVirtual(w channel.Where) bool {
	return w.Virtual != nil ||
		slices.ContainsFunc(w.And, hasVirtual) ||
		slices.ContainsFunc(w.Or, hasVirtual) ||
		(w.Not != nil && hasVirtual(*w.Not))
}

// withOldVirtual returns w with the meaning of virtual that the old channel API keeps:
// a calculation's output is not virtual. outputs are the outputs of every calculation.
func withOldVirtual(w channel.Where, outputs []channel.Key) channel.Where {
	// An empty Or matches nothing, so a nil child list stays nil.
	if w.And != nil {
		w.And = lo.Map(w.And, func(c channel.Where, _ int) channel.Where {
			return withOldVirtual(c, outputs)
		})
	}
	if w.Or != nil {
		w.Or = lo.Map(w.Or, func(c channel.Where, _ int) channel.Where {
			return withOldVirtual(c, outputs)
		})
	}
	if w.Not != nil {
		not := withOldVirtual(*w.Not, outputs)
		w.Not = &not
	}
	if w.Virtual == nil || len(outputs) == 0 {
		return w
	}
	output := channel.Where{Key: &filter.Set[channel.Key]{In: outputs}}
	virtual := channel.Where{And: []channel.Where{
		{Virtual: new(true)},
		{Not: &output},
	}}
	line := virtual
	if !*w.Virtual {
		line = channel.Where{Not: &virtual}
	}
	w.Virtual = nil
	// Joining the and of w keeps the path of every other line in a validation error.
	w.And = append(w.And, line)
	return w
}

// enforceLookups returns access denied when the subject of snap cannot retrieve a
// channel that one of lookups finds. Each lookup finds its channels alone, so the
// denial does not depend on the other matches of the where that holds them.
func (s *Service) enforceLookups(
	ctx context.Context,
	snap bind.Snapshot,
	lookups []channel.Where,
) error {
	f, err := channel.MatchWhere(channel.Where{Or: lookups})
	if err != nil {
		return validate.PathedError(err, "where")
	}
	var found []channel.Channel
	if err = s.internal.NewRetrieve().
		AllowFolders(snap.Allowed).
		SkipMissingKeys().
		Where(f).
		Entries(&found).
		Exec(ctx, snap); err != nil {
		return err
	}
	return snap.Enforce(channel.ResourceIDsFromChannels(found)...)
}

// refuseNamed returns the error of the strict lookups that missed with notFound. The
// first lookup that finds no channel through folders that the subject of snap can see
// fails as not found, whatever the other lookups find. Otherwise, it returns access
// denied when the subject cannot retrieve a channel that a lookup finds, and notFound
// when it can. It names no channel that the subject cannot see in the error.
func (s *Service) refuseNamed(
	ctx context.Context,
	snap bind.Snapshot,
	lookups []string,
	notFound error,
) error {
	foldersOnly := func(id resource.ID) bool {
		return id.Type == resource.TypeChannel || snap.Allowed(id)
	}
	named := make(channel.Keys, 0, len(lookups))
	for _, l := range lookups {
		keys, err := s.internal.KeysByPaths(ctx, snap, foldersOnly, []string{l})
		if errors.Is(err, query.ErrNotFound) {
			_, err = s.internal.KeysByPaths(ctx, snap, snap.Allowed, []string{l})
			return err
		}
		if err != nil {
			return err
		}
		named = append(named, keys...)
	}
	if err := snap.Enforce(channel.ResourceIDsFromKeys(named)...); err != nil {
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

// lookUp returns the channel at each key, name, and path of the strict where, as the
// subject of snap sees them (channel.Service.KeysByPaths): a name is the channel of
// that name at the top level. It returns one channel for each lookup, a repeat
// included, in the order of the branches of the or and, within a branch, its keys, then
// its names, then its paths, so a caller can pair each lookup with its channel. A
// channel that a lookup finds and the subject cannot retrieve fails with access denied,
// and a path through a folder that the subject cannot see fails as not found. It
// returns a validation error when where holds a match other than a key, name, or path,
// at the top level or as the branches of one or.
func (s *Service) lookUp(
	ctx context.Context,
	snap bind.Snapshot,
	where *channel.Where,
) ([]channel.Channel, error) {
	lookups, err := strictLookups(where)
	if err != nil {
		return nil, err
	}
	keys, err := s.internal.KeysByPaths(ctx, snap, snap.Allowed, lookups)
	if errors.Is(err, query.ErrNotFound) {
		return nil, s.refuseNamed(ctx, snap, lookups, err)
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

// strictLookups returns each key, name, and path that a strict where looks up, a key as
// its digits, and a validation error when where holds a match other than a key, name,
// or path.
func strictLookups(where *channel.Where) ([]string, error) {
	refuse := validate.PathedError(
		validate.Errorf("a strict retrieve takes only key, name, and path matches"),
		"where",
	)
	if where == nil {
		return nil, refuse
	}
	branches := []channel.Where{*where}
	if len(where.Or) > 0 {
		if !lookupsOnly(*where) || where.Key != nil || where.Name != nil ||
			where.Path != nil {
			return nil, refuse
		}
		branches = where.Or
	}
	var lookups []string
	for _, b := range branches {
		var ok bool
		if lookups, ok = appendBranchLookups(lookups, b); !ok {
			return nil, refuse
		}
	}
	return lookups, nil
}

// appendBranchLookups appends to lookups each key, name, and path that one branch of a
// strict where looks up, and returns false when the branch holds any other match.
func appendBranchLookups(lookups []string, b channel.Where) ([]string, bool) {
	if !isLookup(b) {
		return nil, false
	}
	if k := b.Key; k != nil {
		for _, key := range k.In {
			lookups = append(lookups, key.String())
		}
		if k.Eq != nil {
			lookups = append(lookups, k.Eq.String())
		}
	}
	if n := b.Name; n != nil {
		lookups = append(lookups, n.In...)
		if n.Eq != nil {
			lookups = append(lookups, *n.Eq)
		}
	}
	if p := b.Path; p != nil {
		lookups = append(lookups, p.In...)
		if p.Eq != nil {
			lookups = append(lookups, *p.Eq)
		}
	}
	return lookups, true
}

// isLookup reports whether b looks up keys, names, or paths and holds no other match.
func isLookup(b channel.Where) bool {
	if n := b.Name; n != nil && (n.Contains != nil || n.StartsWith != nil ||
		n.Regex != nil || n.CaseInsensitive) {
		return false
	}
	return lookupsOnly(b) && len(b.Or) == 0 && looksUp(b)
}

// looksUp reports whether w holds a key, name, or path to look up.
func looksUp(w channel.Where) bool {
	return w.Key != nil && (w.Key.Eq != nil || len(w.Key.In) > 0) ||
		w.Name != nil && (w.Name.Eq != nil || len(w.Name.In) > 0) ||
		w.Path != nil && (w.Path.Eq != nil || len(w.Path.In) > 0)
}

// lookupsOnly reports whether w holds no match but key, name, path, and or.
func lookupsOnly(w channel.Where) bool {
	return len(w.And) == 0 && w.Not == nil && w.Leaseholder == nil &&
		w.DataType == nil && w.IsIndex == nil && w.Builtin == nil &&
		w.Virtual == nil && len(w.Groups) == 0 && len(w.Within) == 0 &&
		w.Grouped == nil
}

// exactLookups returns a where for each line of where that names channels: an exact
// name or path line of its top level, and each key, name, and path line of the branches
// of an or whose every branch looks up. Clients name channels by name or path as they
// do by key, so each match needs retrieve. Named holds the keys of the top level.
func exactLookups(where *channel.Where) []channel.Where {
	if where == nil {
		return nil
	}
	lines := []channel.Where{{Name: where.Name}, {Path: where.Path}}
	if len(where.Or) > 0 && lo.EveryBy(where.Or, isLookup) {
		for _, b := range where.Or {
			lines = append(
				lines,
				channel.Where{Key: b.Key},
				channel.Where{Name: b.Name},
				channel.Where{Path: b.Path},
			)
		}
	}
	return lo.Filter(lines, func(l channel.Where, _ int) bool { return looksUp(l) })
}

// translateForward returns the old API form of channels. Each channel that a
// calculation in calcs writes is calculated, and has the key, expression, and
// operations of that calculation when shown holds it.
func (s *Service) translateForward(
	channels []channel.Channel,
	calcs map[channel.Key]calculation.Calculation,
	shown map[channel.Key]calculation.Calculation,
) []Channel {
	translated := translateChannelsForward(channels, s.internal.IsBuiltin)
	for i := range translated {
		_, translated[i].Calculated = calcs[translated[i].Key]
		c, ok := shown[translated[i].Key]
		if !ok {
			continue
		}
		translated[i].Calculation = new(c.Key)
		translated[i].Expression = c.Expression
		translated[i].Operations = calculation.ToChannelOperations(c.Operations)
	}
	return translated
}

// shown returns the calculations of calcs that readable allows, given the record and
// every channel it links. The old API shows the output of any other calculation as a
// plain virtual channel.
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
	channels []channel.Channel,
	builtin func(channel.Key) bool,
) []Channel {
	translated := make([]Channel, len(channels))
	for i, ch := range channels {
		translated[i] = Channel{
			Key:         ch.Key(),
			Name:        ch.Name,
			Leaseholder: ch.Leaseholder,
			DataType:    ch.DataType,
			IsIndex:     ch.IsIndex,
			Index:       ch.Index(),
			Virtual:     ch.Virtual,
			Concurrency: ch.Concurrency,
			Builtin:     builtin(ch.Key()),
			Group:       ch.Group,
			Description: ch.Description,
		}
	}
	return translated
}

// translateChannelsBackward translates a slice of api channel structs to a
// slice of internal channel structs.
func translateChannelsBackward(channels []Channel) []channel.Channel {
	translated := make([]channel.Channel, len(channels))
	for i, ch := range channels {
		tCh := channel.Channel{
			Name:        ch.Name,
			Leaseholder: ch.Leaseholder,
			DataType:    ch.DataType,
			IsIndex:     ch.IsIndex,
			LocalIndex:  ch.Index.LocalKey(),
			LocalKey:    ch.Key.LocalKey(),
			Virtual:     ch.Virtual,
			Concurrency: ch.Concurrency,
			Group:       ch.Group,
			Description: ch.Description,
		}
		if ch.IsIndex {
			tCh.LocalIndex = tCh.LocalKey
		}

		translated[i] = tCh
	}
	return translated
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

type DeleteRequest struct {
	Keys  channel.Keys `json:"keys"`
	Names []string     `json:"names"`
}

// DeleteResponse holds the key of each channel that a delete removed.
type DeleteResponse struct {
	// Keys are the keys of the request, the keys of its paths, and the index of each
	// deleted calculated channel that no other channel uses.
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

// LookUpToAct returns the key of the channel at each of paths
// (channel.Service.KeysByPaths), as the subject of ctx sees tx to take action on the
// resources of type object that have the keys of the channels. A channel counts when
// the subject can retrieve it or take action on its resource of type object. A folder
// counts when the subject can retrieve it or take action on it. It returns no keys for
// no paths.
func LookUpToAct(
	ctx context.Context,
	tx gorp.Tx,
	rbacSvc *rbac.Service,
	channels *channel.Service,
	action access.Action,
	object resource.Type,
	paths []string,
) (channel.Keys, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	subject := auth.GetSubject(ctx)
	policies, err := rbacSvc.NewEnforcer(tx).Policies(ctx, subject)
	if err != nil {
		return nil, err
	}
	retrieve := rbac.Allows(subject, policies, access.ActionRetrieve)
	act := rbac.Allows(subject, policies, action)
	return channels.KeysByPaths(ctx, tx, func(id resource.ID) bool {
		if retrieve(id) {
			return true
		}
		if id.Type == resource.TypeChannel {
			id.Type = object
		}
		return act(id)
	}, paths)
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

// DispatchRequest carries an action sequence to apply to a single channel. DispatchKey
// is a client-generated identifier for the batch, echoed on the broadcast so the sender
// recognizes its own echo.
type DispatchRequest = actions.DispatchRequest[channel.Key, channel.Action]

// DispatchResponse carries the actions that the Core added to a dispatch, such as a set
// of the data type that an expression edit infers.
type DispatchResponse = actions.DispatchResponse[channel.Action]

// editedInputs returns the inputs of the calculation that writes the channel with key,
// which an edit compiled in tx, so its stored reads are current.
func (s *Service) editedInputs(
	ctx context.Context,
	tx gorp.Tx,
	key channel.Key,
) (channel.Keys, error) {
	calcs, err := s.calculations.Outputs(ctx, tx, key)
	if err != nil {
		return nil, err
	}
	c := calcs[key]
	return s.calculations.Inputs(ctx, tx, nil, []calculation.Unsaved{{
		Output:     channel.Channel{Leaseholder: key.Lease(), LocalKey: key.LocalKey()},
		Expression: c.Expression,
		Operations: c.Operations,
		Compiled:   true,
		Reads:      c.Reads,
	}})
}

// PrepareDispatch prepares the text part of a dispatch, outside the write lock, for
// DispatchPrepared. It returns nil when req edits only the calculation. It returns an
// error that wraps access.ErrDenied, and reads no channel, when the subject cannot
// update the channel of req, whether or not it exists.
func (s *Service) PrepareDispatch(
	ctx context.Context,
	req DispatchRequest,
) (*tree.TextPass, error) {
	chanActs, _ := splitActions(req.Actions)
	if len(chanActs) == 0 {
		return nil, nil
	}
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.access.NewEnforcer(snap).Enforce(ctx, access.Request{
			Subject: auth.GetSubject(ctx),
			Action:  access.ActionUpdate,
			Objects: []resource.ID{channel.ResourceID(req.Key)},
		})
	}); err != nil {
		return nil, err
	}
	return s.tree.PrepareDispatch(ctx, req.Key, chanActs...)
}

// Dispatch applies the action sequence to the target channel atomically. When it
// changes a channel's path, it edits the Arc and calculation text that names the old
// path, and heals the tombstone at each new path with the defaults. Subscribers to the
// channel action channel receive the sequence after the transaction commits. An error
// names a channel that allowed refuses only when the request names that channel.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	allowed bind.Retrievable,
	req DispatchRequest,
) (DispatchResponse, error) {
	return s.DispatchPrepared(ctx, tx, allowed, req, nil)
}

// DispatchPrepared applies the action sequence as Dispatch does, with the text part
// that PrepareDispatch prepared, or nil.
func (s *Service) DispatchPrepared(
	ctx context.Context,
	tx gorp.Tx,
	allowed bind.Retrievable,
	req DispatchRequest,
	pass *tree.TextPass,
) (DispatchResponse, error) {
	computed, err := s.applyChannel(
		ctx,
		tx,
		allowed,
		pass,
		req.DispatchKey,
		req.Key,
		req.Actions,
	)
	if err != nil {
		return DispatchResponse{}, err
	}
	if !slices.ContainsFunc(req.Actions, editsCalculation) {
		return DispatchResponse{Actions: computed}, nil
	}
	inputs, err := s.editedInputs(ctx, tx, req.Key)
	if err != nil {
		return DispatchResponse{}, err
	}
	if err = EnforceData(
		ctx,
		tx,
		s.access,
		auth.GetSubject(ctx),
		inputs,
	); err != nil {
		return DispatchResponse{}, err
	}
	return DispatchResponse{Actions: computed}, nil
}
