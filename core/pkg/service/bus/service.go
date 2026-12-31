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
	"slices"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	xconfig "github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/content"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/validate"
)

// TaskConfig is a pointer to the stored config type of a read or write task.
type TaskConfig[C any] interface {
	*C
	gorp.Entry[uuid.UUID]
	SetKey(key uuid.UUID)
	Patch(c patch.Cursor) error
	HashContent(h *content.Hash)
	Validate() error
}

// ServiceConfig is the configuration for opening a Service. R and W are the stored
// config types of the read and write tasks of one make, and PR and PW point to them.
type ServiceConfig[R, W any, PR TaskConfig[R], PW TaskConfig[W]] struct {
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
	ReadReferences []gorp.Reference[uuid.UUID, PR]
	// WriteReferences is ReadReferences for write task configs.
	//
	// [REQUIRED]
	WriteReferences []gorp.Reference[uuid.UUID, PW]
	// Entries returns the read entries of a read task config.
	//
	// [REQUIRED]
	Entries func(cfg PR) []ReadEntry
	// Targets returns the write targets of a write task config.
	//
	// [REQUIRED]
	Targets func(cfg PW) []WriteTarget
	// ReadDevice returns the key of the device of a read task config, or nil when the
	// config names none.
	//
	// [REQUIRED]
	ReadDevice func(cfg PR) *uuid.UUID
	// WriteDevice is ReadDevice for write task configs.
	//
	// [REQUIRED]
	WriteDevice func(cfg PW) *uuid.UUID
	// DeviceID returns the resource ID of the device with key.
	//
	// [REQUIRED]
	DeviceID func(key uuid.UUID) resource.ID
	// DeviceName returns the name of the device with key, read through snap, which
	// starts the names of the channels that a deploy makes.
	//
	// [REQUIRED]
	DeviceName func(
		ctx context.Context,
		snap gorp.Snapshot,
		key uuid.UUID,
	) (string, error)
	// HashDevice writes to h how the Driver connects to the device with key, read
	// through snap, so an edit to the connection changes the config hash of each task
	// on the device. The Driver reads the device only when it configures the task. key
	// is nil for a config that names no device.
	//
	// [REQUIRED]
	HashDevice func(
		ctx context.Context,
		snap gorp.Snapshot,
		h *content.Hash,
		key *uuid.UUID,
	) error
	// DeviceTables are the tables of the records that HashDevice reads. A write to one
	// of them updates the hash of each task that it reaches.
	//
	// [REQUIRED]
	DeviceTables []string
	// CheckRead checks a read task config, read through snap, against the rules of the
	// make, after the ICD check passes. It runs on each save and on each edit to an ICD
	// or a device that reaches the config, and returns a validation error at the path
	// of the problem. It goes on past each error that keep, when not nil, keeps.
	//
	// [OPTIONAL]
	CheckRead func(
		ctx context.Context,
		snap gorp.Snapshot,
		cfg PR,
		keep config.Keep,
	) error
	// CheckWrite is CheckRead for write task configs.
	//
	// [OPTIONAL]
	CheckWrite func(
		ctx context.Context,
		snap gorp.Snapshot,
		cfg PW,
		keep config.Keep,
	) error
	// CheckReadStart checks a read task config, read through snap, before the task
	// starts, after every other check passes. It refuses what a save accepts but the
	// task cannot start with, and returns a validation error at the path of the
	// problem.
	//
	// [OPTIONAL]
	CheckReadStart func(ctx context.Context, snap gorp.Snapshot, cfg PR) error
	// CheckWriteStart is CheckReadStart for write task configs.
	//
	// [OPTIONAL]
	CheckWriteStart func(ctx context.Context, snap gorp.Snapshot, cfg PW) error
	// Unframed is true when each message is a frame of its own, such as a CAN frame.
	// The tasks then read no byte stream, so the framing of an ICD does not reach them.
	//
	// [OPTIONAL]
	Unframed bool
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

// Override implements xconfig.Config.
func (c ServiceConfig[R, W, PR, PW]) Override(
	other ServiceConfig[R, W, PR, PW],
) ServiceConfig[R, W, PR, PW] {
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
	c.ReadDevice = override.Nil(c.ReadDevice, other.ReadDevice)
	c.WriteDevice = override.Nil(c.WriteDevice, other.WriteDevice)
	c.DeviceID = override.Nil(c.DeviceID, other.DeviceID)
	c.DeviceName = override.Nil(c.DeviceName, other.DeviceName)
	c.HashDevice = override.Nil(c.HashDevice, other.HashDevice)
	c.DeviceTables = override.Slice(c.DeviceTables, other.DeviceTables)
	c.CheckRead = override.Nil(c.CheckRead, other.CheckRead)
	c.CheckWrite = override.Nil(c.CheckWrite, other.CheckWrite)
	c.CheckReadStart = override.Nil(c.CheckReadStart, other.CheckReadStart)
	c.CheckWriteStart = override.Nil(c.CheckWriteStart, other.CheckWriteStart)
	c.Unframed = override.If(c.Unframed, other.Unframed, other.Unframed)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements xconfig.Config.
func (c ServiceConfig[R, W, PR, PW]) Validate() error {
	v := validate.New()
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
	v.NotNil("read_device", c.ReadDevice)
	v.NotNil("write_device", c.WriteDevice)
	v.NotNil("device_id", c.DeviceID)
	v.NotNil("device_name", c.DeviceName)
	v.NotNil("hash_device", c.HashDevice)
	v.NotEmptySlice("device_tables", c.DeviceTables)
	return v.Error()
}

// Service stores the configs of the read and write tasks of one make, and checks them
// against the ICDs and channels that they bind.
type Service[R, W any, PR TaskConfig[R], PW TaskConfig[W]] struct {
	// Read stores <make>_read task configs.
	Read *config.Service[R, PR]
	// Write stores <make>_write task configs.
	Write       *config.Service[W, PW]
	icds        *icd.Service
	reads       read.Resolver
	writes      write.Resolver
	entries     func(cfg PR) []ReadEntry
	targets     func(cfg PW) []WriteTarget
	readDevice  func(cfg PR) *uuid.UUID
	writeDevice func(cfg PW) *uuid.UUID
	deviceName  func(context.Context, gorp.Snapshot, uuid.UUID) (string, error)
	hashDevice  func(context.Context, gorp.Snapshot, *content.Hash, *uuid.UUID) error
	readCheck   func(context.Context, gorp.Snapshot, PR, config.Keep) error
	writeCheck  func(context.Context, gorp.Snapshot, PW, config.Keep) error
	readStart   func(context.Context, gorp.Snapshot, PR) error
	writeStart  func(context.Context, gorp.Snapshot, PW) error
	framed      bool
	closer      xio.MultiCloser
}

// OpenService opens a Service with the provided configuration. If error is nil, the
// service is ready for use and must be closed by calling Close to prevent resource
// leaks.
func OpenService[
	R, W any,
	PR TaskConfig[R],
	PW TaskConfig[W],
](
	ctx context.Context,
	cfgs ...ServiceConfig[R, W, PR, PW],
) (s *Service[R, W, PR, PW], err error) {
	cfg, err := xconfig.New(ServiceConfig[R, W, PR, PW]{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service[R, W, PR, PW]{
		icds:        cfg.ICD,
		reads:       read.NewResolver(cfg.ICD, cfg.Channels),
		writes:      write.NewResolver(cfg.ICD, cfg.Channels),
		entries:     cfg.Entries,
		targets:     cfg.Targets,
		readDevice:  cfg.ReadDevice,
		writeDevice: cfg.WriteDevice,
		deviceName:  cfg.DeviceName,
		hashDevice:  cfg.HashDevice,
		readCheck:   cfg.CheckRead,
		writeCheck:  cfg.CheckWrite,
		readStart:   cfg.CheckReadStart,
		writeStart:  cfg.CheckWriteStart,
		framed:      !cfg.Unframed,
	}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.Read, err = config.OpenService(ctx, s.readConfig(cfg)); !ok(err, s.Read) {
		return nil, err
	}
	if s.Write, err = config.OpenService(ctx, s.writeConfig(cfg)); !ok(err, s.Write) {
		return nil, err
	}
	return s, nil
}

// readConfig returns the config of the service of read tasks.
func (s *Service[R, W, PR, PW]) readConfig(
	cfg ServiceConfig[R, W, PR, PW],
) config.ServiceConfig[R, PR] {
	return config.ServiceConfig[R, PR]{
		DB:               cfg.DB,
		References:       cfg.ReadReferences,
		Instrumentation:  cfg.Instrumentation,
		Type:             cfg.Make + "_read",
		Ladder:           cfg.ReadLadder,
		SetEntryKey:      func(c PR, key uuid.UUID) { c.SetKey(key) },
		PatchEntry:       func(c PR, at patch.Cursor) error { return c.Patch(at) },
		HashEntry:        func(c PR, h *content.Hash) { c.HashContent(h) },
		HashReferences:   s.hashRead,
		CheckReferences:  s.checkReadStart,
		CheckUnits:       s.checkReadUnits,
		DetachReferences: s.detachRead,
		HashedTables:     slices.Concat(icd.HashedTables(), cfg.DeviceTables),
		ResolveEntry:     s.resolveRead,
		Slots:            s.readSlots,
		ValidateEntry:    func(c PR) error { return c.Validate() },
		Points: func(c PR) []config.Point {
			return readPoints(
				config.DeviceID(cfg.ReadDevice(c), cfg.DeviceID),
				cfg.Entries(c),
			)
		},
	}
}

// writeConfig returns the config of the service of write tasks.
func (s *Service[R, W, PR, PW]) writeConfig(
	cfg ServiceConfig[R, W, PR, PW],
) config.ServiceConfig[W, PW] {
	return config.ServiceConfig[W, PW]{
		DB:               cfg.DB,
		References:       cfg.WriteReferences,
		Instrumentation:  cfg.Instrumentation,
		Type:             cfg.Make + "_write",
		Ladder:           cfg.WriteLadder,
		SetEntryKey:      func(c PW, key uuid.UUID) { c.SetKey(key) },
		PatchEntry:       func(c PW, at patch.Cursor) error { return c.Patch(at) },
		HashEntry:        func(c PW, h *content.Hash) { c.HashContent(h) },
		HashReferences:   s.hashWrite,
		CheckReferences:  s.checkWriteStart,
		DetachReferences: s.detachWrite,
		HashedTables:     slices.Concat(icd.HashedTables(), cfg.DeviceTables),
		ResolveEntry:     s.resolveWrite,
		Slots:            s.writeSlots,
		ValidateEntry:    func(c PW) error { return c.Validate() },
		Points: func(c PW) []config.Point {
			return writePoints(
				config.DeviceID(cfg.WriteDevice(c), cfg.DeviceID),
				cfg.Targets(c),
			)
		},
	}
}

func (s *Service[R, W, PR, PW]) resolveRead(
	ctx context.Context,
	snap gorp.Snapshot,
	_ string,
	stored, cfg PR,
) (func(context.Context, gorp.Tx) error, error) {
	keep, err := config.Ratchet[R](stored, cfg, func(c *R, keep config.Keep) error {
		return s.checkRead(ctx, snap, PR(c), keep)
	})
	if err != nil {
		return nil, err
	}
	return nil, s.checkRead(ctx, snap, cfg, keep)
}

// detachRead removes from the entries of cfg each part that points at a part that its
// ICD, read through snap, no longer holds.
func (s *Service[R, W, PR, PW]) detachRead(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg PR,
) (bool, error) {
	entries := s.entries(cfg)
	read, err := detachEntries(ctx, snap, s.reads, entries)
	if err != nil {
		return false, err
	}
	requests, err := detachRequests(ctx, snap, s.writes, entries)
	if err != nil {
		return false, err
	}
	return read || requests, nil
}

// checkRead checks cfg against its ICDs and channels, and then against CheckRead.
func (s *Service[R, W, PR, PW]) checkRead(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg PR,
	keep config.Keep,
) error {
	if err := s.reads.Check(ctx, snap, s.readsOf(cfg), nil, nil, keep); err != nil {
		return err
	}
	if err := s.writes.Check(
		ctx,
		snap,
		s.requestsOf(cfg),
		nil,
		nil,
		keep,
	); err != nil {
		return err
	}
	if s.readCheck == nil {
		return nil
	}
	return s.readCheck(ctx, snap, cfg, keep)
}

// checkReadStart checks cfg as checkRead does, that each message of an entry binds a
// field, which the task needs to start, then against CheckReadStart, and then that the
// task can tell apart the messages that it reads. CheckReadStart goes first, so that a
// make that refuses a message with no rule, as CAN does, gives its own error.
func (s *Service[R, W, PR, PW]) checkReadStart(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg PR,
) error {
	if err := s.checkRead(ctx, snap, cfg, nil); err != nil {
		return err
	}
	if err := s.reads.CheckStart(ctx, snap, s.readsOf(cfg)); err != nil {
		return err
	}
	if s.readStart != nil {
		if err := s.readStart(ctx, snap, cfg); err != nil {
			return err
		}
	}
	return s.checkRoutes(ctx, snap, cfg)
}

// checkReadUnits checks that each scale of cfg, read through snap, takes the unit of
// its field.
func (s *Service[R, W, PR, PW]) checkReadUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg PR,
) error {
	return s.reads.CheckUnits(ctx, snap, s.readsOf(cfg))
}

// hashRead writes to h the connection of the device of cfg, the payload of each ICD
// message that an entry of cfg reads or sends as a request, the replies and reply time
// of each request, and the framing of its ICD unless the make is unframed, so an edit
// to any of them changes the config hash of the task.
func (s *Service[R, W, PR, PW]) hashRead(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg PR,
	h *content.Hash,
) error {
	if err := s.hashDevice(ctx, snap, h, s.readDevice(cfg)); err != nil {
		return err
	}
	if err := s.reads.Hash(ctx, snap, h, s.readsOf(cfg)); err != nil {
		return err
	}
	return s.writes.Hash(ctx, snap, h, s.requestsOf(cfg))
}

func (s *Service[R, W, PR, PW]) resolveWrite(
	ctx context.Context,
	snap gorp.Snapshot,
	_ string,
	stored, cfg PW,
) (func(context.Context, gorp.Tx) error, error) {
	keep, err := config.Ratchet[W](stored, cfg, func(c *W, keep config.Keep) error {
		return s.checkWrite(ctx, snap, PW(c), keep)
	})
	if err != nil {
		return nil, err
	}
	return nil, s.checkWrite(ctx, snap, cfg, keep)
}

// detachWrite removes from the targets of cfg each part that points at a part that its
// ICD, read through snap, no longer holds.
func (s *Service[R, W, PR, PW]) detachWrite(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg PW,
) (bool, error) {
	return detachTargets(ctx, snap, s.writes, s.targets(cfg))
}

// checkWrite checks cfg against its ICDs and channels, then against CheckWrite.
func (s *Service[R, W, PR, PW]) checkWrite(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg PW,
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

// checkWriteStart checks cfg as checkWrite does, refuses a target with no bindings,
// which the task cannot start with, and then checks cfg against CheckWriteStart.
func (s *Service[R, W, PR, PW]) checkWriteStart(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg PW,
) error {
	if err := s.checkWrite(ctx, snap, cfg, nil); err != nil {
		return err
	}
	if err := s.writes.CheckBound(ctx, snap, s.writesOf(cfg)); err != nil {
		return err
	}
	if s.writeStart == nil {
		return nil
	}
	return s.writeStart(ctx, snap, cfg)
}

// hashWrite is hashRead for the ICD message that each target of cfg sends.
func (s *Service[R, W, PR, PW]) hashWrite(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg PW,
	h *content.Hash,
) error {
	if err := s.hashDevice(ctx, snap, h, s.writeDevice(cfg)); err != nil {
		return err
	}
	return s.writes.Hash(ctx, snap, h, s.writesOf(cfg))
}

// Close closes the service and releases the resources it holds. Close is not safe to
// call concurrently with any other service methods.
func (s *Service[R, W, PR, PW]) Close() error { return s.closer.Close() }

// Stores returns the config stores the service owns, for registry assembly.
func (s *Service[R, W, PR, PW]) Stores() []config.Store {
	return []config.Store{s.Read, s.Write}
}
