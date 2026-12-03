// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package time_test

import (
	"context"
	"fmt"
	"math"
	stdtime "time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/stl/strings"
	stltestutil "github.com/synnaxlabs/arc/stl/testutil"
	"github.com/synnaxlabs/arc/stl/time"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/tz"
	"github.com/synnaxlabs/x/validate"
	"github.com/tetratelabs/wazero"
)

// swept reports whether a day sweep checks day, its nth day. It checks the week on each
// side of a new year, where the week and day of year codes roll over, and every 97th
// day.
func swept(day stdtime.Time, n int) bool {
	newYear := (day.Month() == stdtime.January && day.Day() <= 7) ||
		(day.Month() == stdtime.December && day.Day() >= 25)
	return newYear || n%97 == 0
}

var _ = Describe("Time", func() {
	Describe("NewModule", func() {
		It("Should create a host", func(ctx SpecContext) {
			factory := MustSucceed(
				time.NewHost(
					ctx,
					wazero.NewRuntimeWithConfig(
						ctx,
						wazero.NewRuntimeConfigInterpreter(),
					),
					strings.NewProgramState(),
					discard,
				),
			)
			Expect(factory).ToNot(BeNil())
		})
		It("Should reject a runtime without a strings state", func(ctx SpecContext) {
			rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter())
			Expect(time.NewHost(ctx, rt, nil, discard)).Error().
				To(MatchError(ContainSubstring("strings")))
		})
		It("Should reject a runtime without a reporter", func(ctx SpecContext) {
			rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter())
			Expect(time.NewHost(ctx, rt, strings.NewProgramState(), nil)).Error().
				To(MatchError(ContainSubstring("report")))
		})
		It("Should not create a node for format", func(ctx SpecContext) {
			factory := MustSucceed(time.NewHost(ctx, nil, nil, nil))
			Expect(factory.Create(node.Config{Node: ir.Node{Type: "format"}})).Error().
				To(MatchError(query.ErrNotFound))
		})
	})
	Describe("Format host function", func() {
		var (
			rt          *stltestutil.Runtime
			stringState *strings.ProgramState
			reports     [][2]string
		)
		BeforeEach(func(ctx SpecContext) {
			rt = stltestutil.NewRuntime(ctx)
			DeferCleanup(rt.Close)
			stringState = strings.NewProgramState()
			reports = nil
			MustSucceed(time.NewHost(
				ctx,
				rt.Underlying(),
				stringState,
				func(_ context.Context, message, description string) {
					reports = append(reports, [2]string{message, description})
				},
			))
			rt.Passthrough(ctx, "time")
		})
		call := func(ctx context.Context, ns int64, format, zone uint32) uint32 {
			return stltestutil.AsU32(rt.Call(
				ctx,
				"time",
				"format",
				stltestutil.I64(ns),
				stltestutil.U32(format),
				stltestutil.U32(zone),
			)[0])
		}
		format := func(ctx context.Context, ns int64, layout, zone string) string {
			GinkgoHelper()
			out := call(ctx, ns, stringState.Create(layout), stringState.Create(zone))
			return MustBeOk(stringState.Get(out))
		}
		// Tuesday, January 17, 2012 at 08:32:05.25 UTC, in ISO week 3.
		stamp := stdtime.Date(2012, stdtime.January, 17, 8, 32, 5, 250_000_000, stdtime.UTC).
			UnixNano()

		It(
			"Should warn and return an empty string for an unknown format handle",
			func(ctx SpecContext) {
				Expect(call(ctx, 0, 999, 0)).To(BeZero())
				Expect(reports).To(Equal([][2]string{{
					"Failed to format timestamp",
					"The Arc runtime passed an invalid string handle.",
				}}))
			},
		)
		It(
			"Should warn and return an empty string for an unknown time zone handle",
			func(ctx SpecContext) {
				Expect(call(ctx, 0, 0, 999)).To(BeZero())
				Expect(reports).To(Equal([][2]string{{
					"Failed to format timestamp",
					"The Arc runtime passed an invalid string handle.",
				}}))
			},
		)
		It(
			"Should warn and return an empty string for an invalid zone",
			func(ctx SpecContext) {
				Expect(format(ctx, 0, "", "America/Denvr")).To(BeEmpty())
				Expect(reports).To(Equal([][2]string{{
					"Failed to format timestamp",
					`The time zone "America/Denvr" is invalid.`,
				}}))
			},
		)
		It("Should format valid handles without a warning", func(ctx SpecContext) {
			Expect(format(ctx, 0, "%Y", "")).To(Equal("1970"))
			Expect(MustBeOk(stringState.Get(call(ctx, 0, 0, 0)))).
				To(Equal("1970-01-01T00:00:00Z"))
			Expect(format(ctx, 0, "", "America/Denver")).
				To(Equal("1969-12-31T17:00:00-07:00"))
			Expect(reports).To(BeEmpty())
		})

		DescribeTable("Should match the ISO 8601 vectors",
			func(ctx SpecContext, ns int64, expected string) {
				Expect(format(ctx, ns, "", "")).To(Equal(expected))
			},
			Entry("epoch", int64(0), "1970-01-01T00:00:00Z"),
			Entry("trimmed fraction", int64(1_500_000_000), "1970-01-01T00:00:01.5Z"),
			Entry(
				"full fraction",
				int64(1_000_000_001),
				"1970-01-01T00:00:01.000000001Z",
			),
			Entry(
				"whole second",
				int64(1_000_000_000_000_000_000),
				"2001-09-09T01:46:40Z",
			),
			Entry(
				"before the epoch",
				int64(-1_000_000_000_000_000_000),
				"1938-04-24T22:13:20Z",
			),
			Entry(
				"January 17, 2012 at 08:32:05",
				stdtime.Date(2012, stdtime.January, 17, 8, 32, 5, 0, stdtime.UTC).
					UnixNano(),
				"2012-01-17T08:32:05Z",
			),
			Entry(
				"January 17, 2012 with milliseconds",
				stdtime.Date(2012, stdtime.January, 17, 8, 32, 5, 250_000_000, stdtime.UTC).
					UnixNano(),
				"2012-01-17T08:32:05.25Z",
			),
			Entry(
				"leap day 2024, last nanosecond",
				stdtime.Date(2024, stdtime.February, 29, 23, 59, 59, 999_999_999, stdtime.UTC).
					UnixNano(),
				"2024-02-29T23:59:59.999999999Z",
			),
			Entry(
				"New Year 2000 at midnight",
				stdtime.Date(2000, stdtime.January, 1, 0, 0, 0, 0, stdtime.UTC).
					UnixNano(),
				"2000-01-01T00:00:00Z",
			),
		)

		DescribeTable("Should expand every code",
			func(ctx SpecContext, layout, expected string) {
				Expect(format(ctx, stamp, layout, "")).To(Equal(expected))
			},
			Entry("%Y", "%Y", "2012"),
			Entry("%y", "%y", "12"),
			Entry("%m", "%m", "01"),
			Entry("%d", "%d", "17"),
			Entry("%e", "%e", "17"),
			Entry("%H", "%H", "08"),
			Entry("%I", "%I", "08"),
			Entry("%M", "%M", "32"),
			Entry("%S", "%S", "05"),
			Entry("%j", "%j", "017"),
			Entry("%f", "%f", "250000"),
			Entry("%N", "%N", "250000000"),
			Entry("%u", "%u", "2"),
			Entry("%w", "%w", "2"),
			Entry("%U", "%U", "03"),
			Entry("%W", "%W", "03"),
			Entry("%G", "%G", "2012"),
			Entry("%V", "%V", "03"),
			Entry("%z", "%z", "+0000"),
			Entry("%Z", "%Z", "UTC"),
			Entry("%F", "%F", "2012-01-17"),
			Entry("%T", "%T", "08:32:05"),
			Entry("%%", "%%", "%"),
			Entry("%C", "%C", "20"),
			Entry("%D", "%D", "01/17/12"),
			Entry("%g", "%g", "12"),
			Entry("%n", "%n", "\n"),
			Entry("%R", "%R", "08:32"),
			Entry("%t", "%t", "\t"),
			Entry("%a", "%a", "Tue"),
			Entry("%A", "%A", "Tuesday"),
			Entry("%b", "%b", "Jan"),
			Entry("%h", "%h", "Jan"),
			Entry("%B", "%B", "January"),
			Entry("%p", "%p", "AM"),
			Entry("%c", "%c", "Tue Jan 17 08:32:05 2012"),
			Entry("%x", "%x", "01/17/12"),
			Entry("%X", "%X", "08:32:05"),
			Entry("%r", "%r", "08:32:05 AM"),
			Entry(
				"a Python format",
				"%Y-%m-%d %H:%M:%S.%f",
				"2012-01-17 08:32:05.250000",
			),
			Entry("text around a code", "T+%S s", "T+05 s"),
		)

		DescribeTable("Should match C and Python at the edges",
			func(ctx SpecContext, ns int64, layout, expected string) {
				Expect(format(ctx, ns, layout, "")).To(Equal(expected))
			},
			Entry(
				"Sunday, January 1, 2012 at midnight",
				stdtime.Date(2012, stdtime.January, 1, 0, 0, 0, 0, stdtime.UTC).
					UnixNano(),
				"%u %w %U %W %I %e %j",
				"7 0 01 00 12  1 001",
			),
			Entry(
				"noon and one o'clock on the 12-hour clock",
				stdtime.Date(2012, stdtime.January, 17, 12, 0, 0, 0, stdtime.UTC).
					UnixNano(),
				"%I",
				"12",
			),
			Entry(
				"one o'clock on the 12-hour clock",
				stdtime.Date(2012, stdtime.January, 17, 13, 0, 0, 0, stdtime.UTC).
					UnixNano(),
				"%I",
				"01",
			),
			Entry(
				"ISO week in the previous year",
				stdtime.Date(2021, stdtime.January, 1, 0, 0, 0, 0, stdtime.UTC).
					UnixNano(),
				"%G-%V %Y",
				"2020-53 2021",
			),
			Entry(
				"ISO week in the next year",
				stdtime.Date(2024, stdtime.December, 30, 0, 0, 0, 0, stdtime.UTC).
					UnixNano(),
				"%G-%V %Y",
				"2025-01 2024",
			),
			Entry("epoch", int64(0), "%F %T", "1970-01-01 00:00:00"),
			Entry(
				"before the epoch",
				int64(-1_000_000_000_000_000_000),
				"%F %T",
				"1938-04-24 22:13:20",
			),
			Entry(
				"two-digit ISO year in the previous year",
				stdtime.Date(2021, stdtime.January, 1, 0, 0, 0, 0, stdtime.UTC).
					UnixNano(),
				"%g %y",
				"20 21",
			),
			Entry(
				"two-digit ISO year in the next year",
				stdtime.Date(2024, stdtime.December, 30, 0, 0, 0, 0, stdtime.UTC).
					UnixNano(),
				"%g %y",
				"25 24",
			),
			Entry(
				"midnight on the 12-hour clock, with a one-digit day",
				stdtime.Date(2012, stdtime.January, 1, 0, 0, 0, 0, stdtime.UTC).
					UnixNano(),
				"%p %r %c",
				"AM 12:00:00 AM Sun Jan  1 00:00:00 2012",
			),
			Entry(
				"the last second before noon",
				stdtime.Date(2012, stdtime.January, 17, 11, 59, 59, 0, stdtime.UTC).
					UnixNano(),
				"%p %r",
				"AM 11:59:59 AM",
			),
			Entry(
				"noon",
				stdtime.Date(2012, stdtime.January, 17, 12, 0, 0, 0, stdtime.UTC).
					UnixNano(),
				"%p %r",
				"PM 12:00:00 PM",
			),
			Entry(
				"one o'clock in the afternoon",
				stdtime.Date(2012, stdtime.January, 17, 13, 0, 0, 0, stdtime.UTC).
					UnixNano(),
				"%p %r",
				"PM 01:00:00 PM",
			),
			Entry(
				"a Sunday in December",
				stdtime.Date(2012, stdtime.December, 30, 18, 45, 0, 0, stdtime.UTC).
					UnixNano(),
				"%a %A %b %B %h %p %c",
				"Sun Sunday Dec December Dec PM Sun Dec 30 18:45:00 2012",
			),
		)

		DescribeTable("Should hold at the ends of the range",
			func(ctx SpecContext, ns int64, layout, expected string) {
				Expect(format(ctx, ns, layout, "")).To(Equal(expected))
			},
			Entry(
				"the last nanosecond before the epoch",
				int64(-1),
				"%F %T.%N %j %w %G-%V %C %g",
				"1969-12-31 23:59:59.999999999 365 3 1970-01 19 70",
			),
			Entry(
				"the last nanosecond of the first second",
				int64(999_999_999),
				"%F %T.%N %j %w %G-%V %C %g",
				"1970-01-01 00:00:00.999999999 001 4 1970-01 19 70",
			),
			Entry(
				"the earliest timestamp",
				int64(math.MinInt64),
				"%F %T.%N %j %w %G-%V %C %g",
				"1677-09-21 00:12:43.145224192 264 2 1677-38 16 77",
			),
			Entry(
				"one nanosecond after the earliest timestamp",
				int64(math.MinInt64+1),
				"%F %T.%N",
				"1677-09-21 00:12:43.145224193",
			),
			Entry(
				"the latest timestamp",
				int64(math.MaxInt64),
				"%F %T.%N %j %w %G-%V %C %g",
				"2262-04-11 23:47:16.854775807 101 5 2262-15 22 62",
			),
			Entry(
				"the names at the earliest timestamp",
				int64(math.MinInt64),
				"%c %r %x",
				"Tue Sep 21 00:12:43 1677 12:12:43 AM 09/21/77",
			),
			Entry(
				"the names at the latest timestamp",
				int64(math.MaxInt64),
				"%c %r %x",
				"Fri Apr 11 23:47:16 2262 11:47:16 PM 04/11/62",
			),
		)

		It("Should copy an unknown code through", func(ctx SpecContext) {
			Expect(format(ctx, stamp, "%Q %", "")).To(Equal("%Q %"))
		})

		It("Should match the Go time package on sampled days", func(ctx SpecContext) {
			layout := stringState.Create(
				"%Y-%m-%d %H:%M:%S %e %j %u %w %U %W %G-%V %C %y %g %D %R %F %T " +
					"%a %A %b %B %p %c",
			)
			// The sweep steps through every day an i64 ns timestamp can hold. %U
			// counts the Sundays so far this year and %W the Mondays, which is
			// their definition.
			sundays, mondays, n := 0, 0, 0
			first := stdtime.Date(1678, stdtime.January, 1, 13, 4, 5, 0, stdtime.UTC)
			for day := first; day.Year() < 2262; day = day.AddDate(0, 0, 1) {
				n++
				if day.YearDay() == 1 {
					sundays, mondays = 0, 0
				}
				switch day.Weekday() {
				case stdtime.Sunday:
					sundays++
				case stdtime.Monday:
					mondays++
				case stdtime.Tuesday, stdtime.Wednesday, stdtime.Thursday,
					stdtime.Friday, stdtime.Saturday:
				default:
					Fail("unknown weekday " + day.Weekday().String())
				}
				if !swept(day, n) {
					continue
				}
				isoYear, isoWeek := day.ISOWeek()
				weekday := int(day.Weekday())
				expected := fmt.Sprintf(
					"%s %2d %03d %d %d %02d %02d %04d-%02d %02d %02d %02d %s %s %s %s "+
						"%s %s",
					day.Format("2006-01-02 15:04:05"),
					day.Day(),
					day.YearDay(),
					(weekday+6)%7+1,
					weekday,
					sundays,
					mondays,
					isoYear,
					isoWeek,
					day.Year()/100,
					day.Year()%100,
					isoYear%100,
					day.Format("01/02/06"),
					day.Format("15:04"),
					day.Format("2006-01-02"),
					day.Format("15:04:05"),
					day.Format("Mon Monday Jan January PM"),
					// stdtime.ANSIC is the C standard's %c.
					day.Format(stdtime.ANSIC),
				)
				out := call(ctx, day.UnixNano(), layout, 0)
				Expect(MustBeOk(stringState.Get(out))).
					To(Equal(expected), day.Format(stdtime.RFC3339))
			}
		})

		Describe("Time zones", func() {
			at := func(year int, month stdtime.Month, day, hour, minute, second int) int64 {
				return stdtime.Date(year, month, day, hour, minute, second, 0, stdtime.UTC).
					UnixNano()
			}
			// A Saturday in March before daylight time starts, and a day in July.
			winter := at(2026, stdtime.March, 7, 15, 4, 5)
			summer := at(2026, stdtime.July, 15, 12, 0, 0)

			DescribeTable("Should print local time in a zone",
				func(ctx SpecContext, ns int64, layout, zone, expected string) {
					Expect(format(ctx, ns, layout, zone)).To(Equal(expected))
				},
				Entry("Denver in winter", winter, "%H:%M %Z %z", "America/Denver",
					"08:04 MST -0700"),
				Entry("Denver in summer", summer, "%H:%M %Z %z", "America/Denver",
					"06:00 MDT -0600"),
				Entry("ISO 8601 with an offset", winter+250_000_000, "",
					"America/Denver", "2026-03-07T08:04:05.25-07:00"),
				Entry("Phoenix in summer", summer, "%H:%M %Z %z", "America/Phoenix",
					"05:00 MST -0700"),
				Entry("Edmonton in summer", summer, "%H:%M %Z %z", "America/Edmonton",
					"06:00 MDT -0600"),
				Entry("Toronto in summer", summer, "%H:%M %Z %z", "America/Toronto",
					"08:00 EDT -0400"),
				Entry("Berlin in winter", winter, "%H:%M %Z %z", "Europe/Berlin",
					"16:04 CET +0100"),
				Entry("Berlin in summer", summer, "%H:%M %Z %z", "Europe/Berlin",
					"14:00 CEST +0200"),
				Entry("the UTC zone", winter, "", "UTC", "2026-03-07T15:04:05Z"),
				Entry("no zone", winter, "%Z %z", "", "UTC +0000"),
				Entry("a half-hour offset", winter, "%H:%M %Z %z", "Asia/Kolkata",
					"20:34 IST +0530"),
				Entry("a 45-minute offset", winter, "%H:%M %Z %z", "Asia/Kathmandu",
					"20:49 +0545 +0545"),
				Entry("a lower case name", winter, "%H:%M %Z", "america/denver",
					"08:04 MST"),
				Entry("a short alias", winter, "%H:%M %Z", "US/Mountain", "08:04 MST"),
				Entry("a lower case short alias", summer, "%H:%M %Z", "us/mountain",
					"06:00 MDT"),
				Entry(
					"the last second before the daylight gap",
					at(
						2026,
						stdtime.March,
						8,
						8,
						59,
						59,
					),
					"%H:%M:%S %Z",
					"America/Denver",
					"01:59:59 MST",
				),
				Entry(
					"the first second of daylight time",
					at(
						2026,
						stdtime.March,
						8,
						9,
						0,
						0,
					),
					"%H:%M:%S %Z",
					"America/Denver",
					"03:00:00 MDT",
				),
				Entry(
					"the repeated hour in daylight time",
					at(
						2026,
						stdtime.November,
						1,
						7,
						30,
						0,
					),
					"%H:%M %Z",
					"America/Denver",
					"01:30 MDT",
				),
				Entry(
					"the repeated hour in standard time",
					at(
						2026,
						stdtime.November,
						1,
						8,
						30,
						0,
					),
					"%H:%M %Z",
					"America/Denver",
					"01:30 MST",
				),
				Entry("a date, day, and week that change with the zone",
					at(2026, stdtime.January, 1, 3, 0, 0), "%Y-%m-%d %j %U %a",
					"America/Denver", "2025-12-31 365 52 Wed"),
				Entry("the latest timestamp at UTC+14", int64(math.MaxInt64), "",
					"Etc/GMT-14", "2262-04-12T13:47:16.854775807+14:00"),
				Entry("the earliest timestamp at UTC-12", int64(math.MinInt64), "",
					"Etc/GMT+12", "1677-09-20T12:12:43.145224192-12:00"),
				Entry("a local mean time offset with seconds",
					at(1800, stdtime.January, 1, 0, 0, 0), "%H:%M:%S %Z %z",
					"America/Denver", "17:00:04 LMT -0659"),
				Entry("ISO 8601 with a local mean time offset",
					at(1800, stdtime.January, 1, 0, 0, 0), "", "America/Denver",
					"1799-12-31T17:00:04-06:59"),
				Entry("London on UTC in winter", winter, "", "Europe/London",
					"2026-03-07T15:04:05Z"),
				Entry("London in summer", summer, "", "Europe/London",
					"2026-07-15T13:00:00+01:00"),
			)

			It(
				"Should match the Go time package on sampled days in Denver",
				func(ctx SpecContext) {
					layout := stringState.Create(
						"%Y-%m-%d %H:%M:%S %j %a %b %p %z %Z %c",
					)
					zone := stringState.Create("America/Denver")
					denver := MustSucceed(MustSucceed(tz.Open()).Load("America/Denver"))
					// The sweep samples days across the range an i64 ns timestamp can
					// hold, from local mean time through the daylight rules of today.
					first := stdtime.Date(
						1678,
						stdtime.January,
						1,
						13,
						4,
						5,
						0,
						stdtime.UTC,
					)
					n := 0
					for day := first; day.Year() < 2262; day = day.AddDate(0, 0, 1) {
						n++
						if !swept(day, n) {
							continue
						}
						local := day.In(denver)
						expected := fmt.Sprintf(
							"%s %03d %s %s",
							local.Format("2006-01-02 15:04:05"),
							local.YearDay(),
							local.Format("Mon Jan PM -0700 MST"),
							// stdtime.ANSIC is the C standard's %c.
							local.Format(stdtime.ANSIC),
						)
						out := call(ctx, day.UnixNano(), layout, zone)
						Expect(MustBeOk(stringState.Get(out))).
							To(Equal(expected), day.Format(stdtime.RFC3339))
					}
				},
			)
		})
	})
	Describe("Interval", func() {
		var factory *time.Host
		var s *node.ProgramState
		var changedOutputs []int
		BeforeEach(func(ctx SpecContext) {
			factory = MustSucceed(
				time.NewHost(
					ctx,
					wazero.NewRuntimeWithConfig(
						ctx,
						wazero.NewRuntimeConfigInterpreter(),
					),
					strings.NewProgramState(),
					discard,
				),
			)
			changedOutputs = nil
			g := graph.Graph{
				Nodes: []graph.Node{{Key: "interval_1"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"interval_1": {"type": "interval", "period": int64(telem.Second)},
				},
				Functions: []ir.Function{{
					Key: "interval",
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.U8()},
					},
					Inputs: types.Params{
						{Name: "period", Type: types.I64()},
					},
				}},
			}
			analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
			Expect(diagnostics.Ok()).To(BeTrue())
			s = MustSucceed(node.New(analyzed))
		})
		It("Should create node for interval type", func() {
			cfg := node.Config{
				Node: ir.Node{
					Type: "interval",
					Inputs: types.Params{
						{Name: "period", Type: types.TimeSpan(), Value: telem.Second},
					},
				},
				State: s.Node("interval_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			Expect(n).ToNot(BeNil())
		})
		It(
			"Should create node for qualified time.interval via CompoundFactory",
			func() {
				compound := node.CompoundFactory{factory}
				cfg := node.Config{
					Node: ir.Node{
						Type: "time.interval",
						Inputs: types.Params{
							{
								Name:  "period",
								Type:  types.TimeSpan(),
								Value: telem.Second,
							},
						},
					},
					State: s.Node("interval_1"),
				}
				n := MustSucceed(compound.Create(cfg))
				Expect(n).ToNot(BeNil())
			},
		)
		It(
			"Should create node for the deprecated bare interval via CompoundFactory",
			func() {
				compound := node.CompoundFactory{factory}
				cfg := node.Config{
					Node: ir.Node{
						Type: "interval",
						Inputs: types.Params{
							{
								Name:  "period",
								Type:  types.TimeSpan(),
								Value: telem.Second,
							},
						},
					},
					State: s.Node("interval_1"),
				}
				n := MustSucceed(compound.Create(cfg))
				Expect(n).ToNot(BeNil())
			},
		)
		It("Should return NotFound for unknown type", func() {
			cfg := node.Config{
				Node:  ir.Node{Type: "unknown"},
				State: s.Node("interval_1"),
			}
			Expect(factory.Create(cfg)).Error().To(MatchError(query.ErrNotFound))
		})
		It(
			"Should error at construction when the period input value is invalid",
			func() {
				cfg := node.Config{
					Node: ir.Node{
						Type: "interval",
						Inputs: types.Params{
							{
								Name:  "period",
								Type:  types.String(),
								Value: "not-a-timespan",
							},
						},
					},
					State: s.Node("interval_1"),
				}
				Expect(factory.Create(cfg)).Error().To(BeAValidationPathError())
			},
		)
		It(
			"Should error at construction when the period has no value",
			func() {
				cfg := node.Config{
					Node: ir.Node{
						Type: "interval",
						Inputs: types.Params{
							{Name: "period", Type: types.TimeSpan()},
						},
					},
					State: s.Node("interval_1"),
				}
				Expect(factory.Create(cfg)).Error().To(BeAValidationPathError())
			},
		)
		It(
			"Should error at construction when the period is zero",
			func() {
				cfg := node.Config{
					Node: ir.Node{
						Type: "interval",
						Inputs: types.Params{
							{
								Name:  "period",
								Type:  types.TimeSpan(),
								Value: telem.TimeSpan(0),
							},
						},
					},
					State: s.Node("interval_1"),
				}
				Expect(factory.Create(cfg)).Error().To(SatisfyAll(
					BeAValidationPathError(),
					MatchError(ContainSubstring("period: must be positive, not 0s")),
				))
			},
		)
		It(
			"Should error at construction when the period is negative",
			func() {
				cfg := node.Config{
					Node: ir.Node{
						Type: "interval",
						Inputs: types.Params{
							{
								Name:  "period",
								Type:  types.TimeSpan(),
								Value: -telem.Second,
							},
						},
					},
					State: s.Node("interval_1"),
				}
				Expect(factory.Create(cfg)).Error().To(SatisfyAll(
					BeAValidationPathError(),
					MatchError(ContainSubstring("period: must be positive, not - 1s")),
				))
			},
		)
		It("Should allow a computed period at construction", func() {
			cfg := node.Config{
				Node: ir.Node{
					Type: "interval",
					Inputs: types.Params{{
						Name:  "period",
						Type:  types.VarRef(types.TimeSpan(), "p"),
						Value: int64(0),
					}},
				},
				State: s.Node("interval_1"),
			}
			Expect(MustSucceed(factory.Create(cfg))).ToNot(BeNil())
		})
		It(
			"Should allow a zero var-bound period at construction",
			func() {
				cfg := node.Config{
					Node: ir.Node{
						Type: "interval",
						Inputs: types.Params{
							{
								Name:  "period",
								Type:  types.VarRef(types.TimeSpan(), "p"),
								Value: telem.TimeSpan(0),
							},
						},
					},
					State: s.Node("interval_1"),
				}
				n := MustSucceed(factory.Create(cfg))
				Expect(n).ToNot(BeNil())
			},
		)
		It("Should fire immediately on first tick", func(ctx SpecContext) {
			cfg := node.Config{
				Node: ir.Node{
					Type: "interval",
					Inputs: types.Params{
						{Name: "period", Type: types.TimeSpan(), Value: telem.Second},
					},
				},
				State: s.Node("interval_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			intervalNode := s.Node("interval_1")
			*intervalNode.Output(0) = telem.NewSeriesV[uint8]()
			*intervalNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

			n.Next(node.Context{
				Context: ctx,
				Elapsed: 0,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})

			Expect(changedOutputs).To(HaveLen(1))
			Expect(changedOutputs[0]).To(Equal(0))
		})
		It("Should not fire before period elapses", func(ctx SpecContext) {
			cfg := node.Config{
				Node: ir.Node{
					Type: "interval",
					Inputs: types.Params{
						{Name: "period", Type: types.TimeSpan(), Value: telem.Second},
					},
				},
				State: s.Node("interval_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			intervalNode := s.Node("interval_1")
			*intervalNode.Output(0) = telem.NewSeriesV[uint8]()
			*intervalNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

			// First tick at 0 - fires
			n.Next(node.Context{
				Context: ctx,
				Elapsed: 0,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(HaveLen(1))

			// Second tick 1ns before the period - should not fire
			changedOutputs = nil
			n.Next(node.Context{
				Context: ctx,
				Elapsed: telem.Second - telem.Nanosecond,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(BeEmpty())
		})
		It("Should fire after period elapses", func(ctx SpecContext) {
			cfg := node.Config{
				Node: ir.Node{
					Type: "interval",
					Inputs: types.Params{
						{Name: "period", Type: types.TimeSpan(), Value: telem.Second},
					},
				},
				State: s.Node("interval_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			intervalNode := s.Node("interval_1")
			*intervalNode.Output(0) = telem.NewSeriesV[uint8]()
			*intervalNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

			// First tick at 0 - fires
			n.Next(node.Context{
				Context: ctx,
				Elapsed: 0,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(HaveLen(1))

			// Second tick at 1s - should fire
			changedOutputs = nil
			n.Next(node.Context{
				Context: ctx,
				Elapsed: telem.Second,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(HaveLen(1))
		})
		It("Should stamp the output time from the cycle", func(ctx SpecContext) {
			cfg := node.Config{
				Node: ir.Node{
					Type: "interval",
					Inputs: types.Params{
						{Name: "period", Type: types.TimeSpan(), Value: telem.Second},
					},
				},
				State: s.Node("interval_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			intervalNode := s.Node("interval_1")
			*intervalNode.Output(0) = telem.NewSeriesV[uint8]()
			*intervalNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

			now := telem.SecondTS * 90
			n.Next(node.Context{
				Context:         ctx,
				Now:             now,
				Elapsed:         5 * telem.Second,
				Reason:          node.ReasonTimerTick,
				MarkChanged:     func(int) {},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})

			outputTime := intervalNode.OutputTime(0)
			Expect(outputTime.Len()).To(Equal(int64(1)))
			Expect(outputTime.ValueAt[telem.TimeStamp](0)).To(Equal(now))
		})
		It(
			"Should not fire on channel input even when period elapsed",
			func(ctx SpecContext) {
				cfg := node.Config{
					Node: ir.Node{
						Type: "interval",
						Inputs: types.Params{
							{
								Name:  "period",
								Type:  types.TimeSpan(),
								Value: telem.Second,
							},
						},
					},
					State: s.Node("interval_1"),
				}
				n := MustSucceed(factory.Create(cfg))
				intervalNode := s.Node("interval_1")
				*intervalNode.Output(0) = telem.NewSeriesV[uint8]()
				*intervalNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

				n.Next(node.Context{
					Context: ctx,
					Elapsed: 2 * telem.Second,
					Reason:  node.ReasonChannelInput,
					MarkChanged: func(i int) {
						changedOutputs = append(changedOutputs, i)
					},
					MarkSelfChanged: func() {},
					SetDeadline:     func(_ telem.TimeSpan) {},
				})
				Expect(changedOutputs).To(BeEmpty())
			},
		)
		It(
			"Should fire immediately after Reset even if period has not elapsed",
			func(ctx SpecContext) {
				cfg := node.Config{
					Node: ir.Node{
						Type: "interval",
						Inputs: types.Params{
							{
								Name:  "period",
								Type:  types.TimeSpan(),
								Value: telem.Second,
							},
						},
					},
					State: s.Node("interval_1"),
				}
				n := MustSucceed(factory.Create(cfg))
				intervalNode := s.Node("interval_1")
				*intervalNode.Output(0) = telem.NewSeriesV[uint8]()
				*intervalNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

				// First tick at 0 - fires (initial fire)
				n.Next(node.Context{
					Context: ctx,
					Elapsed: 0,
					Reason:  node.ReasonTimerTick,
					MarkChanged: func(i int) {
						changedOutputs = append(changedOutputs, i)
					},
					MarkSelfChanged: func() {},
					SetDeadline:     func(_ telem.TimeSpan) {},
				})
				Expect(changedOutputs).To(HaveLen(1))

				// Second tick at 1s - fires
				changedOutputs = nil
				n.Next(node.Context{
					Context: ctx,
					Elapsed: telem.Second,
					Reason:  node.ReasonTimerTick,
					MarkChanged: func(i int) {
						changedOutputs = append(changedOutputs, i)
					},
					MarkSelfChanged: func() {},
					SetDeadline:     func(_ telem.TimeSpan) {},
				})
				Expect(changedOutputs).To(HaveLen(1))

				// Reset the interval (simulates stage re-entry)
				n.Reset(node.Context{})

				// Third tick at 1.5s - should fire because Reset clears started
				changedOutputs = nil
				n.Next(node.Context{
					Context: ctx,
					Elapsed: telem.TimeSpan(1500) * telem.Millisecond,
					Reason:  node.ReasonTimerTick,
					MarkChanged: func(i int) {
						changedOutputs = append(changedOutputs, i)
					},
					MarkSelfChanged: func() {},
					SetDeadline:     func(_ telem.TimeSpan) {},
				})
				Expect(changedOutputs).To(HaveLen(1))
			},
		)
	})
	Describe("Wait", func() {
		var factory *time.Host
		var s *node.ProgramState
		var changedOutputs []int
		BeforeEach(func(ctx SpecContext) {
			factory = MustSucceed(
				time.NewHost(
					ctx,
					wazero.NewRuntimeWithConfig(
						ctx,
						wazero.NewRuntimeConfigInterpreter(),
					),
					strings.NewProgramState(),
					discard,
				),
			)
			changedOutputs = nil
			g := graph.Graph{
				Nodes: []graph.Node{{Key: "wait_1"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"wait_1": {"type": "wait", "duration": int64(telem.Second)},
				},
				Functions: []ir.Function{{
					Key: "wait",
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.U8()},
					},
					Inputs: types.Params{
						{Name: "duration", Type: types.I64()},
					},
				}},
			}
			analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
			Expect(diagnostics.Ok()).To(BeTrue())
			s = MustSucceed(node.New(analyzed))
		})
		It("Should create node for wait type", func() {
			cfg := node.Config{
				Node: ir.Node{
					Type: "wait",
					Inputs: types.Params{
						{Name: "duration", Type: types.TimeSpan(), Value: telem.Second},
					},
				},
				State: s.Node("wait_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			Expect(n).ToNot(BeNil())
		})
		It(
			"Should create node for qualified time.wait via CompoundFactory",
			func() {
				compound := node.CompoundFactory{factory}
				cfg := node.Config{
					Node: ir.Node{
						Type: "time.wait",
						Inputs: types.Params{
							{
								Name:  "duration",
								Type:  types.TimeSpan(),
								Value: telem.Second,
							},
						},
					},
					State: s.Node("wait_1"),
				}
				n := MustSucceed(compound.Create(cfg))
				Expect(n).ToNot(BeNil())
			},
		)
		It(
			"Should error at construction when the duration input value is invalid",
			func() {
				cfg := node.Config{
					Node: ir.Node{
						Type: "wait",
						Inputs: types.Params{
							{
								Name:  "duration",
								Type:  types.String(),
								Value: "not-a-timespan",
							},
						},
					},
					State: s.Node("wait_1"),
				}
				Expect(factory.Create(cfg)).Error().To(BeAValidationPathError())
			},
		)
		It(
			"Should error at construction when the duration is zero",
			func() {
				cfg := node.Config{
					Node: ir.Node{
						Type: "wait",
						Inputs: types.Params{
							{
								Name:  "duration",
								Type:  types.TimeSpan(),
								Value: telem.TimeSpan(0),
							},
						},
					},
					State: s.Node("wait_1"),
				}
				Expect(factory.Create(cfg)).Error().To(SatisfyAll(
					BeAValidationPathError(),
					MatchError(ContainSubstring("duration: must be positive, not 0s")),
				))
			},
		)
		It("Should not fire before duration elapses", func(ctx SpecContext) {
			cfg := node.Config{
				Node: ir.Node{
					Type: "wait",
					Inputs: types.Params{
						{Name: "duration", Type: types.TimeSpan(), Value: telem.Second},
					},
				},
				State: s.Node("wait_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			waitNode := s.Node("wait_1")
			*waitNode.Output(0) = telem.NewSeriesV[uint8]()
			*waitNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

			// First tick at 0 to set start time
			n.Next(node.Context{
				Context: ctx,
				Elapsed: 0,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			// Tick 1ns before the duration - should not fire
			n.Next(node.Context{
				Context: ctx,
				Elapsed: telem.Second - telem.Nanosecond,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(BeEmpty())
		})
		It("Should fire once after duration elapses", func(ctx SpecContext) {
			cfg := node.Config{
				Node: ir.Node{
					Type: "wait",
					Inputs: types.Params{
						{Name: "duration", Type: types.TimeSpan(), Value: telem.Second},
					},
				},
				State: s.Node("wait_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			waitNode := s.Node("wait_1")
			*waitNode.Output(0) = telem.NewSeriesV[uint8]()
			*waitNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

			// First tick at 0 to set start time
			n.Next(node.Context{
				Context: ctx,
				Elapsed: 0,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(BeEmpty())

			// Tick at 1s - should fire
			n.Next(node.Context{
				Context: ctx,
				Elapsed: telem.Second,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(HaveLen(1))
			Expect(changedOutputs[0]).To(Equal(0))
		})
		It("Should stamp the output time from the cycle", func(ctx SpecContext) {
			cfg := node.Config{
				Node: ir.Node{
					Type: "wait",
					Inputs: types.Params{
						{Name: "duration", Type: types.TimeSpan(), Value: telem.Second},
					},
				},
				State: s.Node("wait_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			waitNode := s.Node("wait_1")
			*waitNode.Output(0) = telem.NewSeriesV[uint8]()
			*waitNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

			n.Next(node.Context{
				Context:         ctx,
				Now:             telem.SecondTS * 10,
				Elapsed:         2 * telem.Second,
				Reason:          node.ReasonTimerTick,
				MarkChanged:     func(int) {},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			now := telem.SecondTS * 11
			n.Next(node.Context{
				Context:         ctx,
				Now:             now,
				Elapsed:         3 * telem.Second,
				Reason:          node.ReasonTimerTick,
				MarkChanged:     func(int) {},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})

			outputTime := waitNode.OutputTime(0)
			Expect(outputTime.Len()).To(Equal(int64(1)))
			Expect(outputTime.ValueAt[telem.TimeStamp](0)).To(Equal(now))
		})
		It("Should only fire once", func(ctx SpecContext) {
			cfg := node.Config{
				Node: ir.Node{
					Type: "wait",
					Inputs: types.Params{
						{Name: "duration", Type: types.TimeSpan(), Value: telem.Second},
					},
				},
				State: s.Node("wait_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			waitNode := s.Node("wait_1")
			*waitNode.Output(0) = telem.NewSeriesV[uint8]()
			*waitNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

			// First tick at 0 to set start time
			n.Next(node.Context{
				Context: ctx,
				Elapsed: 0,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})

			// Tick at 1s - fires
			n.Next(node.Context{
				Context: ctx,
				Elapsed: telem.Second,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(HaveLen(1))

			// Tick at 2s - should not fire again
			changedOutputs = nil
			n.Next(node.Context{
				Context: ctx,
				Elapsed: 2 * telem.Second,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(BeEmpty())
		})
		It("Should be resettable", func(ctx SpecContext) {
			cfg := node.Config{
				Node: ir.Node{
					Type: "wait",
					Inputs: types.Params{
						{Name: "duration", Type: types.TimeSpan(), Value: telem.Second},
					},
				},
				State: s.Node("wait_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			waitNode := s.Node("wait_1")
			*waitNode.Output(0) = telem.NewSeriesV[uint8]()
			*waitNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

			// First tick at 0
			n.Next(node.Context{
				Context: ctx,
				Elapsed: 0,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})

			// Tick at 1s - fires
			n.Next(node.Context{
				Context: ctx,
				Elapsed: telem.Second,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(HaveLen(1))

			// Reset - all nodes now implement Reset() directly
			n.Reset(node.Context{})

			// Tick at 1.5s - should not fire (reset at 1s, duration is 1s)
			changedOutputs = nil
			n.Next(node.Context{
				Context: ctx,
				Elapsed: 1500 * telem.Millisecond,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(BeEmpty())

			// Tick at 2.5s - should fire (start was reset at ~1.5s tick, 1s elapsed)
			n.Next(node.Context{
				Context: ctx,
				Elapsed: 2500 * telem.Millisecond,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(HaveLen(1))
		})
		It(
			"Should start timing from channel input that activates the stage",
			func(ctx SpecContext) {
				cfg := node.Config{
					Node: ir.Node{
						Type: "wait",
						Inputs: types.Params{
							{
								Name:  "duration",
								Type:  types.TimeSpan(),
								Value: telem.Second,
							},
						},
					},
					State: s.Node("wait_1"),
				}
				n := MustSucceed(factory.Create(cfg))
				waitNode := s.Node("wait_1")
				*waitNode.Output(0) = telem.NewSeriesV[uint8]()
				*waitNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

				// Simulate stage activation via channel input at elapsed=5s.
				// The wait should record this as its start time even though it
				// does not fire on channel inputs.
				n.Next(node.Context{
					Context: ctx,
					Elapsed: 5 * telem.Second,
					Reason:  node.ReasonChannelInput,
					MarkChanged: func(i int) {
						changedOutputs = append(changedOutputs, i)
					},
					MarkSelfChanged: func() {},
					SetDeadline:     func(_ telem.TimeSpan) {},
				})
				Expect(changedOutputs).To(BeEmpty())

				// First timer tick at elapsed=6s (1s after stage activation).
				// The wait duration is 1s, so it should fire here.
				n.Next(node.Context{
					Context: ctx,
					Elapsed: 6 * telem.Second,
					Reason:  node.ReasonTimerTick,
					MarkChanged: func(i int) {
						changedOutputs = append(changedOutputs, i)
					},
					MarkSelfChanged: func() {},
					SetDeadline:     func(_ telem.TimeSpan) {},
				})
				Expect(changedOutputs).To(HaveLen(1))
			},
		)
		It("Should start timing from channel input after reset", func(ctx SpecContext) {
			cfg := node.Config{
				Node: ir.Node{
					Type: "wait",
					Inputs: types.Params{
						{Name: "duration", Type: types.TimeSpan(), Value: telem.Second},
					},
				},
				State: s.Node("wait_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			waitNode := s.Node("wait_1")
			*waitNode.Output(0) = telem.NewSeriesV[uint8]()
			*waitNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

			// Fire once normally
			n.Next(node.Context{
				Context: ctx,
				Elapsed: 0,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			n.Next(node.Context{
				Context: ctx,
				Elapsed: telem.Second,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(HaveLen(1))

			// Reset simulates re-entering a stage
			n.Reset(node.Context{})
			changedOutputs = nil

			// Channel input at elapsed=2s sets the new start time
			n.Next(node.Context{
				Context: ctx,
				Elapsed: 2 * telem.Second,
				Reason:  node.ReasonChannelInput,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(BeEmpty())

			// Timer tick at elapsed=3s (1s after channel input). Should fire.
			n.Next(node.Context{
				Context: ctx,
				Elapsed: 3 * telem.Second,
				Reason:  node.ReasonTimerTick,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(HaveLen(1))
		})
		It(
			"Should call MarkSelfChanged when active but not yet fired",
			func(ctx SpecContext) {
				cfg := node.Config{
					Node: ir.Node{
						Type: "wait",
						Inputs: types.Params{
							{
								Name:  "duration",
								Type:  types.TimeSpan(),
								Value: telem.Second,
							},
						},
					},
					State: s.Node("wait_1"),
				}
				n := MustSucceed(factory.Create(cfg))
				waitNode := s.Node("wait_1")
				*waitNode.Output(0) = telem.NewSeriesV[uint8]()
				*waitNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

				selfChangedCalls := 0
				// First tick at 0: starts timer, should call MarkSelfChanged
				n.Next(node.Context{
					Context: ctx,
					Elapsed: 0,
					Reason:  node.ReasonTimerTick,
					MarkChanged: func(i int) {
						changedOutputs = append(changedOutputs, i)
					},
					MarkSelfChanged: func() {
						selfChangedCalls++
					},
					SetDeadline: func(_ telem.TimeSpan) {},
				})
				Expect(changedOutputs).To(BeEmpty())
				Expect(selfChangedCalls).To(Equal(1))

				// Tick at 500ms: still timing, should call MarkSelfChanged again
				selfChangedCalls = 0
				n.Next(node.Context{
					Context: ctx,
					Elapsed: 500 * telem.Millisecond,
					Reason:  node.ReasonTimerTick,
					MarkChanged: func(i int) {
						changedOutputs = append(changedOutputs, i)
					},
					MarkSelfChanged: func() {
						selfChangedCalls++
					},
					SetDeadline: func(_ telem.TimeSpan) {},
				})
				Expect(changedOutputs).To(BeEmpty())
				Expect(selfChangedCalls).To(Equal(1))

				// Tick at 1s: fires, should NOT call MarkSelfChanged
				selfChangedCalls = 0
				n.Next(node.Context{
					Context: ctx,
					Elapsed: telem.Second,
					Reason:  node.ReasonTimerTick,
					MarkChanged: func(i int) {
						changedOutputs = append(changedOutputs, i)
					},
					MarkSelfChanged: func() {
						selfChangedCalls++
					},
					SetDeadline: func(_ telem.TimeSpan) {},
				})
				Expect(changedOutputs).To(HaveLen(1))
				Expect(selfChangedCalls).To(Equal(0))
			},
		)
		It(
			"Should call MarkSelfChanged on channel input to survive non-tick cycles",
			func(ctx SpecContext) {
				cfg := node.Config{
					Node: ir.Node{
						Type: "wait",
						Inputs: types.Params{
							{
								Name:  "duration",
								Type:  types.TimeSpan(),
								Value: telem.Second,
							},
						},
					},
					State: s.Node("wait_1"),
				}
				n := MustSucceed(factory.Create(cfg))
				waitNode := s.Node("wait_1")
				*waitNode.Output(0) = telem.NewSeriesV[uint8]()
				*waitNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

				selfChangedCalls := 0
				// First tick at 0: starts timer
				n.Next(node.Context{
					Context: ctx,
					Elapsed: 0,
					Reason:  node.ReasonTimerTick,
					MarkChanged: func(i int) {
						changedOutputs = append(changedOutputs, i)
					},
					MarkSelfChanged: func() {
						selfChangedCalls++
					},
					SetDeadline: func(_ telem.TimeSpan) {},
				})
				Expect(selfChangedCalls).To(Equal(1))

				// Channel input at 200ms: should call MarkSelfChanged to stay alive
				selfChangedCalls = 0
				n.Next(node.Context{
					Context: ctx,
					Elapsed: 200 * telem.Millisecond,
					Reason:  node.ReasonChannelInput,
					MarkChanged: func(i int) {
						changedOutputs = append(changedOutputs, i)
					},
					MarkSelfChanged: func() {
						selfChangedCalls++
					},
					SetDeadline: func(_ telem.TimeSpan) {},
				})
				Expect(selfChangedCalls).To(Equal(1))
				Expect(changedOutputs).To(BeEmpty())

				// Timer tick at 1s: should fire normally (wasn't starved by channel
				// input)
				selfChangedCalls = 0
				n.Next(node.Context{
					Context: ctx,
					Elapsed: telem.Second,
					Reason:  node.ReasonTimerTick,
					MarkChanged: func(i int) {
						changedOutputs = append(changedOutputs, i)
					},
					MarkSelfChanged: func() {
						selfChangedCalls++
					},
					SetDeadline: func(_ telem.TimeSpan) {},
				})
				Expect(selfChangedCalls).To(Equal(0))
				Expect(changedOutputs).To(HaveLen(1))
			},
		)
		It(
			"Should not fire on channel input even when duration elapsed",
			func(ctx SpecContext) {
				cfg := node.Config{
					Node: ir.Node{
						Type: "wait",
						Inputs: types.Params{
							{
								Name:  "duration",
								Type:  types.TimeSpan(),
								Value: telem.Second,
							},
						},
					},
					State: s.Node("wait_1"),
				}
				n := MustSucceed(factory.Create(cfg))
				waitNode := s.Node("wait_1")
				*waitNode.Output(0) = telem.NewSeriesV[uint8]()
				*waitNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

				// First tick at 0 to set start time
				n.Next(node.Context{
					Context: ctx,
					Elapsed: 0,
					Reason:  node.ReasonTimerTick,
					MarkChanged: func(i int) {
						changedOutputs = append(changedOutputs, i)
					},
					MarkSelfChanged: func() {},
					SetDeadline:     func(_ telem.TimeSpan) {},
				})
				Expect(changedOutputs).To(BeEmpty())

				n.Next(node.Context{
					Context: ctx,
					Elapsed: 2 * telem.Second,
					Reason:  node.ReasonChannelInput,
					MarkChanged: func(i int) {
						changedOutputs = append(changedOutputs, i)
					},
					MarkSelfChanged: func() {},
					SetDeadline:     func(_ telem.TimeSpan) {},
				})
				Expect(changedOutputs).To(BeEmpty())
			},
		)
	})
	Describe("Non-positive live span guard", func() {
		var factory *time.Host
		newState := func(
			ctx context.Context,
			nodeKey, typ, param string,
			span int64,
		) *node.ProgramState {
			GinkgoHelper()
			g := graph.Graph{
				Nodes: []graph.Node{{Key: nodeKey}},
				Inputs: map[string]msgpack.EncodedJSON{
					nodeKey: {"type": typ, param: span},
				},
				Functions: []ir.Function{{
					Key: typ,
					Outputs: types.Params{
						{Name: ir.DefaultOutputParam, Type: types.U8()},
					},
					Inputs: types.Params{
						{Name: param, Type: types.I64()},
					},
				}},
			}
			analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
			Expect(diagnostics.Ok()).To(BeTrue())
			return MustSucceed(node.New(analyzed))
		}
		newNode := func(
			s *node.ProgramState,
			nodeKey, typ, param string,
		) node.Node {
			GinkgoHelper()
			cfg := node.Config{
				Node: ir.Node{
					Type: typ,
					Inputs: types.Params{{
						Name:  param,
						Type:  types.VarRef(types.TimeSpan(), "p"),
						Value: telem.TimeSpan(0),
					}},
				},
				State: s.Node(nodeKey),
			}
			n := MustSucceed(factory.Create(cfg))
			ns := s.Node(nodeKey)
			*ns.Output(0) = telem.NewSeriesV[uint8]()
			*ns.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()
			return n
		}
		var (
			reported  []error
			deadlines []telem.TimeSpan
			changed   []int
		)
		tick := func(ctx context.Context, n node.Node, elapsed telem.TimeSpan) {
			n.Next(node.Context{
				Context:         ctx,
				Elapsed:         elapsed,
				Reason:          node.ReasonTimerTick,
				MarkChanged:     func(i int) { changed = append(changed, i) },
				MarkSelfChanged: func() {},
				SetDeadline: func(d telem.TimeSpan) {
					deadlines = append(deadlines, d)
				},
				ReportError: func(err error) { reported = append(reported, err) },
			})
		}
		BeforeEach(func(ctx SpecContext) {
			factory = MustSucceed(time.NewHost(ctx, nil, nil, nil))
			reported, deadlines, changed = nil, nil, nil
		})
		It("Should park an interval and report the error once", func(ctx SpecContext) {
			s := newState(ctx, "interval_1", "interval", "period", 0)
			n := newNode(s, "interval_1", "interval", "period")
			tick(ctx, n, 0)
			tick(ctx, n, telem.Second)
			Expect(changed).To(BeEmpty())
			Expect(deadlines).To(BeEmpty())
			Expect(reported).To(HaveLen(1))
			Expect(reported[0]).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"The interval period must be positive, not 0s",
				)),
			))
		})
		It(
			"Should report an interval error again after a reset",
			func(ctx SpecContext) {
				s := newState(ctx, "interval_1", "interval", "period", 0)
				n := newNode(s, "interval_1", "interval", "period")
				tick(ctx, n, 0)
				n.Reset(node.Context{})
				tick(ctx, n, telem.Second)
				Expect(reported).To(HaveLen(2))
			},
		)
		It("Should park a wait and report the error once", func(ctx SpecContext) {
			s := newState(ctx, "wait_1", "wait", "duration", 0)
			n := newNode(s, "wait_1", "wait", "duration")
			tick(ctx, n, 0)
			tick(ctx, n, telem.Second)
			Expect(changed).To(BeEmpty())
			Expect(deadlines).To(BeEmpty())
			Expect(reported).To(HaveLen(1))
			Expect(reported[0]).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"The wait duration must be positive, not 0s",
				)),
			))
		})
		It("Should park a wait with a negative duration", func(ctx SpecContext) {
			s := newState(ctx, "wait_1", "wait", "duration", int64(-telem.Second))
			n := newNode(s, "wait_1", "wait", "duration")
			tick(ctx, n, 0)
			Expect(changed).To(BeEmpty())
			Expect(deadlines).To(BeEmpty())
			Expect(reported).To(HaveLen(1))
		})
	})
	Describe("Symbols", func() {
		var root *symbol.Symbol
		BeforeEach(func() { root = symbol.NewRoot(nil, time.NewSymbols()) })
		bare := func(ctx context.Context, name string) *symbol.Symbol {
			GinkgoHelper()
			return MustSucceed(root.Resolve(ctx, name, symbol.IncludeInternal))
		}
		timeM := func(ctx context.Context, member string) *symbol.Symbol {
			GinkgoHelper()
			mod := MustSucceed(root.Resolve(ctx, "time", symbol.IncludeInternal))
			return MustSucceed(mod.Resolve(ctx, member, symbol.IncludeInternal))
		}
		It("Should expose interval bare symbol", func(ctx SpecContext) {
			Expect(bare(ctx, "interval").Name).To(Equal("interval"))
		})
		It("Should expose wait bare symbol", func(ctx SpecContext) {
			Expect(bare(ctx, "wait").Name).To(Equal("wait"))
		})
		It("Should expose time.now (not deprecated)", func(ctx SpecContext) {
			sym := timeM(ctx, "now")
			Expect(sym.Name).To(Equal("now"))
			Expect(sym.Deprecated).To(BeNil())
		})
		It("Should expose bare now as deprecated", func(ctx SpecContext) {
			sym := bare(ctx, "now")
			Expect(sym.Name).To(Equal("now"))
			Expect(sym.Deprecated).ToNot(BeNil())
			Expect(sym.Deprecated.QualifiedName()).To(Equal("time.now"))
		})
		It("Should name period as the input of interval that takes a rate", func(
			ctx SpecContext,
		) {
			Expect(timeM(ctx, "interval").ReciprocalInput).To(Equal("period"))
			Expect(bare(ctx, "interval").ReciprocalInput).To(Equal("period"))
		})
		It("Should name no input of wait that takes a rate", func(ctx SpecContext) {
			Expect(timeM(ctx, "wait").ReciprocalInput).To(BeEmpty())
			Expect(bare(ctx, "wait").ReciprocalInput).To(BeEmpty())
		})
		It("Should mark bare interval as deprecated", func(ctx SpecContext) {
			sym := bare(ctx, "interval")
			Expect(sym.Deprecated).ToNot(BeNil())
			Expect(sym.Deprecated.QualifiedName()).To(Equal("time.interval"))
		})
		It("Should mark bare wait as deprecated", func(ctx SpecContext) {
			sym := bare(ctx, "wait")
			Expect(sym.Deprecated).ToNot(BeNil())
			Expect(sym.Deprecated.QualifiedName()).To(Equal("time.wait"))
		})
		It("Should expose time.format as a WASM-only function", func(ctx SpecContext) {
			sym := timeM(ctx, "format")
			Expect(sym.Name).To(Equal("format"))
			Expect(sym.Exec).To(Equal(symbol.ExecWASM))
			Expect(sym.Trigger).To(Equal(symbol.TriggerOnly))
			Expect(sym.Deprecated).To(BeNil())
			Expect(sym.Type.Inputs).To(Equal(types.Params{
				{Name: ir.DefaultInputParam, Type: types.TimeStamp()},
				{Name: "format", Type: types.String(), Value: ""},
				{Name: "tz", Type: types.String(), Value: ""},
			}))
			Expect(sym.Type.Outputs).To(Equal(types.Params{
				{Name: ir.DefaultOutputParam, Type: types.String()},
			}))
		})
		It("Should not expose a bare format symbol", func(ctx SpecContext) {
			Expect(root.Resolve(ctx, "format", symbol.IncludeInternal)).Error().
				To(MatchError(ContainSubstring("undefined symbol: format")))
		})
	})
	Describe("Deadline Reporting", func() {
		Describe("Interval", func() {
			const period = telem.Second
			var (
				n        node.Node
				deadline telem.TimeSpan
				fired    int
			)
			create := func(ctx context.Context, span telem.TimeSpan) {
				GinkgoHelper()
				factory := MustSucceed(time.NewHost(ctx, nil, nil, nil))
				g := graph.Graph{
					Nodes: []graph.Node{{Key: "interval_1"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"interval_1": {
							"type":   "interval",
							"period": int64(span),
						},
					},
					Functions: []ir.Function{{
						Key: "interval",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.U8()},
						},
						Inputs: types.Params{
							{Name: "period", Type: types.I64()},
						},
					}},
				}
				analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
				Expect(diagnostics.Ok()).To(BeTrue())
				s := MustSucceed(node.New(analyzed))
				n = MustSucceed(factory.Create(node.Config{
					Node: ir.Node{
						Type: "interval",
						Inputs: types.Params{
							{Name: "period", Type: types.TimeSpan(), Value: span},
						},
					},
					State: s.Node("interval_1"),
				}))
				intervalNode := s.Node("interval_1")
				*intervalNode.Output(0) = telem.NewSeriesV[uint8]()
				*intervalNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()
				deadline, fired = 0, 0
			}
			BeforeEach(func(ctx SpecContext) { create(ctx, period) })
			tick := func(ctx context.Context, elapsed telem.TimeSpan) {
				n.Next(node.Context{
					Context:         ctx,
					Elapsed:         elapsed,
					Reason:          node.ReasonTimerTick,
					MarkChanged:     func(int) { fired++ },
					MarkSelfChanged: func() {},
					SetDeadline:     func(d telem.TimeSpan) { deadline = d },
				})
			}
			It("Should set deadline to lastFired + period", func(ctx SpecContext) {
				tick(ctx, 0)
				Expect(deadline).To(Equal(period))
			})
			It("Should count the next fire from the schedule", func(ctx SpecContext) {
				late := 500 * telem.Microsecond
				tick(ctx, 0)
				tick(ctx, period+late)
				Expect(fired).To(Equal(2))
				Expect(deadline).To(Equal(2 * period))
				tick(ctx, 2*period+late)
				Expect(fired).To(Equal(3))
				Expect(deadline).To(Equal(3 * period))
			})
			It("Should skip the missed fires after a pause", func(ctx SpecContext) {
				tick(ctx, 0)
				tick(ctx, 3500*telem.Millisecond)
				Expect(fired).To(Equal(2))
				Expect(deadline).To(Equal(4 * period))
				tick(ctx, 4*period-telem.Nanosecond)
				Expect(fired).To(Equal(2))
				tick(ctx, 4*period)
				Expect(fired).To(Equal(3))
			})
			It(
				"Should skip the missed fire exactly one period behind",
				func(ctx SpecContext) {
					tick(ctx, 0)
					tick(ctx, 2*period)
					Expect(fired).To(Equal(2))
					Expect(deadline).To(Equal(3 * period))
					tick(ctx, 2*period)
					Expect(fired).To(Equal(2))
				},
			)
			It("Should set deadline on channel input", func(ctx SpecContext) {
				tick(ctx, 0)
				var channelDeadline telem.TimeSpan
				n.Next(node.Context{
					Context:         ctx,
					Elapsed:         500 * telem.Millisecond,
					Reason:          node.ReasonChannelInput,
					MarkChanged:     func(int) {},
					MarkSelfChanged: func() {},
					SetDeadline:     func(d telem.TimeSpan) { channelDeadline = d },
				})
				Expect(channelDeadline).To(Equal(period))
			})
			It("Should set no deadline for a period that overflows it", func(
				ctx SpecContext,
			) {
				create(ctx, telem.TimeSpanMax)
				tick(ctx, 5*telem.Second)
				Expect(fired).To(Equal(1))
				Expect(deadline).To(Equal(telem.TimeSpanMax))
			})
			It("Should fire a period that overflows after a channel input", func(
				ctx SpecContext,
			) {
				create(ctx, telem.TimeSpanMax)
				n.Next(node.Context{
					Context:         ctx,
					Elapsed:         5 * telem.Second,
					Reason:          node.ReasonChannelInput,
					MarkChanged:     func(int) {},
					MarkSelfChanged: func() {},
					SetDeadline:     func(d telem.TimeSpan) { deadline = d },
				})
				Expect(deadline).To(Equal(5 * telem.Second))
				tick(ctx, 6*telem.Second)
				Expect(fired).To(Equal(1))
				Expect(deadline).To(Equal(telem.TimeSpanMax))
			})
		})
		Describe("Wait", func() {
			var factory *time.Host
			var s *node.ProgramState
			newState := func(
				ctx context.Context,
				duration telem.TimeSpan,
			) *node.ProgramState {
				GinkgoHelper()
				g := graph.Graph{
					Nodes: []graph.Node{{Key: "wait_1"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"wait_1": {"type": "wait", "duration": int64(duration)},
					},
					Functions: []ir.Function{{
						Key: "wait",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.U8()},
						},
						Inputs: types.Params{
							{Name: "duration", Type: types.I64()},
						},
					}},
				}
				analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
				Expect(diagnostics.Ok()).To(BeTrue())
				return MustSucceed(node.New(analyzed))
			}
			BeforeEach(func(ctx SpecContext) {
				factory = MustSucceed(time.NewHost(ctx, nil, nil, nil))
				s = newState(ctx, telem.Second)
			})
			It("Should set deadline to startTime + duration", func(ctx SpecContext) {
				cfg := node.Config{
					Node: ir.Node{
						Type: "wait",
						Inputs: types.Params{
							{
								Name:  "duration",
								Type:  types.TimeSpan(),
								Value: telem.Second,
							},
						},
					},
					State: s.Node("wait_1"),
				}
				n := MustSucceed(factory.Create(cfg))
				waitNode := s.Node("wait_1")
				*waitNode.Output(0) = telem.NewSeriesV[uint8]()
				*waitNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

				var deadline telem.TimeSpan
				n.Next(node.Context{
					Context:         ctx,
					Elapsed:         5 * telem.Second,
					Reason:          node.ReasonTimerTick,
					MarkChanged:     func(int) {},
					MarkSelfChanged: func() {},
					SetDeadline:     func(d telem.TimeSpan) { deadline = d },
				})
				Expect(deadline).To(Equal(6 * telem.Second))
			})
			It("Should set no deadline for a duration that overflows it", func(
				ctx SpecContext,
			) {
				s = newState(ctx, telem.TimeSpanMax)
				n := MustSucceed(factory.Create(node.Config{
					Node: ir.Node{
						Type: "wait",
						Inputs: types.Params{{
							Name:  "duration",
							Type:  types.TimeSpan(),
							Value: telem.TimeSpanMax,
						}},
					},
					State: s.Node("wait_1"),
				}))
				var deadline telem.TimeSpan
				n.Next(node.Context{
					Context:         ctx,
					Elapsed:         5 * telem.Second,
					Reason:          node.ReasonTimerTick,
					MarkChanged:     func(int) {},
					MarkSelfChanged: func() {},
					SetDeadline:     func(d telem.TimeSpan) { deadline = d },
				})
				Expect(deadline).To(Equal(telem.TimeSpanMax))
			})
			It("Should not set deadline after firing", func(ctx SpecContext) {
				cfg := node.Config{
					Node: ir.Node{
						Type: "wait",
						Inputs: types.Params{
							{
								Name:  "duration",
								Type:  types.TimeSpan(),
								Value: telem.Second,
							},
						},
					},
					State: s.Node("wait_1"),
				}
				n := MustSucceed(factory.Create(cfg))
				waitNode := s.Node("wait_1")
				*waitNode.Output(0) = telem.NewSeriesV[uint8]()
				*waitNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

				n.Next(node.Context{
					Context:         ctx,
					Elapsed:         0,
					Reason:          node.ReasonTimerTick,
					MarkChanged:     func(int) {},
					MarkSelfChanged: func() {},
					SetDeadline:     func(_ telem.TimeSpan) {},
				})
				n.Next(node.Context{
					Context:         ctx,
					Elapsed:         telem.Second,
					Reason:          node.ReasonTimerTick,
					MarkChanged:     func(int) {},
					MarkSelfChanged: func() {},
					SetDeadline:     func(_ telem.TimeSpan) {},
				})

				deadlineCalled := false
				n.Next(node.Context{
					Context:         ctx,
					Elapsed:         5 * telem.Second,
					Reason:          node.ReasonTimerTick,
					MarkChanged:     func(int) {},
					MarkSelfChanged: func() {},
					SetDeadline:     func(d telem.TimeSpan) { deadlineCalled = true },
				})
				Expect(deadlineCalled).To(BeFalse())
			})
			It(
				"Should not set a deadline on the pass that fires",
				func(ctx SpecContext) {
					cfg := node.Config{
						Node: ir.Node{
							Type: "wait",
							Inputs: types.Params{
								{
									Name:  "duration",
									Type:  types.TimeSpan(),
									Value: telem.Second,
								},
							},
						},
						State: s.Node("wait_1"),
					}
					n := MustSucceed(factory.Create(cfg))
					waitNode := s.Node("wait_1")
					*waitNode.Output(0) = telem.NewSeriesV[uint8]()
					*waitNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

					n.Next(node.Context{
						Context:         ctx,
						Elapsed:         0,
						Reason:          node.ReasonTimerTick,
						MarkChanged:     func(int) {},
						MarkSelfChanged: func() {},
						SetDeadline:     func(_ telem.TimeSpan) {},
					})
					deadlineCalled := false
					n.Next(node.Context{
						Context:         ctx,
						Elapsed:         telem.Second,
						Reason:          node.ReasonTimerTick,
						MarkChanged:     func(int) {},
						MarkSelfChanged: func() {},
						SetDeadline:     func(_ telem.TimeSpan) { deadlineCalled = true },
					})
					Expect(waitNode.Output(0).Len()).To(Equal(int64(1)))
					Expect(deadlineCalled).To(BeFalse())
				},
			)
			It("Should set correct deadline after reset", func(ctx SpecContext) {
				cfg := node.Config{
					Node: ir.Node{
						Type: "wait",
						Inputs: types.Params{
							{
								Name:  "duration",
								Type:  types.TimeSpan(),
								Value: telem.Second,
							},
						},
					},
					State: s.Node("wait_1"),
				}
				n := MustSucceed(factory.Create(cfg))
				waitNode := s.Node("wait_1")
				*waitNode.Output(0) = telem.NewSeriesV[uint8]()
				*waitNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

				n.Next(node.Context{
					Context:         ctx,
					Elapsed:         0,
					Reason:          node.ReasonTimerTick,
					MarkChanged:     func(int) {},
					MarkSelfChanged: func() {},
					SetDeadline:     func(_ telem.TimeSpan) {},
				})
				n.Next(node.Context{
					Context:         ctx,
					Elapsed:         telem.Second,
					Reason:          node.ReasonTimerTick,
					MarkChanged:     func(int) {},
					MarkSelfChanged: func() {},
					SetDeadline:     func(_ telem.TimeSpan) {},
				})
				n.Reset(node.Context{})

				var deadline telem.TimeSpan
				n.Next(node.Context{
					Context:         ctx,
					Elapsed:         10 * telem.Second,
					Reason:          node.ReasonTimerTick,
					MarkChanged:     func(int) {},
					MarkSelfChanged: func() {},
					SetDeadline:     func(d telem.TimeSpan) { deadline = d },
				})
				Expect(deadline).To(Equal(11 * telem.Second))
			})
		})
	})
	Describe("Now", func() {
		var factory *time.Host
		var s *node.ProgramState
		var changedOutputs []int
		BeforeEach(func(ctx SpecContext) {
			factory = MustSucceed(
				time.NewHost(
					ctx,
					wazero.NewRuntimeWithConfig(
						ctx,
						wazero.NewRuntimeConfigInterpreter(),
					),
					strings.NewProgramState(),
					discard,
				),
			)
			changedOutputs = nil
			g := graph.Graph{
				Nodes: []graph.Node{{Key: "now_1"}},
				Inputs: map[string]msgpack.EncodedJSON{
					"now_1": {"type": "now"},
				},
				Functions: []ir.Function{
					{
						Key: "now",
						Outputs: types.Params{
							{Name: ir.DefaultOutputParam, Type: types.TimeStamp()},
						},
					},
				},
			}
			analyzed, diagnostics := graph.Analyze(ctx, g, NewGraphRoot(nil))
			Expect(diagnostics.Ok()).To(BeTrue())
			s = MustSucceed(node.New(analyzed))
		})
		It("Should create node for now type", func() {
			cfg := node.Config{
				Node:  ir.Node{Type: "now"},
				State: s.Node("now_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			Expect(n).ToNot(BeNil())
		})
		It(
			"Should output the cycle timestamp when triggered",
			func(ctx SpecContext) {
				cfg := node.Config{
					Node:  ir.Node{Type: "now"},
					State: s.Node("now_1"),
				}
				n := MustSucceed(factory.Create(cfg))
				nowNode := s.Node("now_1")
				*nowNode.Output(0) = telem.NewSeriesV[telem.TimeStamp]()
				*nowNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

				now := telem.SecondTS * 77
				n.Next(node.Context{
					Context: ctx,
					Now:     now,
					Elapsed: 5 * telem.Second,
					Reason:  node.ReasonTimerTick,
					MarkChanged: func(i int) {
						changedOutputs = append(changedOutputs, i)
					},
					MarkSelfChanged: func() {},
					SetDeadline:     func(_ telem.TimeSpan) {},
				})

				Expect(changedOutputs).To(HaveLen(1))
				Expect(changedOutputs[0]).To(Equal(0))
				output := nowNode.Output(0)
				Expect(output.Len()).To(Equal(int64(1)))
				Expect(output.ValueAt[telem.TimeStamp](0)).To(Equal(now))
				outputTime := nowNode.OutputTime(0)
				Expect(outputTime.ValueAt[telem.TimeStamp](0)).To(Equal(now))
			},
		)
		It("Should fire on channel input reason", func(ctx SpecContext) {
			cfg := node.Config{
				Node:  ir.Node{Type: "now"},
				State: s.Node("now_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			nowNode := s.Node("now_1")
			*nowNode.Output(0) = telem.NewSeriesV[telem.TimeStamp]()
			*nowNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

			n.Next(node.Context{
				Context: ctx,
				Elapsed: 0,
				Reason:  node.ReasonChannelInput,
				MarkChanged: func(i int) {
					changedOutputs = append(changedOutputs, i)
				},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})

			Expect(changedOutputs).To(HaveLen(1))
			output := nowNode.Output(0)
			Expect(output.Len()).To(Equal(int64(1)))
		})
		It(
			"Should create node for qualified time.now via CompoundFactory",
			func() {
				compound := node.CompoundFactory{factory}
				cfg := node.Config{
					Node:  ir.Node{Type: "time.now"},
					State: s.Node("now_1"),
				}
				n := MustSucceed(compound.Create(cfg))
				Expect(n).ToNot(BeNil())
			},
		)
		It("Should set matching output and output time", func(ctx SpecContext) {
			cfg := node.Config{
				Node:  ir.Node{Type: "now"},
				State: s.Node("now_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			nowNode := s.Node("now_1")
			*nowNode.Output(0) = telem.NewSeriesV[telem.TimeStamp]()
			*nowNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

			n.Next(node.Context{
				Context:         ctx,
				Elapsed:         0,
				Reason:          node.ReasonTimerTick,
				MarkChanged:     func(int) {},
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})

			output := nowNode.Output(0)
			outputTime := nowNode.OutputTime(0)
			Expect(output.Len()).To(Equal(int64(1)))
			Expect(outputTime.Len()).To(Equal(int64(1)))
			ts := output.ValueAt[telem.TimeStamp](0)
			tsTime := outputTime.ValueAt[telem.TimeStamp](0)
			Expect(ts).To(Equal(tsTime))
		})
		It("Should work after reset", func(ctx SpecContext) {
			cfg := node.Config{
				Node:  ir.Node{Type: "now"},
				State: s.Node("now_1"),
			}
			n := MustSucceed(factory.Create(cfg))
			nowNode := s.Node("now_1")
			*nowNode.Output(0) = telem.NewSeriesV[telem.TimeStamp]()
			*nowNode.OutputTime(0) = telem.NewSeriesV[telem.TimeStamp]()

			n.Next(node.Context{
				Context:         ctx,
				Elapsed:         0,
				Reason:          node.ReasonTimerTick,
				MarkChanged:     func(i int) { changedOutputs = append(changedOutputs, i) },
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(HaveLen(1))

			n.Reset(node.Context{})
			changedOutputs = nil

			n.Next(node.Context{
				Context:         ctx,
				Elapsed:         telem.Second,
				Reason:          node.ReasonTimerTick,
				MarkChanged:     func(i int) { changedOutputs = append(changedOutputs, i) },
				MarkSelfChanged: func() {},
				SetDeadline:     func(_ telem.TimeSpan) {},
			})
			Expect(changedOutputs).To(HaveLen(1))
			output := nowNode.Output(0)
			Expect(output.Len()).To(Equal(int64(1)))
		})
	})
	Describe("Variable inputs", func() {
		var factory *time.Host
		BeforeEach(func(ctx SpecContext) {
			factory = MustSucceed(time.NewHost(ctx, nil, nil, nil))
		})

		// varConfig builds a config whose span input is var-bound: Value holds
		// the declared initial and set writes the variable's live slot.
		varConfig := func(
			nodeType, param string, initial telem.TimeSpan,
		) (node.Config, func(telem.TimeSpan)) {
			v := ir.Node{
				Key:  "v",
				Type: "variable",
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: types.I64()},
				},
			}
			n := ir.Node{
				Key:  "n",
				Type: nodeType,
				Inputs: types.Params{
					{Name: param, Type: types.VarRef(types.I64(), "v"), Value: initial},
				},
				Outputs: types.Params{
					{Name: ir.DefaultOutputParam, Type: types.U8()},
				},
			}
			state := MustSucceed(node.New(ir.IR{Nodes: ir.Nodes{v, n}}))
			set := func(span telem.TimeSpan) {
				*state.Node("v").Output(0) = telem.NewSeriesV(int64(span))
			}
			return node.Config{Node: n, State: state.Node("n")}, set
		}

		type tickResult struct {
			fired    bool
			deadline telem.TimeSpan
		}
		tick := func(
			ctx context.Context,
			n node.Node,
			elapsed telem.TimeSpan,
			reason node.RunReason,
		) tickResult {
			var r tickResult
			n.Next(node.Context{
				Context:         ctx,
				Elapsed:         elapsed,
				Reason:          reason,
				MarkChanged:     func(int) { r.fired = true },
				MarkSelfChanged: func() {},
				SetDeadline:     func(d telem.TimeSpan) { r.deadline = d },
				ReportError:     func(error) {},
			})
			return r
		}

		Describe("Interval", func() {
			It(
				"Should honor the declared initial before any write",
				func(ctx SpecContext) {
					cfg, _ := varConfig("interval", "period", telem.Second)
					n := MustSucceed(factory.Create(cfg))
					Expect(tick(ctx, n, 0, node.ReasonTimerTick).fired).To(BeTrue())
					Expect(
						tick(ctx, n, 500*telem.Millisecond, node.ReasonTimerTick).fired,
					).
						To(BeFalse())
					Expect(
						tick(ctx, n, telem.Second, node.ReasonTimerTick).fired,
					).To(BeTrue())
				},
			)
			It(
				"Should fire at once when a zero period turns positive",
				func(ctx SpecContext) {
					cfg, set := varConfig("interval", "period", 0)
					n := MustSucceed(factory.Create(cfg))
					Expect(tick(ctx, n, 0, node.ReasonTimerTick).fired).To(BeFalse())
					set(telem.Second)
					Expect(
						tick(ctx, n, 100*telem.Millisecond, node.ReasonTimerTick).fired,
					).To(BeTrue())
				},
			)
			It(
				"Should adopt a shortened period at the next evaluation",
				func(ctx SpecContext) {
					cfg, set := varConfig("interval", "period", telem.Second)
					n := MustSucceed(factory.Create(cfg))
					Expect(tick(ctx, n, 0, node.ReasonTimerTick).fired).To(BeTrue())
					set(100 * telem.Millisecond)
					Expect(
						tick(ctx, n, 100*telem.Millisecond, node.ReasonTimerTick).fired,
					).
						To(BeTrue())
				},
			)
			It(
				"Should adopt a lengthened period without firing early",
				func(ctx SpecContext) {
					cfg, set := varConfig("interval", "period", 100*telem.Millisecond)
					n := MustSucceed(factory.Create(cfg))
					Expect(tick(ctx, n, 0, node.ReasonTimerTick).fired).To(BeTrue())
					set(telem.Second)
					Expect(
						tick(ctx, n, 100*telem.Millisecond, node.ReasonTimerTick).fired,
					).
						To(BeFalse())
					Expect(
						tick(ctx, n, telem.Second, node.ReasonTimerTick).fired,
					).To(BeTrue())
				},
			)
			It(
				"Should report the deadline from the live period",
				func(ctx SpecContext) {
					cfg, set := varConfig("interval", "period", telem.Second)
					n := MustSucceed(factory.Create(cfg))
					Expect(
						tick(ctx, n, 0, node.ReasonTimerTick).deadline,
					).To(Equal(telem.Second))
					set(2 * telem.Second)
					r := tick(ctx, n, 500*telem.Millisecond, node.ReasonChannelInput)
					Expect(r.fired).To(BeFalse())
					Expect(r.deadline).To(Equal(2 * telem.Second))
				},
			)
			It(
				"Should fire immediately after Reset using the live period",
				func(ctx SpecContext) {
					cfg, set := varConfig("interval", "period", telem.Second)
					n := MustSucceed(factory.Create(cfg))
					Expect(tick(ctx, n, 0, node.ReasonTimerTick).fired).To(BeTrue())
					Expect(
						tick(ctx, n, telem.Second, node.ReasonTimerTick).fired,
					).To(BeTrue())
					set(5 * telem.Second)
					n.Reset(node.Context{})
					Expect(
						tick(
							ctx,
							n,
							1500*telem.Millisecond,
							node.ReasonTimerTick,
						).fired,
					).
						To(BeTrue())
				},
			)
		})

		Describe("Wait", func() {
			It(
				"Should honor the declared initial before any write",
				func(ctx SpecContext) {
					cfg, _ := varConfig("wait", "duration", telem.Second)
					n := MustSucceed(factory.Create(cfg))
					Expect(tick(ctx, n, 0, node.ReasonTimerTick).fired).To(BeFalse())
					Expect(
						tick(ctx, n, 500*telem.Millisecond, node.ReasonTimerTick).fired,
					).
						To(BeFalse())
					Expect(
						tick(ctx, n, telem.Second, node.ReasonTimerTick).fired,
					).To(BeTrue())
				},
			)
			It(
				"Should fire earlier when the duration is shortened mid-wait",
				func(ctx SpecContext) {
					cfg, set := varConfig("wait", "duration", 10*telem.Second)
					n := MustSucceed(factory.Create(cfg))
					Expect(tick(ctx, n, 0, node.ReasonTimerTick).fired).To(BeFalse())
					set(telem.Second)
					Expect(
						tick(ctx, n, telem.Second, node.ReasonTimerTick).fired,
					).To(BeTrue())
				},
			)
			It(
				"Should fire later when the duration is lengthened mid-wait",
				func(ctx SpecContext) {
					cfg, set := varConfig("wait", "duration", telem.Second)
					n := MustSucceed(factory.Create(cfg))
					Expect(tick(ctx, n, 0, node.ReasonTimerTick).fired).To(BeFalse())
					set(5 * telem.Second)
					Expect(
						tick(ctx, n, telem.Second, node.ReasonTimerTick).fired,
					).To(BeFalse())
					Expect(
						tick(ctx, n, 5*telem.Second, node.ReasonTimerTick).fired,
					).To(BeTrue())
				},
			)
			It(
				"Should report the deadline from the live duration",
				func(ctx SpecContext) {
					cfg, set := varConfig("wait", "duration", telem.Second)
					n := MustSucceed(factory.Create(cfg))
					Expect(
						tick(ctx, n, 0, node.ReasonTimerTick).deadline,
					).To(Equal(telem.Second))
					set(3 * telem.Second)
					r := tick(ctx, n, 500*telem.Millisecond, node.ReasonChannelInput)
					Expect(r.fired).To(BeFalse())
					Expect(r.deadline).To(Equal(3 * telem.Second))
				},
			)
			It("Should stay one-shot after a shortening write", func(ctx SpecContext) {
				cfg, set := varConfig("wait", "duration", telem.Second)
				n := MustSucceed(factory.Create(cfg))
				Expect(tick(ctx, n, 0, node.ReasonTimerTick).fired).To(BeFalse())
				Expect(
					tick(ctx, n, telem.Second, node.ReasonTimerTick).fired,
				).To(BeTrue())
				set(100 * telem.Millisecond)
				Expect(
					tick(ctx, n, 2*telem.Second, node.ReasonTimerTick).fired,
				).To(BeFalse())
			})
		})
	})
})
