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
	// Retrieve returns the response of a create that made keys, read through tx. It
	// returns query.ErrNotFound when a record is gone. A write it makes, such as a new
	// secret for a record whose secret the Core does not keep, finishes the create, so
	// it needs the access of a create, not of an update or a delete.
	Retrieve func(ctx context.Context, tx gorp.Tx, keys []K) (RS, error)
}

// Create binds create to server as Write does, and lets the server accept an
// idempotency key. A request with no key runs create as Write runs it. A request with a
// key runs create once, and records what it made in replay.Index, in the same
// transaction. A later request from the same subject with the same key and request
// replays the create: it returns what replay.Retrieve reads, and needs create and
// retrieve on each record that the response returns. Each write that replay.Retrieve
// makes needs what the same write would need in a create. The response must implement
// Returns. A request with the same key and another request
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
	server.BindHandler(func(ctx context.Context, req RQ) (res RS, err error) {
		var (
			key   string
			keyed bool
		)
		if md, ok := ctx.(freighter.Context); ok {
			if key, keyed, err = idempotency.Key(md.Params); err != nil {
				return res, err
			}
		}
		if !keyed {
			return unkeyed(ctx, req)
		}
		scope := auth.GetSubject(ctx).String()
		hash, err := s.hash(req)
		if err != nil {
			return res, err
		}
		running := scope + "\x00" + reqType + "\x00" + key
		if !s.start(running) {
			return res, idempotency.ErrInProgress
		}
		defer s.finish(running)
		var sources []resource.ID
		if c, ok := any(req).(Copy); ok {
			sources = c.Sources()
		}
		err = s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if n, ok := any(req).(Named); ok {
				if err := s.enforceNamed(ctx, tx, n.Named()); err != nil {
					return err
				}
			}
			rec, err := replay.Index.Get(tx, scope, key)
			if err == nil {
				if !hmac.Equal(rec.Hash, hash) {
					return idempotency.ErrMismatch
				}
				if res, err = replay.Retrieve(ctx, tx, rec.Keys); err != nil {
					return err
				}
				return s.checkReplay(ctx, tx, sources, res)
			}
			if !errors.Is(err, query.ErrNotFound) {
				return err
			}
			if res, err = create(ctx, tx, req); err != nil {
				return err
			}
			if err = replay.Index.Set(ctx, tx, scope, key, gorp.IdempotencyRecord[K]{
				Keys:      replay.Keys(res),
				Hash:      hash,
				CreatedAt: s.cfg.Now(),
			}); err != nil {
				return err
			}
			return s.check(ctx, tx, append(slices.Clip(sources), unchanged(tx, res)...))
		})
		if err != nil {
			var zero RS
			return zero, err
		}
		return res, nil
	})
}

// checkReplay returns an error wrapping access.ErrDenied when the subject of ctx cannot
// retrieve a source of the request, create or retrieve a record that res returns, or
// make the writes of the replay as a create, by committed policies.
func (s *Service) checkReplay(
	ctx context.Context,
	tx gorp.Tx,
	sources []resource.ID,
	res Returns,
) error {
	changes := gorp.ChangesOf(tx)
	for i := range changes {
		changes[i].Kind = gorp.ChangeCreate
	}
	if err := s.checkChanges(
		ctx,
		tx,
		append(slices.Clip(sources), unchanged(tx, res)...),
		changes,
	); err != nil {
		return err
	}
	returned := res.Returned()
	if len(returned) == 0 {
		return nil
	}
	return s.cfg.RBAC.NewEnforcer(s.cfg.DB).Enforce(ctx, access.Request{
		Subject: auth.GetSubject(ctx),
		Action:  access.ActionCreate,
		Objects: lo.Uniq(returned),
	})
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
	var v any
	if err = xmsgpack.Unmarshal(b, &v); err != nil {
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

// accept marks server as one that accepts an idempotency key.
func (s *Service) accept(server freighter.Transport) {
	if !holdsMiddleware(server) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accepting.Add(server)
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
