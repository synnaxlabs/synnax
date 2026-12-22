// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package join_test

import (
	"runtime"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/join"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// Input 1 streams at 1 kHz in frames of 1000 while the primary, input 0, is silent
// after its sample at 0 s. The value of input 1 at each stamp is its millisecond.
var _ = Describe("Check: a live join with a silent primary", func() {
	const frame = 1000
	heap := func() int64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc)
	}
	open := func(dt telem.DataType) *join.Join {
		GinkgoHelper()
		j := MustSucceed(join.New(join.Config{
			Inputs: []join.Input{{DataType: telem.Float64T}, {DataType: dt}},
			Live:   true,
		}))
		Expect(j.Push(0, values(0), stamps(0, 0))).To(Succeed())
		return j
	}
	// flood pushes frames from the first on, and passes the primary's last stamp after
	// each, as a live read does.
	flood := func(
		j *join.Join,
		first, frames int,
		data func(millis []float64) telem.Series,
	) {
		GinkgoHelper()
		var out join.Output
		for f := first; f < first+frames; f++ {
			millis := make([]float64, frame)
			seconds := make([]float64, frame)
			for k := range millis {
				millis[k] = float64(f*frame + k + 1)
				seconds[k] = millis[k] / 1000
			}
			Expect(j.Push(1, data(millis), stamps(0, seconds...))).To(Succeed())
			j.Next(0, &out)
			out.Reset()
		}
	}
	numbers := func(millis []float64) telem.Series { return telem.NewSeries(millis) }
	padding := strings.Repeat("x", 10_000)
	texts := func(millis []float64) telem.Series {
		out := make([]string, len(millis))
		for i, m := range millis {
			out[i] = strconv.Itoa(int(m)) + padding
		}
		return telem.NewSeries(out)
	}

	DescribeTable("Should not grow past its limit in an hour of samples or a flood of "+
		"long text",
		func(dt telem.DataType, frames int, limit int64, text bool) {
			data := numbers
			if text {
				data = texts
			}
			before := heap()
			j := open(dt)
			flood(j, 0, frames, data)
			Expect(heap() - before).To(BeNumerically("<", limit))
			runtime.KeepAlive(j)
		},
		Entry("numbers", telem.Float64T, 3600, int64(16<<20), false),
		Entry("text of 10 kB", telem.StringT, 60, int64(256<<20), true),
	)

	It("Should give the primary's samples the right value or none when it comes back",
		func() {
			j := open(telem.Float64T)
			flood(j, 0, 200, numbers)
			// The join keeps the last 65,536 samples of input 1 past the held one, so
			// the held one is from 134.464 s.
			var out join.Output
			Expect(j.Push(
				0,
				values(1, 2, 3, 4, 5),
				stamps(1, 10, 134.463, 134.464, 150.0005, 500),
			)).To(Succeed())
			j.Next(telem.TimeStampMax, &out)
			got, _ := samples(out)
			Expect(got).To(Equal([]sample{
				{134.464, 3, []float64{3, 134_464}},
				{150.0005, 4, []float64{4, 150_000}},
				{500, 5, []float64{5, 200_000}},
			}))
			Expect(out.Missing).To(Equal([]int{1}))
		})

	It("Should give the newest text when the primary comes back after a flood of long "+
		"text", func() {
		j := open(telem.StringT)
		flood(j, 0, 20, texts)
		var out join.Output
		Expect(j.Push(0, values(1, 2), stamps(1, 19.9995, 500))).To(Succeed())
		j.Next(telem.TimeStampMax, &out)
		Expect(out.Runs).To(HaveLen(1))
		Expect(out.Runs[0].Values[1].Unmarshal[string]()).
			To(Equal([]string{"19999" + padding, "20000" + padding}))
		Expect(out.Missing).To(BeEmpty())
	})
})
