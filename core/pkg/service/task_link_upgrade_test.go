// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"encoding/hex"
	"os"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt"
	mqttv2 "github.com/synnaxlabs/synnax/pkg/service/mqtt/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskv4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
)

// A 0.62 ICD edit kept the bindings of a read task to the fields it deleted, and 0.62
// let a read bind a scaled field to an integer channel. Each spec stores an mqtt_read
// task as a 0.62 Core left it, then starts this Core on the store.
var _ = Describe("Task link upgrade", func() {
	const (
		taskName          = "Plant"
		reportMessage     = "Removed deleted fields from the task"
		reportDescription = "The ICD of this task no longer holds some fields that " +
			"the task used, so the upgrade removed them from the task. Open the task, " +
			"and add a field for each channel that still needs data."
		unfitMessage = "Task cannot start"
	)
	var (
		// The status message of plant_a.hex, and two of its fields: temp, a float, and
		// count, an integer with scale 2 and offset 1.
		statusMessage = uuid.MustParse("1c06eaa9-c3b4-4241-85b6-85ca6299094c")
		temp          = uuid.MustParse("d8e644fd-5b00-47f5-8605-99d35d4d45c2")
		count         = uuid.MustParse("08660ed6-2d0f-44e7-a1cb-de2a015be1e9")
		// removed is a field that plant_a.hex does not hold.
		removed = uuid.MustParse("00000000-0000-4000-8000-0000000000aa")
	)

	// upgraded is a Core started on a store that a 0.62 Core left, and the key of its
	// task.
	type upgraded struct {
		layer *service.Layer
		db    *gorp.DB
		key   task.Key
	}

	// channels are the channels that a 0.62 Console made for the bindings of a read.
	type channels struct{ temp, count, spare icdv0.ReadBinding }

	// storeReleasedICD stores the ICD that a core/v0.62.0 Core stored in plant_a.hex,
	// and returns its key.
	storeReleasedICD := func(ctx context.Context, db *gorp.DB) icdv0.Key {
		GinkgoHelper()
		raw := MustSucceed(
			os.ReadFile("icd/testdata/released/v0.62.0/plant_a.hex"),
		)
		b := MustSucceed(hex.DecodeString(strings.ReplaceAll(string(raw), "\n", "")))
		var ic icdv0.ICD
		Expect(orc.Codec.Decode(b, &ic)).To(Succeed())
		Expect(gorp.WrapWriter[icdv0.Key, *icdv0.ICD](db).Set(ctx, &ic)).To(Succeed())
		return ic.Key
	}

	// upgrade stores the ICD of plant_a.hex, an mqtt_read task, and its read config
	// with the bindings that bind returns, as a 0.62 Core left them, then starts this
	// Core on the store.
	upgrade := func(
		ctx context.Context,
		disabled bool,
		bind func(chs channels) []icdv0.ReadBinding,
	) upgraded {
		GinkgoHelper()
		node := testutil.NewNode(ctx)
		db := node.DB
		markTaskChain(ctx, db, "v62_task_drop_snapshot")
		markApplied(ctx, db, types.Name[mqttv2.ReadConfig](), "v62_mqtt_read_icd")
		stored := storeV062(
			ctx,
			node,
			[]string{"plant_temp", "plant_count", "plant_spare"},
			func(cs []channelv1.Channel) {
				cs[0].DataType = telem.Float64T
				cs[1].DataType = telem.Int64T
				cs[2].DataType = telem.Float64T
			},
		)
		binding := func(c channelv1.Channel) icdv0.ReadBinding {
			return icdv0.ReadBinding{Channel: c.Key()}
		}
		ic := storeReleasedICD(ctx, db)
		cfg := mqttv2.ReadConfig{
			Entries: []mqttv2.ReadEntry{{
				Variant: mqttv2.PlainReadEntry{
					BaseReadEntry: mqttv2.BaseReadEntry{Key: "e1", Disabled: disabled},
					Topic:         "plant/status",
					ICD:           ic,
					Messages: []icdv0.ReadMessage{{
						Message: statusMessage,
						Bindings: bind(channels{
							temp:  binding(stored[0]),
							count: binding(stored[1]),
							spare: binding(stored[2]),
						}),
					}},
				},
			}},
			Key: uuid.New(),
		}
		Expect(gorp.WrapWriter[uuid.UUID, *mqttv2.ReadConfig](db).Set(ctx, &cfg)).
			To(Succeed())
		Expect(gorp.WrapWriter[taskv4.Key, *taskv4.Task](db).Set(ctx, &taskv4.Task{
			Key:  cfg.Key,
			Name: taskName,
			Type: "mqtt_read",
		})).To(Succeed())
		return upgraded{
			layer: MustOpenContext(svclayer.Open(ctx, node)),
			db:    db,
			key:   cfg.Key,
		}
	}

	// field returns b bound to the field with key f.
	field := func(b icdv0.ReadBinding, f uuid.UUID) icdv0.ReadBinding {
		b.Field = f
		return b
	}

	// bindings returns the fields that the stored config of the task of u binds.
	bindings := func(ctx context.Context, u upgraded) []uuid.UUID {
		GinkgoHelper()
		var cfg mqtt.ReadConfig
		Expect(gorp.BindValue(gorp.NewRetrieve[uuid.UUID, *mqtt.ReadConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *mqtt.ReadConfig](u.key)), &cfg).
			Exec(ctx, u.db)).To(Succeed())
		entry, ok := cfg.Entries[0].Variant.(mqtt.PlainReadEntry)
		plain := MustBeOK(entry, ok)
		fields := make([]uuid.UUID, len(plain.Messages[0].Bindings))
		for i, b := range plain.Messages[0].Bindings {
			fields[i] = b.Field
		}
		return fields
	}

	statuses := func(ctx context.Context, u upgraded) []status.Status[any] {
		GinkgoHelper()
		var all []status.Status[any]
		Expect(u.layer.Status.NewRetrieve[any]().Entries(&all).Exec(ctx, u.db)).
			To(Succeed())
		return all
	}

	// reports returns the statuses with no owner that name the task.
	reports := func(ctx context.Context, u upgraded) []status.Status[any] {
		GinkgoHelper()
		var named []status.Status[any]
		for _, s := range statuses(ctx, u) {
			if s.Owner == nil && s.Name == taskName {
				named = append(named, s)
			}
		}
		return named
	}

	// taskMessage returns the message of the status of the task of u, or "" when the
	// task has none.
	taskMessage := func(ctx context.Context, u upgraded) string {
		GinkgoHelper()
		id := task.Task{Key: u.key}.ResourceID()
		for _, s := range statuses(ctx, u) {
			if s.Owner != nil && *s.Owner == id {
				return s.Message
			}
		}
		return ""
	}

	// hashed reports whether the stored hash of the task of u is the hash of its stored
	// config.
	hashed := func(ctx context.Context, u upgraded) bool {
		GinkgoHelper()
		var t task.Task
		Expect(gorp.BindValue(gorp.NewRetrieve[task.Key, *task.Task]().
			Where(gorp.MatchKeys[task.Key, *task.Task](u.key)), &t).
			Exec(ctx, u.db)).To(Succeed())
		return t.ConfigHash == MustSucceed(u.layer.MQTT.Read.Hash(ctx, u.db, u.key))
	}

	DescribeTable("Should repair the links of the task at the start, and report them",
		func(
			ctx SpecContext,
			disabled bool,
			bind func(chs channels) []icdv0.ReadBinding,
			kept []uuid.UUID,
			reported bool,
			unfit bool,
		) {
			u := upgrade(ctx, disabled, bind)
			Expect(bindings(ctx, u)).To(Equal(kept))
			Expect(hashed(ctx, u)).To(BeTrue())
			if reported {
				Expect(reports(ctx, u)).To(HaveExactElements(SatisfyAll(
					HaveField("Variant", status.VariantWarning),
					HaveField("Message", reportMessage),
					HaveField("Description", reportDescription),
				)))
			} else {
				Expect(reports(ctx, u)).To(BeEmpty())
			}
			if unfit {
				Expect(taskMessage(ctx, u)).To(Equal(unfitMessage))
			} else {
				Expect(taskMessage(ctx, u)).ToNot(Equal(unfitMessage))
			}
			before := statuses(ctx, u)
			Expect(u.layer.Task.SyncConfigs(ctx)).To(Succeed())
			Expect(bindings(ctx, u)).To(Equal(kept))
			Expect(statuses(ctx, u)).To(Equal(before))
		},
		Entry("removing a binding of a field that the ICD no longer holds",
			false,
			func(chs channels) []icdv0.ReadBinding {
				return []icdv0.ReadBinding{
					field(chs.temp, temp),
					field(chs.spare, removed),
				}
			},
			[]uuid.UUID{temp},
			true,
			false,
		),
		Entry("removing the same binding from a disabled entry",
			true,
			func(chs channels) []icdv0.ReadBinding {
				return []icdv0.ReadBinding{
					field(chs.temp, temp),
					field(chs.spare, removed),
				}
			},
			[]uuid.UUID{temp},
			true,
			false,
		),
		Entry("keeping a scaled field bound to an integer channel, which cannot start",
			false,
			func(chs channels) []icdv0.ReadBinding {
				return []icdv0.ReadBinding{
					field(chs.temp, temp),
					field(chs.count, count),
				}
			},
			[]uuid.UUID{temp, count},
			false,
			true,
		),
		Entry("removing a binding of a field that the ICD no longer holds from a task "+
			"that cannot start",
			false,
			func(chs channels) []icdv0.ReadBinding {
				return []icdv0.ReadBinding{
					field(chs.temp, temp),
					field(chs.count, count),
					field(chs.spare, removed),
				}
			},
			[]uuid.UUID{temp, count},
			true,
			true,
		),
		Entry("leaving a task whose links all hold",
			false,
			func(chs channels) []icdv0.ReadBinding {
				return []icdv0.ReadBinding{field(chs.temp, temp)}
			},
			[]uuid.UUID{temp},
			false,
			false,
		),
	)
})
