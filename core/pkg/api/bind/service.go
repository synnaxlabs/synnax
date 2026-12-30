// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package bind runs the outside writes of the API layer in one Gorp transaction and
// checks access on what each write changes.
package bind

import (
	"context"
	"sync"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for creating a Service.
type ServiceConfig struct {
	// DB opens the transaction of each write and the snapshot of each read.
	//
	// [REQUIRED]
	DB *gorp.DB
	// RBAC checks the access of each read and write.
	//
	// [REQUIRED]
	RBAC *rbac.Service
	// Held names the tables of the records that a user or rack holds, such as its API
	// keys. A change to a held record needs its own action on its holder, or nothing
	// when the holder makes it. Any other record with no resource type needs update on
	// the record that it is placed in.
	//
	// [REQUIRED]
	Held []string
	// Credentials names the tables of Held whose records let a caller log in as the
	// holder, such as API keys. A new one needs update on its holder as well as create,
	// or nothing when the holder makes it.
	Credentials []string
	// Owned names the tables of the records that a user or rack can own through a use
	// link to it, such as draft panels and file certificates. A change to a record that
	// the subject owns before and after it needs nothing on the record itself. Placing
	// a record in it or taking one out needs nothing either.
	//
	// [OPTIONAL]
	Owned []string
	// OwnedPlaces names the tables that an owned record can be placed in, or taken
	// out of, with retrieve in place of update on the target, such as projects.
	//
	// [OPTIONAL]
	OwnedPlaces []string
	// Carriers maps the table of a record that takes the records placed in it along to
	// the table that it takes them to, such as an NI chassis to projects. A record that
	// joins or leaves a target of that table with its carrier needs update on the
	// carrier in place of the target. So does a record that leaves a target to follow a
	// new carrier into another one.
	//
	// [OPTIONAL]
	Carriers map[string]string
	// Mirrors names the tables of the records that a change to another record writes
	// beside it, such as the tombstone of a deleted channel. A change to one needs
	// nothing, since the change that it mirrors is checked. A write that changes
	// mirror records and no other record fails.
	//
	// [OPTIONAL]
	Mirrors []string
	// Compound names the tables of the records that a subject reads only with each
	// record that they link, such as calculations. A denial on a record that a changed
	// one links names no record when the subject cannot retrieve it.
	//
	// [OPTIONAL]
	Compound []string
	// Shipped names the records that every Core holds at a fixed key and that new
	// records use by default, such as the built-in text styles. Every subject can
	// retrieve and use one, so a role from before a default still makes and shows the
	// records that take it. A change to one needs its access as normal.
	//
	// [OPTIONAL]
	Shipped []resource.ID
	// Vouched reports whether only a user can make a record on a rack use target, such
	// as a secret, because the user who saves a record vouches for what it uses. A
	// rack's write cannot add a use of one, or move a record that uses one onto a rack.
	// tx holds the write.
	//
	// [OPTIONAL] - Defaults to nil, which vouches for no record.
	Vouched func(ctx context.Context, tx gorp.Tx, target resource.ID) (bool, error)
	// Redirects returns the records for which the change that tx makes to record
	// changes
	// where or how they send the records of Vouched that they use: a Kafka cluster with
	// a new address, or each cluster that trusts a certificate with a new PEM. Such a
	// change needs retrieve on what they use, as a new use does.
	//
	// [OPTIONAL] - Defaults to nil, which redirects nothing.
	Redirects func(
		ctx context.Context,
		tx gorp.Tx,
		record gorp.Target,
	) ([]gorp.Target, error)
	// Holders maps a config record of a task to its task, so a read shows a use that a
	// task's records hold as the task.
	//
	// [REQUIRED]
	Holders *taskconfig.Holders
	// IdempotencySecret is the key of the HMAC that Create hashes each keyed request
	// with. It must stay the same across restarts, so a retry after a restart matches.
	//
	// [REQUIRED]
	IdempotencySecret []byte
	// Now returns the time that Create records a keyed create at.
	//
	// [OPTIONAL] - Defaults to telem.Now.
	Now func() telem.TimeStamp
}

var defaultServiceConfig = ServiceConfig{Now: telem.Now}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	c.Held = override.Slice(c.Held, other.Held)
	c.Credentials = override.Slice(c.Credentials, other.Credentials)
	c.Owned = override.Slice(c.Owned, other.Owned)
	c.OwnedPlaces = override.Slice(c.OwnedPlaces, other.OwnedPlaces)
	c.Carriers = override.Nil(c.Carriers, other.Carriers)
	c.Mirrors = override.Slice(c.Mirrors, other.Mirrors)
	c.Compound = override.Slice(c.Compound, other.Compound)
	c.Shipped = override.Slice(c.Shipped, other.Shipped)
	c.Vouched = override.Nil(c.Vouched, other.Vouched)
	c.Redirects = override.Nil(c.Redirects, other.Redirects)
	c.Holders = override.Nil(c.Holders, other.Holders)
	c.IdempotencySecret = override.Slice(c.IdempotencySecret, other.IdempotencySecret)
	c.Now = override.Nil(c.Now, other.Now)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("rbac", c.RBAC)
	v.NotEmptySlice("held", c.Held)
	v.NotNil("holders", c.Holders)
	v.NotEmptySlice("idempotency_secret", c.IdempotencySecret)
	v.NotNil("now", c.Now)
	return v.Error()
}

// Service holds what Write needs to run a write.
type Service struct {
	cfg ServiceConfig
	mu  sync.Mutex
	// accepting holds the servers that Create bound, which accept an idempotency key.
	accepting set.Set[freighter.Transport]
	// reads holds the servers that RetrieveHandler bound.
	reads set.Set[freighter.Transport]
	// running holds the subject, request type, and key of each keyed create that is
	// running.
	running set.Set[string]
}

// NewService creates a Service. It returns an error when a required field of the
// configuration is missing.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(defaultServiceConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		cfg:       cfg,
		accepting: make(set.Set[freighter.Transport]),
		reads:     make(set.Set[freighter.Transport]),
		running:   make(set.Set[string]),
	}, nil
}
