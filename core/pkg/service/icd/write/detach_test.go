// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	xhttp "github.com/synnaxlabs/x/http"
)

var _ = Describe("Detach", func() {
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
	withFields := func(fields ...icd.FieldKey) {
		jf := make([]icd.JSONField, len(fields))
		for i, f := range fields {
			jf[i] = floatField(f)
		}
		ic.Messages[0].Payload = icd.Payload{Variant: icd.JSONPayload{Fields: jf}}
	}
	store := func(ctx context.Context) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdSvc.NewWriter(tx).Create(ctx, &ic)
		})).To(Succeed())
	}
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

	Describe("DetachEach", func() {
		// item is a config part that sends a message of ic when it holds one.
		type item struct {
			name string
			wm   *icd.WriteMessage
		}
		of := func(it item) (icd.Key, icd.WriteMessage, bool) {
			if it.wm == nil {
				return icd.Key{}, icd.WriteMessage{}, false
			}
			return ic.Key, *it.wm, true
		}
		with := func(it item, wm icd.WriteMessage) item {
			it.wm = &wm
			return it
		}

		It("Should write the detached message back through with, and leave an "+
			"item that of skips", func(ctx SpecContext) {
			withFields(value)
			store(ctx)
			items := []item{{name: "a", wm: &wm}, {name: "b"}}
			Expect(write.DetachEach(ctx, db, resolver, items, of, with)).To(BeTrue())
			Expect(items[0].name).To(Equal("a"))
			Expect(items[0].wm.Bindings).To(HaveExactElements(
				HaveField("Variant", HaveField("Field", value)),
			))
			Expect(items[1]).To(Equal(item{name: "b"}))
		})

		It("Should keep a binding of a parameter of the HTTP request of the message",
			func(ctx SpecContext) {
				withFields(value)
				param := uuid.New()
				ic.Messages[0].HTTP = &icd.HTTPRequest{
					Method: xhttp.MethodPut,
					Path:   "/setpoint",
					Parameters: []icd.HTTPParameter{{
						Key:      param,
						Name:     "units",
						Location: icd.HTTPParameterLocationQuery,
					}},
				}
				store(ctx)
				wm.Bindings[1] = icd.WriteBinding{Variant: icd.ValueWriteBinding{
					WriteBaseBinding: icd.WriteBaseBinding{Field: param},
					Value: icd.WriteValue{
						Variant: icd.StringWriteValue{Value: "si"},
					},
				}}
				items := []item{{wm: &wm}}
				Expect(write.DetachEach(ctx, db, resolver, items, of, with)).
					To(BeFalse())
				Expect(items[0].wm.Bindings).To(HaveLen(2))
			},
		)

		It("Should drop a disabled binding of a field that is gone", func(
			ctx SpecContext,
		) {
			withFields(value)
			store(ctx)
			wm.Bindings, wm.DisabledBindings = wm.Bindings[:1], wm.Bindings[1:]
			items := []item{{wm: &wm}}
			Expect(write.DetachEach(ctx, db, resolver, items, of, with)).To(BeTrue())
			Expect(items[0].wm.Bindings).To(HaveLen(1))
			Expect(items[0].wm.DisabledBindings).To(BeEmpty())
		})

		It("Should report no change when of skips every item", func(ctx SpecContext) {
			items := []item{{name: "a"}}
			Expect(write.DetachEach(ctx, db, resolver, items, of, with)).To(BeFalse())
		})

		It("Should not change the message that of returned", func(ctx SpecContext) {
			withFields(value)
			store(ctx)
			items := []item{{wm: &wm}}
			Expect(write.DetachEach(ctx, db, resolver, items, of, with)).To(BeTrue())
			Expect(wm.Bindings).To(HaveLen(2))
		})

		It("Should leave a message that fits its ICD", func(ctx SpecContext) {
			store(ctx)
			items := []item{{wm: &wm}}
			Expect(write.DetachEach(ctx, db, resolver, items, of, with)).To(BeFalse())
			Expect(items[0].wm.Bindings).To(HaveLen(2))
		})

		It("Should leave a message that the ICD lacks", func(ctx SpecContext) {
			store(ctx)
			wm.Message = uuid.New()
			items := []item{{wm: &wm}}
			Expect(write.DetachEach(ctx, db, resolver, items, of, with)).To(BeFalse())
			Expect(items[0].wm.Bindings).To(HaveLen(2))
		})

		It("Should keep a binding that names no field, for the check to report", func(
			ctx SpecContext,
		) {
			withFields(value)
			store(ctx)
			wm.Bindings = append(wm.Bindings, icd.WriteBinding{
				Variant: icd.ChannelWriteBinding{
					WriteBaseBinding: icd.WriteBaseBinding{Field: uuid.Nil()},
					Channel:          2,
				},
			})
			items := []item{{wm: &wm}}
			Expect(write.DetachEach(ctx, db, resolver, items, of, with)).To(BeTrue())
			Expect(items[0].wm.Bindings).To(HaveExactElements(
				HaveField("Variant", HaveField("Field", value)),
				HaveField("Variant", HaveField("Field", uuid.Nil())),
			))
		})

		It("Should skip an item whose ICD does not exist", func(ctx SpecContext) {
			withFields(value)
			items := []item{{wm: &wm}}
			Expect(write.DetachEach(ctx, db, resolver, items, of, with)).To(BeFalse())
			Expect(items[0].wm.Bindings).To(HaveLen(2))
		})
	})
})
