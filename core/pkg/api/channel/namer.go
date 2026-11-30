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

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// NamerConfig is the configuration for a Namer.
type NamerConfig struct {
	// DB opens the snapshots that access checks read.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Channel names the channels of an error by their records.
	//
	// [REQUIRED]
	Channel *channel.Service
	// RBAC decides which channels a subject can retrieve.
	//
	// [REQUIRED]
	RBAC *rbac.Service
	// Instrumentation logs the access checks that fail.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[NamerConfig] = NamerConfig{}

// Override implements config.Config.
func (c NamerConfig) Override(other NamerConfig) NamerConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements config.Config.
func (c NamerConfig) Validate() error {
	v := validate.New("api.channel.namer")
	v.NotNil("db", c.DB)
	v.NotNil("channel", c.Channel)
	v.NotNil("rbac", c.RBAC)
	return v.Error()
}

// Namer names the channels in the errors that the API sends to a subject.
type Namer struct{ cfg NamerConfig }

// NewNamer validates the configuration and returns a Namer.
func NewNamer(cfgs ...NamerConfig) (*Namer, error) {
	cfg, err := config.New(NamerConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Namer{cfg: cfg}, nil
}

// Name returns err with each channel error in it naming its channel by record, for the
// channels that subject can retrieve. A channel that subject cannot retrieve keeps its
// key. Name returns an err with no channel error unchanged, with no access check. When
// the access check fails, Name logs the failure and returns err.
func (n *Namer) Name(ctx context.Context, subject resource.ID, err error) error {
	if err == nil {
		return nil
	}
	_, fromStorage := errors.AsType[cesium.ChannelError](err)
	_, fromDistribution := errors.AsType[distchannel.Error](err)
	if !fromStorage && !fromDistribution {
		return err
	}
	named := err
	if sErr := n.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		allowed, aErr := n.cfg.RBAC.NewEnforcer(snap).Allowed(
			ctx,
			subject,
			access.ActionRetrieve,
		)
		if aErr != nil {
			return aErr
		}
		named = n.cfg.Channel.NameErrors(ctx, err, func(k channel.Key) bool {
			return allowed(channel.ResourceID(k))
		})
		return nil
	}); sErr != nil {
		n.cfg.L.Warn(
			"failed to check access to the channels of an error",
			zap.Stringer("subject", subject),
			zap.Error(sErr),
		)
		return err
	}
	return named
}
