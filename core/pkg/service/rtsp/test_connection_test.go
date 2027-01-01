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
	"uuid"

	"github.com/bluenviron/gortsplib/v5/pkg/base"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/secret/grant"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	xtls "github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Connection test", func() {
	// newDraft returns a camera at port on the local host that is not stored, after
	// each edit.
	newDraft := func(port uint16, edits ...func(*camera.Camera)) camera.Camera {
		var c camera.Camera
		c.SetDefaults()
		c.Address.Host, c.Address.Port = "127.0.0.1", new(port)
		for _, edit := range edits {
			edit(&c)
		}
		return c
	}
	// testOn tests c on the scan task of a new factory, with a grant for the password
	// of c when it has one.
	testOn := func(
		ctx context.Context,
		c camera.Camera,
		overrides ...rtsp.FactoryConfig,
	) task.Status {
		GinkgoHelper()
		rackKey := createRack(ctx)
		c.Rack = rackKey
		var cfg rtsp.ScanConfig
		cfg.SetDefaults()
		t := newTask(ctx, rackKey, scanTaskType, cfg)
		args := msgpack.EncodedJSON{"camera": MustSucceed(msgpack.NewEncodedJSON(c))}
		cmd := task.Command{Task: t.Key, Type: "test_connection", Args: args}
		auth, ok := c.Auth.Variant.(camera.UsernameAuth)
		if ok && auth.Password != nil {
			var g grant.Key
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				g, err = svc.Secret.Grant(ctx, tx, grant.Grant{
					Subject: rackKey.ResourceID(),
					Secrets: []secret.Key{*auth.Password},
					Command: cmd,
				})
				return err
			})).To(Succeed())
			cmd.Args = msgpack.EncodedJSON{"grant": g.String()}
		}
		return runTest(ctx, boot(ctx, newFactory(overrides...), t), t, cmd)
	}
	expectPass := func(stat task.Status) {
		GinkgoHelper()
		Expect(stat.Variant).To(Equal(status.VariantSuccess), "%s", stat)
	}
	expectFailure := func(stat task.Status, message, description string) {
		GinkgoHelper()
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Message).To(Equal(message))
		Expect(stat.Description).To(ContainSubstring(description))
	}

	It("Should pass for a camera that is not stored", func(ctx SpecContext) {
		cam := newCamera(cameraConfig{format: h264Format()})
		expectPass(testOn(ctx, newDraft(cam.port)))
	})

	It("Should pass for a camera that has no stream at the root", func(
		ctx SpecContext,
	) {
		cam := newCamera(cameraConfig{format: h264Format()})
		cam.status.Store(int64(base.StatusNotFound))
		expectPass(testOn(ctx, newDraft(cam.port)))
	})

	It("Should pass for a camera that sends the root to another address", func(
		ctx SpecContext,
	) {
		cam := newCamera(cameraConfig{format: h264Format()})
		cam.locations = map[string]string{"/": "rtsp://198.51.100.7:554/live"}
		expectPass(testOn(ctx, newDraft(cam.port)))
	})

	It("Should log in once, with the password that the grant holds", func(
		ctx SpecContext,
	) {
		cam := newCamera(cameraConfig{
			format: h264Format(), user: "viewer", password: "secret",
		})
		expectPass(testOn(ctx, newDraft(cam.port, withLogin(ctx, "secret"))))
		Expect(cam.logins.Load()).To(Equal(int64(1)))
	})

	It("Should try a wrong password only once", func(ctx SpecContext) {
		cam := newCamera(cameraConfig{
			format: h264Format(), user: "viewer", password: "secret",
		})
		stat := testOn(ctx, newDraft(cam.port, withLogin(ctx, "wrong")))
		expectFailure(
			stat, "Camera refused the login", "refused the user name or the password",
		)
		Expect(cam.logins.Load()).To(Equal(int64(1)))
	})

	It("Should say that a camera needs a login", func(ctx SpecContext) {
		cam := newCamera(cameraConfig{
			format: h264Format(), user: "viewer", password: "secret",
		})
		expectFailure(
			testOn(ctx, newDraft(cam.port)),
			"Camera needs a login",
			"Set the user name and the password",
		)
	})

	It("Should fail for a port that refuses the connection", func(ctx SpecContext) {
		expectFailure(
			testOn(ctx, newDraft(1)),
			"Failed to reach camera",
			"Check the host, the port, and the encryption",
		)
	})

	DescribeTable("Should fail for a camera that accepts and never answers",
		func(ctx SpecContext, edits ...func(*camera.Camera)) {
			l := MustOpen(net.Listen("tcp", "127.0.0.1:0"))
			stat := testOn(
				ctx,
				newDraft(portOf(l), edits...),
				rtsp.FactoryConfig{Timeout: 200 * time.Millisecond},
			)
			expectFailure(stat, "Failed to reach camera", "did not answer")
		},
		Entry("over plaintext"),
		Entry("over TLS", withUncheckedTLS),
	)

	It("Should refuse a password that no grant holds", func(ctx SpecContext) {
		cam := newCamera(cameraConfig{format: h264Format()})
		rackKey := createRack(ctx)
		var cfg rtsp.ScanConfig
		cfg.SetDefaults()
		t := newTask(ctx, rackKey, scanTaskType, cfg)
		draft := newDraft(cam.port, withLogin(ctx, "secret"))
		stat := runTest(ctx, boot(ctx, newFactory(), t), t, task.Command{
			Task: t.Key,
			Type: "test_connection",
			Args: msgpack.EncodedJSON{
				"camera": MustSucceed(msgpack.NewEncodedJSON(draft)),
			},
		})
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Description).To(ContainSubstring("grant does not hold secret"))
	})

	It("Should refuse a client certificate that no grant holds", func(
		ctx SpecContext,
	) {
		certPEM, keyPEM := certtestutil.NewPair()
		client := certificate.Certificate{Variant: certificate.StoredCertificate{
			Base: certificate.Base{Name: uuid.New().String()}, Pem: certPEM,
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Certificate.NewWriter(tx).Create(ctx, &client, []byte(keyPEM))
		})).To(Succeed())
		stat := testOn(ctx, newDraft(1, func(c *camera.Camera) {
			c.Transport = xtls.Transport{Variant: xtls.TLSTransport{TLS: xtls.TLS{
				ServerTrust: xtls.ServerTrust{
					Variant: xtls.SystemRootsServerTrust{},
				},
				ClientCertificate: new(client.Base().Key),
			}}}
		}))
		Expect(stat.Variant).To(Equal(status.VariantError))
		Expect(stat.Description).
			To(ContainSubstring("grant does not hold client certificate"))
	})

	It("Should refuse a camera with no host", func(ctx SpecContext) {
		draft := newDraft(554)
		draft.Address.Host = ""
		expectFailure(
			testOn(ctx, draft), "Invalid camera settings", "address.host",
		)
	})
})

// runTest runs cmd on configured, the scan task t, and returns its answer.
func runTest(
	ctx context.Context,
	configured driver.Task,
	t task.Task,
	cmd task.Command,
) task.Status {
	GinkgoHelper()
	cmd.Key = uuid.New().String()
	Expect(configured.Exec(ctx, cmd)).To(Succeed())
	var stat task.Status
	Eventually(func(g Gomega) {
		stat = taskStatus(ctx, t)
		g.Expect(stat.Details.Cmd).To(Equal(cmd.Key))
	}).WithTimeout(10 * time.Second).Should(Succeed())
	return stat
}
