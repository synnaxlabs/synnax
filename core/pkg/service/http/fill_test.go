// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http_test

import (
	"context"
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/http"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	xhttp "github.com/synnaxlabs/x/http"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Channels that a v0.62.1 device stores", func() {
	var (
		svc     *http.Service
		devices *device.Service
		dev     device.Device
		ins     alamos.Instrumentation
		// logs holds the warnings that a migration logs.
		logs *observer.ObservedLogs
	)
	BeforeEach(func(ctx SpecContext) {
		svc = openService(ctx)
		devices = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB: db, Status: statusSvc,
		}))
		dev = device.Device{
			Key: uuid.New().
				String(),
			Location: "10.0.0.5",
			Make:     "http",
			Name:     "Weather",
		}
		var core zapcore.Core
		core, logs = observer.New(zapcore.WarnLevel)
		ins = alamos.New("test", alamos.WithLogger(MustSucceed(alamos.NewLogger(
			alamos.LoggerConfig{ZapLogger: zap.New(core)},
		))))
	})

	// migrate stores dev with props and staged under key, then runs mig.
	migrate := func(
		ctx context.Context,
		props map[string]any,
		key []byte,
		staged any,
		mig gorp.Migration,
	) {
		GinkgoHelper()
		dev.Properties = props
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := gorp.WrapWriter[device.Key, *device.Device](tx).
				Set(ctx, &dev); err != nil {
				return err
			}
			return tx.Set(ctx, key, MustSucceed(json.Marshal(staged)))
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return mig.Run(ctx, tx, ins)
		})).To(Succeed())
		// A later run of the device migration would report the device.
		Expect(devices.Delete(ctx, db, dev.Key)).To(Succeed())
	}
	names := func(
		_ context.Context, _ gorp.Tx, keys []uuid.UUID,
	) (map[uuid.UUID]string, error) {
		out := make(map[uuid.UUID]string, len(keys))
		for _, key := range keys {
			out[key] = key.String()
		}
		return out, nil
	}
	split := func(
		_ context.Context, _ gorp.Tx, _ uuid.UUID, count int,
	) ([]uuid.UUID, error) {
		Expect(count).To(BeZero())
		return nil, nil
	}
	retrieve := func(ctx context.Context, key icd.Key) icd.ICD {
		GinkgoHelper()
		var ic icd.ICD
		Expect(icdSvc.NewRetrieve().
			Where(icd.MatchKeys(key)).
			Entry(&ic).
			Exec(ctx, db)).To(Succeed())
		return ic
	}

	// stageRead stores a read task of dev, before the lift, with one endpoint at path
	// and one field at pointer.
	stageRead := func(ctx context.Context, path, pointer string) {
		GinkgoHelper()
		key := uuid.New()
		Expect(gorp.WrapWriter[uuid.UUID, *http.ReadConfig](db).Set(
			ctx,
			&http.ReadConfig{
				Key:       key,
				Rate:      1,
				Device:    new(device.TypedKey(dev.Key)),
				Endpoints: []http.ReadEndpoint{{Key: "other"}},
			},
		)).To(Succeed())
		Expect(db.Set(
			ctx,
			v5.StagedFieldsKVKey(key),
			MustSucceed(json.Marshal(http.InlineRead{
				Endpoints: []http.InlineEndpoint{{
					Key: "other",
					Fields: []http.ReadField{{
						Key:      pointer,
						Pointer:  payload.Pointer(pointer),
						DataType: telem.Float64T,
					}},
					Method: xhttp.MethodGet,
					Path:   path,
				}},
			})),
		)).To(Succeed())
		// A spec that lifts only writes leaves the staged read, which the next lift of
		// reads would take.
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.Delete(ctx, v5.StagedFieldsKVKey(key))).To(Succeed())
		})
	}

	Describe("Reads", func() {
		// bound is the channels of an endpoint by the pointer of their field, and the
		// pointer of the field that gives the time.
		type bound struct {
			on, off map[string]channel.Key
			time    string
		}
		// field returns a number field at pointer that holds ch.
		field := func(pointer string, ch channel.Key) http.ReadField {
			return http.ReadField{
				Key:      pointer,
				Pointer:  payload.Pointer(pointer),
				DataType: telem.Float64T,
				Channel:  ch,
			}
		}
		off := func(f http.ReadField) http.ReadField {
			f.Disabled = true
			return f
		}
		// fill lifts a read task with one endpoint at path, whose field with key index
		// gives the time, on a device that stores read.
		fill := func(
			ctx context.Context,
			read map[string]any,
			path, index string,
			fields ...http.ReadField,
		) bound {
			GinkgoHelper()
			key := uuid.New()
			Expect(gorp.WrapWriter[uuid.UUID, *http.ReadConfig](db).Set(
				ctx,
				&http.ReadConfig{
					Key:       key,
					Rate:      1,
					Device:    new(device.TypedKey(dev.Key)),
					Endpoints: []http.ReadEndpoint{{Key: "ep"}},
				},
			)).To(Succeed())
			migrate(
				ctx,
				map[string]any{"read": read},
				v5.StagedFieldsKVKey(key),
				http.InlineRead{Endpoints: []http.InlineEndpoint{{
					Key:    "ep",
					Index:  index,
					Fields: fields,
					Method: xhttp.MethodGet,
					Path:   path,
				}}},
				svc.ICDMigration(names, split, devices),
			)
			var cfg http.ReadConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *http.ReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *http.ReadConfig](key)), &cfg).
				Exec(ctx, db)).To(Succeed())
			ep := cfg.Endpoints[0]
			Expect(ep.Messages).To(HaveLen(1))
			rm := ep.Messages[0]
			msg := MustBeOK(retrieve(ctx, *ep.ICD).Message(rm.Message))
			pointers := make(map[icd.FieldKey]string)
			for _, f := range msg.Payload.Variant.(icd.JSONPayload).Fields {
				pointers[f.Base().Key] = string(f.Base().Pointer)
			}
			out := bound{
				on: make(map[string]channel.Key), off: make(map[string]channel.Key),
			}
			for _, b := range rm.Bindings {
				out.on[pointers[b.Field]] = b.Channel
			}
			for _, b := range rm.DisabledBindings {
				out.off[pointers[b.Field]] = b.Channel
			}
			if rm.Time != nil {
				out.time = pointers[*rm.Time]
			}
			return out
		}
		// at returns the stored channels of one path, on index.
		at := func(index channel.Key, channels map[string]channel.Key) map[string]any {
			return map[string]any{"index": index, "channels": channels}
		}
		var temp, ramp channel.Channel
		BeforeEach(func(ctx SpecContext) {
			temp = createChannel(ctx, telem.Float64T)
			ramp = createChannel(ctx, telem.Float64T)
		})

		It("Should fill a field, and keep one that is switched off with its channel",
			func(ctx SpecContext) {
				got := fill(ctx, map[string]any{"/level": at(0, map[string]channel.Key{
					"/temp": temp.Key(), "/max_ramp": ramp.Key(),
				})}, "/level", "", field("/temp", 0), off(field("/maxRamp", 0)))
				Expect(got).To(Equal(bound{
					on:  map[string]channel.Key{"/temp": temp.Key()},
					off: map[string]channel.Key{"/maxRamp": ramp.Key()},
				}))
			},
		)

		DescribeTable("Should find a path in the forms that the clients stored",
			func(ctx SpecContext, stored string) {
				got := fill(ctx, map[string]any{stored: at(0, map[string]channel.Key{
					"/temp": temp.Key(),
				})}, "/tankPV/now", "", field("/temp", 0))
				Expect(got.on).To(HaveKeyWithValue("/temp", temp.Key()))
			},
			Entry("as typed", "/tankPV/now"),
			Entry("in snake case", "/tank_p_v/now"),
		)

		It(
			"Should give the channel of a key that two pointers can stand for to neither",
			func(ctx SpecContext) {
				got := fill(ctx, map[string]any{"/level": at(0, map[string]channel.Key{
					"/tank_level": temp.Key(),
				})}, "/level", "", field("/tankLevel", 0), field("/tank_level", 0))
				Expect(got.on).To(Equal(map[string]channel.Key{
					"/tankLevel": 0, "/tank_level": 0,
				}))
			},
		)

		It(
			"Should give neither of two paths the channels of a key that both can stand for, "+
				"also when they stand in two tasks",
			func(ctx SpecContext) {
				stageRead(ctx, "/tank_level", "/temp")
				got := fill(ctx, map[string]any{"/tank_level": at(0,
					map[string]channel.Key{"/temp": temp.Key()},
				)}, "/tankLevel", "", field("/temp", 0))
				Expect(got.on).To(Equal(map[string]channel.Key{"/temp": 0}))
			},
		)

		It("Should fill a pointer that could stand for one at another path", func(
			ctx SpecContext,
		) {
			stageRead(ctx, "/flow", "/tank_p_v")
			got := fill(ctx, map[string]any{"/level": at(0,
				map[string]channel.Key{"/tank_p_v": temp.Key()},
			)}, "/level", "", field("/tankPV", 0))
			Expect(got.on).To(Equal(map[string]channel.Key{"/tankPV": temp.Key()}))
		})

		It("Should keep the channel that a field holds", func(ctx SpecContext) {
			got := fill(ctx, map[string]any{"/level": at(0, map[string]channel.Key{
				"/temp": ramp.Key(),
			})}, "/level", "", field("/temp", temp.Key()))
			Expect(got.on).To(HaveKeyWithValue("/temp", temp.Key()))
		})

		It("Should not fill a field with the channel of another enabled field", func(
			ctx SpecContext,
		) {
			got := fill(ctx, map[string]any{"/level": at(0, map[string]channel.Key{
				"/ramp": temp.Key(),
			})}, "/level", "", field("/temp", temp.Key()), field("/ramp", 0))
			Expect(got.on).To(Equal(map[string]channel.Key{
				"/temp": temp.Key(), "/ramp": 0,
			}))
		})

		It("Should leave a field whose stored channel is gone", func(ctx SpecContext) {
			got := fill(ctx, map[string]any{"/level": at(0, map[string]channel.Key{
				"/temp": 99999,
			})}, "/level", "", field("/temp", 0))
			Expect(got.on).To(HaveKeyWithValue("/temp", channel.Key(0)))
		})

		It("Should leave the time field with no channel, and take the time from it",
			func(ctx SpecContext) {
				idx := createChannel(ctx, telem.TimestampT)
				stageIndex(ctx, idx, temp)
				ts := field("/ts", 0)
				ts.DataType = telem.TimestampT
				got := fill(ctx, map[string]any{
					"/level": at(idx.Key(), map[string]channel.Key{
						"/ts": idx.Key(), "/temp": temp.Key(),
					}),
				}, "/level", "/ts", ts, field("/temp", 0))
				Expect(got.time).To(Equal("/ts"))
				Expect(got.on).To(Equal(map[string]channel.Key{"/temp": temp.Key()}))
			},
		)

		It("Should leave each field alone when the device's reads do not decode", func(
			ctx SpecContext,
		) {
			got := fill(
				ctx, map[string]any{"/level": "x"}, "/level", "", field("/temp", 0),
			)
			Expect(got.on).To(HaveKeyWithValue("/temp", channel.Key(0)))
			Expect(logs.FilterMessage(
				"dropped the stored channels of an HTTP device that do not decode",
			).All()).To(HaveExactElements(WithTransform(
				func(e observer.LoggedEntry) map[string]any { return e.ContextMap() },
				HaveKeyWithValue("kind", "read"),
			)))
		})
	})

	Describe("Writes", func() {
		// endpoint is a write endpoint of a task before the update.
		type endpoint struct {
			path     string
			channel  channel.Key
			disabled bool
		}
		// fill lifts a write task with eps on a device that stores write, and returns
		// the command channel of each endpoint.
		fill := func(
			ctx context.Context, write map[string]any, eps ...endpoint,
		) []channel.Key {
			GinkgoHelper()
			key := uuid.New()
			cfg := http.WriteConfig{Key: key, Device: new(device.TypedKey(dev.Key))}
			var staged http.InlineWrite
			for _, e := range eps {
				id := uuid.New().String()
				cfg.Endpoints = append(cfg.Endpoints, http.WriteEndpoint{
					Key: id, Disabled: e.disabled,
				})
				staged.Endpoints = append(staged.Endpoints, http.InlineWriteEndpoint{
					Key:    id,
					Method: xhttp.MethodPost,
					Path:   e.path,
					Channel: http.ChannelField{
						Pointer: "/value", DataType: telem.Float64T, Channel: e.channel,
					},
				})
			}
			Expect(gorp.WrapWriter[uuid.UUID, *http.WriteConfig](db).Set(ctx, &cfg)).
				To(Succeed())
			migrate(
				ctx,
				map[string]any{"write": write},
				v5.StagedWriteFieldsKVKey(key),
				staged,
				svc.WriteICDMigration(names, devices),
			)
			var got http.WriteConfig
			Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *http.WriteConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *http.WriteConfig](key)), &got).
				Exec(ctx, db)).To(Succeed())
			out := make([]channel.Key, len(got.Endpoints))
			for i, ep := range got.Endpoints {
				Expect(ep.Message.Bindings).To(HaveLen(1))
				b, ok := ep.Message.Bindings[0].Variant.(icd.ChannelWriteBinding)
				Expect(ok).To(BeTrue())
				out[i] = b.Channel
			}
			return out
		}
		var valve, pump channel.Channel
		BeforeEach(func(ctx SpecContext) {
			valve = createChannel(ctx, telem.Float64T)
			pump = createChannel(ctx, telem.Float64T)
		})

		It("Should fill an endpoint, switched off or not, and keep a held channel",
			func(ctx SpecContext) {
				Expect(fill(ctx, map[string]any{
					"/valve": valve.Key(), "/pump_o_n": pump.Key(), "/held": 99999,
				},
					endpoint{path: "/valve"},
					endpoint{path: "/pumpON", disabled: true},
					endpoint{path: "/held", channel: createChannel(ctx, telem.Float64T).
						Key()},
				)).To(HaveExactElements(
					valve.Key(),
					pump.Key(),
					Not(Or(BeZero(), Equal(channel.Key(99999)))),
				))
			},
		)

		It("Should give the channel of a key that two paths can stand for to neither",
			func(ctx SpecContext) {
				Expect(fill(ctx, map[string]any{"/set_p_v": valve.Key()},
					endpoint{path: "/setPV"}, endpoint{path: "/set_p_v"},
				)).To(Equal([]channel.Key{0, 0}))
			},
		)

		It("Should fill a path that could stand for one that a task reads", func(
			ctx SpecContext,
		) {
			stageRead(ctx, "/set_p_v", "/value")
			Expect(fill(
				ctx, map[string]any{"/set_p_v": valve.Key()}, endpoint{path: "/setPV"},
			)).To(Equal([]channel.Key{valve.Key()}))
		})

		It("Should give the channel of a path to only one enabled endpoint", func(
			ctx SpecContext,
		) {
			Expect(fill(
				ctx,
				map[string]any{"/valve": valve.Key()},
				endpoint{path: "/valve"},
				endpoint{path: "/valve"},
			)).To(Equal([]channel.Key{valve.Key(), 0}))
		})
	})
})
