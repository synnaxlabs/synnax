// Copyright 2026 Synnax Labs, Inc.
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
	"strconv"
	"sync"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/sparkplug"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lifetime"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// errFactoryStopped is the error of an edge task that starts after Run returns or after
// Close.
var errFactoryStopped = errors.New("the MQTT factory has stopped")

// FactoryConfig is the configuration for the MQTT task factory.
type FactoryConfig struct {
	// DB holds the records that the factory reads, and stores task statuses.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Brokers retrieves and observes the brokers that tasks connect to.
	//
	// [REQUIRED]
	Brokers *broker.Service
	// Secret reveals the passwords of brokers.
	//
	// [REQUIRED]
	Secret *secret.Service
	// Certificate reveals the TLS certificates of brokers.
	//
	// [REQUIRED]
	Certificate *certificate.Service
	// Channel retrieves the channels that tasks read and write.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Framer opens the writers and streamers of tasks.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Status writes task and broker statuses.
	//
	// [REQUIRED]
	Status *status.Service
	// ICD retrieves the ICDs that ICD read tasks parse payloads with.
	//
	// [REQUIRED]
	ICD *icd.Service
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	// QueueSize is the count of messages that the queue of one read task holds
	// before it drops the oldest.
	//
	// [OPTIONAL] - Defaults to 4096.
	QueueSize int
	// RebirthInterval is the shortest time between two Sparkplug B rebirth requests to
	// one edge node.
	//
	// [OPTIONAL] - Defaults to 5s.
	RebirthInterval time.Duration
	// BirthGrace is how long an edge node has to answer a rebirth request before a
	// read task reports it as offline. It must be longer than RebirthInterval, or a
	// request that waits out the interval gives a false warning.
	//
	// [OPTIONAL] - Defaults to 8s.
	BirthGrace time.Duration
	// SkipHold is how long a task warns after it last skips a message or drops a
	// command.
	//
	// [OPTIONAL] - Defaults to driver.SkipHold.
	SkipHold time.Duration
	// OperationTimeout bounds one connect, subscribe, unsubscribe, or publish of a
	// client, and the dial of a connection test.
	//
	// [OPTIONAL] - Defaults to 10s.
	OperationTimeout time.Duration
	// ReconnectInterval is the first wait between two attempts of a client to connect.
	// Each failed attempt doubles it, up to 30 seconds.
	//
	// [OPTIONAL] - Defaults to 1s.
	ReconnectInterval time.Duration
	// NewClient builds the client of each connection of a task.
	//
	// [OPTIONAL] - Defaults to paho.NewClient.
	NewClient func(*paho.ClientOptions) paho.Client
	// Now returns the wall clock that edge tasks stamp their commands from.
	//
	// [OPTIONAL] - Defaults to telem.Now.
	Now func() telem.TimeStamp
}

var (
	_ config.Config[FactoryConfig] = FactoryConfig{}
	// DefaultFactoryConfig is the default configuration for the MQTT task factory.
	DefaultFactoryConfig = FactoryConfig{
		QueueSize:         4096,
		RebirthInterval:   sparkplug.DefaultRebirthInterval,
		BirthGrace:        sparkplug.DefaultRebirthInterval + 3*time.Second,
		SkipHold:          driver.SkipHold,
		OperationTimeout:  10 * time.Second,
		ReconnectInterval: time.Second,
		NewClient:         paho.NewClient,
		Now:               telem.Now,
	}
)

// Override implements config.Config.
func (c FactoryConfig) Override(other FactoryConfig) FactoryConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Brokers = override.Nil(c.Brokers, other.Brokers)
	c.Secret = override.Nil(c.Secret, other.Secret)
	c.Certificate = override.Nil(c.Certificate, other.Certificate)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Status = override.Nil(c.Status, other.Status)
	c.ICD = override.Nil(c.ICD, other.ICD)
	c.QueueSize = override.Numeric(c.QueueSize, other.QueueSize)
	c.RebirthInterval = override.Numeric(c.RebirthInterval, other.RebirthInterval)
	c.BirthGrace = override.Numeric(c.BirthGrace, other.BirthGrace)
	c.SkipHold = override.Numeric(c.SkipHold, other.SkipHold)
	c.OperationTimeout = override.Numeric(c.OperationTimeout, other.OperationTimeout)
	c.ReconnectInterval = override.Numeric(c.ReconnectInterval, other.ReconnectInterval)
	c.NewClient = override.Nil(c.NewClient, other.NewClient)
	c.Now = override.Nil(c.Now, other.Now)
	return c
}

// Validate implements config.Config.
func (c FactoryConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("brokers", c.Brokers)
	v.NotNil("secret", c.Secret)
	v.NotNil("certificate", c.Certificate)
	v.NotNil("channel", c.Channel)
	v.NotNil("framer", c.Framer)
	v.NotNil("status", c.Status)
	v.NotNil("icd", c.ICD)
	v.Positive("queue_size", c.QueueSize)
	v.Positive("rebirth_interval", c.RebirthInterval)
	v.Positive("operation_timeout", c.OperationTimeout)
	v.Positive("reconnect_interval", c.ReconnectInterval)
	v.Ternaryf(
		"reconnect_interval",
		c.ReconnectInterval > maxReconnectInterval,
		"must be at most %s",
		maxReconnectInterval,
	)
	v.Ternary(
		"birth_grace",
		c.BirthGrace <= c.RebirthInterval,
		"must be longer than rebirth_interval",
	)
	v.Positive("skip_hold", c.SkipHold)
	return v.Error()
}

// Factory configures the MQTT task types. Its tasks share one connection for each
// broker, and an edit of a broker reaches that connection, whether or not a scan task
// runs. Safe for concurrent use.
type Factory struct {
	pool     *pool
	brokers  brokers
	reporter driver.ConfigReporter
	cfg      FactoryConfig
	reads    read.Resolver
	writes   write.Resolver
	// edited holds the keys of the brokers that changed since the last reconfigure.
	edited struct {
		keys set.Set[broker.Key]
		sync.Mutex
	}
	// wake signals that edited holds a key.
	wake       chan struct{}
	disconnect observe.Disconnect
	// guard orders Run against Close.
	guard lifetime.Guard
	mu    struct {
		sync.Mutex
		closed bool
		// stop cancels the ctx of a running Run.
		stop context.CancelCauseFunc
		// running counts the Run that Close waits for.
		running sync.WaitGroup
	}
}

var _ driver.Factory = (*Factory)(nil)

// OpenFactory opens the factory for the MQTT task types. Its tasks connect to brokers
// only while Run runs. The caller must Close it after the last of its tasks stops.
func OpenFactory(cfgs ...FactoryConfig) (*Factory, error) {
	cfg, err := config.New(DefaultFactoryConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	channels := icd.ReadChannels(cfg.Channel)
	b := brokers{
		db:      cfg.DB,
		brokers: cfg.Brokers,
		secrets: cfg.Secret,
		certs:   cfg.Certificate,
	}
	f := &Factory{
		cfg:     cfg,
		brokers: b,
		reads:   read.NewResolver(cfg.ICD, channels),
		writes:  write.NewResolver(cfg.ICD, channels),
		pool: newPool(
			cfg.Instrumentation,
			b,
			cfg.RebirthInterval,
			cfg.OperationTimeout,
			cfg.ReconnectInterval,
			cfg.NewClient,
		),
		reporter: driver.ConfigReporter{
			DB:              cfg.DB,
			Status:          cfg.Status,
			Instrumentation: cfg.Instrumentation,
		},
		wake: make(chan struct{}, 1),
	}
	f.edited.keys = make(set.Set[broker.Key])
	stopBrokers := cfg.Brokers.Observe().OnChange(f.onBrokerChange)
	stopCredentials := b.observeCredentials(f.onCredentialChange)
	f.disconnect = func() {
		stopBrokers()
		stopCredentials()
	}
	return f, nil
}

// Run runs the connections of the tasks to their brokers, and points each one at the
// new settings of its broker after an edit, until ctx ends or Close is called. Run also
// runs the edge sessions and the writes of historical values. A task that starts before
// Run waits for it to connect, and an edit before Run applies when Run starts. When ctx
// ends, edge sessions disconnect and historical values not yet written are dropped, so
// the caller must stop its tasks before ctx ends. Run waits for every connection,
// session, and write to stop before it returns. A second Run, or a Run after Close,
// returns an error.
func (f *Factory) Run(ctx context.Context) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	if err := f.begin(stop); err != nil {
		return err
	}
	defer f.end()
	var reconfigures sync.WaitGroup
	reconfigures.Go(func() { f.reconfigureEdited(ctx) })
	f.pool.loops.run(ctx)
	reconfigures.Wait()
	return nil
}

// begin marks the Factory running, and stores stop for Close to call. When it returns
// no error, the caller must call end.
func (f *Factory) begin(stop context.CancelCauseFunc) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.mu.closed {
		return errors.New("run called after close")
	}
	if err := f.guard.Begin(); err != nil {
		return err
	}
	f.mu.stop = stop
	f.mu.running.Add(1)
	return nil
}

func (f *Factory) end() {
	f.guard.End()
	f.mu.running.Done()
}

// Close ends a running Run and waits for it, and stops following the edits of brokers.
// A connection that Run has not started never connects.
func (f *Factory) Close() error {
	f.mu.Lock()
	f.mu.closed = true
	if f.mu.stop != nil {
		f.mu.stop(errors.New("mqtt factory closed"))
	}
	f.mu.Unlock()
	f.mu.running.Wait()
	first, err := f.guard.Close()
	if !first || err != nil {
		return err
	}
	f.disconnect()
	f.pool.loops.end()
	return nil
}

// onBrokerChange runs in the commit of a broker change, so it hands the edited brokers
// to reconfigureEdited and never waits.
func (f *Factory) onBrokerChange(
	_ context.Context,
	r gorp.TxReader[broker.Key, *broker.Broker],
) {
	for ch := range r {
		if ch.Kind == gorp.ChangeDelete {
			continue
		}
		f.edited.Lock()
		f.edited.keys.Add(ch.Key)
		f.edited.Unlock()
		select {
		case f.wake <- struct{}{}:
		default:
		}
	}
}

// onCredentialChange runs in the commit of a certificate or secret change. It marks
// every open connection edited, as any of them may use the changed credential, and
// reconfigureEdited reconnects only those whose settings changed.
func (f *Factory) onCredentialChange() {
	keys := f.pool.keys()
	if len(keys) == 0 {
		return
	}
	f.edited.Lock()
	for _, k := range keys {
		f.edited.keys.Add(k)
	}
	f.edited.Unlock()
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// reconfigureEdited points the connection of each edited broker at its new settings
// until ctx is cancelled.
func (f *Factory) reconfigureEdited(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-f.wake:
		}
		f.edited.Lock()
		keys := f.edited.keys
		f.edited.keys = make(set.Set[broker.Key])
		f.edited.Unlock()
		for key := range keys {
			f.pool.reconfigure(ctx, key)
		}
	}
}

// Name implements driver.Factory.
func (f *Factory) Name() string { return broker.Integration }

// InitialTasks implements driver.Factory.
func (f *Factory) InitialTasks() []task.Task {
	return []task.Task{{Name: "MQTT Scanner", Type: ScanTaskType}}
}

// autoStarter is a task that a factory starts when its config asks for it.
type autoStarter interface {
	driver.Task
	Start(ctx context.Context, cmdKey string) error
}

// ConfigureTask implements driver.Factory.
func (f *Factory) ConfigureTask(
	ctx context.Context,
	t task.Task,
	cmdKey string,
) (driver.Task, error) {
	var (
		configured autoStarter
		autoStart  bool
		err        error
	)
	switch t.Type {
	case ReadTaskType:
		configured, autoStart, err = f.configureRead(ctx, t)
	case WriteTaskType:
		configured, autoStart, err = f.configureWrite(ctx, t)
	case ScanTaskType:
		configured, autoStart, err = f.configureScan(t)
	case EdgeTaskType:
		configured, autoStart, err = f.configureEdge(ctx, t)
	default:
		return nil, driver.ErrTaskNotHandled
	}
	if err != nil {
		f.reporter.Report(ctx, t, cmdKey, err)
		return nil, err
	}
	// A successful configure writes no status: the start that follows it answers the
	// command, and a "configured" status would answer it first with running false.
	if autoStart && cmdKey == driver.NoCommand {
		if err := configured.Start(ctx, cmdKey); err != nil {
			return nil, err
		}
	}
	return configured, nil
}

func (f *Factory) retrieveChannels(
	ctx context.Context,
	keys channel.Keys,
) (map[channel.Key]channel.Channel, error) {
	var channels []channel.Channel
	if len(keys) > 0 {
		if err := f.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			return f.cfg.Channel.NewRetrieve().
				Where(channel.MatchKeys(keys...)).
				SkipMissingKeys().
				Entries(&channels).
				Exec(ctx, snap)
		}); err != nil {
			return nil, err
		}
	}
	return lo.KeyBy(channels, channel.Channel.Key), nil
}

func (f *Factory) configureRead(
	ctx context.Context,
	t task.Task,
) (autoStarter, bool, error) {
	var cfg ReadConfig
	if err := t.Config.Unmarshal(&cfg); err != nil {
		return nil, false, err
	}
	b, err := f.brokers.onRack(ctx, "device", cfg.Device, *t.Rack)
	if err != nil {
		return nil, cfg.AutoStart, err
	}
	src := &readSource{
		pool:       f.pool,
		broker:     b.Key,
		queueSize:  f.cfg.QueueSize,
		birthGrace: f.cfg.BirthGrace,
		skipHold:   f.cfg.SkipHold,
		topics:     make(map[string]*readTopic),
		unseen:     new(read.Unseen),
		tags:       make(map[tagID]readTag),
		lastStamp:  make(map[channel.Key]telem.TimeStamp),
		framer:     f.cfg.Framer,
		subject: control.Subject{
			Name:   t.Name,
			Source: framer.SubjectReference(t.ResourceID()),
		},
		ins: f.cfg.Child(t.Key.String()),
	}
	w := writers{stored: make(map[channel.Key]channel.Keys)}
	var scaler *scale.Scaler
	if err := f.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		c, err := check(ctx, snap, f.reads, &cfg, nil, nil, nil)
		if err != nil {
			return err
		}
		scaler = c.Scaler()
		return src.addEntries(c, cfg.Entries, &w)
	}); err != nil {
		return nil, cfg.AutoStart, err
	}
	src.units, src.unitKeys = task.UnitsOf(t, w.keys)
	rt, err := f.openRead(t, src, w, scaler, cfg.DataSavingDisabled)
	return rt, cfg.AutoStart, err
}

func (f *Factory) openRead(
	t task.Task,
	src *readSource,
	w writers,
	scaler *scale.Scaler,
	dataSavingDisabled bool,
) (autoStarter, error) {
	mode := framer.WriterModePersistStream
	if dataSavingDisabled {
		mode = framer.WriterModeStreamOnly
	} else {
		src.stored = w.stored
	}
	rt, err := driver.NewReadTask(driver.ReadTaskConfig{
		Instrumentation: f.cfg.Child(t.Key.String()),
		Source:          src,
		DB:              f.cfg.DB,
		Status:          f.cfg.Status,
		Framer:          f.cfg.Framer,
		Channel:         f.cfg.Channel,
		Channels:        w.keys,
		TimeGroups:      w.timeGroups,
		Task:            t,
		Scaler:          scaler,
		Note:            src.unseen.Note,
		Mode:            mode,
	})
	if err != nil {
		return nil, err
	}
	return rt, nil
}

// writers holds the channels that the messages and tags of a read task write to.
type writers struct {
	keys channel.Keys
	// stored holds the channels whose stored samples hold the times of each group with
	// a time, by its time key.
	stored map[channel.Key]channel.Keys
	// timeGroups holds the channels of each group with a time.
	timeGroups []channel.Keys
}

// add adds keys, the channels of one group. timeKey is the time key of the group, or
// zero for a virtual group.
func (w *writers) add(keys channel.Keys, timeKey channel.Key) {
	w.keys = append(w.keys, keys...)
	if timeKey == 0 {
		return
	}
	w.stored[timeKey] = keys
	w.timeGroups = append(w.timeGroups, keys)
}

// addEntries adds the topics and tags of the enabled entries to s, and their channels
// to w. c is the Checker that check returned for the config of entries. It returns a
// validation error when an entry is null or no entry is enabled.
func (s *readSource) addEntries(c read.Checker, entries []ReadEntry, w *writers) error {
	for i, e := range entries {
		if err := s.addEntry(c, i, e.Variant, w); err != nil {
			return err
		}
	}
	if len(s.topics) == 0 && len(s.tags) == 0 {
		return validate.PathedError(
			validate.Errorf("the task has no enabled entries"), "entries",
		)
	}
	return nil
}

// addEntry adds the topic or tag of variant, entry i, to s, and its channels to w.
func (s *readSource) addEntry(
	c read.Checker,
	i int,
	variant ReadEntryVariant,
	w *writers,
) error {
	switch entry := variant.(type) {
	case PlainReadEntry:
		if entry.Disabled {
			return nil
		}
		source, err := c.Bind(readOf(i, entry))
		if err != nil {
			return err
		}
		topic, err := newReadTopic(entry, source)
		if err != nil {
			return err
		}
		return s.addTopic(i, topic, source, w)
	case SparkplugReadEntry:
		if entry.Disabled {
			return nil
		}
		bound, err := c.BindTag(tagOf(i, entry))
		if err != nil {
			return err
		}
		tag, err := newReadTag(entry, bound)
		if err != nil {
			return err
		}
		if _, ok := s.tags[tag.tagID]; ok {
			return validate.PathedError(
				validate.Errorf("%s appears more than once", tag),
				"entries", strconv.Itoa(i),
			)
		}
		s.tags[tag.tagID] = tag
		w.add(tag.timed(), tag.timeKey())
		if tag.raw != nil && tag.raw.virtual {
			w.add(channel.Keys{tag.raw.channel}, 0)
		}
		return nil
	case nil:
		return validate.PathedError(
			validate.Errorf("the entry is null"), "entries", strconv.Itoa(i),
		)
	default:
		panic(errors.Newf("mqtt: unknown read entry variant %T", entry))
	}
}

// addTopic adds topic, which source decodes for entry i, to s, and its channels to w.
func (s *readSource) addTopic(
	i int,
	topic *readTopic,
	source *read.Source,
	w *writers,
) error {
	if _, ok := s.topics[topic.topic]; ok {
		return validate.PathedError(
			validate.Errorf("topic %s appears more than once", topic.topic),
			"entries", strconv.Itoa(i), "topic",
		)
	}
	s.topics[topic.topic] = topic
	s.unseen.Add(source, topic.topic)
	for _, g := range topic.groups {
		w.add(g.Channels, g.TimeKey())
	}
	return nil
}

func (f *Factory) configureWrite(
	ctx context.Context,
	t task.Task,
) (autoStarter, bool, error) {
	var cfg WriteConfig
	if err := t.Config.Unmarshal(&cfg); err != nil {
		return nil, false, err
	}
	b, err := f.brokers.onRack(ctx, "device", cfg.Device, *t.Rack)
	if err != nil {
		return nil, cfg.AutoStart, err
	}
	enabled, keys, err := enabledTargets(cfg.Targets)
	if err != nil {
		return nil, cfg.AutoStart, err
	}
	tags := lo.FilterMap(
		enabled,
		func(v WriteTargetVariant, _ int) (channel.Key, bool) {
			target, ok := v.(SparkplugWriteTarget)
			if !ok {
				return 0, false
			}
			return commandChannel(target)
		},
	)
	sink := &writeSink{
		pool:      f.pool,
		broker:    b.Key,
		byChannel: make(map[channel.Key][]int),
	}
	if err := f.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		c, err := f.writes.NewChecker(ctx, snap, writesOf(&cfg), tags, nil, nil)
		if err != nil {
			return err
		}
		return sink.addTargets(enabled, c)
	}); err != nil {
		return nil, cfg.AutoStart, err
	}
	wt, err := driver.NewWriteTask(driver.WriteTaskConfig{
		Instrumentation: f.cfg.Child(t.Key.String()),
		Sink:            sink,
		DB:              f.cfg.DB,
		Status:          f.cfg.Status,
		Framer:          f.cfg.Framer,
		Channel:         f.cfg.Channel,
		Channels:        keys.Unique(),
		Task:            t,
		SkipHold:        f.cfg.SkipHold,
	})
	if err != nil {
		return nil, cfg.AutoStart, err
	}
	return wt, cfg.AutoStart, nil
}

// enabledTargets returns the enabled targets and their command channels.
func enabledTargets(targets []WriteTarget) ([]WriteTargetVariant, channel.Keys, error) {
	var (
		enabled   []WriteTargetVariant
		keys      channel.Keys
		noCommand int
	)
	for i, tg := range targets {
		switch target := tg.Variant.(type) {
		case PlainWriteTarget:
			if target.Disabled {
				continue
			}
			for _, b := range write.ChannelBindings(target.Message) {
				keys = append(keys, b.Channel)
			}
		case SparkplugWriteTarget:
			if target.Disabled {
				continue
			}
			switch c := target.Command.Variant.(type) {
			case nil, NoneWriteCommand:
				noCommand++
				continue
			case ChannelWriteCommand:
				keys = append(keys, c.Channel)
			case CreateWriteCommand:
				return nil, nil, validate.PathedError(
					validate.Errorf(
						"target %s: command channel %s does not exist. Create it, "+
							"then set its key.",
						target.Tag, c.Name,
					),
					"targets", strconv.Itoa(i), "command", "name",
				)
			default:
				panic(errors.Newf("mqtt: unknown write command variant %T", c))
			}
		case nil:
			return nil, nil, validate.PathedError(
				validate.Errorf("the target is null"), "targets", strconv.Itoa(i),
			)
		default:
			panic(errors.Newf("mqtt: unknown write target variant %T", target))
		}
		enabled = append(enabled, tg.Variant)
	}
	if len(enabled) == 0 && noCommand > 0 {
		return nil, nil, validate.PathedError(
			validate.Errorf(
				"no enabled target of the task has a command channel. Give a "+
					"target a command channel, or configure the task from the Console.",
			),
			"targets",
		)
	}
	if len(enabled) == 0 {
		return nil, nil, validate.PathedError(
			validate.Errorf("the task has no enabled targets"), "targets",
		)
	}
	return enabled, keys, nil
}

// addTargets adds the targets of enabled to s, built from the ICDs and the command
// channels that c holds.
func (s *writeSink) addTargets(enabled []WriteTargetVariant, c write.Checker) error {
	channels := c.Channels()
	for _, variant := range enabled {
		switch target := variant.(type) {
		case PlainWriteTarget:
			built, err := newMessageTarget(target, c)
			if err != nil {
				return err
			}
			s.add(built, built.payloads.Channels()...)
		case SparkplugWriteTarget:
			key, _ := commandChannel(target)
			ch, ok := channels[key]
			if !ok {
				return errors.Wrapf(
					validate.ErrValidation,
					"target %s: channel %d does not exist", target.Tag, key,
				)
			}
			built, err := newCommandTarget(target, ch)
			if err != nil {
				return err
			}
			s.add(built, key)
		default:
			panic(errors.Newf("mqtt: unknown write target variant %T", target))
		}
	}
	return nil
}

func (f *Factory) configureEdge(
	ctx context.Context,
	t task.Task,
) (autoStarter, bool, error) {
	var cfg EdgeConfig
	if err := t.Config.Unmarshal(&cfg); err != nil {
		return nil, false, err
	}
	b, err := f.brokers.onRack(ctx, "device", cfg.Device, *t.Rack)
	if err != nil {
		return nil, cfg.AutoStart, err
	}
	node := sparkplug.NodeID{Group: cfg.Group, EdgeNode: cfg.EdgeNode}
	if err := node.Validate(); err != nil {
		return nil, cfg.AutoStart, err
	}
	keys, err := enabledTagKeys(cfg.Tags)
	if err != nil {
		return nil, cfg.AutoStart, err
	}
	channels, err := f.retrieveChannels(ctx, keys)
	if err != nil {
		return nil, cfg.AutoStart, err
	}
	edge := &edgeNode{
		ins:               f.cfg.Child(t.Key.String()),
		broker:            b.Key,
		brokers:           f.brokers,
		newClient:         f.cfg.NewClient,
		loops:             f.pool.loops,
		operationTimeout:  f.cfg.OperationTimeout,
		reconnectInterval: f.cfg.ReconnectInterval,
		command:           sparkplug.CommandTopic(node, "").String(),
		tags:              make(map[channel.Key][]publishedTag),
		byName:            make(map[string]publishedTag),
		framer:            f.cfg.Framer,
		task:              t,
		authority:         cfg.Authority,
		clock:             telem.MonoClock{Source: f.cfg.Now},
		turn:              make(chan struct{}, 1),
	}
	declared, streamKeys, err := edge.addTags(node, cfg.Tags, channels)
	if err != nil {
		return nil, cfg.AutoStart, err
	}
	edge.edge = sparkplug.NewEdge(node, declared)
	edge.seq = sparkplug.NewSequence(edge.edge)
	wt, err := driver.NewWriteTask(driver.WriteTaskConfig{
		Instrumentation: edge.ins,
		Sink:            edge,
		DB:              f.cfg.DB,
		Status:          f.cfg.Status,
		Framer:          f.cfg.Framer,
		Channel:         f.cfg.Channel,
		Channels:        streamKeys.Unique(),
		Task:            t,
		SkipHold:        f.cfg.SkipHold,
	})
	if err != nil {
		return nil, cfg.AutoStart, err
	}
	return wt, cfg.AutoStart, nil
}

// enabledTagKeys returns the channels and command channels of the enabled tags.
func enabledTagKeys(tags []EdgeTag) (channel.Keys, error) {
	var keys channel.Keys
	for _, tg := range tags {
		if tg.Disabled {
			continue
		}
		keys = append(keys, tg.Channel)
		if c, ok := tg.Command.Variant.(ChannelEdgeCommand); ok {
			keys = append(keys, c.Channel)
		}
	}
	if len(keys) == 0 {
		return nil, validate.PathedError(
			validate.Errorf("the task has no enabled tags"), "tags",
		)
	}
	return keys, nil
}

// addTags adds the enabled tags to n. It returns the tags to declare in births and the
// channels to stream.
func (n *edgeNode) addTags(
	node sparkplug.NodeID,
	tags []EdgeTag,
	channels map[channel.Key]channel.Channel,
) (declared []sparkplug.Tag, streamKeys channel.Keys, err error) {
	// commanded names the tag that writes to each command channel.
	commanded := make(map[channel.Key]string)
	for i, tg := range tags {
		if tg.Disabled {
			continue
		}
		et, tag, err := newPublishedTag(node, tg, channels)
		if err != nil {
			return nil, nil, err
		}
		if _, ok := n.byName[et.name]; ok {
			return nil, nil, validate.PathedError(
				validate.Errorf("tag %s appears more than once", et.name),
				"tags", strconv.Itoa(i), "name",
			)
		}
		if et.command != nil {
			// One command would carry two values for one sample of the channel.
			if other, ok := commanded[et.command.channel]; ok {
				return nil, nil, validate.PathedError(
					validate.Errorf(
						"tag %s and tag %s write to the same command channel %d",
						other, et.name, et.command.channel,
					),
					"tags", strconv.Itoa(i), "command", "channel",
				)
			}
			commanded[et.command.channel] = et.name
		}
		n.byName[et.name] = et
		n.tags[et.channel] = append(n.tags[et.channel], et)
		declared = append(declared, tag)
		streamKeys = append(streamKeys, et.channel)
	}
	return declared, streamKeys, nil
}

func (f *Factory) configureScan(t task.Task) (autoStarter, bool, error) {
	var cfg ScanConfig
	if err := t.Config.Unmarshal(&cfg); err != nil {
		return nil, true, err
	}
	scanCfg := driver.ScanTaskConfig[broker.Key, broker.Broker, *broker.Broker, broker.StatusDetails]{
		Instrumentation: f.cfg.Child("scan"),
		Scanner: &scanner{
			ins:              f.cfg.Instrumentation,
			pool:             f.pool,
			brokers:          f.brokers,
			rack:             *t.Rack,
			operationTimeout: f.cfg.OperationTimeout,
			newClient:        f.cfg.NewClient,
		},
		DB:                 f.cfg.DB,
		Status:             f.cfg.Status,
		Channel:            f.cfg.Channel,
		Resources:          brokerResources(f.cfg.Brokers, *t.Rack),
		ReachableMessage:   "Broker connected",
		UnreachableMessage: "Failed to reach broker",
		Task:               t,
	}
	if cfg.Rate > 0 {
		scanCfg.Interval = cfg.Rate.Period().Duration()
	}
	st, err := driver.NewScanTask(scanCfg)
	if err != nil {
		return nil, !cfg.Disabled, err
	}
	return st, !cfg.Disabled, nil
}
