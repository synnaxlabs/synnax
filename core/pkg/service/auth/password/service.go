// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package password authenticates subjects by username and password. It stores one
// [Password] per subject and implements [auth.Authenticator] for
// [auth.MethodPassword].
package password

import (
	"bytes"
	"context"
	"runtime"
	"time"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a [Service].
type ServiceConfig struct {
	// DB stores passwords.
	//
	// [REQUIRED]
	DB *gorp.DB
	// FIPS restricts password hashing to PBKDF2, the one password hash NIST approves.
	// With it on, the service refuses to check a bcrypt or Argon2id hash.
	//
	// [OPTIONAL] - Defaults to false.
	FIPS *bool
	// WeakHashes makes each new hash take the least work its algorithm allows, so specs
	// that hash many passwords run fast. A weak hash is easy to crack, so a Core never
	// sets it.
	//
	// [OPTIONAL] - Defaults to false.
	WeakHashes *bool
	// MaxConcurrentHashes is the most password checks that run at once. A check
	// includes the hash that upgrades the stored password or, in HashProven, hashes the
	// new one. Each Argon2id hash holds about 19 MiB.
	//
	// [OPTIONAL] - Defaults to the number of CPUs.
	MaxConcurrentHashes int
	// HashWait is how long a password check waits for a free slot before it fails with
	// [auth.ErrBusy].
	//
	// [OPTIONAL] - Defaults to 2 seconds.
	HashWait time.Duration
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
	c.FIPS = override.Nil(c.FIPS, other.FIPS)
	c.WeakHashes = override.Nil(c.WeakHashes, other.WeakHashes)
	c.MaxConcurrentHashes = override.Numeric(
		c.MaxConcurrentHashes,
		other.MaxConcurrentHashes,
	)
	c.HashWait = override.Numeric(c.HashWait, other.HashWait)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("fips", c.FIPS)
	v.NotNil("weak_hashes", c.WeakHashes)
	v.Positive("max_concurrent_hashes", c.MaxConcurrentHashes)
	v.Positive("hash_wait", c.HashWait)
	return v.Error()
}

// Service stores passwords and checks proofs of them.
type Service struct {
	cfg      ServiceConfig
	table    *gorp.Table[Key, *Password]
	indexes  indexes
	folded   *gorp.LookupIndex[Key, *Password, string]
	current  hasher
	accepted []verifier
	// dummy is a hash of the current algorithm that a login with an unknown username
	// checks, so that it takes as long as a login with a known one.
	dummy []byte
	slots chan struct{}
}

var _ auth.Authenticator = (*Service)(nil)

// OpenService opens a [Service] with the given configurations.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(
		ServiceConfig{
			FIPS:                new(false),
			WeakHashes:          new(false),
			MaxConcurrentHashes: runtime.NumCPU(),
			HashWait:            2 * time.Second,
		},
		cfgs...,
	)
	if err != nil {
		return nil, err
	}
	s := &Service{
		cfg:     cfg,
		indexes: newIndexes(),
		folded: gorp.NewLookupIndex[Key, *Password, string](
			"folded_username",
			func(p *Password) string { return foldUsername(p.Username) },
		),
		slots: make(chan struct{}, cfg.MaxConcurrentHashes),
	}
	s.current, s.accepted = hashers(*cfg.FIPS, *cfg.WeakHashes)
	if s.dummy, err = s.current.hash("dummy"); err != nil {
		return nil, err
	}
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Password]{
		DB:              cfg.DB,
		Indexes:         append(s.indexes.all(), s.folded),
		References:      s.indexes.references(),
		Instrumentation: cfg.Instrumentation,
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// Close closes the service and releases its resources.
func (s *Service) Close() error { return s.table.Close() }

// NewRetrieve opens a query for stored passwords.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{gorp: s.table.NewRetrieve(), indexes: s.indexes}
}

// NewWriter opens a [Writer] that runs in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{svc: s, tx: tx}
}

// Authenticate implements [auth.Authenticator]. It checks the password that Find
// returns for the proof's username. An unknown username and a wrong password both
// return [auth.ErrInvalidCredentials]. A hash made by an algorithm the service does not
// accept also fails with it, and names the algorithm. A password whose hash is not
// current, or has weaker parameters than a current hash, is stored again with the
// current algorithm. When too many checks run at once and none ends within the
// configured wait, Authenticate returns [auth.ErrBusy].
func (s *Service) Authenticate(
	ctx context.Context,
	proof auth.Proof,
) (auth.Identity, error) {
	creds, ok := proof.Variant.(auth.PasswordProof)
	if !ok {
		return auth.Identity{}, errors.Wrapf(
			validate.ErrValidation,
			"password authenticator cannot check a %T proof",
			proof.Variant,
		)
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return auth.Identity{}, err
	}
	defer release()
	p, h, err := s.verify(ctx, creds)
	if err != nil {
		return auth.Identity{}, err
	}
	if h != s.current || s.current.weaker(p.Hash) {
		if err := s.rehash(ctx, p.Key, p.Hash, creds.Password); err != nil {
			return auth.Identity{}, err
		}
	}
	return identityOf(p), nil
}

// verify checks the password after its snapshot closes, since a check is slow. The
// caller holds a hash slot.
func (s *Service) verify(
	ctx context.Context,
	creds auth.PasswordProof,
) (Password, verifier, error) {
	if err := creds.Validate(); err != nil {
		return Password{}, nil, err
	}
	var p Password
	err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		p, err = s.Find(ctx, snap, creds.Username)
		return err
	})
	found := err == nil
	if err != nil && !errors.Is(err, query.ErrNotFound) {
		return Password{}, nil, err
	}
	if !found {
		if err := s.current.verify(s.dummy, creds.Password); err != nil &&
			!errors.Is(err, auth.ErrInvalidCredentials) {
			return Password{}, nil, err
		}
		return Password{}, nil, auth.ErrInvalidCredentials
	}
	h, err := s.check(p, creds)
	if err != nil {
		return Password{}, nil, err
	}
	return p, h, nil
}

// acquire waits for a free hash slot and returns the function that frees it.
func (s *Service) acquire(ctx context.Context) (func(), error) {
	release := func() { <-s.slots }
	select {
	case s.slots <- struct{}{}:
		return release, nil
	default:
	}
	timer := time.NewTimer(s.cfg.HashWait)
	defer timer.Stop()
	select {
	case s.slots <- struct{}{}:
		return release, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, auth.ErrBusy
	}
}

// Find returns the password whose username equals username, or else the one password
// whose username differs from it only in case. It returns an error wrapping
// query.ErrNotFound when no password matches, or when several match only in case.
func (s *Service) Find(
	ctx context.Context,
	snap gorp.Snapshot,
	username string,
) (Password, error) {
	var p Password
	err := s.NewRetrieve().Where(MatchUsernames(username)).Entry(&p).Exec(ctx, snap)
	if !errors.Is(err, query.ErrNotFound) {
		return p, err
	}
	var matches []Password
	if key := foldUsername(username); key != "" {
		if err = s.NewRetrieve().
			Where(s.matchFolded(key)).
			Entries(&matches).
			Exec(ctx, snap); err != nil {
			return Password{}, err
		}
	}
	if len(matches) != 1 {
		return Password{}, errors.Wrapf(query.ErrNotFound, "username %s", username)
	}
	return matches[0], nil
}

// matchFolded matches the passwords whose usernames fold to key.
func (s *Service) matchFolded(key string) Filter {
	return func(Retrieve) gorp.Filter[Key, *Password] { return s.folded.Filter(key) }
}

func (s *Service) check(p Password, creds auth.PasswordProof) (verifier, error) {
	h, ok := s.verifierFor(p.Hash)
	if !ok {
		return nil, errors.Wrap(
			auth.ErrInvalidCredentials,
			"the stored hash uses an algorithm this Core does not accept",
		)
	}
	if err := h.verify(p.Hash, creds.Password); err != nil {
		return nil, err
	}
	return h, nil
}

// Hash is a password hash made outside any write transaction, since hashing is slow.
// Only Service.Hash and Service.HashProven make one.
type Hash struct {
	value []byte
	// proven is the identity whose password a proof matched before the hash, or nil.
	proven *auth.Identity
}

// check returns auth.ErrInvalidCredentials when a proof came before h and stored is no
// longer the password it proved.
func (h Hash) check(stored Password) error {
	if h.proven == nil ||
		(h.proven.Credential == stored.Key && h.proven.Version == stored.Created) {
		return nil
	}
	return errors.Wrap(
		auth.ErrInvalidCredentials,
		"the password changed after its proof",
	)
}

// Hash hashes plaintext with the current algorithm. It returns a validation error when
// plaintext is empty.
func (s *Service) Hash(plaintext string) (Hash, error) {
	if plaintext == "" {
		return Hash{}, errors.Wrap(validate.ErrValidation, "password: required")
	}
	value, err := s.current.hash(plaintext)
	return Hash{value: value}, err
}

// HashProven checks proof against the stored passwords, then hashes plaintext. A write
// of the hash returns auth.ErrInvalidCredentials when the proven password changes
// first. HashProven returns the errors of Authenticate and Hash.
func (s *Service) HashProven(
	ctx context.Context,
	proof auth.PasswordProof,
	plaintext string,
) (Hash, error) {
	release, err := s.acquire(ctx)
	if err != nil {
		return Hash{}, err
	}
	defer release()
	p, _, err := s.verify(ctx, proof)
	if err != nil {
		return Hash{}, err
	}
	identity := identityOf(p)
	h, err := s.Hash(plaintext)
	if err != nil {
		return Hash{}, err
	}
	h.proven = &identity
	return h, nil
}

func identityOf(p Password) auth.Identity {
	return auth.Identity{Subject: p.Subject, Credential: p.Key, Version: p.Created}
}

// Version implements [auth.Authenticator]. A password's version changes each time the
// password is set.
func (s *Service) Version(
	ctx context.Context,
	snap gorp.Snapshot,
	credential uuid.UUID,
) (telem.TimeStamp, error) {
	var p Password
	err := s.NewRetrieve().Where(MatchKeys(credential)).Entry(&p).Exec(ctx, snap)
	return p.Created, err
}

func (s *Service) verifierFor(hash []byte) (verifier, bool) {
	for _, h := range s.accepted {
		if h.made(hash) {
			return h, true
		}
	}
	return nil, false
}

// rehash leaves the record alone when its hash changed after the check. The caller
// holds a hash slot.
func (s *Service) rehash(
	ctx context.Context,
	key Key,
	checked []byte,
	plaintext string,
) error {
	hash, err := s.current.hash(plaintext)
	if err != nil {
		return err
	}
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return s.table.NewUpdate().
			Where(gorp.MatchKeys[Key, *Password](key)).
			Change(func(_ gorp.Context, p *Password) *Password {
				if bytes.Equal(p.Hash, checked) {
					p.Hash = hash
				}
				return p
			}).
			Exec(ctx, tx)
	})
}
