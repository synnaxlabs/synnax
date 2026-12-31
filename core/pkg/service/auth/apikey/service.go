// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package apikey authenticates subjects by API key. A subject holds any number of
// [APIKey] records, and the package implements [auth.Authenticator] for
// [auth.MethodAPIKey].
package apikey

import (
	"context"
	"maps"
	"slices"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey/versions"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

const prefix = "syk_"

// useInterval is the least time between two stored uses of a key.
const useInterval = telem.Hour

// ServiceConfig is the configuration for opening a [Service].
type ServiceConfig struct {
	// DB stores API keys.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Clock tells the time, for key expiry.
	//
	// [OPTIONAL] - Defaults to the system clock.
	Clock xtime.Clock
	// MaxLifetime is the longest lifetime of a key that a client creates.
	//
	// [OPTIONAL] - Defaults to zero, which means no limit.
	MaxLifetime telem.TimeSpan
	// Instrumentation is for logging, tracing, metrics, etc.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Clock = override.Nil(c.Clock, other.Clock)
	c.MaxLifetime = override.Numeric(c.MaxLifetime, other.MaxLifetime)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("clock", c.Clock)
	return v.Error()
}

// Service stores API keys and checks proofs of them.
type Service struct {
	cfg     ServiceConfig
	table   *gorp.Table[Key, *APIKey]
	indexes indexes
}

var _ auth.KeyAuthenticator = (*Service)(nil)

// OpenService opens a [Service] with the given configurations.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{Clock: xtime.Real}, cfgs...)
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg, indexes: newIndexes()}
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *APIKey]{
		DB:              cfg.DB,
		Indexes:         s.indexes.all(),
		References:      s.indexes.references(),
		Migrations:      versions.Migrations,
		IdempotencyData: true,
		Instrumentation: cfg.Instrumentation,
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// Close closes the service and releases its resources.
func (s *Service) Close() error { return s.table.Close() }

// Idempotency returns the idempotency index of API keys.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a query for stored API keys.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{gorp: s.table.NewRetrieve(), indexes: s.indexes}
}

// NewWriter opens a [Writer] that runs in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{svc: s, tx: tx}
}

func (s *Service) now() telem.TimeStamp { return telem.NewTimeStamp(s.cfg.Clock.Now()) }

// MaxLifetime returns the longest lifetime of a key that a client creates, or zero when
// there is no limit.
func (s *Service) MaxLifetime() telem.TimeSpan { return s.cfg.MaxLifetime }

// expires returns when a key created at now with expiry stops logging in.
func (s *Service) expires(now telem.TimeStamp, expiry Expiry) (telem.TimeStamp, error) {
	maxLifetime := s.cfg.MaxLifetime
	capped := maxLifetime > 0
	v := validate.New()
	switch e := expiry.Variant.(type) {
	case nil, LongestExpiry:
		return s.longest(now), nil
	case LifetimeExpiry:
		v.Ternary("expiry.value", e.Value <= 0, "must be positive")
		v.Ternaryf(
			"expiry.value",
			capped && e.Value > maxLifetime,
			"must be at most %s",
			maxLifetime,
		)
		if err := v.Error(); err != nil {
			return 0, err
		}
		return now.Add(e.Value), nil
	case AtExpiry:
		v.Ternary("expiry.value", e.Value <= now, "must be in the future")
		v.Ternaryf(
			"expiry.value",
			capped && e.Value > now.Add(maxLifetime),
			"must be at most %s from now",
			maxLifetime,
		)
		if err := v.Error(); err != nil {
			return 0, err
		}
		return e.Value, nil
	default:
		panic(errors.Newf("api_key: unknown expiry %T", e))
	}
}

// Expired reports whether k has expired by the clock of the service.
func (s *Service) Expired(k APIKey) bool {
	return s.now() >= k.Expires
}

func (s *Service) longest(now telem.TimeStamp) telem.TimeStamp {
	if s.cfg.MaxLifetime == 0 {
		return telem.TimeStampMax
	}
	return now.Add(s.cfg.MaxLifetime)
}

// renewedExpiry returns the expiry of k after a rotation at now: as far from now as
// k's expiry was from its last rotation, at most the maximum lifetime.
func (s *Service) renewedExpiry(k APIKey, now telem.TimeStamp) telem.TimeStamp {
	lifetime := k.Rotated.Span(k.Expires)
	if k.Expires == telem.TimeStampMax ||
		(s.cfg.MaxLifetime != 0 && lifetime > s.cfg.MaxLifetime) {
		return s.longest(now)
	}
	return now.Add(lifetime)
}

// Authenticate implements [auth.Authenticator]. It accepts the key's current secret,
// and its previous secret until the current secret logs in. A malformed key, an unknown
// key, a wrong secret, and an expired key all return [auth.ErrInvalidCredentials]. A
// login with the current secret stores its SHA-384 hash in place of a SHA-256 hash from
// an earlier release.
func (s *Service) Authenticate(
	ctx context.Context,
	proof auth.Proof,
) (auth.Identity, error) {
	creds, ok := proof.Variant.(auth.APIKeyProof)
	if !ok {
		return auth.Identity{}, errors.Wrapf(
			validate.ErrValidation,
			"API key authenticator cannot check a %T proof",
			proof.Variant,
		)
	}
	if err := creds.Validate(); err != nil {
		return auth.Identity{}, err
	}
	var p proven
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		p, err = s.verify(ctx, snap, creds.Key)
		return err
	}); err != nil {
		return auth.Identity{}, err
	}
	if !p.previous && len(p.PreviousHash) > 0 {
		if err := s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return s.NewWriter(tx).dropPrevious(ctx, creds.Key)
		}); err != nil {
			return auth.Identity{}, err
		}
	}
	if p.stale {
		if err := s.rehash(ctx, p.Key, p.Hash, p.secret); err != nil {
			return auth.Identity{}, err
		}
	}
	return auth.Identity{
		Subject:    p.Subject,
		Credential: p.Key,
		Version:    p.Rotated,
	}, nil
}

// proven is an API key and how a token proved it.
type proven struct {
	APIKey
	// secret is the secret that the token holds.
	secret []byte
	// previous is true when secret is the key's previous secret.
	previous bool
	// stale is true when secret is the current secret and Hash is its SHA-256 hash.
	stale bool
}

// verify returns the key that token proves with its current or previous secret. It
// returns [auth.ErrInvalidCredentials] when token proves no key or the key has expired.
func (s *Service) verify(
	ctx context.Context,
	snap gorp.Snapshot,
	token string,
) (proven, error) {
	key, secret, err := auth.ParseToken(prefix, token)
	if err != nil {
		return proven{}, auth.ErrInvalidCredentials
	}
	var k APIKey
	if err = s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&k).
		Exec(ctx, snap); err != nil {
		if errors.Is(err, query.ErrNotFound) {
			return proven{}, auth.ErrInvalidCredentials
		}
		return proven{}, err
	}
	current, stale := auth.MatchSecret(k.Hash, secret)
	previous, _ := auth.MatchSecret(k.PreviousHash, secret)
	if !current && !previous {
		return proven{}, auth.ErrInvalidCredentials
	}
	if s.Expired(k) {
		return proven{}, errors.Wrap(auth.ErrInvalidCredentials, "API key expired")
	}
	return proven{
		APIKey:   k,
		secret:   secret,
		previous: previous,
		stale:    current && stale,
	}, nil
}

// rehash stores the current hash of secret for the key, unless its hash changed after
// the check. It returns auth.ErrInvalidCredentials when the key was deleted after the
// check.
func (s *Service) rehash(ctx context.Context, key Key, checked, secret []byte) error {
	hash := auth.HashSecret(secret)
	return auth.Rehasher[Key, *APIKey]{
		Table: s.table,
		Hash:  func(k *APIKey) *[]byte { return &k.Hash },
		Gone:  auth.ErrInvalidCredentials,
	}.Rehash(ctx, s.cfg.DB, key, checked, hash)
}

// Version implements [auth.Authenticator]. An API key gets a new version at each
// rotation. An expired key returns [auth.ErrInvalidCredentials], so its sessions end.
func (s *Service) Version(
	ctx context.Context,
	snap gorp.Snapshot,
	credential uuid.UUID,
) (telem.TimeStamp, error) {
	var keys []APIKey
	// Each request of a session from another method misses here. The error that Gorp
	// builds for a missing key costs more than the read.
	if err := gorp.BindValues(s.table.NewRetrieve(), &keys).
		Where(gorp.MatchKeys[Key, *APIKey](credential)).
		SkipMissingKeys().
		Exec(ctx, snap); err != nil {
		return 0, err
	}
	if len(keys) == 0 {
		return 0, query.ErrNotFound
	}
	k := keys[0]
	if s.Expired(k) {
		return 0, errors.Wrapf(auth.ErrInvalidCredentials, "API key %s expired", k.Key)
	}
	return k.Rotated, nil
}

// MarkUsed implements [auth.KeyAuthenticator]. It stores a use only when the key has no
// stored use in the hour before it, so a client that logs in often rarely causes a
// write.
func (s *Service) MarkUsed(
	ctx context.Context,
	tx gorp.Tx,
	uses map[uuid.UUID]telem.TimeStamp,
) error {
	var keys []APIKey
	if err := gorp.BindValues(s.table.NewRetrieve(), &keys).
		Where(gorp.MatchKeys[Key, *APIKey](slices.Collect(maps.Keys(uses))...)).
		SkipMissingKeys().
		Exec(ctx, tx); err != nil {
		return err
	}
	var due []*APIKey
	for i := range keys {
		k, at := &keys[i], uses[keys[i].Key]
		if k.LastUsed == nil || k.LastUsed.Span(at) >= useInterval {
			k.LastUsed = &at
			due = append(due, k)
		}
	}
	if len(due) == 0 {
		return nil
	}
	return s.table.NewCreate().Entries(&due).Exec(ctx, tx)
}
