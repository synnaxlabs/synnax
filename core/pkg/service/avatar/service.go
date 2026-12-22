// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package avatar stores the pictures of users, which a user uploads or the Core copies
// from the provider that the user logs in through. It stores at most one [Avatar] per
// subject, and makes every picture itself, so no stored image holds bytes that an
// outside encoder wrote.
package avatar

import (
	"context"
	"encoding/json/v2"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a [Service].
type ServiceConfig struct {
	// DB stores avatars.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Signals announces each change to an avatar, without its picture.
	//
	// [OPTIONAL] - Nil announces nothing.
	Signals *signals.Provider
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
	c.Signals = override.Nil(c.Signals, other.Signals)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	return v.Error()
}

// Service stores avatars.
type Service struct {
	cfg     ServiceConfig
	closer  xio.MultiCloser
	table   *gorp.Table[Key, *Avatar]
	indexes indexes
	// decoding holds a value while a picture decodes.
	decoding chan struct{}
	// downloads holds the provider pictures that Run copies next.
	downloads chan download
	// guard orders Run against Close.
	guard lifetime.Guard
}

// OpenService opens a [Service] with the given configurations. If the error is nil, the
// Service must be closed with Close after use.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	s = &Service{
		indexes:   newIndexes(),
		decoding:  make(chan struct{}, 1),
		downloads: make(chan download, maxQueued),
	}
	if s.cfg, err = config.New(ServiceConfig{}, cfgs...); err != nil {
		return nil, err
	}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Avatar]{
		DB:              s.cfg.DB,
		Indexes:         s.indexes.all(),
		References:      append(s.indexes.references(), newLinkReference()),
		Instrumentation: s.cfg.Instrumentation,
	}); !ok(err, s.table) {
		return nil, err
	}
	if s.cfg.Signals == nil {
		return s, nil
	}
	if err = s.cfg.Signals.PublishTable(ctx, signals.TableConfig[Key, *Avatar]{
		SetName:      "sy_avatar_set",
		DeleteName:   "sy_avatar_delete",
		Changes:      s.table.Changes,
		MarshalSet:   marshalSet,
		SetCheck:     setCheck,
		DeleteChecks: deleteChecks,
		// An avatar has no resource type, so SetCheck and DeleteChecks decide for each
		// sample, and this one names a record that nobody can retrieve.
		Resource: func(Key) resource.ID { return resource.ID{} },
	}); !ok(err, nil) {
		return nil, err
	}
	return s, nil
}

// Close closes the service and releases its resources. Call it after Run returns: while
// Run runs, Close returns an error and closes nothing.
func (s *Service) Close() error {
	if first, err := s.guard.Close(); !first || err != nil {
		return err
	}
	return s.closer.Close()
}

// NewRetrieve opens a query for stored avatars.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{gorp: s.table.NewRetrieve(), indexes: s.indexes}
}

// NewWriter opens a [Writer] that runs in tx.
func (s *Service) NewWriter(tx gorp.Tx) Writer { return Writer{svc: s, tx: tx} }

// marshalSet encodes the base of a, so a new picture does not send its bytes to every
// stream.
func marshalSet(a *Avatar) ([]byte, error) {
	b, err := json.Marshal(a.Base())
	if err != nil {
		return nil, err
	}
	return telem.MarshalVariableSample(b), nil
}

// setCheck passes a subject that can retrieve the record that a is a picture of.
func setCheck(a *Avatar) func(allowed func(resource.ID) bool) bool {
	subject := a.Base().Subject
	return func(allowed func(resource.ID) bool) bool { return allowed(subject) }
}

// deleteChecks returns the check of each avatar that c deleted. Only the place link
// that the avatar held still names the record that it was a picture of.
func deleteChecks(
	c gorp.Commit,
) func(key Key) (func(allowed func(resource.ID) bool) bool, bool) {
	subjects := make(map[string]resource.ID)
	for _, ch := range c.Changes {
		if ch.Record.Table != types.Name[Avatar]() || ch.Kind != gorp.ChangeDelete {
			continue
		}
		for _, l := range ch.Removed {
			if l.Kind != gorp.Place {
				continue
			}
			subjects[ch.Record.Key] = resource.ID{
				Type: resource.Type(l.Target.Table),
				Key:  l.Target.Key,
			}
		}
	}
	return func(key Key) (func(func(resource.ID) bool) bool, bool) {
		subject, ok := subjects[gorp.FormatKey(key)]
		return func(allowed func(resource.ID) bool) bool { return allowed(subject) }, ok
	}
}
