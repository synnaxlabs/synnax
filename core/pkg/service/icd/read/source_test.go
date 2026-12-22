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
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	icdv0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// muxedFixture is ../testdata/read/multiplexed.json, which the reader test of the
// Driver also reads.
type muxedFixture struct {
	Message icd.Message `json:"message"`
	Cases   []muxedCase `json:"cases"`
}

// muxedCase is one read of the message of the fixture.
type muxedCase struct {
	Name     string         `json:"name"`
	Bindings []muxedBinding `json:"bindings"`
	Refused  bool           `json:"refused"`
	Groups   []channel.Keys `json:"groups"`
	Payloads []muxedPayload `json:"payloads"`
}

type muxedBinding struct {
	Field   icd.FieldKey `json:"field"`
	Channel channel.Key  `json:"channel"`
	Index   channel.Key  `json:"index"`
	Virtual bool         `json:"virtual"`
}

type muxedPayload struct {
	Hex      string       `json:"hex"`
	Channels channel.Keys `json:"channels"`
}

func readMuxed() muxedFixture {
	GinkgoHelper()
	var f muxedFixture
	Expect(json.Unmarshal(
		MustSucceed(os.ReadFile("../testdata/read/multiplexed.json")), &f,
	)).To(Succeed())
	Expect(f.Cases).ToNot(BeEmpty())
	return f
}

// timeFixture is ../testdata/read/time.json, which the reader test of the Driver also
// reads.
type timeFixture struct {
	Message icd.Message `json:"message"`
	Cases   []timeCase  `json:"cases"`
}

// timeCase is one read of the message of the fixture.
type timeCase struct {
	Name     string         `json:"name"`
	Time     *icd.FieldKey  `json:"time"`
	Bindings []timeBinding  `json:"bindings"`
	Payloads []timedPayload `json:"payloads"`
}

type timeBinding struct {
	Field    icd.FieldKey   `json:"field"`
	Channel  channel.Key    `json:"channel"`
	Index    channel.Key    `json:"index"`
	Virtual  bool           `json:"virtual"`
	DataType telem.DataType `json:"data_type"`
}

type timedPayload struct {
	JSON   string       `json:"json"`
	Groups []timedGroup `json:"groups"`
}

type timedGroup struct {
	Channels channel.Keys `json:"channels"`
	// Time is nil for the time of arrival.
	Time *telem.TimeStamp `json:"time"`
}

func readTimed() timeFixture {
	GinkgoHelper()
	var f timeFixture
	Expect(json.Unmarshal(
		MustSucceed(os.ReadFile("../testdata/read/time.json")), &f,
	)).To(Succeed())
	Expect(f.Cases).ToNot(BeEmpty())
	return f
}

var _ = Describe("Source", func() {
	muxed := readMuxed()
	timeRule := readTimed()
	const (
		clock   channel.Key = 1
		tempCh  channel.Key = 2
		tick    channel.Key = 3
		levelCh channel.Key = 4
		flowCh  channel.Key = 5
		dutyCh  channel.Key = 6
		// stampCh is a timestamp data channel on clock.
		stampCh channel.Key = 7
		// massCh and volCh are stored channels with no index channel.
		massCh channel.Key = 8
		volCh  channel.Key = 9
		// bareStampCh is a stored timestamp channel with no index channel.
		bareStampCh channel.Key = 10
	)
	var (
		channels = map[channel.Key]icdv0.Channel{
			clock: {
				Name: "clock", DataType: telem.TimestampT, Index: true, IndexKey: clock,
			},
			tempCh: {Name: "temp", DataType: telem.Float64T, IndexKey: clock},
			tick: {
				Name: "tick", DataType: telem.TimestampT, Index: true, IndexKey: tick,
			},
			levelCh:     {Name: "level", DataType: telem.Float64T, IndexKey: tick},
			flowCh:      {Name: "flow", DataType: telem.Float64T, Virtual: true},
			dutyCh:      {Name: "duty", DataType: telem.Float64T, Virtual: true},
			massCh:      {Name: "mass", DataType: telem.Float64T},
			volCh:       {Name: "volume", DataType: telem.Float64T},
			stampCh:     {Name: "stamp", DataType: telem.TimestampT, IndexKey: clock},
			bareStampCh: {Name: "bare_stamp", DataType: telem.TimestampT},
		}
		atField = jsonField(
			"at", "/at", icd.TimestampJSONField{TimeFormat: payload.TimeFormatUnixSec},
		)
		tempField  = jsonField("temp", "/temp", icd.FloatJSONField{})
		levelField = jsonField("level", "/level", icd.FloatJSONField{})
		flowField  = jsonField("flow", "/flow", icd.FloatJSONField{})
		dutyField  = jsonField("duty", "/duty", icd.FloatJSONField{})
		mixed      = jsonMessage(
			"Mixed", atField, tempField, levelField, flowField, dutyField,
		)
		ic = icd.ICD{Key: uuid.New(), Name: "Plant", Messages: []icd.Message{mixed}}
		// mixedRead reads a field on each of two index channels, one of them stamped,
		// and two fields on virtual channels.
		mixedRead = timed(atField, readOf(
			mixed,
			bind(atField, clock),
			bind(tempField, tempCh),
			bind(levelField, levelCh),
			bind(flowField, flowCh),
			bind(dutyField, dutyCh),
		))
		f64 = func(v float64) []byte { return telem.NewSeriesV(v).Data }
	)
	var resolver read.Resolver
	BeforeEach(func() {
		resolver = read.NewResolver(icdSvc, func(
			context.Context,
			gorp.Snapshot,
			[]channel.Key,
		) (map[channel.Key]icdv0.Channel, error) {
			return channels, nil
		})
	})
	// bindRead returns the Source of a read of rms, messages of ic, after Read accepts
	// it.
	bindRead := func(
		ctx context.Context,
		ic icd.ICD,
		rms ...icd.ReadMessage,
	) *read.Source {
		GinkgoHelper()
		rd := readAt(0, ic.Key, rms...)
		c := MustSucceed(resolver.NewChecker(
			ctx, db, []read.Read{rd}, nil, map[icd.Key]icd.ICD{ic.Key: ic}, nil,
		))
		Expect(c.Read(rd, nil)).To(Succeed())
		return MustSucceed(c.Bind(rd))
	}
	newSource := func(ctx context.Context, rms ...icd.ReadMessage) *read.Source {
		GinkgoHelper()
		return bindRead(ctx, ic, rms...)
	}
	groupsOf := func(samples []read.Sample) []int {
		return lo.Map(samples, func(s read.Sample, _ int) int { return s.Group })
	}
	typeMatch := func(value string) *icd.JSONMatch {
		return &icd.JSONMatch{Variant: icd.StringJSONMatch{
			JSONBaseMatch: icd.JSONBaseMatch{Pointer: "/type"}, Value: value,
		}}
	}
	// twoReads returns a source of a Reading read whose /type is "reading", and an
	// Alarm read that meets alarm.
	twoReads := func(ctx context.Context, alarm *icd.JSONMatch) *read.Source {
		GinkgoHelper()
		reading := jsonMessage("Reading", atField, tempField)
		reading.Payload.Variant = icd.JSONPayload{
			Match: typeMatch("reading"), Fields: []icd.JSONField{atField, tempField},
		}
		alarming := jsonMessage("Alarm", levelField)
		alarming.Payload.Variant = icd.JSONPayload{
			Match: alarm, Fields: []icd.JSONField{levelField},
		}
		ic := icd.ICD{
			Key: uuid.New(), Name: "Plant", Messages: []icd.Message{reading, alarming},
		}
		return bindRead(
			ctx,
			ic,
			timed(atField, readOf(
				reading, bind(atField, clock), bind(tempField, tempCh),
			)),
			readOf(alarming, bind(levelField, levelCh)),
		)
	}

	It("Should group fields by index channel, and each virtual field alone", func(
		ctx SpecContext,
	) {
		Expect(newSource(ctx, mixedRead).Groups()).To(Equal([]read.Group{
			{
				Message:   "Mixed",
				Index:     clock,
				Stamped:   true,
				Channels:  channel.Keys{tempCh},
				DataTypes: []telem.DataType{telem.Float64T},
			},
			{
				Message:   "Mixed",
				Index:     tick,
				Channels:  channel.Keys{levelCh},
				DataTypes: []telem.DataType{telem.Float64T},
			},
			{
				Message:   "Mixed",
				Virtual:   true,
				Channels:  channel.Keys{flowCh},
				DataTypes: []telem.DataType{telem.Float64T},
			},
			{
				Message:   "Mixed",
				Virtual:   true,
				Channels:  channel.Keys{dutyCh},
				DataTypes: []telem.DataType{telem.Float64T},
			},
		}))
	})

	It("Should group the stored fields with no index channel of a message", func(
		ctx SpecContext,
	) {
		src := newSource(ctx, readOf(
			mixed,
			bind(tempField, massCh),
			bind(levelField, levelCh),
			bind(flowField, flowCh),
			bind(dutyField, volCh),
		))
		groups := src.Groups()
		Expect(groups).To(HaveLen(3))
		Expect(groups[0]).To(Equal(read.Group{
			Message:   "Mixed",
			Channels:  channel.Keys{massCh, volCh},
			DataTypes: []telem.DataType{telem.Float64T, telem.Float64T},
		}))
		samples, _ := MustSucceed2(src.Decode(
			[]byte(`{"temp":1.5,"level":2.5,"flow":3.5,"duty":4.5}`),
		))
		Expect(samples[0]).To(Equal(
			read.Sample{Group: 0, Data: [][]byte{f64(1.5), f64(4.5)}},
		))
	})

	It("Should give each group a sample, and stamp only the stamped group", func(
		ctx SpecContext,
	) {
		samples, ok := MustSucceed2(newSource(ctx, mixedRead).Decode(
			[]byte(`{"at":5,"temp":1.5,"level":2.5,"flow":3.5,"duty":4.5}`),
		))
		Expect(ok).To(BeTrue())
		Expect(samples).To(Equal([]read.Sample{
			{Group: 0, Stamp: 5 * telem.SecondTS, Data: [][]byte{f64(1.5)}},
			{Group: 1, Data: [][]byte{f64(2.5)}},
			{Group: 2, Data: [][]byte{f64(3.5)}},
			{Group: 3, Data: [][]byte{f64(4.5)}},
		}))
	})

	DescribeTable("Should drop only the group of a field that does not decode",
		func(ctx SpecContext, doc string, groups []int, msg string) {
			samples, ok, err := newSource(ctx, mixedRead).Decode([]byte(doc))
			Expect(ok).To(BeTrue())
			Expect(err).To(MatchError(msg))
			Expect(groupsOf(samples)).To(Equal(groups))
		},
		Entry("a data field",
			`{"at":5,"temp":"hot","level":2.5,"flow":3.5,"duty":4.5}`,
			[]int{1, 2, 3},
			`field temp: invalid number "hot": validation error`,
		),
		Entry("the time field",
			`{"at":"noon","temp":1.5,"level":2.5,"flow":3.5,"duty":4.5}`,
			[]int{1, 2, 3},
			`field at: invalid number "noon": validation error`,
		),
		Entry("a field with no value and no default",
			`{"at":5,"temp":1.5,"flow":3.5,"duty":4.5}`,
			[]int{0, 2, 3},
			"field level: no value at /level: validation error",
		),
		Entry("a field on a virtual channel",
			`{"at":5,"temp":1.5,"level":2.5,"flow":"fast","duty":4.5}`,
			[]int{0, 1, 3},
			`field flow: invalid number "fast": validation error`,
		),
	)

	Describe("The time rule", func() {
		var (
			sentField = jsonField(
				"sent",
				"/sent",
				icd.TimestampJSONField{TimeFormat: payload.TimeFormatUnixSec},
			)
			timedMsg = jsonMessage(
				"Timed", atField, sentField, tempField, levelField, dutyField,
			)
			timedICD = icd.ICD{
				Key: uuid.New(), Name: "Plant", Messages: []icd.Message{timedMsg},
			}
		)
		// onTwo returns a read of timedMsg with a field on each of the index channels
		// clock and tick and a field on a virtual channel, after the bindings of
		// extra.
		onTwo := func(extra ...icd.ReadBinding) icd.ReadMessage {
			return readOf(timedMsg, append(
				extra,
				bind(tempField, tempCh),
				bind(levelField, levelCh),
				bind(dutyField, dutyCh),
			)...)
		}
		// stamps decodes doc with the Source of rm, and returns the stamp of each
		// group that writes, by its index channel.
		stamps := func(
			ctx context.Context,
			rm icd.ReadMessage,
			doc string,
		) (map[channel.Key]telem.TimeStamp, error) {
			GinkgoHelper()
			src := bindRead(ctx, timedICD, rm)
			samples, ok, err := src.Decode([]byte(doc))
			Expect(ok).To(BeTrue())
			groups := src.Groups()
			out := make(map[channel.Key]telem.TimeStamp, len(samples))
			for _, smp := range samples {
				g := groups[smp.Group]
				Expect(g.Stamped).To(Equal(smp.Stamp != 0))
				out[g.Index] = smp.Stamp
			}
			return out, err
		}
		const doc = `{"at":5,"sent":7,"temp":1.5,"level":2.5,"duty":4.5}`

		DescribeTable("Should stamp each group on an index channel",
			func(
				ctx SpecContext,
				rm icd.ReadMessage,
				atClock, atTick telem.TimeStamp,
			) {
				Expect(MustSucceed(stamps(ctx, rm, doc))).To(Equal(
					map[channel.Key]telem.TimeStamp{
						clock: atClock,
						tick:  atTick,
						0:     0,
					},
				))
			},
			Entry("no time field", onTwo(), telem.TimeStamp(0), telem.TimeStamp(0)),
			Entry("a time field on an index channel, with arrival on the other",
				timed(atField, onTwo(bind(atField, clock))),
				5*telem.SecondTS, telem.TimeStamp(0),
			),
			Entry("a time field on one index channel and a field on the other",
				timed(atField, onTwo(bind(atField, clock), bind(sentField, tick))),
				5*telem.SecondTS, 7*telem.SecondTS,
			),
			Entry("a time field on a data channel",
				timed(atField, onTwo(bind(atField, stampCh))),
				5*telem.SecondTS, 5*telem.SecondTS,
			),
			Entry("a time field that writes no channel",
				timed(atField, onTwo()),
				5*telem.SecondTS, 5*telem.SecondTS,
			),
			Entry("a time field on a data channel and a field on an index channel",
				timed(atField, onTwo(bind(atField, stampCh), bind(sentField, clock))),
				7*telem.SecondTS, 5*telem.SecondTS,
			),
			Entry("no time field and a field on an index channel",
				onTwo(bind(sentField, clock)),
				7*telem.SecondTS, telem.TimeStamp(0),
			),
		)

		DescribeTable("Should stamp the stored fields with no index channel",
			func(ctx SpecContext, extra []icd.ReadBinding, at telem.TimeStamp) {
				src := bindRead(ctx, timedICD, timed(atField, readOf(
					timedMsg,
					append(extra, bind(dutyField, massCh), bind(levelField, dutyCh))...,
				)))
				samples, _ := MustSucceed2(src.Decode([]byte(doc)))
				groups := src.Groups()
				at0 := slices.IndexFunc(groups, func(g read.Group) bool {
					return slices.Contains(g.Channels, massCh)
				})
				Expect(groups[at0].Stamped).To(Equal(at != 0))
				Expect(samples[at0].Stamp).To(Equal(at))
				Expect(groups[len(groups)-1].Stamped).To(BeFalse())
			},
			Entry("a time field that writes no channel",
				nil, 5*telem.SecondTS,
			),
			Entry("a time field on a stored channel with no index channel",
				[]icd.ReadBinding{bind(atField, bareStampCh)}, 5*telem.SecondTS,
			),
			Entry("a time field on an index channel",
				[]icd.ReadBinding{bind(atField, clock)}, 5*telem.SecondTS,
			),
		)

		It("Should write the value of a time field on a data channel", func(
			ctx SpecContext,
		) {
			src := bindRead(
				ctx, timedICD, timed(atField, onTwo(bind(atField, stampCh))),
			)
			Expect(src.Groups()[0]).To(Equal(read.Group{
				Message:   "Timed",
				Index:     clock,
				Stamped:   true,
				Channels:  channel.Keys{stampCh, tempCh},
				DataTypes: []telem.DataType{telem.TimestampT, telem.Float64T},
			}))
			samples, _ := MustSucceed2(src.Decode([]byte(doc)))
			Expect(samples[0].Data[0]).To(Equal(
				telem.ByteOrder.AppendUint64(nil, uint64(5*telem.SecondTS)),
			))
		})

		DescribeTable("Should drop each group that a failed time field times, and no "+
			"virtual group",
			func(ctx SpecContext, rm icd.ReadMessage, kept []channel.Key) {
				written, err := stamps(
					ctx, rm, `{"at":"noon","temp":1.5,"level":2.5,"duty":4.5}`,
				)
				Expect(err).To(MatchError(
					`field at: invalid number "noon": validation error`,
				))
				Expect(lo.Keys(written)).To(ConsistOf(kept))
			},
			Entry("one that writes no channel",
				timed(atField, onTwo()), []channel.Key{0},
			),
			Entry("one on a data channel",
				timed(atField, onTwo(bind(atField, stampCh))), []channel.Key{0},
			),
			Entry("one on an index channel, which times only its group",
				timed(atField, onTwo(bind(atField, clock))), []channel.Key{tick, 0},
			),
		)
	})

	It("Should drop each group with a failed field, and name the first", func(
		ctx SpecContext,
	) {
		samples, ok, err := newSource(ctx, mixedRead).Decode(
			[]byte(`{"at":5,"temp":"hot","flow":3.5,"duty":4.5}`),
		)
		Expect(ok).To(BeTrue())
		Expect(
			err,
		).To(MatchError(`field temp: invalid number "hot": validation error`))
		Expect(groupsOf(samples)).To(Equal([]int{2, 3}))
	})

	It("Should return no samples for a document that is not JSON", func(
		ctx SpecContext,
	) {
		Expect(newSource(ctx, mixedRead).Decode([]byte("on"))).
			Error().To(MatchError(
			"jsontext: invalid character 'o' at start of value: validation error",
		))
	})

	It("Should return no samples and no error for a document that meets no rule",
		func(ctx SpecContext) {
			samples, ok := MustSucceed2(twoReads(ctx, typeMatch("alarm")).Decode(
				[]byte(`{"type":"other","level":2.5}`),
			))
			Expect(ok).To(BeFalse())
			Expect(samples).To(BeEmpty())
		},
	)

	It("Should return no samples for a document that meets two match rules", func(
		ctx SpecContext,
	) {
		present := &icd.JSONMatch{Variant: icd.PresentJSONMatch{
			JSONBaseMatch: icd.JSONBaseMatch{Pointer: "/level"},
		}}
		Expect(twoReads(ctx, present).Decode(
			[]byte(`{"type":"reading","at":5,"temp":1.5,"level":2.5}`),
		)).Error().To(MatchError(
			"document matches messages Reading and Alarm: validation error",
		))
	})

	It("Should hold only the samples of the last document", func(ctx SpecContext) {
		src := newSource(ctx, mixedRead)
		MustSucceed2(src.Decode(
			[]byte(`{"at":5,"temp":1.5,"level":2.5,"flow":3.5,"duty":4.5}`),
		))
		samples, _ := MustSucceed2(src.Decode(
			[]byte(`{"at":6,"temp":7.5,"level":8.5,"flow":9.5,"duty":10.5}`),
		))
		Expect(samples[0].Data).To(Equal([][]byte{f64(7.5)}))
		Expect(samples[3].Data).To(Equal([][]byte{f64(10.5)}))
	})

	It("Should give the groups of each read their own positions", func(
		ctx SpecContext,
	) {
		src := twoReads(ctx, typeMatch("alarm"))
		samples, _ := MustSucceed2(src.Decode([]byte(`{"type":"alarm","level":2.5}`)))
		Expect(samples).To(Equal([]read.Sample{
			{Group: 1, Data: [][]byte{f64(2.5)}},
		}))
		Expect(src.Groups()[1]).To(Equal(read.Group{
			Read:      1,
			Message:   "Alarm",
			Index:     tick,
			Channels:  channel.Keys{levelCh},
			DataTypes: []telem.DataType{telem.Float64T},
		}))
	})

	It("Should name the message of the read of each group", func(ctx SpecContext) {
		Expect(lo.Map(
			twoReads(ctx, typeMatch("alarm")).Groups(),
			func(g read.Group, _ int) string { return g.Message },
		)).To(Equal([]string{"Reading", "Alarm"}))
	})

	Describe("A field with words", func() {
		var source *read.Source
		BeforeEach(func(ctx SpecContext) {
			created := []enumeration.Enumeration{{
				Name: "Valve",
				Entries: []enumeration.Entry{
					{Key: "closed", Value: 0, Name: "Closed"},
					{Key: "open", Value: 1, Name: "Open"},
				},
			}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return enums.NewWriter(tx).CreateMany(ctx, created)
			})).To(Succeed())
			pos := jsonField("pos", "/pos", icd.IntegerJSONField{
				Default: new(payload.Integer(1)),
				States: &icd.States{
					Enumeration: created[0].Key,
					Words: []icd.Word{
						{Text: "SHUT", Entry: "closed"},
						{Text: "OPEN", Entry: "open"},
					},
				},
			})
			b := pos.Base()
			b.Scale = 2
			pos.SetBase(b)
			m := jsonMessage("Valve", pos)
			valves := icd.ICD{
				Key:      uuid.New(),
				Name:     "Valves",
				Messages: []icd.Message{m},
			}
			source = bindRead(ctx, valves, readOf(m, bind(pos, flowCh)))
		})

		DescribeTable("Should decode the value of the field",
			func(doc string, value float64) {
				samples, ok := MustSucceed2(source.Decode([]byte(doc)))
				Expect(ok).To(BeTrue())
				Expect(samples).To(Equal([]read.Sample{{Data: [][]byte{f64(value)}}}))
			},
			Entry("a word, as the value of its entry", `{"pos":"OPEN"}`, 1.0),
			Entry("a number, scaled", `{"pos":3}`, 6.0),
			Entry("no value, as the default entry value", `{}`, 1.0),
		)
	})

	Describe("Text and binary messages", func() {
		var (
			level = icd.TextField{Variant: icd.DelimitedTextField{
				TextBaseField: icd.TextBaseField{
					BaseField: icd.BaseField{Key: uuid.New(), Name: "level", Scale: 1},
				},
				Position: 1,
			}}
			line = icd.Message{
				Key:  uuid.New(),
				Name: "Line",
				Payload: icd.Payload{Variant: icd.TextPayload{
					Delimiter: ",", Prefix: "L", Fields: []icd.TextField{level},
				}},
			}
			flow = icd.BinaryField{Variant: icd.UnsignedBinaryField{
				BinaryBaseField: icd.BinaryBaseField{
					BaseField: icd.BaseField{Key: uuid.New(), Name: "flow", Scale: 1},
					BitLength: 16,
					ByteOrder: icd.ByteOrderLittleEndian,
				},
			}}
			frame = icd.Message{
				Key:  uuid.New(),
				Name: "Frame",
				Payload: icd.Payload{Variant: icd.BinaryPayload{
					Fields: []icd.BinaryField{flow},
				}},
			}
			plant = icd.ICD{
				Key: uuid.New(), Name: "Plant", Messages: []icd.Message{line, frame},
			}
			lineRead = readOf(line, icd.ReadBinding{
				Field: level.Base().Key, Channel: levelCh,
			})
			frameRead = readOf(frame, icd.ReadBinding{
				Field: flow.Base().Key, Channel: flowCh,
			})
		)

		DescribeTable("Should decode a line of a text message", func(
			ctx SpecContext,
			line string,
		) {
			samples, ok := MustSucceed2(
				bindRead(ctx, plant, lineRead).Decode([]byte(line)),
			)
			Expect(ok).To(BeTrue())
			Expect(samples).To(Equal([]read.Sample{
				{Group: 0, Data: [][]byte{f64(2.5)}},
			}))
		},
			Entry("with no line end", "L,2.5"),
			Entry("with a newline", "L,2.5\n"),
			Entry("with a carriage return and a newline", "L,2.5\r\n"),
		)

		It("Should drop the group of a text field that does not decode", func(
			ctx SpecContext,
		) {
			samples, ok, err := bindRead(ctx, plant, lineRead).Decode([]byte("L,high"))
			Expect(ok).To(BeTrue())
			Expect(err).To(MatchError(
				`field level: invalid number "high": validation error`,
			))
			Expect(samples).To(BeEmpty())
		})

		It("Should decode a payload of a binary message", func(ctx SpecContext) {
			samples, ok := MustSucceed2(
				bindRead(ctx, plant, frameRead).Decode([]byte{0x10, 0x01}),
			)
			Expect(ok).To(BeTrue())
			Expect(samples).To(Equal([]read.Sample{
				{Group: 0, Data: [][]byte{f64(272)}},
			}))
		})

		It(
			"Should not give the group of a field that the multiplexors of a payload do "+
				"not select",
			func(ctx SpecContext) {
				field := func(
					name string,
					offset uint16,
					mux *icd.FieldKey,
					values ...int32,
				) icd.BinaryField {
					return icd.BinaryField{Variant: icd.UnsignedBinaryField{
						BinaryBaseField: icd.BinaryBaseField{
							Key:             uuid.New(),
							Name:            name,
							Scale:           1,
							StartBit:        offset * 8,
							BitLength:       8,
							ByteOrder:       icd.ByteOrderLittleEndian,
							Multiplexor:     mux,
							MultiplexValues: values,
						},
					}}
				}
				mode := field("mode", 0, nil)
				a := field("a", 1, new(mode.Base().Key), 0)
				b := field("b", 2, new(mode.Base().Key), 1)
				muxed := icd.Message{
					Key:  uuid.New(),
					Name: "Muxed",
					Payload: icd.Payload{Variant: icd.BinaryPayload{
						Fields: []icd.BinaryField{mode, a, b},
					}},
				}
				ic := icd.ICD{
					Key:      uuid.New(),
					Name:     "Plant",
					Messages: []icd.Message{muxed},
				}
				src := bindRead(ctx, ic, readOf(
					muxed,
					icd.ReadBinding{Field: a.Base().Key, Channel: tempCh},
					icd.ReadBinding{Field: b.Base().Key, Channel: levelCh},
				))
				samples, ok := MustSucceed2(src.Decode([]byte{1, 5, 7}))
				Expect(ok).To(BeTrue())
				Expect(
					samples,
				).To(Equal([]read.Sample{{Group: 1, Data: [][]byte{f64(7)}}}))
			},
		)

		It("Should drop the group of a binary field that the payload is too short for",
			func(ctx SpecContext) {
				samples, ok, err := bindRead(ctx, plant, frameRead).Decode([]byte{0x10})
				Expect(ok).To(BeTrue())
				Expect(err).To(MatchError(
					"field flow: the payload has 1 bytes and the field needs 2: " +
						"validation error",
				))
				Expect(samples).To(BeEmpty())
			},
		)
	})

	DescribeTable("Should give the keys of a group with its index channel first",
		func(g read.Group, keys channel.Keys) { Expect(g.Keys()).To(Equal(keys)) },
		Entry("a group on an index channel",
			read.Group{Index: clock, Channels: channel.Keys{tempCh}},
			channel.Keys{clock, tempCh},
		),
		Entry("a group that binds only its index channel",
			read.Group{Index: clock, Stamped: true},
			channel.Keys{clock},
		),
		Entry("a group on a virtual channel",
			read.Group{Virtual: true, Channels: channel.Keys{flowCh}},
			channel.Keys{flowCh},
		),
	)

	DescribeTable("Should group and read a multiplexed message as the Driver does",
		func(ctx SpecContext, c muxedCase) {
			held := map[channel.Key]icdv0.Channel{}
			rm := icd.ReadMessage{Message: muxed.Message.Key}
			for _, b := range c.Bindings {
				held[b.Channel] = icdv0.Channel{
					Name:     "data",
					DataType: telem.Float64T,
					IndexKey: b.Index,
					Virtual:  b.Virtual,
				}
				if b.Index != 0 {
					held[b.Index] = icdv0.Channel{
						Name:     "index",
						DataType: telem.TimestampT,
						Index:    true,
						IndexKey: b.Index,
					}
				}
				rm.Bindings = append(
					rm.Bindings, icd.ReadBinding{Field: b.Field, Channel: b.Channel},
				)
			}
			resolver := read.NewResolver(icdSvc, func(
				context.Context,
				gorp.Snapshot,
				[]channel.Key,
			) (map[channel.Key]icdv0.Channel, error) {
				return held, nil
			})
			ic := icd.ICD{
				Key: uuid.New(), Name: "Bus", Messages: []icd.Message{muxed.Message},
			}
			rd := readAt(0, ic.Key, rm)
			checker := MustSucceed(resolver.NewChecker(
				ctx, db, []read.Read{rd}, nil, map[icd.Key]icd.ICD{ic.Key: ic}, nil,
			))
			if c.Refused {
				Expect(checker.Read(rd, nil)).To(MatchError(validate.ErrValidation))
				return
			}
			Expect(checker.Read(rd, nil)).To(Succeed())
			src := MustSucceed(checker.Bind(rd))
			var timed []channel.Keys
			for _, g := range src.Groups() {
				if !g.Virtual {
					timed = append(timed, g.Channels)
				}
			}
			Expect(timed).To(Equal(c.Groups))
			for _, p := range c.Payloads {
				samples, ok := MustSucceed2(
					src.Decode(MustSucceed(hex.DecodeString(p.Hex))),
				)
				Expect(ok).To(BeTrue())
				var written channel.Keys
				for _, sample := range samples {
					written = append(written, src.Groups()[sample.Group].Channels...)
				}
				slices.Sort(written)
				Expect(written).To(Equal(p.Channels), p.Hex)
			}
		},
		lo.Map(muxed.Cases, func(c muxedCase, _ int) TableEntry {
			return Entry(c.Name, c)
		}),
	)

	DescribeTable("Should time the groups of a message as the Driver does",
		func(ctx SpecContext, c timeCase) {
			held := map[channel.Key]icdv0.Channel{}
			rm := icd.ReadMessage{Message: timeRule.Message.Key, Time: c.Time}
			for _, b := range c.Bindings {
				held[b.Channel] = icdv0.Channel{
					Name:     "data",
					DataType: b.DataType,
					IndexKey: b.Index,
					Virtual:  b.Virtual,
				}
				if b.Index != 0 {
					held[b.Index] = icdv0.Channel{
						Name:     "index",
						DataType: telem.TimestampT,
						Index:    true,
						IndexKey: b.Index,
					}
				}
				rm.Bindings = append(
					rm.Bindings, icd.ReadBinding{Field: b.Field, Channel: b.Channel},
				)
			}
			resolver := read.NewResolver(icdSvc, func(
				context.Context,
				gorp.Snapshot,
				[]channel.Key,
			) (map[channel.Key]icdv0.Channel, error) {
				return held, nil
			})
			ic := icd.ICD{
				Key:      uuid.New(),
				Name:     "Plant",
				Messages: []icd.Message{timeRule.Message},
			}
			rd := readAt(0, ic.Key, rm)
			checker := MustSucceed(resolver.NewChecker(
				ctx, db, []read.Read{rd}, nil, map[icd.Key]icd.ICD{ic.Key: ic}, nil,
			))
			Expect(checker.Read(rd, nil)).To(Succeed())
			src := MustSucceed(checker.Bind(rd))
			for _, p := range c.Payloads {
				samples, ok, err := src.Decode([]byte(p.JSON))
				Expect(ok).To(BeTrue())
				// The first payload has a valid time, so it writes every group.
				if len(p.Groups) < len(c.Payloads[0].Groups) {
					Expect(err).To(MatchError(HavePrefix("field at: ")), p.JSON)
				} else {
					Expect(err).ToNot(HaveOccurred(), p.JSON)
				}
				written := []timedGroup{}
				for _, sample := range samples {
					g := src.Groups()[sample.Group]
					if g.Virtual {
						continue
					}
					out := timedGroup{Channels: g.Channels}
					if g.Stamped {
						out.Time = &sample.Stamp
					}
					written = append(written, out)
				}
				Expect(written).To(Equal(p.Groups), p.JSON)
			}
		},
		lo.Map(timeRule.Cases, func(c timeCase, _ int) TableEntry {
			return Entry(c.Name, c)
		}),
	)

	DescribeTable("Should give the channel that holds the time of a group",
		func(g read.Group, key channel.Key) { Expect(g.TimeKey()).To(Equal(key)) },
		Entry("the index channel",
			read.Group{Index: clock, Channels: channel.Keys{tempCh}}, clock,
		),
		Entry("the first stored channel with no index channel",
			read.Group{Channels: channel.Keys{massCh, volCh}}, massCh,
		),
		Entry("none for a virtual channel",
			read.Group{Virtual: true, Channels: channel.Keys{flowCh}}, channel.Key(0),
		),
	)
})
