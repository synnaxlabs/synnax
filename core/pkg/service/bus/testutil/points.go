// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/testutil"
)

// reading holds the keys of an ICD, its one message, and the one field of that message.
type reading struct {
	icd     icd.Key
	message uuid.UUID
	field   uuid.UUID
}

// createReading creates an ICD with one message that has one field.
func createReading(ctx context.Context, services Services) reading {
	ginkgo.GinkgoHelper()
	field := icd.UnsignedBinaryField{
		Key:       uuid.New(),
		Name:      "level",
		Scale:     1,
		BitLength: 8,
		ByteOrder: icd.ByteOrderLittleEndian,
	}
	message := icd.Message{
		Key:  uuid.New(),
		Name: "Reading",
		Payload: icd.Payload{Variant: icd.BinaryPayload{
			Fields: []icd.BinaryField{{Variant: field}},
		}},
	}
	ic := icd.ICD{Name: uuid.New().String(), Messages: []icd.Message{message}}
	gomega.Expect(services.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return services.ICD.NewWriter(tx).Create(ctx, &ic)
	})).To(gomega.Succeed())
	return reading{icd: ic.Key, message: message.Key, field: field.Key}
}

// DescribePoints describes the points of the read and write tasks on a device, which
// Devices.Stores holds in that order. deviceID returns the resource ID of the device
// with a key. open runs before each spec, after the suite setup.
func DescribePoints(
	open func(ctx context.Context) Devices,
	deviceID func(key uuid.UUID) resource.ID,
) bool {
	ginkgo.GinkgoHelper()
	return ginkgo.It("Should return the device for each channel that a task reads or "+
		"writes", func(ctx ginkgo.SpecContext) {
		t := openDeviceTasks(ctx, open(ctx))
		db := t.Services.DB
		r := createReading(ctx, t.Services)
		channels := testutil.MustSucceed(
			channeltestutil.CreateVirtual(ctx, db, t.Services.Channel, 2),
		)
		// A make puts its own demands on the messages of what a task does not skip.
		message := func(binding map[string]any) map[string]any {
			binding["field"] = r.field
			return map[string]any{"message": r.message, "bindings": []any{binding}}
		}
		read, write := t.Stores[0], t.Stores[1]
		readKey := testutil.MustSucceed(t.tasks.Create(ctx, read, msgpack.EncodedJSON{
			"device": t.device,
			"entries": []any{map[string]any{
				"icd":      r.icd,
				"disabled": true,
				"messages": []any{message(map[string]any{"channel": channels[0]})},
			}},
		}))
		writeKey := testutil.MustSucceed(t.tasks.Create(ctx, write, msgpack.EncodedJSON{
			"device": t.device,
			"targets": []any{map[string]any{
				"icd":      r.icd,
				"disabled": true,
				"message": message(map[string]any{
					"type": "channel", "channel": channels[1],
				}),
			}},
		}))
		id := deviceID(t.device)
		gomega.Expect(read.Points(ctx, db, readKey)).To(gomega.Equal([]config.Point{
			{Channel: channels[0], Device: id, Disabled: true},
		}))
		gomega.Expect(write.Points(ctx, db, writeKey)).To(gomega.Equal([]config.Point{
			{Channel: channels[1], Device: id, Disabled: true},
		}))
	})
}

// DescribeSlots describes the names of the channels that a deploy makes for the read
// and write tasks on a device, which Devices.Stores holds in that order. open runs
// before each spec, after the suite setup.
func DescribeSlots(open func(ctx context.Context) Devices) bool {
	ginkgo.GinkgoHelper()
	return ginkgo.It("Should name the new channels of a task after its device", func(
		ctx ginkgo.SpecContext,
	) {
		t := openDeviceTasks(ctx, open(ctx))
		r := createReading(ctx, t.Services)
		name := "Renamed " + t.device.String()
		t.edit(ctx, patch.Set{Path: []string{"name"}, Value: name})
		read, write := t.Stores[0], t.Stores[1]
		readKey := testutil.MustSucceed(t.tasks.Create(ctx, read, msgpack.EncodedJSON{
			"device": t.device,
			"entries": []any{map[string]any{
				"icd": r.icd,
				"messages": []any{map[string]any{
					"message":  r.message,
					"bindings": []any{map[string]any{"field": r.field}},
				}},
			}},
		}))
		writeKey := testutil.MustSucceed(t.tasks.Create(ctx, write, msgpack.EncodedJSON{
			"device": t.device,
			"targets": []any{map[string]any{
				"icd": r.icd,
				"message": map[string]any{
					"message": r.message,
					"bindings": []any{
						map[string]any{"type": "channel", "field": r.field},
					},
				},
			}},
		}))
		prefix := channel.EscapeName(name) + "_1_"
		gomega.Expect(read.Slots(ctx, t.Services.DB, readKey)).To(
			gomega.HaveExactElements(gomega.HaveField("Default", prefix+"level")),
		)
		gomega.Expect(write.Slots(ctx, t.Services.DB, writeKey)).To(
			gomega.HaveExactElements(gomega.HaveField("Default", prefix+"level_cmd")),
		)
	})
}
