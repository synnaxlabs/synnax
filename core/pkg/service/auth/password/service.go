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
	"context"
	"crypto/cipher"
	"runtime"
	"time"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password/versions"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ServiceConfig is the configuration for opening a [Service].
type ServiceConfig struct {
	// DB stores passwords.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Cipher encrypts each stored hash, with the key of its password as the associated
	// data. It must not change while the DB holds passwords.
	//
	// [REQUIRED]
	Cipher cipher.AEAD
	// FIPS makes the service refuse to check a bcrypt or Argon2id hash, since NIST
	// approves only PBKDF2. The service makes PBKDF2 hashes in both modes. Without
	// FIPS, it stores a bcrypt or Argon2id password again with PBKDF2 at the next
	// login.
	//
	// [OPTIONAL] - Defaults to false.
	FIPS *bool
	// WeakHashes makes each new hash take the least work its algorithm allows, so specs
	// that hash many passwords run fast. A weak hash is easy to crack, so a Core never
	// sets it.
	//
	// [OPTIONAL] - Defaults to false.
	WeakHashes *bool
	// MaxConcurrentHashes is the most password checks and new hashes that run at once.
	// A check includes the hash that upgrades the stored password or, in HashProven,
	// hashes the new one. Without FIPS, a failed check also checks an Argon2id hash,
	// which holds about 19 MiB.
	//
	// [OPTIONAL] - Defaults to half of the CPUs, and at least 1, so that a flood of
	// logins leaves CPU time for the rest of the Core.
	MaxConcurrentHashes int
	// HashWait is how long a password check or a new hash waits for a free slot before
	// it fails with [auth.ErrBusy]. HashQueued has no such limit.
	//
	// [OPTIONAL] - Defaults to 3 seconds, which leaves a slow check 2 seconds of the 5
	// second read timeout of the Python client.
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
	c.Cipher = override.Nil(c.Cipher, other.Cipher)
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
	v.NotNil("cipher", c.Cipher)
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
	current  pbkdf2Hasher
	accepted []verifier
	// pads are the dummy hashes that a failed login checks, so that it costs about the
	// same for an unknown username as for a known one, whatever the stored algorithm.
	pads  []pad
	slots chan struct{}
	// queued has room for one call of HashQueued. The others wait for it, so that a
	// script that creates many users puts one hash at a time in the line of the logins.
	queued chan struct{}
}

var _ auth.Authenticator = (*Service)(nil)

// OpenService opens a [Service] with the given configurations.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(
		ServiceConfig{
			FIPS:                new(false),
			WeakHashes:          new(false),
			MaxConcurrentHashes: max(1, runtime.GOMAXPROCS(0)/2),
			HashWait:            3 * time.Second,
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
			func(p *Password) string { return FoldUsername(p.Username) },
		),
		slots:  make(chan struct{}, cfg.MaxConcurrentHashes),
		queued: make(chan struct{}, 1),
	}
	s.current, s.accepted, s.pads = hashers(*cfg.FIPS, *cfg.WeakHashes)
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Password]{
		DB:              cfg.DB,
		Indexes:         append(s.indexes.all(), s.folded),
		References:      s.indexes.references(),
		Migrations:      versions.NewMigrations(cfg.Cipher),
		Instrumentation: cfg.Instrumentation,
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// Close closes the service and releases its resources.
func (s *Service) Close() error { return s.table.Close() }

// Observe returns an observable that notifies on each committed change to the stored
// passwords.
func (s *Service) Observe() observe.Observable[gorp.TxReader[Key, *Password]] {
	return s.table.Observe()
}

// NewRetrieve opens a query for stored passwords.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{gorp: s.table.NewRetrieve(), indexes: s.indexes}
}

// NewWriter opens a [Writer] that runs in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{svc: s, tx: tx}
}

// Authenticate implements [auth.Authenticator]. It checks the password that Find
// returns for the proof's username. An unknown username, a wrong password, and a hash
// made by an algorithm the service does not accept all return the same
// [auth.ErrInvalidCredentials], and the last one also logs a warning. A password whose
// hash is not current, or has weaker parameters than a current hash, is stored again
// with the current algorithm. A password whose hash a reset of the secrets key cleared
// fails with [auth.ErrInvalidCredentials]. When too many checks run at once and none
// ends within the configured wait, Authenticate returns [auth.ErrBusy]. A stored hash
// that the cipher cannot decrypt is corrupt, as a malformed hash is: Authenticate
// returns an error that is not [auth.ErrInvalidCredentials], so a caller does not take
// it for a wrong password.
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
	p, h, plain, err := s.verify(ctx, creds)
	if err != nil {
		return auth.Identity{}, err
	}
	if h != s.current || s.current.weaker(plain) {
		if err := s.rehash(ctx, p.Key, p.Hash, creds.Password); err != nil {
			return auth.Identity{}, err
		}
	}
	return identityOf(p), nil
}

// verify checks the password after its snapshot closes, since a check is slow. It
// returns the stored password, the verifier that checked it, and its decrypted hash.
// The caller holds a hash slot.
func (s *Service) verify(
	ctx context.Context,
	creds auth.PasswordProof,
) (Password, verifier, []byte, error) {
	if err := creds.Validate(); err != nil {
		return Password{}, nil, nil, err
	}
	var p Password
	err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		p, err = s.Find(ctx, snap, creds.Username)
		return err
	})
	if err != nil && !errors.Is(err, query.ErrNotFound) {
		return Password{}, nil, nil, err
	}
	// A reset of the secrets key clears the hash and keeps the record.
	if err != nil || len(p.Hash) == 0 {
		return Password{}, nil, nil, errors.Combine(
			auth.ErrInvalidCredentials,
			s.checkPads(nil, creds.Password),
		)
	}
	plain, err := s.open(p)
	if err != nil {
		return Password{}, nil, nil, err
	}
	h, err := s.check(plain, creds)
	if err != nil {
		return Password{}, nil, nil, err
	}
	return p, h, plain, nil
}

// acquire waits for a free hash slot and returns the function that frees it. When the
// context has ended by the time the wait expires, acquire returns the context's error.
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
		if err := ctx.Err(); err != nil {
			return nil, err
		}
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
	if key := FoldUsername(username); key != "" {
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

// check verifies creds against hash. When the check fails, it also checks the pads, so
// that each failed login runs one PBKDF2 or bcrypt check and, without FIPS, one
// Argon2id check. The PBKDF2 check costs about the same as a bcrypt check at the
// default cost or a PBKDF2 check with HMAC-SHA-256 at 600,000 iterations, within about
// 12%.
func (s *Service) check(hash []byte, creds auth.PasswordProof) (verifier, error) {
	h, ok := s.verifierFor(hash)
	if !ok {
		s.cfg.L.Warn(
			"FIPS mode does not accept the hash of the stored password, so the user "+
				"cannot log in. Set the password again",
			zap.String("username", creds.Username),
		)
		return nil, errors.Combine(
			auth.ErrInvalidCredentials,
			s.checkPads(nil, creds.Password),
		)
	}
	if err := h.verify(hash, creds.Password); err != nil {
		return nil, errors.Combine(err, s.checkPads(h, creds.Password))
	}
	return h, nil
}

// checkPads checks the dummy hashes that checked, the verifier of the stored hash or
// nil when there is none, did not stand in for. An Argon2id check stands in for the
// Argon2id pad, and any other check stands in for the PBKDF2 pad. It returns an error
// only when a check fails for a reason other than a wrong password.
func (s *Service) checkPads(checked verifier, plaintext string) error {
	_, checkedArgon2id := checked.(argon2idVerifier)
	var errs error
	for _, p := range s.pads {
		_, padArgon2id := p.verifier.(argon2idVerifier)
		if checked != nil && padArgon2id == checkedArgon2id {
			continue
		}
		// A dummy check returns nil when plaintext is the dummy's own plaintext.
		if err := p.verify(p.dummy, plaintext); !errors.Is(
			err,
			auth.ErrInvalidCredentials,
		) {
			errs = errors.Combine(errs, err)
		}
	}
	return errs
}

// seal encrypts hash for the password with key.
func (s *Service) seal(key Key, hash []byte) []byte {
	return s.cfg.Cipher.Seal(nil, nil, hash, key[:])
}

// open decrypts the stored hash of p.
func (s *Service) open(p Password) ([]byte, error) {
	hash, err := s.cfg.Cipher.Open(nil, nil, p.Hash, p.Key[:])
	if err != nil {
		return nil, errors.Wrapf(err, "decrypt the stored hash of password %s", p.Key)
	}
	return hash, nil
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

// Hash hashes plaintext, a password to set, with the current algorithm. It returns a
// validation error that names the limit when plaintext breaks a limit of [Plaintext],
// and one that says so when plaintext is a common password. It returns [auth.ErrBusy]
// when no hash slot frees within the configured wait.
func (s *Service) Hash(ctx context.Context, plaintext string) (Hash, error) {
	if err := validateNew(plaintext); err != nil {
		return Hash{}, err
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return Hash{}, err
	}
	defer release()
	return Hash{value: s.current.hash(plaintext)}, nil
}

// HashQueued hashes plaintext as Hash does, but never fails with [auth.ErrBusy]. Calls
// run one at a time, and wait until ctx ends. The wait has no other limit, so the
// caller must first check that the request may set the passwords of other users.
func (s *Service) HashQueued(ctx context.Context, plaintext string) (Hash, error) {
	if err := validateNew(plaintext); err != nil {
		return Hash{}, err
	}
	leave, err := enter(ctx, s.queued)
	if err != nil {
		return Hash{}, err
	}
	defer leave()
	release, err := enter(ctx, s.slots)
	if err != nil {
		return Hash{}, err
	}
	defer release()
	return Hash{value: s.current.hash(plaintext)}, nil
}

// enter waits for room in line until ctx ends. It returns the function that gives the
// room back.
func enter(ctx context.Context, line chan struct{}) (leave func(), err error) {
	select {
	case line <- struct{}{}:
		return func() { <-line }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// validateNew checks that plaintext may become a password.
func validateNew(plaintext string) error {
	if err := (Plaintext{Password: plaintext}).Validate(); err != nil {
		return err
	}
	if isCommon(plaintext) {
		return validate.PathedError(
			validate.Errorf("is too common, use a different one"),
			"password",
		)
	}
	return nil
}

// HashProven checks proof against the stored passwords and hashes plaintext. A write of
// the hash returns auth.ErrInvalidCredentials when the proven password changes first.
// HashProven returns the errors of Authenticate and Hash, and a validation error of
// plaintext before any error of proof.
func (s *Service) HashProven(
	ctx context.Context,
	proof auth.PasswordProof,
	plaintext string,
) (Hash, error) {
	if err := validateNew(plaintext); err != nil {
		return Hash{}, err
	}
	release, err := s.acquire(ctx)
	if err != nil {
		return Hash{}, err
	}
	defer release()
	p, _, _, err := s.verify(ctx, proof)
	if err != nil {
		return Hash{}, err
	}
	identity := identityOf(p)
	return Hash{value: s.current.hash(plaintext), proven: &identity}, nil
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

// rehash leaves the record alone when its stored ciphertext changed after the check.
// Each seal uses a random nonce, so a new hash of the same password changes it too.
// It returns auth.ErrInvalidCredentials when the record was deleted after the check.
// The caller holds a hash slot.
func (s *Service) rehash(
	ctx context.Context,
	key Key,
	checked []byte,
	plaintext string,
) error {
	return auth.Rehasher[Key, *Password]{
		Table: s.table,
		Hash:  func(p *Password) *[]byte { return &p.Hash },
		Gone:  auth.ErrInvalidCredentials,
	}.Rehash(ctx, s.cfg.DB, key, checked, s.seal(key, s.current.hash(plaintext)))
}

// Unapproved returns the user name of each stored password whose hash FIPS mode
// refuses: every hash that is not PBKDF2. It skips each password whose hash a reset of
// the secrets key cleared. It also skips each password that it cannot decrypt, and
// returns their errors joined.
func (s *Service) Unapproved(
	ctx context.Context,
	snap gorp.Snapshot,
) ([]string, error) {
	var stored []Password
	if err := s.NewRetrieve().Entries(&stored).Exec(ctx, snap); err != nil {
		return nil, err
	}
	var (
		names []string
		errs  []error
	)
	for _, p := range stored {
		if len(p.Hash) == 0 {
			continue
		}
		hash, err := s.open(p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !owaspPBKDF2SHA512.made(hash) && !owaspPBKDF2SHA256.made(hash) {
			names = append(names, p.Username)
		}
	}
	return names, errors.Join(errs...)
}
