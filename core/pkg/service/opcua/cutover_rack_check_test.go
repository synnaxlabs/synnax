// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/opcua"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	. "github.com/synnaxlabs/x/testutil"
)

// v0.62.1 could leave a device whose rack is gone. The file of a client certificate
// needs a rack, so it fails before the server does.
var _ = It("Check: the move drops an OPC UA device whose rack is gone", func(
	ctx SpecContext,
) {
	e := openEnv(ctx)
	pem, _ := certtestutil.NewPair()
	dev := e.create(ctx, opcMake, map[string]any{
		"endpoint":           "opc.tcp://localhost:4840",
		"username":           "operator",
		"password":           "hunter2",
		"security_mode":      "Sign",
		"security_policy":    "Basic256Sha256",
		"server_certificate": pem,
		"client_certificate": "/pki/own/certs/client.der",
		"client_private_key": "/pki/own/private/client.pem",
	})
	dev.Rack += 7
	Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
		return gorp.WrapWriter[device.Key, *device.Device](tx).Set(ctx, &dev)
	})).To(Succeed())
	svc := MustOpen(opcua.OpenService(ctx, opcua.ServiceConfig{
		DB:          e.db,
		Status:      e.statuses,
		Secret:      e.secrets,
		Certificate: e.certs,
		Legacy:      e.devices,
		Channel:     e.channels,
		Scale:       MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: e.db})),
	}))
	Expect(svc.Servers.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	Expect(e.devices.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	Expect(e.secrets.NewRetrieve().Count(ctx, e.db)).To(BeZero())
	Expect(e.certs.NewRetrieve().Count(ctx, e.db)).To(BeZero())
})
