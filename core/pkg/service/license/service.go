// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package license verifies the license that a Core runs under. It checks the signature,
// machine binding, expiry, and version of a license when the Core opens and when a user
// activates one.
package license

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ServiceConfig is the configuration for a license service.
type ServiceConfig struct {
	// Instrumentation is for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	// DB is the database that stores accepted license keys and the clock mark.
	//
	// [REQUIRED]
	kv.DB
	// Key is a license key to accept when the service opens.
	//
	// [OPTIONAL] - Defaults to ""
	Key string
	// Anchors is the key set license keys are verified against.
	//
	// [OPTIONAL] - Defaults to the production keys.
	Anchors Anchors
	// Fingerprint identifies the machine to the license keys that are bound to one.
	//
	// [OPTIONAL] - Defaults to the hashes of the hardware addresses of this machine.
	Fingerprint Fingerprint
	// Version is this Core's version, checked against a license's version ceiling. An
	// empty version passes every ceiling.
	//
	// [OPTIONAL] - Defaults to ""
	Version string
	// Now returns the current time.
	//
	// [OPTIONAL] - Defaults to time.Now
	Now func() time.Time
	// CheckInterval is how often the service records the clock, then updates and
	// repeats its warning. While the clock is behind, the service checks it every
	// minute instead.
	//
	// [OPTIONAL] - Defaults to 1 hour
	CheckInterval time.Duration
	// WarningTime is how long before a license stops applying the warning starts.
	//
	// [OPTIONAL] - Defaults to 1 week
	WarningTime time.Duration
	// Grace is how long after a license stops applying it still counts.
	//
	// [OPTIONAL] - Defaults to 14 days
	Grace time.Duration
	// Rollback is how far behind the recorded clock the current clock may fall before
	// licenses with an expiry are treated as expired.
	//
	// [OPTIONAL] - Defaults to 24 hours
	Rollback time.Duration
	// Loopback is set when the Core listens only on loopback addresses. Only a loopback
	// Core accepts a Desktop license.
	//
	// [OPTIONAL] - Defaults to false
	Loopback *bool
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Validate validates the configuration for use in the service.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("anchors", c.Anchors)
	v.NotNil("now", c.Now)
	v.NonZero("check_interval", c.CheckInterval)
	v.NonZero("warning_time", c.WarningTime)
	v.NonZero("grace", c.Grace)
	v.NonZero("rollback", c.Rollback)
	v.NotNil("loopback", c.Loopback)
	return v.Error()
}

// Override replaces fields on c with valid fields from other.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Key = override.String(c.Key, other.Key)
	c.Anchors = override.Nil(c.Anchors, other.Anchors)
	c.Fingerprint = override.Slice(c.Fingerprint, other.Fingerprint)
	c.Version = override.String(c.Version, other.Version)
	c.Now = override.Nil(c.Now, other.Now)
	c.CheckInterval = override.Numeric(c.CheckInterval, other.CheckInterval)
	c.WarningTime = override.Numeric(c.WarningTime, other.WarningTime)
	c.Grace = override.Numeric(c.Grace, other.Grace)
	c.Rollback = override.Numeric(c.Rollback, other.Rollback)
	c.Loopback = override.Nil(c.Loopback, other.Loopback)
	return c
}

func defaultServiceConfig() ServiceConfig {
	return ServiceConfig{
		Anchors:       anchors,
		Now:           time.Now,
		CheckInterval: time.Hour,
		WarningTime:   7 * 24 * time.Hour,
		Grace:         14 * 24 * time.Hour,
		Rollback:      24 * time.Hour,
		Loopback:      new(false),
	}
}

const (
	// ResourceKey is the key of the license's resource ID.
	ResourceKey = "license"
	// SetChannelName is the channel the Core announces license changes on. Each sample
	// is ResourceKey, never the license itself, so a reader refetches it through the
	// permission checks of the retrieve endpoint.
	SetChannelName = "sy_license_set"
)

var (
	// prefix keys the accepted license keys. The stored value is the license key.
	prefix = []byte("license/")
	// legacyKey is where Cores before signed license keys stored a numeric key.
	legacyKey = []byte("bGljZW5zZUtleQ==")
	// markKey holds the latest clock reading the service has recorded.
	markKey = []byte("highWater")
)

// entryKey is where the license key with the given ID is stored.
func entryKey(jti uuid.UUID) []byte {
	return append(append([]byte{}, prefix...), jti.String()...)
}

// Service verifies the license a Core runs under.
type Service struct {
	cfg     ServiceConfig
	changes observe.Observer[string]
	// guard orders Run against Close.
	guard lifetime.Guard
	// clockBehind is set while the clock is more than Rollback behind the recorded
	// mark.
	clockBehind atomic.Bool
	// loadMu serializes load, so the last load to publish has seen every stored key.
	loadMu sync.Mutex
	mu     struct {
		sync.RWMutex
		info Info
	}
}

var _ io.Closer = &Service{}

// OpenService opens the service and activates cfg.Key when set. It returns an error
// when the machine fingerprint cannot be read. A refused cfg.Key is logged, and the
// service opens under the stored keys. A Core with no license opens in StateMissing.
// OpenService deletes the stored numeric license keys, which no Core accepts.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(defaultServiceConfig(), cfgs...)
	if err != nil {
		return nil, err
	}
	if cfg.Fingerprint == nil {
		if cfg.Fingerprint, err = readFingerprint(); err != nil {
			return nil, errors.Wrap(err, "failed to read the machine fingerprint")
		}
	}
	s := &Service{cfg: cfg, changes: observe.New[string]()}
	s.mu.info = Info{State: StateMissing, Fingerprint: s.cfg.Fingerprint}
	if err := s.syncClock(ctx); err != nil {
		return nil, err
	}
	if err := s.removeNumeric(ctx); err != nil {
		return nil, err
	}
	if err := s.load(ctx); err != nil {
		return nil, err
	}
	if cfg.Key == "" {
		s.logState()
	} else if _, err = s.Activate(ctx, cfg.Key); errors.Is(err, ErrLicense) {
		s.cfg.L.Error("refused the license key passed at startup", zap.Error(err))
		s.logState()
	} else if err != nil {
		return nil, err
	}
	return s, nil
}

// Run checks the clock and the license on each CheckInterval until ctx ends, then
// returns nil. A clock that was behind and catches up reloads the license only while
// Run runs. A second Run, or a Run after Close, returns an error.
func (s *Service) Run(ctx context.Context) error {
	if err := s.guard.Begin(); err != nil {
		return err
	}
	defer s.guard.End()
	pprof.Do(ctx, pprof.Labels("routine", "license"), s.monitor)
	return nil
}

// Close marks the Service closed. Call it after Run returns: while Run runs, Close
// returns an error.
func (s *Service) Close() error {
	_, err := s.guard.Close()
	return err
}

// OnChange calls handler with ResourceKey each time the value Retrieve returns may have
// changed.
func (s *Service) OnChange(handler func(context.Context, string)) observe.Disconnect {
	return s.changes.OnChange(handler)
}

// Retrieve returns what the service knows about this Core's license.
func (s *Service) Retrieve() Info {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mu.info
}

// Check returns nil while a license covers this Core, ErrMissing while none applies,
// and ErrExpired while the one that applies no longer covers it.
func (s *Service) Check() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mu.info.err()
}

func (i Info) err() error {
	switch i.State {
	case StateMissing:
		return ErrMissing
	case StateExpired:
		if i.Warning != "" {
			return errors.Wrap(ErrExpired, i.Warning)
		}
		return ErrExpired
	case StateOk:
		return nil
	default:
		return errors.Newf("unknown license state %q", i.State)
	}
}

// checkFit returns ErrFingerprint when lic is bound to other machines, and ErrEdition
// when it is a Desktop license and this Core is not loopback.
func (s *Service) checkFit(lic License) error {
	if !s.cfg.Fingerprint.Covers(lic.FingerprintScheme, lic.Fingerprints) {
		return ErrFingerprint
	}
	if lic.Edition == EditionDesktop && !*s.cfg.Loopback {
		return ErrEdition
	}
	return nil
}

// Activate verifies key, checks that it fits this Core and still covers it, and stores
// it. The service then applies the stored key open would pick, which is key unless a
// newer one is stored, and returns its info. Returns ErrInvalid, ErrFingerprint,
// ErrEdition, or ErrExpired when the key is refused.
func (s *Service) Activate(ctx context.Context, key string) (Info, error) {
	lic, err := Verify(s.cfg.Anchors, key)
	if err != nil {
		return Info{}, err
	}
	if err := s.checkFit(lic); err != nil {
		return Info{}, err
	}
	info := s.evaluate(lic, s.cfg.Version)
	if info.State != StateOk {
		return Info{}, info.err()
	}
	if err := s.cfg.Set(ctx, entryKey(lic.Jti), []byte(key)); err != nil {
		return Info{}, err
	}
	if err := s.load(ctx); err != nil {
		return Info{}, err
	}
	s.logState()
	return s.Retrieve(), nil
}

// Deactivate removes the stored license key with the given ID and returns the
// resulting state. Removing a key that is not stored changes nothing.
func (s *Service) Deactivate(ctx context.Context, jti uuid.UUID) (Info, error) {
	if err := s.cfg.Delete(ctx, entryKey(jti)); err != nil {
		return Info{}, err
	}
	if err := s.load(ctx); err != nil {
		return Info{}, err
	}
	s.logState()
	return s.Retrieve(), nil
}

// CheckChannelLimit returns ErrTooMany when inUse external channels exceed the
// license's cap, and nil while no license covers the Core.
func (s *Service) CheckChannelLimit(inUse types.Uint20) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	info := s.mu.info
	if info.State != StateOk || info.License.Channels == 0 {
		return nil
	}
	if uint32(inUse) > info.License.Channels {
		return newTooManyError(info.License.Channels)
	}
	return nil
}

// syncClock compares the clock with the recorded mark and moves the mark forward, never
// back. A clock more than Rollback behind the mark sets clockBehind until it catches
// up.
func (s *Service) syncClock(ctx context.Context) error {
	now := s.cfg.Now()
	raw, closer, err := s.cfg.Get(markKey)
	if errors.Is(err, query.ErrNotFound) {
		return s.recordClock(ctx, now)
	}
	if err != nil {
		return err
	}
	if len(raw) != 8 {
		return errors.Join(
			errors.Newf("license clock mark has %d bytes, want 8", len(raw)),
			closer.Close(),
		)
	}
	mark := time.Unix(0, int64(binary.LittleEndian.Uint64(raw)))
	if err := closer.Close(); err != nil {
		return err
	}
	behind := mark.Sub(now) > s.cfg.Rollback
	if s.clockBehind.Swap(behind) != behind {
		fields := []zap.Field{zap.Time("now", now), zap.Time("recorded", mark)}
		if behind {
			s.cfg.L.Warn(fmt.Sprintf(
				"system clock is more than %s behind the last recorded time, so "+
					"license terms cannot be checked until it catches up",
				s.cfg.Rollback,
			), fields...)
		} else {
			s.cfg.L.Info(
				"system clock caught up with the last recorded time, reloading the "+
					"license",
				fields...,
			)
		}
	}
	if now.After(mark) {
		return s.recordClock(ctx, now)
	}
	return nil
}

func (s *Service) recordClock(ctx context.Context, now time.Time) error {
	raw := make([]byte, 8)
	binary.LittleEndian.PutUint64(raw, uint64(now.UnixNano()))
	return s.cfg.Set(ctx, markKey, raw)
}

// removeNumeric deletes the numeric license keys that Cores before 0.60 stored.
func (s *Service) removeNumeric(ctx context.Context) error {
	var keys [][]byte
	_, closer, err := s.cfg.Get(legacyKey)
	if err == nil {
		if err := closer.Close(); err != nil {
			return err
		}
		keys = append(keys, legacyKey)
	} else if !errors.Is(err, query.ErrNotFound) {
		return err
	}
	iter, err := s.cfg.OpenIterator(kv.IterPrefix(prefix))
	if err != nil {
		return err
	}
	for iter.First(); iter.Valid(); iter.Next() {
		if numericFormat.Match(iter.Value()) {
			keys = append(keys, bytes.Clone(iter.Key()))
		}
	}
	if err := iter.Close(); err != nil {
		return err
	}
	for _, key := range keys {
		if err := s.cfg.Delete(ctx, key); err != nil {
			return err
		}
	}
	if len(keys) > 0 {
		s.cfg.L.Info(
			"removed stored numeric license keys, which this Core does not accept",
			zap.Int("count", len(keys)),
		)
	}
	return nil
}

// load applies the stored key that fits this machine. A key that still applies wins
// over one that no longer does, then the most recently issued wins, then the one that
// ends last.
func (s *Service) load(ctx context.Context) error {
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	chosen, err := s.pick(s.cfg.Version)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.mu.info = chosen
	s.mu.Unlock()
	s.changes.Notify(ctx, ResourceKey)
	return nil
}

// CheckUpdate returns the error of Check when a license covers a Core of version from,
// and nil otherwise. It refuses an update that leaves the license behind.
func (s *Service) CheckUpdate(from string) error {
	err := s.Check()
	if err == nil {
		return nil
	}
	before, pickErr := s.pick(from)
	if pickErr != nil {
		return errors.Combine(err, pickErr)
	}
	if before.State != StateOk {
		return nil
	}
	return err
}

// pick returns the info of the stored key that load applies to a Core of the given
// version.
func (s *Service) pick(version string) (Info, error) {
	iter, err := s.cfg.OpenIterator(kv.IterPrefix(prefix))
	if err != nil {
		return Info{}, err
	}
	var chosen *Info
	for iter.First(); iter.Valid(); iter.Next() {
		lic, err := Verify(s.cfg.Anchors, string(iter.Value()))
		if err != nil {
			s.cfg.L.Warn(
				"skipping a stored license key that no longer verifies",
				zap.Error(err),
			)
			continue
		}
		if err = s.checkFit(lic); err != nil {
			s.cfg.L.Warn(
				"skipping a stored license key that does not fit this Core",
				zap.Stringer("jti", lic.Jti),
				zap.Error(err),
			)
			continue
		}
		info := s.evaluate(lic, version)
		if chosen == nil || better(info, *chosen) {
			chosen = &info
		}
	}
	if err := iter.Close(); err != nil {
		return Info{}, err
	}
	if chosen == nil {
		return Info{State: StateMissing, Fingerprint: s.cfg.Fingerprint}, nil
	}
	return *chosen, nil
}

func better(a, b Info) bool {
	if okA, okB := a.State == StateOk, b.State == StateOk; okA != okB {
		return okA
	}
	if a.License.Iat != b.License.Iat {
		return a.License.Iat > b.License.Iat
	}
	aExp, bExp := a.License.Exp, b.License.Exp
	return bExp != nil && (aExp == nil || *aExp > *bExp)
}

const clockTemplate = "system clock is more than %s behind the last recorded time, " +
	"so the license term cannot be checked"

// evaluate decides the state a license puts a Core of the given version in at the
// current time.
func (s *Service) evaluate(lic License, version string) Info {
	info := Info{State: StateOk, Fingerprint: s.cfg.Fingerprint, License: &lic}
	termUnknown := lic.Exp != nil && s.clockBehind.Load()
	if lic.Exp != nil && !termUnknown {
		now, exp := s.cfg.Now(), time.Unix(int64(*lic.Exp), 0)
		if now.Before(exp) {
			if exp.Sub(now) <= s.cfg.WarningTime {
				info.Warning = "license expires on " + exp.Format(time.DateOnly)
			}
			return info
		}
		if graceEnd := exp.Add(s.cfg.Grace); now.Before(graceEnd) {
			info.Warning = fmt.Sprintf(
				"license expired on %s, grace period ends on %s",
				exp.Format(time.DateOnly),
				graceEnd.Format(time.DateOnly),
			)
			return info
		}
	}
	if lic.MaxVersion != nil && versionCovered(version, *lic.MaxVersion) {
		switch {
		case termUnknown:
			info.Warning = fmt.Sprintf(clockTemplate, s.cfg.Rollback)
		case lic.Exp != nil:
			info.Warning = fmt.Sprintf(
				"subscription ended on %s, this version is covered up to %s",
				time.Unix(int64(*lic.Exp), 0).Format(time.DateOnly),
				*lic.MaxVersion,
			)
		}
		return info
	}
	info.State = StateExpired
	switch {
	case termUnknown:
		info.Warning = fmt.Sprintf(clockTemplate, s.cfg.Rollback)
	case lic.MaxVersion != nil:
		info.Warning = fmt.Sprintf(
			"license covers versions up to %s, this Core is %s",
			*lic.MaxVersion,
			version,
		)
	}
	return info
}

// versionCovered reports whether version's major and minor are at most ceiling's. An
// unparsable version, such as an empty one, passes every ceiling.
func versionCovered(version, ceiling string) bool {
	maj, minor, ok := parseMinor(version)
	if !ok {
		return true
	}
	cMaj, cMin, ok := parseMinor(ceiling)
	if !ok {
		return false
	}
	return maj < cMaj || (maj == cMaj && minor <= cMin)
}

// parseMinor reads the leading "major.minor" of a version string.
func parseMinor(version string) (major, minor int, ok bool) {
	parts := strings.SplitN(strings.TrimPrefix(version, "v"), ".", 3)
	if len(parts) < 2 {
		return 0, 0, false
	}
	var err error
	if major, err = strconv.Atoi(parts[0]); err != nil {
		return 0, 0, false
	}
	if minor, err = strconv.Atoi(parts[1]); err != nil {
		return 0, 0, false
	}
	return major, minor, true
}

// clockRecheck is how often the service checks a clock that is behind.
const clockRecheck = time.Minute

func (s *Service) logState() {
	info := s.Retrieve()
	switch info.State {
	case StateOk:
		if info.License.Channels == 0 {
			s.cfg.L.Info("license active")
		} else {
			s.cfg.L.Infof("license active, limit is %d channels", info.License.Channels)
		}
		if info.Warning != "" {
			s.cfg.L.Warn(info.Warning)
		}
	case StateExpired:
		s.cfg.L.Error(info.err().Error())
	case StateMissing:
	default:
		panic(errors.Newf("license: unknown state %q", info.State))
	}
}

// refreshWarning updates the warning of the applied license to the current time. It
// never changes the state. Past the grace period, a license whose version cap does not
// cover this Core keeps its last warning.
func (s *Service) refreshWarning(ctx context.Context) {
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	info := s.Retrieve()
	if info.State != StateOk {
		return
	}
	next := s.evaluate(*info.License, s.cfg.Version)
	if next.State != StateOk || next.Warning == info.Warning {
		return
	}
	s.mu.Lock()
	s.mu.info = next
	s.mu.Unlock()
	s.changes.Notify(ctx, ResourceKey)
}

// monitor checks the clock, then updates and repeats the warning, on every check
// interval. The state changes here only when a clock that was behind catches up: a Core
// that opened covered stays covered until it restarts.
func (s *Service) monitor(ctx context.Context) {
	for {
		interval := s.cfg.CheckInterval
		if s.clockBehind.Load() {
			interval = min(interval, clockRecheck)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
		wasBehind := s.clockBehind.Load()
		// An error from a stop in the middle of a check is not a failure.
		if err := s.syncClock(ctx); err != nil {
			if ctx.Err() == nil {
				s.cfg.L.Warn("failed to check the clock", zap.Error(err))
			}
			continue
		}
		if s.clockBehind.Load() {
			continue
		}
		if wasBehind {
			if err := s.load(ctx); err != nil {
				if ctx.Err() == nil {
					s.cfg.L.Warn("failed to reload the license", zap.Error(err))
				}
				continue
			}
			s.logState()
			continue
		}
		s.refreshWarning(ctx)
		if info := s.Retrieve(); info.State == StateOk && info.Warning != "" {
			s.cfg.L.Warn(info.Warning)
		}
	}
}
