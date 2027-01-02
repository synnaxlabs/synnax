// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package auth

import (
	"cmp"
	"context"
	"maps"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	v3 "github.com/synnaxlabs/synnax/pkg/service/auth/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ServiceConfig is the configuration for opening a [Service].
type ServiceConfig struct {
	// DB stores sessions.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Authenticators checks proofs, one per accepted method.
	//
	// [REQUIRED]
	Authenticators Authenticators
	// Disabled reports whether a subject cannot log in. The Service checks it in the
	// transaction that opens each session. A disabled subject keeps its open sessions,
	// so whoever disables it also ends them.
	//
	// [OPTIONAL] - Defaults to no disabled subjects.
	Disabled func(ctx context.Context, tx gorp.Tx, subject resource.ID) (bool, error)
	// IdleTimeout ends a session that no request has used for this long.
	//
	// [OPTIONAL] - Defaults to [DefaultIdleTimeout].
	IdleTimeout time.Duration
	// Clock tells the time, for the idle timeout.
	//
	// [OPTIONAL] - Defaults to the system clock.
	Clock xtime.Clock
	// HoldCheckInterval is how often held sessions are checked against storage, so a
	// revocation the change feed dropped still ends its streams.
	//
	// [OPTIONAL] - Defaults to 30 seconds.
	HoldCheckInterval time.Duration
	// Instrumentation is for logging, tracing, metrics, etc.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// DefaultIdleTimeout is the default [ServiceConfig.IdleTimeout].
const DefaultIdleTimeout = 7 * 24 * time.Hour

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Authenticators = override.If(
		c.Authenticators,
		other.Authenticators,
		len(other.Authenticators.Methods()) > 0,
	)
	c.Disabled = override.Nil(c.Disabled, other.Disabled)
	c.IdleTimeout = override.Numeric(c.IdleTimeout, other.IdleTimeout)
	c.Clock = override.Nil(c.Clock, other.Clock)
	c.HoldCheckInterval = override.Numeric(c.HoldCheckInterval, other.HoldCheckInterval)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.Ternary(
		"authenticators",
		len(c.Authenticators.Methods()) == 0,
		"must not be empty",
	)
	v.Positive("idle_timeout", c.IdleTimeout)
	v.NotNil("clock", c.Clock)
	v.Positive("hold_check_interval", c.HoldCheckInterval)
	return v.Error()
}

// Service logs subjects in and checks the session tokens their requests carry.
type Service struct {
	cfg        ServiceConfig
	table      *gorp.Table[SessionKey, *Session]
	ended      *gorp.Table[SessionKey, *EndedSession]
	origins    *gorp.Table[SessionKey, *StoredOrigin]
	indexes    indexes
	disconnect observe.Disconnect
	// guard orders Run against Close.
	guard lifetime.Guard
	mu    struct {
		sync.Mutex
		holds map[SessionKey]*hold
		// seen leads the stored activity by up to a quarter of the idle timeout.
		seen map[SessionKey]telem.TimeStamp
	}
}

// hold counts the streams on this node that keep a session open.
type hold struct {
	count int
	ended chan struct{}
	over  bool
}

// OpenService opens a [Service] with the given configurations. Idle sessions end only
// while Run runs.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(
		ServiceConfig{
			IdleTimeout:       DefaultIdleTimeout,
			Clock:             xtime.Real,
			HoldCheckInterval: 30 * time.Second,
		},
		cfgs...,
	)
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg, indexes: newIndexes()}
	s.mu.holds = make(map[SessionKey]*hold)
	s.mu.seen = make(map[SessionKey]telem.TimeStamp)
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[SessionKey, *Session]{
		DB:              cfg.DB,
		Indexes:         s.indexes.all(),
		References:      s.indexes.references(),
		Migrations:      []gorp.Migration{v3.NewMigration(s.version)},
		Instrumentation: cfg.Instrumentation,
	}); err != nil {
		return nil, err
	}
	if s.ended, err = gorp.OpenTable(ctx, gorp.TableConfig[SessionKey, *EndedSession]{
		DB:              cfg.DB,
		Instrumentation: cfg.Instrumentation,
	}); err != nil {
		return nil, errors.Combine(err, s.table.Close())
	}
	if s.origins, err = gorp.OpenTable(
		ctx,
		gorp.TableConfig[SessionKey, *StoredOrigin]{
			DB:              cfg.DB,
			References:      storedOriginReferences(),
			Instrumentation: cfg.Instrumentation,
		},
	); err != nil {
		return nil, errors.Join(err, s.ended.Close(), s.table.Close())
	}
	s.disconnect = s.table.Observe().OnChange(s.endDeletedHolds)
	return s, nil
}

// IdleTimeout returns how long a session lives without use.
func (s *Service) IdleTimeout() time.Duration { return s.cfg.IdleTimeout }

// Run sweeps idle sessions and checks held sessions on their intervals until ctx ends,
// then returns nil once both stop. A second Run, or a Run after Close, returns an
// error.
func (s *Service) Run(ctx context.Context) error {
	if err := s.guard.Begin(); err != nil {
		return err
	}
	defer s.guard.End()
	var wg sync.WaitGroup
	wg.Go(func() {
		s.tick(ctx, "session_sweep", s.cfg.IdleTimeout/4, s.Sweep)
	})
	wg.Go(func() {
		s.tick(ctx, "session_hold_check", s.cfg.HoldCheckInterval, s.CheckHolds)
	})
	wg.Wait()
	return nil
}

// tick calls f every interval until ctx ends, and logs the errors of f under the
// routine name.
func (s *Service) tick(
	ctx context.Context,
	name string,
	interval time.Duration,
	f func(context.Context) error,
) {
	pprof.Do(ctx, pprof.Labels("routine", name), func(ctx context.Context) {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			// An error from a stop in the middle of f is not a failure.
			if err := f(ctx); err != nil && ctx.Err() == nil {
				s.cfg.L.Error(
					"session check failed",
					zap.String("routine", name),
					zap.Error(err),
				)
			}
		}
	})
}

// Close releases the resources of the Service. Call it after Run returns: while Run
// runs, Close returns an error and closes nothing.
func (s *Service) Close() error {
	if first, err := s.guard.Close(); !first || err != nil {
		return err
	}
	s.disconnect()
	return errors.Join(s.origins.Close(), s.ended.Close(), s.table.Close())
}

// Hold marks the session as kept open by a stream. A held session counts as active, so
// it never idles out, and every Sweep writes its activity. The returned channel closes
// when the session ends, by revocation or by a sweep. The caller must call release when
// the stream closes. Hold returns [ErrInvalidToken], or the error that says why the
// session ended, when no session has the key.
func (s *Service) Hold(
	ctx context.Context,
	key SessionKey,
) (ended <-chan struct{}, release func(), err error) {
	s.mu.Lock()
	h, ok := s.mu.holds[key]
	if !ok {
		h = &hold{ended: make(chan struct{})}
		s.mu.holds[key] = h
	}
	h.count++
	s.mu.Unlock()
	var once sync.Once
	release = func() {
		once.Do(func() {
			now := s.now()
			s.mu.Lock()
			defer s.mu.Unlock()
			if h.count--; h.count > 0 {
				return
			}
			delete(s.mu.holds, key)
			if !h.over {
				s.mu.seen[key] = max(s.mu.seen[key], now)
			}
		})
	}
	// registered before the lookup, so a deletion in between still ends the hold
	if err = s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		exists, err := s.NewRetrieve().Where(MatchKeys(key)).Exists(ctx, snap)
		if err != nil || exists {
			return err
		}
		return s.endedErr(ctx, snap, key, func([]byte) bool { return true })
	}); err != nil {
		release()
		return nil, nil, err
	}
	return h.ended, release, nil
}

// CheckHolds ends every held session that storage no longer has, and ends and deletes
// every one whose credential changed since login or no longer logs in. The change feed
// normally ends a held session as it is deleted, but it can drop notifications under
// load.
func (s *Service) CheckHolds(ctx context.Context) error {
	held := s.held()
	if len(held) == 0 {
		return nil
	}
	var (
		live    set.Set[SessionKey]
		stale   []SessionKey
		changed []SessionKey
	)
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		var sessions []Session
		if err := s.NewRetrieve().
			Where(MatchKeys(held...)).
			Entries(&sessions).
			Exec(ctx, snap); err != nil && !errors.Is(err, query.ErrNotFound) {
			return err
		}
		live = make(set.Set[SessionKey], len(sessions))
		for _, e := range sessions {
			err := s.assertCurrent(ctx, snap, e)
			switch {
			case err == nil:
				live.Add(e.Key)
			case errors.Is(err, errPasswordChanged):
				changed = append(changed, e.Key)
			case errors.Is(err, ErrInvalidToken):
				stale = append(stale, e.Key)
			default:
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if len(stale) > 0 {
		if err := s.logOut(ctx, stale...); err != nil {
			return err
		}
	}
	if len(changed) > 0 {
		if err := s.revoke(ctx, EndReasonPasswordChanged, changed...); err != nil {
			return err
		}
	}
	for _, key := range held {
		if !live.Contains(key) {
			s.endHold(key)
		}
	}
	return nil
}

// version returns the current version of the credential, an error wrapping
// query.ErrNotFound when no authenticator holds it, or one wrapping
// [ErrInvalidCredentials] when it no longer logs in.
func (s *Service) version(
	ctx context.Context,
	snap gorp.Snapshot,
	credential uuid.UUID,
) (telem.TimeStamp, error) {
	for _, m := range s.cfg.Authenticators.Methods() {
		v, err := s.cfg.Authenticators.get(m).Version(ctx, snap, credential)
		if !errors.Is(err, query.ErrNotFound) {
			return v, err
		}
	}
	return 0, errors.Wrapf(query.ErrNotFound, "credential %s", credential)
}

// assertCurrent returns nil when the session holds the current version of its
// credential in snap. It returns [errPasswordChanged] when the version is an older one,
// as a new API key secret keeps its sessions through SetCredentialVersion, and
// [ErrInvalidToken] when the method is off or the credential no longer logs in.
func (s *Service) assertCurrent(
	ctx context.Context,
	snap gorp.Snapshot,
	session Session,
) error {
	v, err := s.version(ctx, snap, session.Credential)
	if errors.Is(err, query.ErrNotFound) || errors.Is(err, ErrInvalidCredentials) {
		return ErrInvalidToken
	}
	if err != nil {
		return err
	}
	if session.CredentialVersion != v {
		return errPasswordChanged
	}
	return nil
}

// endedErr returns why a session ended: [errSessionRevoked], [errPasswordChanged], or
// [ErrInvalidToken] when the Core holds no reason or holder refuses the hash of its
// secret.
func (s *Service) endedErr(
	ctx context.Context,
	snap gorp.Snapshot,
	key SessionKey,
	holder func(hash []byte) bool,
) error {
	var e EndedSession
	if err := gorp.BindValue(s.ended.NewRetrieve().
		Where(gorp.MatchKeys[SessionKey, *EndedSession](key)), &e).
		Exec(ctx, snap); err != nil {
		if errors.Is(err, query.ErrNotFound) {
			return ErrInvalidToken
		}
		return err
	}
	if !holder(e.Hash) {
		return ErrInvalidToken
	}
	switch e.Reason {
	case EndReasonRevoked:
		return errSessionRevoked
	case EndReasonPasswordChanged:
		return errPasswordChanged
	default:
		return errors.Newf("session %s ended for an unknown reason %q", key, e.Reason)
	}
}

func (s *Service) endHold(key SessionKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, ok := s.mu.holds[key]; ok && !h.over {
		h.over = true
		close(h.ended)
	}
}

func (s *Service) endDeletedHolds(
	_ context.Context,
	changes gorp.TxReader[SessionKey, *Session],
) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range changes {
		if ch.Kind != gorp.ChangeDelete {
			continue
		}
		if h, ok := s.mu.holds[ch.Key]; ok && !h.over {
			h.over = true
			close(h.ended)
		}
	}
}

// held skips ended holds.
func (s *Service) held() []SessionKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]SessionKey, 0, len(s.mu.holds))
	for k, h := range s.mu.holds {
		if !h.over {
			keys = append(keys, k)
		}
	}
	return keys
}

// NewRetrieve opens a query for sessions.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{gorp: s.table.NewRetrieve(), indexes: s.indexes}
}

// NewWriter opens a [Writer] that runs in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{svc: s, tx: tx}
}

// Methods returns the methods the Service accepts, sorted.
func (s *Service) Methods() []Method {
	return s.cfg.Authenticators.Methods()
}

// Accepts returns a validation error when the Service does not accept method.
func (s *Service) Accepts(method Method) error {
	if s.cfg.Authenticators.get(method) == nil {
		return errors.Wrapf(validate.ErrValidation, "method %s is not accepted", method)
	}
	return nil
}

const maxClientLength = 128

// cleanClient returns name as a session stores it.
func cleanClient(name string) string {
	runes := []rune(strings.Map(func(r rune) rune {
		return lo.Ternary(unicode.IsPrint(r), r, -1)
	}, strings.ToValidUTF8(name, "")))
	return string(runes[:min(len(runes), maxClientLength)])
}

// LogIn checks the proof with the authenticator for its method and opens a session from
// origin for the identity it proves. It returns the session and its token, which is
// shown once. A proof for a method with no authenticator is a validation error. It
// returns [ErrInvalidCredentials] and opens nothing when the credential changes or
// stops logging in after the check. When the proof is right but the subject is
// disabled, it returns an error that says so.
//
// The Core sets when the session opened, and keeps at most 128 characters of the client
// name, without control characters.
func (s *Service) LogIn(
	ctx context.Context,
	proof Proof,
	origin Origin,
) (Session, string, error) {
	method, err := proof.method()
	if err != nil {
		return Session{}, "", err
	}
	if err := s.Accepts(method); err != nil {
		return Session{}, "", err
	}
	identity, err := s.cfg.Authenticators.get(method).Authenticate(ctx, proof)
	if err != nil {
		return Session{}, "", err
	}
	var (
		session Session
		token   string
	)
	if err := s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
		// The proof check ran outside the write lock, since a check can be slow.
		v, err := s.version(ctx, tx, identity.Credential)
		if errors.Is(err, query.ErrNotFound) ||
			(err == nil && v != identity.Version) {
			return errors.Wrap(
				ErrInvalidCredentials,
				"the credential changed after its proof",
			)
		}
		if err != nil {
			return err
		}
		session, token, err = s.NewWriter(tx).open(ctx, identity, origin)
		if err != nil || method != MethodAPIKey {
			return err
		}
		return s.cfg.Authenticators.APIKey.MarkUsed(
			ctx,
			tx,
			map[uuid.UUID]telem.TimeStamp{identity.Credential: session.LastActive},
		)
	}); err != nil {
		return Session{}, "", err
	}
	return session, token, nil
}

// Authenticate returns the session a token belongs to and counts the request as
// activity. It returns [ErrInvalidToken] when no session matches the token, or the
// session's credential no longer logs in or its method is off. The error says so when a
// person ended the session or its password changed since login. It returns
// [ErrExpiredToken] when the session has been idle for the idle timeout. It deletes a
// session that it refuses. The Core forgets why a session ended after the idle timeout.
// Authenticate reads two records under the shared read lock, so it waits for a write
// that is in progress. It stores the SHA-384 hash in place of a SHA-256 hash from an
// earlier release.
func (s *Service) Authenticate(ctx context.Context, token string) (Session, error) {
	key, secret, err := ParseToken(tokenPrefix, token)
	if err != nil {
		return Session{}, err
	}
	var (
		session      Session
		currentErr   error
		match, stale bool
	)
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		if err := s.NewRetrieve().
			Where(MatchKeys(key)).
			Entry(&session).
			Exec(ctx, snap); err != nil {
			if errors.Is(err, query.ErrNotFound) {
				return s.endedErr(ctx, snap, key, func(hash []byte) bool {
					match, _ := MatchSecret(hash, secret)
					return match
				})
			}
			return err
		}
		if match, stale = MatchSecret(session.Hash, secret); !match {
			return ErrInvalidToken
		}
		currentErr = s.assertCurrent(ctx, snap, session)
		return nil
	}); err != nil {
		return Session{}, err
	}
	if currentErr != nil {
		return Session{}, s.refuse(ctx, key, currentErr)
	}
	now := s.now()
	if !s.see(key, session.LastActive, now) {
		if err := s.logOut(ctx, key); err != nil {
			return Session{}, err
		}
		return Session{}, ErrExpiredToken
	}
	if stale {
		if session.Hash, err = s.rehash(ctx, key, session.Hash, secret); err != nil {
			return Session{}, err
		}
	}
	if time.Duration(now-session.LastActive) > s.cfg.IdleTimeout/4 {
		if err := s.touch(ctx, map[SessionKey]telem.TimeStamp{key: now}); err != nil {
			return Session{}, err
		}
		session.LastActive = now
	}
	return session, nil
}

// LoadOrigins sets the origin of each session from snap. [Service.Authenticate] and
// [Service.NewRetrieve] leave it out. A session that an earlier release opened has
// none.
func (s *Service) LoadOrigins(
	ctx context.Context,
	snap gorp.Snapshot,
	sessions ...*Session,
) error {
	if len(sessions) == 0 {
		return nil
	}
	keys := lo.Map(sessions, func(e *Session, _ int) SessionKey { return e.Key })
	var stored []StoredOrigin
	if err := gorp.BindValues(s.origins.NewRetrieve().
		Where(gorp.MatchKeys[SessionKey, *StoredOrigin](keys...)), &stored).
		Exec(ctx, snap); errors.Skip(err, query.ErrNotFound) != nil {
		return err
	}
	origins := lo.SliceToMap(stored, func(o StoredOrigin) (SessionKey, *Origin) {
		return o.Key, &o.Origin
	})
	for _, e := range sessions {
		e.Origin = origins[e.Key]
	}
	return nil
}

// LoadLastActive raises the last use of each session to the newest one that this Core
// knows, because storage can trail it. A held session is in use now.
func (s *Service) LoadLastActive(sessions ...*Session) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range sessions {
		used := s.mu.seen[e.Key]
		if h, ok := s.mu.holds[e.Key]; ok && !h.over {
			used = now
		}
		e.LastActive = max(e.LastActive, used)
	}
}

// refuse returns cause, the error of assertCurrent for the session with the given key.
// When cause says that the session is not current, refuse first ends the session. It
// returns the error of that write if it fails.
func (s *Service) refuse(ctx context.Context, key SessionKey, cause error) error {
	var err error
	switch {
	case errors.Is(cause, errPasswordChanged):
		err = s.revoke(ctx, EndReasonPasswordChanged, key)
	case errors.Is(cause, ErrInvalidToken):
		err = s.logOut(ctx, key)
	}
	return cmp.Or(err, cause)
}

func (s *Service) lastSeen(key SessionKey) telem.TimeStamp {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mu.seen[key]
}

// see marks key as active at now and returns true, or returns false without a mark
// when the session has been idle for the idle timeout since stored or its last mark.
func (s *Service) see(key SessionKey, stored, now telem.TimeStamp) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Duration(now-max(stored, s.mu.seen[key])) > s.cfg.IdleTimeout {
		return false
	}
	s.mu.seen[key] = now
	return true
}

// forget also drops every session not in a non-nil keep.
func (s *Service) forget(keep set.Set[SessionKey], keys ...SessionKey) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range keys {
		delete(s.mu.seen, k)
	}
	if keep == nil {
		return
	}
	for k := range s.mu.seen {
		if !keep.Contains(k) {
			delete(s.mu.seen, k)
		}
	}
}

// logOut ends the sessions with the given keys. Unknown keys are ignored.
func (s *Service) logOut(ctx context.Context, keys ...SessionKey) error {
	s.forget(nil, keys...)
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return s.NewWriter(tx).Delete(ctx, keys...)
	})
}

// revoke ends the sessions with the given keys and keeps the reason. Unknown keys are
// ignored.
func (s *Service) revoke(
	ctx context.Context,
	reason EndReason,
	keys ...SessionKey,
) error {
	s.forget(nil, keys...)
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return s.NewWriter(tx).Revoke(ctx, reason, keys...)
	})
}

// sweepEnded deletes the reasons that are older than the idle timeout. A client that
// was away for longer lost its session to the timeout anyway.
func (s *Service) sweepEnded(ctx context.Context, now telem.TimeStamp) error {
	cutoff := now - telem.TimeStamp(s.cfg.IdleTimeout)
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return s.ended.NewDelete().
			Where(gorp.Match(
				func(_ gorp.Context, e *EndedSession) (bool, error) {
					return e.Time < cutoff, nil
				},
			)).
			Exec(ctx, tx)
	})
}

// Sweep writes the activity of every held session, then ends every other session whose
// stored activity is older than the idle timeout plus a quarter. A Core writes a
// session's activity up to a quarter period late, so a stored mark can trail a session
// that is still live. It also forgets why a session ended once the idle timeout passes.
func (s *Service) Sweep(ctx context.Context) error {
	now := s.now()
	if err := s.sweepEnded(ctx, now); err != nil {
		return err
	}
	cutoff := now - telem.TimeStamp(s.cfg.IdleTimeout+s.cfg.IdleTimeout/4)
	// collected before the read, so a hold registered after it is never ended here
	held := set.New(s.held()...)
	var all []Session
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.NewRetrieve().Entries(&all).Exec(ctx, snap)
	}); err != nil {
		return err
	}
	keep := make(set.Set[SessionKey], len(all))
	marks := make(map[SessionKey]telem.TimeStamp)
	var idle []SessionKey
	for _, e := range all {
		keep.Add(e.Key)
		if held.Contains(e.Key) {
			marks[e.Key] = now
			continue
		}
		if e.LastActive >= cutoff {
			continue
		}
		if seen := s.lastSeen(e.Key); seen >= cutoff {
			marks[e.Key] = seen
			continue
		}
		idle = append(idle, e.Key)
	}
	for key := range held {
		if !keep.Contains(key) {
			s.endHold(key)
		}
	}
	if err := s.touch(ctx, marks); err != nil {
		return err
	}
	s.forget(keep, idle...)
	if len(idle) == 0 {
		return nil
	}
	s.cfg.L.Info("ending idle sessions", zap.Int("count", len(idle)))
	return s.logOut(ctx, idle...)
}

func (s *Service) now() telem.TimeStamp { return telem.NewTimeStamp(s.cfg.Clock.Now()) }

// rehash stores and returns the current hash of secret for the session. It leaves the
// session alone when its hash changed after the check, and returns [ErrInvalidToken]
// when the session ended after the check.
func (s *Service) rehash(
	ctx context.Context,
	key SessionKey,
	checked, secret []byte,
) ([]byte, error) {
	hash := HashSecret(secret)
	return hash, Rehasher[SessionKey, *Session]{
		Table: s.table,
		Hash:  func(session *Session) *[]byte { return &session.Hash },
		Gone:  ErrInvalidToken,
	}.Rehash(ctx, s.cfg.DB, key, checked, hash)
}

// touch stores marks as the last activity of the sessions, and as the last use of the
// API keys that opened them.
func (s *Service) touch(
	ctx context.Context,
	marks map[SessionKey]telem.TimeStamp,
) error {
	if len(marks) == 0 {
		return nil
	}
	keys := slices.Collect(maps.Keys(marks))
	return s.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var sessions []Session
		// a session that ended since the caller read it has no activity to mark
		if err := gorp.BindValues(s.table.NewRetrieve().
			Where(gorp.MatchKeys[SessionKey, *Session](keys...)), &sessions).
			Exec(ctx, tx); errors.Skip(err, query.ErrNotFound) != nil {
			return err
		}
		uses := make(map[uuid.UUID]telem.TimeStamp, len(sessions))
		for i := range sessions {
			mark, credential := marks[sessions[i].Key], sessions[i].Credential
			sessions[i].LastActive = mark
			uses[credential] = max(uses[credential], mark)
		}
		if err := s.table.NewCreate().
			Entries(new(lo.ToSlicePtr(sessions))).
			Exec(ctx, tx); err != nil || s.cfg.Authenticators.APIKey == nil {
			return err
		}
		return s.cfg.Authenticators.APIKey.MarkUsed(ctx, tx, uses)
	})
}

// Writer ends and opens sessions in one transaction. It makes no identity check: the
// caller authorizes the change.
type Writer struct {
	svc *Service
	tx  gorp.Tx
}

// Delete ends the sessions with the given keys, and keeps no reason. It is for a
// session that its own holder ends or replaces. Unknown keys are ignored.
func (w Writer) Delete(ctx context.Context, keys ...SessionKey) error {
	if err := w.svc.origins.NewDelete().
		Where(gorp.MatchKeys[SessionKey, *StoredOrigin](keys...)).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	return w.svc.table.NewDelete().
		Where(gorp.MatchKeys[SessionKey, *Session](keys...)).
		Exec(ctx, w.tx)
}

// Revoke ends the sessions with the given keys. A client that still holds one of their
// tokens gets the error of reason for the idle timeout. Unknown keys are ignored.
func (w Writer) Revoke(
	ctx context.Context,
	reason EndReason,
	keys ...SessionKey,
) error {
	return w.revoke(ctx, reason, MatchKeys(keys...))
}

// RevokeCredential ends every session the credentials opened, as Revoke does.
func (w Writer) RevokeCredential(
	ctx context.Context,
	reason EndReason,
	credentials ...uuid.UUID,
) error {
	return w.revoke(ctx, reason, MatchCredentials(credentials...))
}

func (w Writer) retrieve(ctx context.Context, filter Filter) ([]Session, error) {
	var sessions []Session
	err := w.svc.NewRetrieve().Where(filter).Entries(&sessions).Exec(ctx, w.tx)
	return sessions, errors.Skip(err, query.ErrNotFound)
}

func (w Writer) revoke(ctx context.Context, reason EndReason, filter Filter) error {
	sessions, err := w.retrieve(ctx, filter)
	if err != nil || len(sessions) == 0 {
		return err
	}
	now := w.svc.now()
	ended := lo.Map(sessions, func(s Session, _ int) *EndedSession {
		return &EndedSession{Key: s.Key, Hash: s.Hash, Reason: reason, Time: now}
	})
	if err := w.svc.ended.NewCreate().Entries(&ended).Exec(ctx, w.tx); err != nil {
		return err
	}
	return w.Delete(ctx, lo.Map(sessions, func(s Session, _ int) SessionKey {
		return s.Key
	})...)
}

// RevokeSubject ends every session of the subject.
func (w Writer) RevokeSubject(ctx context.Context, subject resource.ID) error {
	sessions, err := w.retrieve(ctx, MatchSubjects(subject))
	if err != nil {
		return err
	}
	return w.Delete(ctx, lo.Map(sessions, func(s Session, _ int) SessionKey {
		return s.Key
	})...)
}

// SetCredentialVersion keeps every session of the credential open across a change of
// its secret to version.
func (w Writer) SetCredentialVersion(
	ctx context.Context,
	credential uuid.UUID,
	version telem.TimeStamp,
) error {
	var sessions []Session
	if err := w.svc.NewRetrieve().
		Where(MatchCredentials(credential)).
		Entries(&sessions).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	for i := range sessions {
		sessions[i].CredentialVersion = version
	}
	return w.svc.table.NewCreate().Entries(new(lo.ToSlicePtr(sessions))).Exec(ctx, w.tx)
}

// Open opens a session from origin for the subject on the credential at its version in
// tx, and returns the session and its token, which is shown once. It returns an error
// wrapping query.ErrNotFound when no authenticator holds the credential, one wrapping
// [ErrInvalidCredentials] when the credential no longer logs in, and one that says so
// when the subject is disabled.
func (w Writer) Open(
	ctx context.Context,
	subject resource.ID,
	credential uuid.UUID,
	origin Origin,
) (Session, string, error) {
	v, err := w.svc.version(ctx, w.tx, credential)
	if err != nil {
		return Session{}, "", err
	}
	return w.open(
		ctx,
		Identity{Subject: subject, Credential: credential, Version: v},
		origin,
	)
}

func (w Writer) open(
	ctx context.Context,
	identity Identity,
	origin Origin,
) (Session, string, error) {
	if w.svc.cfg.Disabled != nil {
		disabled, err := w.svc.cfg.Disabled(ctx, w.tx, identity.Subject)
		if err != nil {
			return Session{}, "", err
		}
		if disabled {
			return Session{}, "", errUserDisabled
		}
	}
	now := w.svc.now()
	session := Session{
		Key:               uuid.New(),
		Subject:           identity.Subject,
		Credential:        identity.Credential,
		CredentialVersion: identity.Version,
		LastActive:        now,
		Origin: &Origin{
			Created: now,
			Client:  cleanClient(origin.Client),
			Address: origin.Address,
		},
	}
	token, hash, err := NewToken(tokenPrefix, session.Key)
	if err != nil {
		return Session{}, "", err
	}
	session.Hash = hash
	if err := w.svc.table.NewCreate().Entry(&session).Exec(ctx, w.tx); err != nil {
		return Session{}, "", err
	}
	stored := StoredOrigin{
		Key:     session.Key,
		Subject: session.Subject,
		Origin:  *session.Origin,
	}
	if err := w.svc.origins.NewCreate().Entry(&stored).Exec(ctx, w.tx); err != nil {
		return Session{}, "", err
	}
	return session, token, nil
}
