// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package status_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Pending", func() {
	It("Should return an info status that waits for the Driver", func() {
		owner := resource.ID{Type: resource.TypeNIDevice, Key: "dev"}
		start := telem.Now()
		s := status.Pending(owner, "details")
		Expect(s.Owner).To(Equal(&owner))
		Expect(s.Variant).To(Equal(status.VariantInfo))
		Expect(s.Message).To(Equal("Waiting for the Driver"))
		Expect(s.Details).To(Equal("details"))
		Expect(s.Time).To(BeNumerically(">=", start))
	})
})

var _ = Describe("NewPendingMigration", func() {
	DescribeTable("Should migrate a stored status",
		func(
			ctx SpecContext,
			owner resource.Type,
			variant status.Variant,
			message string,
			wantVariant status.Variant,
			wantMessage string,
		) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(db.Run)
			MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
			statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
			stored := status.Status[any]{
				Key:     "dev-status",
				Owner:   &resource.ID{Type: owner, Key: "dev"},
				Time:    telem.Now(),
				Variant: variant,
				Message: message,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return statuses.NewMigrationWriter(tx).Set(ctx, &stored)
			})).To(Succeed())
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:        db,
				Namespace: "NIDevice",
				Migrations: []gorp.Migration{
					statuses.NewPendingMigration("pending", resource.TypeNIDevice),
				},
			})).To(Succeed())
			var got status.Status[any]
			Expect(statuses.NewRetrieve[any]().
				Where(status.MatchKeys[any](stored.Key)).
				Entry(&got).
				Exec(ctx, db)).To(Succeed())
			Expect(got.Variant).To(Equal(wantVariant))
			Expect(got.Message).To(Equal(wantMessage))
		},
		Entry(
			"of the placeholder",
			resource.TypeNIDevice,
			status.VariantWarning,
			"Status unknown",
			status.VariantInfo,
			"Waiting for the Driver",
		),
		Entry(
			"of another resource type",
			resource.TypeNIChassis,
			status.VariantWarning,
			"Status unknown",
			status.VariantWarning,
			"Status unknown",
		),
		Entry(
			"of a warning from the Driver",
			resource.TypeNIDevice,
			status.VariantWarning,
			"Device disconnected",
			status.VariantWarning,
			"Device disconnected",
		),
	)
})
