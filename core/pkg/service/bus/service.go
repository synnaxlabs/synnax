// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bus

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	xconfig "github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/content"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/validate"
)

// taskConfig is a pointer to the stored config type of a read or write task.
type taskConfig[C any] interface {
	*C
	SetKey(key uuid.UUID)
	Patch(c patch.Cursor) error
	HashContent(h *content.Hash)
	Validate() error
}

// ServiceConfig is the configuration for opening a Service. R and W are the stored
// config types of the read and write tasks of one make.
type ServiceConfig[R, W gorp.Entry[uuid.UUID]] struct {
	// DB is the database config records are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Channels looks up the channels that config bindings read from and write to.
	//
	// [REQUIRED]
	Channels icdv0.Channels
	// ICD holds the ICDs whose messages configs read and send.
	//
	// [REQUIRED]
	ICD *icd.Service
	// Make is the make of the devices that the tasks talk to, such as tcp. The task
	// types are <make>_read and <make>_write.
	//
	// [REQUIRED]
	Make string
	// ReadLadder decodes read task configs at every version that the make exported.
	//
	// [REQUIRED]
	ReadLadder imex.Ladder[R]
	// WriteLadder decodes write task configs at every version that the make exported.
	//
	// [REQUIRED]
	WriteLadder imex.Ladder[W]
	// ReadReferences are the references that read task configs hold besides the one to
	// their task. An ICD edit reaches a config only through its reference to the ICD.
	//
	// [REQUIRED]
	ReadReferences []gorp.Reference[uuid.UUID, R]
	// WriteReferences are the references that write task configs hold besides the one
	// to their task. An ICD edit reaches a config only through its reference to the
	// ICD.
	//
	// [REQUIRED]
	WriteReferences []gorp.Reference[uuid.UUID, W]
	// Entries returns the read entries of a read task config.
	//
	// [REQUIRED]
	Entries func(cfg *R) []ReadEntry
	// Targets returns the write targets of a write task config.
	//
	// [REQUIRED]
	Targets func(cfg *W) []WriteTarget
	// CheckRead checks a read task config, read through snap, against the rules of the
	// make, after the ICD check passes. It runs on each save and on each ICD edit that
	// reaches the config, and returns a validation error at the path of the problem. It
	// goes on past each error that keep, when not nil, keeps.
	//
	// [OPTIONAL]
	CheckRead func(
		ctx context.Context,
		snap gorp.Snapshot,
		cfg *R,
		keep config.Keep,
	) error
	// CheckWrite is CheckRead for write task configs.
	//
	// [OPTIONAL]
	CheckWrite func(
		ctx context.Context,
		snap gorp.Snapshot,
		cfg *W,
		keep config.Keep,
	) error
	// CheckReadStart checks a read task config, read through snap, before the task
	// starts, after every other check passes. It refuses what a save accepts but the
	// task cannot start with, and returns a validation error at the path of the
	// problem.
	//
	// [OPTIONAL]
	CheckReadStart func(ctx context.Context, snap gorp.Snapshot, cfg *R) error
	// CheckWriteStart is CheckReadStart for write task configs.
	//
	// [OPTIONAL]
	CheckWriteStart func(ctx context.Context, snap gorp.Snapshot, cfg *W) error
	// Unframed is true when each message is a frame of its own, such as a CAN frame.
	// The tasks then read no byte stream, so the framing of an ICD does not reach them.
	//
	// [OPTIONAL]
	Unframed bool
	alamos.Instrumentation
}

// Override implements xconfig.Config.
func (c ServiceConfig[R, W]) Override(other ServiceConfig[R, W]) ServiceConfig[R, W] {
	c.DB = override.Nil(c.DB, other.DB)
	c.Channels = override.Nil(c.Channels, other.Channels)
	c.ICD = override.Nil(c.ICD, other.ICD)
	c.Make = override.String(c.Make, other.Make)
	c.ReadLadder = override.If(
		c.ReadLadder,
		other.ReadLadder,
		other.ReadLadder.Decode != nil,
	)
	c.WriteLadder = override.If(
		c.WriteLadder,
		other.WriteLadder,
		other.WriteLadder.Decode != nil,
	)
	c.ReadReferences = override.Slice(c.ReadReferences, other.ReadReferences)
	c.WriteReferences = override.Slice(c.WriteReferences, other.WriteReferences)
	c.Entries = override.Nil(c.Entries, other.Entries)
	c.Targets = override.Nil(c.Targets, other.Targets)
	c.CheckRead = override.Nil(c.CheckRead, other.CheckRead)
	c.CheckWrite = override.Nil(c.CheckWrite, other.CheckWrite)
	c.CheckReadStart = override.Nil(c.CheckReadStart, other.CheckReadStart)
	c.CheckWriteStart = override.Nil(c.CheckWriteStart, other.CheckWriteStart)
	c.Unframed = override.If(c.Unframed, other.Unframed, other.Unframed)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements xconfig.Config.
func (c ServiceConfig[R, W]) Validate() error {
	v := validate.New("bus.service")
	v.NotNil("db", c.DB)
	v.NotNil("channels", c.Channels)
	v.NotNil("icd", c.ICD)
	v.NotEmptyString("make", c.Make)
	v.NotNil("read_ladder.decode", c.ReadLadder.Decode)
	v.NotNil("write_ladder.decode", c.WriteLadder.Decode)
	v.NotEmptySlice("read_references", c.ReadReferences)
	v.NotEmptySlice("write_references", c.WriteReferences)
	v.NotNil("entries", c.Entries)
	v.NotNil("targets", c.Targets)
	return v.Error()
}

// Service stores the configs of the read and write tasks of one make, and checks them
// against the ICDs and channels that they bind.
type Service[R, W gorp.Entry[uuid.UUID]] struct {
	// Read stores <make>_read task configs.
	Read *config.Service[R]
	// Write stores <make>_write task configs.
	Write      *config.Service[W]
	reads      read.Resolver
	writes     write.Resolver
	entries    func(cfg *R) []ReadEntry
	targets    func(cfg *W) []WriteTarget
	readCheck  func(context.Context, gorp.Snapshot, *R, config.Keep) error
	writeCheck func(context.Context, gorp.Snapshot, *W, config.Keep) error
	readStart  func(context.Context, gorp.Snapshot, *R) error
	writeStart func(context.Context, gorp.Snapshot, *W) error
	framed     bool
	closer     xio.MultiCloser
}

// OpenService opens a Service with the provided configuration. If error is nil, the
// service is ready for use and must be closed by calling Close to prevent resource
// leaks.
func OpenService[
	R, W gorp.Entry[uuid.UUID],
	PR taskConfig[R],
	PW taskConfig[W],
](ctx context.Context, cfgs ...ServiceConfig[R, W]) (s *Service[R, W], err error) {
	cfg, err := xconfig.New(ServiceConfig[R, W]{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service[R, W]{
		reads:      read.NewResolver(cfg.ICD, cfg.Channels),
		writes:     write.NewResolver(cfg.ICD, cfg.Channels),
		entries:    cfg.Entries,
		targets:    cfg.Targets,
		readCheck:  cfg.CheckRead,
		writeCheck: cfg.CheckWrite,
		readStart:  cfg.CheckReadStart,
		writeStart: cfg.CheckWriteStart,
		framed:     !cfg.Unframed,
	}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.Read, err = config.OpenService(ctx, config.ServiceConfig[R]{
		DB:               cfg.DB,
		References:       cfg.ReadReferences,
		Instrumentation:  cfg.Instrumentation,
		Type:             cfg.Make + "_read",
		Ladder:           cfg.ReadLadder,
		SetEntryKey:      func(c *R, key uuid.UUID) { PR(c).SetKey(key) },
		PatchEntry:       func(c *R, at patch.Cursor) error { return PR(c).Patch(at) },
		HashEntry:        func(c *R, h *content.Hash) { PR(c).HashContent(h) },
		HashReferences:   s.hashRead,
		CheckReferences:  s.checkReadStart,
		DetachReferences: s.detachRead,
		HashedTables:     icd.HashedTables(),
		ResolveEntry:     s.resolveRead,
		ValidateEntry:    func(c *R) error { return PR(c).Validate() },
	}); !ok(err, s.Read) {
		return nil, err
	}
	if s.Write, err = config.OpenService(ctx, config.ServiceConfig[W]{
		DB:               cfg.DB,
		References:       cfg.WriteReferences,
		Instrumentation:  cfg.Instrumentation,
		Type:             cfg.Make + "_write",
		Ladder:           cfg.WriteLadder,
		SetEntryKey:      func(c *W, key uuid.UUID) { PW(c).SetKey(key) },
		PatchEntry:       func(c *W, at patch.Cursor) error { return PW(c).Patch(at) },
		HashEntry:        func(c *W, h *content.Hash) { PW(c).HashContent(h) },
		HashReferences:   s.hashWrite,
		CheckReferences:  s.checkWriteStart,
		DetachReferences: s.detachWrite,
		HashedTables:     icd.HashedTables(),
		ResolveEntry:     s.resolveWrite,
		ValidateEntry:    func(c *W) error { return PW(c).Validate() },
	}); !ok(err, s.Write) {
		return nil, err
	}
	return s, nil
}

func (s *Service[R, W]) resolveRead(
	ctx context.Context,
	snap gorp.Snapshot,
	_ string,
	stored, cfg *R,
) (func(context.Context, gorp.Tx) error, error) {
	keep, err := config.Ratchet(stored, cfg, func(c *R, keep config.Keep) error {
		return s.checkRead(ctx, snap, c, keep)
	})
	if err != nil {
		return nil, err
	}
	return nil, s.checkRead(ctx, snap, cfg, keep)
}

// detachRead removes from the entries of cfg each part that points at a part that its
// ICD, read through snap, no longer holds.
func (s *Service[R, W]) detachRead(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *R,
) (bool, error) {
	return detachEntries(ctx, snap, s.reads, s.entries(cfg))
}

// checkRead checks cfg against its ICDs and channels, then against CheckRead.
func (s *Service[R, W]) checkRead(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *R,
	keep config.Keep,
) error {
	if err := s.reads.Check(ctx, snap, s.readsOf(cfg), nil, nil, keep); err != nil {
		return err
	}
	if s.readCheck == nil {
		return nil
	}
	return s.readCheck(ctx, snap, cfg, keep)
}

// checkReadStart checks cfg as checkRead does, that each message of an entry binds a
// field, which the task needs to start, and then against CheckReadStart.
func (s *Service[R, W]) checkReadStart(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *R,
) error {
	if err := s.checkRead(ctx, snap, cfg, nil); err != nil {
		return err
	}
	if err := s.reads.CheckBound(ctx, snap, s.readsOf(cfg)); err != nil ||
		s.readStart == nil {
		return err
	}
	return s.readStart(ctx, snap, cfg)
}

// hashRead writes to h the payload of each ICD message that an entry of cfg reads, and
// the framing of its ICD unless the make is unframed, so an edit to either changes the
// config hash of the task.
func (s *Service[R, W]) hashRead(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *R,
	h *content.Hash,
) error {
	return s.reads.Hash(ctx, snap, h, s.readsOf(cfg))
}

func (s *Service[R, W]) resolveWrite(
	ctx context.Context,
	snap gorp.Snapshot,
	_ string,
	stored, cfg *W,
) (func(context.Context, gorp.Tx) error, error) {
	keep, err := config.Ratchet(stored, cfg, func(c *W, keep config.Keep) error {
		return s.checkWrite(ctx, snap, c, keep)
	})
	if err != nil {
		return nil, err
	}
	return nil, s.checkWrite(ctx, snap, cfg, keep)
}

// detachWrite removes from the targets of cfg each part that points at a part that its
// ICD, read through snap, no longer holds.
func (s *Service[R, W]) detachWrite(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *W,
) (bool, error) {
	return detachTargets(ctx, snap, s.writes, s.targets(cfg))
}

// checkWrite checks cfg against its ICDs and channels, then against CheckWrite.
func (s *Service[R, W]) checkWrite(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *W,
	keep config.Keep,
) error {
	if err := s.writes.Check(ctx, snap, s.writesOf(cfg), nil, nil, keep); err != nil {
		return err
	}
	if s.writeCheck == nil {
		return nil
	}
	return s.writeCheck(ctx, snap, cfg, keep)
}

// checkWriteStart checks cfg as checkWrite does, refuses a target of a message with no
// fields, which the task cannot start with, and then checks cfg against
// CheckWriteStart.
func (s *Service[R, W]) checkWriteStart(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *W,
) error {
	if err := s.checkWrite(ctx, snap, cfg, nil); err != nil {
		return err
	}
	if err := s.writes.CheckBound(ctx, snap, s.writesOf(cfg)); err != nil ||
		s.writeStart == nil {
		return err
	}
	return s.writeStart(ctx, snap, cfg)
}

// hashWrite writes to h the payload of the ICD message that each target of cfg sends,
// and the framing of its ICD unless the make is unframed, so an edit to either changes
// the config hash of the task.
func (s *Service[R, W]) hashWrite(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *W,
	h *content.Hash,
) error {
	return s.writes.Hash(ctx, snap, h, s.writesOf(cfg))
}

// Close closes the service and releases the resources it holds. Close is not safe to
// call concurrently with any other service methods.
func (s *Service[R, W]) Close() error { return s.closer.Close() }

// Stores returns the config stores the service owns, for registry assembly.
func (s *Service[R, W]) Stores() []config.Store {
	return []config.Store{s.Read, s.Write}
}
