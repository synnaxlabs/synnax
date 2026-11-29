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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
)

var _ = Describe("Detach", func() {
	var (
		value, unit icd.FieldKey
		ic          icd.ICD
		wm          icd.WriteMessage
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
	BeforeEach(func() {
		value, unit = uuid.New(), uuid.New()
		ic = icd.ICD{Messages: []icd.Message{{Key: uuid.New()}}}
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
	})

	It("Should leave a message that fits its ICD", func() {
		kept, changed := write.Detach(ic, &wm)
		Expect(kept).To(BeTrue())
		Expect(changed).To(BeFalse())
		Expect(wm.Bindings).To(HaveLen(2))
	})

	It("Should drop the binding of a field that the message lacks", func() {
		withFields(value)
		kept, changed := write.Detach(ic, &wm)
		Expect(kept).To(BeTrue())
		Expect(changed).To(BeTrue())
		Expect(wm.Bindings).To(HaveExactElements(
			HaveField("Variant", HaveField("Field", value)),
		))
	})

	It("Should not keep a message that loses its last channel binding", func() {
		withFields(unit)
		kept, changed := write.Detach(ic, &wm)
		Expect(kept).To(BeFalse())
		Expect(changed).To(BeTrue())
	})

	It("Should not keep a message that the ICD lacks", func() {
		wm.Message = uuid.New()
		kept, _ := write.Detach(ic, &wm)
		Expect(kept).To(BeFalse())
	})
})
