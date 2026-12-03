// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bus_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/bus"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
)

var _ = Describe("Writes", func() {
	wm := icd.WriteMessage{
		Message: uuid.New(),
		Bindings: []icd.WriteBinding{{Variant: icd.ChannelWriteBinding{
			WriteBaseBinding: icd.WriteBaseBinding{Field: uuid.New()},
			Channel:          2,
		}}},
	}

	It("Should give the framed write of each target at its path", func() {
		first, second := uuid.New(), uuid.New()
		Expect(bus.Writes([]bus.WriteTarget{
			{ICD: first, Message: wm},
			{ICD: second, Message: wm},
		})).To(Equal([]write.Write{
			{Path: []string{"targets", "0"}, ICD: first, Message: wm, Framed: true},
			{Path: []string{"targets", "1"}, ICD: second, Message: wm, Framed: true},
		}))
	})

	It("Should skip a disabled target and keep the path of each other target", func() {
		first, second := uuid.New(), uuid.New()
		Expect(bus.Writes([]bus.WriteTarget{
			{ICD: first, Message: wm, Disabled: true},
			{ICD: second, Message: wm},
		})).To(Equal([]write.Write{
			{Path: []string{"targets", "1"}, ICD: second, Message: wm, Framed: true},
		}))
	})
})

var _ = Describe("DetachTargets", func() {
	var (
		value, unit icd.FieldKey
		ic          icd.ICD
		wm          icd.WriteMessage
		resolver    write.Resolver
	)
	floatField := func(key icd.FieldKey) icd.JSONField {
		return icd.JSONField{Variant: icd.FloatJSONField{
			JSONBaseField: icd.JSONBaseField{Key: key, Name: key.String(), Scale: 1},
		}}
	}
	// withFields sets the fields of the message of ic to fields.
	withFields := func(fields ...icd.FieldKey) {
		jf := make([]icd.JSONField, len(fields))
		for i, f := range fields {
			jf[i] = floatField(f)
		}
		ic.Messages[0].Payload = icd.Payload{Variant: icd.JSONPayload{Fields: jf}}
	}
	// store creates ic in the suite's database.
	store := func(ctx context.Context) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdSvc.NewWriter(tx).Create(ctx, &ic)
		})).To(Succeed())
	}
	target := func() bus.WriteTarget { return bus.WriteTarget{ICD: ic.Key, Message: wm} }
	BeforeEach(func() {
		value, unit = uuid.New(), uuid.New()
		ic = icd.ICD{
			Key:      uuid.New(),
			Name:     "Plant",
			Messages: []icd.Message{{Key: uuid.New(), Name: "Setpoint"}},
		}
		withFields(value, unit)
		wm = icd.WriteMessage{
			Message: ic.Messages[0].Key,
			Bindings: []icd.WriteBinding{
				{Variant: icd.ChannelWriteBinding{
					WriteBaseBinding: icd.WriteBaseBinding{Field: value},
					Channel:          1,
				}},
				{Variant: icd.ValueWriteBinding{
					WriteBaseBinding: icd.WriteBaseBinding{Field: unit},
				}},
			},
		}
		resolver = write.NewResolver(icdSvc, nil)
	})

	It("Should leave a target that fits its ICD", func(ctx SpecContext) {
		store(ctx)
		targets := []bus.WriteTarget{target()}
		Expect(bus.DetachTargets(ctx, db, resolver, targets)).To(BeFalse())
		Expect(targets[0].Message.Bindings).To(HaveLen(2))
	})

	It("Should drop the binding of a field that the message lacks", func(
		ctx SpecContext,
	) {
		withFields(value)
		store(ctx)
		targets := []bus.WriteTarget{target()}
		Expect(bus.DetachTargets(ctx, db, resolver, targets)).To(BeTrue())
		Expect(targets[0].Message.Bindings).To(HaveExactElements(
			HaveField("Variant", HaveField("Field", value)),
		))
	})

	It("Should leave a target whose message the ICD lacks", func(ctx SpecContext) {
		store(ctx)
		wm.Message = uuid.New()
		targets := []bus.WriteTarget{target()}
		Expect(bus.DetachTargets(ctx, db, resolver, targets)).To(BeFalse())
		Expect(targets[0].Message.Bindings).To(HaveLen(2))
	})

	It("Should skip a target whose ICD does not exist", func(ctx SpecContext) {
		withFields(value)
		targets := []bus.WriteTarget{target()}
		Expect(bus.DetachTargets(ctx, db, resolver, targets)).To(BeFalse())
		Expect(targets[0].Message.Bindings).To(HaveLen(2))
	})
})
