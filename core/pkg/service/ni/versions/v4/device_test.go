// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	"context"
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/successor"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

const legacyKey = "01A2B3C4"

var successorKey = uuid.New()

func createSuccessor(ctx context.Context, tx gorp.Tx) {
	GinkgoHelper()
	Expect(successor.Set(ctx, tx, legacyKey, resource.ID{
		Type: resource.TypeNIDevice,
		Key:  successorKey.String(),
	})).To(Succeed())
}

func migrateDigitalRead(
	ctx context.Context,
	old v3.DigitalReadConfig,
	id *resource.ID,
) *gorp.DB {
	GinkgoHelper()
	db := DeferClose(gorp.Wrap(memkv.New()))
	MustSucceed(gorp.OpenTable(
		ctx,
		gorp.TableConfig[uuid.UUID, v3.DigitalReadConfig]{DB: db},
	))
	Expect(gorp.NewCreate[uuid.UUID, v3.DigitalReadConfig]().
		Entry(&old).Exec(ctx, db)).To(Succeed())
	if id != nil {
		Expect(successor.Set(ctx, db, legacyKey, *id)).
			To(Succeed())
	}
	Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
		Instrumentation: alamos.New("test"),
		DB:              db,
		Namespace:       "ni_digital_read_config",
		Migrations:      []gorp.Migration{v4.DigitalReadMigration},
	})).To(Succeed())
	return db
}

var _ = Describe("Device rekeying", func() {
	It("Should replace each channel's legacy device key with its NI device",
		func(ctx SpecContext) {
			got, _ := runStored[v3.CounterReadConfig, v4.CounterReadConfig](
				ctx,
				"ni_counter_read_config",
				v4.CounterReadMigration,
				v3.CounterReadConfig{
					Key: uuid.New(),
					Channels: []v3.CIChannel{{Variant: v3.CIFrequencyChannel{
						BaseCIChannel: v3.BaseCIChannel{Key: "f", Device: legacyKey},
						CustomScale:   noScale,
						MeasTime:      0.001,
					}}},
				},
			)
			ch, ok := got.Channels[0].Variant.(v4.CIFrequencyChannel)
			Expect(ok).To(BeTrue())
			Expect(ch.Device).To(Equal(successorKey))
			Expect(ch.Key).To(Equal("f"))
		},
	)

	It("Should replace a task's legacy device key with its NI device",
		func(ctx SpecContext) {
			old := v3.DigitalReadConfig{Key: uuid.New(), Device: legacyKey}
			db := migrateDigitalRead(ctx, old, &resource.ID{
				Type: resource.TypeNIDevice,
				Key:  successorKey.String(),
			})
			var got v4.DigitalReadConfig
			Expect(gorp.NewRetrieve[uuid.UUID, v4.DigitalReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, v4.DigitalReadConfig](old.Key)).
				Entry(&got).Exec(ctx, db)).To(Succeed())
			Expect(got.Device).To(Equal(successorKey))
		},
	)

	DescribeTable("Should quarantine a config whose device has no NI device",
		func(ctx SpecContext, id *resource.ID) {
			old := v3.DigitalReadConfig{
				Key:      uuid.New(),
				Device:   legacyKey,
				Channels: []v3.DIChannel{{Key: "di", Port: 1, Line: 2}},
			}
			db := migrateDigitalRead(ctx, old, id)
			var got v4.DigitalReadConfig
			Expect(gorp.NewRetrieve[uuid.UUID, v4.DigitalReadConfig]().
				Where(gorp.MatchKeys[uuid.UUID, v4.DigitalReadConfig](old.Key)).
				Entry(&got).Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			b, closer := MustSucceed2(db.Get(v4.QuarantinedConfigKVKey(old.Key)))
			defer func() { Expect(closer.Close()).To(Succeed()) }()
			var staged v3.DigitalReadConfig
			Expect(json.Unmarshal(b, &staged)).To(Succeed())
			Expect(staged).To(Equal(old))
		},
		Entry("no successor", nil),
		Entry("a chassis successor", &resource.ID{
			Type: resource.TypeNIChassis,
			Key:  uuid.New().String(),
		}),
	)
})
