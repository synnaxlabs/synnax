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
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	It("Should require its services", func(ctx SpecContext) {
		Expect(rtsp.OpenService(ctx)).Error().To(MatchError(validate.ErrValidation))
	})

	It("Should store the config of each task type", func() {
		stores := svc.RTSP.Stores()
		types := make([]string, 0, len(stores))
		for _, s := range stores {
			types = append(types, s.Type())
		}
		Expect(types).To(ConsistOf(scanTaskType, readTaskType))
	})

	// createRead stores a read task of the stream at path of c as a client does.
	createRead := func(ctx SpecContext, c camera.Camera, path string) task.Task {
		GinkgoHelper()
		cfg := rtsp.ReadConfig{Device: &c.Key, Path: path}
		var config msgpack.EncodedJSON
		Expect(json.Unmarshal(MustSucceed(json.Marshal(cfg)), &config)).To(Succeed())
		t := task.Task{
			Name:   "Flame Trench Video",
			Type:   readTaskType,
			Rack:   new(c.Rack),
			Config: config,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		return t
	}

	Describe("Read config check", func() {
		// create stores a read task of the stream at path of a camera that binds
		// livePath to ch.
		create := func(ctx SpecContext, ch channel.Channel, path string) task.Task {
			GinkgoHelper()
			c := createCamera(ctx, createRack(ctx), 554, withRead(livePath, ch))
			return createRead(ctx, c, path)
		}
		setType := func(ctx SpecContext, ch channel.Channel, dt telem.DataType) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Channel.NewWriter(tx).Apply(
					ctx,
					ch.Key(),
					channel.NewSetAction(channel.SetPayload{
						Path: []string{"data_type"}, Value: dt,
					}),
				)
				return err
			})).To(Succeed())
		}

		It("Should report a bound channel that stops holding video until it "+
			"holds video again", func(ctx SpecContext) {
			ch := createVirtual(ctx, telem.VideoT)
			t := create(ctx, ch, livePath)
			setType(ctx, ch, telem.BytesT)
			st := taskStatus(ctx, t)
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Message).To(Equal("Task cannot start"))
			Expect(st.Description).To(ContainSubstring(
				"Channel %s holds bytes, but a camera needs a video channel", ch.Name,
			))
			setType(ctx, ch, telem.VideoT)
			Expect(taskStatus(ctx, t).Message).ToNot(Equal("Task cannot start"))
		})

		It("Should report a bound channel that stores its samples", func(
			ctx SpecContext,
		) {
			ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.VideoT}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Channel.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			st := taskStatus(ctx, create(ctx, ch, livePath))
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Message).To(Equal("Task cannot start"))
			Expect(st.Description).To(ContainSubstring(
				"Channel %s stores its samples, but a camera needs a virtual channel",
				ch.Name,
			))
		})

		It("Should report nothing for a path that the camera does not bind", func(
			ctx SpecContext,
		) {
			t := create(ctx, createVirtual(ctx, telem.VideoT), "/new")
			Expect(taskStatus(ctx, t).Message).ToNot(Equal("Task cannot start"))
		})
	})

	Describe("Read config hash", func() {
		// hashesOf returns the hash of a read config of livePath before and after
		// change
		// runs, as its stored task has it. Each edit applies to the camera first.
		hashesOf := func(
			ctx SpecContext,
			change func(c camera.Camera),
			edits ...func(*camera.Camera),
		) (before, after string) {
			GinkgoHelper()
			c := createCamera(ctx, createRack(ctx), 554, append(edits, withRead(
				livePath, createVirtual(ctx, telem.VideoT),
			))...)
			t := createRead(ctx, c, livePath)
			stored := func() string {
				GinkgoHelper()
				var found task.Task
				Expect(svc.Task.NewRetrieve().
					Where(task.MatchKeys(t.Key)).
					Entry(&found).
					Exec(ctx, db)).To(Succeed())
				Expect(found.ConfigHash).ToNot(BeEmpty())
				return found.ConfigHash
			}
			before = stored()
			change(c)
			return before, stored()
		}

		// hashes returns the hashes before and after an edit of the field of the camera
		// at path.
		hashes := func(
			ctx SpecContext,
			path string,
			value func(c camera.Camera) any,
		) (before, after string) {
			GinkgoHelper()
			return hashesOf(ctx, func(c camera.Camera) {
				editCamera(ctx, c.Key, path, value(c))
			})
		}

		It("Should change with the address of the camera", func(ctx SpecContext) {
			before, after := hashes(ctx, "address", func(camera.Camera) any {
				return map[string]any{"host": "10.0.0.6"}
			})
			Expect(after).ToNot(Equal(before))
		})

		It("Should change with the channel of its stream", func(ctx SpecContext) {
			before, after := hashes(ctx, "reads", func(camera.Camera) any {
				return []camera.Read{
					{
						Key:     livePath,
						Path:    livePath,
						Channel: createVirtual(ctx, telem.VideoT).Key(),
					},
				}
			})
			Expect(after).ToNot(Equal(before))
		})

		It("Should change with the login of the camera", func(ctx SpecContext) {
			before, after := hashes(ctx, "auth", func(camera.Camera) any {
				return camera.Auth{Variant: camera.UsernameAuth{Username: "viewer"}}
			})
			Expect(after).ToNot(Equal(before))
		})

		replaceSecret := func(ctx context.Context, key secret.Key, value string) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := svc.Secret.NewWriter(tx).Apply(
					ctx,
					key,
					secret.NewReplaceValueAction(
						secret.ReplaceValuePayload{Value: value},
					),
				)
				return err
			})).To(Succeed())
		}

		It("Should change with a new value of the password", func(ctx SpecContext) {
			before, after := hashesOf(ctx, func(c camera.Camera) {
				auth, ok := c.Auth.Variant.(camera.UsernameAuth)
				Expect(ok).To(BeTrue())
				replaceSecret(ctx, *auth.Password, "after")
			}, withLogin(ctx, "before"))
			Expect(after).ToNot(Equal(before))
		})

		It("Should change with a new value of the private key it connects with", func(
			ctx SpecContext,
		) {
			pem, privateKey := certtestutil.NewPair()
			cert := certificate.Certificate{Variant: certificate.StoredCertificate{
				Key: uuid.New(), Name: "Camera client", Pem: pem,
			}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Certificate.NewWriter(tx).
					Create(ctx, &cert, []byte(privateKey))
			})).To(Succeed())
			stored, ok := cert.Variant.(certificate.StoredCertificate)
			Expect(ok).To(BeTrue())
			before, after := hashesOf(ctx, func(camera.Camera) {
				replaceSecret(ctx, *stored.PrivateKey, privateKey)
			}, func(c *camera.Camera) {
				c.Transport = tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
					ServerTrust: tls.ServerTrust{
						Variant: tls.SystemRootsServerTrust{},
					},
					ClientCertificate: &stored.Key,
				}}}
			})
			Expect(after).ToNot(Equal(before))
		})

		It("Should keep with the name of the camera", func(ctx SpecContext) {
			before, after := hashes(ctx, "name", func(camera.Camera) any {
				return "Pad Camera"
			})
			Expect(after).To(Equal(before))
		})

		It("Should keep with the channel of another stream", func(ctx SpecContext) {
			before, after := hashes(ctx, "reads", func(c camera.Camera) any {
				return append(c.Reads, camera.Read{
					Key:     "other",
					Path:    "/other",
					Channel: createVirtual(ctx, telem.VideoT).Key(),
				})
			})
			Expect(after).To(Equal(before))
		})
	})
})
