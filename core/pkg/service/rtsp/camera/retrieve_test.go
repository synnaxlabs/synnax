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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Retrieve", func() {
	var (
		retrieveDB *gorp.DB
		svc        *camera.Service
		breaker    camera.Camera
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		retrieveDB = env.DB
		secrets := secrettestutil.OpenService(
			ctx,
			retrieveDB,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		svc = MustOpen(camera.OpenService(ctx, camera.ServiceConfig{
			DB:     retrieveDB,
			Status: env.Status,
			Secret: secrets,
			Certificate: MustOpen(
				certificate.OpenService(ctx, certificate.ServiceConfig{
					DB:      retrieveDB,
					Secret:  secrets,
					Status:  env.Status,
					Rack:    env.Rack.EmbeddedKey,
					HostKey: 1,
				}),
			),
			Rack: env.Rack,
		}))
		created := lo.Map([]string{"Valve", "amber", "Breaker"}, func(
			name string,
			_ int,
		) camera.Camera {
			var c camera.Camera
			c.SetDefaults()
			c.Key = uuid.New()
			c.Rack = env.Rack.EmbeddedKey
			c.Name = name
			c.Address = net.Address{Host: "camera.example.com"}
			return c
		})
		Expect(retrieveDB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[camera.Key, *camera.Camera]().
				Entries(new(lo.ToSlicePtr(created))).
				Exec(ctx, tx)
		})).To(Succeed())
		breaker = created[2]
	})
	names := func(ctx SpecContext, q camera.Retrieve) []string {
		GinkgoHelper()
		var res []camera.Camera
		Expect(q.Entries(&res).Exec(ctx, retrieveDB)).To(Succeed())
		return lo.Map(res, func(c camera.Camera, _ int) string { return c.Name })
	}

	svctestutil.DescribeNameOrder(
		"cameras",
		camera.OrderByName,
		func(dir gorp.Direction) camera.Order {
			return camera.OrderByNameAfter(dir, breaker.Name, breaker.Key)
		},
		func(ctx SpecContext, o camera.Order) []string {
			return names(ctx, svc.NewRetrieve().OrderBy(o))
		},
	)
})
