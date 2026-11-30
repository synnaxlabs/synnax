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
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Actions", func() {
	var (
		db     *gorp.DB
		labels *label.Service
		svc    *status.Service
		rec    *Recorder[status.Key, status.Action]
		stored status.Status[any]
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		labels = MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		svc = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		rec = &Recorder[status.Key, status.Action]{}
		DeferCleanup(svc.Actions().OnChange(rec.Record))
		stored = status.Status[any]{
			Name:    "Pump",
			Variant: status.VariantSuccess,
			Message: "Pump running",
			Time:    telem.SecondTS,
			Details: map[string]any{"rpm": 1200.0},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Set(ctx, &stored)
		})).To(Succeed())
	})
	// sets returns the statuses that the recorded create actions carry, decoded from
	// the JSON that the action channel sends.
	sets := func() []status.Status[any] {
		GinkgoHelper()
		var out []status.Status[any]
		for _, f := range rec.Snapshot() {
			for _, a := range f.Actions {
				Expect(a.Type).To(Equal(status.ActionTypeCreate))
				var s status.Status[any]
				Expect(json.Unmarshal(MustSucceed(json.Marshal(a.Create.Status)), &s)).
					To(Succeed())
				out = append(out, s)
			}
		}
		return out
	}

	It("Should attach a create that holds the stored status", func() {
		Expect(sets()).To(Equal([]status.Status[any]{stored}))
	})

	It("Should attach a create of the status a label delete leaves", func(
		ctx SpecContext,
	) {
		l := label.Label{Name: "Critical", Color: labelColor}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := labels.NewWriter(tx).Create(ctx, &l); err != nil {
				return err
			}
			return svc.NewWriter(tx).AddLabels(ctx, stored.Key, []label.Key{l.Key})
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return labels.NewWriter(tx).Delete(ctx, l.Key)
		})).To(Succeed())
		expected := stored
		expected.Labels = []label.Key{}
		got := sets()
		Expect(got[len(got)-1]).To(Equal(expected))
	})

	It("Should attach a create that holds the renamed status", func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Rename(ctx, stored.Key, "Valve")
		})).To(Succeed())
		renamed := stored
		renamed.Name = "Valve"
		Expect(sets()).To(Equal([]status.Status[any]{stored, renamed}))
	})

	It("Should attach a create that holds the labeled status", func(ctx SpecContext) {
		l := label.Label{Name: "Critical", Color: labelColor}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := labels.NewWriter(tx).Create(ctx, &l); err != nil {
				return err
			}
			return svc.NewWriter(tx).AddLabels(ctx, stored.Key, []label.Key{l.Key})
		})).To(Succeed())
		labeled := stored
		labeled.Labels = []label.Key{l.Key}
		Expect(sets()).To(Equal([]status.Status[any]{stored, labeled}))
	})

	It("Should reject a create when reduced", func() {
		Expect(status.Reduce(
			stored,
			status.NewCreateAction(status.CreatePayload{Status: stored}),
		)).Error().To(MatchError(validate.ErrValidation))
	})

	Describe("Apply", func() {
		rename := status.NewSetAction(status.SetPayload{
			Path:  []string{"name"},
			Value: "Valve",
		})

		It("Should store the result and attach the actions", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).WithDispatchKey("dk").
					Apply(ctx, stored.Key, rename)
			})).To(Succeed())
			var got status.Status[any]
			Expect(svc.NewRetrieve[any]().
				Where(status.MatchKeys[any](stored.Key)).
				Entry(&got).
				Exec(ctx, db)).To(Succeed())
			Expect(got.Name).To(Equal("Valve"))
			Expect(got.Details).To(HaveKeyWithValue("rpm", 1200.0))
			frames := rec.Snapshot()
			last := frames[len(frames)-1]
			Expect(last.DispatchKey).To(Equal("dk"))
			Expect(last.Actions).To(Equal([]status.Action{rename}))
		})

		It("Should reject a path that is not patched", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Apply(
					ctx,
					stored.Key,
					status.NewSetAction(status.SetPayload{
						Path:  []string{"message"},
						Value: "Pump stopped",
					}),
				)
			})).To(MatchError(validate.ErrValidation))
		})

		It("Should return not found for a missing status", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Apply(ctx, "missing", rename)
			})).To(MatchError(query.ErrNotFound))
		})
	})
})

// labelColor is the color of the labels that the specs create.
var labelColor = servicecolor.Ref{Variant: servicecolor.FixedRef{}}
