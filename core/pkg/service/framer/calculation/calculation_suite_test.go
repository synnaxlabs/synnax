// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	calcsvc "github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	framertestutil "github.com/synnaxlabs/synnax/pkg/service/framer/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func TestCalculated(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Framer Calculation Suite", SuiteConfig())
}

var (
	dist    testutil.Node
	svcs    framertestutil.Services
	creator calctestutil.Creator
	// config is the config of live. A spec that needs a service of its own opens it
	// with openService.
	config calculation.ServiceConfig
	// live runs for the whole suite.
	live *calculation.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	dist = testutil.NewNode(ctx)
	svcs = framertestutil.OpenServices(ctx, dist)
	creator = calctestutil.Creator{
		DB:          dist.DB,
		Channel:     svcs.Channel,
		Calculation: svcs.Calculation,
	}
	config = calculation.ServiceConfig{
		DB:     dist.DB,
		Framer: dist.Framer,
		Writer: MustSucceed(writer.NewService(writer.ServiceConfig{
			DB:      dist.DB,
			Framer:  dist.Framer,
			Channel: svcs.Channel,
		})),
		Iterator: MustSucceed(iterator.NewService(iterator.ServiceConfig{
			DB:          dist.DB,
			Framer:      dist.Framer,
			Channel:     svcs.Channel,
			Calculation: svcs.Calculation,
		})),
		Channel:      svcs.Channel,
		Calculation:  svcs.Calculation,
		ChannelGraph: svcs.ChannelGraph,
	}
	live = openService(ctx)
})

var _ = ShouldNotLeakGoroutinesPerSpec()

// openService opens and runs a service with the config of live and cfgs over it.
func openService(
	ctx context.Context,
	cfgs ...calculation.ServiceConfig,
) *calculation.Service {
	GinkgoHelper()
	svc := MustOpen(calculation.OpenService(
		ctx,
		append([]calculation.ServiceConfig{config}, cfgs...)...,
	))
	StartRun(svc.Run)
	return svc
}

// compileFunc is the type of the Compile of a service.
type compileFunc = func(
	context.Context,
	*gorp.DB,
	...compiler.Config,
) (compiler.Module, error)

// compileWith returns a Compile that calls hook with the output that it compiles for.
// The compile that hook gets does the real work.
func compileWith(hook func(
	output channel.Key,
	compile func() (compiler.Module, error),
) (compiler.Module, error),
) compileFunc {
	return func(
		ctx context.Context,
		db *gorp.DB,
		cfgs ...compiler.Config,
	) (compiler.Module, error) {
		return hook(cfgs[0].Channel.Key(), func() (compiler.Module, error) {
			return compiler.Compile(ctx, db, cfgs...)
		})
	}
}

// commit runs change in one transaction.
func commit(ctx context.Context, change func(tx gorp.Tx) error) {
	GinkgoHelper()
	Expect(dist.DB.WithTx(ctx, change)).To(Succeed())
}

// virtual creates a virtual channel.
func virtual(ctx context.Context, dt telem.DataType) channel.Channel {
	GinkgoHelper()
	return virtuals(ctx, dt, 1)[0]
}

// virtuals creates count virtual channels.
func virtuals(ctx context.Context, dt telem.DataType, count int) []channel.Channel {
	GinkgoHelper()
	chs := make([]channel.Channel, count)
	for i := range chs {
		chs[i] = channel.Channel{Name: UniqueChannelName(), DataType: dt, Virtual: true}
	}
	commit(ctx, func(tx gorp.Tx) error {
		return svcs.Channel.NewWriter(tx).CreateMany(ctx, &chs)
	})
	return chs
}

// stored creates a channel that stores its samples.
func stored(ctx context.Context, dt telem.DataType) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{Name: UniqueChannelName(), DataType: dt}
	commit(ctx, func(tx gorp.Tx) error {
		return svcs.Channel.NewWriter(tx).Create(ctx, &ch)
	})
	return ch
}

// rename gives ch a new name and returns it.
func rename(ctx context.Context, ch channel.Channel) string {
	GinkgoHelper()
	name := UniqueChannelName()
	renameTo(ctx, ch, name)
	return name
}

func renameTo(ctx context.Context, ch channel.Channel, name string) {
	GinkgoHelper()
	commit(ctx, func(tx gorp.Tx) error {
		return svcs.Channel.NewWriter(tx).Rename(ctx, ch.Key(), name, false)
	})
}

func deleteChannel(ctx context.Context, ch channel.Channel) {
	GinkgoHelper()
	commit(ctx, func(tx gorp.Tx) error {
		return svcs.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
	})
}

// expr puts the names of chs into format.
func expr(format string, chs ...channel.Channel) string {
	names := make([]any, len(chs))
	for i, ch := range chs {
		names[i] = ch.Name
	}
	return fmt.Sprintf(format, names...)
}

// calculate creates a calculation of the expression that expr gives, and returns its
// output.
func calculate(
	ctx context.Context,
	format string,
	chs ...channel.Channel,
) channel.Channel {
	GinkgoHelper()
	return calculateWith(
		ctx,
		calctestutil.Calculation{Expression: expr(format, chs...)},
	)
}

// calculateWith creates calc under a new name and returns its output.
func calculateWith(
	ctx context.Context,
	calc calctestutil.Calculation,
) channel.Channel {
	GinkgoHelper()
	calc.Name = UniqueChannelName()
	return MustSucceed(creator.Create(ctx, calc))
}

// define makes the expression that expr gives write output: it edits the calculation
// that writes output, or creates one.
func define(
	ctx context.Context,
	tx gorp.Tx,
	output channel.Channel,
	format string,
	chs ...channel.Channel,
) error {
	calcs, err := svcs.Calculation.Outputs(ctx, tx, output.Key())
	if err != nil {
		return err
	}
	w := svcs.Calculation.NewWriter(tx)
	if calc, ok := calcs[output.Key()]; ok {
		_, err = w.Apply(ctx, calc.Key, calcsvc.NewSetExpressionAction(
			calcsvc.SetExpressionPayload{Expression: expr(format, chs...)},
		))
		return err
	}
	return w.Create(ctx, &calcsvc.Calculation{
		Output:     output.Key(),
		Expression: expr(format, chs...),
	})
}

// save commits a define.
func save(
	ctx context.Context,
	output channel.Channel,
	format string,
	chs ...channel.Channel,
) {
	GinkgoHelper()
	commit(ctx, func(tx gorp.Tx) error {
		return define(ctx, tx, output, format, chs...)
	})
}

// undefine deletes the calculation that writes output, and keeps output.
func undefine(ctx context.Context, tx gorp.Tx, output channel.Channel) error {
	calcs, err := svcs.Calculation.Outputs(ctx, tx, output.Key())
	if err != nil {
		return err
	}
	return svcs.Calculation.NewWriter(tx).Delete(ctx, calcs[output.Key()].Key)
}

// settle returns after the services handle each channel change made before the call.
// The graph notifies one batch at a time. The first change of settle can share its
// batch with a change before it, and the second one cannot. settle does not cover the
// data types that the graph sets after a batch.
func settle(ctx context.Context) {
	GinkgoHelper()
	for range 2 {
		// The observer runs beside Create, which writes the channel, so it reads a name
		// of its own.
		name, seen := UniqueChannelName(), make(chan struct{})
		disconnect := svcs.ChannelGraph.Observe().OnChange(func(
			_ context.Context,
			changes calcgraph.Changes,
		) {
			for change := range changes {
				if change.Value.Name == name {
					close(seen)
				}
			}
		})
		commit(ctx, func(tx gorp.Tx) error {
			return svcs.Channel.NewWriter(tx).Create(ctx, &channel.Channel{
				Name:     name,
				DataType: telem.Int64T,
				Virtual:  true,
			})
		})
		Eventually(seen).Should(BeClosed())
		disconnect()
	}
}

// storedStatus returns the stored status of the calculation that writes output.
func storedStatus(
	ctx context.Context,
	output channel.Channel,
) (calculation.Status, error) {
	GinkgoHelper()
	var st calculation.Status
	err := svcs.Status.NewRetrieve[struct{}]().
		Where(status.MatchOwners[struct{}](statusOwner(ctx, output))).
		Entry(&st).
		Exec(ctx, dist.DB)
	return st, err
}

// expectStatus waits until the calculation that writes output has a status that matches
// want.
func expectStatus(
	ctx context.Context,
	output channel.Channel,
	want types.GomegaMatcher,
) {
	GinkgoHelper()
	Eventually(storedStatus, 5*time.Second).WithArguments(ctx, output).Should(want)
}

// statusOwner returns the owner of the status of the calculation that writes output.
func statusOwner(ctx context.Context, output channel.Channel) resource.ID {
	GinkgoHelper()
	return calcsvc.ResourceID(MustSucceed(creator.CalculationOf(ctx, output.Key())).Key)
}

// request is a RequestManager that closes when the spec ends, or before.
type request struct {
	*calculation.RequestManager
	// Close closes the manager once and expects no error.
	Close func()
}

// openRequest requests chs from svc.
func openRequest(
	ctx context.Context,
	svc *calculation.Service,
	chs ...channel.Channel,
) request {
	GinkgoHelper()
	rm := svc.OpenRequestManager()
	Expect(rm.Set(ctx, channel.KeysFromChannels(chs))).To(Succeed())
	r := request{RequestManager: rm, Close: sync.OnceFunc(func() {
		GinkgoHelper()
		Expect(rm.Close()).To(Succeed())
	})}
	DeferCleanup(r.Close)
	return r
}

// stream gives the live frames of its channels until the spec ends, or before.
type stream struct {
	out  <-chan framer.StreamerResponse
	stop context.CancelFunc
}

// openStream opens a stream of chs. It stops in a cleanup of its own, since a failed
// assertion skips the rest of a cleanup, and a leaked streamer blocks the close of the
// relay.
func openStream(chs ...channel.Channel) stream {
	GinkgoHelper()
	streamer := MustSucceed(dist.Framer.NewStreamer(framer.StreamerConfig{
		Keys:        channel.KeysFromChannels(chs),
		SendOpenAck: new(true),
	}))
	ctx, cancel := signal.Isolated()
	DeferCleanup(cancel)
	_, outlet := confluencetestutil.Attach(streamer, 1)
	streamer.Flow(ctx)
	Eventually(outlet.Outlet()).Should(Receive())
	return stream{out: outlet.Outlet(), stop: cancel}
}

// next returns the next frame.
func (s stream) next() framer.Frame {
	GinkgoHelper()
	var res framer.StreamerResponse
	Eventually(s.out, 10*time.Second).Should(Receive(&res))
	return res.Frame
}

// expect expects the next frame to hold want for ch, in one series, and returns it.
func (s stream) expect(ch channel.Channel, want telem.Series) framer.Frame {
	GinkgoHelper()
	fr := s.next()
	Expect(fr.Get(ch.Key()).Series).To(ConsistOf(MatchSeriesData(want)))
	return fr
}

// source is a writer that closes when the spec ends, or before.
type source struct {
	*framer.Writer
	Close func()
}

// openSource opens a writer to chs that starts at 1 s. With no groups, chs share one
// time group. A cleanup is too late to use it: the writer closes with ctx.
func openSource(
	ctx context.Context,
	chs []channel.Channel,
	groups ...channel.Keys,
) source {
	GinkgoHelper()
	return openSourceWith(ctx, writer.Config{
		Start:      telem.SecondTS,
		Keys:       channel.KeysFromChannels(chs),
		TimeGroups: groups,
	})
}

func openSourceWith(ctx context.Context, cfg writer.Config) source {
	GinkgoHelper()
	cfg.ControlSubject = testSubject
	w := MustSucceed(config.Writer.Open(ctx, cfg))
	s := source{Writer: w, Close: sync.OnceFunc(func() {
		GinkgoHelper()
		Expect(w.Close()).To(Succeed())
	})}
	DeferCleanup(s.Close)
	return s
}

// writeOnce writes one frame of samples to ch. A frame that a calculation loses shows,
// since nothing writes it again.
func (s source) writeOnce(ch channel.Channel, samples telem.Series) {
	GinkgoHelper()
	Expect(s.Write(frame.NewUnary(ch.Key(), samples))).To(BeTrue())
}

// writeUntil writes samples to ch again and again until out gives want for output. It
// drops other frames, and a late output of a write before the last can still follow.
func (s source) writeUntil(
	ch channel.Channel,
	samples telem.Series,
	out stream,
	output channel.Channel,
	want telem.Series,
) {
	GinkgoHelper()
	Eventually(func(g Gomega) {
		g.Expect(s.Write(frame.NewUnary(ch.Key(), samples))).To(BeTrue())
		var res framer.StreamerResponse
		g.Eventually(out.out, 200*time.Millisecond).Should(Receive(&res))
		g.Expect(res.Frame.Get(output.Key()).Series).
			To(ConsistOf(MatchSeriesData(want)))
	}, 5*time.Second, 10*time.Millisecond).Should(Succeed())
}

// writeUntilSilent writes to ch until a write gives nothing for output.
func (s source) writeUntilSilent(
	ch channel.Channel,
	out stream,
	output channel.Channel,
) {
	GinkgoHelper()
	Eventually(func(g Gomega) {
		g.Expect(s.Write(frame.NewUnary(ch.Key(), ints(1)))).To(BeTrue())
		g.Consistently(out.out, 200*time.Millisecond).ShouldNot(Receive(
			Satisfy(func(res framer.StreamerResponse) bool {
				return len(res.Frame.Get(output.Key()).Series) > 0
			}),
		))
	}, 5*time.Second).Should(Succeed())
}

// store writes samples to ch in a session of its own, from the stamp first, step apart.
// It returns once they have passed the relay, so a stream that opens next does not get
// them.
func store(
	ctx context.Context,
	ch channel.Channel,
	first telem.TimeStamp,
	step telem.TimeSpan,
	samples telem.Series,
) {
	GinkgoHelper()
	stamps := make([]telem.TimeStamp, samples.Len())
	for i := range stamps {
		stamps[i] = first.Add(telem.TimeSpan(i) * step)
	}
	passed := openStream(ch)
	defer passed.stop()
	w := MustSucceed(dist.Framer.OpenWriter(ctx, framer.WriterConfig{
		Start:            first,
		Keys:             channel.Keys{ch.Key()},
		EnableAutoCommit: new(true),
		Sync:             new(true),
		ControlSubject:   testSubject,
	}))
	Expect(w.Write(frame.NewMulti(
		channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
		[]telem.Series{telem.NewSeries(stamps), samples},
	))).To(BeTrue())
	Expect(w.Close()).To(Succeed())
	for left := samples.Len(); left > 0; {
		for _, s := range passed.next().Get(ch.Key()).Series {
			left -= s.Len()
		}
	}
}

// storeAt stores one sample at second.
func storeAt[T telem.Sample](
	ctx context.Context,
	ch channel.Channel,
	second int,
	sample T,
) {
	GinkgoHelper()
	at := telem.TimeStamp(second) * telem.SecondTS
	store(ctx, ch, at, telem.Second, telem.NewSeriesV(sample))
}

func ints(samples ...int64) telem.Series { return telem.NewSeriesV(samples...) }

var testSubject = control.Subject{Name: "test_writer"}
