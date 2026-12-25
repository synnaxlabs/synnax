// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rtsp_test

import (
	"context"
	"net"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Scan task", func() {
	// expectStatus waits for a check of c to report whether it is connected.
	expectStatus := func(
		ctx context.Context,
		c camera.Camera,
		connected bool,
	) camera.Status {
		GinkgoHelper()
		message := "Failed to reach camera"
		if connected {
			message = "Camera connected"
		}
		var stat camera.Status
		Eventually(func(g Gomega) {
			g.Expect(svc.Status.NewRetrieve[camera.StatusDetails]().
				Where(status.MatchOwners[camera.StatusDetails](c.ResourceID())).
				Entry(&stat).
				Exec(ctx, db)).To(Succeed())
			g.Expect(stat.Details.Connected).To(Equal(connected))
			g.Expect(stat.Message).To(Equal(message))
		}).WithTimeout(15 * time.Second).Should(Succeed())
		return stat
	}

	// scan starts a scan task for the rack of c.
	scan := func(ctx context.Context, c camera.Camera) (driver.Task, task.Task) {
		GinkgoHelper()
		var cfg rtsp.ScanConfig
		cfg.SetDefaults()
		cfg.Rate = 10
		t := newTask(ctx, c.Rack, scanTaskType, cfg)
		return boot(ctx, newFactory(), t), t
	}

	It("Should report a camera that answers as connected", func(ctx SpecContext) {
		cam := newCamera(cameraConfig{format: h264Format()})
		c := createCamera(ctx, createRack(ctx), cam.port)
		scan(ctx, c)
		expectStatus(ctx, c, true)
		cam.close()
		Expect(expectStatus(ctx, c, false).Description).
			To(HavePrefix("The connection to the camera at 127.0.0.1:"))
	})

	It("Should report a camera that refuses the request as connected", func(
		ctx SpecContext,
	) {
		c := createCamera(ctx, createRack(ctx), newRefusingCamera())
		scan(ctx, c)
		expectStatus(ctx, c, true)
	})

	It("Should never send a login", func(ctx SpecContext) {
		cam := newCamera(cameraConfig{
			format: h264Format(), user: "viewer", password: "secret",
		})
		c := createCamera(
			ctx, createRack(ctx), cam.port, withLogin(ctx, "wrong"),
		)
		scan(ctx, c)
		expectStatus(ctx, c, true)
		Expect(cam.logins.Load()).To(BeZero())
	})

	DescribeTable("Should report a camera that accepts and never answers",
		func(ctx SpecContext, edits ...func(*camera.Camera)) {
			l := MustOpen(net.Listen("tcp", "127.0.0.1:0"))
			c := createCamera(ctx, createRack(ctx), portOf(l), edits...)
			scan(ctx, c)
			Expect(expectStatus(ctx, c, false).Description).
				To(ContainSubstring("did not answer"))
		},
		Entry("over plaintext"),
		Entry("over TLS", withUncheckedTLS),
	)

	It("Should refuse a command it does not know", func(ctx SpecContext) {
		cam := newCamera(cameraConfig{format: h264Format()})
		configured, t := scan(ctx, createCamera(ctx, createRack(ctx), cam.port))
		Expect(configured.Exec(ctx, task.Command{
			Task: t.Key, Type: "browse", Key: "cmd-1",
		})).To(Succeed())
		eventually(ctx, t, status.VariantError, "")
	})
})
