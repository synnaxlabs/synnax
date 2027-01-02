// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"
	"sync"
	"sync/atomic"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel/versions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

// LimitChecker returns an error when a count of external channels exceeds the limit.
type LimitChecker = func(types.Uint20) error

// ServiceConfig configures the service-layer channel service.
type ServiceConfig struct {
	// Instrumentation is for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
	// Channel is the distribution-layer channel allocator, which assigns keys.
	//
	// [REQUIRED]
	Channel *channel.Service
	// TS is the time-series database that holds the storage channels.
	//
	// [REQUIRED]
	TS *cesium.DB
	// Framer claims the leased virtual channels of a delete, so that no writer holds
	// them while they go. OpenService registers the Service as its channel resolver.
	//
	// [REQUIRED]
	Framer *framer.Service
	// DB is the metadata database backing the channel table.
	//
	// [REQUIRED]
	DB *gorp.DB
	// HostKey is the key of the host node, the leaseholder of each channel that is not
	// free.
	//
	// [REQUIRED]
	HostKey node.Key
	// Limit enforces the cap on external (not built-in, not virtual) channels.
	//
	// [OPTIONAL] - Defaults to no cap.
	Limit LimitChecker
	// Status writes the statuses of channels, such as the warning for a renamed holder
	// of a built-in name.
	//
	// [REQUIRED]
	Status *status.Service
	// Group is the service of the channel folders. Declare renames a folder that holds
	// the name of a built-in channel through it.
	//
	// [REQUIRED]
	Group *group.Service
	// Computes reports whether the holder of a use computes the channel, as a
	// calculation computes the channel it writes. Declare never adopts a computed
	// channel as a built-in.
	//
	// [OPTIONAL] - Defaults to no holder computing a channel.
	Computes func(Use) bool
	// Retargets reports whether a heal moves the links of a reference to a channel
	// from the deleted channel of a tombstone onto the channel that takes its path.
	//
	// [OPTIONAL] - Defaults to moving no link.
	Retargets func(gorp.ReferenceID) bool
	// DataTypeChanged runs in tx after Apply or ChangeDataType sets the data type of
	// the channel with the given key to dt, so the records that depend on the data type
	// change with it.
	//
	// [OPTIONAL] - Defaults to doing nothing.
	DataTypeChanged func(ctx context.Context, tx gorp.Tx, key Key, dt telem.DataType) error
	// UnitsLabeled runs in tx after the units of channels get other labels through
	// Apply or AddUnits, so the records that show a unit beside a number of a channel
	// change with it to keep the number. A heal also runs it, before it moves the links
	// of deleted channels with no unit to channels with one. A holder that keep accepts
	// does not change. Nil keep accepts none.
	//
	// [OPTIONAL] - Defaults to doing nothing.
	UnitsLabeled func(
		ctx context.Context,
		tx gorp.Tx,
		labels map[Key]UnitLabel,
		keep func(holder gorp.Target) bool,
	) error
	// UnitMoved runs in tx after Apply moves the numbers beside the channel with the
	// given key into another unit, so each record with such a number and no unit of its
	// own gets the one that the channel had. A heal also runs it, before it moves the
	// links of a deleted channel that had a unit. A holder that keep accepts does not
	// change. Nil keep accepts none.
	//
	// [OPTIONAL] - Defaults to doing nothing.
	UnitMoved func(
		ctx context.Context,
		tx gorp.Tx,
		key Key,
		move UnitMove,
		keep func(holder gorp.Target) bool,
	) error
	// CheckUnit runs in tx after Apply gives the new samples of prev another unit, or
	// corrects the text of their unit, which makes c. An error refuses the change.
	// moved is false when no unit was left, as for the first unit of c. deploys is the
	// task that states the unit in a deploy, or zero.
	//
	// [OPTIONAL] - Defaults to refusing nothing.
	CheckUnit func(
		ctx context.Context,
		tx gorp.Tx,
		prev, c Channel,
		moved bool,
		deploys resource.ID,
	) error
	// Outputs returns the keys of the channels that calculations write, as snap holds
	// them, whether or not a subject can retrieve the calculations. MatchCalculated
	// matches these channels.
	//
	// [OPTIONAL] - Defaults to none. A query with MatchCalculated then fails.
	Outputs func(ctx context.Context, snap gorp.Snapshot) (Keys, error)
	// Internal reports whether the Core keeps a channel that people can see, as it
	// keeps its metrics channels (resource.Placed).
	//
	// [OPTIONAL] - Defaults to keeping no such channel.
	Internal func(Channel) bool
	// DevicePoints finds the points of MatchDevices and Retrieve.ByPoint.
	//
	// [OPTIONAL] - Defaults to none. A query with one of them then fails.
	DevicePoints DevicePointsFunc
	// SearchDevices finds the devices whose points Retrieve.ByPoint matches.
	//
	// [OPTIONAL] - Defaults to none. A search with ByPoint then fails.
	SearchDevices SearchDevicesFunc
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("channel", c.Channel)
	v.NotNil("ts", c.TS)
	v.NotNil("framer", c.Framer)
	v.NotNil("db", c.DB)
	v.NonZero("host_key", c.HostKey)
	v.NotNil("limit", c.Limit)
	v.NotNil("status", c.Status)
	v.NotNil("group", c.Group)
	return v.Error()
}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.TS = override.Nil(c.TS, other.TS)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.DB = override.Nil(c.DB, other.DB)
	c.HostKey = override.Numeric(c.HostKey, other.HostKey)
	c.Limit = override.Nil(c.Limit, other.Limit)
	c.Status = override.Nil(c.Status, other.Status)
	c.Group = override.Nil(c.Group, other.Group)
	c.Computes = override.Nil(c.Computes, other.Computes)
	c.Retargets = override.Nil(c.Retargets, other.Retargets)
	c.DataTypeChanged = override.Nil(c.DataTypeChanged, other.DataTypeChanged)
	c.UnitsLabeled = override.Nil(c.UnitsLabeled, other.UnitsLabeled)
	c.UnitMoved = override.Nil(c.UnitMoved, other.UnitMoved)
	c.CheckUnit = override.Nil(c.CheckUnit, other.CheckUnit)
	c.Outputs = override.Nil(c.Outputs, other.Outputs)
	c.Internal = override.Nil(c.Internal, other.Internal)
	c.DevicePoints = override.Nil(c.DevicePoints, other.DevicePoints)
	c.SearchDevices = override.Nil(c.SearchDevices, other.SearchDevices)
	return c
}

// Service is the top-level channel service. It owns the channel metadata table,
// retrieval, search integration, and the create/delete/rename orchestration. It takes
// keys from the distribution-layer allocator and creates and deletes the storage
// channels.
type Service struct {
	cfg    ServiceConfig
	closer io.MultiCloser
	drops  *drops
	// guard orders Run against Close.
	guard lifetime.Guard
	table *gorp.Table[Key, *Channel]
	// pendingDrops holds the channel deletes whose storage drop has not finished.
	pendingDrops *gorp.Table[uuid.UUID, *PendingDrop]
	// retiredClocks holds the index channels of v0.62 that no longer time a channel.
	retiredClocks *gorp.Table[Key, *RetiredClock]
	indexes       indexes
	state         *actions.State[Key, Action]
	// builtins holds the keys that Writer.Declare declared. A Declare adds its key
	// before its commit and takes it out again when the commit fails. Each change
	// replaces the set under mu, so a read takes no lock.
	builtins atomic.Pointer[builtinSet]
	filters  queryFilters
	points   pointSource
	// tombstones holds the paths of deleted channels that a display still holds.
	tombstones *tombstones
	// healing is true once Heal runs, so each create heals at once.
	healing atomic.Bool
	// overLimit is true while the status of ReportLimit is raised.
	overLimit atomic.Bool
	// limitChanged holds one value while a RecheckLimit waits for Run.
	limitChanged chan struct{}
	// recordedMu orders the calls of syncRecordedClocks.
	recordedMu sync.Mutex
	mu         struct {
		sync.RWMutex
		// externalNonVirtualSet holds the keys of the non-virtual channels that are not
		// built-in, which count toward the channel limit. It never holds fewer keys
		// than the committed channels. A write adds keys under the write lock of the DB
		// and takes them out again when its commit fails. A write removes keys only
		// after its commit.
		externalNonVirtualSet set.Integer[Key]
		// created counts the channels toward the channel limit that the transaction tx
		// created and has not committed. Only the limit check of tx reads it.
		created struct {
			tx    gorp.Tx
			count int
		}
		// owedTimes holds each channel that the last CopyExtraTimes failed to copy to.
		owedTimes map[Key]owedCopy
	}
}

// OpenService opens a channel service using the provided configuration(s). It registers
// the service as the channel resolver of cfg.Framer, which uses it for the records of
// free and virtual channels.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := config.New(ServiceConfig{
		Limit: func(types.Uint20) error { return nil },
	}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = newService(cfg)
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.table, err = s.openTable(ctx); !ok(err, s.table) {
		return nil, err
	}
	s.filters.used = newUsedFilters(s.table)
	if s.pendingDrops, err = gorp.OpenTable(
		ctx,
		gorp.TableConfig[uuid.UUID, *PendingDrop]{
			DB:              cfg.DB,
			Instrumentation: cfg.Instrumentation,
		},
	); !ok(err, s.pendingDrops) {
		return nil, err
	}
	if s.retiredClocks, err = gorp.OpenTable(
		ctx,
		gorp.TableConfig[Key, *RetiredClock]{
			DB:              cfg.DB,
			Instrumentation: cfg.Instrumentation,
		},
	); !ok(err, s.retiredClocks) {
		return nil, err
	}
	// The channel limit counts each non-virtual channel, and checkStorage raises the
	// key counters above each key. Declare takes the built-ins out after the scan. This
	// is the only walk of the table: no index holds Virtual.
	var channels []Channel
	err = gorp.BindValues(s.table.NewRetrieve(), &channels).Exec(ctx, cfg.DB)
	if !ok(err, nil) {
		return nil, err
	}
	keys := s.countChannels(channels)
	// The pending drops that checkStorage runs end their clocks only once storage knows
	// the recorded ones.
	if err = setRecordedClocks(ctx, cfg.DB, cfg.TS); !ok(err, nil) {
		return nil, err
	}
	if err = s.checkStorage(ctx, keys); !ok(err, nil) {
		return nil, err
	}
	s.drops = newDrops(s.deleteStorage)
	ok(nil, s.drops)
	if s.tombstones, err = openTombstones(
		ctx,
		cfg.DB,
		cfg.Instrumentation,
	); err != nil || !ok(nil, s.tombstones.table) {
		return nil, err
	}
	cfg.Framer.SetChannelResolver(distributionResolver{svc: s})
	cfg.Framer.SetClocks(clocks{db: cfg.DB})
	return s, nil
}

// newService returns a Service of cfg with no table open.
func newService(cfg ServiceConfig) *Service {
	s := &Service{
		cfg:          cfg,
		indexes:      newIndexes(),
		state:        actions.NewState[Key, Action](cfg.DB),
		limitChanged: make(chan struct{}, 1),
	}
	s.builtins.Store(&builtinSet{})
	s.filters.builtin = newBuiltinFilters(&s.builtins)
	s.filters.calculated = newCalculatedFilters(cfg.Outputs)
	s.points = pointSource{
		devicePoints: cfg.DevicePoints, searchDevices: cfg.SearchDevices,
	}
	return s
}

// countChannels adds the non-virtual channels of channels, the stored ones, to the set
// that the channel limit counts, and returns the keys of all.
func (s *Service) countChannels(channels []Channel) Keys {
	keys := KeysFromChannels(channels)
	nonVirtual := make(Keys, 0, len(keys))
	for i, c := range channels {
		if !c.Virtual {
			nonVirtual = append(nonVirtual, keys[i])
		}
	}
	s.mu.externalNonVirtualSet.Insert(nonVirtual...)
	return keys
}

// openTable opens the channel table with its migrations, indexes, and references.
func (s *Service) openTable(ctx context.Context) (*gorp.Table[Key, *Channel], error) {
	return gorp.OpenTable(ctx, gorp.TableConfig[Key, *Channel]{
		DB:   s.cfg.DB,
		Name: tableName,
		Migrations: append(
			versions.NewMigrations(s.cfg.HostKey),
			gorp.DanglingMigration("v61_dangling_references"),
		),
		Indexes:         s.indexes.all(),
		References:      s.indexes.references(),
		Issued:          s.cfg.Channel.Issued,
		Instrumentation: s.cfg.Instrumentation,
	})
}

// Leaseholder returns the node that leases the channel with key: node.KeyFree for a
// free channel, and the host for every other one.
func (s *Service) Leaseholder(key Key) node.Key {
	if key.Free() {
		return node.KeyFree
	}
	return s.HostKey()
}

// HostKey returns the key of the host, which leases every channel that is not free.
func (s *Service) HostKey() node.Key { return s.cfg.HostKey }

// Idempotency returns the idempotency index of channels.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a retrieve query for channels.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
		access:  &access{},
		filters: &s.filters,
		groups:  s.cfg.Group,
		points:  s.points,
		host:    s.cfg.HostKey,
	}
}

// Observe returns an observable that notifies callers of changes to channels.
func (s *Service) Observe() observe.Observable[gorp.TxReader[Key, *Channel]] {
	return s.table.Observe()
}

// Changes returns the changes that c made to channels.
func (s *Service) Changes(c gorp.Commit) gorp.TxReader[Key, *Channel] {
	return s.table.Changes(c)
}

// CountLimited returns how many channels count against the license channel limit (not
// built-in, not virtual).
func (s *Service) CountLimited() uint32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return uint32(s.mu.externalNonVirtualSet.Size())
}

// Run runs the storage deletes of committed channel deletes, and reports the channel
// limit after each RecheckLimit, until ctx ends. A delete that does not run before then
// runs at the next start. A second Run, or a Run after Close, returns an error.
func (s *Service) Run(ctx context.Context) error {
	if err := s.guard.Begin(); err != nil {
		return err
	}
	defer s.guard.End()
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { s.reportLimits(ctx) })
	s.drops.run(ctx)
	return nil
}

// Close releases the resources of the Service. Call it after Run returns: while Run
// runs, Close returns an error and closes nothing.
func (s *Service) Close() error {
	if first, err := s.guard.Close(); !first || err != nil {
		return err
	}
	return s.closer.Close()
}

// distributionResolver adapts the Service to the distribution channel.Resolver
// interface without exposing resolution on the Service itself.
type distributionResolver struct{ svc *Service }

// Resolve implements channel.Resolver.
func (r distributionResolver) Resolve(
	ctx context.Context,
	keys Keys,
) (map[Key]channel.Channel, error) {
	// The read takes no lock of the DB, since a caller can hold a transaction.
	var channels []Channel
	if err := r.svc.NewRetrieve().
		Where(MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&channels).
		Exec(ctx, r.svc.cfg.DB); err != nil {
		return nil, err
	}
	records := make(map[Key]channel.Channel, len(channels))
	for _, ch := range channels {
		records[ch.Key()] = ch.Distribution()
	}
	return records, nil
}

// clocks tells the distribution layer which clocks a delete of samples can cut.
type clocks struct{ db *gorp.DB }

// Unheld implements framer.Clocks.
func (c clocks) Unheld(
	ctx context.Context,
	keys []cesium.ChannelKey,
) ([]cesium.ChannelKey, error) {
	return unheld(ctx, c.db, keys)
}

// NewWriter returns a Writer scoped to tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		svc:        s,
		tx:         tx,
		dispatcher: s.state.Dispatcher(),
	}
}

// MoveGroups moves the channels in groups into the project top, or makes them global
// when top is nil, in tx, after those groups move under top. It returns an error
// wrapping validate.ErrValidation when groups hold a channel and top is not a project.
func (s *Service) MoveGroups(
	ctx context.Context,
	tx gorp.Tx,
	groups []group.Key,
	top *resource.ID,
) error {
	var moved []Channel
	if err := s.NewRetrieve().
		Where(MatchGroups(groups...)).
		Entries(&moved).
		Exec(ctx, tx); err != nil || len(moved) == 0 {
		return err
	}
	p, err := project.TopParentProject(top, resource.TypeChannel)
	if err != nil {
		return err
	}
	return s.NewWriter(tx).setProject(ctx, p, moved)
}

// Actions returns the action batches that Writer attaches to its transactions.
func (s *Service) Actions() *actions.State[Key, Action] { return s.state }
