// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd_test

import (
	"context"
	"io"
	"math"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

const importDBC = `VERSION ""

NS_ :

BS_:

BU_: Ecu

BO_ 256 Engine: 8 Ecu
 SG_ Rpm : 0|16@1+ (0.25,0) [0|16383.75] "rpm" Ecu
 SG_ Gear : 16|8@1+ (1,0) [0|255] "" Ecu

VAL_ 256 Gear 0 "Park" 1 "Drive" ;
`

// importFile creates an ICD, imports data in the given format into it, and returns the
// messages of the result.
func importFile(
	ctx context.Context,
	format icd.ImportFormat,
	data []byte,
) ([]icd.Message, error) {
	GinkgoHelper()
	ic := icd.ICD{Name: "Imported"}
	Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(Succeed())
	res, err := svc.NewWriter(tx).Import(ctx, ic.Key, format, data)
	return res.Messages, err
}

// checkImport fails t unless err is a validation error with no path, or the messages
// have unique keys, references that resolve, and finite numbers.
func checkImport(t *testing.T, messages []icd.Message, err error) {
	t.Helper()
	if err != nil {
		_, pathed := errors.AsType[validate.PathError](err)
		if pathed || !errors.Is(err, validate.ErrValidation) {
			t.Fatalf("not a validation error with no path: %v", err)
		}
		return
	}
	keys := make(set.Set[icd.MessageKey], len(messages))
	for _, m := range messages {
		if keys.Contains(m.Key) {
			t.Fatalf("duplicate message key %s", m.Key)
		}
		keys.Add(m.Key)
		p, ok := m.Payload.Variant.(icd.BinaryPayload)
		if !ok {
			t.Fatalf("message %s has payload %T", m.Name, m.Payload.Variant)
		}
		fields := make(set.Set[icd.FieldKey], len(p.Fields))
		for _, field := range p.Fields {
			f := field.Base()
			if fields.Contains(f.Key) {
				t.Fatalf("message %s has duplicate field key %s", m.Name, f.Key)
			}
			fields.Add(f.Key)
		}
		for _, field := range p.Fields {
			f := field.Base()
			for _, v := range []*float64{&f.Scale, &f.Offset, f.Min, f.Max} {
				if v != nil && (math.IsNaN(*v) || math.IsInf(*v, 0)) {
					t.Fatalf(
						"field %s.%s has a number that is not finite",
						m.Name,
						f.Name,
					)
				}
			}
			if f.Multiplexor != nil && !fields.Contains(*f.Multiplexor) {
				t.Fatalf("field %s.%s has no multiplexor field", m.Name, f.Name)
			}
		}
	}
}

// fuzzImport opens a Service for f and returns a fuzz function that imports its input
// in the given format into a new ICD and checks the result with checkImport. Nothing it
// imports persists.
func fuzzImport(f *testing.F, format icd.ImportFormat) func(*testing.T, []byte) {
	f.Helper()
	closeOnCleanup := func(c io.Closer) {
		f.Cleanup(func() {
			if err := c.Close(); err != nil {
				f.Error(err)
			}
		})
	}
	db := gorp.Wrap(memkv.New())
	closeOnCleanup(db)
	stopDB := GoRun(f.Context(), db.Run)
	f.Cleanup(func() {
		if err := stopDB(); err != nil {
			f.Error(err)
		}
	})
	enums, err := enumeration.OpenService(
		f.Context(),
		enumeration.ServiceConfig{DB: db},
	)
	if err != nil {
		f.Fatal(err)
	}
	closeOnCleanup(enums)
	scales, err := scale.OpenService(f.Context(), scale.ServiceConfig{DB: db})
	if err != nil {
		f.Fatal(err)
	}
	closeOnCleanup(scales)
	s, err := icd.OpenService(f.Context(), icd.ServiceConfig{
		DB:          db,
		ImEx:        imex.NewService(),
		Enumeration: enums,
		Scale:       scales,
	})
	if err != nil {
		f.Fatal(err)
	}
	closeOnCleanup(s)
	return func(t *testing.T, data []byte) {
		t.Helper()
		tx := db.OpenTx()
		defer func() {
			if err := tx.Close(); err != nil {
				t.Error(err)
			}
		}()
		w := s.NewWriter(tx)
		ic := icd.ICD{Name: "Fuzz"}
		if err := w.Create(t.Context(), &ic); err != nil {
			t.Fatal(err)
		}
		res, err := w.Import(t.Context(), ic.Key, format, data)
		checkImport(t, res.Messages, err)
	}
}

func messageKeys(messages []icd.Message) set.Set[uuid.UUID] {
	keys := make(set.Set[uuid.UUID])
	for _, m := range messages {
		keys.Add(m.Key)
		for _, b := range m.Payload.FieldBases() {
			keys.Add(b.Key)
		}
	}
	return keys
}

var _ = Describe("Import", func() {
	var ic icd.ICD
	BeforeEach(func(ctx SpecContext) {
		ic = icd.ICD{
			Name: "Bus",
			Messages: []icd.Message{
				canMessage("Engine", 0x100, binaryField("Rpm", 0, 16)),
			},
		}
		Expect(svc.NewWriter(tx).Create(ctx, &ic)).To(Succeed())
	})

	importICD := func(
		ctx SpecContext,
		key icd.Key,
		format icd.ImportFormat,
		data string,
	) (icd.ICD, error) {
		return svc.NewWriter(tx).Import(ctx, key, format, []byte(data))
	}

	It("Should reject an unknown format", func(ctx SpecContext) {
		Expect(importICD(ctx, ic.Key, "arxml", "")).Error().To(MatchError(
			`format: unsupported format "arxml": validation error`,
		))
	})

	It("Should replace the messages of the ICD", func(ctx SpecContext) {
		res := MustSucceed(importICD(ctx, ic.Key, icd.ImportFormatDBC, importDBC))
		Expect(res.Key).To(Equal(ic.Key))
		Expect(res.Name).To(Equal("Bus"))
		Expect(res.Messages).To(HaveLen(1))
		m := res.Messages[0]
		Expect(m.Name).To(Equal("Engine"))
		Expect(binaryFieldOf(m, 1).Base().Name).To(Equal("Gear"))
		Expect(retrieveICD(ctx, svc, tx, ic.Key)).To(Equal(res))
	})

	DescribeTable("Should keep every key when a file is imported again",
		func(ctx SpecContext, name string) {
			data, _ := readFixture(name)
			first := MustSucceed(
				importICD(ctx, ic.Key, icd.ImportFormatDBC, string(data)),
			)
			second := MustSucceed(
				importICD(ctx, ic.Key, icd.ImportFormatDBC, string(data)),
			)
			Expect(second).To(Equal(first))
		},
		Entry("value tables", "basic"),
		Entry("multiplexor references", "extended_multiplexed"),
	)

	It("Should keep the field identifier on its field when a file is imported again",
		func(ctx SpecContext) {
			data := xtceDoc(xtceTypes + `
<ParameterSet><Parameter name="APID" parameterTypeRef="U8"/></ParameterSet>
<ContainerSet>
  <SequenceContainer name="Header" abstract="true">
    <EntryList><ParameterRefEntry parameterRef="APID"/></EntryList>
  </SequenceContainer>
  <SequenceContainer name="Leaf">
    <EntryList/>
    <BaseContainer containerRef="Header">
      <RestrictionCriteria><Comparison parameterRef="APID" value="5"/></RestrictionCriteria>
    </BaseContainer>
  </SequenceContainer>
</ContainerSet>`)
			first := MustSucceed(
				importICD(ctx, ic.Key, icd.ImportFormatXTCE, string(data)),
			)
			second := MustSucceed(
				importICD(ctx, ic.Key, icd.ImportFormatXTCE, string(data)),
			)
			name, value := identifierOf(messageNamed(second.Messages, "Leaf"))
			Expect(name).To(Equal("APID"))
			Expect(value).To(Equal(unsignedRaw(5)))
			Expect(second).To(Equal(first))
		},
	)

	It("Should keep a key for each field that repeats a name", func(
		ctx SpecContext,
	) {
		csv := "message,field,start_bit,bit_length\nm,a,0,8\nm,a,8,8\nm,b,16,8\n" +
			"n,c,0,8\nn,c,8,8\n"
		first := MustSucceed(importICD(ctx, ic.Key, icd.ImportFormatCSV, csv))
		second := MustSucceed(importICD(ctx, ic.Key, icd.ImportFormatCSV, csv))
		Expect(second).To(Equal(first))
		Expect(messageKeys(second.Messages)).To(HaveLen(7))
	})

	It("Should drop missing messages and fields and add new ones", func(
		ctx SpecContext,
	) {
		first := MustSucceed(importICD(ctx, ic.Key, icd.ImportFormatCSV,
			"message,field,start_bit,bit_length\n"+
				"Engine,rpm,0,8\nEngine,temp,8,8\nBrakes,pressure,0,8\n",
		))
		second := MustSucceed(importICD(ctx, ic.Key, icd.ImportFormatCSV,
			"message,field,start_bit,bit_length\n"+
				"Engine,rpm,16,8\nEngine,load,24,8\nDoors,open,0,1\n",
		))
		oldKeys := messageKeys(first.Messages)
		Expect(second.Messages).To(HaveLen(2))
		engine := messageNamed(second.Messages, "Engine")
		Expect(engine.Key).To(Equal(messageNamed(first.Messages, "Engine").Key))
		Expect(fieldNamed(engine, "rpm").Key).
			To(Equal(fieldNamed(messageNamed(first.Messages, "Engine"), "rpm").Key))
		Expect(fieldNamed(engine, "rpm").StartBit).To(Equal(uint16(16)))
		Expect(oldKeys.Contains(fieldNamed(engine, "load").Key)).To(BeFalse())
		Expect(oldKeys.Contains(messageNamed(second.Messages, "Doors").Key)).
			To(BeFalse())
	})

	It("Should keep the keys of the fields of a text message", func(ctx SpecContext) {
		line := textMessage("Line", icd.TextField{Variant: icd.TaggedTextField{
			BaseField: icd.BaseField{Name: "temp", Scale: 1},
			Tag:       "T=",
		}})
		text := icd.ICD{Name: "Text", Messages: []icd.Message{line}}
		Expect(svc.NewWriter(tx).Create(ctx, &text)).To(Succeed())
		res := MustSucceed(importICD(ctx, text.Key, icd.ImportFormatCSV,
			"message,field,start_bit,bit_length\nLine,temp,0,8\nLine,rh,8,8\n",
		))
		m := messageNamed(res.Messages, "Line")
		Expect(m.Key).To(Equal(text.Messages[0].Key))
		oldTemp := text.Messages[0].Payload.FieldBases()[0].Key
		Expect(fieldNamed(m, "temp").Key).To(Equal(oldTemp))
		Expect(fieldNamed(m, "rh").Key).ToNot(Equal(oldTemp))
	})

	It("Should keep the replies and the reply time of each matched message", func(
		ctx SpecContext,
	) {
		reading := binaryMessage("Reading", binaryField("value", 0, 8))
		reading.Key = uuid.New()
		status := binaryMessage("Status", binaryField("code", 0, 8))
		status.Key = uuid.New()
		query := binaryMessage("Query", binaryField("id", 0, 8))
		query.Key = uuid.New()
		query.Replies = []icd.MessageKey{reading.Key, status.Key}
		query.ReplyTime = new(50 * telem.Millisecond)
		polled := icd.ICD{
			Name:     "Polled",
			Messages: []icd.Message{query, reading, status},
		}
		Expect(svc.NewWriter(tx).Create(ctx, &polled)).To(Succeed())
		res := MustSucceed(importICD(ctx, polled.Key, icd.ImportFormatCSV,
			"message,field,start_bit,bit_length\nQuery,id,0,8\nReading,value,0,8\n",
		))
		m := messageNamed(res.Messages, "Query")
		Expect(m.Replies).To(Equal([]icd.MessageKey{reading.Key}))
		Expect(m.ReplyTime).To(HaveValue(Equal(50 * telem.Millisecond)))
		Expect(retrieveICD(ctx, svc, tx, polled.Key)).To(Equal(res))
	})

	It("Should keep the HTTP request of each matched message", func(ctx SpecContext) {
		query := binaryMessage("Query", binaryField("id", 0, 8))
		query.Key = uuid.New()
		query.HTTP = &icd.HTTPRequest{
			Method: xhttp.MethodPost,
			Path:   "/query",
			Parameters: []icd.HTTPParameter{{
				Key:      uuid.New(),
				Name:     "units",
				Location: icd.HTTPParameterLocationQuery,
			}},
		}
		polled := icd.ICD{Name: "Polled", Messages: []icd.Message{query}}
		Expect(svc.NewWriter(tx).Create(ctx, &polled)).To(Succeed())
		res := MustSucceed(importICD(ctx, polled.Key, icd.ImportFormatCSV,
			"message,field,start_bit,bit_length\nQuery,id,0,8\nOther,v,0,8\n",
		))
		Expect(messageNamed(res.Messages, "Query").HTTP).To(Equal(query.HTTP))
		Expect(messageNamed(res.Messages, "Other").HTTP).To(BeNil())
	})

	It("Should reject data that does not parse", func(ctx SpecContext) {
		Expect(importICD(ctx, ic.Key, icd.ImportFormatCSV, "color\n")).Error().To(
			MatchError(HavePrefix(`row 1: unknown column "color": expected `)),
		)
	})

	It("Should store an import that Check finds problems in", func(ctx SpecContext) {
		csv := "message,field,start_bit,bit_length\nm,a,0,8\nm,a,8,8\n"
		res := MustSucceed(importICD(ctx, ic.Key, icd.ImportFormatCSV, csv))
		Expect(retrieveICD(ctx, svc, tx, ic.Key)).To(Equal(res))
		Expect(problemsOf(res)).To(ConsistOf(problem{
			Path:    "messages.0.payload.fields.1.name",
			Message: `duplicate field name "a"`,
		}))
	})

	It("Should return not found for a missing ICD", func(ctx SpecContext) {
		Expect(importICD(ctx, uuid.New(), icd.ImportFormatDBC, importDBC)).Error().
			To(MatchError(query.ErrNotFound))
	})
})

var _ = Describe("ImportNew", func() {
	It("Should create an ICD with the key and the name that holds the messages", func(
		ctx SpecContext,
	) {
		key := uuid.New()
		res := MustSucceed(svc.NewWriter(tx).
			ImportNew(ctx, key, "Bus", icd.ImportFormatDBC, []byte(importDBC)))
		Expect(res.Key).To(Equal(key))
		Expect(res.Name).To(Equal("Bus"))
		Expect(res.Messages).To(HaveLen(1))
		Expect(res.Messages[0].Name).To(Equal("Engine"))
		Expect(retrieveICD(ctx, svc, tx, key)).To(Equal(res))
	})

	It("Should refuse a key that exists and keep its ICD", func(ctx SpecContext) {
		ic := icd.ICD{Name: "Stored"}
		w := svc.NewWriter(tx)
		Expect(w.Create(ctx, &ic)).To(Succeed())
		data := []byte(importDBC)
		Expect(w.ImportNew(ctx, ic.Key, "Replaced", icd.ImportFormatDBC, data)).
			Error().To(MatchError(ContainSubstring("icd %s already exists", ic.Key)))
		Expect(retrieveICD(ctx, svc, tx, ic.Key)).To(Equal(ic))
	})

	It("Should create nothing when the data does not parse", func(ctx SpecContext) {
		key := uuid.New()
		Expect(svc.NewWriter(tx).
			ImportNew(ctx, key, "Bus", icd.ImportFormatCSV, []byte("color\n"))).
			Error().
			To(MatchError(HavePrefix(`row 1: unknown column "color": expected `)))
		var res icd.ICD
		Expect(svc.NewRetrieve().
			Where(icd.MatchKeys(key)).
			Entry(&res).
			Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
	})
})
