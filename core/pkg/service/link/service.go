// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package link stores the links of this Core to other Cores and keeps them connected.
package link

import (
	"context"
	"sync"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/link/conn"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	// DB is the database the links are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Core holds the name of this Core, which the other Core of a link shows.
	//
	// [REQUIRED]
	Core *core.Service
	// Status stores the status of each link.
	//
	// [REQUIRED]
	Status *status.Service
	// Secret holds the API key of each link.
	//
	// [REQUIRED]
	Secret *secret.Service
	// Certificate holds the TLS certificates of each link.
	//
	// [REQUIRED]
	Certificate *certificate.Service
	// Access reads what a person may do here, which bounds what they may do on another
	// Core.
	//
	// [REQUIRED]
	Access *rbac.Service
	// User reads the name of a person, which another Core shows.
	//
	// [REQUIRED]
	User *user.Service
	// Rack is the Core's own rack, the only rack whose secret and certificate files a
	// link can use.
	//
	// [REQUIRED]
	Rack rack.Key
	// Signals publishes the actions on links.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// PlaintextServed is true when this Core serves its own API over plain TCP. When it
	// is false, no link over plain TCP can call that API.
	//
	// [OPTIONAL] - Defaults to false.
	PlaintextServed *bool
	// Clock tells the time between two tries to connect, and how long a new connection
	// waits for the last one of its user to end.
	//
	// [OPTIONAL] - Defaults to xtime.Real.
	Clock xtime.Clock
	// Version is the release of this Core. A link to a Core of another minor release
	// passes only an update.
	//
	// [OPTIONAL] - Defaults to the version of the build.
	Version string
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Core = override.Nil(c.Core, other.Core)
	c.Status = override.Nil(c.Status, other.Status)
	c.Secret = override.Nil(c.Secret, other.Secret)
	c.Certificate = override.Nil(c.Certificate, other.Certificate)
	c.Access = override.Nil(c.Access, other.Access)
	c.User = override.Nil(c.User, other.User)
	c.Rack = override.Numeric(c.Rack, other.Rack)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.PlaintextServed = override.Nil(c.PlaintextServed, other.PlaintextServed)
	c.Clock = override.Nil(c.Clock, other.Clock)
	c.Version = override.String(c.Version, other.Version)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("core", c.Core)
	v.NotNil("status", c.Status)
	v.NotNil("secret", c.Secret)
	v.NotNil("certificate", c.Certificate)
	v.NotNil("access", c.Access)
	v.NotNil("user", c.User)
	v.NonZero("rack", c.Rack)
	v.NotNil("clock", c.Clock)
	return v.Error()
}

// Service stores links and keeps them connected.
type Service struct {
	cfg     ServiceConfig
	closer  xio.MultiCloser
	table   *gorp.Table[Key, *Link]
	indexes indexes
	state   *actions.State[Key, Action]
	errs    *errors.Codec
	// listener gives the server the connections over which other Cores call this one.
	listener *conn.Listener
	// changed wakes Run.
	changed chan struct{}
	// connected tells the key of each link that comes up.
	connected observe.Observer[Key]
	peers     struct {
		sync.Mutex
		byKey map[Key]*peer
	}
	visitors struct {
		sync.Mutex
		// connected holds a channel for each visitor that is connected, which closes
		// when its connection ends.
		connected map[visitor]chan struct{}
	}
}

// OpenService opens a Service. The service must be closed by calling Close.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := config.New(ServiceConfig{
		PlaintextServed: new(false), Clock: xtime.Real, Version: version.Get(),
	}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{
		cfg:     cfg,
		indexes: newIndexes(cfg.Rack),
		state:   actions.NewState[Key, Action](cfg.DB),
		errs:    NewErrorCodec(),

		listener:  conn.NewListener(cfg.Instrumentation),
		changed:   make(chan struct{}, 1),
		connected: observe.New[Key](),
	}
	s.peers.byKey = make(map[Key]*peer)
	s.visitors.connected = make(map[visitor]chan struct{})
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Link]{
		DB:              cfg.DB,
		Name:            tableName,
		Indexes:         s.indexes.all(),
		References:      s.indexes.references(),
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if err = cfg.Signals.PublishEntries(
		ctx,
		"sy_core_link_action_set",
		s.table.Changes,
		s.state,
		ResourceID,
	); !ok(err, nil) {
		return nil, err
	}
	return s, nil
}

// PlanDelete returns what a delete of the links with keys would do to the records that
// hold them, as gorp.Table.PlanDelete does. It reads snap and writes nothing.
func (s *Service) PlanDelete(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
) (gorp.DeleteEffects, error) {
	return s.table.PlanDelete(ctx, snap, keys)
}

// Close closes the service and releases the resources it holds. Close is not safe to
// call concurrently with any other service methods.
func (s *Service) Close() error { return s.closer.Close() }

// Leave tells each linked Core that this one shuts down, so that its status does not
// warn, and ends the connections over which other Cores call this one. Call it when a
// person or an update stops this Core, and never when a failure does. It returns after
// about one second at most, and at once when no other Core is connected.
func (s *Service) Leave() { s.listener.Leave() }

// NewWriter opens a writer that runs its operations in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer {
	return Writer{
		tx:         tx,
		svc:        s,
		status:     s.cfg.Status.NewWriter(tx),
		named:      s.indexes.named(s.table),
		dispatcher: s.state.Dispatcher(),
	}
}

// Connected notifies with the key of a link each time a connection of the link comes
// up, whichever Core opened it. Calls over the link work by then. The link waits for
// the handler, so a handler must not block.
func (s *Service) Connected() observe.Observable[Key] { return s.connected }

// Changes returns the changes that c made to links.
func (s *Service) Changes(c gorp.Commit) gorp.TxReader[Key, *Link] {
	return s.table.Changes(c)
}

// Idempotency returns the idempotency index of links.
func (s *Service) Idempotency() gorp.IdempotencyIndex[Key] { return s.table.Idempotency() }

// NewRetrieve opens a query over the stored links.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{gorp: s.table.NewRetrieve(), indexes: s.indexes}
}
