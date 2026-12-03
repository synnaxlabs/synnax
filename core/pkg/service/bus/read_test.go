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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
)

var _ = Describe("Reads", func() {
	It("Should give the framed read of each entry at its path", func() {
		first, second := uuid.New(), uuid.New()
		rm := icd.ReadMessage{
			Message:  uuid.New(),
			Bindings: []icd.ReadBinding{{Field: uuid.New(), Channel: 2}},
		}
		Expect(bus.Reads([]bus.ReadEntry{
			{ICD: first},
			{ICD: second, Messages: []icd.ReadMessage{rm}},
		})).To(Equal([]read.Read{
			{Path: []string{"entries", "0"}, ICD: first, Framed: true},
			{
				Path:     []string{"entries", "1"},
				ICD:      second,
				Messages: []icd.ReadMessage{rm},
				Framed:   true,
			},
		}))
	})

	It("Should skip a disabled entry and keep the path of each other entry", func() {
		first, second := uuid.New(), uuid.New()
		Expect(bus.Reads([]bus.ReadEntry{
			{ICD: first, Disabled: true},
			{ICD: second},
		})).To(Equal([]read.Read{
			{Path: []string{"entries", "1"}, ICD: second, Framed: true},
		}))
	})
})

var _ = Describe("DetachEntries", func() {
	var (
		ts, temp, state icd.FieldKey
		status          icd.Message
		ic              icd.ICD
		resolver        read.Resolver
	)
	floatField := func(key icd.FieldKey) icd.JSONField {
		return icd.JSONField{Variant: icd.FloatJSONField{
			JSONBaseField: icd.JSONBaseField{Key: key, Name: key.String(), Scale: 1},
		}}
	}
	// withFields sets the fields of status in ic to fields.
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
	// reading returns a read of status that binds each of fields, indexed by ts.
	reading := func(fields ...icd.FieldKey) icd.ReadMessage {
		rm := icd.ReadMessage{Message: status.Key, Index: new(ts)}
		for i, f := range fields {
			rm.Bindings = append(rm.Bindings, icd.ReadBinding{
				Field:   f,
				Channel: channel.Key(i + 1),
			})
		}
		return rm
	}
	// entry returns an entry of ic that reads msgs.
	entry := func(msgs ...icd.ReadMessage) bus.ReadEntry {
		return bus.ReadEntry{ICD: ic.Key, Messages: msgs}
	}
	BeforeEach(func() {
		ts, temp, state = uuid.New(), uuid.New(), uuid.New()
		status = icd.Message{Key: uuid.New(), Name: "Status"}
		ic = icd.ICD{Key: uuid.New(), Name: "Plant", Messages: []icd.Message{status}}
		withFields(ts, temp, state)
		resolver = read.NewResolver(icdSvc, nil)
	})

	It("Should leave entries that fit their ICD", func(ctx SpecContext) {
		store(ctx)
		entries := []bus.ReadEntry{entry(reading(ts, temp))}
		before := entries[0]
		Expect(bus.DetachEntries(ctx, db, resolver, entries)).To(BeFalse())
		Expect(entries).To(HaveExactElements(Equal(before)))
	})

	It("Should drop the bindings of fields that the message lacks", func(
		ctx SpecContext,
	) {
		withFields(ts, state)
		store(ctx)
		entries := []bus.ReadEntry{entry(reading(ts, temp, state))}
		Expect(bus.DetachEntries(ctx, db, resolver, entries)).To(BeTrue())
		Expect(entries[0].Messages).To(HaveExactElements(HaveField(
			"Bindings",
			HaveExactElements(HaveField("Field", ts), HaveField("Field", state)),
		)))
	})

	It("Should clear an index that names a field that the message lacks", func(
		ctx SpecContext,
	) {
		withFields(temp)
		store(ctx)
		entries := []bus.ReadEntry{entry(reading(temp))}
		Expect(bus.DetachEntries(ctx, db, resolver, entries)).To(BeTrue())
		Expect(
			entries[0].Messages,
		).To(HaveExactElements(HaveField("Index", BeNil())))
	})

	It("Should leave a read whose message the ICD lacks", func(ctx SpecContext) {
		store(ctx)
		gone := icd.ReadMessage{
			Message:  uuid.New(),
			Bindings: []icd.ReadBinding{{Field: temp, Channel: 1}},
		}
		entries := []bus.ReadEntry{entry(gone, reading(temp))}
		Expect(bus.DetachEntries(ctx, db, resolver, entries)).To(BeFalse())
		Expect(entries[0].Messages).To(HaveExactElements(
			Equal(gone),
			HaveField("Message", status.Key),
		))
	})

	It("Should keep a read that loses its last binding", func(ctx SpecContext) {
		withFields(ts)
		store(ctx)
		entries := []bus.ReadEntry{entry(reading(temp))}
		Expect(bus.DetachEntries(ctx, db, resolver, entries)).To(BeTrue())
		Expect(entries[0].Messages).To(HaveExactElements(
			HaveField("Bindings", BeEmpty()),
		))
	})

	It("Should skip an entry whose ICD does not exist", func(ctx SpecContext) {
		withFields(ts)
		entries := []bus.ReadEntry{entry(reading(temp))}
		Expect(bus.DetachEntries(ctx, db, resolver, entries)).To(BeFalse())
		Expect(entries[0].Messages[0].Bindings).To(HaveLen(1))
	})
})
