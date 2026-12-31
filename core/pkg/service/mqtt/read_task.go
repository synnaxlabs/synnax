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
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/sparkplug"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// degradedHold is how long a read task shows a warning after it last lost data.
const degradedHold = 5 * time.Second

// qosLevel returns the MQTT quality of service level of q. It returns an error that
// wraps validate.ErrValidation for an unknown q.
func qosLevel(q QoS) (byte, error) {
	switch q {
	case QoSAtMostOnce:
		return 0, nil
	case QoSAtLeastOnce:
		return 1, nil
	case QoSExactlyOnce:
		return 2, nil
	default:
		return 0, validate.Errorf("unknown QoS %q", q)
	}
}

// validateTopic checks a topic that a task subscribes or publishes to. A task names
// one topic, so that a message maps to one set of channels.
func validateTopic(topic string) error {
	if topic == "" {
		return validate.Errorf("the topic is empty")
	}
	if strings.ContainsAny(topic, "+#") {
		return errors.Wrapf(
			validate.ErrValidation,
			"topic %s: must not hold the wildcards + or #", topic,
		)
	}
	return nil
}

// topicSubscription is a topic that a read task subscribes to.
type topicSubscription struct {
	topic           string
	qos             byte
	retainedIgnored bool
}

// readTopic reads the topic of one plain entry, whose documents are each one of several
// ICD messages.
type readTopic struct {
	topicSubscription
	source *read.Source
	groups []read.Group
}

// newReadTopic validates entry, whose documents source decodes.
func newReadTopic(entry PlainReadEntry, source *read.Source) (*readTopic, error) {
	qos, err := qosLevel(entry.Qos)
	if err != nil {
		return nil, err
	}
	t := &readTopic{
		topic:           entry.Topic,
		qos:             qos,
		retainedIgnored: entry.RetainedIgnored,
		source:          source,
		groups:          source.Groups(),
	}
	if err := validateTopic(entry.Topic); err != nil {
		return nil, err
	}
	return t, nil
}

// convert reads payload as the message whose match rule it meets, and returns a sample
// for each group whose fields decode. An error that names a field comes with the
// samples of the other groups.
func (t *readTopic) convert(payload []byte) ([]read.Sample, error) {
	samples, ok, err := t.source.Decode(payload)
	if err == nil && !ok {
		err = errors.New("the payload matches no message")
	}
	return samples, err
}

// batch gathers the samples of many messages into one frame, with one series for each
// channel. It keeps its buffers from one frame to the next.
type batch struct {
	// ended holds the clocks whose domains end after the samples of the batch. The
	// batch takes no more samples once it holds any.
	ended channel.Keys
	// at is the position in staged of each channel that the batch has held.
	at     map[channel.Key]int
	staged []stagedSeries
	// order holds the positions in staged of the channels with samples, in the order
	// of their first samples.
	order []int
}

// stagedSeries holds the samples of one channel until the batch builds its frame.
type stagedSeries struct {
	key      channel.Key
	dataType telem.DataType
	data     []byte
	// held is true when data holds samples of the current frame.
	held bool
}

// append adds data, samples of the data type dt, to the series of key.
func (b *batch) append(key channel.Key, dt telem.DataType, data []byte) {
	i, ok := b.at[key]
	if !ok {
		if b.at == nil {
			b.at = make(map[channel.Key]int)
		}
		i, b.at[key] = len(b.staged), len(b.staged)
		b.staged = append(b.staged, stagedSeries{key: key})
	}
	s := &b.staged[i]
	if !s.held {
		s.dataType, s.held = dt, true
		b.order = append(b.order, i)
	}
	s.data = append(s.data, data...)
}

// result returns the batch, and empties it.
func (b *batch) result() driver.Batch {
	res := driver.Batch{EndDomains: b.ended, Frame: b.frame()}
	*b = batch{at: b.at, staged: b.staged, order: b.order[:0]}
	return res
}

// frame returns the samples of the batch in one frame, which holds the data of all of
// its series in one allocation.
func (b *batch) frame() frame.Frame {
	if len(b.order) == 0 {
		return frame.Frame{}
	}
	size := 0
	for _, i := range b.order {
		size += len(b.staged[i].data)
	}
	var (
		keys   = make(channel.Keys, len(b.order))
		series = make([]telem.Series, len(b.order))
		data   = make([]byte, size)
		start  = 0
	)
	for j, i := range b.order {
		s := &b.staged[i]
		end := start + copy(data[start:], s.data)
		keys[j] = s.key
		series[j] = telem.Series{DataType: s.dataType, Data: data[start:end:end]}
		start = end
		s.data, s.held = s.data[:0], false
	}
	return frame.NewMulti(keys, series)
}

// readSource is the driver.Source of an MQTT read task.
type readSource struct {
	pool   *pool
	topics map[string]*readTopic
	// tags holds the Sparkplug B tags of the task.
	tags map[tagID]readTag
	// lastStamp is the last timestamp of each group and tag with a time, stored or
	// written by any run, by its time key.
	lastStamp map[channel.Key]telem.TimeStamp
	framer    *framer.Service
	// stored holds the channels that each run reads the last stored time of, by time
	// key. Empty when the task saves no data.
	stored map[channel.Key]channel.Keys
	// subject identifies the task to the writers of its historical values.
	subject control.Subject
	ins     alamos.Instrumentation
	// broker is the key of the broker.
	broker    broker.Key
	queueSize int
	// birthGrace is how long an edge node has to publish a birth before it is offline.
	birthGrace time.Duration
	// skipHold is how long the task warns after it last skips a message.
	skipHold time.Duration
}

var _ driver.Source = (*readSource)(nil)

// unseen returns each field that the task skips and that had no valid value in this
// run, with its topic.
func (s *readSource) unseen() []string {
	var fields []string
	for name, t := range s.topics {
		for _, field := range t.source.Unseen() {
			fields = append(fields, field+" ("+name+")")
		}
	}
	slices.Sort(fields)
	return fields
}

// Open implements driver.Source.
func (s *readSource) Open(ctx context.Context) (driver.Reader, error) {
	if err := s.seed(ctx); err != nil {
		return nil, err
	}
	a, err := s.pool.attach(ctx, s.broker, s.queueSize)
	if err != nil {
		return nil, err
	}
	r := &reader{
		readSource: s,
		attachment: a,
		skips:      driver.NewSkips("message", s.skipHold),
		awaited:    make(map[tagScope]time.Time),
		offline:    make(set.Set[tagScope]),
	}
	if err = r.subscribe(ctx); err != nil {
		s.pool.release(s.broker, a)
		return nil, err
	}
	r.history = newHistory(s)
	for _, t := range s.topics {
		t.source.ResetUnseen()
	}
	return r, nil
}

// seed raises lastStamp to the last timestamp stored for each time key. After a
// restart, the broker repeats values that Cesium holds, and Cesium rejects a write
// inside stored data.
func (s *readSource) seed(ctx context.Context) error {
	for key, keys := range s.stored {
		last, err := driver.LastStored(ctx, s.framer, keys...)
		if err != nil {
			return err
		}
		s.lastStamp[key] = max(s.lastStamp[key], last)
	}
	return nil
}

// reader is the driver.Reader of one run of an MQTT read task.
type reader struct {
	*readSource
	attachment *attachment
	history    *history
	// clocks holds the clock that storage picked for each stored channel with no index
	// channel.
	clocks framer.PickedClocks
	// held is a birth that waits for the next Read, since the domains that it ends
	// must end before its samples and after the samples of the last batch.
	held *message
	// awaited holds the edge nodes and devices that must publish a birth, each with the
	// time it has until.
	awaited map[tagScope]time.Time
	// offline holds the edge nodes and devices with no valid birth, and offlineErr
	// the warning that names them.
	offline    set.Set[tagScope]
	offlineErr error
	// skips counts the messages on plain topics that the task reads and skips.
	skips *driver.Skips
	// batch holds the samples of the next Read.
	batch batch
	// sample and raw are scratch space for the sample of a Sparkplug B metric, and for
	// its raw reading.
	sample, raw []byte
	// degraded is the other data loss that the task currently warns about.
	degraded struct {
		err   error
		until time.Time
	}
	// dropped is the drop count of the attachment that was last reported.
	dropped uint64
	// session is the session of the connection that awaited and offline belong to.
	session uint64
}

var _ driver.Reader = (*reader)(nil)

// Start implements driver.Reader.
func (r *reader) Start(clocks framer.PickedClocks) { r.clocks = clocks }

func (r *reader) subscribe(ctx context.Context) error {
	if err := r.attachment.settle(ctx); err != nil {
		return err
	}
	for _, t := range r.topics {
		sub := t.topicSubscription
		if err := r.attachment.subscribe(ctx, sub.topic, sub.qos); err != nil {
			return err
		}
	}
	nodes := make(set.Set[sparkplug.NodeID])
	for id := range r.tags {
		nodes.Add(id.node)
	}
	for node := range nodes {
		if err := r.attachment.follow(ctx, node); err != nil {
			return err
		}
	}
	return nil
}

// await gives every edge node of the task the time of birthGrace to publish a birth.
// A new session of the connection has missed the last birth of each one.
func (r *reader) await(now time.Time) {
	r.awaited = make(map[tagScope]time.Time)
	until := now.Add(r.birthGrace)
	for id := range r.tags {
		r.awaited[tagScope{node: id.node}] = until
	}
}

// awaitDevices gives each device of node that the task reads the time of birthGrace to
// publish a birth. A new session of an edge node needs a new birth of each device.
func (r *reader) awaitDevices(now time.Time, node sparkplug.NodeID) {
	until := now.Add(r.birthGrace)
	for id := range r.tags {
		if id.node == node && id.device != "" {
			r.awaited[id.tagScope] = until
		}
	}
}

// Close implements driver.Reader. The task calls it after it closes its writer, which
// frees the task to write the historical values that wait for a live value.
func (r *reader) Close() error {
	r.pool.release(r.broker, r.attachment)
	return r.history.close()
}

// next returns the held message, or else the next message on the queue.
func (r *reader) next(ctx context.Context) (message, error) {
	if r.held != nil {
		msg := *r.held
		r.held = nil
		return msg, nil
	}
	return r.attachment.next(ctx)
}

// Read implements driver.Reader. It returns every message that waits on the queue, up
// to the size of the queue, in one batch.
func (r *reader) Read(ctx context.Context) (driver.Batch, error) {
	waitCtx := ctx
	if deadline, ok := r.deadline(); ok {
		// The deadline wakes a quiet task, so that it can change its warning.
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	msg, err := r.next(waitCtx)
	now := time.Now()
	if err != nil {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			r.expire(now)
			return driver.Batch{}, r.health(now)
		}
		return driver.Batch{}, err
	}
	b := &r.batch
	r.apply(now, msg, b)
	for range r.queueSize - 1 {
		if len(b.ended) > 0 {
			break
		}
		msg, ok := r.attachment.poll()
		if !ok {
			break
		}
		r.apply(now, msg, b)
	}
	if dropped := r.attachment.dropped.Load(); dropped != r.dropped {
		r.dropped = dropped
		r.degrade(now, errors.New(
			"messages arrive faster than the task can write them, and the oldest "+
				"are dropped",
		))
	}
	r.expire(now)
	return b.result(), r.health(now)
}

// apply adds the samples of msg to b. The first message of a new session awaits the
// births of that session, also when it is itself a birth.
func (r *reader) apply(now time.Time, msg message, b *batch) {
	if msg.session > r.session {
		r.session = msg.session
		r.await(now)
	}
	switch {
	case msg.sparkplug != nil:
		r.convertEvent(now, msg, b)
	case msg.topic != "":
		r.convert(now, msg, b)
	}
}

// deadline returns the next time at which the warning of the task changes, or its
// historical values need attention, with no message.
func (r *reader) deadline() (deadline time.Time, ok bool) {
	if r.degraded.err != nil {
		deadline, ok = r.degraded.until, true
	}
	if until, due := r.skips.Deadline(); due && (!ok || until.Before(deadline)) {
		deadline, ok = until, true
	}
	for _, until := range r.awaited {
		if !ok || until.Before(deadline) {
			deadline, ok = until, true
		}
	}
	if until, due := r.history.deadline(time.Now()); due &&
		(!ok || until.Before(deadline)) {
		deadline, ok = until, true
	}
	return deadline, ok
}

// expire ends the warning of a data loss that is over, takes the edge nodes and devices
// that gave no birth in time as offline, and moves the historical values along.
func (r *reader) expire(now time.Time) {
	if r.degraded.err != nil && !now.Before(r.degraded.until) {
		r.degraded.err = nil
	}
	if err := r.history.tick(now); err != nil {
		r.degrade(now, err)
	}
	expired := false
	for scope, until := range r.awaited {
		if !now.Before(until) {
			r.offline.Add(scope)
			delete(r.awaited, scope)
			expired = true
		}
	}
	if expired {
		r.refreshOffline()
	}
}

// health returns the warning of the task at now, or nil for a task with none.
func (r *reader) health(now time.Time) error {
	skipped := r.skips.Warning(now)
	if r.degraded.err != nil {
		return r.degraded.err
	}
	if skipped != nil {
		return skipped.Degraded()
	}
	return r.offlineErr
}

// refreshOffline rebuilds the offline warning after r.offline changes.
func (r *reader) refreshOffline() {
	if len(r.offline) == 0 {
		r.offlineErr = nil
		return
	}
	scopes := make([]string, 0, len(r.offline))
	for scope := range r.offline {
		scopes = append(scopes, scope.String())
	}
	slices.Sort(scopes)
	r.offlineErr = errors.Mark(
		errors.Newf("%s is offline", strings.Join(scopes, ", ")), driver.ErrDegraded,
	)
}

// degrade starts or extends the warning of the task. The warning keeps its first
// text for as long as it lasts, so that a burst of losses writes one status.
func (r *reader) degrade(now time.Time, err error) {
	if r.degraded.err == nil {
		r.degraded.err = errors.Mark(err, driver.ErrDegraded)
	}
	r.degraded.until = now.Add(degradedHold)
}

// convert adds the samples of msg to b. A message that carries nothing to write adds
// none.
func (r *reader) convert(now time.Time, msg message, b *batch) {
	t, ok := r.topics[msg.topic]
	if !ok {
		return
	}
	sub := t.topicSubscription
	if msg.retained && sub.retainedIgnored {
		return
	}
	r.skips.Read()
	samples, err := t.convert(msg.payload)
	// reason is why the message lost a group, and the message counts as one skip.
	var reason string
	if err != nil {
		reason = task.ErrorText(err)
	}
	// Storage takes timestamps in rising order only. A stale stamp marks a repeat of a
	// message, such as a QoS 1 redelivery, so none of its groups write. A retained
	// message repeats a value that the task may have, so a stale one is no loss.
	if r.repeats(t, samples) {
		if !msg.retained && reason == "" {
			reason = staleReason
		}
		samples = nil
	}
	for _, s := range samples {
		g := t.groups[s.Group]
		if key := g.TimeKey(); key != 0 {
			stamp := msg.received
			if g.Stamped {
				stamp = s.Stamp
			}
			if stamp <= r.lastStamp[key] {
				if !msg.retained && reason == "" {
					reason = staleReason
				}
				continue
			}
			r.lastStamp[key] = stamp
			var data [8]byte
			b.append(
				r.clocks[key],
				telem.TimestampT,
				telem.ByteOrder.AppendUint64(data[:0], uint64(stamp)),
			)
		}
		for i, key := range g.Channels {
			b.append(key, g.DataTypes[i], s.Data[i])
		}
	}
	if reason != "" {
		r.skips.Skip(now, fmt.Sprintf("Message on topic %s: %s", sub.topic, reason))
	}
}

// staleReason is the skip reason of a timestamp that is not after the last one.
const staleReason = "its timestamp is not after the last one written"

// repeats reports whether a stamped group of samples is not after its last timestamp.
func (r *reader) repeats(t *readTopic, samples []read.Sample) bool {
	return slices.ContainsFunc(samples, func(s read.Sample) bool {
		g := t.groups[s.Group]
		return g.Stamped && s.Stamp <= r.lastStamp[g.TimeKey()]
	})
}

// convertEvent applies one Sparkplug B message: a birth or a death changes which edge
// nodes are offline, a lost birth gives the edge node the time of birthGrace to publish
// a new one, and the values of the tags of the task go into b. A death ends the domains
// of its tags, and so does a birth that starts a new session, for a death that went
// missing. A message of an older session gives its values only, since a new session can
// reach the reader before the messages queued in the old one.
func (r *reader) convertEvent(now time.Time, msg message, b *batch) {
	ev := msg.sparkplug
	current := msg.session == r.session
	if ev.BirthLost {
		if node := (tagScope{node: ev.Node}); current && r.reads(node) {
			r.awaited[node] = now.Add(r.birthGrace)
		}
		return
	}
	scope := tagScope{node: ev.Node, device: ev.Device}
	birth := false
	switch ev.Type {
	case sparkplug.NDeath, sparkplug.DDeath:
		if current && r.reads(scope) {
			r.offline.Add(scope)
			r.refreshOffline()
			b.ended = r.endDomains(scope)
		}
		return
	case sparkplug.NBirth, sparkplug.DBirth:
		birth = true
		if current {
			if ev.NewSession {
				if b.ended = r.endDomains(scope); len(b.ended) > 0 {
					r.held = &msg
					return
				}
			}
			delete(r.awaited, scope)
			delete(r.offline, scope)
			if ev.Type == sparkplug.NBirth {
				r.awaitDevices(now, ev.Node)
			}
			r.refreshOffline()
			r.checkBirth(now, scope, ev.Metrics)
		}
	case sparkplug.NData,
		sparkplug.DData,
		sparkplug.NCmd,
		sparkplug.DCmd,
		sparkplug.State:
	default:
		panic("unexpected " + string(ev.Type) + " event")
	}
	for _, m := range ev.Metrics {
		r.appendMetric(now, msg.received, scope, m, birth, b)
	}
}

// appendMetric puts the value of m into b when m is a tag of the task in scope.
// received is the time that the message of m arrived.
func (r *reader) appendMetric(
	now time.Time,
	received telem.TimeStamp,
	scope tagScope,
	m sparkplug.Metric,
	birth bool,
	b *batch,
) {
	t, ok := r.tags[tagID{tagScope: scope, name: m.Name}]
	if !ok || m.Value == nil {
		return
	}
	data, err := t.appendSample(r.sample[:0], m.Value)
	if err != nil {
		r.degrade(now, errors.Wrapf(err, "rejected a value of %s", t))
		return
	}
	r.sample = data
	if t.raw != nil {
		raw, err := sparkplug.AppendSample(r.raw[:0], t.raw.dataType, m.Value)
		if err != nil {
			r.degrade(now, errors.Wrapf(err, "rejected a raw reading of %s", t))
			return
		}
		r.raw = raw
	}
	if m.Historical {
		// The history keeps the samples until it writes them.
		v := historicalValue{stamp: m.Timestamp, data: bytes.Clone(data)}
		if t.raw != nil {
			v.raw = bytes.Clone(r.raw)
		}
		if err = r.history.add(now, t, v); err != nil {
			r.degrade(now, err)
		}
		return
	}
	if t.timeKey() != 0 && !r.appendTime(now, received, t, m, birth, b) {
		return
	}
	b.append(t.channel, t.dataType, data)
	if t.raw != nil {
		b.append(t.raw.channel, t.raw.dataType, r.raw)
	}
}

// appendTime puts the timestamp of m into the times of t in b. It returns false when it
// rejects a timestamp that is not after the last one written.
func (r *reader) appendTime(
	now time.Time,
	received telem.TimeStamp,
	t readTag,
	m sparkplug.Metric,
	birth bool,
	b *batch,
) bool {
	key, stamp := t.timeKey(), m.Timestamp
	if stamp == 0 {
		stamp = received
	}
	// Storage takes timestamps in rising order only. A birth repeats values that the
	// task may have, so a stale one is no loss.
	if stamp <= r.lastStamp[key] {
		if !birth {
			r.degrade(now, errors.Newf(
				"rejected a value of %s: its timestamp is not after the last one written",
				t,
			))
		}
		return false
	}
	r.lastStamp[key] = stamp
	if err := r.history.live(now, key, stamp); err != nil {
		r.degrade(now, err)
	}
	var data [8]byte
	b.append(
		r.clocks[key],
		telem.TimestampT,
		telem.ByteOrder.AppendUint64(data[:0], uint64(stamp)),
	)
	return true
}

// reads reports whether the task has a tag in scope, or, for an edge node, in one of
// its devices.
func (r *reader) reads(scope tagScope) bool {
	for id := range r.tags {
		if scope.holds(id) {
			return true
		}
	}
	return false
}

// endDomains opens a gap for each tag in scope and returns the clocks that end a
// domain.
func (r *reader) endDomains(scope tagScope) channel.Keys {
	var ended channel.Keys
	for id, t := range r.tags {
		key := t.timeKey()
		if scope.holds(id) && r.history.end(key, r.lastStamp[key]) {
			ended = append(ended, r.clocks[key])
		}
	}
	return ended
}

// checkBirth warns about the tags of the task that the birth of scope did not declare.
func (r *reader) checkBirth(
	now time.Time,
	scope tagScope,
	metrics []sparkplug.Metric,
) {
	declared := make(set.Set[string], len(metrics))
	for _, m := range metrics {
		declared.Add(m.Name)
	}
	for id := range r.tags {
		if id.tagScope != scope {
			continue
		}
		if !declared.Contains(id.name) {
			r.degrade(now, errors.Newf("%s is not in the birth of its %s", id, scope))
		}
	}
}
