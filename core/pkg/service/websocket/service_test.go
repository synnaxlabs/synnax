// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package websocket_test

import (
	"context"

	"github.com/synnaxlabs/synnax/pkg/service/bus"
	bustestutil "github.com/synnaxlabs/synnax/pkg/service/bus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/websocket"
	. "github.com/synnaxlabs/x/testutil"
)

// secretsKey encrypts the secrets of every spec, which share their database.
var secretsKey = secret.NewEncryptionKey()

var _ = bustestutil.DescribeService(
	"websocket",
	func() bustestutil.Services { return services },
	func(
		ctx context.Context,
		s bustestutil.Services,
	) *bus.Service[websocket.ReadConfig, websocket.WriteConfig, *websocket.ReadConfig, *websocket.WriteConfig] {
		secrets := secrettestutil.OpenService(
			ctx,
			s.DB,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		certs := MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
			DB:      s.DB,
			Secret:  secrets,
			Status:  s.Status,
			Rack:    1,
			HostKey: 1,
		}))
		return MustOpen(websocket.OpenService(ctx, websocket.ServiceConfig{
			DB:          s.DB,
			Channel:     s.Channel,
			ICD:         s.ICD,
			Status:      s.Status,
			Secret:      secrets,
			Certificate: certs,
		})).Service
	},
)
