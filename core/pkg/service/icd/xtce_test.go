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
	"encoding/hex"
	"encoding/json/v2"
	"io/fs"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// xtceExpected is the shape testdata/xtce/generate.py writes from the
// space_packet_parser decoding of testdata/xtce/ccsds.xml.
type xtceExpected struct {
	Packets []struct {
		Message string             `json:"message"`
		Data    string             `json:"data"`
		Values  map[string]float64 `json:"values"`
	} `json:"packets"`
}

func readXTCEFixture() ([]byte, xtceExpected) {
	GinkgoHelper()
	testdata := os.DirFS("testdata/xtce")
	data := MustSucceed(fs.ReadFile(testdata, "ccsds.xml"))
	raw := MustSucceed(fs.ReadFile(testdata, "ccsds.expected.json"))
	var want xtceExpected
	Expect(json.Unmarshal(raw, &want)).To(Succeed())
	return data, want
}

// xtceDoc wraps the telemetry metadata body in an XTCE 1.2 SpaceSystem named S.
func xtceDoc(body string) []byte {
	return []byte(`<SpaceSystem xmlns="http://www.omg.org/spec/XTCE/20180204" name="S">
<TelemetryMetaData>` + body + `</TelemetryMetaData>
</SpaceSystem>`)
}

const xtceTypes = `<ParameterTypeSet>
  <IntegerParameterType name="U4"><IntegerDataEncoding sizeInBits="4"/></IntegerParameterType>
  <IntegerParameterType name="U8"><IntegerDataEncoding/></IntegerParameterType>
  <IntegerParameterType name="U16"><IntegerDataEncoding sizeInBits="16"/></IntegerParameterType>
</ParameterTypeSet>`

// xtceOne is a document with one type T, one parameter P of type T, and one container
// M that holds an 8-bit parameter ID and then P.
func xtceOne(typ string) []byte {
	return xtceDoc(`<ParameterTypeSet>
  <IntegerParameterType name="U8"><IntegerDataEncoding/></IntegerParameterType>
  ` + typ + `
</ParameterTypeSet>
<ParameterSet>
  <Parameter name="ID" parameterTypeRef="U8"/>
  <Parameter name="P" parameterTypeRef="T"/>
</ParameterSet>
<ContainerSet>
  <SequenceContainer name="M">
    <EntryList>
      <ParameterRefEntry parameterRef="ID"/>
      <ParameterRefEntry parameterRef="P"/>
    </EntryList>
  </SequenceContainer>
</ContainerSet>`)
}

// xtceRestricted is a document with a header container H that holds the parameter K,
// of the given type, and a container M that extends H with the given restriction.
func xtceRestricted(typ, restriction string) []byte {
	return xtceDoc(`<ParameterTypeSet>
  <IntegerParameterType name="U8"><IntegerDataEncoding/></IntegerParameterType>
  ` + typ + `
</ParameterTypeSet>
<ParameterSet>
  <Parameter name="K" parameterTypeRef="T"/>
  <Parameter name="V" parameterTypeRef="U8"/>
</ParameterSet>
<ContainerSet>
  <SequenceContainer name="H" abstract="true">
    <EntryList><ParameterRefEntry parameterRef="K"/></EntryList>
  </SequenceContainer>
  <SequenceContainer name="M">
    <EntryList><ParameterRefEntry parameterRef="V"/></EntryList>
    <BaseContainer containerRef="H">
      <RestrictionCriteria>` + restriction + `</RestrictionCriteria>
    </BaseContainer>
  </SequenceContainer>
</ContainerSet>`)
}

// xtceNested is a document whose container C<depth> includes C<depth-1> twice, down to
// an empty C0, so a full layout visits 2^depth containers.
func xtceNested(depth int) []byte {
	var b strings.Builder
	b.WriteString(`<ContainerSet><SequenceContainer name="C0"><EntryList/>`)
	b.WriteString(`</SequenceContainer>`)
	for i := 1; i <= depth; i++ {
		inner := `<ContainerRefEntry containerRef="C` + strconv.Itoa(i-1) + `"/>`
		b.WriteString(`<SequenceContainer name="C` + strconv.Itoa(i) + `"><EntryList>`)
		b.WriteString(inner + inner + `</EntryList></SequenceContainer>`)
	}
	b.WriteString(`</ContainerSet>`)
	return xtceDoc(b.String())
}

// xtceChain is a document with a chain of empty abstract containers B0 to B<length>,
// each extending the one before, and leaves containers that each extend the last.
func xtceChain(length, leaves int) []byte {
	var b strings.Builder
	b.WriteString(`<ContainerSet>`)
	b.WriteString(`<SequenceContainer name="B0" abstract="true"><EntryList/>`)
	b.WriteString(`</SequenceContainer>`)
	for i := 1; i <= length; i++ {
		b.WriteString(
			`<SequenceContainer name="B` + strconv.Itoa(i) + `" abstract="true">`,
		)
		b.WriteString(`<EntryList/><BaseContainer containerRef="B` + strconv.Itoa(i-1))
		b.WriteString(`"/></SequenceContainer>`)
	}
	last := `"/></SequenceContainer>`
	for i := range leaves {
		b.WriteString(`<SequenceContainer name="L` + strconv.Itoa(i) + `"><EntryList/>`)
		b.WriteString(`<BaseContainer containerRef="B` + strconv.Itoa(length) + last)
	}
	b.WriteString(`</ContainerSet>`)
	return xtceDoc(b.String())
}

// xtceStacked is a document with a header H restricted by APID in a group G, and two
// leaves that extend G: A with the given restriction, and B with the given restriction.
// An empty restriction leaves a BaseContainer with none.
func xtceStacked(a, b string) []byte {
	leaf := func(name, restriction string) string {
		if restriction == "" {
			return `<SequenceContainer name="` + name + `"><EntryList/>
<BaseContainer containerRef="G"/></SequenceContainer>`
		}
		return `<SequenceContainer name="` + name + `"><EntryList/>
<BaseContainer containerRef="G"><RestrictionCriteria>` + restriction +
			`</RestrictionCriteria></BaseContainer></SequenceContainer>`
	}
	return xtceDoc(xtceTypes + `
<ParameterSet>
  <Parameter name="APID" parameterTypeRef="U8"/>
  <Parameter name="KIND" parameterTypeRef="U8"/>
</ParameterSet>
<ContainerSet>
  <SequenceContainer name="H" abstract="true">
    <EntryList><ParameterRefEntry parameterRef="APID"/></EntryList>
  </SequenceContainer>
  <SequenceContainer name="G" abstract="true">
    <EntryList><ParameterRefEntry parameterRef="KIND"/></EntryList>
    <BaseContainer containerRef="H">
      <RestrictionCriteria><Comparison parameterRef="APID" value="5"/></RestrictionCriteria>
    </BaseContainer>
  </SequenceContainer>
  ` + leaf("A", a) + leaf("B", b) + `
</ContainerSet>`)
}

func importXTCE(ctx SpecContext, data []byte) []icd.Message {
	GinkgoHelper()
	return MustSucceed(importFile(ctx, icd.ImportFormatXTCE, data))
}

// xtceLayout is the layout of one binary field.
type xtceLayout struct {
	StartBit  uint16
	BitLength uint8
	ByteOrder icd.ByteOrder
	Kind      payload.Kind
}

func layoutOf(m icd.Message) map[string]xtceLayout {
	GinkgoHelper()
	out := make(map[string]xtceLayout)
	for _, f := range binaryFields(m) {
		b := f.Base()
		out[b.Name] = xtceLayout{
			StartBit:  b.StartBit,
			BitLength: b.BitLength,
			ByteOrder: b.ByteOrder,
			Kind:      payload.Kind(f.Kind()),
		}
	}
	return out
}

func identifierOf(m icd.Message) (string, icd.RawValue) {
	GinkgoHelper()
	p := binaryPayloadOf(m)
	Expect(p.Identifier).ToNot(BeNil())
	id, ok := p.Identifier.Variant.(icd.FieldIdentifier)
	Expect(ok).To(BeTrue())
	for _, f := range p.Fields {
		if f.Base().Key == id.Field {
			return f.Base().Name, id.Value
		}
	}
	Fail("the identifier names no field of the message")
	return "", icd.RawValue{}
}

func unsignedRaw(v uint64) icd.RawValue {
	return icd.RawValue{Variant: icd.UnsignedRawValue{Value: payload.Unsigned(v)}}
}

// FuzzImportXTCE checks that any input either imports with resolved references or
// fails with a validation error, and never panics.
func FuzzImportXTCE(f *testing.F) {
	data, err := os.ReadFile("testdata/xtce/ccsds.xml")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(data)
	f.Add(xtceRestricted(
		`<EnumeratedParameterType name="T"><IntegerDataEncoding/>
<EnumerationList><Enumeration value="7" label="A"/></EnumerationList>
</EnumeratedParameterType>`,
		`<Comparison parameterRef="K" value="A"/>`,
	))
	f.Fuzz(fuzzImport(f, icd.ImportFormatXTCE))
}

var _ = Describe("Import XTCE", func() {
	It("Should decode each packet as space_packet_parser does", func(ctx SpecContext) {
		data, want := readXTCEFixture()
		messages := importXTCE(ctx, data)
		binary := make([]codec.BinaryMessage, len(messages))
		index := make(map[string]int, len(messages))
		for i, m := range messages {
			index[m.Name] = i
			binary[i] = codec.BinaryMessage{Name: m.Name, Payload: binaryPayloadOf(m)}
			for _, f := range binaryFields(m) {
				binary[i].Bindings = append(binary[i].Bindings, codec.Binding{
					Field:    f.Base().Key,
					DataType: telem.Float64T,
				})
			}
		}
		dec := MustSucceed(codec.NewBinary(binary))
		for _, packet := range want.Packets {
			samples := make([][][]byte, len(messages))
			for i := range samples {
				samples[i] = make([][]byte, len(binary[i].Bindings))
			}
			message, ok, failures, err := dec.Decode(
				MustSucceed(hex.DecodeString(packet.Data)),
				samples,
			)
			Expect(err).ToNot(HaveOccurred())
			Expect(ok).To(BeTrue())
			Expect(failures).To(BeEmpty())
			Expect(message).To(Equal(index[packet.Message]))
			fields := binaryFields(messages[message])
			Expect(fields).To(HaveLen(len(packet.Values)))
			for i, f := range fields {
				name := f.Base().Name
				got := math.Float64frombits(telem.ByteOrder.Uint64(samples[message][i]))
				Expect(got).To(BeNumerically("~", packet.Values[name], 1e-9), name)
			}
		}
	})

	It("Should lay out the fields of each packet", func(ctx SpecContext) {
		data, _ := readXTCEFixture()
		messages := importXTCE(ctx, data)
		Expect(messages).To(HaveLen(2))
		Expect(messageKeys(messages)).To(HaveLen(2 + 16 + 12))
		hk := messageNamed(messages, "Housekeeping")
		Expect(*binaryPayloadOf(hk).Length).To(Equal(uint16(21)))
		big, little := icd.ByteOrderBigEndian, icd.ByteOrderLittleEndian
		unsigned, integer := payload.KindUnsigned, payload.KindInteger
		Expect(layoutOf(hk)).To(Equal(map[string]xtceLayout{
			"VERSION":     {7, 3, big, unsigned},
			"TYPE":        {4, 1, big, unsigned},
			"SEC_HDR_FLG": {3, 1, big, unsigned},
			"PKT_APID":    {2, 11, big, unsigned},
			"SEQ_FLGS":    {23, 2, big, unsigned},
			"SRC_SEQ_CTR": {21, 14, big, unsigned},
			"PKT_LEN":     {39, 16, big, unsigned},
			"TIME_SEC":    {55, 32, big, unsigned},
			"TIME_SUB":    {87, 16, big, unsigned},
			"HK_MODE":     {103, 4, big, unsigned},
			"HK_HEATER":   {99, 1, big, unsigned},
			"HK_SPARE":    {98, 3, big, unsigned},
			"HK_BUS_V":    {111, 12, big, unsigned},
			"HK_STATUS":   {115, 4, big, unsigned},
			"HK_TEMP":     {127, 32, big, payload.KindFloat},
			"HK_COUNT":    {159, 16, big, integer},
		}))
		sci := messageNamed(messages, "Science")
		Expect(*binaryPayloadOf(sci).Length).To(Equal(uint16(26)))
		Expect(layoutOf(sci)).To(HaveKeyWithValue(
			"SCI_COUNTS", xtceLayout{96, 32, little, unsigned},
		))
		Expect(layoutOf(sci)).To(HaveKeyWithValue(
			"SCI_VALUE", xtceLayout{128, 64, little, payload.KindFloat},
		))
	})

	It("Should read units, calibrators, and valid ranges", func(ctx SpecContext) {
		data, _ := readXTCEFixture()
		hk := messageNamed(importXTCE(ctx, data), "Housekeeping")
		bus := fieldNamed(hk, "HK_BUS_V")
		Expect(bus.Scale).To(Equal(0.01))
		Expect(bus.Offset).To(Equal(-5.0))
		Expect(bus.Units).To(Equal("V"))
		count := fieldNamed(hk, "HK_COUNT")
		Expect(count.Min).To(Equal(new(-1000.0)))
		Expect(count.Max).To(Equal(new(1000.0)))
		Expect(fieldNamed(hk, "TIME_SEC").Units).To(Equal("s"))
	})

	It(
		"Should take the restriction of a container as its identifier",
		func(ctx SpecContext) {
			data, _ := readXTCEFixture()
			messages := importXTCE(ctx, data)
			name, value := identifierOf(messageNamed(messages, "Housekeeping"))
			Expect(name).To(Equal("PKT_APID"))
			Expect(value).To(Equal(unsignedRaw(100)))
			name, value = identifierOf(messageNamed(messages, "Science"))
			Expect(name).To(Equal("PKT_APID"))
			Expect(value).To(Equal(unsignedRaw(200)))
		},
	)

	DescribeTable("Should read the value of a restriction",
		func(ctx SpecContext, typ, restriction string, want icd.RawValue) {
			m := messageNamed(importXTCE(ctx, xtceRestricted(typ, restriction)), "M")
			name, value := identifierOf(m)
			Expect(name).To(Equal("K"))
			Expect(value).To(Equal(want))
		},
		Entry(
			"a hexadecimal raw value",
			`<IntegerParameterType name="T"><IntegerDataEncoding/></IntegerParameterType>`,
			`<Comparison parameterRef="K" value="0x1F" useCalibratedValue="false"/>`,
			unsignedRaw(31),
		),
		Entry(
			"a binary raw value",
			`<IntegerParameterType name="T"><IntegerDataEncoding/></IntegerParameterType>`,
			`<Comparison parameterRef="K" value="0b101" useCalibratedValue="false"/>`,
			unsignedRaw(5),
		),
		Entry("an enumeration label",
			`<EnumeratedParameterType name="T"><IntegerDataEncoding/>
<EnumerationList>
  <Enumeration value="3" label="IDLE"/>
  <Enumeration value="9" label="BUSY"/>
</EnumerationList>
</EnumeratedParameterType>`,
			`<Comparison parameterRef="K" value="BUSY"/>`,
			unsignedRaw(9),
		),
		Entry("a boolean label",
			`<BooleanParameterType name="T" oneStringValue="ON" zeroStringValue="OFF">
<IntegerDataEncoding sizeInBits="1"/>
</BooleanParameterType>`,
			`<Comparison parameterRef="K" value="ON"/>`,
			unsignedRaw(1),
		),
		Entry("a calibrated value",
			`<FloatParameterType name="T"><IntegerDataEncoding>
<DefaultCalibrator><PolynomialCalibrator>
  <Term coefficient="10" exponent="0"/>
  <Term coefficient="2" exponent="1"/>
</PolynomialCalibrator></DefaultCalibrator>
</IntegerDataEncoding></FloatParameterType>`,
			`<Comparison parameterRef="K" value="20"/>`,
			unsignedRaw(5),
		),
		Entry("a calibrated value that a decimal scale rounds",
			`<FloatParameterType name="T"><IntegerDataEncoding>
<DefaultCalibrator><PolynomialCalibrator>
  <Term coefficient="0.1" exponent="1"/>
</PolynomialCalibrator></DefaultCalibrator>
</IntegerDataEncoding></FloatParameterType>`,
			`<Comparison parameterRef="K" value="0.3"/>`,
			unsignedRaw(3),
		),
		Entry("a calibrated value that a decimal offset rounds",
			`<FloatParameterType name="T"><IntegerDataEncoding sizeInBits="12">
<DefaultCalibrator><PolynomialCalibrator>
  <Term coefficient="-5" exponent="0"/>
  <Term coefficient="0.01" exponent="1"/>
</PolynomialCalibrator></DefaultCalibrator>
</IntegerDataEncoding></FloatParameterType>`,
			`<Comparison parameterRef="K" value="28.01"/>`,
			unsignedRaw(3301),
		),
		Entry(
			"a negative value of a signed field",
			`<IntegerParameterType name="T">
<IntegerDataEncoding encoding="twosComplement"/>
</IntegerParameterType>`,
			`<ComparisonList><Comparison parameterRef="K" value="-3"/></ComparisonList>`,
			icd.RawValue{Variant: icd.IntegerRawValue{Value: -3}},
		),
		Entry(
			"a raw value of a 64-bit unsigned field above the largest signed value",
			`<IntegerParameterType name="T">
<IntegerDataEncoding sizeInBits="64"/>
</IntegerParameterType>`,
			`<Comparison parameterRef="K" value="0xFFFFFFFFFFFFFFFF" useCalibratedValue="false"/>`,
			unsignedRaw(math.MaxUint64),
		),
		Entry(
			"a calibrated value of a 64-bit unsigned field above the largest signed value",
			`<IntegerParameterType name="T">
<IntegerDataEncoding sizeInBits="64"/>
</IntegerParameterType>`,
			`<Comparison parameterRef="K" value="18446744073709551615"/>`,
			unsignedRaw(math.MaxUint64),
		),
		Entry("an enumeration label of a 64-bit unsigned field",
			`<EnumeratedParameterType name="T"><IntegerDataEncoding sizeInBits="64"/>
<EnumerationList><Enumeration value="0x8000000000000000" label="HIGH"/></EnumerationList>
</EnumeratedParameterType>`,
			`<Comparison parameterRef="K" value="HIGH"/>`,
			unsignedRaw(1<<63),
		),
		Entry(
			"the smallest value of a 64-bit signed field",
			`<IntegerParameterType name="T">
<IntegerDataEncoding sizeInBits="64" encoding="twosComplement"/>
</IntegerParameterType>`,
			`<Comparison parameterRef="K" value="-9223372036854775808"/>`,
			icd.RawValue{Variant: icd.IntegerRawValue{Value: math.MinInt64}},
		),
	)

	It("Should take the restriction nearest to a container", func(ctx SpecContext) {
		m := messageNamed(importXTCE(ctx, xtceDoc(xtceTypes+`
<ParameterSet>
  <Parameter name="APID" parameterTypeRef="U8"/>
  <Parameter name="KIND" parameterTypeRef="U8"/>
</ParameterSet>
<ContainerSet>
  <SequenceContainer name="Header" abstract="true">
    <EntryList><ParameterRefEntry parameterRef="APID"/></EntryList>
  </SequenceContainer>
  <SequenceContainer name="Group" abstract="true">
    <EntryList><ParameterRefEntry parameterRef="KIND"/></EntryList>
    <BaseContainer containerRef="Header">
      <RestrictionCriteria><Comparison parameterRef="APID" value="5"/></RestrictionCriteria>
    </BaseContainer>
  </SequenceContainer>
  <SequenceContainer name="Leaf">
    <EntryList/>
    <BaseContainer containerRef="Group">
      <RestrictionCriteria><Comparison parameterRef="KIND" value="2"/></RestrictionCriteria>
    </BaseContainer>
  </SequenceContainer>
</ContainerSet>`)), "Leaf")
		name, value := identifierOf(m)
		Expect(name).To(Equal("KIND"))
		Expect(value).To(Equal(unsignedRaw(2)))
	})

	It("Should inherit the restriction of a base container", func(ctx SpecContext) {
		m := messageNamed(importXTCE(ctx, xtceDoc(xtceTypes+`
<ParameterSet><Parameter name="APID" parameterTypeRef="U8"/></ParameterSet>
<ContainerSet>
  <SequenceContainer name="Header" abstract="true">
    <EntryList><ParameterRefEntry parameterRef="APID"/></EntryList>
  </SequenceContainer>
  <SequenceContainer name="Group" abstract="true">
    <EntryList/>
    <BaseContainer containerRef="Header">
      <RestrictionCriteria><Comparison parameterRef="APID" value="5"/></RestrictionCriteria>
    </BaseContainer>
  </SequenceContainer>
  <SequenceContainer name="Leaf">
    <EntryList/>
    <BaseContainer containerRef="Group"/>
  </SequenceContainer>
</ContainerSet>`)), "Leaf")
		name, value := identifierOf(m)
		Expect(name).To(Equal("APID"))
		Expect(value).To(Equal(unsignedRaw(5)))
	})

	It(
		"Should give a container with no restriction no identifier",
		func(ctx SpecContext) {
			m := messageNamed(importXTCE(ctx, xtceOne(
				`<IntegerParameterType name="T"><IntegerDataEncoding/></IntegerParameterType>`,
			)), "M")
			Expect(binaryPayloadOf(m).Identifier).To(BeNil())
		},
	)

	It(
		"Should place entries by their location in the container",
		func(ctx SpecContext) {
			m := messageNamed(importXTCE(ctx, xtceDoc(xtceTypes+`
<ParameterSet>
  <Parameter name="A" parameterTypeRef="U8"/>
  <Parameter name="B" parameterTypeRef="U4"/>
  <Parameter name="C" parameterTypeRef="U8"/>
  <Parameter name="D" parameterTypeRef="U16"/>
</ParameterSet>
<ContainerSet>
  <SequenceContainer name="Inner">
    <EntryList>
      <ParameterRefEntry parameterRef="C"/>
      <ParameterRefEntry parameterRef="D">
        <LocationInContainerInBits referenceLocation="containerStart">
          <FixedValue>16</FixedValue>
        </LocationInContainerInBits>
      </ParameterRefEntry>
    </EntryList>
  </SequenceContainer>
  <SequenceContainer name="M">
    <EntryList>
      <ParameterRefEntry parameterRef="A"/>
      <ParameterRefEntry parameterRef="B">
        <LocationInContainerInBits><FixedValue>4</FixedValue></LocationInContainerInBits>
      </ParameterRefEntry>
      <ContainerRefEntry containerRef="Inner">
        <LocationInContainerInBits referenceLocation="containerStart">
          <FixedValue>24</FixedValue>
        </LocationInContainerInBits>
      </ContainerRefEntry>
    </EntryList>
  </SequenceContainer>
</ContainerSet>`)), "M")
			big, unsigned := icd.ByteOrderBigEndian, payload.KindUnsigned
			Expect(layoutOf(m)).To(Equal(map[string]xtceLayout{
				"A": {7, 8, big, unsigned},
				"B": {11, 4, big, unsigned},
				"C": {31, 8, big, unsigned},
				"D": {47, 16, big, unsigned},
			}))
			Expect(*binaryPayloadOf(m).Length).To(Equal(uint16(7)))
		},
	)

	It("Should resolve references across SpaceSystems", func(ctx SpecContext) {
		messages := importXTCE(ctx, []byte(`<SpaceSystem name="Root">
<TelemetryMetaData>`+xtceTypes+`
  <ParameterSet><Parameter name="APID" parameterTypeRef="U8"/></ParameterSet>
  <ContainerSet>
    <SequenceContainer name="Header" abstract="true">
      <EntryList><ParameterRefEntry parameterRef="APID"/></EntryList>
    </SequenceContainer>
  </ContainerSet>
</TelemetryMetaData>
<SpaceSystem name="A">
  <TelemetryMetaData>
    <ParameterSet><Parameter name="X" parameterTypeRef="U16"/></ParameterSet>
    <ContainerSet>
      <SequenceContainer name="Packet">
        <EntryList><ParameterRefEntry parameterRef="X"/></EntryList>
        <BaseContainer containerRef="/Root/Header">
          <RestrictionCriteria>
            <Comparison parameterRef="../APID" value="1"/>
          </RestrictionCriteria>
        </BaseContainer>
      </SequenceContainer>
    </ContainerSet>
  </TelemetryMetaData>
</SpaceSystem>
<SpaceSystem name="B">
  <TelemetryMetaData>
    <ParameterSet><Parameter name="Y" parameterTypeRef="/Root/U4"/></ParameterSet>
    <ContainerSet>
      <SequenceContainer name="Packet">
        <EntryList>
          <ParameterRefEntry parameterRef="Y"/>
          <ParameterRefEntry parameterRef="../A/X"/>
        </EntryList>
        <BaseContainer containerRef="Header">
          <RestrictionCriteria><Comparison parameterRef="APID" value="2"/></RestrictionCriteria>
        </BaseContainer>
      </SequenceContainer>
    </ContainerSet>
  </TelemetryMetaData>
</SpaceSystem>
</SpaceSystem>`))
		Expect(messages).To(HaveLen(2))
		a := messageNamed(messages, "Root/A/Packet")
		Expect(layoutOf(a)).To(HaveKey("X"))
		b := messageNamed(messages, "Root/B/Packet")
		Expect(layoutOf(b)).To(HaveKeyWithValue(
			"X", xtceLayout{11, 16, icd.ByteOrderBigEndian, payload.KindUnsigned},
		))
		_, value := identifierOf(b)
		Expect(value).To(Equal(unsignedRaw(2)))
	})

	DescribeTable("Should read the encoding of a type",
		func(ctx SpecContext, typ string, want xtceLayout) {
			m := messageNamed(importXTCE(ctx, xtceOne(typ)), "M")
			Expect(layoutOf(m)).To(HaveKeyWithValue("P", want))
		},
		Entry("a little-endian integer in one byte as big-endian",
			`<IntegerParameterType name="T">
<IntegerDataEncoding sizeInBits="4" byteOrder="leastSignificantByteFirst"/>
</IntegerParameterType>`,
			xtceLayout{15, 4, icd.ByteOrderBigEndian, payload.KindUnsigned},
		),
		Entry("the twosCompliment spelling of older files",
			`<IntegerParameterType name="T">
<IntegerDataEncoding sizeInBits="16" encoding="twosCompliment"/>
</IntegerParameterType>`,
			xtceLayout{15, 16, icd.ByteOrderBigEndian, payload.KindInteger},
		),
		Entry("a 64-bit float",
			`<FloatParameterType name="T">
<FloatDataEncoding sizeInBits="64" encoding="IEEE754"/>
</FloatParameterType>`,
			xtceLayout{15, 64, icd.ByteOrderBigEndian, payload.KindFloat},
		),
		Entry("a 32-bit float by default",
			`<FloatParameterType name="T"><FloatDataEncoding/></FloatParameterType>`,
			xtceLayout{15, 32, icd.ByteOrderBigEndian, payload.KindFloat},
		),
	)

	It("Should scale a valid range of raw values", func(ctx SpecContext) {
		m := messageNamed(importXTCE(ctx, xtceOne(`<FloatParameterType name="T">
<IntegerDataEncoding>
  <DefaultCalibrator><PolynomialCalibrator>
    <Term coefficient="100" exponent="0"/>
    <Term coefficient="-2" exponent="1"/>
  </PolynomialCalibrator></DefaultCalibrator>
</IntegerDataEncoding>
<ValidRange minInclusive="10" maxInclusive="20" validRangeAppliesToCalibrated="false"/>
</FloatParameterType>`)), "M")
		p := fieldNamed(m, "P")
		Expect(p.Min).To(Equal(new(60.0)))
		Expect(p.Max).To(Equal(new(80.0)))
	})

	DescribeTable(
		"Should read a document in any XTCE namespace",
		func(ctx SpecContext, open string) {
			messages := importXTCE(ctx, []byte(open+`<TelemetryMetaData>`+xtceTypes+`
<ParameterSet><Parameter name="A" parameterTypeRef="U8"/></ParameterSet>
<ContainerSet><SequenceContainer name="M">
<EntryList><ParameterRefEntry parameterRef="A"/></EntryList>
</SequenceContainer></ContainerSet>
</TelemetryMetaData></SpaceSystem>`))
			Expect(layoutOf(messageNamed(messages, "M"))).To(HaveKey("A"))
		},
		Entry(
			"XTCE 1.1",
			`<SpaceSystem xmlns="http://www.omg.org/space/xtce" name="S">`,
		),
		Entry("no namespace", `<SpaceSystem name="S">`),
	)

	DescribeTable(
		"Should refuse a document that it cannot read",
		func(ctx SpecContext, data []byte, message string) {
			Expect(importFile(ctx, icd.ImportFormatXTCE, data)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("an empty document", []byte(""), "the document is empty"),
		Entry(
			"XML that is not well formed",
			[]byte("<SpaceSystem"),
			"XML syntax error",
		),
		Entry("another root element", []byte(`<Container/>`),
			"the root element is Container, not SpaceSystem"),
		Entry("a container with no name", xtceDoc(xtceTypes+`<ContainerSet>
<SequenceContainer name=" "><EntryList/></SequenceContainer></ContainerSet>`),
			`"/S" has a SequenceContainer with no name`),
		Entry("a parameter with no name", xtceDoc(xtceTypes+`<ParameterSet>
<Parameter parameterTypeRef="U8"/></ParameterSet>`), `"/S" has a Parameter with no name`),
		Entry("no container", xtceDoc(xtceTypes),
			"the document has no telemetry container"),
		Entry("a missing parameter", xtceDoc(xtceTypes+`<ContainerSet>
<SequenceContainer name="M">
<EntryList><ParameterRefEntry parameterRef="Nope"/></EntryList>
</SequenceContainer></ContainerSet>`), `"/S/M": parameter "Nope" does not exist`),
		Entry("a missing included container", xtceDoc(xtceTypes+`<ContainerSet>
<SequenceContainer name="M">
<EntryList><ContainerRefEntry containerRef="Nope"/></EntryList>
</SequenceContainer></ContainerSet>`), `"/S/M": container "Nope" does not exist`),
		Entry("a missing type", xtceDoc(xtceTypes+`
<ParameterSet><Parameter name="A" parameterTypeRef="Nope"/></ParameterSet>
<ContainerSet><SequenceContainer name="M">
<EntryList><ParameterRefEntry parameterRef="A"/></EntryList>
</SequenceContainer></ContainerSet>`), `parameter A: type "Nope" does not exist`),
		Entry("a missing base container", xtceDoc(xtceTypes+`<ContainerSet>
<SequenceContainer name="M"><EntryList/><BaseContainer containerRef="Nope"/>
</SequenceContainer></ContainerSet>`), `"/S/M": base container "Nope" does not exist`),
		Entry("a container that includes itself", xtceDoc(xtceTypes+`<ContainerSet>
<SequenceContainer name="A">
<EntryList><ContainerRefEntry containerRef="B"/></EntryList>
</SequenceContainer>
<SequenceContainer name="B">
<EntryList><ContainerRefEntry containerRef="A"/></EntryList>
</SequenceContainer>
<SequenceContainer name="M">
<EntryList><ContainerRefEntry containerRef="A"/></EntryList>
</SequenceContainer></ContainerSet>`), "extends or includes itself"),
		Entry("a parameter twice in one container", xtceDoc(xtceTypes+`
<ParameterSet><Parameter name="A" parameterTypeRef="U8"/></ParameterSet>
<ContainerSet><SequenceContainer name="M">
<EntryList>
  <ParameterRefEntry parameterRef="A"/>
  <ParameterRefEntry parameterRef="A"/>
</EntryList>
</SequenceContainer></ContainerSet>`), `"/S/M" holds more than one parameter named A`),
		Entry("a string type", xtceOne(`<StringParameterType name="T">
<StringDataEncoding/></StringParameterType>`),
			"parameter P: StringParameterType is not supported"),
		Entry("a type with a base type", xtceOne(`<IntegerParameterType name="T"
baseType="U8"/>`), "parameter P: the baseType of type T is not supported"),
		Entry("a binary encoding", xtceOne(`<IntegerParameterType name="T">
<BinaryDataEncoding/></IntegerParameterType>`),
			"parameter P: BinaryDataEncoding is not supported"),
		Entry("two encodings", xtceOne(`<FloatParameterType name="T">
<IntegerDataEncoding/><FloatDataEncoding/></FloatParameterType>`),
			"parameter P: type T has more than one data encoding"),
		Entry("a sign-magnitude integer", xtceOne(`<IntegerParameterType name="T">
<IntegerDataEncoding encoding="signMagnitude"/></IntegerParameterType>`),
			"the integer encoding signMagnitude is not supported"),
		Entry("an integer wider than 64 bits", xtceOne(`<IntegerParameterType name="T">
<IntegerDataEncoding sizeInBits="65"/></IntegerParameterType>`),
			"an integer of 65 bits is not supported"),
		Entry("a 16-bit float", xtceOne(`<FloatParameterType name="T">
<FloatDataEncoding sizeInBits="16"/></FloatParameterType>`),
			"a 16-bit float is not supported"),
		Entry("a MIL-STD-1750A float", xtceOne(`<FloatParameterType name="T">
<FloatDataEncoding encoding="MILSTD_1750A"/></FloatParameterType>`),
			"the float encoding MILSTD_1750A is not supported"),
		Entry("least significant bit first", xtceOne(`<IntegerParameterType name="T">
<IntegerDataEncoding bitOrder="leastSignificantBitFirst"/></IntegerParameterType>`),
			"the bit order leastSignificantBitFirst is not supported"),
		Entry(
			"a little-endian value off a byte boundary",
			xtceOne(`<IntegerParameterType
name="T"><IntegerDataEncoding sizeInBits="12" byteOrder="leastSignificantByteFirst"/>
</IntegerParameterType>`),
			"a leastSignificantByteFirst value that does not start and end on a byte",
		),
		Entry("a spline calibrator", xtceOne(`<FloatParameterType name="T">
<IntegerDataEncoding><DefaultCalibrator><SplineCalibrator/></DefaultCalibrator>
</IntegerDataEncoding></FloatParameterType>`), "SplineCalibrator is not supported"),
		Entry("a quadratic calibrator", xtceOne(`<FloatParameterType name="T">
<IntegerDataEncoding><DefaultCalibrator><PolynomialCalibrator>
<Term coefficient="1" exponent="1"/><Term coefficient="0.5" exponent="2"/>
</PolynomialCalibrator></DefaultCalibrator></IntegerDataEncoding>
</FloatParameterType>`), "a PolynomialCalibrator of degree 2 or more is not supported"),
		Entry("a calibrator with no linear term", xtceOne(`<FloatParameterType name="T">
<IntegerDataEncoding><DefaultCalibrator><PolynomialCalibrator>
<Term coefficient="1" exponent="0"/>
</PolynomialCalibrator></DefaultCalibrator></IntegerDataEncoding>
</FloatParameterType>`), "a PolynomialCalibrator with no linear term is not supported"),
		Entry("context calibrators", xtceOne(`<FloatParameterType name="T">
<IntegerDataEncoding><ContextCalibratorList/></IntegerDataEncoding>
</FloatParameterType>`), "ContextCalibratorList is not supported"),
		Entry(
			"a calibrator on an enumeration",
			xtceOne(`<EnumeratedParameterType name="T">
<IntegerDataEncoding><DefaultCalibrator><PolynomialCalibrator>
<Term coefficient="1" exponent="1"/>
</PolynomialCalibrator></DefaultCalibrator></IntegerDataEncoding>
</EnumeratedParameterType>`),
			"the DefaultCalibrator of EnumeratedParameterType T is not supported",
		),
		Entry(
			"a dynamic location",
			xtceDoc(xtceTypes+`
<ParameterSet><Parameter name="A" parameterTypeRef="U8"/></ParameterSet>
<ContainerSet><SequenceContainer name="M"><EntryList>
<ParameterRefEntry parameterRef="A">
<LocationInContainerInBits><DynamicValue/></LocationInContainerInBits>
</ParameterRefEntry>
</EntryList></SequenceContainer></ContainerSet>`),
			"a LocationInContainerInBits in /S/M that is not a FixedValue is not supported",
		),
		Entry("a location from the end of the container", xtceDoc(xtceTypes+`
<ParameterSet><Parameter name="A" parameterTypeRef="U8"/></ParameterSet>
<ContainerSet><SequenceContainer name="M"><EntryList>
<ParameterRefEntry parameterRef="A">
<LocationInContainerInBits referenceLocation="containerEnd">
<FixedValue>8</FixedValue></LocationInContainerInBits>
</ParameterRefEntry>
</EntryList></SequenceContainer></ContainerSet>`),
			"a referenceLocation of containerEnd in /S/M is not supported"),
		Entry("an entry before its container", xtceDoc(xtceTypes+`
<ParameterSet><Parameter name="A" parameterTypeRef="U8"/></ParameterSet>
<ContainerSet><SequenceContainer name="M"><EntryList>
<ParameterRefEntry parameterRef="A">
<LocationInContainerInBits><FixedValue>-1</FixedValue></LocationInContainerInBits>
</ParameterRefEntry>
</EntryList></SequenceContainer></ContainerSet>`),
			`"/S/M": an entry starts before its container`),
		Entry("an entry past the last bit", xtceDoc(xtceTypes+`
<ParameterSet><Parameter name="A" parameterTypeRef="U8"/></ParameterSet>
<ContainerSet><SequenceContainer name="M"><EntryList>
<ParameterRefEntry parameterRef="A">
<LocationInContainerInBits><FixedValue>65530</FixedValue></LocationInContainerInBits>
</ParameterRefEntry>
</EntryList></SequenceContainer></ContainerSet>`),
			"parameter A ends past the 65536 bits that a message can hold"),
		Entry("a repeated entry", xtceDoc(xtceTypes+`
<ParameterSet><Parameter name="A" parameterTypeRef="U8"/></ParameterSet>
<ContainerSet><SequenceContainer name="M"><EntryList>
<ParameterRefEntry parameterRef="A"><RepeatEntry/></ParameterRefEntry>
</EntryList></SequenceContainer></ContainerSet>`),
			"the RepeatEntry of a ParameterRefEntry in /S/M is not supported"),
		Entry("a conditional entry", xtceDoc(xtceTypes+`
<ParameterSet><Parameter name="A" parameterTypeRef="U8"/></ParameterSet>
<ContainerSet><SequenceContainer name="M"><EntryList>
<ParameterRefEntry parameterRef="A"><IncludeCondition/></ParameterRefEntry>
</EntryList></SequenceContainer></ContainerSet>`),
			"the IncludeCondition of a ParameterRefEntry in /S/M is not supported"),
		Entry("an array entry", xtceDoc(xtceTypes+`<ContainerSet>
<SequenceContainer name="M">
<EntryList><ArrayParameterRefEntry parameterRef="A"/></EntryList>
</SequenceContainer></ContainerSet>`), "ArrayParameterRefEntry in /S/M is not supported"),
		Entry("a container size", xtceDoc(xtceTypes+`<ContainerSet>
<SequenceContainer name="M"><BinaryEncoding/><EntryList/>
</SequenceContainer></ContainerSet>`),
			"the BinaryEncoding of container /S/M is not supported"),
		Entry("a list of two comparisons", xtceRestricted(
			`<IntegerParameterType name="T"><IntegerDataEncoding/></IntegerParameterType>`,
			`<ComparisonList>
<Comparison parameterRef="K" value="1"/><Comparison parameterRef="V" value="2"/>
</ComparisonList>`,
		), "a ComparisonList with 2 comparisons, as an ICD message matches one field"),
		Entry("a boolean expression", xtceRestricted(
			`<IntegerParameterType name="T"><IntegerDataEncoding/></IntegerParameterType>`,
			`<BooleanExpression/>`,
		), "the BooleanExpression restriction of /S/M is not supported"),
		Entry("another comparison operator", xtceRestricted(
			`<IntegerParameterType name="T"><IntegerDataEncoding/></IntegerParameterType>`,
			`<Comparison parameterRef="K" value="1" comparisonOperator="&gt;"/>`,
		), "the comparison operator > is not supported"),
		Entry("a comparison on a float", xtceRestricted(
			`<FloatParameterType name="T"><FloatDataEncoding/></FloatParameterType>`,
			`<Comparison parameterRef="K" value="1"/>`,
		), "a float field cannot be an identifier"),
		Entry("a value too wide for its field", xtceRestricted(
			`<IntegerParameterType name="T"><IntegerDataEncoding sizeInBits="4"/>
</IntegerParameterType>`,
			`<Comparison parameterRef="K" value="16"/>`,
		), "16 does not fit in 4 bits"),
		Entry("a positive value too wide for a signed 64-bit field", xtceRestricted(
			`<IntegerParameterType name="T">
<IntegerDataEncoding sizeInBits="64" encoding="twosComplement"/>
</IntegerParameterType>`,
			`<Comparison parameterRef="K" value="9223372036854775808"/>`,
		), "9223372036854775808 does not fit in 64 bits"),
		Entry("a negative value too wide for a signed 64-bit field", xtceRestricted(
			`<IntegerParameterType name="T">
<IntegerDataEncoding sizeInBits="64" encoding="twosComplement"/>
</IntegerParameterType>`,
			`<Comparison parameterRef="K" value="-9223372036854775809"/>`,
		), "-9223372036854775809 does not fit in 64 bits"),
		Entry("a negative value of an unsigned field", xtceRestricted(
			`<IntegerParameterType name="T"><IntegerDataEncoding/></IntegerParameterType>`,
			`<Comparison parameterRef="K" value="-1"/>`,
		), "-1 is negative"),
		Entry("a calibrated value that no raw value gives", xtceRestricted(
			`<FloatParameterType name="T"><IntegerDataEncoding><DefaultCalibrator>
<PolynomialCalibrator><Term coefficient="2" exponent="1"/></PolynomialCalibrator>
</DefaultCalibrator></IntegerDataEncoding></FloatParameterType>`,
			`<Comparison parameterRef="K" value="3"/>`,
		), "no raw value decodes to 3"),
		Entry("an unknown enumeration label", xtceRestricted(
			`<EnumeratedParameterType name="T"><IntegerDataEncoding/>
<EnumerationList><Enumeration value="1" label="A"/></EnumerationList>
</EnumeratedParameterType>`,
			`<Comparison parameterRef="K" value="B"/>`,
		), `"B" is not a label of type T`),
		Entry("a comparison on a parameter that does not exist", xtceRestricted(
			`<IntegerParameterType name="T"><IntegerDataEncoding/></IntegerParameterType>`,
			`<Comparison parameterRef="Z" value="1"/>`,
		), `"/S/M": parameter "Z" does not exist`),
		Entry(
			"a comparison on a parameter the message does not hold",
			xtceDoc(xtceTypes+`
<ParameterSet>
  <Parameter name="A" parameterTypeRef="U8"/>
  <Parameter name="B" parameterTypeRef="U8"/>
</ParameterSet>
<ContainerSet>
  <SequenceContainer name="H" abstract="true"><EntryList/></SequenceContainer>
  <SequenceContainer name="M">
    <EntryList><ParameterRefEntry parameterRef="A"/></EntryList>
    <BaseContainer containerRef="H">
      <RestrictionCriteria><Comparison parameterRef="B" value="1"/></RestrictionCriteria>
    </BaseContainer>
  </SequenceContainer>
</ContainerSet>`),
			"the restriction compares parameter B, which the message does not hold",
		),
		Entry(
			"an enumeration with no integer encoding",
			xtceOne(`<EnumeratedParameterType
name="T"><FloatDataEncoding/></EnumeratedParameterType>`),
			"EnumeratedParameterType T with no IntegerDataEncoding is not supported",
		),
		Entry("containers that include each other into too many entries",
			xtceNested(40), "lays out more than"),
		Entry("messages that extend a long chain of empty containers",
			xtceChain(1100, 1000), "lays out more than 1048576 entries and containers"),
		Entry("two types with one name", xtceDoc(`<ParameterTypeSet>
<IntegerParameterType name="T"><IntegerDataEncoding/></IntegerParameterType>
<IntegerParameterType name="T"><IntegerDataEncoding/></IntegerParameterType>
</ParameterTypeSet>`), `"/S" has more than one type named T`),
		Entry("two parameters with one name", xtceDoc(xtceTypes+`<ParameterSet>
<Parameter name="A" parameterTypeRef="U8"/><Parameter name="A" parameterTypeRef="U8"/>
</ParameterSet>`), `"/S" has more than one parameter named A`),
		Entry("two containers with one name", xtceDoc(xtceTypes+`<ContainerSet>
<SequenceContainer name="M"><EntryList/></SequenceContainer>
<SequenceContainer name="M"><EntryList/></SequenceContainer>
</ContainerSet>`), `"/S" has more than one container named M`),
		Entry("two SpaceSystems with one name", []byte(`<SpaceSystem name="S">
<SpaceSystem name="X"/><SpaceSystem name="X"/></SpaceSystem>`),
			`"/S" has more than one SpaceSystem named X`),
		Entry("a type with no data encoding",
			xtceOne(`<IntegerParameterType name="T"/>`),
			"parameter P: type T has no data encoding"),
		Entry("a math calibrator", xtceOne(`<FloatParameterType name="T">
<IntegerDataEncoding><DefaultCalibrator><MathOperationCalibrator/></DefaultCalibrator>
</IntegerDataEncoding></FloatParameterType>`), "MathOperationCalibrator is not supported"),
		Entry("an empty calibrator", xtceOne(`<FloatParameterType name="T">
<IntegerDataEncoding><DefaultCalibrator/></IntegerDataEncoding></FloatParameterType>`),
			"a DefaultCalibrator with no PolynomialCalibrator is not supported"),
		Entry("an invalid coefficient", xtceOne(`<FloatParameterType name="T">
<IntegerDataEncoding><DefaultCalibrator><PolynomialCalibrator>
<Term coefficient="x" exponent="1"/>
</PolynomialCalibrator></DefaultCalibrator></IntegerDataEncoding>
</FloatParameterType>`), `the coefficient "x" is not supported`),
		Entry("an invalid exponent", xtceOne(`<FloatParameterType name="T">
<IntegerDataEncoding><DefaultCalibrator><PolynomialCalibrator>
<Term coefficient="1" exponent="x"/>
</PolynomialCalibrator></DefaultCalibrator></IntegerDataEncoding>
</FloatParameterType>`), `the exponent "x" is not supported`),
		Entry("a byte order list", xtceOne(`<IntegerParameterType name="T">
<IntegerDataEncoding sizeInBits="16"><ByteOrderList/></IntegerDataEncoding>
</IntegerParameterType>`), "ByteOrderList is not supported"),
		Entry("an invalid valid range", xtceOne(`<IntegerParameterType name="T">
<IntegerDataEncoding/><ValidRange minInclusive="x"/></IntegerParameterType>`),
			`parameter P: invalid ValidRange minInclusive "x"`),
		Entry("an exclusive valid range minimum", xtceOne(`<FloatParameterType name="T">
<FloatDataEncoding/><ValidRange minExclusive="10"/></FloatParameterType>`),
			"parameter P: the ValidRange minExclusive is not supported"),
		Entry("an exclusive valid range maximum", xtceOne(`<FloatParameterType name="T">
<FloatDataEncoding/><ValidRange maxExclusive="20"/></FloatParameterType>`),
			"parameter P: the ValidRange maxExclusive is not supported"),
		Entry("an invalid location", xtceDoc(xtceTypes+`
<ParameterSet><Parameter name="A" parameterTypeRef="U8"/></ParameterSet>
<ContainerSet><SequenceContainer name="M"><EntryList>
<ParameterRefEntry parameterRef="A">
<LocationInContainerInBits><FixedValue>x</FixedValue></LocationInContainerInBits>
</ParameterRefEntry>
</EntryList></SequenceContainer></ContainerSet>`),
			`"/S/M": invalid LocationInContainerInBits "x"`),
		Entry("a custom algorithm restriction", xtceRestricted(
			`<IntegerParameterType name="T"><IntegerDataEncoding/></IntegerParameterType>`,
			`<CustomAlgorithm/>`,
		), "the CustomAlgorithm restriction of /S/M is not supported"),
		Entry("a next container restriction", xtceRestricted(
			`<IntegerParameterType name="T"><IntegerDataEncoding/></IntegerParameterType>`,
			`<NextContainer/>`,
		), "the NextContainer restriction of /S/M is not supported"),
		Entry("an empty restriction", xtceRestricted(
			`<IntegerParameterType name="T"><IntegerDataEncoding/></IntegerParameterType>`,
			``,
		), `"/S/M": the restriction of /S/M is empty`),
		Entry("a value that does not fit the parameter", xtceRestricted(
			`<IntegerParameterType name="T"><IntegerDataEncoding/></IntegerParameterType>`,
			`<Comparison parameterRef="K" value="300"/>`,
		), `"/S/M": the restriction on parameter K: `),
		Entry("a comparison of a later instance", xtceRestricted(
			`<IntegerParameterType name="T"><IntegerDataEncoding/></IntegerParameterType>`,
			`<Comparison parameterRef="K" value="1" instance="1"/>`,
		), "a comparison of instance 1 is not supported"),
		Entry("an enumeration label for a range of values", xtceRestricted(
			`<EnumeratedParameterType name="T"><IntegerDataEncoding/>
<EnumerationList><Enumeration value="1" maxValue="3" label="A"/></EnumerationList>
</EnumeratedParameterType>`,
			`<Comparison parameterRef="K" value="A"/>`,
		), `label "A" stands for a range of values`),
		Entry(
			"messages matched by different parameters that leave out a restriction",
			xtceStacked(`<Comparison parameterRef="KIND" value="2"/>`, ""),
			`"/S/A" and "/S/B" are matched by different bits (parameters KIND and APID)`,
		),
		Entry(
			"messages that match one parameter at different bits",
			xtceDoc(xtceTypes+`
<ParameterSet>
  <Parameter name="APID" parameterTypeRef="U8"/>
  <Parameter name="PAD" parameterTypeRef="U8"/>
  <Parameter name="KIND" parameterTypeRef="U8"/>
</ParameterSet>
<ContainerSet>
  <SequenceContainer name="H" abstract="true">
    <EntryList><ParameterRefEntry parameterRef="APID"/></EntryList>
  </SequenceContainer>
  <SequenceContainer name="G1" abstract="true">
    <EntryList><ParameterRefEntry parameterRef="KIND"/></EntryList>
    <BaseContainer containerRef="H">
      <RestrictionCriteria><Comparison parameterRef="APID" value="5"/></RestrictionCriteria>
    </BaseContainer>
  </SequenceContainer>
  <SequenceContainer name="G2" abstract="true">
    <EntryList>
      <ParameterRefEntry parameterRef="PAD"/>
      <ParameterRefEntry parameterRef="KIND"/>
    </EntryList>
    <BaseContainer containerRef="H">
      <RestrictionCriteria><Comparison parameterRef="APID" value="6"/></RestrictionCriteria>
    </BaseContainer>
  </SequenceContainer>
  <SequenceContainer name="A"><EntryList/>
    <BaseContainer containerRef="G1">
      <RestrictionCriteria><Comparison parameterRef="KIND" value="1"/></RestrictionCriteria>
    </BaseContainer>
  </SequenceContainer>
  <SequenceContainer name="C"><EntryList/>
    <BaseContainer containerRef="G2">
      <RestrictionCriteria><Comparison parameterRef="KIND" value="2"/></RestrictionCriteria>
    </BaseContainer>
  </SequenceContainer>
</ContainerSet>`),
			`"/S/A" and "/S/C" are matched by different bits (parameters KIND and KIND)`,
		),
		Entry(
			"messages that only a left-out restriction tells apart",
			xtceStacked(
				`<Comparison parameterRef="KIND" value="2"/>`,
				`<Comparison parameterRef="KIND" value="2"/>`,
			),
			`"/S/A" and "/S/B" both match KIND on the same value`,
		),
		Entry(
			"messages that match the same bits of a signed and an unsigned parameter",
			xtceDoc(`<ParameterTypeSet>
  <IntegerParameterType name="U8"><IntegerDataEncoding/></IntegerParameterType>
  <IntegerParameterType name="I8">
    <IntegerDataEncoding encoding="twosComplement"/>
  </IntegerParameterType>
</ParameterTypeSet>
<ParameterSet>
  <Parameter name="APID" parameterTypeRef="U8"/>
  <Parameter name="KIND" parameterTypeRef="U8"/>
  <Parameter name="SELECTOR" parameterTypeRef="I8"/>
</ParameterSet>
<ContainerSet>
  <SequenceContainer name="H" abstract="true">
    <EntryList><ParameterRefEntry parameterRef="APID"/></EntryList>
  </SequenceContainer>
  <SequenceContainer name="G1" abstract="true">
    <EntryList><ParameterRefEntry parameterRef="KIND"/></EntryList>
    <BaseContainer containerRef="H">
      <RestrictionCriteria><Comparison parameterRef="APID" value="5"/></RestrictionCriteria>
    </BaseContainer>
  </SequenceContainer>
  <SequenceContainer name="G2" abstract="true">
    <EntryList><ParameterRefEntry parameterRef="SELECTOR"/></EntryList>
    <BaseContainer containerRef="H">
      <RestrictionCriteria><Comparison parameterRef="APID" value="6"/></RestrictionCriteria>
    </BaseContainer>
  </SequenceContainer>
  <SequenceContainer name="A"><EntryList/>
    <BaseContainer containerRef="G1">
      <RestrictionCriteria>
        <Comparison parameterRef="KIND" value="255"/>
      </RestrictionCriteria>
    </BaseContainer>
  </SequenceContainer>
  <SequenceContainer name="C"><EntryList/>
    <BaseContainer containerRef="G2">
      <RestrictionCriteria>
        <Comparison parameterRef="SELECTOR" value="-1"/>
      </RestrictionCriteria>
    </BaseContainer>
  </SequenceContainer>
</ContainerSet>`),
			`"/S/A" and "/S/C" both match SELECTOR on the same value`,
		),
	)

	It("Should keep the nearest restrictions when they tell every message apart",
		func(ctx SpecContext) {
			messages := importXTCE(ctx, xtceStacked(
				`<Comparison parameterRef="KIND" value="1"/>`,
				`<Comparison parameterRef="KIND" value="2"/>`,
			))
			name, value := identifierOf(messageNamed(messages, "A"))
			Expect(name).To(Equal("KIND"))
			Expect(value).To(Equal(unsignedRaw(1)))
			name, value = identifierOf(messageNamed(messages, "B"))
			Expect(name).To(Equal("KIND"))
			Expect(value).To(Equal(unsignedRaw(2)))
		},
	)

	It("Should name messages that share a container name by their path",
		func(ctx SpecContext) {
			system := func(name string) string {
				return `<SpaceSystem name="` + name + `"><TelemetryMetaData>
<ParameterSet><Parameter name="A" parameterTypeRef="/R/U8"/></ParameterSet>
<ContainerSet><SequenceContainer name="M">
<EntryList><ParameterRefEntry parameterRef="A"/></EntryList>
</SequenceContainer></ContainerSet>
</TelemetryMetaData></SpaceSystem>`
			}
			messages := importXTCE(ctx, []byte(`<SpaceSystem name="R">
<TelemetryMetaData>`+xtceTypes+`</TelemetryMetaData>`+
				system("One")+system("Two")+`</SpaceSystem>`))
			names := make([]string, len(messages))
			for i, m := range messages {
				names[i] = m.Name
			}
			Expect(names).To(Equal([]string{"R/One/M", "R/Two/M"}))
		})
})
