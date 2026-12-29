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
	"encoding/json/v2"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// problem is a problem that Check finds, with its path dotted.
type problem struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// problemsOf returns the problems that icd.Check finds in ic, against enumerations.
// Each must wrap validate.ErrValidation.
func problemsOf(ic icd.ICD, enumerations ...enumeration.Enumeration) []problem {
	GinkgoHelper()
	held := lo.KeyBy(enumerations, func(en enumeration.Enumeration) enumeration.Key {
		return en.Key
	})
	return lo.Map(icd.Check(ic, held), func(p validate.PathError, _ int) problem {
		Expect(p).To(MatchError(validate.ErrValidation))
		return problem{Path: strings.Join(p.Path, "."), Message: p.Err.Error()}
	})
}

// withTags returns an ICD with one text message whose tagged fields a, b, and so on
// have the given tags.
func withTags(tags ...string) icd.ICD {
	fields := lo.Map(tags, func(tag string, i int) icd.TextField {
		return icd.TextField{Variant: icd.TaggedTextField{
			BaseField: icd.BaseField{Name: string(rune('a' + i)), Scale: 1},
			Tag:       tag,
		}}
	})
	return icd.ICD{Name: "L", Messages: []icd.Message{textMessage("M", fields...)}}
}

// checkFixture is one ICD from testdata/fixtures. An invalid fixture lists the exact
// problems Check must find, and says whether the Driver's codec also rejects it.
type checkFixture struct {
	Description  string    `json:"description"`
	CodecRejects bool      `json:"codec_rejects"`
	Problems     []problem `json:"problems"`
	ICD          icd.ICD   `json:"icd"`
}

var checkFixtures = os.DirFS("testdata/fixtures")

// checkFixtureEntries returns an entry for each fixture of kind that keep accepts.
func checkFixtureEntries(kind string, keep func(checkFixture) bool) []TableEntry {
	GinkgoHelper()
	paths := lo.Filter(
		MustSucceed(fs.Glob(checkFixtures, kind+"/*.json")),
		func(path string, _ int) bool { return keep(loadCheckFixture(path)) },
	)
	return lo.Map(paths, func(path string, _ int) TableEntry {
		name := strings.TrimSuffix(strings.TrimPrefix(path, kind+"/"), ".json")
		return Entry(name, path)
	})
}

// kindTypes holds, for each field kind, the data type of a channel that takes the field
// unscaled.
var kindTypes = map[payload.Kind]telem.DataType{
	payload.KindFloat:     telem.Float64T,
	payload.KindInteger:   telem.Int64T,
	payload.KindUnsigned:  telem.Uint64T,
	payload.KindBoolean:   telem.BooleanT,
	payload.KindString:    telem.StringT,
	payload.KindTimestamp: telem.TimestampT,
	payload.KindJSON:      telem.JSONT,
	payload.KindUUID:      telem.UUIDT,
	payload.KindBytes:     telem.BytesT,
}

// codecRejects reports whether the Go codec rejects the JSON, text, or binary messages
// of ic under the binding it refuses least: each field binds to the data type of its
// kind, or to float64 when it scales or is text.
func codecRejects(ic icd.ICD) bool {
	var (
		jsonMessages   []codec.JSONMessage
		textMessages   []codec.TextMessage
		binaryMessages []codec.BinaryMessage
	)
	for _, m := range ic.Messages {
		switch p := m.Payload.Variant.(type) {
		case icd.JSONPayload:
			bindings := lo.Map(p.Fields, func(f icd.JSONField, _ int) codec.Binding {
				b, dt := f.Base(), kindTypes[f.Type()]
				if b.Scale != 1 || b.Offset != 0 {
					dt = telem.Float64T
				}
				return codec.Binding{Field: b.Key, DataType: dt}
			})
			jsonMessages = append(jsonMessages, codec.JSONMessage{
				Name: m.Name, Payload: p, Bindings: bindings,
			})
		case icd.TextPayload:
			bindings := lo.Map(p.Fields, func(f icd.TextField, _ int) codec.Binding {
				return codec.Binding{Field: f.Base().Key, DataType: telem.Float64T}
			})
			textMessages = append(textMessages, codec.TextMessage{
				Name: m.Name, Payload: p, Bindings: bindings,
			})
		case icd.BinaryPayload:
			bindings := lo.Map(p.Fields, func(f icd.BinaryField, _ int) codec.Binding {
				b, dt := f.Base(), kindTypes[payload.Kind(f.Kind())]
				if b.Scale != 1 || b.Offset != 0 {
					dt = telem.Float64T
				}
				return codec.Binding{Field: b.Key, DataType: dt}
			})
			binaryMessages = append(binaryMessages, codec.BinaryMessage{
				Name: m.Name, Payload: p, Bindings: bindings,
			})
		}
	}
	if len(jsonMessages) > 0 {
		if _, err := codec.NewJSON(jsonMessages); err != nil {
			return true
		}
	}
	if len(textMessages) > 0 {
		if _, err := codec.NewText(textMessages); err != nil {
			return true
		}
	}
	if len(binaryMessages) > 0 {
		if _, err := codec.NewBinary(binaryMessages); err != nil {
			return true
		}
	}
	return false
}

func anyFixture(checkFixture) bool { return true }

// hasGoCodec reports whether f holds no framing and no CAN identifier, since Go has no
// framer and reads no CAN frames.
func hasGoCodec(f checkFixture) bool {
	return f.ICD.Framing == nil && !lo.SomeBy(f.ICD.Messages, func(m icd.Message) bool {
		p, binary := m.Payload.Variant.(icd.BinaryPayload)
		if !binary || p.Identifier == nil {
			return false
		}
		_, can := p.Identifier.Variant.(icd.CANIdentifier)
		return can
	})
}

// sameMatch reads the error of a codec that refuses two messages for one match: the
// names of the messages, then the value as one of the last four groups.
var sameMatch = regexp.MustCompile(`^messages (\S+) and (\S+) (?:` +
	`match the same (?:identifier value|value) (.+)|` +
	`both match (?:extended )?CAN identifier (\S+)|` +
	`have the same prefix (.+)|` +
	`both match a value at (.+)): validation error$`)

// decodeFixtureEntries returns an entry for each fixture in testdata/decode with more
// than one message.
func decodeFixtureEntries() []TableEntry {
	GinkgoHelper()
	paths := lo.Filter(
		MustSucceed(fs.Glob(decodeFixtures, "testdata/decode/*.json")),
		func(path string, _ int) bool { return len(loadDecodeFixture(path).Messages) > 1 },
	)
	Expect(paths).ToNot(BeEmpty())
	return lo.Map(paths, func(path string, _ int) TableEntry {
		return Entry(strings.TrimSuffix(filepath.Base(path), ".json"), path)
	})
}

func loadDecodeFixture(path string) decodeFixture {
	GinkgoHelper()
	var f decodeFixture
	Expect(json.Unmarshal(MustSucceed(decodeFixtures.ReadFile(path)), &f)).
		To(Succeed())
	return f
}

func loadCheckFixture(path string) checkFixture {
	GinkgoHelper()
	var f checkFixture
	Expect(json.Unmarshal(MustSucceed(fs.ReadFile(checkFixtures, path)), &f)).
		To(Succeed())
	Expect(f.Description).ToNot(BeEmpty())
	return f
}

var _ = Describe("Check", func() {
	DescribeTable("Should find no problems in a valid fixture", func(path string) {
		f := loadCheckFixture(path)
		Expect(f.Problems).To(BeEmpty())
		Expect(problemsOf(f.ICD)).To(BeEmpty())
	}, checkFixtureEntries("valid", anyFixture))

	DescribeTable(
		"Should find exactly the problems an invalid fixture names",
		func(path string) {
			f := loadCheckFixture(path)
			Expect(f.Problems).ToNot(BeEmpty())
			Expect(problemsOf(f.ICD)).To(ConsistOf(f.Problems))
		},
		checkFixtureEntries("invalid", anyFixture),
	)

	DescribeTable("Should build the Go codec of a valid fixture", func(path string) {
		Expect(codecRejects(loadCheckFixture(path).ICD)).To(BeFalse())
	}, checkFixtureEntries("valid", hasGoCodec))

	DescribeTable(
		"Should reject an invalid fixture in the Go codec when it says the codec rejects it",
		func(path string) {
			f := loadCheckFixture(path)
			Expect(codecRejects(f.ICD)).To(Equal(f.CodecRejects))
		},
		checkFixtureEntries("invalid", hasGoCodec),
	)

	It("Should store a valid fixture", func(ctx SpecContext) {
		f := loadCheckFixture("valid/can_multiplexed.json")
		Expect(svc.NewWriter(tx).Create(ctx, &f.ICD)).To(Succeed())
	})

	It("Should return an empty list, not nil, for a valid ICD", func() {
		problems := icd.Check(icd.ICD{Name: "Empty"}, nil)
		Expect(problems).ToNot(BeNil())
		Expect(problems).To(BeEmpty())
	})

	It("Should report a field identifier with no value", func() {
		id := updateBase(binaryField("id", 0, 8), func(b *icd.BinaryBaseField) {
			b.Key = uuid.New()
		})
		m := updateBinary(binaryMessage("M", id), func(p *icd.BinaryPayload) {
			p.Identifier = &icd.Identifier{
				Variant: icd.FieldIdentifier{Field: id.Base().Key},
			}
		})
		m.Key = uuid.New()
		Expect(problemsOf(icd.ICD{Name: "L", Messages: []icd.Message{m}})).To(
			ConsistOf(problem{
				Path:    "messages.0.payload.identifier.value.type",
				Message: "type is required",
			}),
		)
	})

	It("Should find every problem in an ICD, not only the first", func() {
		muxKey := uuid.New()
		mux := updateBase(binaryField("mux", 0, 4), func(b *icd.BinaryBaseField) {
			b.Key = muxKey
		})
		sig := updateBase(binaryField("sig", 8, 8), func(b *icd.BinaryBaseField) {
			b.Scale = 0
			b.Multiplexor = new(muxKey)
			b.MultiplexValues = []int32{16}
		})
		ic := icd.ICD{Messages: []icd.Message{
			canMessage("M", 0x800, mux, sig),
			binaryMessage("M"),
		}}
		Expect(problemsOf(ic)).To(ConsistOf(
			problem{Path: "name", Message: "name is required"},
			problem{
				Path:    "messages.0.payload.fields.1.scale",
				Message: "scale must be non-zero",
			},
			problem{
				Path:    "messages.0.payload.fields.1.multiplex_values.0",
				Message: `value 16 does not fit the multiplexor "mux"`,
			},
			problem{
				Path:    "messages.0.payload.identifier.id",
				Message: "id 0x800 exceeds the maximum 0x7FF",
			},
			problem{
				Path:    "messages.1.name",
				Message: `duplicate message name "M"`,
			},
		))
	})

	DescribeTable(
		"Should refuse a tag that the Driver cannot match",
		func(tag, message string) {
			ic := icd.ICD{Name: "L", Messages: []icd.Message{
				textMessage("M", icd.TextField{Variant: icd.TaggedTextField{
					BaseField: icd.BaseField{Name: "temp", Scale: 1},
					Tag:       tag,
				}}),
			}}
			Expect(problemsOf(ic)).To(ConsistOf(problem{
				Path:    "messages.0.payload.fields.0.tag",
				Message: message,
			}))
		},
		Entry(
			"a tag that holds the delimiter",
			"T,1",
			`the tag contains the delimiter ","`,
		),
		Entry("a tag that starts with a space", " T", "the tag starts with whitespace"),
		Entry("a tag that starts with a tab", "\tT", "the tag starts with whitespace"),
		Entry(
			"a tag that starts with a carriage return",
			"\rT",
			"the tag starts with whitespace",
		),
	)

	DescribeTable(
		"Should refuse a tag that the Driver cannot tell from another tag",
		func(first, second string, field int, message string) {
			Expect(problemsOf(withTags(first, second))).To(ConsistOf(problem{
				Path:    fmt.Sprintf("messages.0.payload.fields.%d.tag", field),
				Message: message,
			}))
		},
		Entry("a tag and a digit", "T", "T1", 1,
			`a value of field a after its tag "T" reads as this tag`),
		Entry("a tag that ends in a digit and another digit", "CH1", "CH10", 1,
			`a value of field a after its tag "CH1" reads as this tag`),
		Entry("a tag and a minus sign", "T", "T-", 1,
			`a value of field a after its tag "T" reads as this tag`),
		Entry("a tag and a plus sign", "T", "T+", 1,
			`a value of field a after its tag "T" reads as this tag`),
		Entry("a tag and a point", "T", "T.", 1,
			`a value of field a after its tag "T" reads as this tag`),
		Entry("a tag and the start of an exponent", "T", "T1e+", 1,
			`a value of field a after its tag "T" reads as this tag`),
		Entry("a tag, a space, and a digit", "T", "T 5", 1,
			`a value of field a after its tag "T" reads as this tag`),
		Entry("a tag and a space", "T", "T ", 1,
			`a value of field a after its tag "T" reads as this tag`),
		Entry("the longer tag first", "T=1", "T=", 0,
			`a value of field b after its tag "T=" reads as this tag`),
		Entry("two equal tags", "T", "T", 1, `the tag "T" is also the tag of field a`),
	)

	DescribeTable(
		"Should accept a tag that starts another tag with text no value starts with",
		func(first, second string) {
			Expect(problemsOf(withTags(first, second))).To(BeEmpty())
		},
		Entry("a tag and a letter", "T", "TE"),
		Entry("a tag and an equals sign", "T", "T="),
		Entry("the longer tag first", "TE", "T"),
		Entry("a tag, a minus sign, and a letter", "T", "T-A"),
		Entry("a tag, a point, and a letter", "T", "T.X"),
		Entry("a tag, a plus sign, and a letter", "T", "T+Z"),
		Entry("a tag, a digit, and a letter", "T", "T1A"),
		Entry("a tag, a minus sign, and a word", "V", "V-SET"),
		Entry("a tag and an exponent with no digit before it", "T", "T.e"),
	)

	It("Should refuse a tag that two shorter tags start only once", func() {
		Expect(problemsOf(withTags("T", "T1", "T12"))).To(ConsistOf(
			problem{
				Path:    "messages.0.payload.fields.1.tag",
				Message: `a value of field a after its tag "T" reads as this tag`,
			},
			problem{
				Path:    "messages.0.payload.fields.2.tag",
				Message: `a value of field a after its tag "T" reads as this tag`,
			},
		))
	})

	It(
		"Should refuse an empty tag as missing, not as the start of another tag",
		func() {
			Expect(problemsOf(withTags("", "", "1"))).To(ConsistOf(
				problem{
					Path:    "messages.0.payload.fields.0.tag",
					Message: "tag is required",
				},
				problem{
					Path:    "messages.0.payload.fields.1.tag",
					Message: "tag is required",
				},
			))
		},
	)

	It("Should refuse an empty delimiter but not each tag in its message", func() {
		ic := icd.ICD{Name: "L", Messages: []icd.Message{{
			Name: "M",
			Payload: icd.Payload{Variant: icd.TextPayload{
				Fields: []icd.TextField{{Variant: icd.TaggedTextField{
					BaseField: icd.BaseField{Name: "temp", Scale: 1},
					Tag:       "T",
				}}},
			}},
		}}}
		Expect(problemsOf(ic)).To(ConsistOf(problem{
			Path:    "messages.0.payload.delimiter",
			Message: "delimiter is required",
		}))
	})

	DescribeTable("Should require a format, encoding, or type",
		func(ic icd.ICD, path, message string) {
			Expect(problemsOf(ic)).To(ConsistOf(
				problem{Path: path, Message: message},
			))
		},
		Entry("message without a format",
			icd.ICD{Name: "L", Messages: []icd.Message{{Name: "M"}}},
			"messages.0.payload.format", "format is required",
		),
		Entry("text field without an encoding",
			icd.ICD{Name: "L", Messages: []icd.Message{
				textMessage("M", icd.TextField{}),
			}},
			"messages.0.payload.fields.0.encoding", "encoding is required",
		),
		Entry("tagged field without a tag",
			icd.ICD{Name: "L", Messages: []icd.Message{
				textMessage("M", icd.TextField{Variant: icd.TaggedTextField{
					BaseField: icd.BaseField{Name: "temp", Scale: 1},
				}}),
			}},
			"messages.0.payload.fields.0.tag", "tag is required",
		),
		Entry("JSON field without a type",
			icd.ICD{Name: "L", Messages: []icd.Message{{
				Name: "M",
				Payload: icd.Payload{Variant: icd.JSONPayload{
					Fields: []icd.JSONField{{}},
				}},
			}}},
			"messages.0.payload.fields.0.type", "type is required",
		),
		Entry("JSON match without a type",
			icd.ICD{Name: "L", Messages: []icd.Message{{
				Name: "M",
				Payload: icd.Payload{Variant: icd.JSONPayload{
					Match: &icd.JSONMatch{},
				}},
			}}},
			"messages.0.payload.match.type", "type is required",
		),
		Entry("binary field without a kind",
			icd.ICD{Name: "L", Messages: []icd.Message{
				binaryMessage("M", icd.BinaryField{}),
			}},
			"messages.0.payload.fields.0.kind", "kind is required",
		),
		Entry("identifier without a type",
			icd.ICD{Name: "L", Messages: []icd.Message{updateBinary(
				binaryMessage("M", binaryField("a", 0, 8)),
				func(p *icd.BinaryPayload) { p.Identifier = &icd.Identifier{} },
			)}},
			"messages.0.payload.identifier.type", "type is required",
		),
	)

	DescribeTable("Should require finite numbers, which JSON cannot carry",
		func(update func(*icd.BinaryBaseField), path, message string) {
			f := updateBase(binaryField("a", 0, 8), update)
			ic := icd.ICD{Name: "L", Messages: []icd.Message{
				canMessage("M", 1, f),
			}}
			Expect(problemsOf(ic)).To(ConsistOf(
				problem{
					Path:    "messages.0.payload.fields.0." + path,
					Message: message,
				},
			))
		},
		Entry("NaN scale",
			func(f *icd.BinaryBaseField) { f.Scale = math.NaN() },
			"scale", "scale must be finite",
		),
		Entry("infinite scale",
			func(f *icd.BinaryBaseField) { f.Scale = math.Inf(1) },
			"scale", "scale must be finite",
		),
		Entry("infinite offset",
			func(f *icd.BinaryBaseField) { f.Offset = math.Inf(-1) },
			"offset", "offset must be finite",
		),
		Entry("NaN minimum",
			func(f *icd.BinaryBaseField) { f.Min = new(math.NaN()) },
			"min", "min must be finite",
		),
	)

	DescribeTable("Should refuse a value outside the min and max of its field",
		func(m icd.Message, path, message string) {
			ic := icd.ICD{Name: "L", Messages: []icd.Message{m}}
			Expect(problemsOf(ic)).To(ConsistOf(problem{
				Path:    "messages.0.payload.fields.0." + path,
				Message: message,
			}))
		},
		Entry("a JSON default above the max",
			jsonMessage(icd.JSONField{Variant: icd.FloatJSONField{
				Name: "v", Scale: 1, Pointer: "/v",
				Max: new(100.0), Default: new(payload.Float(120)),
			}}),
			"default", "default 120 is above the max 100",
		),
		Entry("a binary default above the max",
			canMessage("M", 1, icd.BinaryField{Variant: icd.UnsignedBinaryField{
				Name: "a", Scale: 1, BitLength: 8, ByteOrder: icd.ByteOrderLittleEndian,
				Max: new(100.0), Default: new(payload.Unsigned(200)),
			}}),
			"default", "default 200 is above the max 100",
		),
		Entry("a text default below the min",
			textMessage("M", icd.TextField{Variant: icd.TaggedTextField{
				BaseField: icd.BaseField{Name: "temp", Scale: 1, Min: new(0.0)},
				Tag:       "T",
				Default:   new(payload.Float(-1)),
			}}),
			"default", "default -1 is below the min 0",
		),
	)

	DescribeTable("Should accept a value at a limit of its field",
		func(m icd.Message) {
			ic := icd.ICD{Name: "L", Messages: []icd.Message{m}}
			Expect(problemsOf(ic)).To(BeEmpty())
		},
		Entry("a binary default at the min",
			canMessage("M", 1, icd.BinaryField{Variant: icd.IntegerBinaryField{
				Name: "a", Scale: 1, BitLength: 8, ByteOrder: icd.ByteOrderLittleEndian,
				Min: new(-5.0), Default: new(payload.Integer(-5)),
			}}),
		),
	)

	Describe("States", func() {
		valve := enumeration.Enumeration{
			Key:  uuid.New(),
			Name: "Valve",
			Entries: []enumeration.Entry{
				{Key: "closed", Value: 0, Name: "Closed"},
				{Key: "open", Value: 1, Name: "Open"},
				{Key: "half", Value: 0.5, Name: "Half"},
				{Key: "back", Value: -1, Name: "Back"},
				{Key: "boost", Value: 20, Name: "Boost"},
			},
		}
		// words returns states that link valve with words.
		words := func(words ...icd.Word) *icd.States {
			return &icd.States{Enumeration: valve.Key, Words: words}
		}
		// named returns states that link valve with the word "W<entry>" for each of
		// entries.
		named := func(entries ...string) *icd.States {
			return words(lo.Map(entries, func(e string, _ int) icd.Word {
				return icd.Word{Text: "W" + e, Entry: e}
			})...)
		}
		float := func(st *icd.States) icd.JSONField {
			return icd.JSONField{Variant: icd.FloatJSONField{
				Name: "v", Scale: 1, Pointer: "/v", States: st,
			}}
		}
		integer := func(st *icd.States) icd.JSONField {
			return icd.JSONField{Variant: icd.IntegerJSONField{
				Name: "v", Scale: 1, Pointer: "/v", States: st,
			}}
		}
		unsigned := func(st *icd.States) icd.JSONField {
			return icd.JSONField{Variant: icd.UnsignedJSONField{
				Name: "v", Scale: 1, Pointer: "/v", States: st,
			}}
		}
		boolean := func(st *icd.States) icd.JSONField {
			return icd.JSONField{Variant: icd.BooleanJSONField{
				Name: "v", Scale: 1, Pointer: "/v", States: st,
			}}
		}
		// checked returns the problems that Check finds in an ICD with f against valve.
		checked := func(f icd.JSONField) []problem {
			GinkgoHelper()
			return problemsOf(
				icd.ICD{Name: "L", Messages: []icd.Message{jsonMessage(f)}},
				valve,
			)
		}
		const words0 = "messages.0.payload.fields.0.states.words.0."

		It("Should find no problems in words whose entries the field can hold", func() {
			Expect(checked(integer(named("closed", "open", "back")))).To(BeEmpty())
			Expect(checked(boolean(named("closed", "open")))).To(BeEmpty())
		})

		It("Should require the text of each word", func() {
			Expect(checked(float(words(icd.Word{Entry: "open"})))).To(ConsistOf(
				problem{Path: words0 + "text", Message: "word is required"},
			))
		})

		It("Should find a word that an earlier word of the field uses once", func() {
			Expect(checked(float(words(
				icd.Word{Text: "OPEN", Entry: "open"},
				icd.Word{Text: "OPEN", Entry: "closed"},
			)))).To(ConsistOf(problem{
				Path:    "messages.0.payload.fields.0.states.words.1.text",
				Message: "text must be unique",
			}))
		})

		DescribeTable("Should find an entry value that the field cannot hold",
			func(f icd.JSONField, message string) {
				Expect(checked(f)).To(ConsistOf(
					problem{Path: words0 + "entry", Message: message},
				))
			},
			Entry("a fraction for an integer", integer(named("half")),
				`entry "Half" value 0.5 is not a whole number`),
			Entry("a fraction for an unsigned", unsigned(named("half")),
				`entry "Half" value 0.5 is not a whole number`),
			Entry("a negative value for an unsigned", unsigned(named("back")),
				`entry "Back" value -1 is negative`),
			Entry("a value other than 0 or 1 for a boolean", boolean(named("boost")),
				`entry "Boost" value 20 is not 0 or 1`),
			Entry("a value above the max",
				icd.JSONField{Variant: icd.FloatJSONField{
					Name: "v", Scale: 1, Pointer: "/v", Max: new(10.0),
					States: named("boost"),
				}},
				`entry "Boost" value 20 is above the max 10`,
			),
			Entry("a value below the min, which takes no scale",
				icd.JSONField{Variant: icd.FloatJSONField{
					Name: "v", Scale: 10, Pointer: "/v", Min: new(0.0),
					States: named("back"),
				}},
				`entry "Back" value -1 is below the min 0`,
			),
		)

		DescribeTable("Should let a scaled field hold a fraction or a negative entry "+
			"value, as it binds a float channel",
			func(v icd.JSONFieldVariant) {
				Expect(checked(icd.JSONField{Variant: v})).To(BeEmpty())
			},
			Entry("an integer", icd.IntegerJSONField{
				Name: "v", Scale: 10, Pointer: "/v", States: named("half", "back"),
			}),
			Entry("an unsigned", icd.UnsignedJSONField{
				Name:    "v",
				Scale:   1,
				Offset:  5,
				Pointer: "/v",
				States:  named("half", "back"),
			}),
		)

		It("Should compare a default of a field with words to the min and max with no "+
			"scale", func() {
			Expect(checked(icd.JSONField{Variant: icd.IntegerJSONField{
				Name: "v", Scale: 10, Pointer: "/v", Max: new(5.0),
				States: named("open"), Default: new(payload.Integer(1)),
			}})).To(BeEmpty())
			Expect(checked(icd.JSONField{Variant: icd.FloatJSONField{
				Name: "v", Scale: 0.1, Pointer: "/v", Max: new(10.0),
				States: named("boost"), Default: new(payload.Float(20)),
			}})).To(ConsistOf(
				problem{
					Path:    words0 + "entry",
					Message: `entry "Boost" value 20 is above the max 10`,
				},
				problem{
					Path:    "messages.0.payload.fields.0.default",
					Message: "default 20 is above the max 10",
				},
			))
		})

		It("Should find an entry value once when several words name the entry", func() {
			Expect(checked(integer(words(
				icd.Word{Text: "HALF", Entry: "half"},
				icd.Word{Text: "MID", Entry: "half"},
			)))).To(ConsistOf(problem{
				Path:    words0 + "entry",
				Message: `entry "Half" value 0.5 is not a whole number`,
			}))
		})

		DescribeTable("Should find a default that no word has",
			func(f icd.JSONField, message string) {
				Expect(checked(f)).To(ConsistOf(problem{
					Path:    "messages.0.payload.fields.0.default",
					Message: message,
				}))
			},
			Entry("an integer",
				icd.JSONField{Variant: icd.IntegerJSONField{
					Name: "v", Scale: 1, Pointer: "/v", States: named("closed"),
					Default: new(payload.Integer(1)),
				}},
				"default 1 has no word",
			),
			Entry("a boolean",
				icd.JSONField{Variant: icd.BooleanJSONField{
					Name: "v", Scale: 1, Pointer: "/v", States: named("closed"),
					Default: new(true),
				}},
				"default 1 has no word",
			),
		)

		It("Should find no problem in a default that a word has", func() {
			Expect(checked(icd.JSONField{Variant: icd.FloatJSONField{
				Name: "v", Scale: 1, Pointer: "/v", States: named("closed", "half"),
				Default: new(payload.Float(0.5)),
			}})).To(BeEmpty())
		})

		It("Should skip the entries of an enumeration that it does not hold", func() {
			ic := icd.ICD{Name: "L", Messages: []icd.Message{
				jsonMessage(integer(named("half", "stuck"))),
			}}
			Expect(problemsOf(ic)).To(BeEmpty())
		})
	})

	DescribeTable("Should accept every digit of a 64-bit unsigned default",
		func(d payload.Unsigned) {
			f := icd.BinaryField{Variant: icd.UnsignedBinaryField{
				BinaryBaseField: binaryField("a", 0, 64).Base(),
				Default:         new(d),
			}}
			ic := icd.ICD{Name: "L", Messages: []icd.Message{canMessage("M", 1, f)}}
			Expect(icd.Check(ic, nil)).To(BeEmpty())
		},
		Entry("the largest unsigned integer", payload.Unsigned(math.MaxUint64)),
		Entry("an integer past a float64", payload.Unsigned(9007199254740993)),
	)

	It("Should not count messages and fields without keys as duplicates", func() {
		ic := icd.ICD{Name: "L", Messages: []icd.Message{
			canMessage("A", 1, binaryField("a", 0, 8), binaryField("b", 8, 8)),
			canMessage("B", 2, binaryField("a", 0, 8)),
		}}
		Expect(problemsOf(ic)).To(BeEmpty())
	})

	Describe("Messages that match the same payloads", func() {
		const why = ", so a task cannot read both from one source"
		sameMatchProblems := func(ic icd.ICD) []problem {
			return lo.Filter(problemsOf(ic), func(p problem, _ int) bool {
				return strings.HasSuffix(p.Message, why)
			})
		}

		DescribeTable(
			"Should give each of two messages a problem exactly when a codec refuses "+
				"them for one match",
			func(path string) {
				f := loadDecodeFixture(path)
				ic := icd.ICD{Name: "L"}
				index := make(map[string]int, len(f.Messages))
				for i, m := range f.Messages {
					index[m.Name] = i
					ic.Messages = append(ic.Messages, icd.Message{
						Key: uuid.New(), Name: m.Name, Payload: m.Payload,
					})
				}
				groups := sameMatch.FindStringSubmatch(f.Error)
				if groups == nil {
					Expect(sameMatchProblems(ic)).To(BeEmpty())
					return
				}
				value := lo.Compact(groups[3:])[0]
				names := func(i int, other string) types.GomegaMatcher {
					return SatisfyAll(
						HaveField("Path", HavePrefix(fmt.Sprintf("messages.%d.", i))),
						HaveField("Message", SatisfyAll(
							HavePrefix("message "+strconv.Quote(other)+" "),
							ContainSubstring(value),
						)),
					)
				}
				Expect(sameMatchProblems(ic)).To(ConsistOf(
					names(index[groups[1]], groups[2]),
					names(index[groups[2]], groups[1]),
				))
			},
			decodeFixtureEntries(),
		)

		It("Should name the other message and the CAN ID in each problem", func() {
			ic := icd.ICD{Name: "L", Messages: []icd.Message{
				canMessage("Setpoint", 0x101),
				canMessage("Setpoint copy", 0x101),
			}}
			Expect(problemsOf(ic)).To(ConsistOf(
				problem{
					Path:    "messages.0.payload.identifier.id",
					Message: `message "Setpoint copy" matches the same CAN ID 0x101` + why,
				},
				problem{
					Path:    "messages.1.payload.identifier.id",
					Message: `message "Setpoint" matches the same CAN ID 0x101` + why,
				},
			))
		})

		It("Should pair each later message with the first that matches its payloads",
			func() {
				ic := icd.ICD{Name: "L", Messages: []icd.Message{
					canMessage("A", 1), canMessage("B", 1), canMessage("C", 1),
				}}
				Expect(lo.Map(sameMatchProblems(ic), func(p problem, _ int) string {
					return p.Path + ": " + strings.TrimSuffix(p.Message, why)
				})).To(ConsistOf(
					`messages.0.payload.identifier.id: message "B" matches the same CAN ID 0x1`,
					`messages.1.payload.identifier.id: message "A" matches the same CAN ID 0x1`,
					`messages.0.payload.identifier.id: message "C" matches the same CAN ID 0x1`,
					`messages.2.payload.identifier.id: message "A" matches the same CAN ID 0x1`,
				))
			})

		Describe("Requests", func() {
			request := func(name string, reply icd.Message) icd.Message {
				m := canMessage(name, 0x7DF)
				m.Replies = []icd.MessageKey{reply.Key}
				return m
			}

			It("Should give no problem to two requests that share a CAN ID", func() {
				reply := canMessage("Reply", 0x7E8)
				ic := icd.ICD{Name: "L", Messages: []icd.Message{
					reply,
					request("Speed query", reply),
					request("Temperature query", reply),
				}}
				Expect(sameMatchProblems(ic)).To(BeEmpty())
			})

			It("Should give a problem to a request that shares a CAN ID with a "+
				"message that is not a request", func() {
				reply := canMessage("Reply", 0x7E8)
				ic := icd.ICD{Name: "L", Messages: []icd.Message{
					reply,
					canMessage("Status", 0x7DF),
					request("Speed query", reply),
				}}
				Expect(lo.Map(sameMatchProblems(ic), func(p problem, _ int) string {
					return p.Path + ": " + strings.TrimSuffix(p.Message, why)
				})).To(ConsistOf(
					`messages.1.payload.identifier.id: message "Speed query" matches the same CAN ID 0x7DF`,
					`messages.2.payload.identifier.id: message "Status" matches the same CAN ID 0x7DF`,
				))
			})

			It("Should give a problem to a request that shares a CAN ID with a "+
				"message that is not a request after an earlier request", func() {
				reply := canMessage("Reply", 0x7E8)
				ic := icd.ICD{Name: "L", Messages: []icd.Message{
					reply,
					request("Speed query", reply),
					canMessage("Status", 0x7DF),
					request("Temperature query", reply),
				}}
				Expect(lo.Map(sameMatchProblems(ic), func(p problem, _ int) string {
					return p.Path + ": " + strings.TrimSuffix(p.Message, why)
				})).To(ConsistOf(
					`messages.1.payload.identifier.id: message "Status" matches the same CAN ID 0x7DF`,
					`messages.2.payload.identifier.id: message "Speed query" matches the same CAN ID 0x7DF`,
					`messages.2.payload.identifier.id: message "Temperature query" matches the same CAN ID 0x7DF`,
					`messages.3.payload.identifier.id: message "Status" matches the same CAN ID 0x7DF`,
				))
			})

			It("Should give a problem to a request that shares a prefix with a "+
				"message that is not a request after an earlier request", func() {
				text := func(name, prefix string) icd.Message {
					return icd.Message{
						Key:  uuid.New(),
						Name: name,
						Payload: icd.Payload{
							Variant: icd.TextPayload{Prefix: prefix},
						},
					}
				}
				reply := text("Reply", "R")
				first, second := text("First", "Q"), text("Second", "Q")
				first.Replies = []icd.MessageKey{reply.Key}
				second.Replies = []icd.MessageKey{reply.Key}
				ic := icd.ICD{Name: "L", Messages: []icd.Message{
					reply, first, text("Status", "Q"), second,
				}}
				Expect(lo.Map(sameMatchProblems(ic), func(p problem, _ int) string {
					return p.Path + ": " + strings.TrimSuffix(p.Message, why)
				})).To(ContainElement(
					`messages.3.payload.prefix: message "Status" has the same prefix "Q"`,
				))
			})
		})

		Describe("JSON rules", func() {
			matching := func(name string, rule icd.JSONMatch) icd.Message {
				return icd.Message{Key: uuid.New(), Name: name, Payload: icd.Payload{
					Variant: icd.JSONPayload{Match: &rule},
				}}
			}
			present := func(pointer string) icd.JSONMatch {
				return icd.JSONMatch{Variant: icd.PresentJSONMatch{
					JSONBaseMatch: icd.JSONBaseMatch{Pointer: pointer},
				}}
			}
			text := func(pointer string) icd.JSONMatch {
				return icd.JSONMatch{Variant: icd.StringJSONMatch{
					JSONBaseMatch: icd.JSONBaseMatch{Pointer: pointer},
					Value:         "x",
				}}
			}

			It("Should name the other message and the pointer of a present rule that "+
				"a copy shares", func() {
				ic := icd.ICD{Name: "L", Messages: []icd.Message{
					matching("Reading", present("/pressure")),
					matching("Reading copy", present("/pressure")),
				}}
				Expect(problemsOf(ic)).To(ConsistOf(
					problem{
						Path: "messages.0.payload.match.pointer",
						Message: `message "Reading copy" also matches payloads with a ` +
							`value at "/pressure"` + why,
					},
					problem{
						Path: "messages.1.payload.match.pointer",
						Message: `message "Reading" also matches payloads with a ` +
							`value at "/pressure"` + why,
					},
				))
			})

			It("Should give no problem to two requests that share a JSON rule", func() {
				reply := matching("Reply", text("/reply"))
				status := matching("Status", icd.JSONMatch{Variant: icd.StringJSONMatch{
					JSONBaseMatch: icd.JSONBaseMatch{Pointer: "/type"},
					Value:         "status",
				}})
				first := matching("Speed query", text("/type"))
				second := matching("Temperature query", text("/type"))
				first.Replies = []icd.MessageKey{reply.Key}
				second.Replies = []icd.MessageKey{reply.Key}
				ic := icd.ICD{Name: "L", Messages: []icd.Message{
					reply, status, first, second,
				}}
				Expect(sameMatchProblems(ic)).To(BeEmpty())
			})

			DescribeTable("Should not pair JSON rules that meet different payloads",
				func(a, b icd.JSONMatch) {
					ic := icd.ICD{Name: "L", Messages: []icd.Message{
						matching("A", a), matching("B", b),
					}}
					Expect(sameMatchProblems(ic)).To(BeEmpty())
				},
				Entry("value rules at different pointers", text("/a"), text("/b")),
				Entry("present rules at sibling pointers",
					present("/a/b"), present("/a/c")),
				Entry("a present rule below the pointer of a value rule",
					text("/status"), present("/status/code")),
				Entry("a present rule and a value rule at sibling pointers",
					present("/a"), text("/b")),
			)
		})
	})

	Describe("Overlapping fields", func() {
		check := func(fields ...icd.BinaryField) []problem {
			return problemsOf(icd.ICD{Name: "L", Messages: []icd.Message{
				canMessage("M", 1, fields...),
			}})
		}
		overlapping := func(i int) problem {
			return problem{
				Path:    fmt.Sprintf("messages.0.payload.fields.%d.start_bit", i),
				Message: `field overlaps the bits of field "a"`,
			}
		}
		bigEndian := func(f icd.BinaryField) icd.BinaryField {
			return updateBase(f, func(b *icd.BinaryBaseField) {
				b.ByteOrder = icd.ByteOrderBigEndian
			})
		}
		multiplexed := func(
			f icd.BinaryField,
			mux icd.BinaryField,
			values ...int32,
		) icd.BinaryField {
			return updateBase(f, func(b *icd.BinaryBaseField) {
				b.Multiplexor = new(mux.Base().Key)
				b.MultiplexValues = values
			})
		}
		withKey := func(f icd.BinaryField) icd.BinaryField {
			return updateBase(f, func(b *icd.BinaryBaseField) { b.Key = uuid.New() })
		}
		mux := withKey(binaryField("mux", 0, 4))
		other := withKey(binaryField("other", 4, 4))

		DescribeTable("Should report a field that reads the bits of an earlier field",
			func(i int, fields ...icd.BinaryField) {
				Expect(check(fields...)).To(ConsistOf(overlapping(i)))
			},
			Entry("with some of the same bits", 1,
				binaryField("a", 0, 8), binaryField("b", 4, 8),
			),
			Entry("against the first field it overlaps", 2,
				binaryField("a", 0, 8), binaryField("b", 8, 8), binaryField("c", 4, 8),
			),
			Entry("with a different byte order", 1,
				binaryField("a", 0, 8), bigEndian(binaryField("b", 7, 8)),
			),
			Entry("multiplexed, over a field that is always present", 2,
				mux,
				binaryField("a", 8, 8),
				multiplexed(binaryField("b", 8, 8), mux, 0),
			),
			Entry("always present, over a multiplexed field", 2,
				mux,
				multiplexed(binaryField("a", 8, 8), mux, 0),
				binaryField("b", 8, 8),
			),
			Entry("multiplexed, sharing a multiplex value", 2,
				mux,
				multiplexed(binaryField("a", 8, 8), mux, 0, 1),
				multiplexed(binaryField("b", 8, 8), mux, 1, 2),
			),
		)

		DescribeTable("Should not report fields that never read one bit in one frame",
			func(fields ...icd.BinaryField) { Expect(check(fields...)).To(BeEmpty()) },
			Entry("fields that only touch",
				binaryField("a", 0, 8), binaryField("b", 8, 8),
			),
			Entry("fields with different byte orders that only touch",
				bigEndian(binaryField("a", 7, 16)), binaryField("b", 16, 8),
			),
			Entry("multiplexed fields with no shared multiplex value",
				mux,
				multiplexed(binaryField("a", 8, 8), mux, 0),
				multiplexed(binaryField("b", 8, 8), mux, 1),
			),
			Entry("fields under different multiplexors",
				mux,
				other,
				multiplexed(binaryField("a", 8, 8), mux, 0),
				multiplexed(binaryField("b", 8, 8), other, 0),
			),
		)
	})
})

var _ = Describe("RawBits", func() {
	integerField := func(bitLength uint8) icd.BinaryField {
		return icd.BinaryField{Variant: icd.IntegerBinaryField{
			BinaryBaseField: icd.BinaryBaseField{BitLength: bitLength},
		}}
	}
	unsignedField := func(bitLength uint8) icd.BinaryField {
		return icd.BinaryField{Variant: icd.UnsignedBinaryField{
			BinaryBaseField: icd.BinaryBaseField{BitLength: bitLength},
		}}
	}
	integer := func(v int64) icd.RawValue {
		return icd.RawValue{Variant: icd.IntegerRawValue{Value: payload.Integer(v)}}
	}
	unsigned := func(v uint64) icd.RawValue {
		return icd.RawValue{Variant: icd.UnsignedRawValue{Value: payload.Unsigned(v)}}
	}

	DescribeTable(
		"Should give the 64-bit two's complement bits of a value of either variant",
		func(f icd.BinaryField, v icd.RawValue, want uint64) {
			bits, fits := icd.RawBits(f, v)
			Expect(fits).To(BeTrue())
			Expect(bits).To(Equal(want))
		},
		Entry("an unsigned value in an unsigned field", unsignedField(8), unsigned(255),
			uint64(0xFF)),
		Entry("an integer value in an unsigned field", unsignedField(8), integer(255),
			uint64(0xFF)),
		Entry("a negative value in a signed field", integerField(8), integer(-1),
			uint64(math.MaxUint64)),
		Entry("an unsigned value in a signed field", integerField(8), unsigned(127),
			uint64(0x7F)),
		Entry("2^31 in an unsigned 32-bit field", unsignedField(32),
			unsigned(1<<31), uint64(1<<31)),
		Entry("the highest value of an unsigned 64-bit field", unsignedField(64),
			unsigned(math.MaxUint64), uint64(math.MaxUint64)),
		Entry("the highest integer in an unsigned 63-bit field", unsignedField(63),
			integer(math.MaxInt64), uint64(math.MaxInt64)),
		Entry("the lowest value of a signed 64-bit field", integerField(64),
			integer(math.MinInt64), uint64(1<<63)),
	)

	DescribeTable(
		"Should give false for a value that the field cannot hold",
		func(f icd.BinaryField, v icd.RawValue) {
			_, fits := icd.RawBits(f, v)
			Expect(fits).To(BeFalse())
		},
		Entry("above an unsigned field", unsignedField(8), unsigned(256)),
		Entry("an integer above an unsigned field", unsignedField(8), integer(256)),
		Entry("a negative value in an unsigned field", unsignedField(8), integer(-1)),
		Entry("below a signed field", integerField(8), integer(-129)),
		Entry("an unsigned value above a signed field", integerField(8), unsigned(128)),
		Entry("2^63 in a signed 64-bit field", integerField(64), unsigned(1<<63)),
	)
})

var _ = Describe("CheckScale", func() {
	DescribeTable("Should refuse a zero scale", func(scale float64) {
		Expect(icd.CheckScale(scale)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError("scale must be non-zero"),
		))
	},
		Entry("zero", 0.0),
		Entry("negative zero", math.Copysign(0, -1)),
	)

	DescribeTable("Should accept a non-zero scale", func(scale float64) {
		Expect(icd.CheckScale(scale)).To(Succeed())
	},
		Entry("one", 1.0),
		Entry("a negative scale", -0.5),
		Entry("the smallest positive float", math.SmallestNonzeroFloat64),
	)
})

var _ = Describe("CAN limits", func() {
	frame := icd.Transport{Variant: icd.FrameTransport{}}
	j1939 := icd.Transport{Variant: icd.J1939Transport{}}
	fastPacket := icd.Transport{Variant: icd.FastPacketTransport{}}

	DescribeTable(
		"MaxCANID should return the largest ID that the width of the ID holds",
		func(extended bool, expected uint32) {
			Expect(
				icd.MaxCANID(icd.CANIdentifier{Extended: extended}),
			).To(Equal(expected))
		},
		Entry("an 11-bit standard ID", false, uint32(0x7FF)),
		Entry("a 29-bit extended ID", true, uint32(0x1FFFFFFF)),
	)

	DescribeTable("CANLength should return the most bytes of a message and what "+
		"carries them",
		func(id icd.CANIdentifier, length uint16, carrier string) {
			l, c := icd.CANLength(id)
			Expect(l).To(Equal(length))
			Expect(c).To(Equal(carrier))
		},
		Entry("a classic frame", icd.CANIdentifier{Transport: frame}, uint16(8),
			"a CAN frame"),
		Entry("a CAN FD frame", icd.CANIdentifier{Fd: true, Transport: frame},
			uint16(64), "a CAN frame"),
		Entry("a J1939 message", icd.CANIdentifier{Transport: j1939}, uint16(1785),
			"a J1939 message"),
		Entry("a J1939 message in CAN FD frames",
			icd.CANIdentifier{Fd: true, Transport: j1939}, uint16(1785),
			"a J1939 message"),
		Entry("an NMEA 2000 fast packet", icd.CANIdentifier{Transport: fastPacket},
			uint16(223), "an NMEA 2000 fast packet"),
	)

	DescribeTable(
		"MultiFrame should report whether a message can cross the bus in "+
			"more than one frame",
		func(id icd.CANIdentifier, expected bool) {
			Expect(icd.MultiFrame(id)).To(Equal(expected))
		},
		Entry("a classic frame", icd.CANIdentifier{Transport: frame}, false),
		Entry("a CAN FD frame", icd.CANIdentifier{Fd: true, Transport: frame}, false),
		Entry("a J1939 message", icd.CANIdentifier{Transport: j1939}, true),
		Entry(
			"an NMEA 2000 fast packet",
			icd.CANIdentifier{Transport: fastPacket},
			true,
		),
	)
})
