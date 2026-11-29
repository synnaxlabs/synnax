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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Detach", func() {
	var (
		ts, temp, state icd.FieldKey
		status, other   icd.Message
		ic              icd.ICD
	)
	floatField := func(key icd.FieldKey) icd.JSONField {
		return icd.JSONField{Variant: icd.FloatJSONField{
			JSONBaseField: icd.JSONBaseField{Key: key, Name: key.String(), Scale: 1},
		}}
	}
	BeforeEach(func() {
		ts, temp, state = uuid.New(), uuid.New(), uuid.New()
		status = icd.Message{
			Key: uuid.New(),
			Payload: icd.Payload{Variant: icd.JSONPayload{Fields: []icd.JSONField{
				floatField(ts), floatField(temp), floatField(state),
			}}},
		}
		other = icd.Message{
			Key: uuid.New(),
			Payload: icd.Payload{Variant: icd.JSONPayload{
				Fields: []icd.JSONField{floatField(uuid.New())},
			}},
		}
		ic = icd.ICD{Messages: []icd.Message{status, other}}
	})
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

	It("Should leave reads that fit their ICD", func() {
		msgs := []icd.ReadMessage{reading(ts, temp)}
		Expect(read.Detach(ic, msgs)).To(HaveExactElements(Equal(msgs[0])))
		_, changed := read.Detach(ic, msgs)
		Expect(changed).To(BeFalse())
	})

	It("Should drop the bindings of fields that the message lacks", func() {
		ic.Messages[0].Payload = icd.Payload{Variant: icd.JSONPayload{
			Fields: []icd.JSONField{floatField(ts), floatField(state)},
		}}
		msgs, changed := read.Detach(ic, []icd.ReadMessage{reading(ts, temp, state)})
		Expect(changed).To(BeTrue())
		Expect(msgs).To(HaveExactElements(HaveField(
			"Bindings",
			HaveExactElements(HaveField("Field", ts), HaveField("Field", state)),
		)))
	})

	It("Should clear an index that names a field that the message lacks", func() {
		ic.Messages[0].Payload = icd.Payload{Variant: icd.JSONPayload{
			Fields: []icd.JSONField{floatField(temp)},
		}}
		msgs, changed := read.Detach(ic, []icd.ReadMessage{reading(temp)})
		Expect(changed).To(BeTrue())
		Expect(msgs).To(HaveExactElements(HaveField("Index", BeNil())))
	})

	It("Should leave a read whose message the ICD lacks", func() {
		gone := icd.ReadMessage{
			Message:  uuid.New(),
			Bindings: []icd.ReadBinding{{Field: temp, Channel: 1}},
		}
		msgs, changed := read.Detach(ic, []icd.ReadMessage{gone, reading(temp)})
		Expect(changed).To(BeFalse())
		Expect(
			msgs,
		).To(HaveExactElements(Equal(gone), HaveField("Message", status.Key)))
	})

	It("Should keep a read that loses its last binding", func() {
		ic.Messages[0].Payload = icd.Payload{Variant: icd.JSONPayload{
			Fields: []icd.JSONField{floatField(ts)},
		}}
		msgs, changed := read.Detach(ic, []icd.ReadMessage{reading(temp)})
		Expect(changed).To(BeTrue())
		Expect(msgs).To(HaveExactElements(HaveField("Bindings", BeEmpty())))
	})
})

var _ = Describe("CheckBound", func() {
	It("Should pass reads whose messages each bind a field", func() {
		Expect(read.CheckBound([]read.Read{{
			Path: []string{"entries", "0"},
			Messages: []icd.ReadMessage{{
				Bindings: []icd.ReadBinding{{Field: uuid.New(), Channel: 1}},
			}},
		}})).To(Succeed())
	})

	It("Should return an error at the path of a message that binds no fields", func() {
		Expect(read.CheckBound([]read.Read{{
			Path: []string{"entries", "0"},
			Messages: []icd.ReadMessage{
				{Bindings: []icd.ReadBinding{{Field: uuid.New(), Channel: 1}}},
				{},
			},
		}})).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("entries.0.messages.1: binds no fields")),
		))
	})
})
