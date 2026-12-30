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
	"strings"
	"time"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/task"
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
	fillWarnAfter = time.Second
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
	// waits is true once a row cannot be stored in the current pass. The later rows
	// then wait too, since a group is stored in time order.
	waits bool
}

// filler saves the records of the gaps of a read task: it reads them from Kafka again,
// beside the live side, and stores the samples whose time holds no data. It never
// streams a sample and takes no control.
type filler struct {
	// live is the task, whose live side runs beside the filler.
	live *readTask
	// missed holds the groups that store data.
	missed []*missedGroup
	// deleted counts the records that Kafka deleted before the task saved them.
	deleted int64
	// late counts the rows that are not after the last one saved of their group. The
	// live side can have skipped and reported some of them.
	late int64
	// failure is the first error of a group in the current pass.
	failure error
}

func newFiller(t *readTask) *filler {
	f := &filler{live: t}
	for i, g := range t.gapRecords.groups {
		if !g.Virtual {
			f.missed = append(f.missed, &missedGroup{readGroup: g, live: t.groups[i]})
		}
	}
	return f
}

// run fills the gaps until ctx ends.
func (f *filler) run(ctx context.Context) error {
	wait := fillRetryMin
	// retry is nil after a pass with no error.
	var retry <-chan time.Time
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return nil
		case <-f.live.gaps.ready:
		case <-retry:
		}
		err := f.pass(ctx)
		if ctx.Err() == nil {
			f.warn(ctx, wait, err)
		}
		if err == nil {
			wait, retry = fillRetryMin, nil
			continue
		}
		retry = time.After(wait)
		wait = min(2*wait, fillRetryMax)
	}
	return nil
}

// GapWarning returns the warning of a read task that err keeps from saving the records
// of its gaps.
func GapWarning(err error) driver.Warning {
	return driver.Warning{
		Message:     "Failed to save records from the time of the full disk",
		Description: task.ErrorText(err) + ". The task tries again.",
	}
}

// warn shows what keeps the task from saving the records of its gaps, or the count of
// records that are lost. err is the error of the last pass and wait the wait after it.
func (f *filler) warn(ctx context.Context, wait time.Duration, err error) {
	var w driver.Warning
	switch {
	// The Core shows the status of a full disk.
	case err != nil && wait >= fillWarnAfter && !errors.Is(err, storage.ErrDiskFull):
		w = GapWarning(f.live.factoryCfg.Channel.NameErrors(ctx, err, nil))
	case f.deleted > 0 || f.late > 0:
		w.Message = "Skipped records from the time of the full disk"
		var causes []string
		if f.deleted > 0 {
			w.Message = "Lost records from the time of the full disk"
			causes = append(causes, fmt.Sprintf(
				"Kafka deleted up to %d records before the task could save them. "+
					"To keep records longer, raise the retention time of the topic.",
				f.deleted,
			))
		}
		if f.late > 0 {
			causes = append(causes, fmt.Sprintf(
				"The task did not save up to %d records that are out of time order. "+
					"It can have reported some of them before.",
				f.late,
			))
		}
		w.Description = strings.Join(causes, " ")
	}
	f.live.SetBackground(ctx, driver.BackgroundGaps, w)
	f.live.ShowScaling(ctx, f.live.scaler)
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
}

func (l *lane) done() bool { return l.read >= l.end }

// next returns the offset of the first record that is not taken.
func (l *lane) next() int64 {
	if len(l.records) > 0 {
		return l.records[0].Offset
	}
	return l.read
}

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
func (l *lane) take(limit telem.TimeStamp) (taken []*kgo.Record) {
	n := slices.IndexFunc(l.records, func(r *kgo.Record) bool {
		return telem.NewTimeStamp(r.Timestamp) > limit
	})
	if n == -1 {
		n = len(l.records)
	}
	taken, l.records = l.records[:n], l.records[n:]
	return taken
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
	for _, g := range f.missed {
		g.last, g.waits = 0, false
	}
	defer func() { err = errors.Combine(err, f.closeWriters()) }()
	reading := func(l *lane) bool { return l.next() < l.end }
	storing := func(g *missedGroup) bool { return !g.waits }
	for slices.ContainsFunc(ls, reading) && slices.ContainsFunc(f.missed, storing) {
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
// start of a gap past the records that Kafka deleted, and counts them.
func (f *filler) lanes(ctx context.Context) (lanes, error) {
	open := f.live.gaps.list()
	if len(open) == 0 {
		return nil, nil
	}
	starts, err := kadm.NewClient(f.live.client).
		ListStartOffsets(ctx, f.live.topics...)
	if err != nil {
		return nil, errors.Wrap(err, "listing the oldest records")
	}
	var (
		ls     lanes
		closed bool
	)
	for p, g := range open {
		start, ok := starts.Lookup(p.topic, p.id)
		if !ok {
			continue
		}
		if start.Err != nil {
			return nil, errors.Wrapf(
				start.Err, "listing the oldest record of %s/%d", p.topic, p.id,
			)
		}
		if start.Offset > g.from {
			f.deleted += min(start.Offset, g.end) - g.from
			closed = f.live.gaps.advance(p, start.Offset) || closed
			g.from = start.Offset
		}
		if g.from < g.end {
			ls = append(ls, &lane{partition: p, gap: g, read: g.from})
		}
	}
	if closed {
		f.commit(ctx)
	}
	return ls, nil
}

// consumer returns a client that reads ls and joins no group.
func (f *filler) consumer(ctx context.Context, ls lanes) (*kgo.Client, error) {
	cfg := f.live.factoryCfg
	conn, err := taskConnection(ctx, cfg, f.live.cfg.Device)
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
		kgo.FetchMaxWait(cfg.FetchMaxWait.Duration()),
		kgo.FetchMaxBytes(fillFetchBytes),
		kgo.MetadataMinAge(cfg.MetadataMinAge.Duration()),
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
// starts of their gaps up. Once a record waits for a later pass the gaps keep their
// starts, and that pass reads the records again.
func (f *filler) store(ctx context.Context, ls lanes) error {
	limit := ls.limit()
	for _, g := range f.live.gapRecords.groups {
		g.reset()
	}
	for _, l := range ls {
		for _, rec := range l.take(limit) {
			// The live side counted the records that do not decode.
			f.live.gapRecords.convert(rec, func(row, string) {})
		}
	}
	var wait bool
	for _, g := range f.missed {
		if !g.waits && len(g.rows) > 0 {
			if err := f.storeGroup(ctx, g); err != nil {
				return err
			}
		}
		wait = wait || g.waits
	}
	if wait {
		return nil
	}
	var closed bool
	for _, l := range ls {
		closed = f.live.gaps.advance(l.partition, l.next()) || closed
	}
	if closed {
		f.commit(ctx)
	}
	return nil
}

// storeGroup stores the rows of g whose time holds no data. A row that the live writer
// or an error keeps from being stored waits, and so does each one after it. It returns
// only an error that ends the pass.
func (f *filler) storeGroup(ctx context.Context, g *missedGroup) error {
	slices.SortStableFunc(g.rows, func(a, b row) int { return cmp.Compare(a.ts, b.ts) })
	// Each row can move a nanosecond past the one before it.
	last := g.rows[len(g.rows)-1].ts + telem.TimeStamp(len(g.rows))
	held := f.live.gaps.reserve(g.live, last)
	from := g.rows[0].ts
	if g.writer != nil {
		from = min(from, g.last+1)
	}
	stored, err := f.stored(ctx, g, telem.TimeRange{Start: from, End: last + 1})
	if err != nil {
		return f.fail(g, err)
	}
	free, late, waits := g.free(stored, held)
	for i, rows := range free {
		// Only the first stretch can go on with the writer of the last batch.
		if i > 0 || len(stored) > 0 && stored[0].Start <= rows[0].ts {
			if err = g.close(); err != nil {
				return f.fail(g, err)
			}
		}
		if err = f.write(ctx, g, rows); err != nil {
			return f.fail(g, err)
		}
	}
	f.late += late
	g.waits = waits
	return nil
}

// free returns the rows of g that can be stored, split where a time range of stored
// lies between them. It drops each row whose time holds data, and each one that is not
// after the last row of the current pass, which late counts. waits is true when it
// leaves out rows from held on.
func (g *missedGroup) free(
	stored []telem.TimeRange,
	held telem.TimeStamp,
) (free [][]row, late int64, waits bool) {
	split := true
	for _, r := range g.rows {
		for len(stored) > 0 && stored[0].End <= r.ts {
			stored, split = stored[1:], true
		}
		tie := !g.Stamped && r.ts/telem.MillisecondTS == g.last/telem.MillisecondTS
		if r.ts <= g.last && !tie {
			late++
			continue
		}
		if len(stored) > 0 && stored[0].Start <= r.ts {
			continue
		}
		if r.ts <= g.last {
			r.ts = g.last + 1
		}
		if r.ts >= held {
			return free, late, true
		}
		g.last = r.ts
		if split {
			free, split = append(free, nil), false
		}
		free[len(free)-1] = append(free[len(free)-1], r)
	}
	return free, late, false
}

// stored returns the parts of tr that hold data of a channel of g, in time order.
func (f *filler) stored(
	ctx context.Context,
	g *missedGroup,
	tr telem.TimeRange,
) ([]telem.TimeRange, error) {
	var out []telem.TimeRange
	for _, key := range g.Channels {
		times, err := f.live.factoryCfg.Channel.TimesWithData(ctx, key, tr)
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
		cfg := f.live.writerConfig()
		cfg.Keys, cfg.TimeGroups = g.Channels, []channel.Keys{g.Channels}
		cfg.Start, cfg.Mode = rows[0].ts, framer.WriterModePersistOnly
		// A stop lets the write in progress finish.
		w, err := f.live.factoryCfg.Framer.
			OpenWriter(context.WithoutCancel(ctx), cfg)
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

// fail makes the rows of g wait for a later pass after err. It returns err when that
// ends the current pass for every group.
func (f *filler) fail(g *missedGroup, err error) error {
	g.waits = true
	f.failure = cmp.Or(f.failure, errors.Wrapf(err, "saving %s", g.name))
	if errors.Is(err, storage.ErrDiskFull) {
		return err
	}
	return nil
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

// commit commits the committed offsets again, so that they no longer name a gap that
// closed. A topic with no new record gets no other commit.
func (f *filler) commit(ctx context.Context) {
	var err error
	f.live.client.CommitOffsetsSync(
		f.live.gaps.commitContext(ctx),
		f.live.client.CommittedOffsets(),
		func(
			_ *kgo.Client,
			_ *kmsg.OffsetCommitRequest,
			_ *kmsg.OffsetCommitResponse,
			e error,
		) {
			err = e
		},
	)
	if err != nil {
		// A later start then reads the records again and stores none of them.
		f.live.factoryCfg.L.Warn("failed to commit that a gap closed", zap.Error(err))
	}
}
