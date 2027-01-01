// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package config stores the configuration record of each task, with one store for each
// task type. Integration services open a store for each task type they own.
package config

import (
	"context"
	"encoding/json/v2"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task/config/legacy"
	xconfig "github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Store persists the configuration records of one task type. A record's key is the key
// of its task, and deleting the task deletes the record.
type Store interface {
	preparer
	channelStore
	fitChecker
	rewriter
	// Type returns the task type whose records the store owns.
	Type() string
	// Edit applies the path actions at cursors to the record stored under key, removes
	// each part that references a part of a record that no longer exists, as Detach
	// does, then prepares the result as Prepare does. An error of a check against other
	// records or of ServiceConfig.ValidateSave passes when the stored record had one at
	// the same path, with the same value there and in each field that the rule links to
	// it. So an edit keeps a break that the record already had and refuses a new one.
	// Each cursor is past the segment that names the config. Edit returns the
	// record to write, and whether it differs from the result of the actions alone,
	// such as by a filled default or a removed part. It returns an error wrapping
	// query.ErrNotFound when no record exists, or validate.ErrValidation when an action
	// or the result is not valid.
	Edit(
		ctx context.Context,
		snap gorp.Snapshot,
		key uuid.UUID,
		name string,
		cursors []patch.Cursor,
	) (Record, bool, error)
	// Read returns the record stored under key, or an error wrapping
	// query.ErrNotFound when no record exists.
	Read(
		ctx context.Context,
		snap gorp.Snapshot,
		key uuid.UUID,
	) (msgpack.EncodedJSON, error)
	// Export encodes the record stored under key into env as the body of an exported
	// file, without the fields that stay in the Core. The body keeps the Go types of
	// the record, so the encoder options of an export apply to its fields. It returns
	// an error wrapping query.ErrNotFound when no record exists. An error leaves env
	// untouched.
	Export(
		ctx context.Context,
		snap gorp.Snapshot,
		key uuid.UUID,
		env *imex.Envelope,
	) error
	// Hash returns the hash of the record stored under key, as Record.Hash does, and of
	// the referenced records that ServiceConfig.HashReferences reads through snap. It
	// returns an error wrapping query.ErrNotFound when no record exists.
	Hash(ctx context.Context, snap gorp.Snapshot, key uuid.UUID) (string, error)
	// Delete removes the records stored under keys. Delete is idempotent.
	Delete(ctx context.Context, tx gorp.Tx, keys ...uuid.UUID) error
	// Decode converts a config blob at the given version, decoded with opts, to the
	// current stored shape with defaults applied. It reads no stored data. A version
	// that predates the type's ladder runs the type's legacy rewrite first. It returns
	// a validation error when data does not decode at version or version is newer than
	// the store's.
	Decode(
		ctx context.Context,
		version imex.Version,
		data msgpack.EncodedJSON,
		opts ...json.Options,
	) (Decoded, error)
	// Format returns the form of the files that Export writes.
	Format() imex.Format
	// SetHooks sets the hooks of the store. Call it before the store serves writes.
	SetHooks(hooks Hooks)
}

// rewriter changes the record of a task in place. Each method reports whether it did,
// and returns an error wrapping query.ErrNotFound when no record exists.
type rewriter interface {
	// Detach runs ServiceConfig.DetachReferences on the record stored under key, read
	// through tx, and stores the result when it changed.
	Detach(ctx context.Context, tx gorp.Tx, key uuid.UUID) (bool, error)
	// DisableAutoStart makes the task whose record is stored under key wait for a
	// person to start it. It does not validate the record, so a record that a newer
	// rule refuses changes too. It returns false for a type that has no setting for
	// the start.
	DisableAutoStart(ctx context.Context, tx gorp.Tx, key uuid.UUID) (bool, error)
}

// preparer is the part of Store that builds the record of a whole config.
type preparer interface {
	// Prepare decodes data into the store's record type under key and validates it
	// against snap, writing nothing. name is the name of the task that owns the record.
	// It returns the record to write, or an error wrapping validate.ErrValidation when
	// data does not decode or fails validation.
	Prepare(
		ctx context.Context,
		snap gorp.Snapshot,
		key uuid.UUID,
		name string,
		data msgpack.EncodedJSON,
	) (Record, error)
	// Convert is Prepare for a config that an older Core stored. It accepts one that
	// breaks a rule of ServiceConfig.ValidateSave, so the user can open it and fix it.
	Convert(
		ctx context.Context,
		snap gorp.Snapshot,
		key uuid.UUID,
		name string,
		data msgpack.EncodedJSON,
	) (Record, error)
}

// channelStore is the part of Store that reads the channels of a stored record and
// moves its entries.
type channelStore interface {
	placer
	// Points returns where the record stored under key reads and writes each of its
	// channels, or an error wrapping query.ErrNotFound when no record exists. It
	// returns none for a type that sets no ServiceConfig.Points.
	Points(ctx context.Context, snap gorp.Snapshot, key uuid.UUID) ([]Point, error)
	// Slots returns the slots of the record stored under key that hold a channel, in
	// deploy order, or an error wrapping query.ErrNotFound when no record exists. It
	// returns none for a type that sets no ServiceConfig.Slots.
	Slots(ctx context.Context, snap gorp.Snapshot, key uuid.UUID) ([]Slot, error)
}

// fitChecker is the part of Store that checks a stored record against the records that
// it references.
type fitChecker interface {
	// CheckStart returns the error of ServiceConfig.CheckReferences for the record
	// stored under key, read through snap, or nil when the store sets none. It returns
	// an error wrapping query.ErrNotFound when no record exists.
	CheckStart(ctx context.Context, snap gorp.Snapshot, key uuid.UUID) error
	// Check returns the error of CheckStart, and with none, the error of
	// ServiceConfig.CheckUnits.
	Check(ctx context.Context, snap gorp.Snapshot, key uuid.UUID) error
}

// Hooks holds the functions that a Store runs in the transactions that affect its
// records, each with the key of the record. A nil hook does nothing.
type Hooks struct {
	// OnRewrite runs in the transaction of each delete or retarget that rewrites a
	// record. An error from it fails the delete or retarget.
	OnRewrite func(ctx context.Context, tx gorp.Tx, key uuid.UUID) error
	// OnTargetSet runs in the transaction of each write that sets a channel, or a
	// record of one of HashedTables, that a record depends on, as the OnTargetSet of
	// gorp.TableConfig defines it. It runs once for each record that the write sets, so
	// it can run more than once in one write. An error from it fails the write.
	OnTargetSet func(ctx context.Context, tx gorp.Tx, key uuid.UUID) error
}

// Decoded is a config blob in the current stored shape that is not yet checked against
// stored resources. Only a Store builds one.
type Decoded struct {
	normalize func(ctx context.Context, tx gorp.Tx) (msgpack.EncodedJSON, error)
	importAs  func(
		ctx context.Context,
		tx gorp.Tx,
		name string,
		opts imex.ImportOptions,
	) (msgpack.EncodedJSON, error)
}

// Normalize drops each target of the config's references that does not exist in tx and
// that its reference can drop, then reconciles the config with the resources in tx.
func (d Decoded) Normalize(
	ctx context.Context,
	tx gorp.Tx,
) (msgpack.EncodedJSON, error) {
	return d.normalize(ctx, tx)
}

// Import returns the config as Normalize does, for a file whose task takes the name
// name, with its targets moved by opts.Move first (gorp.Table.MoveTargets). It makes
// the changes that only an import needs, and it can report them to the user through tx.
func (d Decoded) Import(
	ctx context.Context,
	tx gorp.Tx,
	name string,
	opts imex.ImportOptions,
) (msgpack.EncodedJSON, error) {
	return d.importAs(ctx, tx, name, opts)
}

// Record is a validated configuration record that is not written yet. Only a Store
// builds one.
type Record struct {
	hash  string
	data  func() (msgpack.EncodedJSON, error)
	write func(ctx context.Context, tx gorp.Tx) error
}

// Data returns the record as Read returns it once written.
func (r Record) Data() (msgpack.EncodedJSON, error) { return r.data() }

// Hash returns 16 hexadecimal characters that hash every value of the record except its
// keys. A list entry added again under a new key hashes as the entry it replaces.
func (r Record) Hash() string { return r.hash }

// Write writes the record under its key, creating or overwriting it, after the write
// that the store's resolve hook returned. It returns a validation error when no task
// has the key.
func (r Record) Write(ctx context.Context, tx gorp.Tx) error { return r.write(ctx, tx) }

// entry is the constraint on the entry type of a Service: a pointer to its record type.
type entry[T any] interface {
	*T
	gorp.Entry[uuid.UUID]
}

// ServiceConfig is the configuration for opening a Service. T is the record type the
// service stores, and E is *T.
type ServiceConfig[T any, E entry[T]] struct {
	// DB is the database config records are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Type is the task type whose records the service owns.
	//
	// [REQUIRED]
	Type string
	// SetEntryKey stamps key onto an entry before it is stored.
	//
	// [REQUIRED]
	SetEntryKey func(e E, key uuid.UUID)
	// PatchEntry applies the path action at c, which is not done, to an entry.
	//
	// [REQUIRED]
	PatchEntry func(e E, c patch.Cursor) error
	// HashEntry writes the content of an entry to h.
	//
	// [REQUIRED]
	HashEntry func(e E, h *content.Hash)
	// HashReferences writes to h the content of the records that e references and that
	// change what its task runs, read through snap.
	//
	// [OPTIONAL] - nil when what the task runs depends on e alone.
	HashReferences func(
		ctx context.Context,
		snap gorp.Snapshot,
		e E,
		h *content.Hash,
	) error
	// HashedTables names the tables of the records that HashReferences reads. Leave out
	// channels: the hash of every task covers the data types of its channels.
	//
	// [REQUIRED] - when HashReferences is set, and empty otherwise.
	HashedTables []string
	// CheckReferences returns an error wrapping validate.ErrValidation when e no longer
	// fits its channels or the records of HashedTables that it references, read through
	// snap. It writes nothing. The task status shows the error without its path, so the
	// error names what it is about.
	//
	// [OPTIONAL] - nil when e fits any record that it references.
	CheckReferences func(ctx context.Context, snap gorp.Snapshot, e E) error
	// CheckUnits returns an error wrapping validate.ErrValidation when a scale that e
	// references, read through snap, takes another unit than e gives it. A task starts
	// with such a scale all the same, but its values are wrong. It writes nothing, and
	// its error names what it is about, as that of CheckReferences does.
	//
	// [OPTIONAL] - nil when e gives no scale a unit.
	CheckUnits func(ctx context.Context, snap gorp.Snapshot, e E) error
	// DetachReferences removes from e each part that references a part of a record of
	// HashedTables that no longer exists, read through snap. It reports whether it
	// changed e. Edit runs it before ResolveEntry, so it must keep a reference to a
	// record that ResolveEntry creates.
	//
	// [OPTIONAL] - nil when e references no part of a record.
	DetachReferences func(ctx context.Context, snap gorp.Snapshot, e E) (bool, error)
	// Migrations is the stored-shape migration chain for the record type. Empty for a
	// type whose stored shape has never changed.
	//
	// [OPTIONAL]
	Migrations []gorp.Migration
	// References are the references the records hold, besides the one to their task.
	// Opening the service drops each target that does not exist from stored entries.
	//
	// [OPTIONAL]
	References []gorp.Reference[uuid.UUID, E]
	// LinksAnyOwner lets the records reference the records of any project, whatever the
	// project of their task.
	//
	// [OPTIONAL]
	LinksAnyOwner bool
	// Ladder decodes typed config blobs at every version the type has exported and
	// migrates them to the current shape. Its Latest is stamped on exports.
	//
	// [REQUIRED]
	Ladder imex.Ladder[T]
	// LegacyVersion is the newest version released Cores stamped on a shape that needs
	// Legacy. Blobs at or below it, or below Ladder's First version, decode through
	// Legacy and enter Ladder at First.
	//
	// [OPTIONAL]
	LegacyVersion imex.Version
	// Legacy is the rewrite that converts the type's legacy config shapes. Nil
	// applies era normalization alone.
	//
	// [OPTIONAL]
	Legacy *legacy.Rewrite
	// ResolveEntry fills fields of a decoded entry from other resources, read through
	// snap, before the entry is validated. name is the name of the task that owns the
	// entry, and stored is the entry that e replaces, or nil for a new entry. A check
	// of e against other resources runs with the Keep that Ratchet returns for stored.
	// It returns nil, or a write that Record.Write runs in its transaction before it
	// stores the entry.
	//
	// [OPTIONAL] - nil when the entry depends on no other resource.
	ResolveEntry func(
		ctx context.Context,
		snap gorp.Snapshot,
		name string,
		stored, e E,
	) (func(context.Context, gorp.Tx) error, error)
	// UpgradeEntry changes an entry that Decode decoded from a version older than
	// Ladder.Latest, so that it passes a rule that a later version added. Decode runs
	// it after it fills defaults. An entry at Ladder.Latest skips it, so an import
	// refuses what a save refuses.
	//
	// [OPTIONAL] - nil when no later version added a rule that older entries break.
	UpgradeEntry func(e E)
	// MigrateEntry finishes the change of an entry that Decode decoded from a version
	// older than Ladder.Latest, where the change needs resources read through tx. old
	// is the entry before the change, in the shape of a version that Ladder decodes.
	// Normalize and Import run it before ReconcileEntry. They move or drop each
	// reference with no target after all the steps of such an entry, so the steps can
	// read its key.
	//
	// [OPTIONAL] - nil when Ladder makes the whole change.
	MigrateEntry func(
		ctx context.Context,
		tx gorp.Tx,
		old msgpack.EncodedJSON,
		e E,
	) error
	// ReconcileEntry changes a normalized entry, such as to agree with other resources
	// read through tx, so that a config from an older version or another Core passes
	// ResolveEntry and ValidateEntry. Normalize runs it at every version. Prepare and
	// Edit do not.
	//
	// [OPTIONAL] - nil when every such config passes as it is.
	ReconcileEntry func(ctx context.Context, tx gorp.Tx, e E) error
	// ImportEntry changes an entry that Decode decoded from a file, after
	// ReconcileEntry. name is the name of the imported task, and opts.Report tells a
	// person of a change that they must know. older is true for a file of a version
	// older than Ladder.Latest. Import runs it. Normalize does not, since a stored
	// config takes the same change from a migration.
	//
	// [OPTIONAL] - nil when an import needs no change of its own.
	ImportEntry func(
		ctx context.Context,
		tx gorp.Tx,
		name string,
		opts imex.ImportOptions,
		older bool,
		e E,
	) error
	// ValidateEntry checks a decoded entry before it is stored.
	//
	// [OPTIONAL] - nil when the entry type has no validation rules.
	ValidateEntry func(E) error
	// ValidateSave checks an entry that a create, an edit, or an import saves, after
	// ValidateEntry, for the rules that a config from an older Core can break. Convert
	// does not run it, and Edit keeps a break that the stored entry already had. An
	// error of a rule on several fields must name the others, as
	// validate.Validator.TernaryLinked does, or an edit of one of them passes too.
	//
	// [OPTIONAL] - nil when the entry type has no such rules.
	ValidateSave func(E) error
	// InlineReads returns the fields of an entry that hold a channel whose samples the
	// task reads, and that no reference covers, since ResolveEntry moves them to a
	// field that has one. An import moves them as it moves a reference.
	//
	// [OPTIONAL] - nil when the entry has no such field.
	InlineReads func(E) []*channel.Key
	// Rates returns the rate fields of an entry that the schema bounds at
	// telem.MaxRate. Opening the service lowers each stored rate above the bound to it.
	// Decode does the same to an entry older than Ladder.Latest, before UpgradeEntry.
	//
	// [OPTIONAL] - nil when the entry has no such rate.
	Rates func(E) []*telem.Rate
	// Points returns where an entry reads and writes each of its channels.
	//
	// [OPTIONAL] - nil when the entry holds no channel that belongs to a place.
	Points func(E) []Point
	// Placement moves the entries of a config to other points. The Points of the config
	// then name the entry of each point.
	//
	// [OPTIONAL] - nil when no entry can move.
	Placement *Placement[E]
	// Slots returns the slots of an entry that hold a channel, so that a deploy can
	// make the channels that the entry leaves out.
	//
	// [OPTIONAL] - nil when a deploy makes no channel for the entry.
	Slots SlotsFunc[E]
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

// Override implements xconfig.Config.
func (c ServiceConfig[T, E]) Override(other ServiceConfig[T, E]) ServiceConfig[T, E] {
	c.DB = override.Nil(c.DB, other.DB)
	c.Type = override.String(c.Type, other.Type)
	c.SetEntryKey = override.Nil(c.SetEntryKey, other.SetEntryKey)
	c.PatchEntry = override.Nil(c.PatchEntry, other.PatchEntry)
	c.HashEntry = override.Nil(c.HashEntry, other.HashEntry)
	c.HashReferences = override.Nil(c.HashReferences, other.HashReferences)
	c.HashedTables = override.Slice(c.HashedTables, other.HashedTables)
	c.CheckReferences = override.Nil(c.CheckReferences, other.CheckReferences)
	c.CheckUnits = override.Nil(c.CheckUnits, other.CheckUnits)
	c.DetachReferences = override.Nil(c.DetachReferences, other.DetachReferences)
	c.Migrations = override.Slice(c.Migrations, other.Migrations)
	c.References = override.Slice(c.References, other.References)
	c.LinksAnyOwner = c.LinksAnyOwner || other.LinksAnyOwner
	c.Ladder = override.If(c.Ladder, other.Ladder, other.Ladder.Decode != nil)
	c.LegacyVersion = override.Numeric(c.LegacyVersion, other.LegacyVersion)
	c.Legacy = override.Nil(c.Legacy, other.Legacy)
	c.ResolveEntry = override.Nil(c.ResolveEntry, other.ResolveEntry)
	c.UpgradeEntry = override.Nil(c.UpgradeEntry, other.UpgradeEntry)
	c.MigrateEntry = override.Nil(c.MigrateEntry, other.MigrateEntry)
	c.ReconcileEntry = override.Nil(c.ReconcileEntry, other.ReconcileEntry)
	c.ImportEntry = override.Nil(c.ImportEntry, other.ImportEntry)
	c.ValidateEntry = override.Nil(c.ValidateEntry, other.ValidateEntry)
	c.ValidateSave = override.Nil(c.ValidateSave, other.ValidateSave)
	c.InlineReads = override.Nil(c.InlineReads, other.InlineReads)
	c.Rates = override.Nil(c.Rates, other.Rates)
	c.Points = override.Nil(c.Points, other.Points)
	c.Placement = override.Nil(c.Placement, other.Placement)
	c.Slots = override.Nil(c.Slots, other.Slots)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements xconfig.Config.
func (c ServiceConfig[T, E]) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotEmptyString("type", c.Type)
	v.NotNil("set_entry_key", c.SetEntryKey)
	v.NotNil("patch_entry", c.PatchEntry)
	v.NotNil("hash_entry", c.HashEntry)
	v.Ternary(
		"hashed_tables",
		(c.HashReferences == nil) != (len(c.HashedTables) == 0),
		"must be set exactly when hash_references is set",
	)
	v.Ternary(
		"check_references",
		c.CheckReferences != nil && len(c.HashedTables) == 0,
		"requires hashed_tables",
	)
	v.Ternary(
		"check_units",
		c.CheckUnits != nil && len(c.HashedTables) == 0,
		"requires hashed_tables",
	)
	v.Ternary(
		"detach_references",
		c.DetachReferences != nil && len(c.HashedTables) == 0,
		"requires hashed_tables",
	)
	v.NotNil("ladder.decode", c.Ladder.Decode)
	return v.Error()
}

// Service stores the configuration records of the task type it is opened with. T is the
// record type and E is *T, e.g. Service[ReadConfig, *ReadConfig].
type Service[T any, E entry[T]] struct {
	cfg   ServiceConfig[T, E]
	table *gorp.Table[uuid.UUID, E]
	// hooks is atomic because the calculation graph can write a channel, which runs a
	// hook, on another goroutine before SetHooks.
	hooks atomic.Pointer[Hooks]
}

// OpenService opens a Service for one task type. The service must be closed by
// calling Close.
func OpenService[T any, E entry[T]](
	ctx context.Context,
	cfgs ...ServiceConfig[T, E],
) (*Service[T, E], error) {
	cfg, err := xconfig.New(ServiceConfig[T, E]{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s := &Service[T, E]{cfg: cfg}
	migrations := slices.Clone(cfg.Migrations)
	if cfg.Rates != nil {
		migrations = append(migrations, boundRatesMigration(cfg.Rates))
		s.cfg.UpgradeEntry = upgradeRates(cfg.Rates, cfg.UpgradeEntry)
	}
	onTargetSet := make(
		map[string]func(context.Context, gorp.Tx, E) error,
		len(cfg.HashedTables)+1,
	)
	for _, table := range cfg.HashedTables {
		onTargetSet[table] = s.targetSet
	}
	// The hash of a task covers the data type of each channel that its config uses.
	onTargetSet[string(resource.TypeChannel)] = s.targetSet
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, E]{
		DB:   cfg.DB,
		Name: TableName(cfg.Type),
		Migrations: append(
			migrations,
			gorp.DanglingMigration("v61_dangling_references"),
		),
		References: append(
			[]gorp.Reference[uuid.UUID, E]{newTaskReference[E]()},
			cfg.References...,
		),
		LinksAnyOwner: cfg.LinksAnyOwner,
		OnRewrite: func(ctx context.Context, tx gorp.Tx, e E) error {
			h := s.hooks.Load()
			if h == nil || h.OnRewrite == nil {
				return nil
			}
			return h.OnRewrite(ctx, tx, e.GorpKey())
		},
		OnTargetSet:     onTargetSet,
		Instrumentation: cfg.Instrumentation,
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// tableSuffix ends the name of each table that stores config records.
const tableSuffix = "_config"

// TableName returns the name of the table that stores the config records of taskType.
func TableName(taskType string) string { return taskType + tableSuffix }

// Holders names the tables whose records stand for the task that shares their key: the
// config tables and the tables given to NewHolders.
type Holders struct{ tables []string }

// NewHolders returns the Holders of the config tables and of tables.
func NewHolders(tables ...string) *Holders { return &Holders{tables: tables} }

// TaskOf returns the ID of the task whose record target names, and false when the table
// of target stores no records that stand for a task.
func (h Holders) TaskOf(target gorp.Target) (resource.ID, bool) {
	if !strings.HasSuffix(target.Table, tableSuffix) &&
		!slices.Contains(h.tables, target.Table) {
		return resource.ID{}, false
	}
	return resource.ID{Type: resource.TypeTask, Key: target.Key}, true
}

// RecordOf returns the record that holder, the holder of a reference, stands for: the
// task of a record that stands for one, or holder itself.
func (h Holders) RecordOf(holder gorp.Target) resource.ID {
	if id, ok := h.TaskOf(holder); ok {
		return id
	}
	return resource.ID{Type: resource.Type(holder.Table), Key: holder.Key}
}

// newTaskReference returns the reference from a record to the task that shares its key.
func newTaskReference[E gorp.Entry[uuid.UUID]]() *gorp.KeyReference[uuid.UUID, E, uuid.UUID] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[uuid.UUID, E, uuid.UUID]{
		Name:     "key",
		Table:    string(resource.TypeTask),
		OnDelete: gorp.Cascade,
		Kind:     gorp.Place,
		Owner:    true,
		Targets:  func(e E) []uuid.UUID { return []uuid.UUID{e.GorpKey()} },
	})
}

// Type implements Store.
func (s *Service[T, E]) Type() string { return s.cfg.Type }

// Close closes the service and releases the resources it holds. Close is not safe
// to call concurrently with any other service methods.
func (s *Service[T, E]) Close() error { return s.table.Close() }

// Prepare implements Store.
func (s *Service[T, E]) Prepare(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
	name string,
	data msgpack.EncodedJSON,
) (Record, error) {
	e, err := s.decode(data)
	if err != nil {
		return Record{}, err
	}
	return s.save(ctx, snap, key, name, nil, e)
}

// Convert implements Store.
func (s *Service[T, E]) Convert(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
	name string,
	data msgpack.EncodedJSON,
) (Record, error) {
	e, err := s.decode(data)
	if err != nil {
		return Record{}, err
	}
	return s.prepare(ctx, snap, key, name, nil, e)
}

func (s *Service[T, E]) decode(data msgpack.EncodedJSON) (E, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return nil, errors.Wrapf(
			validate.ErrValidation, "encoding %s config: %s", s.cfg.Type, err,
		)
	}
	e := E(new(T))
	if err := json.Unmarshal(b, e); err != nil {
		return nil, errors.Wrapf(
			validate.ErrValidation, "decoding %s config: %s", s.cfg.Type, err,
		)
	}
	return e, nil
}

// save is prepare for an entry that a user saves, which must pass ValidateSave too,
// except for a break that stored already had.
func (s *Service[T, E]) save(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
	name string,
	stored, e E,
) (Record, error) {
	rec, err := s.prepare(ctx, snap, key, name, stored, e)
	if err != nil || s.cfg.ValidateSave == nil {
		return rec, err
	}
	refused := s.cfg.ValidateSave(e)
	if refused == nil {
		return rec, nil
	}
	keep, err := Ratchet((*T)(stored), (*T)(e), func(stored *T, keep Keep) error {
		if err := s.cfg.ValidateSave(stored); err != nil && !keep(err) {
			return err
		}
		return nil
	})
	if err != nil {
		return Record{}, err
	}
	if keep == nil || !keep(refused) {
		return Record{}, refused
	}
	return rec, nil
}

// Edit implements Store.
func (s *Service[T, E]) Edit(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
	name string,
	cursors []patch.Cursor,
) (Record, bool, error) {
	e, err := s.retrieve(ctx, snap, key)
	if err != nil {
		return Record{}, false, err
	}
	stored, err := s.retrieve(ctx, snap, key)
	if err != nil {
		return Record{}, false, err
	}
	var filled bool
	for _, c := range cursors {
		if c = c.Partial(&filled); c.Done() {
			err = patch.Value((*T)(e), c)
		} else {
			err = s.cfg.PatchEntry(e, c)
		}
		if err != nil {
			return Record{}, false, err
		}
	}
	edited, keyed := s.hash(e), e.GorpKey() == key
	redecoded, err := redecode((*T)(e))
	if err != nil {
		return Record{}, false, err
	}
	rec, err := s.save(ctx, snap, key, name, stored, redecoded)
	if err != nil {
		return Record{}, false, err
	}
	return rec, filled || !keyed || rec.hash != edited, nil
}

// redecode returns e as a decode of its JSON form gives it, which fills each default
// group whose members are all zero.
func redecode[T any](e *T) (*T, error) {
	b, err := json.Marshal(e)
	if err != nil {
		return nil, errors.Wrapf(validate.ErrValidation, "encoding config: %s", err)
	}
	out := new(T)
	if err = json.Unmarshal(b, out); err != nil {
		return nil, errors.Wrapf(validate.ErrValidation, "decoding config: %s", err)
	}
	return out, nil
}

// prepare gives e key, then resolves and validates it. stored is the entry that e
// replaces, or nil for a new entry. For a replacement, prepare first removes from
// stored and e each part that references a part of a record that no longer exists, so
// such a part is not a break that stored already had.
func (s *Service[T, E]) prepare(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
	name string,
	stored, e E,
) (Record, error) {
	s.cfg.SetEntryKey(e, key)
	if stored != nil && s.cfg.DetachReferences != nil {
		for _, c := range []E{stored, e} {
			if _, err := s.cfg.DetachReferences(ctx, snap, c); err != nil {
				return Record{}, err
			}
		}
	}
	var resolved func(context.Context, gorp.Tx) error
	if s.cfg.ResolveEntry != nil {
		var err error
		if resolved, err = s.cfg.ResolveEntry(ctx, snap, name, stored, e); err != nil {
			return Record{}, err
		}
	}
	if s.cfg.ValidateEntry != nil {
		if err := s.cfg.ValidateEntry(e); err != nil {
			return Record{}, err
		}
	}
	return Record{
		hash: s.hash(e),
		data: func() (msgpack.EncodedJSON, error) { return encode(e) },
		write: func(ctx context.Context, tx gorp.Tx) error {
			if resolved != nil {
				if err := resolved(ctx, tx); err != nil {
					return err
				}
			}
			return s.create(ctx, tx, e)
		},
	}, nil
}

func (s *Service[T, E]) hash(e E) string {
	h := content.NewHash()
	s.cfg.HashEntry(e, &h)
	return h.Sum()
}

func (s *Service[T, E]) create(ctx context.Context, tx gorp.Tx, e E) error {
	return s.table.NewCreate().Entry(e).Exec(ctx, tx)
}

// Read implements Store.
func (s *Service[T, E]) Read(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
) (msgpack.EncodedJSON, error) {
	e, err := s.retrieve(ctx, snap, key)
	if err != nil {
		return nil, err
	}
	return encode(e)
}

// Export implements Store.
func (s *Service[T, E]) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
	env *imex.Envelope,
) error {
	e, err := s.retrieve(ctx, snap, key)
	if err != nil {
		return err
	}
	return env.Encode(*e, s.cfg.Ladder.Omit...)
}

// Hash implements Store.
func (s *Service[T, E]) Hash(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
) (string, error) {
	e, err := s.retrieve(ctx, snap, key)
	if err != nil {
		return "", err
	}
	h := content.NewHash()
	s.cfg.HashEntry(e, &h)
	if s.cfg.HashReferences != nil {
		if err := s.cfg.HashReferences(ctx, snap, e, &h); err != nil {
			return "", err
		}
	}
	return h.Sum(), nil
}

// CheckStart implements Store.
func (s *Service[T, E]) CheckStart(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
) error {
	return s.check(ctx, snap, key, s.cfg.CheckReferences)
}

// Check implements Store.
func (s *Service[T, E]) Check(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
) error {
	return s.check(ctx, snap, key, s.cfg.CheckReferences, s.cfg.CheckUnits)
}

// check returns the first error of checks for the record stored under key.
func (s *Service[T, E]) check(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
	checks ...func(context.Context, gorp.Snapshot, E) error,
) error {
	e, err := s.retrieve(ctx, snap, key)
	if err != nil {
		return err
	}
	for _, check := range checks {
		if check == nil {
			continue
		}
		if err = check(ctx, snap, e); err != nil {
			return err
		}
	}
	return nil
}

// Detach implements Store.
func (s *Service[T, E]) Detach(
	ctx context.Context,
	tx gorp.Tx,
	key uuid.UUID,
) (bool, error) {
	e, err := s.retrieve(ctx, tx, key)
	if err != nil || s.cfg.DetachReferences == nil {
		return false, err
	}
	changed, err := s.cfg.DetachReferences(ctx, tx, e)
	if err != nil || !changed {
		return false, err
	}
	return true, s.create(ctx, tx, e)
}

// autoStartField is the name of the field AutoStart of task.StartConfig, which each
// config that has a setting for the start extends.
const autoStartField = "auto_start"

// DisableAutoStart implements Store.
func (s *Service[T, E]) DisableAutoStart(
	ctx context.Context,
	tx gorp.Tx,
	key uuid.UUID,
) (bool, error) {
	e, err := s.retrieve(ctx, tx, key)
	if err != nil {
		return false, err
	}
	data, err := encode(e)
	if err != nil {
		return false, err
	}
	if on, ok := data[autoStartField].(bool); !ok || !on {
		return false, nil
	}
	c, err := patch.Begin(patch.Set{Path: []string{autoStartField}, Value: false})
	if err != nil {
		return false, err
	}
	if err = s.cfg.PatchEntry(e, c); err != nil {
		return false, err
	}
	return true, s.create(ctx, tx, e)
}

func encode[E any](e E) (msgpack.EncodedJSON, error) {
	b, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	var data msgpack.EncodedJSON
	if err := json.Unmarshal(b, &data); err != nil {
		return nil, err
	}
	return data, nil
}

// Delete implements Store.
func (s *Service[T, E]) Delete(
	ctx context.Context,
	tx gorp.Tx,
	keys ...uuid.UUID,
) error {
	if err := s.table.NewDelete().
		Where(gorp.MatchKeys[uuid.UUID, E](keys...)).
		Exec(ctx, tx); err != nil &&
		!errors.Is(err, query.ErrNotFound) {
		return err
	}
	return nil
}

// rewriteLegacy validates data, a legacy config, and rewrites it to the first version
// of the ladder.
func (s *Service[T, E]) rewriteLegacy(
	data msgpack.EncodedJSON,
) (msgpack.EncodedJSON, error) {
	rewrite := legacy.Rewrite{}
	if s.cfg.Legacy != nil {
		rewrite = *s.cfg.Legacy
	}
	if rewrite.Validate != nil {
		if err := rewrite.Validate(data); err != nil {
			return nil, errors.Wrapf(
				validate.ErrValidation, "decoding %s config: %s", s.cfg.Type, err,
			)
		}
	}
	return rewrite.Apply(data), nil
}

// Decode implements Store.
func (s *Service[T, E]) Decode(
	ctx context.Context,
	version imex.Version,
	data msgpack.EncodedJSON,
	opts ...json.Options,
) (Decoded, error) {
	ladder := s.cfg.Ladder
	// A legacy rewrite or a migration gives a field that its source lacks the zero
	// value.
	older := version < ladder.Latest
	if version < ladder.First || version <= s.cfg.LegacyVersion {
		var err error
		if data, err = s.rewriteLegacy(data); err != nil {
			return Decoded{}, err
		}
		version = ladder.First
	} else if version > ladder.Latest {
		return Decoded{}, imex.NewErrUnsupportedVersion(
			s.cfg.Type, version, ladder.Latest,
		)
	}
	t, err := ladder.Decode(ctx, version, data, opts...)
	if err != nil {
		return Decoded{}, errors.Wrapf(
			validate.ErrValidation, "decoding %s config: %s", s.cfg.Type, err,
		)
	}
	d := decoding[T, E]{svc: s, data: data, entry: E(&t), older: older}
	if older {
		t = defaults.Fill(t)
		if s.cfg.UpgradeEntry != nil {
			s.cfg.UpgradeEntry(d.entry)
		}
	}
	return Decoded{normalize: d.normalize, importAs: d.importAs}, nil
}

// decoding is a config that Decode decoded, before the changes that need the store.
type decoding[T any, E entry[T]] struct {
	svc *Service[T, E]
	// data is the config as its file or its caller holds it, after a legacy rewrite.
	data  msgpack.EncodedJSON
	entry E
	// older is true when the version of data is before the latest one.
	older bool
}

func (d decoding[T, E]) normalize(
	ctx context.Context,
	tx gorp.Tx,
) (msgpack.EncodedJSON, error) {
	return d.convert(ctx, tx, nil, nil)
}

func (d decoding[T, E]) importAs(
	ctx context.Context,
	tx gorp.Tx,
	name string,
	opts imex.ImportOptions,
) (msgpack.EncodedJSON, error) {
	importEntry := d.svc.cfg.ImportEntry
	if importEntry == nil {
		return d.convert(ctx, tx, opts.Move, nil)
	}
	return d.convert(ctx, tx, opts.Move, func() error {
		return importEntry(ctx, tx, name, opts, d.older, d.entry)
	})
}

// convert returns the entry in its stored form, after change when change is not nil. It
// moves the targets of the entry as move says before it drops those that do not exist.
func (d decoding[T, E]) convert(
	ctx context.Context,
	tx gorp.Tx,
	move gorp.MoveFunc,
	change func() error,
) (msgpack.EncodedJSON, error) {
	cfg := d.svc.cfg
	migrate := d.older && cfg.MigrateEntry != nil
	if migrate {
		if err := cfg.MigrateEntry(ctx, tx, d.data, d.entry); err != nil {
			return nil, err
		}
	} else if err := d.settle(ctx, tx, move); err != nil {
		return nil, err
	}
	if cfg.ReconcileEntry != nil {
		if err := cfg.ReconcileEntry(ctx, tx, d.entry); err != nil {
			return nil, err
		}
	}
	if change != nil {
		if err := change(); err != nil {
			return nil, err
		}
	}
	if migrate {
		if err := d.settle(ctx, tx, move); err != nil {
			return nil, err
		}
	}
	return encode(d.entry)
}

// settle moves the targets of the entry as move says, then drops those that do not
// exist in tx.
func (d decoding[T, E]) settle(
	ctx context.Context,
	tx gorp.Tx,
	move gorp.MoveFunc,
) error {
	if err := d.svc.moveTargets(ctx, tx, d.entry, move); err != nil {
		return err
	}
	_, err := d.svc.table.DropDangling(ctx, tx, d.entry)
	return err
}

// moveTargets moves the targets of the references of e and the channels of its
// InlineReads as move says.
func (s *Service[T, E]) moveTargets(
	ctx context.Context,
	tx gorp.Tx,
	e E,
	move gorp.MoveFunc,
) error {
	if err := s.table.MoveTargets(ctx, tx, e, move); err != nil {
		return err
	}
	if move == nil || s.cfg.InlineReads == nil {
		return nil
	}
	fields := lo.Filter(s.cfg.InlineReads(e), func(k *channel.Key, _ int) bool {
		return *k != 0
	})
	if len(fields) == 0 {
		return nil
	}
	targets := lo.Map(fields, func(k *channel.Key, _ int) gorp.Target {
		return gorp.NewTarget(string(resource.TypeChannel), *k)
	})
	moves, err := move(ctx, tx, channel.DirectionRead.Tag(), lo.Uniq(targets))
	if err != nil {
		return err
	}
	for i, field := range fields {
		to, ok := moves[targets[i]]
		if !ok {
			continue
		}
		*field = 0
		if to != (gorp.Target{}) {
			if *field, err = channel.ParseKey(to.Key); err != nil {
				return err
			}
		}
	}
	return nil
}

// Format implements Store.
func (s *Service[T, E]) Format() imex.Format {
	return imex.Format{
		Type:    resource.TypeTask,
		Version: s.cfg.Ladder.Latest,
		Links:   s.cfg.Ladder.Links,
		Updates: true,
	}
}

// SetHooks implements Store.
func (s *Service[T, E]) SetHooks(hooks Hooks) { s.hooks.Store(&hooks) }

func (s *Service[T, E]) targetSet(ctx context.Context, tx gorp.Tx, e E) error {
	h := s.hooks.Load()
	if h == nil || h.OnTargetSet == nil {
		return nil
	}
	return h.OnTargetSet(ctx, tx, e.GorpKey())
}

func (s *Service[T, E]) retrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	key uuid.UUID,
) (e E, err error) {
	err = s.table.NewRetrieve().
		Where(gorp.MatchKeys[uuid.UUID, E](key)).
		Entry(&e).
		Exec(ctx, snap)
	if err != nil {
		return e, errors.Wrapf(err, "config %s of the task type %s", key, s.cfg.Type)
	}
	return e, nil
}

// Registry routes task types to the Store that owns their records.
type Registry struct {
	stores map[string]Store
}

// NewRegistry builds a registry from the given stores. It returns an error
// when two stores declare the same type.
func NewRegistry(stores ...Store) (Registry, error) {
	m := make(map[string]Store, len(stores))
	for _, s := range stores {
		if _, ok := m[s.Type()]; ok {
			return Registry{}, errors.Newf(
				"config store for %q registered twice", s.Type(),
			)
		}
		m[s.Type()] = s
	}
	return Registry{stores: m}, nil
}

// IsZero reports whether the registry was never constructed.
func (r Registry) IsZero() bool { return r.stores == nil }

// Store returns the store that owns records of the given task type, and false when
// no store claims it.
func (r Registry) Store(t string) (Store, bool) {
	s, ok := r.stores[t]
	return s, ok
}

// Points returns where the task whose config record holder is uses each of its
// channels, as Store.Points does, by channel and in the order of the config. It returns
// none when holder is not a config record.
func (r Registry) Points(
	ctx context.Context,
	snap gorp.Snapshot,
	holder gorp.Target,
) (map[channel.Key][]Point, error) {
	t, ok := strings.CutSuffix(holder.Table, tableSuffix)
	if !ok {
		return nil, nil
	}
	s, ok := r.stores[t]
	if !ok {
		return nil, nil
	}
	key, err := uuid.Parse(holder.Key)
	if err != nil {
		return nil, err
	}
	points, err := s.Points(ctx, snap, key)
	if err != nil {
		return nil, err
	}
	return lo.GroupBy(points, func(p Point) channel.Key { return p.Channel }), nil
}

// DeviceChannels returns the keys of the channels that tasks read or write on any of
// devices, as snap sees the configs that db holds, once each. It counts the points that
// a task skips.
func (r Registry) DeviceChannels(
	ctx context.Context,
	db *gorp.DB,
	snap gorp.Snapshot,
	devices []resource.ID,
) (channel.Keys, error) {
	keys := make(set.Set[channel.Key])
	for _, device := range devices {
		holders, err := db.Uses(
			ctx,
			snap,
			gorp.Target{Table: string(device.Type), Key: device.Key},
		)
		if err != nil {
			return nil, err
		}
		for _, holder := range holders {
			points, err := r.Points(ctx, snap, holder)
			if err != nil {
				return nil, err
			}
			for key, at := range points {
				if key != 0 && slices.ContainsFunc(at, func(p Point) bool {
					return p.Device == device
				}) {
					keys.Add(key)
				}
			}
		}
	}
	return keys.Slice(), nil
}

// Types returns the task types the registry routes, in no particular order.
func (r Registry) Types() []string {
	return slices.Collect(maps.Keys(r.stores))
}
