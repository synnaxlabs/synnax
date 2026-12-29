// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bind

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"reflect"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	xmsgpack "github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
	"github.com/vmihailenco/msgpack/v5"
)

// Replay reads back what a keyed create made.
type Replay[RS freighter.Payload, K gorp.Key] struct {
	// Index records the keys of what each keyed create made.
	Index gorp.IdempotencyIndex[K]
	// Keys returns the keys of the records that res returns, in response order.
	Keys func(res RS) []K
	// Seal returns the data to store with the record of a create that returned res,
	// such as a sealed secret that the records do not keep. It is optional.
	Seal func(res RS) []byte
	// Retrieve returns the response of the create that rec records, read through tx.
	// It returns query.ErrNotFound when a record is gone.
	Retrieve func(
		ctx context.Context,
		tx gorp.Tx,
		rec gorp.IdempotencyRecord[K],
	) (RS, error)
	// Owners returns the subjects that own the held records the create made. A replay
	// needs the access on each owner other than the caller that the create needed. It
	// is optional.
	Owners func(res RS) []resource.ID
}

// Create binds create to server as Write does, and lets the server accept an
// idempotency key. A request with no key runs create as Write runs it. A request with a
// key runs create once, and records what it made in replay.Index, in the same
// transaction. A later request from the same subject with the same key and request
// replays the create: it returns what replay.Retrieve reads, and needs retrieve on each
// record that the response returns, create on each of them that the create made, and
// the access that the create needed on each owner that replay.Owners returns other than
// the caller. A record of an owned table that the subject owns needs neither. The
// response must implement Returns. A request with the same key and another request
// returns idempotency.ErrMismatch, and one whose key is still running returns
// idempotency.ErrInProgress.
func Create[RQ freighter.Payload, RS interface {
	freighter.Payload
	Returns
}, K gorp.Key](
	s *Service,
	server freighter.UnaryServer[RQ, RS],
	create func(context.Context, gorp.Tx, RQ) (RS, error),
	replay Replay[RS, K],
) {
	s.accept(server)
	unkeyed := Write(s, create)
	reqType := types.Name[RQ]()
	server.BindHandler(func(ctx context.Context, req RQ) (RS, error) {
		key, keyed, err := requestKey(ctx)
		if err != nil {
			var zero RS
			return zero, err
		}
		if !keyed {
			return unkeyed(ctx, req)
		}
		return keyedCreate[RQ, RS, K]{
			s:       s,
			create:  create,
			replay:  replay,
			reqType: reqType,
			key:     key,
		}.exec(ctx, req)
	})
}

// requestKey returns the idempotency key that the request of ctx carries, if any.
func requestKey(ctx context.Context) (string, bool, error) {
	md, ok := ctx.(freighter.Context)
	if !ok {
		return "", false, nil
	}
	return idempotency.Key(md.Params)
}

// keyedCreate runs one create request that carries an idempotency key.
type keyedCreate[RQ freighter.Payload, RS interface {
	freighter.Payload
	Returns
}, K gorp.Key] struct {
	s       *Service
	create  func(context.Context, gorp.Tx, RQ) (RS, error)
	replay  Replay[RS, K]
	reqType string
	key     string
}

func (c keyedCreate[RQ, RS, K]) exec(ctx context.Context, req RQ) (RS, error) {
	var (
		zero  RS
		res   RS
		scope = auth.GetSubject(ctx).String()
	)
	hash, err := c.s.hash(req)
	if err != nil {
		return zero, err
	}
	running := scope + "\x00" + c.reqType + "\x00" + c.key
	if !c.s.start(running) {
		return zero, idempotency.ErrInProgress
	}
	defer c.s.finish(running)
	var sources []resource.ID
	if cp, ok := any(req).(Copy); ok {
		sources = cp.Sources()
	}
	if err = c.s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
		if n, ok := any(req).(Named); ok {
			if err = c.s.enforceNamed(ctx, tx, n.Named()); err != nil {
				return err
			}
		}
		res, err = c.run(ctx, tx, req, scope, hash, sources)
		return err
	}); err != nil {
		return zero, err
	}
	return res, nil
}

// run replays the create that scope recorded under the key in tx, or runs it and
// records it.
func (c keyedCreate[RQ, RS, K]) run(
	ctx context.Context,
	tx gorp.Tx,
	req RQ,
	scope string,
	hash []byte,
	sources []resource.ID,
) (RS, error) {
	var zero, res RS
	rec, err := c.replay.Index.Get(tx, scope, c.key)
	if err == nil {
		if !hmac.Equal(rec.Hash, hash) {
			return zero, idempotency.ErrMismatch
		}
		if res, err = c.replay.Retrieve(ctx, tx, rec); err != nil {
			return zero, err
		}
		ownerNeeds := make(accessNeeds)
		if c.replay.Owners != nil {
			var k K
			subject := auth.GetSubject(ctx)
			owners := lo.Reject(
				c.replay.Owners(res),
				func(id resource.ID, _ int) bool { return subject.Is(id) },
			)
			table := c.replay.Index.Target(k).Table
			for _, action := range c.s.holderCreateActions(table) {
				ownerNeeds[action] = owners
			}
		}
		found := foundRecords(c.replay.Index, rec.Found)
		if err = c.s.checkReplay(
			ctx, tx, sources, res, found, ownerNeeds,
		); err != nil {
			return zero, err
		}
		return res, nil
	}
	if !errors.Is(err, query.ErrNotFound) {
		return zero, err
	}
	if res, err = c.create(ctx, tx, req); err != nil {
		return zero, err
	}
	var data []byte
	if c.replay.Seal != nil {
		data = c.replay.Seal(res)
	}
	keys := c.replay.Keys(res)
	if err = c.replay.Index.Set(ctx, tx, scope, c.key, gorp.IdempotencyRecord[K]{
		Keys:      keys,
		Found:     foundKeys(tx, c.replay.Index, keys),
		Hash:      hash,
		CreatedAt: c.s.cfg.Now(),
		Data:      data,
	}); err != nil {
		return zero, err
	}
	sources = append(slices.Clip(sources), unchanged(tx, res)...)
	if err = c.s.check(ctx, tx, sources); err != nil {
		return zero, err
	}
	return res, nil
}

// foundKeys returns the keys among keys of the records that tx did not create: the
// records that the create found.
func foundKeys[K gorp.Key](tx gorp.Tx, index gorp.IdempotencyIndex[K], keys []K) []K {
	created := make(set.Set[gorp.Target])
	for _, c := range gorp.ChangesOf(tx) {
		if c.Kind == gorp.ChangeCreate {
			created.Add(c.Record)
		}
	}
	var found []K
	for _, k := range keys {
		if !created.Contains(index.Target(k)) {
			found = append(found, k)
		}
	}
	return found
}

// foundRecords returns the records of found, the keys of index that a create found.
func foundRecords[K gorp.Key](
	index gorp.IdempotencyIndex[K],
	found []K,
) set.Set[resource.ID] {
	records := make(set.Set[resource.ID], len(found))
	for _, k := range found {
		if id, ok := resourceOf(index.Target(k)); ok {
			records.Add(id)
		}
	}
	return records
}

// checkReplay returns an error wrapping access.ErrDenied when the subject of ctx cannot
// retrieve a source of the request or a record that res returns, create a record that
// res returns and that is not among found, or meet ownerNeeds, by committed policies. A
// record of an owned table that the subject owns needs nothing, as on the first create.
func (s *Service) checkReplay(
	ctx context.Context,
	tx gorp.Tx,
	sources []resource.ID,
	res Returns,
	found set.Set[resource.ID],
	ownerNeeds accessNeeds,
) error {
	subject := auth.GetSubject(ctx)
	notOwned := func(ids []resource.ID) ([]resource.ID, error) {
		kept := make([]resource.ID, 0, len(ids))
		for _, id := range ids {
			own, err := s.owns(ctx, tx, subject, gorp.Target{
				Table: string(id.Type),
				Key:   id.Key,
			})
			if err != nil {
				return nil, err
			}
			if !own {
				kept = append(kept, id)
			}
		}
		return kept, nil
	}
	retrieved, err := notOwned(unchanged(tx, res))
	if err != nil {
		return err
	}
	if err = s.check(ctx, tx, append(slices.Clip(sources), retrieved...)); err != nil {
		return err
	}
	objects, err := notOwned(res.Returned())
	if err != nil {
		return err
	}
	objects = lo.Reject(objects, func(id resource.ID, _ int) bool {
		return found.Contains(id)
	})
	needs := accessNeeds{
		access.ActionCreate: append(objects, ownerNeeds[access.ActionCreate]...),
		access.ActionUpdate: ownerNeeds[access.ActionUpdate],
	}
	enforcer := s.cfg.RBAC.NewEnforcer(s.cfg.DB)
	for _, action := range access.AllActions {
		if len(needs[action]) == 0 {
			continue
		}
		if err = enforcer.Enforce(ctx, access.Request{
			Subject: subject,
			Action:  action,
			Objects: lo.Uniq(needs[action]),
		}); err != nil {
			return err
		}
	}
	return nil
}

// hash returns the HMAC of req under ServiceConfig.IdempotencySecret. It leaves out a
// top-level dispatch_key, which names the session that sent the request, so a retry
// from a new session matches. MessagePack holds every value a request can carry,
// NaN and infinities included, and sorted map keys make equal requests hash equal.
func (s *Service) hash(req any) ([]byte, error) {
	b, err := xmsgpack.Marshal(req)
	if err != nil {
		return nil, err
	}
	dec := msgpack.NewDecoder(bytes.NewReader(b))
	dec.SetMapDecoder(decodeCanonicalMap)
	v, err := dec.DecodeInterface()
	if err != nil {
		return nil, err
	}
	if m, ok := v.(map[string]any); ok {
		delete(m, "dispatch_key")
	}
	mac := hmac.New(sha256.New, s.cfg.IdempotencySecret)
	enc := msgpack.NewEncoder(mac)
	enc.SetSortMapKeys(true)
	if err = enc.Encode(v); err != nil {
		return nil, err
	}
	return mac.Sum(nil), nil
}

// decodeCanonicalMap decodes a map with string keys, so that the encoder of hash sorts
// it. A key of another type, such as the port number of a device, becomes the string of
// its MessagePack bytes. A Go map has one key type, so no two keys collide.
func decodeCanonicalMap(dec *msgpack.Decoder) (any, error) {
	n, err := dec.DecodeMapLen()
	if err != nil || n == -1 {
		return nil, err
	}
	m := make(map[string]any, n)
	for range n {
		k, err := dec.DecodeInterface()
		if err != nil {
			return nil, err
		}
		v, err := dec.DecodeInterface()
		if err != nil {
			return nil, err
		}
		s, ok := k.(string)
		if !ok {
			b, err := msgpack.Marshal(k)
			if err != nil {
				return nil, err
			}
			s = string(b)
		}
		m[s] = v
	}
	return m, nil
}

// accept marks server as one that accepts an idempotency key.
func (s *Service) accept(server freighter.Transport) { s.mark(s.accepting, server) }

// mark adds server to servers.
func (s *Service) mark(
	servers set.Set[freighter.Transport],
	server freighter.Transport,
) {
	if !holdsMiddleware(server) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	servers.Add(server)
}

// holdsMiddleware reports whether Use on t keeps its middleware. A server held by
// value, such as a no-op server, gets Use on a copy, so it serves no request and needs
// no rejection. Its value may also be unhashable.
func holdsMiddleware(t freighter.Transport) bool {
	return reflect.ValueOf(t).Kind() == reflect.Pointer
}

// RejectKeys makes each of transports that no Create bound reject a request that
// carries an idempotency key, with a validation error. Call it after every Create.
func (s *Service) RejectKeys(transports ...freighter.Transport) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range transports {
		if holdsMiddleware(t) && !s.accepting.Contains(t) {
			t.Use(rejectKeys)
		}
	}
}

var rejectKeys = freighter.MiddlewareFunc(func(
	ctx freighter.Context,
	next freighter.Next,
) (freighter.Context, error) {
	if idempotency.Has(ctx.Params) {
		return freighter.Context{}, errors.Wrapf(
			validate.ErrValidation,
			"this route does not accept an %s",
			idempotency.Header,
		)
	}
	return next(ctx)
})

// start adds key to the keyed creates that are running. It returns false when key is
// already running.
func (s *Service) start(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running.Contains(key) {
		return false
	}
	s.running.Add(key)
	return true
}

// finish removes key from the keyed creates that are running.
func (s *Service) finish(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running.Remove(key)
}
