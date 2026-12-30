// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
)

// SecretRedirects returns a function that reports whether a transaction changes where
// or how a record sends the secrets that it uses, compared with db, the database of the
// layer. It returns an error when a table that uses secrets declares no destination.
func (l *Layer) SecretRedirects(db *gorp.DB) (
	func(ctx context.Context, tx gorp.Tx, record resource.ID) (bool, error),
	error,
) {
	return secret.Redirects(
		db,
		l.GitRemote.Destination(),
		l.HTTP.Servers.Destination(),
		l.Kafka.Clusters.Destination(),
		l.MQTT.Brokers.Destination(),
		l.OPCUA.Servers.Destination(),
		l.RTSP.Cameras.Destination(),
		l.Sift.Environments.Destination(),
		l.WebSocket.Servers.Destination(),
		// A certificate gives its key only to the records that use it.
		secret.NoDestination(string(resource.TypeCertificate)),
		// PagerDuty has one address, which no config holds.
		secret.NoDestination("pagerduty_alert_config"),
	)
}
