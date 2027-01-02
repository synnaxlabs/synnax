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
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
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
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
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
	Groups   []channel.Keys `json:"groups"`
	Payloads []muxedPayload `json:"payloads"`
}

type muxedBinding struct {
	Field   icd.FieldKey `json:"field"`
	Channel channel.Key  `json:"channel"`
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
		tempCh  channel.Key = 1
		levelCh channel.Key = 2
		flowCh  channel.Key = 3
		dutyCh  channel.Key = 4
		stampCh channel.Key = 5
	)
	var (
		channels = map[channel.Key]icdv0.Channel{
			tempCh:  {Name: "temp", DataType: telem.Float64T},
			levelCh: {Name: "level", DataType: telem.Float64T},
			flowCh:  {Name: "flow", DataType: telem.Float64T, Virtual: true},
			dutyCh:  {Name: "duty", DataType: telem.Float64T, Virtual: true},
			stampCh: {Name: "stamp", DataType: telem.TimestampT},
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
		// mixedRead reads two fields on stored channels, which a time field stamps, and
		// two fields on virtual channels.
		mixedRead = timed(atField, readOf(
			mixed,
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
	// bindTwo returns a source of a Reading read whose /type is "reading" and that
	// holds temp, and an Alarm read that meets alarm and holds level.
	bindTwo := func(
		ctx context.Context,
		alarm *icd.JSONMatch,
		temp, level icd.ReadBinding,
	) *read.Source {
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
			timed(atField, readOf(reading, temp)),
			readOf(alarming, level),
		)
	}
	// twoReads returns the source of bindTwo with a channel for temp and for level.
	twoReads := func(ctx context.Context, alarm *icd.JSONMatch) *read.Source {
		GinkgoHelper()
		return bindTwo(
			ctx, alarm, bind(tempField, tempCh), bind(levelField, levelCh),
		)
	}

	It("Should group the stored fields, and each virtual field alone", func(
		ctx SpecContext,
	) {
		Expect(newSource(ctx, mixedRead).Groups()).To(Equal([]read.Group{
			{
				Message:   "Mixed",
				Stamped:   true,
				Channels:  channel.Keys{tempCh, levelCh},
				DataTypes: []telem.DataType{telem.Float64T, telem.Float64T},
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

	It("Should give each group a sample, and stamp only the stored fields", func(
		ctx SpecContext,
	) {
		samples, ok := MustSucceed2(newSource(ctx, mixedRead).Decode(
			[]byte(`{"at":5,"temp":1.5,"level":2.5,"flow":3.5,"duty":4.5}`),
		))
		Expect(ok).To(BeTrue())
		Expect(samples).To(Equal([]read.Sample{
			{Group: 0, Stamp: 5 * telem.SecondTS, Data: [][]byte{f64(1.5), f64(2.5)}},
			{Group: 1, Data: [][]byte{f64(3.5)}},
			{Group: 2, Data: [][]byte{f64(4.5)}},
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
			[]int{1, 2},
			`field temp: invalid number "hot": validation error`,
		),
		Entry("the time field",
			`{"at":"noon","temp":1.5,"level":2.5,"flow":3.5,"duty":4.5}`,
			[]int{1, 2},
			`field at: invalid number "noon": validation error`,
		),
		Entry("a field with no value and no default",
			`{"at":5,"temp":1.5,"flow":3.5,"duty":4.5}`,
			[]int{1, 2},
			"field level: no value at /level: validation error",
		),
		Entry("a field on a virtual channel",
			`{"at":5,"temp":1.5,"level":2.5,"flow":"fast","duty":4.5}`,
			[]int{0, 2},
			`field flow: invalid number "fast": validation error`,
		),
	)

	Describe("Skipped invalid values", func() {
		skipping := func(b icd.ReadBinding) icd.ReadBinding {
			b.InvalidSkipped = true
			return b
		}
		// skippingRead reads a field that skips its invalid values beside one that does
		// not, both on stored channels, and one on a virtual channel that skips them.
		skippingRead := func(ctx context.Context) *read.Source {
			GinkgoHelper()
			return newSource(ctx, timed(atField, readOf(
				mixed,
				skipping(bind(tempField, tempCh)),
				bind(levelField, levelCh),
				skipping(bind(flowField, flowCh)),
			)))
		}

		const waiting = "Waiting for the first valid value of "
		// watch returns an Unseen of s, which it names "plant".
		watch := func(s *read.Source) *read.Unseen {
			u := new(read.Unseen)
			u.Add(s, "plant")
			return u
		}

		It("Should group the stored field alone", func(ctx SpecContext) {
			Expect(lo.Map(skippingRead(ctx).Groups(), func(
				g read.Group, _ int,
			) channel.Keys {
				return g.Channels
			})).To(Equal([]channel.Keys{{tempCh}, {levelCh}, {flowCh}}))
		})

		DescribeTable("Should drop only the field, with no error",
			func(ctx SpecContext, doc string, groups []int, unseen string) {
				s := skippingRead(ctx)
				u := watch(s)
				samples, ok := MustSucceed2(s.Decode([]byte(doc)))
				Expect(ok).To(BeTrue())
				Expect(groupsOf(samples)).To(Equal(groups))
				Expect(u.Note()).To(Equal(waiting + unseen + " (plant)."))
			},
			Entry("no value",
				`{"at":5,"level":2.5,"flow":3.5}`, []int{1, 2}, "temp",
			),
			Entry("null",
				`{"at":5,"temp":null,"level":2.5,"flow":3.5}`,
				[]int{1, 2}, "temp",
			),
			Entry("text",
				`{"at":5,"temp":"off","level":2.5,"flow":3.5}`,
				[]int{1, 2}, "temp",
			),
			Entry("a NaN",
				`{"at":5,"temp":"NaN","level":2.5,"flow":3.5}`,
				[]int{1, 2}, "temp",
			),
			Entry("no value on a virtual channel",
				`{"at":5,"temp":1.5,"level":2.5}`, []int{0, 1}, "flow",
			),
		)

		It("Should skip a NaN on a 32-bit float channel", func(ctx SpecContext) {
			const narrowCh channel.Key = 6
			channels[narrowCh] = icdv0.Channel{
				Name: "narrow", DataType: telem.Float32T,
			}
			DeferCleanup(func() { delete(channels, narrowCh) })
			s := newSource(ctx, readOf(mixed, skipping(bind(tempField, narrowCh))))
			samples, _ := MustSucceed2(s.Decode([]byte(`{"temp":"NaN"}`)))
			Expect(samples).To(BeEmpty())
			samples, _ = MustSucceed2(s.Decode([]byte(`{"temp":1.5}`)))
			Expect(samples).To(HaveLen(1))
		})

		It("Should name no field once it had a valid value", func(ctx SpecContext) {
			s := skippingRead(ctx)
			u := watch(s)
			Expect(u.Note()).To(BeEmpty())
			for _, doc := range []string{
				`{"at":5,"level":2.5}`,
				`{"at":6,"temp":1.5,"level":2.5,"flow":3.5}`,
				`{"at":7,"level":2.5}`,
			} {
				MustSucceed2(s.Decode([]byte(doc)))
			}
			Expect(u.Note()).To(BeEmpty())
		})

		It("Should name the message of a field of a read of two", func(
			ctx SpecContext,
		) {
			s := bindTwo(
				ctx,
				typeMatch("alarm"),
				skipping(bind(tempField, tempCh)),
				skipping(bind(levelField, levelCh)),
			)
			u := watch(s)
			MustSucceed2(s.Decode([]byte(`{"type":"reading","at":5}`)))
			MustSucceed2(s.Decode([]byte(`{"type":"alarm"}`)))
			Expect(u.Note()).To(Equal(
				waiting + "temp of Reading (plant) and level of Alarm (plant).",
			))
		})

		It("Should forget the values of before a reset", func(ctx SpecContext) {
			s := skippingRead(ctx)
			u := watch(s)
			MustSucceed2(s.Decode([]byte(`{"at":5,"temp":1.5,"level":2.5}`)))
			Expect(u.Note()).To(Equal(waiting + "flow (plant)."))
			u.Reset()
			Expect(u.Note()).To(BeEmpty())
			MustSucceed2(s.Decode([]byte(`{"at":6,"level":2.5,"flow":3.5}`)))
			Expect(u.Note()).To(Equal(waiting + "temp (plant)."))
		})

		It("Should describe the fields of every source in one sentence", func(
			ctx SpecContext,
		) {
			u := new(read.Unseen)
			names := make([]string, 0, 12)
			for i := range 12 {
				s := newSource(ctx, readOf(mixed, skipping(bind(tempField, tempCh))))
				from := "s" + strconv.Itoa(i)
				u.Add(s, from)
				MustSucceed2(s.Decode([]byte(`{}`)))
				names = append(names, "temp ("+from+")")
				switch i {
				case 1:
					Expect(u.Note()).To(Equal(waiting + "temp (s0) and temp (s1)."))
				case 2:
					Expect(u.Note()).To(Equal(
						waiting + "temp (s0), temp (s1), and temp (s2).",
					))
				}
			}
			Expect(u.Note()).To(Equal(
				waiting + strings.Join(names[:10], ", ") + ", and 2 more.",
			))
		})

		It("Should not build the note again while the fields stay the same", func(
			ctx SpecContext,
		) {
			s := skippingRead(ctx)
			u := watch(s)
			doc := []byte(`{"at":5,"level":2.5}`)
			MustSucceed2(s.Decode(doc))
			Expect(u.Note()).To(HaveSuffix("temp (plant) and flow (plant)."))
			Expect(testing.AllocsPerRun(100, func() { u.Note() })).To(BeZero())
			MustSucceed2(s.Decode(doc))
			Expect(testing.AllocsPerRun(1, func() { u.Note() })).To(BeZero())
		})

		It("Should still report the invalid value of another field", func(
			ctx SpecContext,
		) {
			samples, ok, err := skippingRead(ctx).
				Decode([]byte(`{"at":5,"level":"high","flow":3.5}`))
			Expect(ok).To(BeTrue())
			Expect(err).To(MatchError(
				`field level: invalid number "high": validation error`,
			))
			Expect(groupsOf(samples)).To(Equal([]int{2}))
		})

		It("Should still report an invalid time", func(ctx SpecContext) {
			s := newSource(ctx, timed(atField, readOf(
				mixed, skipping(bind(atField, stampCh)), bind(tempField, tempCh),
			)))
			u := watch(s)
			samples, ok, err := s.Decode([]byte(`{"at":"noon","temp":1.5}`))
			Expect(ok).To(BeTrue())
			Expect(err).To(MatchError(
				`field at: invalid number "noon": validation error`,
			))
			Expect(samples).To(BeEmpty())
			Expect(u.Note()).To(BeEmpty())
		})
	})

	Describe("Scales", func() {
		const wholeCh channel.Key = 6
		var volts scale.Key
		BeforeEach(func(ctx SpecContext) {
			// The scale has a slope of 125.
			volts = MustSucceed(scaletestutil.Create(ctx, db, scales, ""))
			channels[wholeCh] = icdv0.Channel{Name: "whole", DataType: telem.Int8T}
			DeferCleanup(func() { delete(channels, wholeCh) })
		})
		// scaled returns b with the scale.
		scaled := func(b icd.ReadBinding) icd.ReadBinding {
			b.Scale = &volts
			return b
		}
		// decode returns the sample of each channel in doc.
		decode := func(s *read.Source, doc string) [][]byte {
			GinkgoHelper()
			samples, ok := MustSucceed2(s.Decode([]byte(doc)))
			Expect(ok).To(BeTrue())
			Expect(samples).To(HaveLen(1))
			return samples[0].Data
		}
		i8 := func(v int8) []byte { return telem.NewSeriesV(v).Data }
		warning := func(c read.Checker) string {
			message, _ := c.Scaler().Warning()
			return message
		}

		It("Should scale only the fields that have a scale", func(ctx SpecContext) {
			s := newSource(ctx, readOf(
				mixed, scaled(bind(tempField, tempCh)), bind(levelField, levelCh),
			))
			Expect(decode(s, `{"temp":0.5,"level":0.5}`)).
				To(Equal([][]byte{f64(62.5), f64(0.5)}))
			Expect(decode(s, `{"temp":2,"level":3}`)).
				To(Equal([][]byte{f64(250), f64(3)}))
		})

		It("Should scale the fraction that an integer channel does not hold", func(
			ctx SpecContext,
		) {
			rd := readAt(0, ic.Key, readOf(mixed, scaled(bind(tempField, wholeCh))))
			c := MustSucceed(resolver.NewChecker(
				ctx, db, []read.Read{rd}, nil, map[icd.Key]icd.ICD{ic.Key: ic}, nil,
			))
			Expect(c.Read(rd, nil)).To(Succeed())
			s := MustSucceed(c.Bind(rd))
			Expect(s.Groups()[0].DataTypes).To(Equal([]telem.DataType{telem.Int8T}))
			Expect(decode(s, `{"temp":0.5}`)).To(Equal([][]byte{i8(62)}))
			Expect(warning(c)).To(Equal("Scaled values lose their fraction"))
			Expect(decode(s, `{"temp":-4}`)).To(Equal([][]byte{i8(-128)}))
			Expect(warning(c)).To(Equal("Scaled values do not fit"))
			Expect(decode(s, `{"temp":1}`)).To(Equal([][]byte{i8(125)}))
		})

		It("Should scale the default of a field each time", func(ctx SpecContext) {
			missing := jsonField("missing", "/missing", icd.FloatJSONField{
				Default: new(payload.Float(2)),
			})
			m := jsonMessage("Defaulted", missing)
			s := bindRead(
				ctx,
				icd.ICD{Key: uuid.New(), Name: "Plant", Messages: []icd.Message{m}},
				readOf(m, scaled(bind(missing, tempCh))),
			)
			Expect(decode(s, `{}`)).To(Equal([][]byte{f64(250)}))
			Expect(decode(s, `{}`)).To(Equal([][]byte{f64(250)}))
		})

		It("Should fail to bind a scale that does not exist", func(ctx SpecContext) {
			gone := bind(tempField, tempCh)
			gone.Scale = new(uuid.New())
			rd := readAt(0, ic.Key, readOf(mixed, gone))
			c := MustSucceed(resolver.NewChecker(
				ctx, db, []read.Read{rd}, nil, map[icd.Key]icd.ICD{ic.Key: ic}, nil,
			))
			Expect(c.Bind(rd)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(fmt.Sprintf(
					"reads.0.messages.0.bindings.0.scale: scale %s of channel temp "+
						"does not exist",
					gone.Scale,
				)),
			))
		})
	})

	Describe("Raw readings", func() {
		const (
			tempRawCh  channel.Key = 7
			levelRawCh channel.Key = 8
			flowRawCh  channel.Key = 9
		)
		BeforeEach(func() {
			channels[tempRawCh] = icdv0.Channel{
				Name: "temp_raw", DataType: telem.Float64T,
			}
			channels[levelRawCh] = icdv0.Channel{
				Name: "level_raw", DataType: telem.Float32T,
			}
			channels[flowRawCh] = icdv0.Channel{
				Name: "flow_raw", DataType: telem.Float64T, Virtual: true,
			}
			DeferCleanup(func() {
				for _, key := range []channel.Key{tempRawCh, levelRawCh, flowRawCh} {
					delete(channels, key)
				}
			})
		})
		// savingRead reads three fields that save their raw readings. A scale with a
		// slope of 125 changes the first.
		savingRead := func(ctx context.Context) *read.Source {
			GinkgoHelper()
			hot := saving(bind(tempField, tempCh), tempRawCh)
			hot.Scale = new(MustSucceed(scaletestutil.Create(ctx, db, scales, "")))
			return newSource(ctx, timed(atField, readOf(
				mixed,
				hot,
				saving(bind(levelField, levelCh), levelRawCh),
				saving(bind(flowField, flowCh), flowRawCh),
			)))
		}

		It("Should group each stored channel with that of its field", func(
			ctx SpecContext,
		) {
			Expect(savingRead(ctx).Groups()).To(Equal([]read.Group{
				{
					Message:  "Mixed",
					Stamped:  true,
					Channels: channel.Keys{tempCh, tempRawCh, levelCh, levelRawCh},
					DataTypes: []telem.DataType{
						telem.Float64T, telem.Float64T, telem.Float64T, telem.Float32T,
					},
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
					Channels:  channel.Keys{flowRawCh},
					DataTypes: []telem.DataType{telem.Float64T},
				},
			}))
		})

		It("Should give the reading before the scale", func(ctx SpecContext) {
			s := savingRead(ctx)
			for range 2 {
				samples, ok := MustSucceed2(
					s.Decode([]byte(`{"at":5,"temp":0.5,"level":2.5,"flow":3.5}`)),
				)
				Expect(ok).To(BeTrue())
				Expect(samples).To(Equal([]read.Sample{
					{
						Group: 0,
						Stamp: 5 * telem.SecondTS,
						Data: [][]byte{
							f64(62.5),
							f64(0.5),
							f64(2.5),
							telem.NewSeriesV[float32](2.5).Data,
						},
					},
					{Group: 1, Data: [][]byte{f64(3.5)}},
					{Group: 2, Data: [][]byte{f64(3.5)}},
				}))
			}
		})

		It("Should drop the raw reading of a field that does not decode", func(
			ctx SpecContext,
		) {
			samples, ok, err := savingRead(ctx).
				Decode([]byte(`{"at":5,"temp":0.5,"level":2.5,"flow":"fast"}`))
			Expect(ok).To(BeTrue())
			Expect(err).To(MatchError(
				`field flow: invalid number "fast": validation error`,
			))
			Expect(groupsOf(samples)).To(Equal([]int{0}))
		})

		It("Should stamp the readings with a time field that saves nothing", func(
			ctx SpecContext,
		) {
			s := newSource(ctx, timed(atField, readOf(
				mixed,
				saving(bind(tempField, tempCh), tempRawCh),
				bind(atField, stampCh),
			)))
			samples, ok := MustSucceed2(s.Decode([]byte(`{"at":5,"temp":0.5}`)))
			Expect(ok).To(BeTrue())
			Expect(samples).To(HaveLen(1))
			Expect(samples[0].Stamp).To(Equal(5 * telem.SecondTS))
		})

		DescribeTable("Should fail to bind a field with no channel for its readings",
			func(ctx SpecContext, key channel.Key, msg string) {
				rd := readAt(0, ic.Key, readOf(
					mixed, saving(bind(tempField, tempCh), key),
				))
				c := MustSucceed(resolver.NewChecker(
					ctx, db, []read.Read{rd}, nil, map[icd.Key]icd.ICD{ic.Key: ic}, nil,
				))
				Expect(c.Bind(rd)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError("reads.0.messages.0.bindings.0.raw.channel: "+msg),
				))
			},
			Entry("a channel that a client has yet to create", channel.Key(0),
				"field temp saves its raw readings, but has no channel for them",
			),
			Entry("a channel that does not exist", channel.Key(99),
				"channel 99 does not exist",
			),
		)
	})

	Describe("The time rule", func() {
		var (
			timedMsg = jsonMessage("Timed", atField, tempField, levelField, dutyField)
			timedICD = icd.ICD{
				Key: uuid.New(), Name: "Plant", Messages: []icd.Message{timedMsg},
			}
		)
		// stored returns a read of timedMsg with two fields on stored channels and one
		// on a virtual channel, after the bindings of extra.
		stored := func(extra ...icd.ReadBinding) icd.ReadMessage {
			return readOf(timedMsg, append(
				extra,
				bind(tempField, tempCh),
				bind(levelField, levelCh),
				bind(dutyField, dutyCh),
			)...)
		}

		DescribeTable("Should stamp the stored fields, and no virtual field",
			func(ctx SpecContext, rm icd.ReadMessage, at telem.TimeStamp) {
				src := bindRead(ctx, timedICD, rm)
				samples, ok := MustSucceed2(src.Decode(
					[]byte(`{"at":5,"temp":1.5,"level":2.5,"duty":4.5}`),
				))
				Expect(ok).To(BeTrue())
				groups := src.Groups()
				Expect(groups).To(HaveLen(2))
				Expect(samples).To(HaveLen(2))
				Expect(groups[0].Stamped).To(Equal(at != 0))
				Expect(samples[0].Stamp).To(Equal(at))
				Expect(groups[1].Virtual).To(BeTrue())
				Expect(groups[1].Stamped).To(BeFalse())
				Expect(samples[1].Stamp).To(BeZero())
			},
			Entry("no time field", stored(), telem.TimeStamp(0)),
			Entry("a time field that writes no channel",
				timed(atField, stored()), 5*telem.SecondTS,
			),
			Entry("a time field on a stored channel",
				timed(atField, stored(bind(atField, stampCh))), 5*telem.SecondTS,
			),
			Entry("a timestamp field that is not the time field",
				stored(bind(atField, stampCh)), telem.TimeStamp(0),
			),
		)

		It("Should write the value of a time field on a stored channel", func(
			ctx SpecContext,
		) {
			src := bindRead(
				ctx, timedICD, timed(atField, stored(bind(atField, stampCh))),
			)
			Expect(src.Groups()[0]).To(Equal(read.Group{
				Message:  "Timed",
				Stamped:  true,
				Channels: channel.Keys{stampCh, tempCh, levelCh},
				DataTypes: []telem.DataType{
					telem.TimestampT, telem.Float64T, telem.Float64T,
				},
			}))
			samples, _ := MustSucceed2(src.Decode(
				[]byte(`{"at":5,"temp":1.5,"level":2.5,"duty":4.5}`),
			))
			Expect(samples[0].Data[0]).To(Equal(
				telem.ByteOrder.AppendUint64(nil, uint64(5*telem.SecondTS)),
			))
		})

		DescribeTable("Should drop the stored fields of a failed time field, and no "+
			"virtual field",
			func(ctx SpecContext, rm icd.ReadMessage) {
				samples, ok, err := bindRead(ctx, timedICD, rm).Decode(
					[]byte(`{"at":"noon","temp":1.5,"level":2.5,"duty":4.5}`),
				)
				Expect(ok).To(BeTrue())
				Expect(err).To(MatchError(
					`field at: invalid number "noon": validation error`,
				))
				Expect(groupsOf(samples)).To(Equal([]int{1}))
			},
			Entry("one that writes no channel", timed(atField, stored())),
			Entry("one on a stored channel",
				timed(atField, stored(bind(atField, stampCh))),
			),
		)
	})

	It("Should drop each group with a failed field, and name the first", func(
		ctx SpecContext,
	) {
		samples, ok, err := newSource(ctx, mixedRead).Decode(
			[]byte(`{"at":5,"temp":"hot","level":2.5,"flow":"fast","duty":4.5}`),
		)
		Expect(ok).To(BeTrue())
		Expect(
			err,
		).To(MatchError(`field temp: invalid number "hot": validation error`))
		Expect(groupsOf(samples)).To(Equal([]int{2}))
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
		Expect(samples[0].Data).To(Equal([][]byte{f64(7.5), f64(8.5)}))
		Expect(samples[2].Data).To(Equal([][]byte{f64(10.5)}))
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
				Name: "Vent",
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

	DescribeTable("Should group and read a multiplexed message as the Driver does",
		func(ctx SpecContext, c muxedCase) {
			held := map[channel.Key]icdv0.Channel{}
			rm := icd.ReadMessage{Message: muxed.Message.Key}
			for _, b := range c.Bindings {
				held[b.Channel] = icdv0.Channel{
					Name:     "data",
					DataType: telem.Float64T,
					Virtual:  b.Virtual,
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
					Virtual:  b.Virtual,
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
		Entry("the first stored channel",
			read.Group{Channels: channel.Keys{tempCh, levelCh}}, tempCh,
		),
		Entry("none for a virtual channel",
			read.Group{Virtual: true, Channels: channel.Keys{flowCh}}, channel.Key(0),
		),
	)
})
