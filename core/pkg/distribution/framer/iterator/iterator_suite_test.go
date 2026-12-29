// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"context"
	"sync/atomic"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func TestIterator(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Distribution Framer Iterator Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var testSubject = control.Subject{Name: "test_writer"}

var testClocks atomic.Uint32

// newClockKeys returns n clock keys that name no channel, as the Core leases them.
func newClockKeys(_ context.Context, n int) ([]cesium.ChannelKey, error) {
	return lo.Times(n, func(int) cesium.ChannelKey {
		return uint32(channel.NewKey(1, channel.LocalKey(1_000_000+testClocks.Add(1))))
	}), nil
}

// writeClocked writes values, one series for each of keys, at stamps through a writer
// of its own, and returns the clock that holds stamps.
func writeClocked(
	ctx context.Context,
	dist testutil.Node,
	keys channel.Keys,
	stamps telem.Series,
	values ...telem.Series,
) channel.Key {
	GinkgoHelper()
	w := MustSucceed(dist.Framer.OpenWriter(ctx, writer.Config{
		Keys:           keys,
		Start:          stamps.ValueAt[telem.TimeStamp](0),
		Sync:           new(true),
		ControlSubject: testSubject,
	}))
	Expect(w.Clocks()).To(HaveKey(keys[0]))
	clock := w.Clocks()[keys[0]]
	Expect(w.Write(frame.NewMulti(keys, values).Append(clock, stamps))).To(BeTrue())
	MustCommit(w)
	Expect(w.Close()).To(Succeed())
	return clock
}

// timeOf returns the series of fr that holds the stamps of s.
func timeOf(fr frame.Frame, s telem.Series) telem.Series {
	GinkgoHelper()
	Expect(s.Clock).ToNot(BeZero())
	for _, stamps := range fr.Get(channel.Key(s.Clock)).Series {
		if stamps.AlignmentBounds() == s.AlignmentBounds() &&
			stamps.Multiple() == s.Multiple() {
			return stamps
		}
	}
	Fail("no series of the clock times the series")
	return telem.Series{}
}

// expectSeconds asserts that fr holds one series of key, an int64 channel whose
// samples are their own seconds, with the samples at seconds and their stamps.
func expectSeconds(fr frame.Frame, key channel.Key, seconds ...int64) {
	GinkgoHelper()
	series := fr.Get(key).Series
	Expect(series).To(HaveLen(1))
	Expect(series[0]).To(MatchSeriesData(telem.NewSeries(seconds)))
	Expect(timeOf(fr, series[0])).To(MatchSeriesData(secondStamps(seconds...)))
}

// secondStamps returns a series of the stamps at seconds.
func secondStamps(seconds ...int64) telem.Series {
	return telem.NewSeries(lo.Map(seconds, func(s int64, _ int) telem.TimeStamp {
		return telem.TimeStamp(s) * telem.SecondTS
	}))
}
