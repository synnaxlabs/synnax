// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package camera_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, ContinueOnFailure, func() {
	var (
		env *svctestutil.Signals
		svc *camera.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		secrets := secrettestutil.OpenService(
			ctx,
			env.Node.DB,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		svc = MustOpen(camera.OpenService(ctx, camera.ServiceConfig{
			DB:     env.Node.DB,
			Status: env.Status,
			Secret: secrets,
			Certificate: MustOpen(
				certificate.OpenService(ctx, certificate.ServiceConfig{
					DB:      env.Node.DB,
					Secret:  secrets,
					Status:  env.Status,
					Rack:    env.Rack.EmbeddedKey,
					HostKey: 1,
				}),
			),
			Rack:    env.Rack,
			Signals: env.Provider,
		}))
		env.Run()
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Rack.NewWriter(tx).Apply(
				ctx,
				env.Rack.EmbeddedKey,
				rack.NewSetAction(rack.SetPayload{
					Path:  []string{"integrations"},
					Value: []string{"rtsp"},
				}),
			)
		})).To(Succeed())
	})

	newCamera := func() camera.Camera {
		var c camera.Camera
		c.SetDefaults()
		c.Rack = env.Rack.EmbeddedKey
		c.Name = "Test Stand Camera"
		c.Address = net.Address{Host: "camera.example.com"}
		return c
	}

	svctestutil.ItPublishesEntries(
		"camera",
		func() svctestutil.Entries[camera.Camera, camera.Action, camera.Writer] {
			return svctestutil.Entries[camera.Camera, camera.Action, camera.Writer]{
				Signals:   env,
				Channel:   "sy_rtsp_camera",
				NewWriter: svc.NewWriter,
				New:       newCamera,
				SetName: func(name string) camera.Action {
					return camera.NewSetAction(
						camera.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)
})
