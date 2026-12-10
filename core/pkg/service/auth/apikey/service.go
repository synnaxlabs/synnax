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
	"bytes"
	"context"
	"crypto/subtle"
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
	v := validate.New("apikey")
	v.NotNil("db", c.DB)
	v.NotNil("clock", c.Clock)
	return v.Error()
}

// Service stores API keys and checks proofs of them.
type Service struct {
	cfg     ServiceConfig
	table   *gorp.Table[Key, APIKey]
	indexes indexes
}

var _ auth.Authenticator = (*Service)(nil)

// OpenService opens a [Service] with the given configurations.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{Clock: xtime.Real}, cfgs...)
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg, indexes: newIndexes()}
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, APIKey]{
		DB:              cfg.DB,
		Indexes:         s.indexes.all(),
		References:      s.indexes.references(),
		Migrations:      versions.Migrations,
		Instrumentation: cfg.Instrumentation,
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// Close closes the service and releases its resources.
func (s *Service) Close() error { return s.table.Close() }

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

// Expires returns when a key created now with expiry stops logging in. An expiry with
// no variant is the longest one. It returns a validation error when a lifetime is not
// positive, a time is not in the future, or either is past the maximum lifetime.
func (s *Service) Expires(expiry Expiry) (telem.TimeStamp, error) {
	now := s.now()
	maxLifetime := s.cfg.MaxLifetime
	capped := maxLifetime > 0
	v := validate.New("api_key")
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

func (s *Service) expired(k APIKey) bool {
	return s.now() >= k.Expires
}

func (s *Service) longest(now telem.TimeStamp) telem.TimeStamp {
	if s.cfg.MaxLifetime == 0 {
		return telem.TimeStampMax
	}
	return now.Add(s.cfg.MaxLifetime)
}

// renewedExpiry returns the expiry of k after a rotation at now: as far from now as
// k's expiry was from its creation, at most the maximum lifetime.
func (s *Service) renewedExpiry(k APIKey, now telem.TimeStamp) telem.TimeStamp {
	lifetime := k.Created.Span(k.Expires)
	if k.Expires == telem.TimeStampMax ||
		(s.cfg.MaxLifetime != 0 && lifetime > s.cfg.MaxLifetime) {
		return s.longest(now)
	}
	return now.Add(lifetime)
}

// Authenticate implements [auth.Authenticator]. It accepts the key's current secret,
// and its previous secret until the current secret logs in or the pending session
// handles a request. A malformed key, an unknown key, a wrong secret, and an expired
// key all return [auth.ErrInvalidCredentials].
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
	var (
		k        APIKey
		previous bool
	)
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		k, previous, err = s.verify(ctx, snap, creds.Key)
		return err
	}); err != nil {
		return auth.Identity{}, err
	}
	if !previous && len(k.PreviousHash) > 0 {
		if err := s.confirm(ctx, k.Key, func(stored APIKey) bool {
			return bytes.Equal(stored.Hash, k.Hash)
		}); err != nil {
			return auth.Identity{}, err
		}
	}
	return auth.Identity{
		Subject:    k.Subject,
		Credential: k.Key,
		Version:    k.Created,
	}, nil
}

// Confirm implements [auth.Confirmer].
func (s *Service) Confirm(ctx context.Context, credential, session uuid.UUID) error {
	var k APIKey
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.NewRetrieve().Where(MatchKeys(credential)).Entry(&k).Exec(ctx, snap)
	}); err != nil {
		return err
	}
	if len(k.PreviousHash) == 0 || k.PendingSession != session {
		return nil
	}
	return s.confirm(ctx, k.Key, func(stored APIKey) bool {
		return stored.PendingSession == session
	})
}

// confirm ends the previous secret of the key when received returns true for the key
// as stored. received tells that the holder of the current secret has it.
func (s *Service) confirm(
	ctx context.Context,
	key Key,
	received func(APIKey) bool,
) error {
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var k APIKey
		if err := s.NewRetrieve().
			Where(MatchKeys(key)).
			Entry(&k).
			Exec(ctx, tx); err != nil {
			return err
		}
		if len(k.PreviousHash) == 0 || !received(k) {
			return nil
		}
		k.PreviousHash, k.PendingSession = nil, uuid.Nil()
		return s.NewWriter(tx).write(ctx, &k)
	})
}

// verify returns the key that token proves, and true when token holds the key's
// previous secret.
func (s *Service) verify(
	ctx context.Context,
	snap gorp.Snapshot,
	token string,
) (APIKey, bool, error) {
	key, hash, err := auth.ParseToken(prefix, token)
	if err != nil {
		return APIKey{}, false, auth.ErrInvalidCredentials
	}
	var k APIKey
	if err = s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&k).
		Exec(ctx, snap); err != nil {
		if errors.Is(err, query.ErrNotFound) {
			return APIKey{}, false, auth.ErrInvalidCredentials
		}
		return APIKey{}, false, err
	}
	current := subtle.ConstantTimeCompare(k.Hash, hash) == 1
	previous := subtle.ConstantTimeCompare(k.PreviousHash, hash) == 1
	if !current && !previous {
		return APIKey{}, false, auth.ErrInvalidCredentials
	}
	if s.expired(k) {
		return APIKey{}, false, errors.Wrap(
			auth.ErrInvalidCredentials,
			"API key expired",
		)
	}
	return k, previous, nil
}

// Version implements [auth.Authenticator]. An API key gets a new version at each
// rotation. An expired key returns [auth.ErrInvalidCredentials], so its sessions end.
func (s *Service) Version(
	ctx context.Context,
	snap gorp.Snapshot,
	credential uuid.UUID,
) (telem.TimeStamp, error) {
	var k APIKey
	if err := s.NewRetrieve().
		Where(MatchKeys(credential)).
		Entry(&k).
		Exec(ctx, snap); err != nil {
		return 0, err
	}
	if s.expired(k) {
		return 0, errors.Wrapf(auth.ErrInvalidCredentials, "API key %s expired", k.Key)
	}
	return k.Created, nil
}
