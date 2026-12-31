// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
)

// readGroup holds the samples of one group of an ICD message in the records of one key.
// It has one set of channels in the writer. A group that is not stamped takes the Kafka
// timestamps of its records.
type readGroup struct {
	read.Group
	// name names the message and its record key in errors.
	name string
	// columns[i] holds the current poll's samples of channel i.
	columns []column
	// rows are the current poll's records, which columns hold in arrival order.
	rows []row
	// keys are the keys of the group's series in a frame of the current writer: the
	// index first, or else the clock that storage picked for stored channels with no
	// index. A virtual group has neither.
	keys channel.Keys
	// last is the last timestamp written, seeded with the last stored one at start.
	last telem.TimeStamp
	// replaying is true until the first record past last arrives.
	replaying bool
	// held is the time from which on only the live writer can write. It is TimeStampMax
	// before the first write. It is zero during that write, and from a write that was
	// not saved until one that is.
	held telem.TimeStamp
}

// setKeys sets the keys of a frame of g for w.
func (g *readGroup) setKeys(w *framer.Writer) {
	g.keys = g.Channels
	if clock, ok := w.Clocks()[g.TimeKey()]; ok {
		g.keys = slices.Concat(channel.Keys{clock}, g.Channels)
	}
}

// readRecord reads the records of one Kafka key as the messages of an ICD.
type readRecord struct {
	source *read.Source
	// groups[i] holds the samples of group i of source.
	groups []*readGroup
}

// readRecords are the records that a task reads.
type readRecords struct {
	// records holds the record of each record key of each topic.
	records map[string]map[string]*readRecord
	// groups holds the groups of every record.
	groups []*readGroup
}

// unseen returns each field that the task skips and that had no valid value in this
// run, with its topic and its record key, if any.
func (rs *readRecords) unseen() []string {
	var fields []string
	for topic, records := range rs.records {
		for key, rd := range records {
			from := topic
			if key != "" {
				from += ", key " + key
			}
			for _, field := range rd.source.Unseen() {
				fields = append(fields, field+" ("+from+")")
			}
		}
	}
	slices.Sort(fields)
	return fields
}

// resetUnseen forgets which fields had a valid value for unseen.
func (rs *readRecords) resetUnseen() {
	for _, records := range rs.records {
		for _, rd := range records {
			rd.source.ResetUnseen()
		}
	}
}

// recordID locates a record.
type recordID struct {
	topic     string
	partition int32
	offset    int64
}

// row is one record converted into a group's samples.
type row struct {
	ts telem.TimeStamp
	// pos is the record's position in the group's columns.
	pos int
	recordID
}

// readTask consumes topics and writes the fields of ICD messages into channels.
type readTask struct {
	*driver.Runner
	factoryCfg FactoryConfig
	task       task.Task
	cfg        ReadConfig
	// topics are the topics the task consumes: each one with an enabled record, in
	// config order.
	topics []string
	readRecords
	// scaler scales the fields of the task that use a scale.
	scaler *scale.Scaler
	// gapRecords are the same records with buffers of their own, for the filler.
	gapRecords readRecords
	// gaps holds the records of the current run that the Core did not save.
	gaps *gaps
	// writer writes every group's channels, nil once a write fails.
	writer *framer.Writer
	// client is the consumer of the current run.
	client *kgo.Client
	// skips counts the records of the current run that the task reads and skips.
	skips *driver.Skips
	// skipped holds the records of the current poll that count as skipped, so that a
	// record that loses several groups counts once.
	skipped set.Set[recordID]
	// reassigned is set when the group assigns partitions, which replay from the last
	// committed offset.
	reassigned atomic.Bool
	// disconnected is true from a connection failure until records arrive again.
	disconnected bool
	// heads is the last record of each partition the current poll read.
	heads []*kgo.Record
}

var _ driver.Task = (*readTask)(nil)

// configureRead returns the read task of t, and whether the factory starts it.
func (f *factory) configureRead(
	ctx context.Context,
	t task.Task,
) (*readTask, bool, error) {
	var cfg ReadConfig
	if err := t.Config.Unmarshal(&cfg); err != nil {
		return nil, false, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, false, err
	}
	if _, err := taskConnection(ctx, f.cfg, cfg.Device); err != nil {
		return nil, false, err
	}
	rt := &readTask{
		factoryCfg: f.cfg,
		task:       t,
		cfg:        cfg,
	}
	var err error
	if err = f.buildReadRecords(ctx, rt); err != nil {
		return nil, false, err
	}
	if rt.Runner, err = driver.NewRunner(driver.RunnerConfig{
		DB:              f.cfg.DB,
		Status:          f.cfg.Status,
		Channel:         f.cfg.Channel,
		Instrumentation: f.cfg.Instrumentation,
		Task:            t,
		Open:            rt.open,
	}); err != nil {
		return nil, false, err
	}
	for _, topic := range cfg.Topics {
		if _, ok := rt.records[topic.Name]; ok {
			rt.topics = append(rt.topics, topic.Name)
		}
	}
	return rt, cfg.AutoStart, nil
}

// buildReadRecords resolves the enabled records of the config of t against their ICDs
// and channels, once for the live side and once for the gaps. It validates that each
// group writes one even frame per record.
func (f *factory) buildReadRecords(ctx context.Context, t *readTask) error {
	enabled, err := enabledRecords(t.cfg)
	if err != nil {
		return err
	}
	return f.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		c, err := check(ctx, snap, f.reads, &t.cfg, nil, nil, nil)
		if err != nil {
			return err
		}
		t.scaler = c.Scaler()
		if t.readRecords, err = bindRecords(c, enabled); err != nil {
			return err
		}
		t.gapRecords, err = bindRecords(c, enabled)
		return err
	})
}

// bindRecords returns enabled with buffers of their own.
func bindRecords(c read.Checker, enabled []topicRecord) (readRecords, error) {
	rs := readRecords{records: make(map[string]map[string]*readRecord)}
	for _, rec := range enabled {
		keys, ok := rs.records[rec.topic]
		if !ok {
			keys = make(map[string]*readRecord)
			rs.records[rec.topic] = keys
		}
		if _, ok = keys[rec.RecordKey]; ok {
			return readRecords{}, errors.Wrapf(
				validate.ErrValidation,
				"topic %q: record key %q: claimed by more than one record",
				rec.topic, rec.RecordKey,
			)
		}
		source, err := c.Bind(rec.read)
		if err != nil {
			return readRecords{}, err
		}
		rd := newReadRecord(rec.topic, rec.ReadRecord, source)
		keys[rec.RecordKey] = rd
		rs.groups = append(rs.groups, rd.groups...)
	}
	return rs, nil
}

// topicRecord is a record of a read task, the name of its topic, and its read.
type topicRecord struct {
	topic string
	ReadRecord
	read read.Read
}

// enabledRecords returns the enabled records of cfg. It returns a validation error when
// a topic has no name, when two topics have one name, or when no record is enabled.
func enabledRecords(cfg ReadConfig) ([]topicRecord, error) {
	names := make(set.Set[string], len(cfg.Topics))
	var enabled []topicRecord
	for t, topic := range cfg.Topics {
		if topic.Name == "" {
			return nil, validate.PathedError(
				validate.Errorf("a topic has no name"),
				"topics", strconv.Itoa(t), "name",
			)
		}
		if names.Contains(topic.Name) {
			return nil, errors.Wrapf(
				validate.ErrValidation, "topic %q: listed more than once", topic.Name,
			)
		}
		names.Add(topic.Name)
		for i, rec := range topic.Records {
			if !rec.Disabled {
				enabled = append(enabled, topicRecord{
					topic:      topic.Name,
					ReadRecord: rec,
					read:       readOf(t, i, topic.Name, rec),
				})
			}
		}
	}
	if len(enabled) == 0 {
		return nil, validate.PathedError(
			validate.Errorf("at least one record must be enabled"), "topics",
		)
	}
	return enabled, nil
}

// newReadRecord returns the record of rec, a record of topic, whose documents source
// decodes.
func newReadRecord(topic string, rec ReadRecord, source *read.Source) *readRecord {
	rd := &readRecord{source: source}
	for _, g := range source.Groups() {
		rd.groups = append(rd.groups, &readGroup{
			Group: g,
			name: fmt.Sprintf(
				"message %s of key %q of topic %q", g.Message, rec.RecordKey, topic,
			),
			columns: lo.Map(g.DataTypes, func(dt telem.DataType, _ int) column {
				return newColumn(dt)
			}),
		})
	}
	return rd
}

// resetOffset maps the configured start offset onto the consumer's reset offset. A
// group without a committed offset starts there.
func resetOffset(start StartOffset) kgo.Offset {
	switch start {
	case StartOffsetEarliest:
		return kgo.NewOffset().AtStart()
	case StartOffsetNone:
		return kgo.NoResetOffset()
	case StartOffsetLatest:
		return kgo.NewOffset().AtEnd()
	default:
		panic(fmt.Sprintf("unknown start offset %q", start))
	}
}

// group returns the consumer group the task joins.
func (t *readTask) group() string {
	if t.cfg.Group != "" {
		return t.cfg.Group
	}
	return "kafka-" + t.task.Key.String()
}

// open connects the consumer and opens the writer. The run it returns consumes until
// ctx ends, then commits the marked offsets and releases both.
func (t *readTask) open(
	ctx context.Context,
) (run func(context.Context) error, err error) {
	conn, err := taskConnection(ctx, t.factoryCfg, t.cfg.Device)
	if err != nil {
		return nil, err
	}
	t.gaps = newGaps()
	cl, err := conn.open(t.consumerOpts()...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			cl.Close()
		}
	}()
	pingCtx, cancelPing := context.WithTimeout(ctx, t.factoryCfg.PingTimeout.Duration())
	defer cancelPing()
	if err = cl.Ping(pingCtx); err != nil {
		return nil, errors.Wrap(err, "connecting to cluster")
	}
	if t.cfg.StartOffset == StartOffsetNone {
		if err := t.checkCommitted(pingCtx, cl); err != nil {
			return nil, err
		}
	}
	if err := t.resetGroups(ctx); err != nil {
		return nil, err
	}
	// The writer outlives the start command, and a stop lets the run finish its write.
	wCtx, cancelWriter := context.WithCancel(context.Background())
	if t.writer, err = t.openWriter(wCtx); err != nil {
		cancelWriter()
		return nil, err
	}
	t.client = cl
	t.skips = driver.NewSkips("record", t.factoryCfg.SkipHold.Duration())
	t.skipped = make(set.Set[recordID])
	t.disconnected = false
	t.scaler.Reset()
	t.resetUnseen()
	return func(ctx context.Context) error {
		defer cancelWriter()
		return t.consumeAndFill(ctx)
	}, nil
}

// consumeAndFill reads new records, and fills the gaps beside that, until ctx ends or a
// read fails. It then closes the client and the writer.
func (t *readTask) consumeAndFill(ctx context.Context) (err error) {
	defer func() {
		err = errors.Combine(err, errors.Combine(t.closeClient(), t.closeWriter()))
	}()
	if !t.cfg.DataSavingDisabled {
		sCtx, stop := signal.WithCancel(
			ctx, signal.WithInstrumentation(t.factoryCfg.Instrumentation),
		)
		defer func() {
			stop()
			err = errors.Combine(err, sCtx.Wait())
		}()
		sCtx.Go(newFiller(t).run, signal.RecoverWithErrOnPanic())
	}
	return t.consume(ctx)
}

// consumerOpts returns the client options of the consumer.
func (t *readTask) consumerOpts() []kgo.Opt {
	return []kgo.Opt{
		kgo.ConsumerGroup(t.group()),
		kgo.ConsumeTopics(t.topics...),
		kgo.ConsumeResetOffset(resetOffset(t.cfg.StartOffset)),
		kgo.AutoCommitMarks(),
		kgo.FetchMaxWait(t.factoryCfg.FetchMaxWait.Duration()),
		kgo.MetadataMinAge(t.factoryCfg.MetadataMinAge.Duration()),
		// A poll reports a lost cluster, and Close returns without one, only once the
		// client stops its retries, which takes up to 45 s by default.
		kgo.RetryTimeout(t.factoryCfg.PingTimeout.Duration()),
		kgo.OnPartitionsAssigned(
			func(context.Context, *kgo.Client, map[string][]int32) {
				t.reassigned.Store(true)
			},
		),
		// The commits of the client itself and at a revoke use this context.
		kgo.WithContext(t.gaps.commitContext(context.Background())),
		kgo.OnOffsetsFetched(
			func(_ context.Context, _ *kgo.Client, res *kmsg.OffsetFetchResponse) error {
				t.gaps.restore(res)
				return nil
			},
		),
	}
}

// resetGroups loads the last stored timestamp of each group with a time, which replays
// until a record passes it.
func (t *readTask) resetGroups(ctx context.Context) error {
	for _, g := range t.groups {
		g.last = 0
		g.replaying = false
		g.held = telem.TimeStampMax
		if g.Virtual {
			continue
		}
		last, err := driver.LastStored(ctx, t.factoryCfg.Framer, g.Channels...)
		if err != nil {
			return err
		}
		g.last, g.replaying = last, true
	}
	return nil
}

// checkCommitted fails when the consumer group has no committed offset on a partition
// of a topic of the task. A group the cluster has never seen has none on any partition.
func (t *readTask) checkCommitted(ctx context.Context, cl *kgo.Client) error {
	resp, err := kadm.NewClient(cl).FetchOffsetsForTopics(ctx, t.group(), t.topics...)
	if errors.Is(err, kerr.GroupIDNotFound) {
		return errors.Newf(
			"consumer group %q has no committed offset on topic %q",
			t.group(), t.topics[0],
		)
	}
	if err != nil {
		return errors.Wrap(err, "fetching committed offsets")
	}
	missing := make(map[string][]int32)
	resp.Each(func(o kadm.OffsetResponse) {
		if o.At < 0 {
			missing[o.Topic] = append(missing[o.Topic], o.Partition)
		}
	})
	for _, topic := range t.topics {
		if partitions := missing[topic]; len(partitions) > 0 {
			slices.Sort(partitions)
			return errors.Newf(
				"consumer group %q has no committed offset on partitions %v of topic %q",
				t.group(),
				partitions,
				topic,
			)
		}
	}
	return nil
}

// closeWriter releases the task's channels.
func (t *readTask) closeWriter() error {
	if t.writer == nil {
		return nil
	}
	err := t.writer.Close()
	t.writer = nil
	return err
}

// closeClient commits the marked offsets and closes the consumer.
func (t *readTask) closeClient() (err error) {
	ctx, cancel := context.WithTimeout(
		context.Background(), t.factoryCfg.PingTimeout.Duration(),
	)
	defer cancel()
	err = t.client.CommitMarkedOffsets(t.gaps.commitContext(ctx))
	t.client.Close()
	return err
}

// writerConfig returns what the live writer and the writers of the gaps share.
func (t *readTask) writerConfig() framer.WriterConfig {
	return framer.WriterConfig{
		ControlSubject: control.Subject{
			Name:   t.task.Name,
			Source: framer.SubjectReference(t.task.ResourceID()),
		},
		Sync:              new(true),
		ErrOnUnauthorized: new(true),
		// The offsets commit once Write returns, so the index must persist every
		// commit before then or a crash loses samples Kafka will not replay.
		AutoIndexPersistInterval: framer.AlwaysIndexPersistOnAutoCommit,
	}
}

// openWriter opens one writer over the channels of every group, and sets the frame keys
// of each group.
func (t *readTask) openWriter(ctx context.Context) (*framer.Writer, error) {
	cfg := t.writerConfig()
	for _, g := range t.groups {
		cfg.Keys = append(cfg.Keys, g.Channels...)
		if !g.Virtual {
			cfg.TimeGroups = append(cfg.TimeGroups, g.Channels)
		}
	}
	cfg.Mode = framer.WriterModePersistStream
	if t.cfg.DataSavingDisabled {
		cfg.Mode = framer.WriterModeStreamOnly
	}
	w, err := t.factoryCfg.Framer.OpenWriter(ctx, cfg)
	if err != nil {
		return nil, err
	}
	for _, g := range t.groups {
		g.setKeys(w)
	}
	return w, nil
}

// consume polls the topics until ctx ends. A connection failure sets a warning status
// while the consumer retries. Any other fetch failure or a write failure ends the run.
func (t *readTask) consume(ctx context.Context) error {
	t.ShowScaling(ctx, t.scaler)
	for {
		fetches := t.poll(ctx)
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		var fatal, transient error
		fetches.EachError(func(topic string, partition int32, err error) {
			// The deadline of poll ends a quiet poll, and is no failure.
			if errors.Is(err, context.DeadlineExceeded) {
				return
			}
			// franz-go reports an error of the whole consumer, such as a failed group
			// join, with no topic.
			if topic == "" {
				err = errors.Wrapf(err, "consuming %s", strings.Join(t.topics, ", "))
			} else {
				err = errors.Wrapf(err, "fetching %s/%d", topic, partition)
			}
			if isConnectionErr(err) {
				transient = cmp.Or(transient, err)
			} else {
				fatal = cmp.Or(fatal, err)
			}
		})
		if fatal != nil {
			return fatal
		}
		if transient != nil && !t.disconnected {
			t.disconnected = true
			t.Report(ctx, "", driver.Warning{
				Message: "Lost connection to cluster",
				Description: transient.Error() +
					". The task retries until the cluster is reachable.",
			}.Degraded())
		}
		// The skip report of the batch replaces the connection warning.
		if transient == nil && fetches.NumRecords() > 0 {
			t.disconnected = false
		}
		if err := t.process(ctx, fetches); err != nil {
			return err
		}
	}
}

// poll returns the next records. It returns early with a deadline error when the skip
// warning must change.
func (t *readTask) poll(ctx context.Context) kgo.Fetches {
	if deadline, ok := t.skips.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	return t.client.PollFetches(ctx)
}

// unavailable are the broker errors for a broker or coordinator that is down or
// moving.
var unavailable = []error{
	kerr.BrokerNotAvailable,
	kerr.CoordinatorLoadInProgress,
	kerr.CoordinatorNotAvailable,
	kerr.LeaderNotAvailable,
	kerr.NetworkException,
	kerr.NotCoordinator,
	kerr.NotLeaderForPartition,
	kerr.RequestTimedOut,
}

// isConnectionErr reports whether err is a failure to reach the cluster, which the
// consumer retries on its own.
func isConnectionErr(err error) bool {
	_, op := errors.AsType[*net.OpError](err)
	return op ||
		errors.Is(err, io.EOF) ||
		kgo.IsRetryableBrokerErr(err) ||
		slices.ContainsFunc(
			unavailable,
			func(u error) bool { return errors.Is(err, u) },
		)
}

// process writes the records of one poll and marks them for commit once every
// group's write is acknowledged.
func (t *readTask) process(ctx context.Context, fetches kgo.Fetches) error {
	if t.reassigned.Swap(false) {
		for _, g := range t.groups {
			g.replaying = !g.Virtual
		}
	}
	for _, g := range t.groups {
		g.reset()
	}
	clear(t.skipped)
	t.heads = t.heads[:0]
	// The records hold their batch buffers, which an idle task must not keep.
	defer func() { clear(t.heads) }()
	fetches.EachPartition(func(p kgo.FetchTopicPartition) {
		for _, rec := range p.Records {
			if t.convert(rec, t.skip) {
				t.skips.Read()
			}
		}
		if len(p.Records) > 0 {
			t.heads = append(t.heads, p.Records[len(p.Records)-1])
		}
	})
	keys, size := t.keepGroups()
	t.reportSkips(ctx, time.Now())
	t.ShowScaling(ctx, t.scaler)
	t.ShowUnseen(ctx, t.unseen())
	if keys > 0 {
		if _, err := t.writer.Write(t.frame(keys, size)); err != nil {
			// A failed write closes the writer, and err holds its close error.
			t.writer = nil
			return errors.Wrap(err, "writing records")
		}
		// The gap must be known before the offset after it can commit.
		if t.writer.Unsaved() {
			t.gaps.unsaved(t.groups)
		} else {
			t.gaps.saved(t.groups)
		}
	}
	t.client.MarkCommitRecords(t.heads...)
	return nil
}

// keepGroups keeps the rows of the current poll to write, and returns the count of
// their series and the size of their samples. A first write holds all time of its group
// while it is in flight.
func (t *readTask) keepGroups() (keys, size int) {
	t.gaps.mu.Lock()
	defer t.gaps.mu.Unlock()
	for _, g := range t.groups {
		t.keep(g)
		if len(g.rows) == 0 {
			continue
		}
		keys += len(g.keys)
		size += g.size()
		if g.held == telem.TimeStampMax {
			g.held = 0
		}
	}
	return keys, size
}

// frame builds the frame of the current poll out of one allocation of series data. The
// relay reads a frame after Write returns, so nothing in it can be reused.
func (t *readTask) frame(keyCount, size int) frame.Frame {
	keys := make(channel.Keys, 0, keyCount)
	series := make([]telem.Series, 0, keyCount)
	data := make([]byte, 0, size)
	for _, g := range t.groups {
		if len(g.rows) > 0 {
			keys = append(keys, g.keys...)
			series, data = g.appendSeries(series, data)
		}
	}
	return frame.NewMulti(keys, series)
}

// convert decodes rec into the samples of the groups of its message, and returns false
// when no record of rs has its key. It calls skip with the reason when rec does not
// decode. A group that loses a field leaves nothing in that group.
func (rs *readRecords) convert(rec *kgo.Record, skip func(row, string)) bool {
	keys := rs.records[rec.Topic]
	rd, ok := keys[string(rec.Key)]
	if !ok {
		if rd, ok = keys[""]; !ok {
			return false
		}
	}
	r := row{
		ts:        telem.NewTimeStamp(rec.Timestamp),
		topic:     rec.Topic,
		partition: rec.Partition,
		offset:    rec.Offset,
	}
	samples, ok, err := rd.source.Decode(rec.Value)
	if err != nil {
		skip(r, "Record value: "+task.ErrorText(err))
	} else if !ok {
		skip(r, "Record value matches no message")
	}
	for _, s := range samples {
		g := rd.groups[s.Group]
		gr := r
		gr.pos = len(g.rows)
		for i, data := range s.Data {
			g.columns[i].append(data)
		}
		if g.Stamped {
			gr.ts = s.Stamp
		}
		g.rows = append(g.rows, gr)
	}
	return true
}

// keep sorts the group's rows by timestamp and drops the replay. A group with a time
// drops a regression with a status. Kafka timestamps only count milliseconds, so a row
// in the millisecond of the last Kafka stamp moves to a nanosecond past the last
// written one.
func (t *readTask) keep(g *readGroup) {
	slices.SortStableFunc(g.rows, func(a, b row) int { return cmp.Compare(a.ts, b.ts) })
	kept := g.rows[:0]
	for _, r := range g.rows {
		if r.ts <= g.last {
			if g.replaying {
				continue
			}
			tie := !g.Stamped &&
				r.ts/telem.MillisecondTS == g.last/telem.MillisecondTS
			if !g.Virtual && !tie {
				t.skip(r, fmt.Sprintf(
					"Record stamped %s is not after the last written %s for %s",
					r.ts, g.last, g.name,
				))
				continue
			}
			r.ts = g.last + 1
		}
		g.replaying = false
		g.last = r.ts
		kept = append(kept, r)
	}
	g.rows = kept
}

func (g *readGroup) reset() {
	g.rows = g.rows[:0]
	for i := range g.columns {
		g.columns[i].reset()
	}
}

func (g *readGroup) size() int {
	var n int
	if !g.Virtual {
		n = len(g.rows) * int(telem.TimestampT.Density())
	}
	for i := range g.columns {
		n += g.columns[i].size(g.rows)
	}
	return n
}

// appendSeries appends a series per group key to series. Their data is appended to
// data, and each series is capped so that an append to it cannot reach the next one.
func (g *readGroup) appendSeries(
	series []telem.Series,
	data []byte,
) ([]telem.Series, []byte) {
	if !g.Virtual {
		start := len(data)
		for _, r := range g.rows {
			data = telem.ByteOrder.AppendUint64(data, uint64(r.ts))
		}
		series = append(series, telem.Series{
			DataType: telem.TimestampT,
			Data:     data[start:len(data):len(data)],
		})
	}
	for i := range g.columns {
		start := len(data)
		for _, r := range g.rows {
			data = append(data, g.columns[i].sample(r.pos)...)
		}
		series = append(series, telem.Series{
			DataType: g.columns[i].dataType,
			Data:     data[start:len(data):len(data)],
		})
	}
	return series, data
}

// skip counts the record of r as skipped, once in a poll. reason says why.
func (t *readTask) skip(r row, reason string) {
	if t.skipped.Contains(r.recordID) {
		return
	}
	t.skipped.Add(r.recordID)
	t.skips.Skip(time.Now(), fmt.Sprintf(
		"%s (topic %s, partition %d, offset %d).",
		reason,
		r.topic,
		r.partition,
		r.offset,
	))
}

// reportSkips writes the skip warning at now, or clears it once it expires. It writes
// nothing while the connection warning shows.
func (t *readTask) reportSkips(ctx context.Context, now time.Time) {
	w := t.skips.Warning(now)
	if t.disconnected {
		return
	}
	var err error
	if w != nil {
		err = w.Degraded()
	}
	t.Report(ctx, "", err)
}
