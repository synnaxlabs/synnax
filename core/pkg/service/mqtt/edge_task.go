// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package mqtt

import (
	"context"
	"slices"
	"sync"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/sparkplug"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// commandBacklog is the count of inbound commands that can wait to be written.
const commandBacklog = 64

// publishedTag is one tag of an edge node, ready to publish samples and to take
// commands.
type publishedTag struct {
	name    string
	channel channel.Key
	// command is the tag as a target of inbound commands. Nil for a tag that rejects
	// writes.
	command *readTag
}

// newPublishedTag validates cfg against channels, which holds its channels. node must
// be valid.
func newPublishedTag(
	node sparkplug.NodeID,
	cfg EdgeTag,
	channels map[channel.Key]channel.Channel,
) (publishedTag, sparkplug.Tag, error) {
	t := publishedTag{name: cfg.Name, channel: cfg.Channel}
	if err := validateTagName(cfg.Name); err != nil {
		return publishedTag{}, sparkplug.Tag{}, err
	}
	ch, ok := channels[cfg.Channel]
	if !ok {
		return publishedTag{}, sparkplug.Tag{}, errors.Wrapf(
			validate.ErrValidation,
			"tag %s: channel %d does not exist", cfg.Name, cfg.Channel,
		)
	}
	sparkplugType, ok := sparkplugTypes[cfg.TagType]
	if !ok {
		return publishedTag{}, sparkplug.Tag{}, errors.Wrapf(
			validate.ErrValidation,
			"tag %s: unknown Sparkplug B data type %s", cfg.Name, cfg.TagType,
		)
	}
	declared := sparkplug.Tag{Name: cfg.Name, DataType: sparkplugType}
	if !sparkplug.Compatible(ch.DataType, sparkplugType) {
		return publishedTag{}, sparkplug.Tag{}, errors.Wrapf(
			validate.ErrValidation,
			"tag %s: channel %s of type %s cannot be sent as %s",
			cfg.Name, ch.Handle, ch.DataType, sparkplugType,
		)
	}
	command, err := newCommandTag(node, cfg, sparkplugType, channels)
	if err != nil {
		return publishedTag{}, sparkplug.Tag{}, err
	}
	t.command = command
	return t, declared, nil
}

// newCommandTag returns the tag that writes the command channel of cfg, whose Sparkplug
// B type is dataType, or nil when cfg has none.
func newCommandTag(
	node sparkplug.NodeID,
	cfg EdgeTag,
	dataType sparkplug.DataType,
	channels map[channel.Key]channel.Channel,
) (*readTag, error) {
	// The variant set is closed. An unknown variant keeps the zero key, which no
	// channel has, so the lookup below rejects it.
	var cmdKey channel.Key
	switch c := cfg.Command.Variant.(type) {
	case nil, NoneEdgeCommand:
		return nil, nil
	case ChannelEdgeCommand:
		cmdKey = c.Channel
	case CreateEdgeCommand:
		return nil, validate.Errorf(
			"tag %s: command channel %s does not exist. Create it, then set its key.",
			cfg.Name, c.Name,
		)
	}
	cmd, ok := channels[cmdKey]
	if !ok {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"tag %s: command channel %d does not exist", cfg.Name, cmdKey,
		)
	}
	command := readTag{
		node: node, name: cfg.Name,
		channel:  cmdKey,
		virtual:  cmd.Virtual,
		dataType: cmd.DataType,
	}
	if !sparkplug.Compatible(command.dataType, dataType) {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"tag %s: command channel %s of type %s cannot take values of %s",
			cfg.Name, cmd.Handle, command.dataType,
			dataType,
		)
	}
	return &command, nil
}

// validateTagName checks that name is set and that Sparkplug B does not reserve it.
func validateTagName(name string) error {
	if name == "" {
		return validate.Errorf("the tag name is empty")
	}
	if sparkplug.Reserved(name) {
		return errors.Wrapf(
			validate.ErrValidation, "tag %s: Sparkplug B reserves the name", name,
		)
	}
	return nil
}

// edgeHealth is the text of the state that the Health of an edge node reports, which
// Health compares to report each state once.
type edgeHealth struct {
	// commandErr is the text of the error of the last command. Empty when the command
	// was written.
	commandErr string
	// sessionErr is the text of the error of a session that failed to start. Empty
	// while connected.
	sessionErr string
	connected  bool
}

// edgeNode is one Sparkplug B edge node: the sink of an edge task. It publishes the
// samples of its channels as NDATA messages on a client of its own, and writes the
// commands it receives to the command channels of its tags.
type edgeNode struct {
	ins alamos.Instrumentation
	// broker is the key of the broker, whose edits the edge node follows.
	broker    broker.Key
	brokers   brokers
	newClient clientFactory
	// loops runs each session on the context of Factory.Run.
	loops *loops
	// operationTimeout bounds one connect, subscribe, or publish.
	operationTimeout time.Duration
	// reconnectInterval is the first wait between two connection attempts.
	reconnectInterval time.Duration
	// command is the topic of the NCMD messages to the edge node.
	command   string
	tags      map[channel.Key][]publishedTag
	byName    map[string]publishedTag
	framer    *framer.Service
	task      task.Task
	authority control.Authority
	edge      *sparkplug.Edge
	// clock stamps commands in rising order across runs, since two writes at one
	// timestamp conflict. Only the writeCommands of the open session uses it.
	clock telem.MonoClock
	// turn holds a value while a message is encoded and handed to the client, so
	// messages leave the client in sequence order. It guards seq and latest. The client
	// can block a publish, so nothing takes turn while it holds mu.
	turn chan struct{}
	// seq continues from one run to the next.
	seq *sparkplug.Sequence
	// latest holds the last value of each tag, for the next birth. Every value fits its
	// tag.
	latest map[string]sparkplug.Metric
	// mu guards the state of the current run.
	mu struct {
		sync.Mutex
		client *session
		// reported is the state that Health returned last.
		reported edgeHealth
		// commandErr is the error of the last command. Nil when the command was
		// written.
		commandErr error
		// sessionErr is the error of the last session that failed to start. Nil after a
		// session that started.
		sessionErr error
		// cfg is the client config of the next connection attempt.
		cfg clientConfig
		// restart ends the current connection, so the next one takes cfg. Nil before
		// the first connection attempt.
		restart context.CancelFunc
	}
}

var _ driver.Sink = (*edgeNode)(nil)

// edgeSession is the driver.Writer of one run of an edge task: the goroutines of its
// connection and of the commands it receives.
type edgeSession struct {
	*edgeNode
	// commands carries the commands that the message handler received to writeCommands.
	commands chan sparkplug.Command
	// rebirths wakes the serve loop to publish the birth again.
	rebirths chan struct{}
	// edited wakes followBroker after an edit of the broker.
	edited     chan struct{}
	disconnect observe.Disconnect
	// changed fires when the state that Health reports may have changed.
	changed chan struct{}
	// loop runs the goroutines of the session.
	loop *loop
}

var _ driver.Writer = (*edgeSession)(nil)

// Open implements driver.Sink. It connects with the current settings of the broker, and
// returns after the first connection attempt. It returns an error when the edge node
// cannot take those settings.
func (n *edgeNode) Open(ctx context.Context, _ *driver.Skips) (driver.Writer, error) {
	e := &edgeSession{
		edgeNode: n,
		commands: make(chan sparkplug.Command, commandBacklog),
		rebirths: make(chan struct{}, 1),
		edited:   make(chan struct{}, 1),
		changed:  make(chan struct{}, 1),
	}
	// An edit after the read below wakes followBroker.
	stopBroker := n.brokers.brokers.Observe().OnChange(e.onBrokerChange)
	stopCredentials := n.brokers.observeCredentials(e.onCredentialChange)
	e.disconnect = func() {
		stopBroker()
		stopCredentials()
	}
	cfg, _, err := n.brokerConfig(ctx, clientConfig{})
	if err != nil {
		e.disconnect()
		return nil, err
	}
	n.turn <- struct{}{}
	n.latest = make(map[string]sparkplug.Metric)
	<-n.turn
	n.mu.Lock()
	n.mu.cfg = cfg
	n.mu.restart = nil
	n.mu.commandErr = nil
	n.mu.sessionErr = nil
	n.mu.reported = edgeHealth{connected: true}
	n.mu.Unlock()
	e.loop = newLoop(e.runAll)
	n.loops.add(e.loop)
	select {
	case <-e.loop.settled:
	case <-ctx.Done():
		return nil, errors.Combine(ctx.Err(), e.Close())
	}
	if e.loop.abandoned() {
		e.disconnect()
		return nil, errFactoryStopped
	}
	// A broker that is down makes a warning, but a session that connected and failed to
	// start fails the start.
	n.mu.Lock()
	err = n.mu.sessionErr
	n.mu.Unlock()
	if err != nil {
		return nil, errors.Combine(err, e.Close())
	}
	return e, nil
}

// Close implements driver.Writer.
func (e *edgeSession) Close() error {
	e.disconnect()
	e.loop.stop()
	return nil
}

// runAll runs the goroutines of the session until ctx ends, and calls settle when the
// first connection attempt ends.
func (e *edgeSession) runAll(ctx context.Context, settle func()) {
	var wg sync.WaitGroup
	wg.Go(func() {
		defer settle()
		e.run(ctx, settle)
	})
	wg.Go(func() { e.writeCommands(ctx) })
	wg.Go(func() { e.followBroker(ctx) })
	wg.Wait()
}

// brokerConfig reads the broker and returns the client config of the edge node. It
// returns false when the config matches current.
func (n *edgeNode) brokerConfig(
	ctx context.Context,
	current clientConfig,
) (clientConfig, bool, error) {
	cfg, err := n.brokers.config(ctx, n.broker)
	if err != nil {
		return clientConfig{}, false, err
	}
	// The edge node is its own client, so it needs an ID of its own. Sparkplug B ties
	// the death message to the last will of one connection.
	cfg.clientID = deriveClientID(n.broker.String() + "/" + n.task.Key.String())
	if cfg.equal(current) {
		return current, false, nil
	}
	return cfg, true, nil
}

// onBrokerChange runs in the commit of a broker change, so it wakes followBroker and
// never waits.
func (e *edgeSession) onBrokerChange(
	_ context.Context,
	r gorp.TxReader[broker.Key, *broker.Broker],
) {
	for ch := range r {
		if ch.Kind == gorp.ChangeDelete || ch.Key != e.broker {
			continue
		}
		select {
		case e.edited <- struct{}{}:
		default:
		}
	}
}

// onCredentialChange runs in the commit of a certificate or secret change, which the
// broker may use, so it wakes followBroker to read the settings again.
func (e *edgeSession) onCredentialChange() {
	select {
	case e.edited <- struct{}{}:
	default:
	}
}

// followBroker moves the edge node to the new settings of each edit of the broker until
// ctx is cancelled. The edge node keeps its config through an edit that it cannot take.
func (e *edgeSession) followBroker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.edited:
		}
		e.mu.Lock()
		current := e.mu.cfg
		e.mu.Unlock()
		cfg, changed, err := e.brokerConfig(ctx, current)
		if err != nil {
			if ctx.Err() == nil {
				e.ins.L.Warn(
					"the edge node cannot take the settings of the broker",
					zap.Error(err),
				)
			}
			continue
		}
		if !changed {
			continue
		}
		e.mu.Lock()
		e.mu.cfg = cfg
		restart := e.mu.restart
		e.mu.Unlock()
		if restart != nil {
			restart()
		}
	}
}

// run keeps the edge node connected until ctx is cancelled. Each restart ends the
// current connection with an NDEATH, and the next one takes the current config.
func (e *edgeSession) run(ctx context.Context, settle func()) {
	for ctx.Err() == nil {
		connCtx, restart := context.WithCancel(ctx)
		e.mu.Lock()
		e.mu.restart = restart
		e.mu.Unlock()
		e.connect(connCtx, settle)
		restart()
	}
}

func (e *edgeSession) connect(ctx context.Context, settle func()) {
	_, disconnect := reconnect(ctx, e.ins, reconnectHooks{
		newClient:         e.newClient,
		operationTimeout:  e.operationTimeout,
		reconnectInterval: e.reconnectInterval,
		options: func() *paho.ClientOptions {
			will, err := e.death()
			if err != nil {
				e.ins.L.DPanic("failed to encode the NDEATH message", zap.Error(err))
			}
			e.mu.Lock()
			cfg := e.mu.cfg
			e.mu.Unlock()
			return newClientOptions(cfg, e.operationTimeout).
				SetBinaryWill(will.Topic, will.Payload, will.QoS, will.Retained).
				SetOrderMatters(true).
				SetDefaultPublishHandler(e.onMessage)
		},
		serve: func(ctx context.Context, client *session, lost <-chan error) {
			defer e.endSession()
			token := client.Subscribe(e.command, 0, nil)
			err := waitSubscribe(ctx, token, e.operationTimeout)
			if err == nil {
				err = e.publishBirth(ctx, client)
			}
			if err != nil {
				// A restart is not a failed start: the next connection tries again and
				// settles the start.
				if ctx.Err() != nil {
					e.clearClient(nil)
					return
				}
				e.clearClient(err)
				e.ins.L.Warn("failed to start the edge node session", zap.Error(err))
				settle()
				return
			}
			e.notify()
			settle()
			e.serve(ctx, client, lost)
			e.clearClient(nil)
			if ctx.Err() != nil {
				// The broker sends the last will only for a connection that drops.
				e.publishDeath(client)
			}
		},
		failed: func() {
			e.notify()
			settle()
		},
	})
	if disconnect != nil {
		disconnect()
	}
}

// serve answers rebirth requests until ctx is cancelled or the connection is lost.
func (e *edgeSession) serve(
	ctx context.Context,
	client *session,
	lost <-chan error,
) {
	for {
		select {
		case <-ctx.Done():
			return
		case err := <-lost:
			e.ins.L.Warn("lost the connection to the MQTT broker", zap.Error(err))
			return
		case <-e.rebirths:
			if err := e.publishBirth(ctx, client); err != nil && ctx.Err() == nil {
				e.ins.L.Warn("failed to publish the NBIRTH message", zap.Error(err))
			}
		}
	}
}

// writeCommands writes each command that the message handler receives until ctx is
// cancelled. It does not wait for a connection, so no command outlives the one that
// carried it.
func (e *edgeSession) writeCommands(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case cmd := <-e.commands:
			err := e.writeCommand(ctx, cmd)
			if ctx.Err() != nil {
				return
			}
			e.mu.Lock()
			e.mu.commandErr = err
			e.notify()
			e.mu.Unlock()
		}
	}
}

// clearClient stops data from going out until the next birth. err is the error of a
// session that failed to start, or nil.
func (e *edgeSession) clearClient(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.mu.client = nil
	e.mu.sessionErr = err
	e.notify()
}

// health returns the state that the task reports, and the error that reports it. The
// caller holds e.mu.
func (e *edgeSession) health() (edgeHealth, error) {
	h := edgeHealth{connected: e.mu.client != nil}
	if e.mu.commandErr != nil {
		h.commandErr = e.mu.commandErr.Error()
	}
	if !h.connected && e.mu.sessionErr != nil {
		h.sessionErr = e.mu.sessionErr.Error()
		return h, errors.Mark(e.mu.sessionErr, driver.ErrTemporary)
	}
	if !h.connected {
		return h, errNotConnected
	}
	if e.mu.commandErr != nil {
		return h, errors.Mark(e.mu.commandErr, driver.ErrTemporary)
	}
	return h, nil
}

func (e *edgeSession) notify() {
	select {
	case e.changed <- struct{}{}:
	default:
	}
}

// Health implements driver.Writer. It reports each loss and recovery of the connection,
// and each command that could not be written.
func (e *edgeSession) Health(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-e.changed:
			e.mu.Lock()
			h, err := e.health()
			same := h == e.mu.reported
			e.mu.reported = h
			e.mu.Unlock()
			if !same {
				return err
			}
		}
	}
}

// publishBirth publishes the NBIRTH message that starts a new sequence on client, and
// makes client carry the data that follows it.
func (e *edgeSession) publishBirth(ctx context.Context, client *session) error {
	token, err := e.queueBirth(ctx, client)
	if err != nil {
		return err
	}
	return wait(ctx, token, e.operationTimeout)
}

func (e *edgeSession) queueBirth(
	ctx context.Context,
	client *session,
) (paho.Token, error) {
	e.turn <- struct{}{}
	defer func() { <-e.turn }()
	pub, err := e.seq.Birth(e.latest, telem.Now())
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	e.mu.client = client
	e.mu.Unlock()
	return client.Publish(ctx, pub.Topic, pub.QoS, pub.Retained, pub.Payload), nil
}

func (n *edgeNode) death() (sparkplug.Publication, error) {
	n.turn <- struct{}{}
	defer func() { <-n.turn }()
	return n.seq.Death()
}

func (n *edgeNode) endSession() {
	n.turn <- struct{}{}
	defer func() { <-n.turn }()
	n.seq.EndSession()
}

// publishDeath publishes the NDEATH message through client, and waits up to
// stateTimeout for the broker to take it.
func (e *edgeSession) publishDeath(client *session) {
	pub, err := e.death()
	if err == nil {
		// The session ends stateTimeout after its context, which also ends this
		// publish.
		token := client.Publish(
			context.Background(), pub.Topic, pub.QoS, pub.Retained, pub.Payload,
		)
		err = waitTimeout(token, stateTimeout)
	}
	if err != nil {
		e.ins.L.Warn("failed to publish the NDEATH message", zap.Error(err))
	}
}

// onMessage takes an NCMD message. It must not block: the client delivers messages in
// order on one goroutine.
func (e *edgeSession) onMessage(_ paho.Client, m paho.Message) {
	var msg sparkplug.Message
	topic, err := sparkplug.ParseTopic(m.Topic())
	if err == nil {
		msg, err = sparkplug.Decode(topic, m.Payload())
	}
	if err != nil {
		e.ins.L.Debug("dropped a Sparkplug B command", zap.Error(err))
		return
	}
	cmd := e.edge.Command(msg)
	if cmd.Rebirth {
		select {
		case e.rebirths <- struct{}{}:
		default:
		}
	}
	if len(cmd.Metrics) == 0 {
		return
	}
	select {
	case e.commands <- cmd:
	default:
		e.ins.L.Warn("dropped a Sparkplug B command: the command backlog is full")
	}
}

// writeCommand writes the values of cmd to the command channels of their tags, with
// the arrival time as their timestamp. Each command opens its own writer, because a
// command names any subset of the tags, and a writer needs every channel of a time
// group in each frame.
func (e *edgeSession) writeCommand(ctx context.Context, cmd sparkplug.Command) error {
	var (
		fr   framer.Frame
		keys channel.Keys
		// stored is a stored command channel of cmd, or zero.
		stored channel.Key
		now    = e.clock.Now()
	)
	for _, m := range cmd.Metrics {
		t, ok := e.byName[m.Name]
		if !ok || t.command == nil {
			e.ins.L.Warn(
				"rejected a command for a tag that takes no writes",
				zap.String("tag", m.Name),
			)
			continue
		}
		data, err := sparkplug.AppendSample(nil, t.command.dataType, m.Value)
		if err != nil {
			e.ins.L.Warn(
				"rejected a command value", zap.String("tag", m.Name), zap.Error(err),
			)
			continue
		}
		if fr.Get(t.command.channel).Len() > 0 {
			continue
		}
		fr = fr.Append(t.command.channel, telem.Series{
			DataType: t.command.dataType, Data: data,
		})
		keys = append(keys, t.command.channel)
		if !t.command.virtual {
			stored = t.command.channel
		}
	}
	if fr.Empty() {
		return nil
	}
	units, unitKeys := task.UnitsOf(e.task, keys)
	w, err := e.framer.OpenWriter(ctx, framer.WriterConfig{
		ControlSubject: control.Subject{
			Name:   e.task.Name,
			Source: framer.SubjectReference(e.task.ResourceID()),
		},
		Keys:              keys,
		Units:             units,
		UnitKeys:          unitKeys,
		Authorities:       slices.Repeat([]control.Authority{e.authority}, len(keys)),
		Start:             now,
		ErrOnUnauthorized: new(true),
		Sync:              new(true),
	})
	if err != nil {
		return err
	}
	if stored != 0 {
		// The stored channels of a writer with no time groups share one clock.
		fr = fr.Append(w.Clocks()[stored], telem.NewSeriesV(now))
	}
	_, err = w.Write(fr)
	return errors.Combine(err, w.Close())
}

// Write implements driver.Writer. It publishes the samples of fr in one NDATA message.
// A sample carries its time when the frame holds a time for each sample of its series.
// A sample that does not fit its tag is left out, and the temporary error names it.
func (e *edgeSession) Write(ctx context.Context, fr framer.Frame) error {
	var (
		metrics []sparkplug.Metric
		unfit   error
	)
	for raw, key := range fr.RawKeys() {
		tags := e.tags[key]
		if len(tags) == 0 || fr.ShouldExcludeRaw(raw) {
			continue
		}
		series := fr.RawSeriesAt(raw)
		stamps, timed := fr.Time(raw)
		timed = timed && stamps.Len() >= series.Len()
		for _, t := range tags {
			for i := range int(series.Len()) {
				v, err := sparkplug.ValueAt(series, i)
				if err != nil {
					unfit = errors.Join(unfit, errors.Wrapf(err, "tag %s", t.name))
					continue
				}
				m := sparkplug.Metric{Name: t.name, Value: v}
				if timed {
					m.Timestamp = stamps.ValueAt[telem.TimeStamp](i)
				}
				metrics = append(metrics, m)
			}
		}
	}
	unfit = errors.Mark(unfit, driver.ErrTemporary)
	if len(metrics) == 0 {
		return unfit
	}
	token, dataUnfit, err := e.queueData(ctx, metrics)
	unfit = errors.Join(unfit, dataUnfit)
	if err != nil {
		return errors.Join(unfit, err)
	}
	if token == nil {
		return unfit
	}
	if wErr := wait(ctx, token, e.operationTimeout); wErr != nil {
		return errors.Mark(wErr, driver.ErrTemporary)
	}
	return unfit
}

// queueData records the metrics that fit their tags as the latest values, and hands an
// NDATA message that carries them to the client. unfit is the error for the metrics
// that the message leaves out. The token is nil when no message went to the client.
// err is errNotConnected when the session has no client, and a temporary error when
// ctx ends before the message has its turn.
func (e *edgeSession) queueData(
	ctx context.Context,
	metrics []sparkplug.Metric,
) (token paho.Token, unfit, err error) {
	select {
	case e.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, errors.Mark(ctx.Err(), driver.ErrTemporary)
	}
	defer func() { <-e.turn }()
	pub, carried, unfit := e.seq.Data(metrics, telem.Now())
	for _, m := range carried {
		e.latest[m.Name] = m
	}
	e.mu.Lock()
	client := e.mu.client
	e.mu.Unlock()
	if client == nil {
		return nil, nil, errNotConnected
	}
	unfit = errors.Mark(unfit, driver.ErrTemporary)
	if pub.Payload == nil {
		return nil, unfit, nil
	}
	return client.Publish(
		ctx,
		pub.Topic,
		pub.QoS,
		pub.Retained,
		pub.Payload,
	), unfit, nil
}
