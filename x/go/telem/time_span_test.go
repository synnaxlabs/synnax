// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("TimeSpan", func() {
	Describe("ParseTimeSpan", func() {
		DescribeTable("Should parse unit runs",
			func(text string, expected telem.TimeSpan) {
				Expect(MustSucceed(telem.ParseTimeSpan(text))).To(Equal(expected))
			},
			Entry("seconds", "30s", 30*telem.Second),
			Entry("hours and minutes", "2h 30m", 150*telem.Minute),
			Entry("no space", "2h30m", 150*telem.Minute),
			Entry("a fraction", "1.5h", 90*telem.Minute),
			Entry("min", "90min", 90*telem.Minute),
			Entry("ms", "500ms", 500*telem.Millisecond),
			Entry("us", "250us", 250*telem.Microsecond),
			Entry("the micro sign", "250µs", 250*telem.Microsecond),
			Entry("the Greek mu", "250μs", 250*telem.Microsecond),
			Entry("ns", "10ns", 10*telem.Nanosecond),
			Entry("upper case", "2D 3H", 2*telem.Day+3*telem.Hour),
			Entry("a bare fraction", ".5h", 30*telem.Minute),
			Entry("minutes and seconds", "14min 7s", 14*telem.Minute+7*telem.Second),
			Entry("long names", "1 hour 30 minutes", 90*telem.Minute),
			Entry("days", "2 days", 2*telem.Day),
			Entry("secs", "3 secs", 3*telem.Second),
			Entry("hrs", "2hrs", 2*telem.Hour),
			Entry("weeks", "2w", 14*telem.Day),
			Entry("a week", "1 week", 7*telem.Day),
			Entry("a month", "1mo", 30*telem.Day),
			Entry("months", "2 months", 60*telem.Day),
			Entry("a year", "1y", 365*telem.Day),
			Entry("a capitalized year", "1 Year", 365*telem.Day),
			Entry("msec", "5 msec", 5*telem.Millisecond),
			Entry("microseconds", "3 microseconds", 3*telem.Microsecond),
			Entry("nanoseconds", "4 nanoseconds", 4*telem.Nanosecond),
			Entry("outer spaces", "  1h 30m  ", 90*telem.Minute),
			Entry("Unicode spaces", "\u00a01\u2009h\u00a030m\u3000", 90*telem.Minute),
		)

		DescribeTable("Should parse uncommon units",
			func(text string, expected telem.TimeSpan) {
				Expect(MustSucceed(telem.ParseTimeSpan(text))).To(Equal(expected))
			},
			Entry(nil, "2 shakes", 20*telem.Nanosecond),
			Entry(nil, "3cs", 30*telem.Millisecond),
			Entry(nil, "3 centiseconds", 30*telem.Millisecond),
			Entry(nil, "4ds", 400*telem.Millisecond),
			Entry(nil, "1 decisecond", 100*telem.Millisecond),
			Entry(nil, "2das", 20*telem.Second),
			Entry(nil, "1 decasecond", 10*telem.Second),
			Entry(nil, "3hs", 300*telem.Second),
			Entry(nil, "1 hectosecond", 100*telem.Second),
			Entry(nil, "2ks", 2000*telem.Second),
			Entry(nil, "1 kilosecond", 1000*telem.Second),
			Entry(nil, "1Ms", 1000000*telem.Second),
			Entry(nil, "1 megasecond", 1000000*telem.Second),
			Entry(nil, "1 milliday", 86400*telem.Millisecond),
			Entry(nil, "2 moments", 180*telem.Second),
			Entry(nil, "1 centiday", 864*telem.Second),
			Entry(nil, "1 deciday", 8640*telem.Second),
			Entry(nil, "1 decaday", 10*telem.Day),
			Entry(nil, "1 fortnight", 14*telem.Day),
			Entry(nil, "1 microfortnight", 1209600*telem.Microsecond),
			Entry(nil, "1 semester", 180*telem.Day),
			Entry(nil, "1 olympiad", 1460*telem.Day),
			Entry(nil, "2 lustra", 3650*telem.Day),
			Entry(nil, "1 decade", 3650*telem.Day),
			Entry(nil, "1 decade 2 decadays", 3670*telem.Day),
		)

		DescribeTable(
			"Should read Ms as megaseconds and other cases of it as milliseconds",
			func(text string, expected telem.TimeSpan) {
				Expect(MustSucceed(telem.ParseTimeSpan(text))).To(Equal(expected))
			},
			Entry(nil, "5Ms", 5000000*telem.Second),
			Entry(nil, "5ms", 5*telem.Millisecond),
			Entry(nil, "5MS", 5*telem.Millisecond),
			Entry(nil, "5mS", 5*telem.Millisecond),
		)

		DescribeTable("Should parse clock form as hours, minutes, and seconds",
			func(text string, expected telem.TimeSpan) {
				Expect(MustSucceed(telem.ParseTimeSpan(text))).To(Equal(expected))
			},
			Entry(nil, "1:30", 90*telem.Minute),
			Entry(nil, "0:05", 5*telem.Minute),
			Entry(nil, "1:30:29", 90*telem.Minute+29*telem.Second),
			Entry(nil, "36:00:00", 36*telem.Hour),
			Entry(nil, "0:00:30.25", 30250*telem.Millisecond),
		)

		DescribeTable("Should round trip through String",
			func(span telem.TimeSpan) {
				Expect(MustSucceed(telem.ParseTimeSpan(span.String()))).To(Equal(span))
			},
			Entry("zero", telem.TimeSpanZero),
			Entry("days", 30*telem.Day),
			Entry("days and hours", telem.Day+12*telem.Hour),
			Entry("minutes, which share a letter with milliseconds",
				5*telem.Minute+5*telem.Millisecond),
			Entry("many units", 2*telem.Day+3*telem.Hour+500*telem.Millisecond+
				7*telem.Microsecond+9*telem.Nanosecond),
			Entry("the largest span", telem.TimeSpanMax),
		)

		DescribeTable(
			"Should return a validation error for text that is not a unit run or a clock",
			func(text string) {
				Expect(telem.ParseTimeSpan(text)).Error().
					To(MatchError(validate.ErrValidation))
			},
			Entry(nil, ""),
			Entry(nil, "   "),
			Entry(nil, "soon"),
			Entry(nil, "5 parsecs"),
			Entry(nil, "1:"),
			Entry(nil, "1:30:"),
			Entry(nil, "1:30:00:00"),
			Entry(nil, "1h 1:30"),
			Entry(nil, "45"),
			Entry(nil, "-5s"),
			Entry(nil, "2h and 5m"),
			Entry(nil, "5 minutesx"),
			Entry(nil, "1.h"),
			Entry(nil, "99999999999999999999s"),
			Entry(nil, "300y"),
		)
	})
})
