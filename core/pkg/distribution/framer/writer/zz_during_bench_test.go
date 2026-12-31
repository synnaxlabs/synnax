package writer_test

import (
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

// BenchmarkDuringCommit is a temporary bench. Each op writes 15 frames, one each 2 ms,
// commits, and writes on each 2 ms until the answer. It reports the delay from the send
// to the live reader of the frames sent while the commit is out, and of the others.
func BenchmarkDuringCommit(b *testing.B) {
	samples, _ := strconv.Atoi(os.Getenv("SAMPLES"))
	if samples == 0 {
		samples = 800
	}
	dist := openFastNode(b)
	ch := xtestutil.MustSucceed(dist.CreateChannels(b.Context(), []channel.Channel{
		{Name: "data", DataType: telem.Float32T},
	}))
	keys := testutil.ChannelKeys(ch)
	streamer := xtestutil.MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
		Keys: keys, SendOpenAck: new(true),
	}))
	_, out := confluencetestutil.Attach(streamer, 1)
	sCtx, cancel := signal.WithCancel(b.Context())
	streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	closer := signal.NewHardShutdown(sCtx, cancel)
	<-out.Outlet()
	stream, clocks, err := dist.Framer.NewTimedStreamWriter(b.Context(), writer.Config{
		Keys: keys, Start: telem.Now(), ControlSubject: testSubject,
		EnableAutoCommit: new(false),
	})
	if err != nil {
		b.Fatal(err)
	}
	req := confluence.NewStream[writer.Request](256)
	res := confluence.NewStream[writer.Response](2)
	stream.InFrom(req)
	stream.OutTo(res)
	wCtx, wCancel := signal.WithCancel(b.Context())
	defer wCancel()
	stream.Flow(wCtx, confluence.CloseOutputInletsOnExit())
	const limit = 1 << 20
	sent, got := make([]time.Time, limit), make([]time.Time, limit)
	during := make([]bool, limit)
	n := 0
	write := func(d bool) {
		stamps, values := make([]telem.TimeStamp, samples), make([]float32, samples)
		now := telem.Now()
		for j := range stamps {
			stamps[j] = now.Add(telem.TimeSpan(j))
		}
		values[0] = float32(n)
		during[n], sent[n] = d, time.Now()
		req.Inlet() <- writer.Request{Command: writer.CommandWrite, Frame: frame.NewMulti(
			channel.Keys{clocks[keys[0]], keys[0]},
			[]telem.Series{telem.NewSeriesV(stamps...), telem.NewSeriesV(values...)},
		)}
		n++
	}
	received, total := make(chan struct{}), make(chan int, 1)
	go func() {
		defer close(received)
		count, want := 0, -1
		for count != want {
			select {
			case want = <-total:
			case r, ok := <-out.Outlet():
				if !ok {
					return
				}
				now := time.Now()
				for key, series := range r.Frame.Entries() {
					if key != keys[0] {
						continue
					}
					values := series.Unmarshal[float32]()
					for k := 0; k < len(values); k += samples {
						got[int(values[k])] = now
						count++
					}
				}
			}
		}
	}()
	var commits []time.Duration
	tick := time.NewTicker(2 * time.Millisecond)
	defer tick.Stop()
	b.ResetTimer()
	for range b.N {
		for range 15 {
			<-tick.C
			write(false)
		}
		start := time.Now()
		req.Inlet() <- writer.Request{Command: writer.CommandCommit}
		for out := true; out; {
			select {
			case r := <-res.Outlet():
				if r.Err != nil || !r.Authorized {
					b.Fatal(r)
				}
				commits = append(commits, time.Since(start))
				out = false
			case <-tick.C:
				write(true)
			}
		}
	}
	b.StopTimer()
	total <- n
	<-received
	req.Close()
	if err := wCtx.Wait(); err != nil {
		b.Error(err)
	}
	if err := closer.Close(); err != nil {
		b.Error(err)
	}
	var beside, idle []time.Duration
	for i := range n {
		if d := got[i].Sub(sent[i]); during[i] {
			beside = append(beside, d)
		} else {
			idle = append(idle, d)
		}
	}
	report := func(name string, ds []time.Duration) {
		slices.Sort(ds)
		for _, p := range []int{50, 99} {
			b.ReportMetric(float64(ds[(len(ds)-1)*p/100].Microseconds()), name+"-p"+strconv.Itoa(p)+"-µs")
		}
	}
	report("during", beside)
	report("idle", idle)
	report("commit", commits)
	b.ReportMetric(float64(len(beside)), "during-frames")
}
