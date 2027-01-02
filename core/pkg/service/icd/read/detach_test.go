// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Detach", func() {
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
	// reading returns a read of status that binds each of fields, timed by ts.
	reading := func(fields ...icd.FieldKey) icd.ReadMessage {
		rm := icd.ReadMessage{Message: status.Key, Time: new(ts)}
		for i, f := range fields {
			rm.Bindings = append(rm.Bindings, icd.ReadBinding{
				Field:   f,
				Channel: channel.Key(i + 1),
			})
		}
		return rm
	}
	BeforeEach(func() {
		ts, temp, state = uuid.New(), uuid.New(), uuid.New()
		status = icd.Message{Key: uuid.New(), Name: "Status"}
		ic = icd.ICD{Key: uuid.New(), Name: "Plant", Messages: []icd.Message{status}}
		withFields(ts, temp, state)
		resolver = read.NewResolver(icdSvc, nil)
	})

	Describe("DetachEach", func() {
		// item is a config part that reads ic when it holds reads.
		type item struct {
			name  string
			reads []icd.ReadMessage
		}
		of := func(it item) (icd.Key, []icd.ReadMessage, bool) {
			return ic.Key, it.reads, it.reads != nil
		}
		with := func(it item, msgs []icd.ReadMessage) item {
			it.reads = msgs
			return it
		}

		It("Should write the detached reads back through with, and leave an item "+
			"that of skips", func(ctx SpecContext) {
			withFields(ts)
			store(ctx)
			items := []item{
				{name: "a", reads: []icd.ReadMessage{reading(ts, temp)}},
				{name: "b"},
			}
			Expect(read.DetachEach(ctx, db, resolver, items, of, with)).To(BeTrue())
			Expect(items[0].name).To(Equal("a"))
			Expect(items[0].reads[0].Bindings).To(HaveExactElements(
				HaveField("Field", ts),
			))
			Expect(items[1]).To(Equal(item{name: "b"}))
		})

		It("Should drop a disabled binding of a field that is gone", func(
			ctx SpecContext,
		) {
			withFields(ts, state)
			store(ctx)
			rm := reading(ts)
			rm.DisabledBindings = []icd.ReadBinding{
				{Field: temp, Channel: 2}, {Field: state, Channel: 3},
			}
			items := []item{{reads: []icd.ReadMessage{rm}}}
			Expect(read.DetachEach(ctx, db, resolver, items, of, with)).To(BeTrue())
			Expect(items[0].reads[0].DisabledBindings).To(HaveExactElements(
				HaveField("Field", state),
			))
			Expect(items[0].reads[0].Bindings).To(HaveLen(1))
		})

		It("Should report no change when of skips every item", func(ctx SpecContext) {
			items := []item{{name: "a"}}
			Expect(read.DetachEach(ctx, db, resolver, items, of, with)).To(BeFalse())
		})

		It("Should not change the reads that of returned", func(ctx SpecContext) {
			withFields(ts)
			store(ctx)
			reads := []icd.ReadMessage{reading(ts, temp)}
			items := []item{{reads: reads}}
			Expect(read.DetachEach(ctx, db, resolver, items, of, with)).To(BeTrue())
			Expect(reads[0].Bindings).To(HaveLen(2))
		})

		It("Should leave reads that fit their ICD", func(ctx SpecContext) {
			store(ctx)
			items := []item{{reads: []icd.ReadMessage{reading(ts, temp)}}}
			Expect(read.DetachEach(ctx, db, resolver, items, of, with)).To(BeFalse())
			Expect(items[0].reads).To(HaveExactElements(
				HaveField("Bindings", HaveLen(2)),
			))
		})

		It("Should clear a time field that the message lacks", func(
			ctx SpecContext,
		) {
			withFields(temp)
			store(ctx)
			items := []item{{reads: []icd.ReadMessage{reading(temp)}}}
			Expect(read.DetachEach(ctx, db, resolver, items, of, with)).To(BeTrue())
			Expect(items[0].reads).To(HaveExactElements(SatisfyAll(
				HaveField("Time", BeNil()),
				HaveField("Bindings", HaveLen(1)),
			)))
		})

		It("Should leave a read of a message that the ICD lacks", func(
			ctx SpecContext,
		) {
			store(ctx)
			gone := icd.ReadMessage{
				Message:  uuid.New(),
				Bindings: []icd.ReadBinding{{Field: temp, Channel: 1}},
			}
			items := []item{{reads: []icd.ReadMessage{gone, reading(temp)}}}
			Expect(read.DetachEach(ctx, db, resolver, items, of, with)).To(BeFalse())
			Expect(items[0].reads).To(HaveExactElements(
				Equal(gone),
				HaveField("Message", status.Key),
			))
		})

		It("Should keep a binding and a time field that name no field, for the check "+
			"to report", func(ctx SpecContext) {
			withFields(temp)
			store(ctx)
			rm := reading(uuid.Nil(), temp, state)
			rm.Time = new(uuid.Nil())
			items := []item{{reads: []icd.ReadMessage{rm}}}
			Expect(read.DetachEach(ctx, db, resolver, items, of, with)).To(BeTrue())
			Expect(items[0].reads).To(HaveExactElements(SatisfyAll(
				HaveField("Time", HaveValue(Equal(uuid.Nil()))),
				HaveField("Bindings", HaveExactElements(
					HaveField("Field", uuid.Nil()),
					HaveField("Field", temp),
				)),
			)))
		})

		It("Should keep a read that loses its last binding", func(ctx SpecContext) {
			withFields(ts)
			store(ctx)
			items := []item{{reads: []icd.ReadMessage{reading(temp)}}}
			Expect(read.DetachEach(ctx, db, resolver, items, of, with)).To(BeTrue())
			Expect(items[0].reads).To(HaveExactElements(
				HaveField("Bindings", BeEmpty()),
			))
		})

		It("Should skip an item whose ICD does not exist", func(ctx SpecContext) {
			withFields(ts)
			items := []item{{reads: []icd.ReadMessage{reading(temp)}}}
			Expect(read.DetachEach(ctx, db, resolver, items, of, with)).To(BeFalse())
			Expect(items[0].reads[0].Bindings).To(HaveLen(1))
		})
	})
})

var _ = Describe("CheckStart and CheckUnits", func() {
	var (
		ic       icd.ICD
		resolver read.Resolver
	)
	// message returns a JSON message with one float field for each of names.
	message := func(name string, names ...string) icd.Message {
		fields := make([]icd.JSONField, len(names))
		for i, n := range names {
			fields[i] = icd.JSONField{Variant: icd.FloatJSONField{
				JSONBaseField: icd.JSONBaseField{Key: uuid.New(), Name: n, Scale: 1},
			}}
		}
		return icd.Message{
			Key:     uuid.New(),
			Name:    name,
			Payload: icd.Payload{Variant: icd.JSONPayload{Fields: fields}},
		}
	}
	BeforeEach(func(ctx SpecContext) {
		ic = icd.ICD{Key: uuid.New(), Name: "Plant", Messages: []icd.Message{
			message("Status", "temp"),
			message("Empty"),
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return icdSvc.NewWriter(tx).Create(ctx, &ic)
		})).To(Succeed())
		resolver = read.NewResolver(icdSvc, nil)
	})
	// reads returns one read of ic at entries.0 that reads msgs.
	reads := func(msgs ...icd.ReadMessage) []read.Read {
		return []read.Read{
			{Path: []string{"entries", "0"}, ICD: ic.Key, Messages: msgs},
		}
	}
	bound := func(m icd.Message) icd.ReadMessage {
		return icd.ReadMessage{
			Message:  m.Key,
			Bindings: []icd.ReadBinding{{Field: uuid.New(), Channel: 1}},
		}
	}

	DescribeTable("Should pass reads that a task can start with",
		func(ctx SpecContext, rs func() []read.Read) {
			Expect(resolver.CheckStart(ctx, db, rs())).To(Succeed())
		},
		Entry("each message binds a field", func() []read.Read {
			return reads(bound(ic.Messages[0]))
		}),
		Entry("a message that the ICD lacks binds none", func() []read.Read {
			return reads(icd.ReadMessage{Message: uuid.New()})
		}),
		Entry("an ICD that does not exist", func() []read.Read {
			rs := reads(icd.ReadMessage{Message: ic.Messages[0].Key})
			rs[0].ICD = uuid.New()
			return rs
		}),
	)

	DescribeTable("Should return an error at the path of the first message that binds "+
		"no fields, which names the message",
		func(ctx SpecContext, m func() icd.Message, expected string) {
			Expect(resolver.CheckStart(ctx, db, reads(
				bound(ic.Messages[0]),
				icd.ReadMessage{Message: m().Key},
				icd.ReadMessage{Message: ic.Messages[0].Key},
			))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("entries.0.messages.1: "+expected),
			))
		},
		Entry("a message with fields", func() icd.Message { return ic.Messages[0] },
			`the task reads no fields of message "Status"`),
		Entry("a JSON message with no fields", func() icd.Message {
			return ic.Messages[1]
		}, `message "Empty" has no fields`),
	)

	Describe("A field read through a scale", func() {
		var oven icd.Message
		BeforeEach(func(ctx SpecContext) {
			oven = message("Oven", "temp")
			oven.Payload = icd.Payload{Variant: icd.JSONPayload{
				Fields: []icd.JSONField{{Variant: icd.FloatJSONField{
					JSONBaseField: icd.JSONBaseField{
						Key: uuid.New(), Name: "temp", Scale: 1, Units: "V",
					},
				}}},
			}}
			ic = icd.ICD{
				Key: uuid.New(), Name: "Oven", Messages: []icd.Message{oven},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return icdSvc.NewWriter(tx).Create(ctx, &ic)
			})).To(Succeed())
		})
		// readOf returns a read of the field through a scale that takes unit.
		readOf := func(ctx context.Context, unit string) []read.Read {
			GinkgoHelper()
			key := MustSucceed(scaletestutil.Create(ctx, db, scales, unit))
			rm := bound(oven)
			rm.Bindings[0].Field = oven.Payload.FieldBases()[0].Key
			rm.Bindings[0].Scale = &key
			return reads(rm)
		}

		It("Should pass when the scale takes the unit of the field", func(
			ctx SpecContext,
		) {
			Expect(resolver.CheckUnits(ctx, db, readOf(ctx, "V"))).To(Succeed())
		})

		It("Should return an error that names the field when the scale takes another",
			func(ctx SpecContext) {
				Expect(resolver.CheckUnits(ctx, db, readOf(ctx, "K"))).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(HavePrefix(
						`field temp of message "Oven" is in V, but its scale`,
					)),
				))
			},
		)

		It("Should let a task start whose scale takes another unit", func(
			ctx SpecContext,
		) {
			Expect(resolver.CheckStart(ctx, db, readOf(ctx, "K"))).To(Succeed())
		})
	})
})
