// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/synnax/pkg/api/rack"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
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

	// createRead stores a read task on the rack with rackKey as a client does.
	createRead := func(
		ctx SpecContext,
		rackKey rack.Key,
		cfg rtsp.ReadConfig,
	) task.Task {
		GinkgoHelper()
		var config msgpack.EncodedJSON
		Expect(json.Unmarshal(MustSucceed(json.Marshal(cfg)), &config)).To(Succeed())
		t := task.Task{
			Name:   uuid.New().String(),
			Type:   readTaskType,
			Rack:   new(rackKey),
			Config: config,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		return t
	}

	Describe("Read config check", func() {
		// create stores a read task that writes to the channel with key.
		create := func(ctx SpecContext, key channel.Key) task.Task {
			GinkgoHelper()
			c := createCamera(ctx, createRack(ctx), 554)
			return createRead(ctx, c.Rack, rtsp.ReadConfig{
				Device: &c.Key, Path: livePath, Channel: key,
			})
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

		It("Should report a channel that stops holding video until it "+
			"holds video again", func(ctx SpecContext) {
			ch := createStored(ctx, telem.VideoT)
			t := create(ctx, ch.Key())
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

		It("Should report a channel that stores no samples", func(
			ctx SpecContext,
		) {
			ch := createVirtual(ctx, telem.VideoT)
			st := taskStatus(ctx, create(ctx, ch.Key()))
			Expect(st.Variant).To(Equal(status.VariantError))
			Expect(st.Message).To(Equal("Task cannot start"))
			Expect(st.Description).To(ContainSubstring(
				"Channel %s is virtual, but a camera needs a channel that stores its "+
					"samples",
				ch.Name,
			))
		})

		It("Should report nothing for a task with no channel", func(ctx SpecContext) {
			t := create(ctx, 0)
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
			c := createCamera(ctx, createRack(ctx), 554, edits...)
			t := createRead(ctx, c.Rack, rtsp.ReadConfig{
				Device:  &c.Key,
				Path:    livePath,
				Channel: createStored(ctx, telem.VideoT).Key(),
			})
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
	})

	Describe("Points", func() {
		It("Should return the camera and the path without its query", func(
			ctx SpecContext,
		) {
			ch := createStored(ctx, telem.VideoT)
			c := createCamera(ctx, createRack(ctx), 554)
			t := createRead(ctx, c.Rack, rtsp.ReadConfig{
				Device: &c.Key, Path: livePath + "?pwd=x", Channel: ch.Key(),
			})
			Expect(svc.RTSP.Read.Points(ctx, db, t.Key)).
				To(Equal([]config.Point{{
					Channel: ch.Key(),
					Device:  camera.ResourceID(c.Key),
					Address: livePath,
				}}))
		})
	})

	Describe("Slots", func() {
		It("Should give the channel the name of its camera", func(ctx SpecContext) {
			ch := createStored(ctx, telem.VideoT)
			c := createCamera(ctx, createRack(ctx), 554, func(c *camera.Camera) {
				c.Name = "Pad Camera 2"
			})
			t := createRead(ctx, c.Rack, rtsp.ReadConfig{
				Device: &c.Key, Path: livePath, Channel: ch.Key(),
			})
			slots := MustSucceed(svc.RTSP.Read.Slots(ctx, db, t.Key))
			Expect(slots).To(HaveLen(1))
			path, value := slots[0].Drop()
			Expect(path).To(Equal([]string{"channel"}))
			Expect(value).To(Equal(channel.Key(0)))
			slots[0].Drop = nil
			Expect(slots).
				To(Equal([]config.Slot{{
					Default:      "Pad_Camera_2_video",
					DataType:     telem.VideoT,
					Accepts:      []telem.DataType{telem.VideoT},
					Path:         []string{"channel"},
					Position:     []string{"channel"},
					NamePosition: []string{"channel_name"},
					Channel:      ch.Key(),
				}}))
		})

		It("Should give up the channel to another task", func(ctx SpecContext) {
			ch, rack := createStored(ctx, telem.VideoT), createRack(ctx)
			var tasks [2]task.Task
			for i := range tasks {
				c := createCamera(ctx, rack, 554)
				tasks[i] = createRead(ctx, rack, rtsp.ReadConfig{
					Device: &c.Key, Path: livePath, Channel: ch.Key(),
				})
			}
			from, to := tasks[0].Key, tasks[1].Key
			Expect(svc.TaskMove.Takes(ctx, db, []task.Key{to}, nil)).
				To(Equal([]move.Take{{
					Task: to, From: from, Name: tasks[0].Name,
					Channels: []string{ch.Name}, Emptied: true,
				}}))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, _, err := svc.TaskMove.NewWriter(tx, nil).
					Take(ctx, to, []task.Key{from})
				return err
			})).To(Succeed())
			Expect(svc.RTSP.Read.Slots(ctx, db, from)).
				To(HaveExactElements(HaveField("Channel", BeZero())))
			Expect(svc.RTSP.Read.Slots(ctx, db, to)).
				To(HaveExactElements(HaveField("Channel", ch.Key())))
		})

		It("Should give the stored name and the default name of the channel", func(
			ctx SpecContext,
		) {
			c := createCamera(ctx, createRack(ctx), 554, func(c *camera.Camera) {
				c.Name = "Pad Camera 4"
			})
			t := createRead(ctx, c.Rack, rtsp.ReadConfig{
				Device: &c.Key, Path: livePath, ChannelName: "pad.west.",
			})
			Expect(svc.RTSP.Read.Slots(ctx, db, t.Key)).To(HaveExactElements(SatisfyAll(
				HaveField(
					"Name",
					"pad.west.",
				),
				HaveField("Default", "Pad_Camera_4_video"),
			)))
		})

		DescribeTable("Should refuse a config that cannot run",
			func(ctx SpecContext, edit func(*rtsp.ReadConfig), message string) {
				c := createCamera(ctx, createRack(ctx), 554)
				cfg := rtsp.ReadConfig{Device: &c.Key, Path: livePath}
				edit(&cfg)
				t := createRead(ctx, c.Rack, cfg)
				Expect(svc.RTSP.Read.Slots(ctx, db, t.Key)).Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(message)),
					))
			},
			Entry("no camera", func(c *rtsp.ReadConfig) {
				c.Device = nil
			}, "device: choose a camera"),
		)

		It("Should name the channel of a config with no path", func(ctx SpecContext) {
			c := createCamera(ctx, createRack(ctx), 554, func(c *camera.Camera) {
				c.Name = "Pad Camera 3"
			})
			t := createRead(ctx, c.Rack, rtsp.ReadConfig{Device: &c.Key})
			found := MustSucceed(svc.RTSP.Read.Slots(ctx, db, t.Key))
			Expect(found).To(HaveLen(1))
			Expect(found[0].Default).To(Equal("Pad_Camera_3_video"))
			Expect(found[0].NotReady).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("path: enter the path of a stream")),
			))
		})

		DescribeTable("Should refuse a channel that cannot hold the video",
			func(
				ctx SpecContext,
				create func(context.Context, telem.DataType) channel.Channel,
				dt telem.DataType,
				message string,
			) {
				c := createCamera(ctx, createRack(ctx), 554)
				t := createRead(ctx, c.Rack, rtsp.ReadConfig{
					Device: &c.Key, Path: livePath, Channel: create(ctx, dt).Key(),
				})
				Expect(svc.RTSP.Read.Slots(ctx, db, t.Key)).Error().
					To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring(message)),
					))
			},
			Entry("with another data type", createStored, telem.Float32T,
				"holds float32, but a camera needs a video channel"),
			Entry("that is virtual", createVirtual, telem.VideoT,
				"is virtual, but a camera needs a channel that stores its samples"),
		)
	})

	DescribeTable("Should refuse the path of a read config",
		func(path string) {
			Expect(rtsp.ReadConfig{Path: path}.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("path")),
			))
		},
		Entry("with no leading slash", "live"),
		Entry("with a space", "/live 1"),
		Entry("with a fragment", "/live#1"),
		Entry("with a quote", "/live\""),
		Entry("with a line break", "/live\r\nCSeq: 1"),
	)

	DescribeTable("Should accept the path of a read config",
		func(path string) {
			Expect(rtsp.ReadConfig{Path: path}.Validate()).To(Succeed())
		},
		Entry("of a draft with no path", ""),
		Entry("of the root", "/"),
		Entry("with a query", "/axis-media/media.amp?camera=1"),
	)
})
