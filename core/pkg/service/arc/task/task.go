// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task

import (
	"context"
	"fmt"
	"io"
	"strconv"
	stdstrings "strings"
	"sync"
	stdtime "time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/runtime/scheduler"
	"github.com/synnaxlabs/arc/stl/channels"
	"github.com/synnaxlabs/arc/stl/constant"
	stlcontrol "github.com/synnaxlabs/arc/stl/control"
	stlerrors "github.com/synnaxlabs/arc/stl/errors"
	"github.com/synnaxlabs/arc/stl/math"
	"github.com/synnaxlabs/arc/stl/op"
	"github.com/synnaxlabs/arc/stl/selector"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/arc/stl/stable"
	"github.com/synnaxlabs/arc/stl/stateful"
	"github.com/synnaxlabs/arc/stl/strings"
	"github.com/synnaxlabs/arc/stl/time"
	"github.com/synnaxlabs/arc/stl/variable"
	"github.com/synnaxlabs/arc/stl/wasm"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/internal/taskreporter"
	"github.com/synnaxlabs/synnax/pkg/service/arc/internal/timer"
	"github.com/synnaxlabs/synnax/pkg/service/arc/program"
	"github.com/synnaxlabs/synnax/pkg/service/arc/ranges"
	"github.com/synnaxlabs/synnax/pkg/service/arc/runtime"
	arcstatus "github.com/synnaxlabs/synnax/pkg/service/arc/status"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/address"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/confluence/plumber"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/tetratelabs/wazero"
	"go.uber.org/zap"
)

const (
	writerAddr          address.Address = "writer"
	writerResponsesAddr address.Address = "writer_responses"
	runtimeAddr         address.Address = "runtime"
)

// impl implements the driver.Task interface and manages Arc program execution.
type impl struct {
	factoryCfg FactoryConfig
	task       task.Task
	cfg        Config
	prog       arc.AutomationArc
	// dataTypes holds the data type of each channel of prog at configure. Every start
	// uses these, since prog was compiled for them.
	dataTypes map[channel.Key]telem.DataType
	// status is the authority on this instance's current status.
	status *driver.StatusHandler

	// lifecycle serializes start, stop, and the stop that an exit call starts.
	lifecycle sync.Mutex
	// exits tracks the stops that exit calls start.
	exits sync.WaitGroup
	// stops tracks the work of Stop. Run waits for it.
	stops sync.WaitGroup
	// run counts the runtimes that open built, so an exit stops only its own runtime.
	run int
	// closer shuts down the runtime, nil once released.
	closer io.Closer
	// sCtx is the runtime's context. A runtime that fails cancels it.
	sCtx signal.Context
	// scopesMu guards scopes.
	scopesMu sync.Mutex
	// scopes is the data of the last scope status of this run, which a warning keeps.
	scopes msgpack.EncodedJSON
}

var _ driver.Task = (*impl)(nil)

// Exec implements driver.Task. Start and stop answer the command with a status,
// failures included, so Exec returns an error only when that status was not written.
func (t *impl) Exec(ctx context.Context, cmd task.Command) error {
	var err, answerErr error
	switch cmd.Type {
	case "start":
		err, answerErr = t.start(ctx, cmd.Key)
	case "stop":
		err, answerErr = t.stop(ctx, cmd.Key)
	default:
		return driver.ErrUnsupportedCommand
	}
	if answerErr != nil {
		return errors.Combine(err, answerErr)
	}
	if err != nil {
		t.factoryCfg.L.Error("failed to execute command",
			zap.Stringer("task", t.task.Key),
			zap.Stringer("command", cmd),
			zap.Error(err),
		)
	}
	return nil
}

// isRunning reports whether the runtime is up. A runtime that failed on its own
// cancels sCtx without releasing the closer, so the closer alone is not enough.
func (t *impl) isRunning() bool { return t.closer != nil && t.sCtx.Err() == nil }

// release shuts the runtime down and clears it, returning the error that ended it.
func (t *impl) release() error {
	err := t.closer.Close()
	t.closer = nil
	return err
}

// start returns the error that kept the runtime from starting, and the error of the
// status write that answers cmdKey.
func (t *impl) start(ctx context.Context, cmdKey string) (err, answerErr error) {
	t.lifecycle.Lock()
	defer t.lifecycle.Unlock()
	if t.isRunning() {
		return nil, t.status.Ack(ctx, cmdKey, true)
	}
	if t.closer != nil {
		if err := t.release(); err != nil {
			t.factoryCfg.L.Warn("arc runtime failed",
				zap.Stringer("task", t.task.Key),
				zap.Error(err),
			)
		}
	}
	t.scopesMu.Lock()
	t.scopes = nil
	t.scopesMu.Unlock()
	flow, err := t.open(ctx)
	if err != nil {
		return err, t.status.Send(
			ctx,
			cmdKey,
			status.VariantError,
			false,
			"Failed to start task",
			t.describe(ctx, err),
		)
	}
	answerErr = t.status.Send(
		ctx, cmdKey, status.VariantSuccess, true, "Started task", "",
	)
	// The runtime flows after the start status, so that status never replaces one from
	// the first cycle. A writer that never flows keeps its channels, so the runtime
	// flows before a release too.
	flow()
	if answerErr != nil {
		// The caller sees the start fail, so the runtime must not outlive it.
		return t.release(), answerErr
	}
	return nil, nil
}

// flowOptions are the options that each stage of the runtime flows with.
var flowOptions = []confluence.Option{
	confluence.CloseOutputInletsOnExit(),
	confluence.RecoverWithErrOnPanic(),
	confluence.CancelOnFail(),
}

// open builds the Arc runtime and returns the function that flows it, which the caller
// must call before it releases the runtime. It writes no statuses: start owns them.
func (t *impl) open(ctx context.Context) (flow func(), err error) {
	drt, deps, err := t.newDataRuntime(ctx)
	if err != nil {
		return nil, err
	}
	closers := make(xio.MultiCloser, 0, 4)
	// A panic leaves err nil, so opened tells the defers what to close.
	opened := false
	defer func() {
		if !opened {
			err = errors.Join(err, closers.Close())
		}
	}()
	scopes := newPendingScopes()
	if err := t.loadProgram(ctx, &drt, scopes, &closers); err != nil {
		return nil, err
	}
	drt.startReading = timer.Now()
	authorities := buildAuthorities(t.prog.Program.Authorities, drt.writeKeys)
	drt.blocked = t.openBlocked(deps, drt.writeKeys, authorities, &closers)
	pipeline := plumber.New()
	ticker, err := t.newTicker(drt)
	if err != nil {
		return nil, err
	}
	pipeline.SetSegment(runtimeAddr, ticker)
	in, err := t.openInput(ctx, deps.Reads)
	if err != nil {
		return nil, err
	}
	ticker.InFrom(in.responses)
	sCtx, cancel := signal.Isolated(
		signal.WithInstrumentation(t.factoryCfg.Instrumentation),
	)
	defer func() {
		if !opened {
			err = errors.Join(err, signal.NewHardShutdown(sCtx, cancel).Close())
		}
	}()
	if err := in.flow(ctx, sCtx, flowOptions...); err != nil {
		return nil, err
	}
	late := newLateSamples(deps.Names)
	err = t.connectWriter(ctx, pipeline, &drt, deps.Groups, authorities, late)
	if err != nil {
		return nil, err
	}
	t.sCtx = sCtx
	statuses := t.startStatusWriters(sCtx, scopes, late, drt.blocked)
	// Closers run in reverse order. The status writers stop first, since the writer
	// releases control as it stops, and a stop or delete must write no status. The
	// writer stops after the runtime has ended.
	stopRuntime := signal.NewGracefulShutdown(sCtx, cancel)
	closers = append(closers, stopRuntime, in.closeSignal, statuses)
	t.closer = closers
	opened = true
	return func() {
		if drt.blocked != nil {
			drt.blocked.start()
		}
		pipeline.Flow(sCtx, flowOptions...)
	}, nil
}

// startStatusWriters starts the writers of the statuses that the runtime reports to
// scopes, late, and b, which is nil when the program writes no channels. The closer
// stops them and waits for them. ctx is the context of the runtime: a runtime that
// fails cancels it and writes no status, so the writers stop with it.
func (t *impl) startStatusWriters(
	ctx context.Context,
	scopes *pendingScopes,
	late *lateSamples,
	b *blocked,
) io.Closer {
	ctx, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { t.writeScopes(ctx, scopes) })
	wg.Go(func() { t.writeLate(ctx, late) })
	if b != nil {
		wg.Go(func() { t.writeBlocked(ctx, b) })
	}
	return xio.CloserFunc(func() error {
		stop()
		wg.Wait()
		return nil
	})
}

// loadProgram creates the nodes of the program and sets the scheduler of drt, which
// reports the active scopes to scopes. It adds the closers of the WASM runtime and
// guest to closers.
func (t *impl) loadProgram(
	ctx context.Context,
	drt *dataRuntime,
	scopes *pendingScopes,
	closers *xio.MultiCloser,
) error {
	f, err := t.newFactory(ctx, t.newWASMRuntime(ctx, closers), drt, closers)
	if err != nil {
		return err
	}
	return t.newScheduler(f, drt, scopes)
}

// newWASMRuntime returns the WASM runtime of the program and adds its closer to
// closers. It returns nil when the program has no WASM.
func (t *impl) newWASMRuntime(
	ctx context.Context,
	closers *xio.MultiCloser,
) wazero.Runtime {
	if len(t.prog.Program.WASM) == 0 {
		return nil
	}
	wasmRT := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigCompiler())
	*closers = append(*closers, xio.CloserFunc(func() error {
		return wasmRT.Close(ctx)
	}))
	return wasmRT
}

func (t *impl) newDataRuntime(
	ctx context.Context,
) (dataRuntime, runtime.Dependencies, error) {
	var deps runtime.Dependencies
	if err := t.factoryCfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		deps, err = runtime.NewDependencies(
			ctx,
			snap,
			t.factoryCfg.Channel,
			*t.prog.Program,
			t.prog.ProgramUnits...,
		)
		return err
	}); err != nil {
		return dataRuntime{}, runtime.Dependencies{}, err
	}
	for i, d := range deps.ChannelDigests {
		if dt, ok := t.dataTypes[channel.Key(d.Key)]; ok {
			deps.ChannelDigests[i].DataType = dt
		}
	}
	drt := dataRuntime{
		clock: telem.MonoClock{Source: t.factoryCfg.Now},
		errorLogs: &errorLogs{
			nodes: make(map[string]*errorLog, len(t.prog.Program.Nodes)),
		},
		warnTruncated:    t.warnTruncated,
		warnSkipped:      t.warnSkipped,
		warnUnitOverflow: t.warnUnitOverflow,
		warnMixed:        t.warnMixed,
		mixed:            make(set.Set[framer.MixedUnitsError]),
		writeKeys:        deps.Writes.Slice(),
		writeUnits:       deps.WriteUnits,
	}
	var err error
	if drt.units, err = t.factoryCfg.Framer.NewUnitReader(
		ctx,
		framer.UnitSelection{Keys: deps.Units},
		deps.Reads.Slice(),
	); err != nil {
		return dataRuntime{}, runtime.Dependencies{}, err
	}
	if drt.state.nodes, err = node.New(t.prog.Program.IR); err != nil {
		return dataRuntime{}, runtime.Dependencies{}, err
	}
	drt.state.channel = channels.NewProgramState(deps.ChannelDigests, deps.Groups)
	drt.state.series = series.NewProgramState()
	drt.state.strings = strings.NewProgramState()
	drt.state.authority = &stlcontrol.ProgramState{}
	drt.state.exit = &program.ExitState{}
	return drt, deps, nil
}

// hosts are the STL modules that bind to the WASM runtime.
type hosts struct {
	time     *time.Host
	channels *channels.Host
	stateful *stateful.Host
	strings  *strings.Host
	math     *math.Host
	errors   *stlerrors.Host
}

func (t *impl) newHosts(
	ctx context.Context,
	wasmRT wazero.Runtime,
	drt *dataRuntime,
) (h hosts, err error) {
	report := t.reporter()
	if h.time, err = time.NewHost(
		ctx,
		wasmRT,
		drt.state.strings,
		drt.state.channel,
		func(ctx context.Context, message, description string) {
			report(ctx, status.VariantWarning, message, description)
		},
	); err != nil {
		return hosts{}, err
	}
	if h.channels, err = channels.NewHost(
		ctx,
		wasmRT,
		drt.state.channel,
		drt.state.strings,
	); err != nil {
		return hosts{}, err
	}
	if h.stateful, err = stateful.NewHost(
		ctx,
		wasmRT,
		drt.state.series,
		drt.state.strings,
	); err != nil {
		return hosts{}, err
	}
	if _, err = series.NewHost(
		ctx,
		wasmRT,
		drt.state.series,
		drt.state.strings,
	); err != nil {
		return hosts{}, err
	}
	if h.strings, err = strings.NewHost(
		ctx,
		wasmRT,
		drt.state.strings,
		nil,
	); err != nil {
		return hosts{}, err
	}
	if h.math, err = math.NewHost(ctx, wasmRT); err != nil {
		return hosts{}, err
	}
	if h.errors, err = stlerrors.NewHost(ctx, wasmRT, nil); err != nil {
		return hosts{}, err
	}
	return h, nil
}

// newFactory returns the factory that creates the nodes of the program. It sets the
// time module and loop budget of drt, and adds the closer of the WASM guest to closers.
func (t *impl) newFactory(
	ctx context.Context,
	wasmRT wazero.Runtime,
	drt *dataRuntime,
	closers *xio.MultiCloser,
) (node.CompoundFactory, error) {
	h, err := t.newHosts(ctx, wasmRT, drt)
	if err != nil {
		return nil, err
	}
	drt.timeMod = h.time
	statusMod, err := arcstatus.NewModule(ctx, arcstatus.ModuleConfig{
		Status:   t.factoryCfg.Status,
		Strings:  drt.state.strings,
		Runtime:  wasmRT,
		Reporter: t.reporter(),
	})
	if err != nil {
		return nil, err
	}
	programMod, err := program.NewModule(program.ModuleConfig{Exit: drt.state.exit})
	if err != nil {
		return nil, err
	}
	rangesMod, err := ranges.NewModule(ctx, ranges.ModuleConfig{
		DB:       t.factoryCfg.DB,
		Ranger:   t.factoryCfg.Ranger,
		Strings:  drt.state.strings,
		Runtime:  wasmRT,
		Reporter: t.reporter(),
	})
	if err != nil {
		return nil, err
	}
	// One more slot holds the WASM guest when the program has one.
	f := make(node.CompoundFactory, 0, 14)
	f = append(
		f,
		h.channels,
		h.stateful,
		h.time,
		selector.NewHost(),
		constant.NewHost(),
		variable.NewHost(),
		op.NewHost(),
		stable.NewHost(),
		statusMod,
		rangesMod,
		programMod,
		stlcontrol.NewHost(drt.state.authority),
		h.math,
	)
	if len(t.prog.Program.WASM) == 0 {
		return f, nil
	}
	guest, err := t.instantiate(ctx, wasmRT, h, drt, closers)
	if err != nil {
		return nil, err
	}
	return append(f, guest), nil
}

// instantiate instantiates the WASM guest of the program and adds its closer to
// closers.
func (t *impl) instantiate(
	ctx context.Context,
	wasmRT wazero.Runtime,
	h hosts,
	drt *dataRuntime,
	closers *xio.MultiCloser,
) (*wasm.Module, error) {
	guest, err := wasmRT.Instantiate(ctx, t.prog.Program.WASM)
	if err != nil {
		return nil, err
	}
	h.strings.SetMemory(guest.Memory())
	h.errors.SetMemory(guest.Memory())
	*closers = append(*closers, xio.CloserFunc(func() error {
		return guest.Close(ctx)
	}))
	if drt.budget, err = runtime.NewBudget(
		guest,
		t.factoryCfg.LoopBudget,
	); err != nil {
		return nil, err
	}
	return &wasm.Module{
		Module:        guest,
		Memory:        guest.Memory(),
		Strings:       drt.state.strings,
		Series:        drt.state.series,
		Channels:      drt.state.channel,
		NodeKeySetter: h.stateful,
		BatchCapacity: t.factoryCfg.BatchCapacity,
	}, nil
}

// newScheduler creates the nodes of the program with f and sets the scheduler of drt.
func (t *impl) newScheduler(
	f node.CompoundFactory,
	drt *dataRuntime,
	scopes *pendingScopes,
) error {
	nodes := make(map[string]node.Node)
	for _, irNode := range t.prog.Program.Nodes {
		n, err := f.Create(node.Config{
			Node:    irNode,
			Program: *t.prog.Program,
			State:   drt.state.nodes.Node(irNode.Key),
		})
		if err != nil {
			return err
		}
		nodes[irNode.Key] = n
		drt.errorLogs.nodes[irNode.Key] = &errorLog{}
	}
	sched, err := scheduler.New(t.prog.Program.IR, nodes)
	if err != nil {
		return err
	}
	logs := drt.errorLogs
	sched.SetErrorHandler(
		scheduler.ErrorHandlerFunc(
			func(ctx context.Context, nodeKey string, err error) {
				text := err.Error()
				skipped, ok := logs.nodes[nodeKey].take(text, logs.now)
				if ok {
					t.factoryCfg.L.Warn("runtime error in arc node",
						zap.String("node", nodeKey),
						zap.Stringer("task", t.task.Key),
						zap.Int("skipped", skipped),
						zap.Error(err),
					)
				}
				t.setRuntimeError(ctx, nodeKey, err)
			},
		),
	)
	sched.SetScopeHandler(scopes.put)
	drt.scheduler = sched
	return nil
}

func (t *impl) newTicker(drt dataRuntime) (*tickerRuntime, error) {
	// The ticker's t=0 startup tick fires entry nodes; an input-driven program
	// would otherwise not fire them until the first input is received.
	spin, ok := spins[t.cfg.Performance]
	if !ok {
		return nil, errors.Newf("unknown performance %q", t.cfg.Performance)
	}
	t.run++
	run := t.run
	return &tickerRuntime{
		dataRuntime: drt,
		spin:        spin,
		exit: func(e program.Exit) {
			t.exits.Go(func() { t.exit(run, e) })
		},
		overrun: func(ctx context.Context, err error) {
			t.setStatus(
				ctx,
				status.VariantError,
				false,
				"Program ran too long",
				err.Error(),
			)
		},
	}, nil
}

// input streams the channels that the runtime reads.
type input struct {
	// streamer is nil when the runtime reads no channels.
	streamer  framer.Streamer
	responses *confluence.Stream[framer.StreamerResponse]
	// closeSignal tells the input to shut down.
	closeSignal io.Closer
}

func (t *impl) openInput(
	ctx context.Context,
	reads set.Set[channel.Key],
) (input, error) {
	var (
		requests  = confluence.NewStream[framer.StreamerRequest]()
		responses = confluence.NewStream[framer.StreamerResponse](10)
	)
	if len(reads) == 0 {
		return input{
			responses:   responses,
			closeSignal: xio.NoFailCloserFunc(responses.Close),
		}, nil
	}
	streamer, err := t.factoryCfg.Framer.NewStreamer(
		ctx,
		framer.StreamerConfig{
			Keys:        reads.Slice(),
			Units:       framer.UnitSelection{Stored: true},
			SendOpenAck: true,
		},
	)
	if err != nil {
		return input{}, err
	}
	streamer.InFrom(requests)
	streamer.OutTo(responses)
	return input{
		streamer:    streamer,
		responses:   responses,
		closeSignal: xio.NoFailCloserFunc(requests.Close),
	}, nil
}

// flow flows the streamer and waits for its open ack, so the task reads every input
// written after start returns. The runtime flows after this, so it never sees the ack.
func (in input) flow(
	ctx context.Context,
	sCtx signal.Context,
	opts ...confluence.Option,
) error {
	if in.streamer == nil {
		return nil
	}
	in.streamer.Flow(sCtx, opts...)
	select {
	case <-ctx.Done():
	case _, ok := <-in.responses.Outlet():
		if !ok {
			return errors.New("streamer exited before it opened")
		}
	}
	return ctx.Err()
}

// connectWriter adds a writer of the write keys of drt to pipeline, fed by the runtime.
// It declares each of groups that has no clock as a time group of the writer, and names
// in the channel state of drt the clock that the writer picked for it. The samples that
// the writer does not stream for their time go to late. It adds nothing when the
// runtime writes no channels.
func (t *impl) connectWriter(
	ctx context.Context,
	pipeline *plumber.Pipeline,
	drt *dataRuntime,
	groups []channels.Group,
	authorities []control.Authority,
	late *lateSamples,
) error {
	if len(drt.writeKeys) == 0 {
		return nil
	}
	writerCfg := framer.WriterConfig{
		ControlSubject: control.Subject{
			Name:   t.prog.Name,
			Source: framer.SubjectReference(t.task.ResourceID()),
		},
		Keys:        drt.writeKeys,
		Authorities: authorities,
		DataTypes: lo.PickBy(
			t.dataTypes,
			func(key channel.Key, _ telem.DataType) bool {
				return drt.writeKeys.Contains(key)
			},
		),
		UnitKeys:   drt.writeUnits,
		TimeGroups: unclockedGroups(groups),
		SkipsLate:  new(true),
	}
	wrt, opened, err := t.factoryCfg.Framer.NewTimedStreamWriter(ctx, writerCfg)
	if err != nil {
		return err
	}
	for _, g := range groups {
		if g.Clock != 0 {
			continue
		}
		key := channel.Key(g.Channels[0])
		clock := opened.Clocks[key]
		if clock == 0 {
			return errors.Newf("writer picked no clock for channel %v", key)
		}
		drt.state.channel.SetClock(uint32(key), uint32(clock))
	}
	pipeline.SetSegment(writerAddr, wrt)
	pipeline.MustConnect[framer.WriterRequest](runtimeAddr, writerAddr, 10)
	pipeline.SetSink(writerResponsesAddr, &confluence.UnarySink[framer.WriterResponse]{
		Sink: func(ctx context.Context, res framer.WriterResponse) error {
			if err := t.handleWriterResponse(ctx, res); err != nil {
				return err
			}
			late.add(res.Late)
			return nil
		},
	})
	pipeline.MustConnect[framer.WriterResponse](writerAddr, writerResponsesAddr, 10)
	return nil
}

// unclockedGroups returns the channels of each of groups that has no clock, or nil when
// every group has one.
func unclockedGroups(groups []channels.Group) []channel.Keys {
	var declared []channel.Keys
	for _, g := range groups {
		if g.Clock == 0 {
			declared = append(declared, channel.KeysFromUint32(g.Channels))
		}
	}
	return declared
}

func (t *impl) handleWriterResponse(
	ctx context.Context,
	res framer.WriterResponse,
) error {
	if res.Err != nil {
		t.factoryCfg.L.Error("unexpected writer response error",
			zap.Stringer("task", t.task),
			zap.Int("seqNum", res.SeqNum),
			zap.Error(res.Err),
		)
		t.setStatus(
			ctx,
			status.VariantError,
			false,
			"Failed to write channel data",
			t.describe(ctx, res.Err),
		)
		return res.Err
	} else if !res.Authorized {
		t.factoryCfg.L.Warn("unauthorized writer response",
			zap.Stringer("task", t.task),
			zap.Int("seqNum", res.SeqNum),
			zap.Stringer("command", res.Command),
			zap.Error(res.Err),
		)
	}
	return nil
}

// Run implements driver.Task. A start command starts the runtime, so Run only waits for
// ctx to end, then for the work of Stop.
func (t *impl) Run(ctx context.Context) error {
	<-ctx.Done()
	t.stops.Wait()
	return nil
}

// Stop implements driver.Task.
func (t *impl) Stop(ctx context.Context) error {
	return driver.StopIn(ctx, &t.stops, t.shutdown)
}

// shutdown releases the runtime and waits for the stops that exit calls started.
func (t *impl) shutdown() error {
	t.lifecycle.Lock()
	var err error
	if t.closer != nil {
		err = t.release()
	}
	t.lifecycle.Unlock()
	t.exits.Wait()
	return err
}

// stop releases the runtime. It guards on the closer rather than isRunning so that a
// runtime that already failed is still released, and its failure still reported. It
// returns the error that ended the runtime, and the error of the status write that
// answers cmdKey.
func (t *impl) stop(ctx context.Context, cmdKey string) (err, answerErr error) {
	t.lifecycle.Lock()
	defer t.lifecycle.Unlock()
	if t.closer == nil {
		return nil, t.status.Ack(ctx, cmdKey, false)
	}
	err = t.release()
	if err != nil {
		return err, t.status.Send(
			ctx,
			cmdKey,
			status.VariantError,
			false,
			"Failed to stop task",
			t.describe(ctx, err),
		)
	}
	return nil, t.status.Send(
		ctx, cmdKey, status.VariantSuccess, false, "Stopped task", "",
	)
}

// exitDescription is the description of the status that an exit call writes.
const exitDescription = "The program stopped the task."

// exit releases the runtime of run, which an exit call stopped, and writes the status
// that the call asks for. It does nothing when a stop already released run.
func (t *impl) exit(run int, e program.Exit) {
	t.lifecycle.Lock()
	defer t.lifecycle.Unlock()
	if t.closer == nil || t.run != run {
		return
	}
	ctx := context.Background()
	if err := t.release(); err != nil {
		t.setStatus(
			ctx,
			status.VariantError,
			false,
			"Failed to stop task",
			t.describe(ctx, err),
		)
		return
	}
	message, description := e.Message, exitDescription
	if message == "" {
		message = "Stopped task"
	}
	variant := e.Variant
	switch {
	case variant == "":
		variant = status.VariantSuccess
	case !variant.IsValid():
		description = fmt.Sprintf(
			"The program stopped the task with the unknown variant %q.",
			variant,
		)
		variant = status.VariantError
	}
	t.setStatus(ctx, variant, false, message, description)
}

// describe returns the text of err for a status, with the channels of err named.
func (t *impl) describe(ctx context.Context, err error) string {
	return task.ErrorText(t.factoryCfg.Channel.NameErrors(ctx, err, nil))
}

func (t *impl) reporter() taskreporter.Reporter {
	return func(
		ctx context.Context,
		variant status.Variant,
		message string,
		description string,
	) {
		if variant == status.VariantWarning {
			t.warn(ctx, message, description)
			return
		}
		t.setStatus(
			ctx,
			variant,
			t.isRunning(),
			message,
			description,
		)
	}
}

// warn writes a warning that keeps the data of the last scope status, since the
// program still runs its scopes.
func (t *impl) warn(ctx context.Context, message, description string) {
	t.scopesMu.Lock()
	scopes := t.scopes
	t.scopesMu.Unlock()
	if err := t.status.Warn(ctx, driver.Warning{
		Message:     message,
		Description: description,
		Data:        scopes,
	}); err != nil {
		t.factoryCfg.L.Error("failed to set warning status", zap.Error(err))
	}
}

func (t *impl) setStatus(
	ctx context.Context,
	variant status.Variant,
	running bool,
	message string,
	description string,
) {
	if err := t.status.Send(
		ctx,
		driver.NoCommand,
		variant,
		running,
		message,
		description,
	); err != nil {
		t.factoryCfg.L.Error(
			"failed to set status for Arc task",
			zap.Stringer("key", t.task.Key),
			zap.String("name", t.task.Name),
			zap.Error(err),
		)
	}
}

// pathSeparator separates the keys of a scope path in a status message.
const pathSeparator = " › "

// scopeText returns the status message and description that show the active top-level
// scopes of a program.
func scopeText(data StatusData) (message, description string) {
	if len(data.Scopes) == 0 {
		return "Idle", "No sequence or stage runs. A trigger can start one."
	}
	paths := make([]string, len(data.Scopes))
	for i, sc := range data.Scopes {
		paths[i] = stdstrings.Join(sc.Path, pathSeparator)
	}
	return "Running " + stdstrings.Join(paths, ", "), ""
}

// pendingScopes holds the latest active paths of a program until a writer takes them.
type pendingScopes struct {
	mu    sync.Mutex
	paths [][]string
	set   bool
	// ready holds a signal while paths wait for the writer.
	ready chan struct{}
}

func newPendingScopes() *pendingScopes {
	return &pendingScopes{ready: make(chan struct{}, 1)}
}

// put replaces the pending paths. It never blocks, so the runtime cycle calls it.
func (p *pendingScopes) put(_ context.Context, paths [][]string) {
	p.mu.Lock()
	p.paths, p.set = paths, true
	p.mu.Unlock()
	select {
	case p.ready <- struct{}{}:
	default:
	}
}

// take returns the pending paths and clears them. ok is false when none wait.
func (p *pendingScopes) take() (paths [][]string, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	paths, ok = p.paths, p.set
	p.paths, p.set = nil, false
	return paths, ok
}

// writeScopes shows each pending set of paths in the task status, at most once per
// StatusWindow, until ctx ends.
func (t *impl) writeScopes(ctx context.Context, scopes *pendingScopes) {
	window := stdtime.NewTimer(0)
	defer window.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-scopes.ready:
		}
		select {
		case <-ctx.Done():
			return
		case <-window.C:
		}
		// A stop waits for the write in progress instead of canceling it.
		if paths, ok := scopes.take(); ok {
			t.setScopes(context.WithoutCancel(ctx), paths)
		}
		window.Reset(t.factoryCfg.StatusWindow.Duration())
	}
}

// setScopes shows the active paths of the program in the status of the task.
func (t *impl) setScopes(ctx context.Context, paths [][]string) {
	data := StatusData{Scopes: make([]Scope, len(paths))}
	for i, p := range paths {
		data.Scopes[i] = Scope{Path: p}
	}
	encoded, err := msgpack.NewEncodedJSON(data)
	if err == nil {
		t.scopesMu.Lock()
		t.scopes = encoded
		t.scopesMu.Unlock()
		message, description := scopeText(data)
		err = t.status.SendRunning(ctx, message, description, encoded)
	}
	if err != nil {
		t.factoryCfg.L.Error(
			"failed to set the scope status of an Arc task",
			zap.Stringer("key", t.task.Key),
			zap.Error(err),
		)
	}
}

// writeBlocked shows a warning while writes are blocked, at each change of the blocked
// channels, until ctx ends. It writes a failed warning again after StatusWindow.
func (t *impl) writeBlocked(ctx context.Context, b *blocked) {
	var retry <-chan stdtime.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-b.changed:
		case <-retry:
		}
		// A run that failed writes no status, so a change that waited for this loop
		// must not write.
		if ctx.Err() != nil {
			return
		}
		retry = nil
		// A stop waits for the write in progress instead of canceling it.
		if err := t.status.SetBackground(
			context.WithoutCancel(ctx),
			driver.BackgroundBlockedWrites,
			b.warning(),
		); err != nil {
			t.factoryCfg.L.Error("failed to set blocked writes warning", zap.Error(err))
			retry = stdtime.After(t.factoryCfg.StatusWindow.Duration())
		}
	}
}

// writeLate shows a warning after the writer does not stream samples for their time, at
// most once in each StatusWindow, until ctx ends.
func (t *impl) writeLate(ctx context.Context, l *lateSamples) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-l.changed:
		}
		// As in writeBlocked, a run that failed must not write.
		if ctx.Err() != nil {
			return
		}
		message, description := l.warning()
		// A stop waits for the write in progress instead of canceling it.
		t.warn(context.WithoutCancel(ctx), message, description)
		select {
		case <-ctx.Done():
			return
		case <-stdtime.After(t.factoryCfg.StatusWindow.Duration()):
		}
	}
}

func (t *impl) setRuntimeError(ctx context.Context, nodeKey string, err error) {
	nodeType := nodeKey
	if n, ok := t.prog.Program.Nodes.Find(nodeKey); ok {
		nodeType = n.Type
	}
	var (
		read  channels.ReadError
		value telem.OutOfRangeError
	)
	if errors.As(err, &read) && errors.As(err, &value) {
		channel := read.Name
		if channel == "" {
			channel = strconv.FormatUint(uint64(read.Key), 10)
		}
		t.warn(ctx, "Sample out of range", fmt.Sprintf(
			"The %s node could not read channel %s: value %v (%s) does not fit "+
				"%s. Change the channel's data type to one that holds the value, "+
				"or delete that data.",
			nodeType,
			channel,
			value.Value,
			value.From,
			value.To,
		))
		return
	}
	t.warn(ctx, "Node failed", fmt.Sprintf(
		"The %s node failed: %s", nodeType, task.ErrorText(err),
	))
}

func (t *impl) warnTruncated(ctx context.Context, tr channels.Truncation) {
	t.warn(ctx, "Channel data type changed", fmt.Sprintf(
		"The channel %s (%d) now holds %s samples, but the automation reads them as "+
			"%s and drops their fractions. Deploy the automation to read the new type.",
		tr.Name,
		tr.Key,
		tr.From,
		tr.To,
	))
}

func (t *impl) warnSkipped(ctx context.Context, skip channels.Skip) {
	t.warn(ctx, "Skipped samples of a channel", fmt.Sprintf(
		"The automation may have left out some samples of %[1]s (%[2]d), because their "+
			"times did not arrive. The stored data is complete. Check the writer that "+
			"gives the times of %[1]s.",
		skip.Name,
		skip.Key,
	))
}

func (t *impl) warnUnitOverflow(ctx context.Context) {
	t.warn(ctx, "A value does not fit in its unit",
		"A unit conversion in the automation gave a value past the limit of its type, "+
			"so it used the limit. Use a wider type, such as i64, or a larger unit.")
}

func (t *impl) warnMixed(ctx context.Context, mixed framer.MixedUnitsError) {
	t.warn(ctx, "Left out samples of a channel", fmt.Sprintf(
		"The channel %s (%d) has samples in %s, which do not convert to %s, the unit "+
			"that the automation reads. The automation does not use these samples.",
		mixed.Name,
		mixed.Key,
		mixed.From,
		mixed.To,
	))
}

type state struct {
	nodes     *node.ProgramState
	channel   *channels.ProgramState
	series    *series.ProgramState
	strings   *strings.ProgramState
	authority *stlcontrol.ProgramState
	exit      *program.ExitState
}

type dataRuntime struct {
	confluence.AbstractLinear[framer.StreamerResponse, framer.WriterRequest]
	// startReading is the timer.Now reading the runtime started at. Every deadline
	// counts from it.
	startReading stdtime.Duration
	// clock stamps every cycle. It is the runtime's only clock: nodes and host
	// functions read the stamp it produces instead of sampling their own.
	clock     telem.MonoClock
	scheduler *scheduler.Scheduler
	// timeMod receives each cycle's stamp so the `now` WASM binding, which guest
	// code calls without a node Context, returns the same value as everything else.
	timeMod   *time.Host
	writeKeys channel.Keys
	// writeUnits holds the key of the unit that the program writes each channel in.
	writeUnits map[channel.Key]uint16
	// blocked tracks the written channels that other writers control. It is nil when
	// the program writes no channels.
	blocked *blocked
	state   state
	// budget limits the loop iterations and function calls of each cycle.
	budget runtime.Budget
	// errorLogs limits the log lines of each node.
	errorLogs *errorLogs
	// warnTruncated warns that the program drops the fractions of a channel's samples.
	warnTruncated func(context.Context, channels.Truncation)
	// warnSkipped warns that the program did not use samples of a channel.
	warnSkipped func(context.Context, channels.Skip)
	// warnUnitOverflow warns that a unit conversion stopped at the bounds of its type.
	warnUnitOverflow func(context.Context)
	// units converts the samples of each read channel into the unit that the channel
	// had at the start.
	units *framer.UnitReader
	// warnMixed warns that the program did not get samples of a channel.
	warnMixed func(context.Context, framer.MixedUnitsError)
	// mixed holds what warnMixed got, so each unit of a channel warns once.
	mixed set.Set[framer.MixedUnitsError]
}

// ingest gives the program the samples of fr that are, or convert to, the unit that it
// reads their channel in.
func (d *dataRuntime) ingest(ctx context.Context, fr framer.Frame) error {
	fr, mixed, err := d.units.ConvertStrict(ctx, fr)
	if err != nil {
		return err
	}
	for _, m := range mixed {
		if !d.mixed.Contains(m) {
			d.mixed.Add(m)
			d.warnMixed(ctx, m)
		}
	}
	d.state.channel.Ingest(fr.ToStorage())
	d.state.channel.JoinSeries()
	for _, tr := range d.state.channel.TakeTruncations() {
		d.warnTruncated(ctx, tr)
	}
	return nil
}

func (d *dataRuntime) next(
	ctx context.Context,
	res framer.StreamerResponse,
	reason node.RunReason,
) error {
	if err := d.ingest(ctx, res.Frame); err != nil {
		return err
	}
	cycle := node.Cycle{
		Now:     d.clock.Now(),
		Elapsed: d.elapsed(),
		Reason:  reason,
	}
	d.timeMod.SetNow(cycle.Now)
	d.errorLogs.now = cycle.Now
	d.budget.Reset()
	reserved := d.scheduler.Next(ctx, cycle)
	d.clock.Advance(reserved)
	d.state.channel.SetReserved(reserved)
	if err := d.budget.Err(); err != nil {
		return err
	}
	d.state.channel.ClearReads()
	for _, skip := range d.state.channel.TakeSkips() {
		d.warnSkipped(ctx, skip)
	}
	if d.state.nodes.TakeUnitOverflow() {
		d.state.series.SetUnitOverflow()
	}
	if d.state.series.TakeUnitOverflow() {
		d.warnUnitOverflow(ctx)
	}
	if d.Out != nil {
		if err := d.flushAuthorityChanges(ctx); err != nil {
			return err
		}
	}
	d.state.series.Clear()
	d.state.strings.Clear()
	fr, highest, changed := d.state.channel.Flush(telem.Frame[uint32]{}, cycle.Now)
	d.clock.Advance(highest)
	if changed && d.Out != nil {
		req := framer.WriterRequest{
			Frame:   frame.NewFromStorage(fr),
			Command: framer.WriterCommandWrite,
		}
		return signal.SendUnderContext(ctx, d.Out.Inlet(), req)
	}
	return nil
}

// elapsed returns the time since the runtime started.
func (d *dataRuntime) elapsed() telem.TimeSpan {
	return telem.TimeSpan(timer.Now() - d.startReading)
}

func (d *dataRuntime) flushAuthorityChanges(ctx context.Context) error {
	changes := d.state.authority.Flush()
	if len(changes) == 0 {
		return nil
	}
	cfg := framer.WriterConfig{}
	for _, change := range changes {
		if change.Channel != nil {
			cfg.Keys = append(cfg.Keys, channel.Key(*change.Channel))
			cfg.Authorities = append(
				cfg.Authorities,
				control.Authority(change.Authority),
			)
		} else {
			cfg.Keys = append(cfg.Keys, d.writeKeys...)
			for range d.writeKeys {
				cfg.Authorities = append(
					cfg.Authorities,
					control.Authority(change.Authority),
				)
			}
		}
	}
	// A change that leaves the task out of control moves no control, so the tracker
	// learns of it here.
	if d.blocked != nil {
		d.blocked.setAuthorities(cfg.Keys, cfg.Authorities)
	}
	req := framer.WriterRequest{Command: framer.WriterCommandSetAuthority, Config: cfg}
	return signal.SendUnderContext(ctx, d.Out.Inlet(), req)
}

// spins maps each performance level to how long the ticker's timer spins before a
// deadline.
var spins = map[Performance]stdtime.Duration{
	PerformanceAuto:   timer.DefaultSpin,
	PerformanceLow:    0,
	PerformanceMedium: stdtime.Millisecond,
	PerformanceHigh:   timer.SpinAll,
}

type tickerRuntime struct {
	dataRuntime
	// spin is how long the timer spins before each deadline.
	spin stdtime.Duration
	// overrun reports a cycle that used its whole loop budget.
	overrun func(context.Context, error)
	// exit starts the stop that an exit call asks for. The runtime must not wait for
	// the stop, since the stop waits for the runtime.
	exit func(program.Exit)
}

func (r *tickerRuntime) Flow(sCtx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	if r.Out != nil {
		o.AttachClosables(r.Out)
	}
	sCtx.Go(func(ctx context.Context) (err error) {
		// The outputs close after this returns, also on a panic, and the writer then
		// releases control.
		if r.blocked != nil {
			defer r.blocked.stop()
		}
		t, err := timer.New(r.spin)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, t.Close()) }()
		return r.run(ctx, t)
	}, o.Signal...)
}

// run runs a cycle on each wake of t and each channel input, until ctx ends or the
// input closes.
func (r *tickerRuntime) run(ctx context.Context, t *timer.Timer) error {
	// Fire right away, so timer nodes set their first deadline even when no streaming
	// input is connected.
	if err := t.Reset(0); err != nil {
		return err
	}
	var (
		runReason node.RunReason
		res       framer.StreamerResponse
		ok        bool
	)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			runReason = node.ReasonTimerTick
		case res, ok = <-r.In.Outlet():
			if !ok {
				return nil
			}
			runReason = node.ReasonChannelInput
			// A due timer fires on this cycle, not on a later timer wake.
			if r.elapsed() >= r.scheduler.NextDeadline() {
				runReason = node.ReasonTimerTick
			}
		}
		if err := r.next(ctx, res, runReason); err != nil {
			if errors.Is(err, runtime.ErrLoopBudget) {
				r.overrun(ctx, err)
			}
			return err
		}
		if e, ok := r.state.exit.Requested(); ok {
			r.exit(e)
			return r.drain(ctx)
		}
		if err := r.arm(t); err != nil {
			return err
		}
	}
}

// drain reads the input until it closes, so that the input never blocks the stop of an
// exit call.
func (r *tickerRuntime) drain(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case _, ok := <-r.In.Outlet():
			if !ok {
				return nil
			}
		}
	}
}

// arm sets t to wake at the next deadline of the scheduler.
func (r *tickerRuntime) arm(t *timer.Timer) error {
	deadline := r.scheduler.NextDeadline()
	if deadline == telem.TimeSpanMax {
		// No active timers, so the loop wakes only on channel input.
		return t.Stop()
	}
	return t.Reset((deadline - r.elapsed()).Duration())
}

const DefaultAuthority = control.AuthorityAbsolute

// buildAuthorities constructs a per-channel authority slice from the static
// Authorities in the IR. It maps channel keys to authority values and
// returns the authorities array aligned with writeKeys.
func buildAuthorities(
	auth ir.Authorities,
	writeKeys channel.Keys,
) []control.Authority {
	if auth.Default == nil && len(auth.Channels) == 0 {
		return []control.Authority{DefaultAuthority}
	}
	authorities := make([]control.Authority, len(writeKeys))
	for i := range writeKeys {
		if auth.Default != nil {
			authorities[i] = control.Authority(*auth.Default)
		} else {
			authorities[i] = DefaultAuthority
		}
	}
	for key, value := range auth.Channels {
		for i, wk := range writeKeys {
			if wk == channel.Key(key) {
				authorities[i] = control.Authority(value)
				break
			}
		}
	}
	return authorities
}
