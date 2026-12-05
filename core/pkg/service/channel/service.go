// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel/versions"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/stamp"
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
	// Channel is the distribution-layer channel allocator, which assigns local keys.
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
	// HostKey is the key of the host node, the default leaseholder of new channels.
	//
	// [REQUIRED]
	HostKey node.Key
	// Limit enforces the cap on external (not built-in, not virtual) channels.
	//
	// [OPTIONAL] - Defaults to no cap.
	Limit LimitChecker
	// Status publishes error/clear statuses for calculated channels.
	//
	// [REQUIRED]
	Status *status.Service
	// ValidateNames sets whether to validate channel names during creation and
	// renaming. A Core that does not still refuses a name that holds a '.' or invalid
	// UTF-8.
	//
	// [OPTIONAL] - Defaults to true.
	ValidateNames *bool
	// Retargets reports whether a heal moves the links of a reference to a channel
	// from the deleted channel of a tombstone onto the channel that takes its path.
	//
	// [OPTIONAL] - Defaults to moving no link.
	Retargets func(gorp.ReferenceID) bool
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New("service.channel")
	v.NotNil("channel", c.Channel)
	v.NotNil("ts", c.TS)
	v.NotNil("framer", c.Framer)
	v.NotNil("db", c.DB)
	v.NonZero("host_key", c.HostKey)
	v.NotNil("limit", c.Limit)
	v.NotNil("status", c.Status)
	v.NotNil("validate_names", c.ValidateNames)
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
	c.ValidateNames = override.Nil(c.ValidateNames, other.ValidateNames)
	c.Retargets = override.Nil(c.Retargets, other.Retargets)
	return c
}

// Service is the top-level channel service. It owns the channel metadata table,
// retrieval, search integration, and the create/delete/rename orchestration. It takes
// keys from the distribution-layer allocator and creates and deletes the storage
// channels. It also infers DataTypes for calculated channels on write.
type Service struct {
	cfg    ServiceConfig
	db     *gorp.DB
	closer io.MultiCloser
	drops  *drops
	table  *gorp.Table[Key, Channel]
	// pendingDrops holds the channel deletes whose storage drop has not finished.
	pendingDrops *gorp.Table[uuid.UUID, PendingDrop]
	indexes      indexes
	names        *gorp.UniqueIndex[Key, Channel, string]
	index        *gorp.KeyReference[Key, Channel, Key]
	state        *actions.State[Key, Action]
	// builtIns holds the keys that Writer.Declare declared. A Declare adds its key
	// before its commit and takes it out again when the commit fails. Each change
	// replaces the set under mu, so a read takes no lock.
	builtIns atomic.Pointer[builtInSet]
	// builtInFilters holds the filters of MatchBuiltIn.
	builtInFilters builtInFilters
	// tombstones holds the paths of deleted channels that a display still holds.
	tombstones *tombstones
	// expressions stamps each calculated channel whose expression a commit writes.
	expressions *stamp.Set[Key]
	// healing is true once Heal runs, so each create heals at once.
	healing atomic.Bool
	mu      struct {
		sync.RWMutex
		// externalNonVirtualSet holds the keys of the non-virtual channels that are not
		// built-in, which count toward the channel limit. It never holds fewer keys
		// than the committed channels. A write adds keys under the write lock of the DB
		// and takes them out again when its commit fails. A write removes keys only
		// after its commit.
		externalNonVirtualSet set.Integer[Key]
	}
}

// OpenService opens a channel service using the provided configuration(s). It registers
// the service as the channel resolver of cfg.Framer, which uses it for the records of
// free and virtual channels.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := config.New(ServiceConfig{
		ValidateNames: new(true),
		Limit:         func(types.Uint20) error { return nil },
	}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{
		cfg:     cfg,
		db:      cfg.DB,
		indexes: newIndexes(),
		names:   newNameIndex(),
		index:   indexReference(),
		state:   actions.NewState[Key, Action](cfg.DB),

		expressions: stamp.New[Key](),
	}
	s.builtIns.Store(&builtInSet{})
	s.builtInFilters = newBuiltInFilters(&s.builtIns)
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.table, err = s.openTable(ctx); !ok(err, s.table) {
		return nil, err
	}
	if s.pendingDrops, err = gorp.OpenTable(
		ctx,
		gorp.TableConfig[uuid.UUID, PendingDrop]{
			DB:              cfg.DB,
			Instrumentation: cfg.Instrumentation,
		},
	); !ok(err, s.pendingDrops) {
		return nil, err
	}
	if err = s.checkStorage(ctx); !ok(err, nil) {
		return nil, err
	}
	s.drops = openDrops(cfg.Instrumentation, s.deleteStorage)
	ok(nil, s.drops)
	if s.tombstones, err = openTombstones(
		ctx,
		cfg.DB,
		cfg.Instrumentation,
	); err != nil || !ok(nil, s.tombstones.table) {
		return nil, err
	}
	// The channel limit counts each non-virtual channel. Declare takes the built-ins
	// out after the scan. This is the only walk of the table: no index holds Virtual.
	var externalNonVirtualChannels []Channel
	if err = s.table.NewRetrieve().
		Where(gorp.Match(func(_ gorp.Context, c *Channel) (bool, error) {
			return !c.Virtual, nil
		})).
		Entries(&externalNonVirtualChannels).
		Exec(ctx, cfg.DB); !ok(err, nil) {
		return nil, err
	}
	s.mu.externalNonVirtualSet.Insert(KeysFromChannels(externalNonVirtualChannels)...)
	cfg.Framer.SetChannelResolver(distributionResolver{svc: s})
	return s, nil
}

// openTable opens the channel table with its migrations, indexes, and references.
func (s *Service) openTable(ctx context.Context) (*gorp.Table[Key, Channel], error) {
	return gorp.OpenTable(ctx, gorp.TableConfig[Key, Channel]{
		DB:   s.cfg.DB,
		Name: tableName,
		Migrations: append(
			versions.NewMigrations(
				s.cfg.HostKey,
				parser.Config{AllowDashedNames: !*s.cfg.ValidateNames},
			),
			gorp.DanglingMigration("v61_dangling_references"),
		),
		// The name index runs first, so a clash of two channels names the rule that
		// holds across the Core.
		Indexes: append(
			[]gorp.Index[Key, Channel]{s.names},
			s.indexes.all()...,
		),
		References:      append(s.indexes.references(), s.index),
		Issued:          s.cfg.Channel.Issued,
		Instrumentation: s.cfg.Instrumentation,
	})
}

// newRetrieve returns a Retrieve without the channel limit validator. The create,
// delete, and rename paths use it because they hold the lock validateChannels blocks
// on, and they check the limit at commit time.
func (s *Service) newRetrieve() Retrieve {
	return Retrieve{
		gorp:    s.table.NewRetrieve(),
		indexes: s.indexes,
		folders: &folderAccess{},
		builtIn: &s.builtInFilters,
	}
}

// Observe returns an observable that notifies callers of changes to channels.
func (s *Service) Observe() observe.Observable[gorp.TxReader[Key, Channel]] {
	return s.table.Observe()
}

// Changes returns the changes that c made to channels.
func (s *Service) Changes(c gorp.Commit) gorp.TxReader[Key, Channel] {
	return s.table.Changes(c)
}

// NewRetrieve opens a retrieve query that fails when a retrieved external channel is
// past the channel limit.
func (s *Service) NewRetrieve() Retrieve {
	r := s.newRetrieve()
	r.gorp = r.gorp.Validate(s.validateChannels)
	return r
}

// CountLimited returns how many channels count against the license channel limit (not
// built-in, not virtual).
func (s *Service) CountLimited() uint32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return uint32(s.mu.externalNonVirtualSet.Size())
}

// Close releases the resources held by the Service.
func (s *Service) Close() error { return s.closer.Close() }

// validateChannels fails a NewRetrieve query when a retrieved external non-virtual
// channel is past the channel limit.
func (s *Service) validateChannels(_ gorp.Context, channels []Channel) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ch := range channels {
		key := ch.Key()
		if !s.mu.externalNonVirtualSet.Contains(key) {
			continue
		}
		channelNumber := s.mu.externalNonVirtualSet.NumLessThan(key) + 1
		if err := s.cfg.Limit(types.Uint20(channelNumber)); err != nil {
			return err
		}
	}
	return nil
}

// NewArcSymbolResolver returns a resolver that maps channels to Arc symbols by path,
// name, or key, for analyzing and compiling Arc expressions such as calculated
// channels. The resolver looks up channels in snap.
func (s *Service) NewArcSymbolResolver(snap gorp.Snapshot) arc.SymbolResolver {
	return &symbolResolver{svc: s, snap: snap}
}

// NewSubjectResolver returns a resolver like NewArcSymbolResolver that sees only the
// channels that a subject can retrieve. A name or a key finds a channel in any folder,
// and a path passes only folders that the subject can retrieve. access returns whether
// the subject can retrieve a record, and the resolver calls it at each lookup.
func (s *Service) NewSubjectResolver(
	snap gorp.Snapshot,
	access func(context.Context) (func(resource.ID) bool, error),
) arc.SymbolResolver {
	return &symbolResolver{svc: s, snap: snap, access: access}
}

// CalculationInputs returns the stored channels that the calculated channels among
// channels read, directly or through other calculated channels, including the channels
// that reset their operations. The channels need not be stored yet. A calculation whose
// expression fails analysis adds nothing, since it cannot run. A failed read returns
// its error. CalculationInputs reads through snap.
func (s *Service) CalculationInputs(
	ctx context.Context,
	snap gorp.Snapshot,
	channels []Channel,
) (Keys, error) {
	analyzer := NewCalculationAnalyzer(s.NewArcSymbolResolver(snap), parser.Config{
		AllowDashedNames: !s.ShouldValidateNames(),
	})
	var (
		inputs  Keys
		visited = set.New[Key]()
	)
	// A write replaces only the stored form of a calculated channel, so the walk still
	// reads the stored form of every other channel among channels.
	for _, ch := range channels {
		if ch.IsCalculated() {
			visited.Add(ch.Key())
		}
	}
	for len(channels) > 0 {
		var next Keys
		for _, ch := range channels {
			reads, err := calculationReads(ctx, analyzer, ch)
			if err != nil {
				return nil, err
			}
			for _, k := range reads {
				// A channel among channels that is not stored yet has no local key.
				if k.LocalKey() == 0 {
					continue
				}
				inputs = append(inputs, k)
				if !visited.Contains(k) {
					visited.Add(k)
					next = append(next, k)
				}
			}
		}
		channels = nil
		if err := s.NewRetrieve().
			Where(MatchKeys(next...)).
			Where(MatchCalculated()).
			Entries(&channels).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
	}
	return inputs.Unique(), nil
}

// calculationReads returns the channels that ch reads, including the channels that
// reset its operations. It returns none when ch is not calculated or its expression
// fails analysis.
func calculationReads(
	ctx context.Context,
	analyzer *CalculationAnalyzer,
	ch Channel,
) (Keys, error) {
	if !ch.IsCalculated() {
		return nil, nil
	}
	result, err := analyzer.Analyze(ctx, ch)
	if _, ok := errors.AsType[*diagnostics.Diagnostics](err); ok {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	reads := result.Deps
	for _, op := range ch.Operations {
		if op.ResetChannel != 0 {
			reads = append(reads, op.ResetChannel)
		}
	}
	return reads, nil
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
		Entries(&channels).
		Exec(ctx, r.svc.db); err != nil {
		return nil, err
	}
	records := make(map[Key]channel.Channel, len(channels))
	for _, ch := range channels {
		records[ch.Key()] = ch.Distribution()
	}
	return records, nil
}

// NewWriter returns a Writer scoped to tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		svc: s,
		tx:  tx,
		analyzer: NewCalculationAnalyzer(s.NewArcSymbolResolver(tx), parser.Config{
			AllowDashedNames: !s.ShouldValidateNames(),
		}),
		dispatcher: s.state.Dispatcher(),
	}
}

// Actions returns the action batches that Writer attaches to its transactions.
func (s *Service) Actions() *actions.State[Key, Action] { return s.state }

// ShouldValidateNames reports whether channel-name validation is enabled.
func (s *Service) ShouldValidateNames() bool { return *s.cfg.ValidateNames }
