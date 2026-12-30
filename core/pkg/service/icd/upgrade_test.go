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
	"embed"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"math"
	"strconv"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	v0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

//go:embed testdata/released/v0.62.0/*.hex
var released embed.FS

//go:embed testdata/decode/*.json
var decodeFixtures embed.FS

// decodeReleased returns the ICD that a core/v0.62.0 Core stored in the named file.
func decodeReleased(name string) v0.ICD {
	GinkgoHelper()
	raw := MustSucceed(released.ReadFile("testdata/released/v0.62.0/" + name))
	b := MustSucceed(hex.DecodeString(strings.ReplaceAll(string(raw), "\n", "")))
	var ic v0.ICD
	Expect(orc.Codec.Decode(b, &ic)).To(Succeed())
	return ic
}

// decodeCase is a document of a decode fixture and the JSON value of each sample, or
// null for a field that fails with the error at the same index of failures.
type decodeCase struct {
	Document jsontext.Value   `json:"document"`
	Samples  []jsontext.Value `json:"samples"`
	Failures []decodeFailure  `json:"failures"`
}

// decodeFailure is a field of a decode case that fails with Error.
type decodeFailure struct {
	Binding int    `json:"binding"`
	Error   string `json:"error"`
}

// decodeFixture is the messages of one source from testdata/decode, which the Go codec
// specs and the Driver also read, the error that creating a decoder returns, and the
// cases it decodes.
type decodeFixture struct {
	Error    string `json:"error"`
	Messages []struct {
		Name     string           `json:"name"`
		Payload  icd.Payload      `json:"payload"`
		Bindings []fixtureBinding `json:"bindings"`
	} `json:"messages"`
	Cases []decodeCase `json:"cases"`
}

// fixtureBinding is a codec.Binding as a decode fixture writes it.
type fixtureBinding struct {
	Field    icd.FieldKey   `json:"field"`
	DataType telem.DataType `json:"data_type"`
}

// sampleText returns data, a sample of dt, as JSON text.
func sampleText(dt telem.DataType, data []byte) string {
	GinkgoHelper()
	switch dt {
	case telem.Float64T:
		f := math.Float64frombits(telem.ByteOrder.Uint64(data))
		return strconv.FormatFloat(f, 'f', -1, 64)
	case telem.Int64T:
		return strconv.FormatInt(int64(telem.ByteOrder.Uint64(data)), 10)
	case telem.Uint64T:
		return strconv.FormatUint(telem.ByteOrder.Uint64(data), 10)
	case telem.Uint8T:
		return strconv.Itoa(int(data[0]))
	case telem.Float32T, telem.Int32T, telem.Int16T, telem.Int8T, telem.Uint32T,
		telem.Uint16T, telem.TimestampT, telem.UUIDT, telem.StringT, telem.BytesT,
		telem.JSONT, telem.BooleanT, telem.VideoT:
		fallthrough
	default:
		Fail("no sample text for data type " + string(dt))
		return ""
	}
}

// releasedCANIdentifiers are the identifiers of the messages in can.hex and can.json,
// as this version reads them.
var releasedCANIdentifiers = []icd.CANIdentifier{
	{ID: 0x101, Transport: icd.Transport{Variant: icd.FrameTransport{}}},
	{
		ID:        0x18FECA00,
		Extended:  true,
		Fd:        true,
		Mask:      new(uint32(0x03FFFF00)),
		Transport: icd.Transport{Variant: icd.FrameTransport{}},
	},
	{
		ID:              0x7FF,
		Fd:              true,
		BitrateSwitched: true,
		Transport:       icd.Transport{Variant: icd.FrameTransport{}},
	},
}

// canIdentifiers returns the CAN identifier of each of messages.
func canIdentifiers(messages []icd.Message) []icd.CANIdentifier {
	GinkgoHelper()
	return lo.Map(messages, func(m icd.Message, _ int) icd.CANIdentifier {
		return canIdentifier(m)
	})
}

var _ = Describe("Upgrade", func() {
	It("Should key ICDs by the type name that v0 used", func() {
		Expect(types.Name[v0.ICD]()).To(Equal("ICD"))
		Expect(types.Name[icd.ICD]()).To(Equal("ICD"))
	})

	It("Should read a stored v0 ICD with no framing", func(ctx SpecContext) {
		upgradeDB := openDB()
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v0.Key, *v0.ICD]{DB: upgradeDB}))
		field := v0.BinaryField{
			Key:             uuid.New(),
			Name:            "speed",
			Scale:           1,
			StartBit:        4,
			BitLength:       16,
			ByteOrder:       v0.ByteOrderBigEndian,
			Kind:            payload.KindFloat,
			MultiplexValues: []int32{2},
		}
		old := v0.ICD{
			Key:  uuid.New(),
			Name: "engine",
			Messages: []v0.Message{{
				Key:  uuid.New(),
				Name: "status",
				Payload: v0.Payload{Variant: v0.BinaryPayload{
					Length: new(uint16(4)),
					Fields: []v0.BinaryField{field},
				}},
			}},
		}
		Expect(gorp.NewCreate[v0.Key, *v0.ICD]().Entry(&old).Exec(ctx, upgradeDB)).
			To(Succeed())
		upgradeSvc, _ := openService(ctx, upgradeDB, imex.NewService())
		Expect(retrieveICD(ctx, upgradeSvc, upgradeDB, old.Key)).To(Equal(icd.ICD{
			Key:  old.Key,
			Name: "engine",
			Messages: []icd.Message{{
				Key:  old.Messages[0].Key,
				Name: "status",
				Payload: icd.Payload{Variant: icd.BinaryPayload{
					Length: new(uint16(4)),
					Fields: []icd.BinaryField{{Variant: icd.FloatBinaryField{
						BinaryBaseField: icd.BinaryBaseField{
							BaseField:       field.BaseField,
							StartBit:        4,
							BitLength:       16,
							ByteOrder:       icd.ByteOrderBigEndian,
							MultiplexValues: []int32{2},
						},
					}}},
				}},
			}},
		}))
	})
})

var _ = Describe("Upgrade of the ICDs that 0.62.0 stored", func() {
	// open returns a DB that holds the ICDs that core/v0.62.0 stored in names, and the
	// ICD service that it opens on it, which migrates them.
	open := func(
		ctx SpecContext,
		name string,
	) (*gorp.DB, *icd.Service, *enumeration.Service, icd.ICD) {
		GinkgoHelper()
		upgradeDB := openDB()
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v0.Key, *v0.ICD]{DB: upgradeDB}))
		old := decodeReleased(name)
		Expect(gorp.NewCreate[v0.Key, *v0.ICD]().Entry(&old).Exec(ctx, upgradeDB)).
			To(Succeed())
		upgradeSvc, upgradeEnums := openService(ctx, upgradeDB, imex.NewService())
		ic := retrieveICD(ctx, upgradeSvc, upgradeDB, old.Key)
		return upgradeDB, upgradeSvc, upgradeEnums, ic
	}

	It("Should refuse to delete an enumeration that a migrated ICD links",
		func(ctx SpecContext) {
			upgradeDB, _, upgradeEnums, ic := open(ctx, "plant_a.hex")
			p, ok := ic.Messages[0].Payload.Variant.(icd.JSONPayload)
			Expect(ok).To(BeTrue())
			temp, ok := p.Fields[0].Variant.(icd.FloatJSONField)
			Expect(ok).To(BeTrue())
			Expect(temp.States).ToNot(BeNil())
			deleteTx := DeferClose(upgradeDB.OpenTx())
			Expect(upgradeEnums.NewWriter(deleteTx).Delete(
				ctx,
				temp.States.Enumeration,
			)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("cannot delete enumeration "+
					temp.States.Enumeration.String()+" because icd "+ic.Key.String()+
					" references it through enumeration: validation error"),
			))
		})

	It(
		"Should give each CAN identifier the frame transport and keep its other parts",
		func(ctx SpecContext) {
			_, _, _, ic := open(ctx, "can.hex")
			Expect(canIdentifiers(ic.Messages)).To(Equal(releasedCANIdentifiers))
			Expect(icd.Check(ic, nil)).To(BeEmpty())
		},
	)

	DescribeTable("Should decode the documents of a 0.62.0 decode fixture",
		func(
			ctx SpecContext,
			stored, fixture string,
			changed map[int]decodeCase,
		) {
			upgradeDB, upgradeSvc, _, ic := open(ctx, stored)
			var f decodeFixture
			Expect(json.Unmarshal(
				MustSucceed(decodeFixtures.ReadFile("testdata/decode/"+fixture)),
				&f,
			)).To(Succeed())
			enumerations := MustSucceed(upgradeSvc.Enumerations(ctx, upgradeDB, ic))
			Expect(enumerations).ToNot(BeEmpty())
			p, ok := ic.Messages[0].Payload.Variant.(icd.JSONPayload)
			Expect(ok).To(BeTrue())
			bindings := f.Messages[0].Bindings
			dec := MustSucceed(codec.NewJSON([]codec.JSONMessage{{
				Name:    ic.Messages[0].Name,
				Payload: p,
				Bindings: lo.Map(bindings, func(b fixtureBinding, _ int) codec.Binding {
					return codec.Binding{Field: b.Field, DataType: b.DataType}
				}),
				Enumerations: enumerations,
			}}))
			for i, c := range f.Cases {
				By("case " + strconv.Itoa(i))
				if now, ok := changed[i]; ok {
					c = now
				}
				samples := [][][]byte{make([][]byte, len(bindings))}
				_, ok, failures, err := dec.Decode(c.Document, samples)
				Expect(err).ToNot(HaveOccurred())
				Expect(ok).To(BeTrue())
				Expect(failures).To(HaveLen(len(c.Failures)))
				for j, want := range c.Failures {
					Expect(failures[j].Binding).To(Equal(want.Binding))
					Expect(failures[j].Err).To(MatchError(want.Error))
				}
				for k, b := range bindings {
					if string(c.Samples[k]) == "null" {
						Expect(samples[0][k]).To(BeEmpty(), "binding %d", k)
						continue
					}
					Expect(sampleText(b.DataType, samples[0][k])).
						To(Equal(string(c.Samples[k])), "binding %d", k)
				}
			}
		},
		Entry("with enum values of each number kind and boolean",
			"enum_kinds.hex", "enum_kinds.json", map[int]decodeCase(nil),
		),
		Entry("with scaled enum values, where the label past 2^53 now fails",
			"scaled_enum.hex", "scaled_enum.json", map[int]decodeCase{0: {
				Document: jsontext.Value(`{"temp": "LOW", "count": "MAX"}`),
				Samples:  []jsontext.Value{jsontext.Value("1"), jsontext.Value("null")},
				Failures: []decodeFailure{{
					Binding: 1,
					Error:   `field count: invalid number "MAX": validation error`,
				}},
			}},
		),
	)
})
