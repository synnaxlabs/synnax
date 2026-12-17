// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codec_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("States", func() {
	valve := enumeration.Enumeration{
		Key:  uuid.New(),
		Name: "Valve",
		Entries: []enumeration.Entry{
			{Key: "closed", Value: 0, Name: "Closed"},
			{Key: "open", Value: 1, Name: "Open"},
		},
	}
	held := map[enumeration.Key]enumeration.Enumeration{valve.Key: valve}
	valveWords := &icd.States{Enumeration: valve.Key, Words: []icd.Word{
		{Text: "SHUT", Entry: "closed"},
		{Text: "OPEN", Entry: "open"},
	}}
	// field returns a field named v at /v with variant v.
	field := func(v icd.JSONFieldVariant) icd.JSONField {
		f := icd.JSONField{Variant: v}
		b := f.Base()
		b.Key, b.Name, b.Pointer = uuid.New(), "v", "/v"
		if b.Scale == 0 {
			b.Scale = 1
		}
		f.SetBase(b)
		return f
	}
	// message returns the message of f bound to a channel of dt, against enumerations.
	message := func(
		f icd.JSONField,
		dt telem.DataType,
		enumerations map[enumeration.Key]enumeration.Enumeration,
	) codec.JSONMessage {
		return codec.JSONMessage{
			Name:         "reading",
			Payload:      icd.JSONPayload{Fields: []icd.JSONField{f}},
			Bindings:     []codec.Binding{{Field: f.Base().Key, DataType: dt}},
			Enumerations: enumerations,
		}
	}

	It("Should decode no value as the default of an integer field with words, an "+
		"entry value with no scale", func() {
		f := field(icd.IntegerJSONField{
			Scale:   10,
			Offset:  5,
			States:  valveWords,
			Default: new(payload.Integer(1)),
		})
		dec := MustSucceed(codec.NewJSON(
			[]codec.JSONMessage{message(f, telem.Float64T, held)},
		))
		samples := [][][]byte{make([][]byte, 1)}
		_, ok := decode(dec, []byte(`{}`), samples)
		Expect(ok).To(BeTrue())
		Expect(sampleJSON(telem.Float64T, samples[0][0])).To(Equal(1.0))
	})

	It("Should refuse to encode a field whose enumeration it does not hold", func() {
		integer := field(icd.IntegerJSONField{States: valveWords})
		Expect(codec.NewJSONEncoder(
			message(integer, telem.Int64T, nil),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"field v: states: enumeration %s does not exist", valve.Key,
			)),
		))
	})

	It("Should check that a word has the default", func() {
		mode := func(v int64) icd.JSONField {
			return field(icd.IntegerJSONField{
				States:  valveWords,
				Default: new(payload.Integer(v)),
			})
		}
		Expect(codec.CheckDefault(mode(1), held)).To(Succeed())
		Expect(codec.CheckDefault(mode(5), held)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("no word has the value 5")),
		))
	})
})
