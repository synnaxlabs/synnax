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
	"github.com/synnaxlabs/synnax/pkg/service/secret"
)

// SecretRedirects returns a function that returns the records whose secrets go to
// another place, or in another way, because of what a transaction changed in a record,
// compared with db, the database of the layer. It returns an error when a table that
// uses secrets declares no destination.
func (l *Layer) SecretRedirects(db *gorp.DB) (
	func(context.Context, gorp.Tx, gorp.Target) ([]gorp.Target, error),
	error,
) {
	return secret.Redirects(
		db,
		l.Certificate.Destination(),
		l.GitRemote.Destination(),
		l.HTTP.Servers.Destination(),
		l.Kafka.Clusters.Destination(),
		l.Link.Destination(),
		l.MQTT.Brokers.Destination(),
		l.OPCUA.Servers.Destination(),
		l.RTSP.Cameras.Destination(),
		l.Sift.Environments.Destination(),
		l.WebSocket.Servers.Destination(),
		// PagerDuty has one address, which no config holds.
		secret.NoDestination("pagerduty_alert_config"),
	)
}
