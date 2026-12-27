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
	"slices"
	"time"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
	"go.uber.org/zap"
)

const (
	// fillRetryMin and fillRetryMax bound the wait after a pass that failed. The wait
	// doubles with each failure.
	fillRetryMin = 100 * time.Millisecond
	fillRetryMax = time.Minute
	// fillWarnAfter is the wait from which a task warns that its passes fail.
	fillWarnAfter = 10 * time.Second
	// fillPollTimeout ends a pass that gets no record. The next one asks for the oldest
	// records again.
	fillPollTimeout = 30 * time.Second
	// fillFetchBytes bounds one fetch from a broker, so that a pass holds few records.
	fillFetchBytes = 8 << 20
)

// missedGroup saves the missed records of one group of a read task.
type missedGroup struct {
	*readGroup
	// live is the same group on the live side.
	live *readGroup
	// writer stores the current stretch of rows, up to last. It is nil between two
	// stretches.
	writer *framer.Writer
	// waits is true once a row cannot be saved in the current pass. The later rows then
	// wait too, since a group is saved in time order.
	waits bool
}

// filler saves the records of the gaps of a read task: it reads them from Kafka again,
// beside the live side, and stores the samples whose time holds no data. It never
// streams a sample and takes no control.
type filler struct {
	*readTask
	missed []*missedGroup
	// lost counts the records that Kafka deleted before the task saved them.
	lost int64
	// failure is the first error of a group in the current pass.
	failure error
	// waiting holds the lowest offset of each partition whose row waits for a later
	// pass.
	waiting map[partition]int64
}

func newFiller(t *readTask) *filler {
	f := &filler{readTask: t}
	for i, g := range t.gapRecords.groups {
		f.missed = append(f.missed, &missedGroup{readGroup: g, live: t.groups[i]})
	}
	return f
}

// run fills the gaps until ctx ends.
func (f *filler) run(ctx context.Context) error {
	wait := fillRetryMin
	timer := time.NewTimer(0)
	defer timer.Stop()
	timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-f.gaps.ready:
		case <-timer.C:
		}
		err := f.pass(ctx)
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		f.warn(ctx, wait, err)
		if err == nil {
			wait = fillRetryMin
			timer.Stop()
			continue
		}
		timer.Reset(wait)
		wait = min(2*wait, fillRetryMax)
	}
}

// warn shows what keeps the task from saving the records of its gaps, or the count of
// records that are lost. err is the error of the last pass and wait the wait after it.
func (f *filler) warn(ctx context.Context, wait time.Duration, err error) {
	var w driver.Warning
	switch {
	// The Core shows the status of a full disk.
	case err != nil && wait >= fillWarnAfter && !errors.Is(err, storage.ErrDiskFull):
		w = driver.Warning{
			Message: "Failed to save records from the time of the full disk",
			Description: f.factoryCfg.Channel.NameErrors(ctx, err, nil).Error() +
				". The task tries again.",
		}
	case f.lost > 0:
		w = driver.Warning{
			Message: "Lost records from the time of the full disk",
			Description: fmt.Sprintf(
				"Kafka deleted up to %d records before the task could save them. "+
					"To keep records longer, raise the retention time of the topic.",
				f.lost,
			),
		}
	}
	f.SetBackground(ctx, w)
}

// lane is the records of one gap in a pass.
type lane struct {
	partition
	gap
	// records are read and not yet taken. They end at the offset read.
	records []*kgo.Record
	read    int64
	// at is the highest timestamp read, or zero before the first record.
	at telem.TimeStamp
	// taken is the offset after the last record taken.
	taken int64
}

func (l *lane) done() bool { return l.read >= l.end }

// add appends the records of the gap in recs.
func (l *lane) add(recs []*kgo.Record) {
	for _, rec := range recs {
		if rec.Offset < l.read {
			continue
		}
		l.read = rec.Offset + 1
		if rec.Offset < l.end {
			l.records = append(l.records, rec)
			l.at = max(l.at, telem.NewTimeStamp(rec.Timestamp))
		}
	}
}

// take removes and returns the records up to the first one after limit.
func (l *lane) take(limit telem.TimeStamp) []*kgo.Record {
	n := slices.IndexFunc(l.records, func(r *kgo.Record) bool {
		return telem.NewTimeStamp(r.Timestamp) > limit
	})
	if n == -1 {
		n = len(l.records)
	}
	out := l.records[:n]
	if l.records = l.records[n:]; len(l.records) > 0 {
		l.taken = l.records[0].Offset
	} else {
		l.taken = l.read
	}
	return out
}

// lanes are the open gaps of a pass.
type lanes []*lane

// limit returns the time up to which each lane has read its records. The records up to
// it can be stored in time order. The next records of a lane can have the timestamp of
// the last one, so limit is before it.
func (ls lanes) limit() telem.TimeStamp {
	limit := telem.TimeStampMax
	for _, l := range ls {
		if !l.done() {
			limit = min(limit, l.at-1)
		}
	}
	return limit
}

// pause stops the fetches of each lane that is past the others, so that few of its
// records wait.
func (ls lanes) pause(cl *kgo.Client) {
	limit := ls.limit()
	ahead, behind := make(map[string][]int32), make(map[string][]int32)
	for _, l := range ls {
		if l.done() || l.at-1 > limit {
			ahead[l.topic] = append(ahead[l.topic], l.id)
		} else {
			behind[l.topic] = append(behind[l.topic], l.id)
		}
	}
	cl.PauseFetchPartitions(ahead)
	cl.ResumeFetchPartitions(behind)
}

// pass reads the current gaps once and stores what it can. It returns nil when each row
// is stored, needs no save, or waits for the live writer.
func (f *filler) pass(ctx context.Context) (err error) {
	ls, err := f.lanes(ctx)
	if err != nil || len(ls) == 0 {
		return err
	}
	cl, err := f.consumer(ctx, ls)
	if err != nil {
		return err
	}
	defer cl.Close()
	f.failure = nil
	f.waiting = make(map[partition]int64, len(ls))
	for _, g := range f.missed {
		g.last, g.waits = 0, g.Virtual
	}
	defer func() { err = errors.Combine(err, f.closeWriters()) }()
	for slices.ContainsFunc(ls, func(l *lane) bool { return l.taken < l.end }) {
		if !slices.ContainsFunc(
			f.missed,
			func(g *missedGroup) bool { return !g.waits },
		) {
			break
		}
		if err = f.fetch(ctx, cl, ls); err != nil {
			return err
		}
		if err = f.store(ctx, ls); err != nil {
			return err
		}
		ls.pause(cl)
	}
	return f.failure
}

// lanes returns a lane for each gap that Kafka still holds records of. It moves the
// start of a gap past the records that Kafka deleted, and counts them as lost.
func (f *filler) lanes(ctx context.Context) (lanes, error) {
	open := f.gaps.list()
	if len(open) == 0 {
		return nil, nil
	}
	starts, err := kadm.NewClient(f.client).ListStartOffsets(ctx, f.topics...)
	if err != nil {
		return nil, errors.Wrap(err, "listing the oldest records")
	}
	var (
		ls     lanes
		closed []partition
	)
	for p, g := range open {
		start, ok := starts.Lookup(p.topic, p.id)
		if !ok {
			continue
		}
		if start.Err != nil {
			return nil, errors.Wrapf(
				start.Err,
				"listing the oldest record of %s/%d",
				p.topic,
				p.id,
			)
		}
		if start.Offset > g.from {
			f.lost += min(start.Offset, g.end) - g.from
			if f.gaps.advance(p, start.Offset) {
				closed = append(closed, p)
			}
			g.from = start.Offset
		}
		if g.from < g.end {
			ls = append(ls, &lane{partition: p, gap: g, read: g.from, taken: g.from})
		}
	}
	f.commitClosed(ctx, closed)
	return ls, nil
}

// consumer returns a client that reads ls and joins no group.
func (f *filler) consumer(ctx context.Context, ls lanes) (*kgo.Client, error) {
	conn, err := taskConnection(ctx, f.factoryCfg, f.cfg.Device)
	if err != nil {
		return nil, err
	}
	offsets := make(map[string]map[int32]kgo.Offset)
	for _, l := range ls {
		if offsets[l.topic] == nil {
			offsets[l.topic] = make(map[int32]kgo.Offset)
		}
		offsets[l.topic][l.id] = kgo.NewOffset().At(l.from)
	}
	return conn.open(
		kgo.ClientID("synnax-missed-records"),
		kgo.ConsumePartitions(offsets),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.FetchMaxWait(f.factoryCfg.FetchMaxWait.Duration()),
		kgo.FetchMaxBytes(fillFetchBytes),
		kgo.MetadataMinAge(f.factoryCfg.MetadataMinAge.Duration()),
	)
}

// fetch waits for the next records of ls.
func (f *filler) fetch(ctx context.Context, cl *kgo.Client, ls lanes) error {
	ctx, cancel := context.WithTimeout(ctx, fillPollTimeout)
	defer cancel()
	fetches := cl.PollFetches(ctx)
	if err := fetches.Err(); err != nil {
		return errors.Wrap(err, "reading records again")
	}
	fetches.EachPartition(func(p kgo.FetchTopicPartition) {
		for _, l := range ls {
			if p.Topic == l.topic && p.Partition == l.id {
				l.add(p.Records)
			}
		}
	})
	return nil
}

// store saves the records of ls that every lane has reached the time of, and moves the
// starts of their gaps up.
func (f *filler) store(ctx context.Context, ls lanes) error {
	limit := ls.limit()
	for _, g := range f.missed {
		g.reset()
	}
	for _, l := range ls {
		for _, rec := range l.take(limit) {
			// The live side counted the records that do not decode.
			f.gapRecords.convert(rec, func(row, string) {})
		}
	}
	for _, g := range f.missed {
		if g.Virtual || len(g.rows) == 0 {
			continue
		}
		if err := f.storeGroup(ctx, g); err != nil {
			return err
		}
	}
	var closed []partition
	for _, l := range ls {
		from := l.taken
		if offset, ok := f.waiting[l.partition]; ok {
			from = min(from, offset)
		}
		if f.gaps.advance(l.partition, from) {
			closed = append(closed, l.partition)
		}
	}
	f.commitClosed(ctx, closed)
	return nil
}

// storeGroup stores the rows of g whose time holds no data. A row that the live writer
// or an error keeps from being stored waits, and so does each one after it. It returns
// only an error that ends the pass.
func (f *filler) storeGroup(ctx context.Context, g *missedGroup) error {
	if g.waits {
		f.wait(g.rows)
		return nil
	}
	slices.SortStableFunc(g.rows, func(a, b row) int { return cmp.Compare(a.ts, b.ts) })
	// Each row can move a nanosecond past the one before it.
	last := g.rows[len(g.rows)-1].ts + telem.TimeStamp(len(g.rows))
	heldFrom := f.gaps.reserve(g.live, last)
	from := g.rows[0].ts
	if g.writer != nil {
		from = min(from, g.last+1)
	}
	stored, err := f.stored(ctx, g, telem.TimeRange{Start: from, End: last + 1})
	if err != nil {
		f.fail(g, g.rows, err)
		return nil
	}
	free, waiting := g.free(stored, heldFrom)
	for i, rows := range free {
		// Only the first stretch can go on with the writer of the last batch.
		if i > 0 || len(stored) > 0 && stored[0].Start <= rows[0].ts {
			err = g.close()
		}
		if err == nil {
			err = f.write(ctx, g, rows)
		}
		if err != nil {
			f.fail(g, slices.Concat(free[i:]...), err)
			break
		}
	}
	if len(waiting) > 0 {
		g.waits = true
		f.wait(waiting)
	}
	if errors.Is(err, storage.ErrDiskFull) {
		return err
	}
	return nil
}

// free returns the rows of g before heldFrom, split where a time range of stored lies
// between them, and the rows from heldFrom on, which wait. It drops each row whose time
// holds data.
func (g *missedGroup) free(
	stored []telem.TimeRange,
	heldFrom telem.TimeStamp,
) (free [][]row, waiting []row) {
	split := true
	for i, r := range g.rows {
		for len(stored) > 0 && stored[0].End <= r.ts {
			stored, split = stored[1:], true
		}
		if len(stored) > 0 && stored[0].Start <= r.ts {
			continue
		}
		if r.ts <= g.last {
			if g.Stamped || r.ts/telem.MillisecondTS != g.last/telem.MillisecondTS {
				continue
			}
			r.ts = g.last + 1
		}
		if r.ts >= heldFrom {
			return free, g.rows[i:]
		}
		g.last = r.ts
		if split {
			free, split = append(free, nil), false
		}
		free[len(free)-1] = append(free[len(free)-1], r)
	}
	return free, nil
}

// stored returns the parts of tr that hold data of a channel of g, in time order.
func (f *filler) stored(
	ctx context.Context,
	g *missedGroup,
	tr telem.TimeRange,
) ([]telem.TimeRange, error) {
	var out []telem.TimeRange
	for _, key := range g.Channels {
		times, err := f.factoryCfg.Channel.TimesWithData(ctx, key, tr)
		if err != nil {
			return nil, err
		}
		out = append(out, times...)
	}
	return telem.MergeTimeRanges(out), nil
}

// write stores rows, which are in time order after what the writer of g stored.
func (f *filler) write(ctx context.Context, g *missedGroup, rows []row) error {
	if g.writer == nil {
		cfg := f.writerConfig()
		cfg.Keys, cfg.TimeGroups = g.Channels, []channel.Keys{g.Channels}
		cfg.Start, cfg.Mode = rows[0].ts, framer.WriterModePersistOnly
		// A stop lets the write in progress finish.
		w, err := f.factoryCfg.Framer.OpenWriter(context.WithoutCancel(ctx), cfg)
		if err != nil {
			return err
		}
		g.writer = w
		g.setKeys(w)
	}
	all := g.rows
	g.rows = rows
	series, _ := g.appendSeries(
		make([]telem.Series, 0, len(g.keys)), make([]byte, 0, g.size()),
	)
	g.rows = all
	if _, err := g.writer.Write(frame.NewMulti(g.keys, series)); err != nil {
		// A failed write closes the writer.
		g.writer = nil
		return err
	}
	return nil
}

// fail makes rows, and each later row of g, wait for the next pass after err.
func (f *filler) fail(g *missedGroup, rows []row, err error) {
	g.waits = true
	f.failure = cmp.Or(f.failure, errors.Wrapf(err, "saving %s", g.name))
	f.wait(rows)
}

func (f *filler) wait(rows []row) {
	for _, r := range rows {
		p := partition{topic: r.topic, id: r.partition}
		if offset, ok := f.waiting[p]; !ok || r.offset < offset {
			f.waiting[p] = r.offset
		}
	}
}

func (g *missedGroup) close() error {
	if g.writer == nil {
		return nil
	}
	err := g.writer.Close()
	g.writer = nil
	return err
}

func (f *filler) closeWriters() (err error) {
	for _, g := range f.missed {
		err = errors.Combine(err, g.close())
	}
	return err
}

// commitClosed commits the committed offsets of closed again, so that they no longer
// name a gap. A topic with no new record gets no other commit.
func (f *filler) commitClosed(ctx context.Context, closed []partition) {
	offsets := make(map[string]map[int32]kgo.EpochOffset, len(closed))
	committed := f.client.CommittedOffsets()
	for _, p := range closed {
		// A partition that moved to another member has none.
		offset, ok := committed[p.topic][p.id]
		if !ok {
			continue
		}
		if offsets[p.topic] == nil {
			offsets[p.topic] = make(map[int32]kgo.EpochOffset)
		}
		offsets[p.topic][p.id] = offset
	}
	if len(offsets) == 0 {
		return
	}
	var err error
	f.client.CommitOffsetsSync(f.gaps.commitContext(ctx), offsets, func(
		_ *kgo.Client, _ *kmsg.OffsetCommitRequest, _ *kmsg.OffsetCommitResponse, e error,
	) {
		err = e
	})
	if err != nil {
		// A later start then reads the records again and saves none of them.
		f.factoryCfg.L.Warn(
			"failed to clear a gap from an offset commit",
			zap.Error(err),
		)
	}
}
