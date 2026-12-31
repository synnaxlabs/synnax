// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime_test

import (
	"context"
	"strings"
	"sync"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	linkcopy "github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/ranges"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/encoding/msgpack"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// sender is a Core that copies channels to another one.
type sender struct {
	testutil.Core
	factory *linkcopy.Factory
	// saveInterval is that of the next factory.
	saveInterval telem.TimeSpan
	// isSlow makes the next factory follow changes and try again only after an hour.
	isSlow bool
	close  func()
}

func serveSender(ctx context.Context, name string) *sender {
	GinkgoHelper()
	s := &sender{
		Core: testutil.Serve(ctx, name), saveInterval: 50 * telem.Millisecond,
	}
	StartRun(s.beat)
	s.reopen(ctx)
	return s
}

// beat reports the rack of the tasks of s as running until ctx ends. The Core replaces
// the status of a task whose rack is silent.
func (s *sender) beat(ctx context.Context) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if err := s.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return s.Status.NewWriter(tx).Set(ctx, &rack.Status{
				Owner:   new(s.Rack.EmbeddedKey.ResourceID()),
				Name:    "Driver",
				Variant: status.VariantSuccess,
				Time:    telem.Now(),
				Details: rack.StatusDetails{Running: true},
			})
		}); err != nil && ctx.Err() == nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// wholeCore returns a config that copies every channel that a spec makes.
func wholeCore(to link.Key) linkcopy.Config {
	return linkcopy.Config{
		Link:    to,
		Sources: []linkcopy.Source{{Every: 1, Aggregation: telem.AggregationDecimate}},
	}
}

// reopen closes the factory of s and opens a new one, as a restart of the Core does.
func (s *sender) reopen(ctx context.Context) {
	GinkgoHelper()
	if s.close != nil {
		s.close()
	} else {
		// One factory at a time can hold the progress of a Core.
		Expect(s.LinkCopyFactory.Close()).To(Succeed())
	}
	follow, retry := 50*telem.Millisecond, 10*time.Millisecond
	if s.isSlow {
		follow, retry = telem.Hour, time.Hour
	}
	s.factory = MustSucceed(linkcopy.OpenFactory(ctx, linkcopy.FactoryConfig{
		DB:         s.DB,
		Status:     s.Status,
		Link:       s.Link,
		ClusterKey: s.ClusterKey,
		Project:    s.Project,
		Group:      s.Group,
		Channel:    s.Channel,
		Framer:     s.Framer,
		Range:      s.Ranger,
		Pair:       s.RangeMetadata,
		Label:      s.Label,
		Color:      s.Color,
		Task:       s.Task,
		// The folder is that of the running Core.
		MetricsFolder:  s.Metrics.Folder,
		IsMetric:       s.Metrics.IsMetric,
		SaveInterval:   s.saveInterval,
		FollowInterval: follow,
		Retry: breaker.Config{
			BaseInterval: retry, MaxInterval: max(retry, 10*time.Second),
		},
	}))
	f := s.factory
	stop := StartRun(f.Run)
	s.close = sync.OnceFunc(func() {
		GinkgoHelper()
		Expect(f.Close()).To(Succeed())
		stop()
	})
	DeferCleanup(s.close)
}

// channels creates a stored int64 channel for each name in the folder with key in, or
// at the top without one.
func (s *sender) channels(
	ctx context.Context,
	in *group.Key,
	names ...string,
) channel.Keys {
	GinkgoHelper()
	created := lo.Map(names, func(name string, _ int) channel.Channel {
		return channel.Channel{Name: name, DataType: telem.Int64T, Group: in}
	})
	Expect(s.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return s.Channel.NewWriter(tx).CreateMany(ctx, &created)
	})).To(Succeed())
	return channel.KeysFromChannels(created)
}

// store writes the number of each second as the sample of each of keys, on one clock.
func (s *sender) store(ctx context.Context, keys channel.Keys, seconds ...int64) {
	GinkgoHelper()
	w := MustSucceed(s.openWriter(ctx, keys))
	MustSucceed(w.Write(secondsFrame(w, keys, seconds...)))
	Expect(w.Close()).To(Succeed())
}

// openWriter opens a writer of keys on one clock.
func (s *sender) openWriter(
	ctx context.Context,
	keys channel.Keys,
) (*framer.Writer, error) {
	return s.Framer.OpenWriter(ctx, framer.WriterConfig{
		Keys:           keys,
		TimeGroups:     []channel.Keys{keys},
		ControlSubject: control.Subject{Name: "Recorder"},
	})
}

// secondsFrame returns a frame for w with the number of each second as the sample of
// each of keys.
func secondsFrame(w *framer.Writer, keys channel.Keys, seconds ...int64) framer.Frame {
	fr := framer.Frame{}.Append(
		w.Clocks()[keys[0]],
		telem.NewSeriesSecondsTSV(lo.Map(
			seconds,
			func(s int64, _ int) telem.TimeStamp { return telem.TimeStamp(s) },
		)...),
	)
	for _, key := range keys {
		fr = fr.Append(key, telem.NewSeries(seconds))
	}
	return fr
}

// encode returns v as a task stores it.
func encode(v any) msgpack.EncodedJSON {
	GinkgoHelper()
	var encoded msgpack.EncodedJSON
	Expect(json.Codec.Decode(MustSucceed(json.Codec.Encode(v)), &encoded)).
		To(Succeed())
	return encoded
}

// newTask stores a task with cfg and returns it.
func (s *sender) newTask(
	ctx context.Context,
	name string,
	cfg linkcopy.Config,
) task.Task {
	GinkgoHelper()
	t := task.Task{
		Key:    uuid.New(),
		Rack:   new(s.Rack.EmbeddedKey),
		Name:   name,
		Type:   "link_copy",
		Config: encode(cfg),
	}
	s.setTask(ctx, t)
	return t
}

func (s *sender) setTask(ctx context.Context, t task.Task) {
	GinkgoHelper()
	Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&t).Exec(ctx, s.DB)).
		To(Succeed())
}

func (s *sender) deleteTask(ctx context.Context, t task.Task) {
	GinkgoHelper()
	Expect(s.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return s.Task.NewWriter(tx).Delete(ctx, t.Key, false)
	})).To(Succeed())
}

// progressKey returns the key of the status with the progress of the copy to to.
func progressKey(to testutil.Core) status.Key {
	return "link_copy:" + to.ClusterKey.String()
}

// progressTo returns the status with the progress of the copy to to.
func (s *sender) progressTo(
	ctx context.Context,
	to testutil.Core,
) (status.Status[linkcopy.Details], error) {
	var stat status.Status[linkcopy.Details]
	err := s.Status.NewRetrieve[linkcopy.Details]().
		Where(status.MatchKeys[linkcopy.Details](progressKey(to))).
		Entry(&stat).
		Exec(ctx, s.DB)
	return stat, err
}

// memoryOf returns what s stores of its copy to to.
func (s *sender) memoryOf(
	ctx context.Context,
	to testutil.Core,
) (*linkcopy.Memory, error) {
	stored := gorp.WrapReader[uuid.UUID, *linkcopy.Memory](s.DB)
	return stored.Get(ctx, to.ClusterKey)
}

// memories returns how many records s stores of its copies, also of damaged ones.
func (s *sender) memories(context.Context) int {
	GinkgoHelper()
	return countEntries[uuid.UUID, *linkcopy.Memory](s.DB) +
		countEntries[uuid.UUID, *ranges.Memory](s.DB)
}

func countEntries[K gorp.Key, E gorp.Entry[K]](db *gorp.DB) (n int) {
	GinkgoHelper()
	iter := MustSucceed(gorp.WrapReader[K, E](db).OpenIterator(gorp.IterOptions{}))
	for iter.First(); iter.Valid(); iter.Next() {
		n++
	}
	Expect(iter.Close()).To(Succeed())
	return n
}

// start starts t and returns the function that stops it.
func (s *sender) start(ctx context.Context, t task.Task) (stop func()) {
	GinkgoHelper()
	_, stop = s.open(ctx, t)
	return stop
}

// open starts t as start does, and also returns what runs it.
func (s *sender) open(
	ctx context.Context,
	t task.Task,
) (started driver.Task, stop func()) {
	GinkgoHelper()
	started = MustSucceed(s.factory.ConfigureTask(ctx, t, driver.NoCommand))
	stopRun := StartRun(started.Run)
	Expect(started.Exec(ctx, task.Command{
		Task: t.Key, Type: "start", Key: uuid.New().String(),
	})).To(Succeed())
	return started, func() {
		GinkgoHelper()
		Expect(started.Stop(context.WithoutCancel(ctx))).To(Succeed())
		stopRun()
	}
}

func (s *sender) statusOf(ctx context.Context, t task.Task) (task.Status, error) {
	var stat task.Status
	err := s.Status.NewRetrieve[task.StatusDetails]().
		Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
		Entry(&stat).
		Exec(ctx, s.DB)
	return stat, err
}

// copyOf returns the copy on to of the channel of s with key.
func (s *sender) copyOf(
	ctx context.Context,
	to testutil.Core,
	key channel.Key,
) (channel.Channel, error) {
	var copies []channel.Channel
	if err := to.Channel.NewRetrieve().
		Where(channel.MatchOriginCore(s.ClusterKey)).
		Entries(&copies).
		Exec(ctx, to.DB); err != nil {
		return channel.Channel{}, err
	}
	for _, ch := range copies {
		if ch.Origin.Channel == key {
			return ch, nil
		}
	}
	return channel.Channel{}, query.ErrNotFound
}

// settle waits until this Core knows that the copies of keys hold every sample up to
// second last. A sample shows on the other Core before the answer to its commit is
// back.
func (s *sender) settle(ctx context.Context, keys channel.Keys, last telem.TimeStamp) {
	GinkgoHelper()
	Eventually(s.factory.Unsent).WithArguments(ctx).WithTimeout(20 * time.Second).
		Should(SatisfyAll(
			HaveLen(len(keys)),
			HaveEach(HaveField(
				"TimeRange.Start", BeNumerically(">", last*telem.SecondTS),
			)),
		))
}

// arrive waits until the copy on to of each of keys holds exactly values.
func (s *sender) arrive(
	ctx context.Context,
	to testutil.Core,
	keys channel.Keys,
	values ...int64,
) {
	GinkgoHelper()
	for _, key := range keys {
		Eventually(s.copyOf).WithArguments(ctx, to, key).
			WithTimeout(20 * time.Second).
			ShouldNot(BeZero())
		held := MustSucceed(s.copyOf(ctx, to, key))
		Eventually(func() []int64 { return to.Stored(ctx, held.Key()) }).
			WithTimeout(20 * time.Second).
			Should(Equal(values))
	}
}

func (s *sender) rename(ctx context.Context, key channel.Key, name string) {
	GinkgoHelper()
	Expect(s.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return s.Channel.NewWriter(tx).Rename(ctx, key, name, false)
	})).To(Succeed())
}

// path returns the names of the project and of the folders of ch on c, then its own.
func path(ctx context.Context, c testutil.Core, ch channel.Channel) string {
	GinkgoHelper()
	names := []string{ch.Name}
	for in := ch.Group; in != nil; {
		var g group.Group
		Expect(c.Group.NewRetrieve().
			Where(group.MatchKeys(*in)).
			Entry(&g).
			Exec(ctx, c.DB)).To(Succeed())
		names = append([]string{g.Name}, names...)
		if in = nil; g.Parent != nil && g.Parent.Type == resource.TypeGroup {
			in = new(MustSucceed(group.KeyFromResourceID(*g.Parent)))
		}
	}
	if ch.Project != nil {
		var p project.Project
		Expect(c.Project.NewRetrieve().
			Where(project.MatchKeys(*ch.Project)).
			Entry(&p).
			Exec(ctx, c.DB)).To(Succeed())
		names = append([]string{p.Name}, names...)
	}
	return strings.Join(names, ".")
}

func item(key channel.Key) *linkcopy.Item {
	return &linkcopy.Item{Variant: linkcopy.ChannelItem{Channel: key}}
}

// expireNewest stores samples of keys at 5 s and 6 s on s, waits for their copies on
// to, and deletes them on s as a retention rule does.
func expireNewest(
	ctx context.Context,
	s *sender,
	to testutil.Core,
	keys channel.Keys,
	_ *FaultyFS,
) {
	GinkgoHelper()
	s.store(ctx, keys, 5, 6)
	s.arrive(ctx, to, keys, 1, 5, 6)
	Expect(s.Framer.ExpireTimeRange(
		ctx, keys, (5 * telem.SecondTS).Range(9*telem.SecondTS),
	)).To(Succeed())
}

// loseInSync does what expireNewest does, but s, whose samples are in fs, loses the
// samples in a failed sync.
func loseInSync(
	ctx context.Context,
	s *sender,
	to testutil.Core,
	keys channel.Keys,
	fs *FaultyFS,
) {
	GinkgoHelper()
	// This writer commits at once, and syncs only when it closes.
	w := MustSucceed(s.Framer.OpenWriter(ctx, framer.WriterConfig{
		Keys:                     keys,
		TimeGroups:               []channel.Keys{keys},
		ControlSubject:           control.Subject{Name: "Recorder"},
		EnableAutoCommit:         new(true),
		AutoIndexPersistInterval: telem.Hour,
		Sync:                     new(true),
	}))
	MustSucceed(w.Write(secondsFrame(w, keys, 5, 6)))
	s.arrive(ctx, to, keys, 1, 5, 6)
	var segments []string
	for _, dir := range MustSucceed(fs.List("data/cesium")) {
		if !dir.IsDir() {
			continue
		}
		for _, info := range MustSucceed(fs.List("data/cesium/" + dir.Name())) {
			if strings.HasSuffix(info.Name(), ".seg") {
				segments = append(segments, dir.Name()+"/"+info.Name())
			}
		}
	}
	Expect(segments).ToNot(BeEmpty())
	fs.SetOptions(WithFailSync(segments...))
	Expect(w.Close()).To(MatchError(ErrFault))
	fs.SetOptions()
}

var _ = Describe("Copy", func() {
	var (
		here  *sender
		other testutil.Core
		line  link.Key
	)
	BeforeEach(func(ctx SpecContext) {
		here, other = serveSender(ctx, "Core A"), testutil.Serve(ctx, "Core B")
		line = here.LinkTo(ctx, other, "Core B")
	})
	everything := func() linkcopy.Config { return wholeCore(line) }

	It("Should copy again what the other Core lost when it was rebuilt", func(
		ctx SpecContext,
	) {
		through, proxy := here.LinkThrough(ctx, other, "Lab")
		cfg := wholeCore(through)
		keys := here.channels(ctx, nil, "p_01", "p_02", "p_03")
		here.store(ctx, keys, 1, 2)
		t := here.newTask(ctx, "Copy", cfg)
		stop := here.start(ctx, t)
		here.arrive(ctx, other, keys, 1, 2)
		deleteThere := func(key channel.Key, message string) {
			GinkgoHelper()
			// The other Core refuses the delete while the task writes to the copy.
			stop()
			deleteChannel(ctx, other, MustSucceed(here.copyOf(ctx, other, key)).Key())
			stop = here.start(ctx, t)
			Eventually(here.statusOf).WithArguments(ctx, t).
				WithTimeout(10 * time.Second).
				Should(HaveField("Message", message))
		}
		deleteThere(keys[0], "1 channel was deleted on Lab")
		backup := other.Backup(ctx)
		deleteThere(keys[1], "2 channels were deleted on Lab")
		added := here.channels(ctx, nil, "p_04")
		here.store(ctx, added, 3)
		here.arrive(ctx, other, added, 3)

		proxy.Cut()
		other = testutil.ServeRebuilt(ctx, "Lab", backup)
		proxy.LeadTo(other)
		proxy.Restore()
		here.arrive(ctx, other, keys[1:], 1, 2)
		here.arrive(ctx, other, added, 3)
		Expect(here.copyOf(ctx, other, keys[0])).Error().
			To(MatchError(query.ErrNotFound))
		Eventually(here.statusOf).WithArguments(ctx, t).
			WithTimeout(10 * time.Second).
			Should(HaveField("Message", "1 channel was deleted on Lab"))
		stop()
		Expect(here.memoryOf(ctx, other)).
			To(HaveField("Store", other.Core.StoreKey()))
	})

	It("Should hold back what a rebuilt Core lost when a cut ends the start", func(
		ctx SpecContext,
	) {
		through, proxy := here.LinkThrough(ctx, other, "Lab")
		backup := other.Backup(ctx)
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		t := here.newTask(ctx, "Copy", wholeCore(through))
		stop := here.start(ctx, t)
		here.arrive(ctx, other, keys, 1, 2)
		here.settle(ctx, keys, 2)
		stop()
		proxy.Cut()
		other = testutil.ServeRebuilt(ctx, "Lab", backup)
		proxy.LeadTo(other)
		proxy.Restore()
		isMade := make(chan struct{})
		cut := sync.OnceFunc(func() {
			proxy.Cut()
			close(isMade)
		})
		DeferCleanup(other.DB.Observe().OnChange(
			func(_ context.Context, c gorp.Commit) {
				for range other.Channel.Changes(c) {
					cut()
				}
			},
		))
		DeferCleanup(here.start(ctx, t))
		Eventually(isMade).WithTimeout(20 * time.Second).Should(BeClosed())
		Eventually(here.statusOf).WithArguments(ctx, t).
			WithTimeout(20 * time.Second).
			Should(HaveField("Message", "Cannot copy to Lab"))
		Expect(here.factory.Unsent(ctx)).To(ConsistOf(SatisfyAll(
			HaveField("Channel", keys[0]),
			HaveField("TimeRange.Start", telem.TimeStamp(0)),
		)))
		proxy.Restore()
		here.arrive(ctx, other, keys, 1, 2)
	})

	It("Should hold back a lost channel until a rebuilt Core takes it again", func(
		ctx SpecContext,
	) {
		through, proxy := here.LinkThrough(ctx, other, "Lab")
		backup := other.Backup(ctx)
		keys := here.channels(ctx, nil, "p_01", "p_02")
		here.store(ctx, keys, 1, 2)
		t := here.newTask(ctx, "Copy", wholeCore(through))
		stop := here.start(ctx, t)
		here.arrive(ctx, other, keys, 1, 2)
		stop()
		proxy.Cut()
		other = testutil.ServeRebuilt(ctx, "Lab", backup)
		held := newChannel(ctx, other, channel.Channel{Name: "p_01"})
		proxy.LeadTo(other)
		proxy.Restore()
		isHeldBack := ContainElement(SatisfyAll(
			HaveField("Channel", keys[0]),
			HaveField("TimeRange.Start", telem.TimeStamp(0)),
		))
		stop = here.start(ctx, t)
		here.arrive(ctx, other, keys[1:], 1, 2)
		Eventually(here.statusOf).WithArguments(ctx, t).
			WithTimeout(20 * time.Second).
			Should(HaveField("Message", "1 path is not free on Lab"))
		Expect(here.factory.Unsent(ctx)).To(isHeldBack)
		stop()

		By("Holding it back also after a restart of this Core")
		here.reopen(ctx)
		Expect(here.factory.Unsent(ctx)).To(isHeldBack)
		here.store(ctx, keys, 3)
		stop = here.start(ctx, t)
		here.arrive(ctx, other, keys[1:], 1, 2, 3)
		Expect(here.factory.Unsent(ctx)).To(isHeldBack)
		stop()

		By("Copying it once its path is free")
		deleteChannel(ctx, other, held)
		DeferCleanup(here.start(ctx, t))
		here.arrive(ctx, other, keys, 1, 2, 3)
		Eventually(here.factory.Unsent).WithArguments(ctx).
			WithTimeout(20 * time.Second).
			ShouldNot(isHeldBack)
	})

	It("Should send ranges to a rebuilt Core that gets no channel", func(
		ctx SpecContext,
	) {
		through, proxy := here.LinkThrough(ctx, other, "Lab")
		backup := other.Backup(ctx)
		DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", wholeCore(through))))
		arrives := func(name string) {
			GinkgoHelper()
			r := ranger.Range{Name: name, TimeRange: telem.NewRangeSeconds(1, 2)}
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Ranger.NewWriter(tx).Create(ctx, &r)
			})).To(Succeed())
			Eventually(func() error {
				var held ranger.Range
				return other.Ranger.NewRetrieve().
					Where(ranger.MatchKeys(r.Key)).
					Entry(&held).
					Exec(ctx, other.DB)
			}).WithTimeout(20 * time.Second).Should(Succeed())
		}
		arrives("Before")
		proxy.Cut()
		other = testutil.ServeRebuilt(ctx, "Lab", backup)
		proxy.LeadTo(other)
		proxy.Restore()
		arrives("After")
	})

	It("Should write no channel there when nothing changed here", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01", "p_02", "p_03")
		here.store(ctx, keys, 1)
		t := here.newTask(ctx, "Copy", everything())
		stop := here.start(ctx, t)
		here.arrive(ctx, other, keys, 1)
		stop()
		here.rename(ctx, keys[1], "p_04")
		written := make(chan channel.Key, 10)
		disconnect := other.Channel.Observe().OnChange(
			func(_ context.Context, r gorp.TxReader[channel.Key, *channel.Channel]) {
				for c := range r {
					written <- c.Key
				}
			},
		)
		DeferCleanup(func() { disconnect() })
		DeferCleanup(here.start(ctx, t))
		here.store(ctx, keys, 5)
		here.arrive(ctx, other, keys, 1, 5)
		changed := MustSucceed(here.copyOf(ctx, other, keys[1]))
		Expect(changed.Name).To(Equal("p_04"))
		Expect(written).To(Receive(Equal(changed.Key())))
		Expect(written).ToNot(Receive())
	})

	Describe("A change while the task copies", func() {
		var (
			keys  channel.Keys
			tanks group.Group
			t     task.Task
		)
		// writerOf returns the key of the writer that has control of the copy of key.
		writerOf := func(ctx context.Context, key channel.Key) string {
			GinkgoHelper()
			held := MustSucceed(here.copyOf(ctx, other, key))
			states := other.Control.Retrieve(held.Key())
			if len(states) == 0 {
				return ""
			}
			return states[0].Subject.Key
		}
		move := func(ctx context.Context, to *group.Key, key channel.Key) {
			GinkgoHelper()
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Channel.NewWriter(tx).SetGroup(ctx, to, key)
			})).To(Succeed())
		}
		apply := func(ctx context.Context, key channel.Key, set channel.SetPayload) {
			GinkgoHelper()
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := here.Channel.NewWriter(tx).Apply(
					ctx, key, channel.NewSetAction(set),
				)
				return err
			})).To(Succeed())
		}
		BeforeEach(func(ctx SpecContext) {
			tanks = group.Group{Name: "Tanks", Scope: resource.TypeChannel}
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Group.NewWriter(tx).Create(ctx, &tanks)
			})).To(Succeed())
			keys = here.channels(ctx, nil, "p_01", "p_02")
			here.store(ctx, keys, 1)
			cfg := everything()
			cfg.Sources = append(cfg.Sources, linkcopy.Source{
				Item: &linkcopy.Item{
					Variant: linkcopy.GroupItem{Group: tanks.Key},
				},
				Every: 1, Aggregation: telem.AggregationDecimate, Excluded: true,
			})
			t = here.newTask(ctx, "Copy", cfg)
			DeferCleanup(here.start(ctx, t))
			here.arrive(ctx, other, keys, 1)
			Eventually(writerOf).WithArguments(ctx, keys[0]).ShouldNot(BeEmpty())
		})

		It("Should copy a new channel, and go on with the others", func(
			ctx SpecContext,
		) {
			added := here.channels(ctx, nil, "p_03")
			here.store(ctx, added, 1, 2)
			here.arrive(ctx, other, added, 1, 2)
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys, 1, 5)
		})

		It("Should send live samples while the other Core makes a new copy", func(
			ctx SpecContext,
		) {
			held := MustSucceed(here.copyOf(ctx, other, keys[0]))
			hear := other.Listen(ctx, held.Key(), 5*time.Second)
			w := MustOpen(here.openWriter(ctx, keys))
			making, made := make(chan struct{}), make(chan struct{})
			var once sync.Once
			disconnect := other.Channel.Observe().OnChange(
				func(_ context.Context, r gorp.TxReader[channel.Key, *channel.Channel]) {
					for c := range r {
						if c.Value != nil && c.Value.Name == "p_03" {
							once.Do(func() { close(making); <-made })
						}
					}
				},
			)
			DeferCleanup(func() { disconnect() })
			finish := sync.OnceFunc(func() { close(made) })
			DeferCleanup(finish)
			added := here.channels(ctx, nil, "p_03")
			Eventually(making).WithTimeout(10 * time.Second).Should(BeClosed())
			for second := range int64(3) {
				MustSucceed(w.Write(secondsFrame(w, keys, 5+second)))
				hear(5 + second)
			}
			finish()
			here.store(ctx, added, 2)
			here.arrive(ctx, other, added, 2)
			here.arrive(ctx, other, keys, 1, 5, 6, 7)
		})

		It("Should leave out a channel in an excluded folder until it is moved out",
			func(ctx SpecContext) {
				move(ctx, &tanks.Key, keys[0])
				Eventually(writerOf).WithArguments(ctx, keys[0]).
					WithTimeout(10 * time.Second).
					Should(BeEmpty())
				here.store(ctx, keys, 5)
				here.arrive(ctx, other, keys[1:], 1, 5)
				here.arrive(ctx, other, keys[:1], 1)
				move(ctx, nil, keys[0])
				here.arrive(ctx, other, keys, 1, 5)
			})

		It("Should give a copy a new name and description without a cut", func(
			ctx SpecContext,
		) {
			before := writerOf(ctx, keys[0])
			here.rename(ctx, keys[0], "p_04")
			apply(ctx, keys[1], channel.SetPayload{
				Path: []string{"description"}, Value: "Fuel",
			})
			Eventually(here.copyOf).WithArguments(ctx, other, keys[0]).
				WithTimeout(10 * time.Second).
				Should(HaveField("Name", "p_04"))
			Eventually(here.copyOf).WithArguments(ctx, other, keys[1]).
				WithTimeout(10 * time.Second).
				Should(HaveField("Description", "Fuel"))
			Expect(writerOf(ctx, keys[0])).To(Equal(before))
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys, 1, 5)
		})

		It("Should give a copy the new data type of its channel", func(
			ctx SpecContext,
		) {
			apply(ctx, keys[0], channel.SetPayload{
				Path: []string{"data_type"}, Value: telem.Float64T,
			})
			Eventually(here.copyOf).WithArguments(ctx, other, keys[0]).
				WithTimeout(10 * time.Second).
				Should(HaveField("DataType", telem.Float64T))
			here.store(ctx, keys[1:], 5)
			here.arrive(ctx, other, keys[1:], 1, 5)
			w := MustSucceed(here.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys: keys[:1], ControlSubject: control.Subject{Name: "Recorder"},
			}))
			MustSucceed(w.Write(framer.Frame{}.
				Append(w.Clocks()[keys[0]], telem.NewSeriesSecondsTSV(6)).
				Append(keys[0], telem.NewSeries([]float64{0.5}))))
			Expect(w.Close()).To(Succeed())
			held := MustSucceed(here.copyOf(ctx, other, keys[0]))
			Eventually(other.Held).WithArguments(ctx, held.Key()).
				WithTimeout(10 * time.Second).
				Should(ContainElement(HaveField("Start", 6*telem.SecondTS)))
		})

		It("Should keep a copy in its place without a cut", func(ctx SpecContext) {
			valves := group.Group{Name: "Valves", Scope: resource.TypeChannel}
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Group.NewWriter(tx).Create(ctx, &valves)
			})).To(Succeed())
			before := writerOf(ctx, keys[0])
			move(ctx, &valves.Key, keys[0])
			Consistently(writerOf).WithArguments(ctx, keys[0]).
				WithTimeout(500 * time.Millisecond).
				Should(Equal(before))
			Expect(here.copyOf(ctx, other, keys[0])).To(HaveField("Group", BeNil()))
		})

		It("Should say without a cut that an item of the task was deleted", func(
			ctx SpecContext,
		) {
			before := writerOf(ctx, keys[0])
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Group.NewWriter(tx).Delete(ctx, tanks.Key)
			})).To(Succeed())
			Eventually(here.statusOf).WithArguments(ctx, t).
				WithTimeout(10 * time.Second).
				Should(HaveField("Message", "1 folder deleted on this Core"))
			Expect(writerOf(ctx, keys[0])).To(Equal(before))
		})

		It("Should not make a copy again that a person deleted there", func(
			ctx SpecContext,
		) {
			held := MustSucceed(here.copyOf(ctx, other, keys[0]))
			// The other Core refuses the delete while the task writes to the copy.
			move(ctx, &tanks.Key, keys[0])
			Eventually(func() error {
				return other.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return other.Channel.NewWriter(tx).Delete(ctx, held.Key(), false)
				})
			}).WithTimeout(10 * time.Second).Should(Succeed())
			move(ctx, nil, keys[0])
			added := here.channels(ctx, nil, "p_03")
			here.store(ctx, added, 1)
			here.arrive(ctx, other, added, 1)
			Expect(here.copyOf(ctx, other, keys[0])).Error().
				To(MatchError(query.ErrNotFound))
			Eventually(here.statusOf).WithArguments(ctx, t).
				WithTimeout(10 * time.Second).
				Should(HaveField("Message", "1 channel was deleted on Core B"))
		})

		It("Should keep the copy of a channel that is deleted here", func(
			ctx SpecContext,
		) {
			held := MustSucceed(here.copyOf(ctx, other, keys[0]))
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Channel.NewWriter(tx).Delete(ctx, keys[0], false)
			})).To(Succeed())
			Eventually(writerOf).WithArguments(ctx, keys[0]).
				WithTimeout(10 * time.Second).
				Should(BeEmpty())
			here.store(ctx, keys[1:], 5)
			here.arrive(ctx, other, keys[1:], 1, 5)
			Expect(other.Stored(ctx, held.Key())).To(Equal([]int64{1}))
		})

		It("Should not start again for a channel that it does not copy", func(
			ctx SpecContext,
		) {
			before := writerOf(ctx, keys[0])
			added := here.channels(ctx, &tanks.Key, "t_01")
			here.rename(ctx, added[0], "t_02")
			Consistently(writerOf).WithArguments(ctx, keys[0]).
				WithTimeout(500 * time.Millisecond).
				Should(Equal(before))
		})
	})

	It("Should go on with the others when a channel of the task becomes a metric", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01", "p_02")
		here.store(ctx, keys, 1)
		t := here.newTask(ctx, "Copy", linkcopy.Config{
			Link: line,
			Sources: []linkcopy.Source{
				{
					Item:        item(keys[0]),
					Every:       1,
					Aggregation: telem.AggregationDecimate,
				},
				{Item: item(keys[1]), Every: 1, Aggregation: telem.AggregationDecimate},
			},
		})
		stop := here.start(ctx, t)
		here.arrive(ctx, other, keys, 1)
		Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return here.Channel.NewWriter(tx).SetGroup(
				ctx, new(here.Metrics.Folder()), keys[0],
			)
		})).To(Succeed())
		Eventually(here.statusOf).WithArguments(ctx, t).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Cannot copy everything in the task"),
				HaveField("Description", ContainSubstring("p_01 is a metric")),
			))
		here.store(ctx, keys, 5)
		here.arrive(ctx, other, keys[1:], 1, 5)
		here.arrive(ctx, other, keys[:1], 1)

		By("Going on with the others at the next start")
		stop()
		here.reopen(ctx)
		DeferCleanup(here.start(ctx, t))
		here.store(ctx, keys, 9)
		here.arrive(ctx, other, keys[1:], 1, 5, 9)
	})

	It("Should go on with the others when the task names the metrics", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		cfg := everything()
		cfg.Sources = append(cfg.Sources, linkcopy.Source{
			Item: &linkcopy.Item{
				Variant: linkcopy.GroupItem{Group: here.Metrics.Folder()},
			},
			Every: 1, Aggregation: telem.AggregationDecimate,
		})
		t := here.newTask(ctx, "Copy", cfg)
		DeferCleanup(here.start(ctx, t))
		Eventually(here.statusOf).WithArguments(ctx, t).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Cannot copy everything in the task"),
				HaveField("Description", "The metrics of this Core stay on this Core. "+
					"Take what cannot be copied out of the task."),
			))
		here.arrive(ctx, other, keys, 1)
	})

	Describe("Units", func() {
		type units = map[channel.UnitKey]string
		var (
			keys   channel.Keys
			setPSI = channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "psi"})
			// labelBar gives the samples from before setPSI the unit that they had.
			labelBar = channel.NewLabelUnitAction(channel.LabelUnitPayload{
				Key: channel.UnlabeledUnit, Unit: "bar",
			})
		)
		BeforeEach(func(ctx SpecContext) {
			keys = here.channels(ctx, nil, "p_01")
		})
		// unitsOf returns the units of what the copy of keys[0] stores in the time from
		// second start to second end.
		unitsOf := func(ctx context.Context, start, end int64) []channel.UnitKey {
			GinkgoHelper()
			held := MustSucceed(here.copyOf(ctx, other, keys[0]))
			return MustSucceed(
				other.Channel.StoredUnits(ctx, held.Key(), telem.TimeRange{
					Start: telem.TimeStamp(start) * telem.SecondTS,
					End:   telem.TimeStamp(end) * telem.SecondTS,
				}),
			)
		}

		It("Should give a copy the units that its channel gets while it copies", func(
			ctx SpecContext,
		) {
			here.store(ctx, keys, 1)
			DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", everything())))
			here.arrive(ctx, other, keys, 1)
			here.ApplyTo(ctx, keys[0], setPSI)
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys, 1, 5)
			Expect(here.copyOf(ctx, other, keys[0])).To(SatisfyAll(
				HaveField("Unit", channel.UnitKey(1)),
				HaveField("Units", units{1: "psi"}),
			))
			Expect(unitsOf(ctx, 0, 3)).To(Equal([]channel.UnitKey{0}))
			Expect(unitsOf(ctx, 3, 9)).To(Equal([]channel.UnitKey{1}))
			here.ApplyTo(ctx, keys[0], labelBar)
			Eventually(here.copyOf).WithArguments(ctx, other, keys[0]).
				WithTimeout(10 * time.Second).
				Should(HaveField("Units", units{0: "bar", 1: "psi"}))
		})

		It("Should go on when a channel gets a unit, with no new attempt", func(
			ctx SpecContext,
		) {
			// An attempt that ends, or a wait for the next look, now ends the spec.
			here.isSlow = true
			here.reopen(ctx)
			keys = append(keys, here.channels(ctx, nil, "p_02")...)
			here.store(ctx, keys, 1)
			t := here.newTask(ctx, "Copy", everything())
			DeferCleanup(here.start(ctx, t))
			here.arrive(ctx, other, keys, 1)
			here.ApplyTo(ctx, keys[0], setPSI, labelBar)
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys, 1, 5)
			here.store(ctx, keys, 6)
			here.arrive(ctx, other, keys, 1, 5, 6)
			Expect(here.copyOf(ctx, other, keys[0])).
				To(HaveField("Units", units{0: "bar", 1: "psi"}))
			Expect(unitsOf(ctx, 0, 3)).To(Equal([]channel.UnitKey{0}))
			Expect(unitsOf(ctx, 3, 9)).To(Equal([]channel.UnitKey{1}))
			Expect(here.statusOf(ctx, t)).
				To(HaveField("Variant", status.VariantSuccess))
		})

		It("Should keep the unit that a person gives a copy of a channel without one",
			func(ctx SpecContext) {
				here.store(ctx, keys, 1)
				DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", everything())))
				here.arrive(ctx, other, keys, 1)
				held := MustSucceed(here.copyOf(ctx, other, keys[0]))
				other.ApplyTo(ctx, held.Key(), labelBar)
				here.rename(ctx, keys[0], "p_02")
				Eventually(here.copyOf).WithArguments(ctx, other, keys[0]).
					WithTimeout(10 * time.Second).
					Should(HaveField("Name", "p_02"))
				here.store(ctx, keys, 5)
				here.arrive(ctx, other, keys, 1, 5)
				Expect(here.copyOf(ctx, other, keys[0])).To(SatisfyAll(
					HaveField("Unit", channel.UnlabeledUnit),
					HaveField("Units", units{0: "bar"}),
				))
				Expect(unitsOf(ctx, 0, 9)).To(Equal([]channel.UnitKey{0}))
			},
		)

		It("Should leave out only the channel whose units the other Core refuses", func(
			ctx SpecContext,
		) {
			rest := here.channels(ctx, nil, "p_02")
			here.store(ctx, keys, 1)
			here.store(ctx, rest, 1)
			t := here.newTask(ctx, "Copy", everything())
			DeferCleanup(here.start(ctx, t))
			here.arrive(ctx, other, keys, 1)
			here.arrive(ctx, other, rest, 1)
			held := MustSucceed(here.copyOf(ctx, other, keys[0]))
			script := MustSucceed(other.Framer.OpenWriter(
				context.WithoutCancel(ctx), framer.WriterConfig{
					Keys:           channel.Keys{held.Key()},
					ControlSubject: control.Subject{Name: "Script"},
				},
			))
			here.ApplyTo(ctx, keys[0], setPSI)
			here.store(ctx, keys, 5)
			here.store(ctx, rest, 5)
			here.arrive(ctx, other, rest, 1, 5)
			Eventually(here.statusOf).WithArguments(ctx, t).
				WithTimeout(10 * time.Second).
				Should(SatisfyAll(
					HaveField("Variant", status.VariantWarning),
					HaveField("Message", "1 channel not copied to Core B"),
					HaveField("Description", SatisfyAll(
						ContainSubstring("Core B refused the units of `p_01`"),
						ContainSubstring("Script"),
					)),
				))
			here.arrive(ctx, other, keys, 1)

			By("Going on once the writer there closes")
			Expect(script.Close()).To(Succeed())
			here.arrive(ctx, other, keys, 1, 5)
			Expect(unitsOf(ctx, 3, 9)).To(Equal([]channel.UnitKey{1}))
			Eventually(here.statusOf).WithArguments(ctx, t).
				WithTimeout(10 * time.Second).
				Should(HaveField("Variant", status.VariantSuccess))
		})

		It("Should wait for the units of its only channel, with what it owes", func(
			ctx SpecContext,
		) {
			here.store(ctx, keys, 1, 2)
			t := here.newTask(ctx, "Copy", everything())
			stop := here.start(ctx, t)
			here.arrive(ctx, other, keys, 1, 2)
			held := MustSucceed(here.copyOf(ctx, other, keys[0]))
			script := MustSucceed(other.Framer.OpenWriter(
				context.WithoutCancel(ctx), framer.WriterConfig{
					Keys:           channel.Keys{held.Key()},
					ControlSubject: control.Subject{Name: "Script"},
				},
			))
			here.ApplyTo(ctx, keys[0], setPSI)
			here.store(ctx, keys, 5)
			waits := func() {
				GinkgoHelper()
				Eventually(here.statusOf).WithArguments(ctx, t).
					WithTimeout(10 * time.Second).
					Should(SatisfyAll(
						HaveField("Message", "1 channel not copied to Core B"),
						HaveField("Description", ContainSubstring("Script")),
					))
			}
			waits()

			By("Keeping a delete over a restart of the task")
			Expect(here.Framer.DeleteTimeRange(
				ctx, keys, (2 * telem.SecondTS).Range(3*telem.SecondTS),
			)).To(Succeed())
			stop()
			DeferCleanup(here.start(ctx, t))
			waits()
			Expect(script.Close()).To(Succeed())
			here.arrive(ctx, other, keys, 1, 5)
		})

		It("Should send each sample in the unit that this Core stores it in", func(
			ctx SpecContext,
		) {
			here.store(ctx, keys, 1, 2)
			here.ApplyTo(ctx, keys[0], setPSI, labelBar)
			here.store(ctx, keys, 5, 6)
			DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", everything())))
			here.arrive(ctx, other, keys, 1, 2, 5, 6)
			Expect(unitsOf(ctx, 0, 4)).To(Equal([]channel.UnitKey{0}))
			Expect(unitsOf(ctx, 4, 9)).To(Equal([]channel.UnitKey{1}))

			By("Taking late samples of the old unit")
			w := MustOpen(here.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys: keys, Mode: framer.WriterModePersistOnly,
				ControlSubject: control.Subject{Name: "Import"},
				UnitKeys:       map[channel.Key]uint16{keys[0]: 0},
			}))
			MustSucceed(w.Write(secondsFrame(w, keys, 4)))
			Expect(w.Close()).To(Succeed())
			here.arrive(ctx, other, keys, 1, 2, 4, 5, 6)
			Expect(unitsOf(ctx, 4, 5)).To(Equal([]channel.UnitKey{0}))
		})

		It("Should send averages in the unit of their samples", func(ctx SpecContext) {
			here.store(ctx, keys, 1, 3)
			here.ApplyTo(ctx, keys[0], setPSI, labelBar)
			// Sample 9 starts the third group, so the second one goes out.
			here.store(ctx, keys, 5, 7, 9)
			cfg := everything()
			cfg.Sources[0].Every = 2
			cfg.Sources[0].Aggregation = telem.AggregationAverage
			DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", cfg)))
			here.arrive(ctx, other, keys, 2, 6)
			Expect(unitsOf(ctx, 0, 4)).To(Equal([]channel.UnitKey{0}))
			Expect(unitsOf(ctx, 4, 9)).To(Equal([]channel.UnitKey{1}))
		})
	})

	Describe("A channel that was deleted there", func() {
		var (
			keys channel.Keys
			t    task.Task
			stop func()
		)
		BeforeEach(func(ctx SpecContext) {
			keys = here.channels(ctx, nil, "p_01", "p_02")
			here.store(ctx, keys, 1, 2)
			t = here.newTask(ctx, "Copy", everything())
			stop = here.start(ctx, t)
			here.arrive(ctx, other, keys, 1, 2)
			stop()
			held := MustSucceed(here.copyOf(ctx, other, keys[0]))
			Expect(other.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return other.Channel.NewWriter(tx).Delete(ctx, held.Key(), false)
			})).To(Succeed())
			here.reopen(ctx)
			stop = here.start(ctx, t)
			DeferCleanup(func() { stop() })
		})

		It("Should stay deleted, while the channels of its clock go on", func(
			ctx SpecContext,
		) {
			here.store(ctx, keys, 5, 6)
			here.arrive(ctx, other, keys[1:], 1, 2, 5, 6)
			Expect(here.copyOf(ctx, other, keys[0])).Error().
				To(MatchError(query.ErrNotFound))
			Eventually(here.statusOf).WithArguments(ctx, t).
				WithTimeout(10 * time.Second).
				Should(SatisfyAll(
					HaveField("Variant", status.VariantWarning),
					HaveField("Message", "1 channel was deleted on Core B"),
					HaveField("Description", ContainSubstring(
						"delete the task and make it again",
					)),
				))
		})

		It("Should count no more once the task does not copy it", func(
			ctx SpecContext,
		) {
			stop()
			cfg := everything()
			cfg.Sources = append(cfg.Sources, linkcopy.Source{
				Item: item(
					keys[0],
				),
				Every:       1,
				Aggregation: telem.AggregationDecimate,
				Excluded:    true,
			})
			t.Config = encode(cfg)
			here.setTask(ctx, t)
			stop = here.start(ctx, t)
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys[1:], 1, 2, 5)
			Eventually(here.progressTo).WithArguments(ctx, other).
				WithTimeout(10 * time.Second).
				Should(HaveField(
					"Description", "The other Core has a copy of 1 channel.",
				))
			Expect(here.memoryOf(ctx, other)).To(HaveField("Deleted", BeEmpty()))
			Eventually(here.statusOf).WithArguments(ctx, t).
				WithTimeout(10 * time.Second).
				Should(HaveField("Variant", status.VariantSuccess))
		})

		It("Should come back with all its samples in a task that is made again", func(
			ctx SpecContext,
		) {
			stop()
			here.deleteTask(ctx, t)
			stop = here.start(ctx, here.newTask(ctx, "Copy", everything()))
			here.arrive(ctx, other, keys, 1, 2)
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys, 1, 2, 5)
		})

		It("Should stay deleted when a person deletes the status", func(
			ctx SpecContext,
		) {
			stop()
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Status.NewWriter(tx).Delete(ctx, progressKey(other))
			})).To(Succeed())
			here.store(ctx, keys, 5)
			stop = here.start(ctx, t)
			here.arrive(ctx, other, keys[1:], 1, 2, 5)
			Expect(here.copyOf(ctx, other, keys[0])).Error().
				To(MatchError(query.ErrNotFound))
			Expect(here.progressTo(ctx, other)).To(HaveField("Description",
				ContainSubstring("delete the task and make it again"),
			))
		})
	})

	Describe("The status", func() {
		var (
			keys channel.Keys
			t    task.Task
			stop func()
		)
		// copyFirst starts a task that copied its first sample to to.
		copyFirst := func(ctx context.Context, to testutil.Core) {
			GinkgoHelper()
			keys = here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			toC := here.LinkTo(ctx, to, "Core C")
			t = here.newTask(ctx, "Copy", wholeCore(toC))
			stop = here.start(ctx, t)
			DeferCleanup(func() { stop() })
			here.arrive(ctx, to, keys, 1)
		}
		// cleared waits until the samples arrive on to, and the warning goes.
		cleared := func(ctx context.Context, to testutil.Core, values ...int64) {
			GinkgoHelper()
			here.arrive(ctx, to, keys, values...)
			Eventually(here.statusOf).WithArguments(ctx, t).
				WithTimeout(time.Minute).
				Should(HaveField("Variant", status.VariantSuccess))
		}

		It("Should say while another writer has control there", func(ctx SpecContext) {
			copyFirst(ctx, other)
			stop()
			held := MustSucceed(here.copyOf(ctx, other, keys[0]))
			// Of two writers with one authority, the one that opened first has control.
			operator := MustSucceed(other.Framer.OpenWriter(
				context.WithoutCancel(ctx),
				framer.WriterConfig{
					Keys:           channel.Keys{held.Key()},
					ControlSubject: control.Subject{Name: "Operator"},
				},
			))
			stop = here.start(ctx, t)
			values := []int64{1}
			// A sample from before the task streams goes there as a late one, which the
			// operator does not keep out.
			Eventually(func() (string, error) {
				next := values[len(values)-1] + 1
				here.store(ctx, keys, next)
				values = append(values, next)
				stat, err := here.statusOf(ctx, t)
				return stat.Message, err
			}).WithTimeout(20 * time.Second).WithPolling(200 * time.Millisecond).
				Should(Equal("Another writer controls copies on Core C"))
			Expect(operator.Close()).To(Succeed())
			cleared(ctx, other, values...)
		})

		It("Should give no length for samples from before every copy", func(
			ctx SpecContext,
		) {
			target, setFree := testutil.ServeOnDisk(ctx, "Core C")
			setFree(0)
			keys = here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			toC := here.LinkTo(ctx, target, "Core C")
			t = here.newTask(ctx, "Copy", wholeCore(toC))
			DeferCleanup(here.start(ctx, t))
			Eventually(here.progressTo).WithArguments(ctx, target).
				WithTimeout(10 * time.Second).
				Should(HaveField("Description", "The other Core has a copy of 1 "+
					"channel. Older samples of 1 channel still wait."))
		})

		It("Should say while the disk there is full", func(ctx SpecContext) {
			target, setFree := testutil.ServeOnDisk(ctx, "Core C")
			copyFirst(ctx, target)
			setFree(0)
			here.store(ctx, keys, 2)
			Eventually(here.statusOf).WithArguments(ctx, t).
				WithTimeout(20 * time.Second).
				Should(SatisfyAll(
					HaveField("Variant", status.VariantWarning),
					HaveField("Message", "The disk of Core C is full"),
				))
			setFree(testutil.DiskSize)
			cleared(ctx, target, 1, 2)
		})

		It("Should say while the line is too slow, and fill the copy after", func(
			ctx SpecContext,
		) {
			target, setRate := testutil.ServeOnLine(ctx, "Core C")
			copyFirst(ctx, target)
			// The samples below come about ten times as fast.
			setRate(100_000)
			w := MustOpen(here.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys: keys, ControlSubject: control.Subject{Name: "Recorder"},
			}))
			values := []int64{1}
			write := func() {
				GinkgoHelper()
				next := lo.RangeFrom(values[len(values)-1]+1, 5000)
				MustSucceed(w.Write(framer.Frame{}.Append(
					w.Clocks()[keys[0]],
					telem.NewSeriesSecondsTSV(lo.Map(
						next,
						func(s int64, _ int) telem.TimeStamp { return telem.TimeStamp(s) },
					)...),
				).Append(keys[0], telem.NewSeries(next))))
				values = append(values, next...)
			}
			Eventually(func() (string, error) {
				write()
				stat, err := here.statusOf(ctx, t)
				return stat.Message, err
			}).WithTimeout(30 * time.Second).WithPolling(80 * time.Millisecond).
				Should(Equal("The connection to Core C is too slow"))
			setRate(0)
			cleared(ctx, target, values...)
			last := telem.TimeStamp(values[len(values)-1]) * telem.SecondTS
			Expect(here.factory.Unsent(ctx)).
				To(HaveEach(HaveField("TimeRange.Start", BeNumerically(">", last))))
		}, SpecTimeout(2*time.Minute))
	})

	It("Should pause live samples for at most five round trips for a new channel", func(
		ctx SpecContext,
	) {
		const roundTrip = 300 * time.Millisecond
		through, proxy := here.LinkThrough(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", wholeCore(through))))
		here.arrive(ctx, other, keys, 1)
		held := MustSucceed(here.copyOf(ctx, other, keys[0]))
		var (
			mu     sync.Mutex
			last   time.Time
			pause  time.Duration
			values = []int64{1}
		)
		s := MustSucceed(other.Framer.NewStreamer(ctx, framer.StreamerConfig{
			Keys: channel.Keys{held.Key()}, SendOpenAck: true,
		}))
		sCtx, cancel := signal.WithCancel(context.WithoutCancel(ctx))
		in, out := confluencetestutil.Attach(s, 100)
		s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		Eventually(out.Outlet()).Should(Receive())
		sCtx.Go(func(context.Context) error {
			for res := range out.Outlet() {
				if res.Frame.Empty() {
					continue
				}
				mu.Lock()
				if now := time.Now(); last.IsZero() {
					last = now
				} else {
					pause, last = max(pause, now.Sub(last)), now
				}
				mu.Unlock()
			}
			return nil
		})
		DeferCleanup(func() {
			in.Close()
			Expect(sCtx.Wait()).To(Succeed())
			cancel()
		})
		proxy.SetRoundTrip(roundTrip)
		w := MustOpen(here.openWriter(ctx, keys))
		write := func() {
			GinkgoHelper()
			next := values[len(values)-1] + 1
			MustSucceed(w.Write(secondsFrame(w, keys, next)))
			values = append(values, next)
		}
		Eventually(func() time.Time {
			write()
			mu.Lock()
			defer mu.Unlock()
			return last
		}).WithTimeout(10 * time.Second).ShouldNot(BeZero())
		added := here.channels(ctx, nil, "p_02")
		here.store(ctx, added, 1)
		Eventually(func() []int64 {
			write()
			copied, err := here.copyOf(ctx, other, added[0])
			if err != nil {
				return nil
			}
			return other.Stored(ctx, copied.Key())
		}).WithTimeout(30 * time.Second).WithPolling(20 * time.Millisecond).
			Should(Equal([]int64{1}))
		here.arrive(ctx, other, keys, values...)
		mu.Lock()
		defer mu.Unlock()
		Expect(pause).To(BeNumerically("<", 5*roundTrip))
	}, SpecTimeout(2*time.Minute))

	It("Should refuse a second task that copies to one Core", func(ctx SpecContext) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		DeferCleanup(here.start(ctx, here.newTask(ctx, "First", everything())))
		here.arrive(ctx, other, keys, 1)
		cfg := everything()
		cfg.Link = here.LinkTo(ctx, other, "Core B again")
		second := here.newTask(ctx, "Second", cfg)
		DeferCleanup(here.start(ctx, second))
		Eventually(here.statusOf).WithArguments(ctx, second).Should(SatisfyAll(
			HaveField("Variant", status.VariantError),
			HaveField("Description", ContainSubstring("First already copies")),
		))
	})

	DescribeTable("Should let another task copy to a Core that the first one left",
		func(ctx SpecContext, starts bool) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			first := here.newTask(ctx, "First", everything())
			stop := here.start(ctx, first)
			here.arrive(ctx, other, keys, 1)
			stop()
			third := testutil.Serve(ctx, "Core C")
			cfg := everything()
			cfg.Link = here.LinkTo(ctx, third, "Core C")
			first.Config = encode(cfg)
			here.setTask(ctx, first)
			if starts {
				DeferCleanup(here.start(ctx, first))
				here.arrive(ctx, third, keys, 1)
				Expect(here.progressTo(ctx, other)).Error().
					To(MatchError(query.ErrNotFound))
			}
			DeferCleanup(here.start(ctx, here.newTask(ctx, "Second", everything())))
			here.store(ctx, keys, 2)
			here.arrive(ctx, other, keys, 1, 2)
		},
		Entry("before it copies to another one", false),
		Entry("once it copies to another one", true),
	)

	It("Should keep the progress when another link is taken back before a start", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01", "p_02")
		here.store(ctx, keys, 1)
		here.store(ctx, keys, 5)
		t := here.newTask(ctx, "Copy", everything())
		stop := here.start(ctx, t)
		here.arrive(ctx, other, keys, 1, 5)
		here.settle(ctx, keys, 5)
		stop()
		wrong := everything()
		wrong.Link = here.LinkTo(ctx, testutil.Serve(ctx, "Core C"), "Core C")
		t.Config = encode(wrong)
		here.setTask(ctx, t)
		here.store(ctx, keys, 3)
		here.reopen(ctx)
		Eventually(here.memoryOf).WithArguments(ctx, other).
			WithTimeout(10 * time.Second).
			Should(HaveField("Fills", ConsistOf(
				HaveField("Channels", ConsistOf(keys[0], keys[1])),
			)))
		t.Config = encode(everything())
		here.setTask(ctx, t)
		DeferCleanup(here.start(ctx, t))
		here.arrive(ctx, other, keys, 1, 3, 5)
	})

	DescribeTable("Should copy nothing while it cannot read its progress",
		func(ctx SpecContext, corrupt func(context.Context, *gorp.DB)) {
			through, proxy := here.LinkThrough(ctx, other, "Lab")
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			t := here.newTask(ctx, "Copy", wholeCore(through))
			second := here.newTask(ctx, "Other", everything())
			stop := here.start(ctx, t)
			here.arrive(ctx, other, keys, 1)
			stop()
			here.close()
			corrupt(ctx, here.DB)
			// A person sees the cause also while the link is down.
			proxy.Cut()
			here.reopen(ctx)
			here.store(ctx, keys, 5)
			stop = here.start(ctx, t)
			Expect(here.statusOf(ctx, t)).To(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Message", "Failed to start task"),
				HaveField("Description", SatisfyAll(
					ContainSubstring("cannot read what it knows of the other Cores"),
					ContainSubstring("retention rules can delete samples here that "+
						"are not copied yet"),
					ContainSubstring("delete each copy task of this Core and make "+
						"it again"),
				)),
			))
			isUnread := MatchError(
				ContainSubstring("Cannot read the progress of the copy"),
			)
			Expect(here.factory.Plan(ctx, wholeCore(through))).Error().To(isUnread)

			By("Copying nothing once the link is back")
			proxy.Restore()
			here.arrive(ctx, other, keys, 1)

			By("Clearing nothing while a copy task from before is left")
			here.deleteTask(ctx, second)
			Expect(here.factory.Plan(ctx, wholeCore(through))).Error().To(isUnread)

			By("Copying everything in a task that is made at once after the last one")
			stop()
			here.deleteTask(ctx, t)
			again := here.newTask(ctx, "Again", wholeCore(through))
			DeferCleanup(here.start(ctx, again))
			here.arrive(ctx, other, keys, 1, 5)
			Eventually(here.memoryOf).WithArguments(ctx, other).
				WithTimeout(10 * time.Second).
				Should(HaveField("Task", again.Key))
		},
		Entry("of the channels", testutil.Corrupt[uuid.UUID, *linkcopy.Memory]),
		Entry("of the ranges", testutil.Corrupt[uuid.UUID, *ranges.Memory]),
	)

	DescribeTable("Should delete a progress that it cannot read, and its statuses",
		func(
			ctx SpecContext,
			corrupt func(context.Context, *gorp.DB),
			restarts bool,
		) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			t := here.newTask(ctx, "Copy", everything())
			stop := here.start(ctx, t)
			here.arrive(ctx, other, keys, 1)
			rangesKey := "link_copy_ranges:" + other.ClusterKey.String()
			statuses := func(g Gomega, ctx context.Context) []status.Status[any] {
				var found []status.Status[any]
				g.Expect(here.Status.NewRetrieve[any]().
					Where(status.MatchKeys[any](progressKey(other), rangesKey)).
					SkipMissingKeys().
					Entries(&found).
					Exec(ctx, here.DB)).To(Succeed())
				return found
			}
			Eventually(statuses).WithArguments(ctx).WithTimeout(10 * time.Second).
				Should(HaveLen(2))
			stop()
			here.close()
			corrupt(ctx, here.DB)
			if restarts {
				here.deleteTask(ctx, t)
				here.reopen(ctx)
			} else {
				here.reopen(ctx)
				Expect(here.memories(ctx)).ToNot(BeZero())
				here.deleteTask(ctx, t)
			}
			Eventually(here.memories).WithArguments(ctx).
				WithTimeout(10 * time.Second).
				Should(BeZero())
			Eventually(statuses).WithArguments(ctx).Should(BeEmpty())
			Expect(MustSucceed(here.factory.Plan(ctx, everything()))).ToNot(BeZero())
		},
		Entry("of the channels, once the last copy task is deleted",
			testutil.Corrupt[uuid.UUID, *linkcopy.Memory], false),
		Entry("of the ranges, once the last copy task is deleted",
			testutil.Corrupt[uuid.UUID, *ranges.Memory], false),
		Entry("of the channels, at a start with no copy task",
			testutil.Corrupt[uuid.UUID, *linkcopy.Memory], true),
		Entry("of the ranges, at a start with no copy task",
			testutil.Corrupt[uuid.UUID, *ranges.Memory], true),
	)

	DescribeTable("Should end the progress with its task",
		func(ctx SpecContext, restarts bool) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			here.store(ctx, keys, 5)
			first := here.newTask(ctx, "First", everything())
			stop := here.start(ctx, first)
			here.arrive(ctx, other, keys, 1, 5)
			stop()
			// The first task still owes this sample, between two that it copied.
			here.store(ctx, keys, 3)
			Expect(here.memoryOf(ctx, other)).To(HaveField("Task", first.Key))
			if restarts {
				here.close()
			}
			here.deleteTask(ctx, first)
			if restarts {
				here.reopen(ctx)
			}
			Eventually(func() error {
				_, err := here.progressTo(ctx, other)
				return err
			}).WithTimeout(10 * time.Second).Should(MatchError(query.ErrNotFound))
			Expect(here.memoryOf(ctx, other)).
				Error().To(MatchError(query.ErrNotFound))
			DeferCleanup(here.start(ctx, here.newTask(ctx, "Second", everything())))
			here.arrive(ctx, other, keys, 1, 3, 5)
		},
		Entry("when a person deletes the task", false),
		Entry("when the Core stopped before it could", true),
	)

	It("Should save soon that a sample came late while the task works", func(
		ctx SpecContext,
	) {
		here.saveInterval = telem.Hour
		here.reopen(ctx)
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		here.store(ctx, keys, 5)
		DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", everything())))
		here.arrive(ctx, other, keys, 1, 5)
		here.store(ctx, keys, 3)
		Eventually(here.memoryOf).WithArguments(ctx, other).
			WithTimeout(10 * time.Second).
			Should(HaveField("Positions", Not(BeEmpty())))
	})

	It("Should save the progress as soon as the copy starts", func(ctx SpecContext) {
		here.saveInterval = telem.Hour
		here.reopen(ctx)
		// With no sample there is no late data, which is saved on its own.
		here.channels(ctx, nil, "p_01")
		DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", everything())))
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(20 * time.Second).
			Should(HaveField("Description", "The other Core has a copy of 1 channel. "+
				"Older samples are not counted yet."))
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(20 * time.Second).
			Should(HaveField(
				"Description", "The other Core has a copy of 1 channel.",
			))
	})

	It("Should not say of a stopped task that it counts", func(ctx SpecContext) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		stop := here.start(ctx, here.newTask(ctx, "Copy", everything()))
		here.arrive(ctx, other, keys, 1)
		stop()
		here.reopen(ctx)
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(10 * time.Second).
			Should(HaveField("Description", "The other Core has a copy of 1 channel. "+
				"Older samples are counted when the task starts."))
	})

	It("Should show the time of the newest copied sample once there is one", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", everything())))
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Description", "The other Core has a copy of 1 channel."),
				HaveField("Details.Newest", BeNil()),
			))
		here.store(ctx, keys, 5)
		here.arrive(ctx, other, keys, 5)
		Eventually(here.progressTo).WithArguments(ctx, other).
			WithTimeout(10 * time.Second).
			Should(HaveField("Details.Newest",
				HaveValue(BeNumerically(">=", 5*telem.SecondTS)),
			))
	})

	Describe("A link that is not connected", func() {
		notConnected := func(name string) types.GomegaMatcher {
			return SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Cannot copy to "+name),
				HaveField("Description", "The link to "+name+" is not connected. The "+
					"copy goes on by itself when it is connected again. Settings "+
					"shows why it is not."),
			)
		}

		It("Should show in the status at a start", func(ctx SpecContext) {
			here.channels(ctx, nil, "p_01")
			t := here.newTask(ctx, "Copy", wholeCore(here.LinkDown(ctx, "Core C")))
			DeferCleanup(here.start(ctx, t))
			Eventually(here.statusOf).WithArguments(ctx, t).
				WithTimeout(20 * time.Second).
				Should(notConnected("Core C"))
		})

		It("Should show in the status while the task works", func(ctx SpecContext) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			t := here.newTask(ctx, "Copy", everything())
			DeferCleanup(here.start(ctx, t))
			here.arrive(ctx, other, keys, 1)
			// dial makes line dial the address of route.
			dial := func(route link.DialRoute) {
				GinkgoHelper()
				Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return here.Link.NewWriter(tx).Apply(ctx, line, link.NewSetAction(
						link.SetPayload{
							Path: []string{"route", "address"}, Value: route.Address,
						},
					))
				})).To(Succeed())
			}
			routeOf := func(key link.Key) link.DialRoute {
				GinkgoHelper()
				var l link.Link
				Expect(here.Link.NewRetrieve().
					Where(link.MatchKeys(key)).
					Entry(&l).
					Exec(ctx, here.DB)).To(Succeed())
				route, ok := l.Route.Variant.(link.DialRoute)
				Expect(ok).To(BeTrue())
				return route
			}
			route := routeOf(line)
			dial(routeOf(here.LinkDown(ctx, "Core C")))
			Eventually(here.statusOf).WithArguments(ctx, t).
				WithTimeout(20 * time.Second).
				Should(notConnected("Core B"))
			Eventually(here.progressTo).WithArguments(ctx, other).
				WithTimeout(10 * time.Second).
				Should(HaveField("Description", "The other Core has a copy of 1 "+
					"channel. Older samples are not counted yet."))

			By("Copying a channel of that time once the link is back")
			added := here.channels(ctx, nil, "p_02")
			here.store(ctx, added, 2)
			dial(route)
			here.arrive(ctx, other, added, 2)
		})
	})

	It("Should refuse a link that leads back to this Core", func(ctx SpecContext) {
		cfg := everything()
		cfg.Link = here.LinkTo(ctx, here.Core, "Myself")
		t := here.newTask(ctx, "Copy", cfg)
		DeferCleanup(here.start(ctx, t))
		Eventually(here.statusOf).WithArguments(ctx, t).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Description", ContainSubstring("leads back to this Core")),
			))
	})

	Describe("Sources", func() {
		It("Should apply the nearest source to each channel", func(ctx SpecContext) {
			keys := here.channels(ctx, nil, "all", "half", "none")
			here.store(ctx, keys, 1, 2, 3, 4)
			cfg := everything()
			cfg.Sources = append(
				cfg.Sources,
				linkcopy.Source{
					Item:        item(keys[1]),
					Every:       2,
					Aggregation: telem.AggregationDecimate,
				},
				linkcopy.Source{
					Item:        item(keys[2]),
					Every:       1,
					Aggregation: telem.AggregationDecimate,
					Excluded:    true,
				},
			)
			DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", cfg)))
			here.arrive(ctx, other, keys[:1], 1, 2, 3, 4)
			here.arrive(ctx, other, keys[1:2], 1, 3)
			Expect(here.copyOf(ctx, other, keys[2])).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should copy averages and extremes, and note it on their copies", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "all", "mean", "ends")
			// Sample 9 starts the third group, so the second one goes out.
			here.store(ctx, keys, 1, 2, 3, 4, 5, 6, 7, 8, 9)
			cfg := everything()
			cfg.Sources = append(cfg.Sources, linkcopy.Source{
				Item: item(keys[1]), Every: 4, Aggregation: telem.AggregationAverage,
			}, linkcopy.Source{
				Item: item(keys[2]), Every: 4, Aggregation: telem.AggregationMinMax,
			})
			DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", cfg)))
			here.arrive(ctx, other, keys[:1], 1, 2, 3, 4, 5, 6, 7, 8, 9)
			here.arrive(ctx, other, keys[1:2], 2, 6)
			here.arrive(ctx, other, keys[2:], 1, 4, 5, 8)
			for i, reduced := range []bool{false, true, true} {
				Expect(here.copyOf(ctx, other, keys[i])).
					To(HaveField("Reduced", reduced))
			}
		})

		It("Should note on a copy that it gets averages from now on", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1, 2)
			t := here.newTask(ctx, "Copy", everything())
			stop := here.start(ctx, t)
			here.arrive(ctx, other, keys, 1, 2)
			Expect(here.copyOf(ctx, other, keys[0])).To(HaveField("Reduced", false))
			here.settle(ctx, keys, 2)
			stop()
			averages := everything()
			averages.Sources = []linkcopy.Source{{
				Every: 2, Aggregation: telem.AggregationAverage,
			}}
			t.Config = encode(averages)
			here.setTask(ctx, t)
			stop = here.start(ctx, t)
			here.store(ctx, keys, 11, 13, 14)
			here.arrive(ctx, other, keys, 1, 2, 12)
			Expect(here.copyOf(ctx, other, keys[0])).To(HaveField("Reduced", true))
			here.settle(ctx, keys, 13)
			stop()
			t.Config = encode(everything())
			here.setTask(ctx, t)
			DeferCleanup(here.start(ctx, t))
			here.store(ctx, keys, 21, 22)
			here.arrive(ctx, other, keys, 1, 2, 12, 14, 21, 22)
			Expect(here.copyOf(ctx, other, keys[0])).To(HaveField("Reduced", true))
		})

		It("Should copy the first sample of each group of text", func(
			ctx SpecContext,
		) {
			text := channel.Channel{Name: "state", DataType: telem.StringT}
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Channel.NewWriter(tx).Create(ctx, &text)
			})).To(Succeed())
			w := MustSucceed(here.openWriter(ctx, channel.Keys{text.Key()}))
			MustSucceed(w.Write(framer.Frame{}.
				Append(w.Clocks()[text.Key()], telem.NewSeriesSecondsTSV(1, 2, 3)).
				Append(text.Key(), telem.NewSeriesV("idle", "fill", "fire"))))
			Expect(w.Close()).To(Succeed())
			cfg := everything()
			cfg.Sources[0].Every = 2
			cfg.Sources[0].Aggregation = telem.AggregationAverage
			DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", cfg)))
			Eventually(here.copyOf).WithArguments(ctx, other, text.Key()).
				WithTimeout(20 * time.Second).
				Should(HaveField("Reduced", false))
			held := MustSucceed(here.copyOf(ctx, other, text.Key()))
			Eventually(func() []string {
				return other.StoredAs[string](ctx, held.Key())
			}).WithTimeout(20 * time.Second).Should(Equal([]string{"idle", "fire"}))
		})

		DescribeTable(
			"Should copy nothing for an item that was deleted here, and name it",
			func(
				ctx SpecContext,
				named func(project.Key, group.Key, channel.Key) linkcopy.Item,
				remove func(
					context.Context, gorp.Tx, project.Key, group.Key, channel.Key,
				) error,
				kind string,
			) {
				p := project.Project{Name: "Engine"}
				folder := group.Group{Name: "Tanks", Scope: resource.TypeChannel}
				Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
					if err := here.Project.NewWriter(tx).Create(ctx, &p); err != nil {
						return err
					}
					folder.Parent = new(project.ResourceID(p.Key))
					return here.Group.NewWriter(tx).Create(ctx, &folder)
				})).To(Succeed())
				keys := append(
					here.channels(ctx, nil, "other", "copied"),
					here.channels(ctx, &folder.Key, "p_01")...,
				)
				here.store(ctx, keys, 1)
				gone := named(p.Key, folder.Key, keys[2])
				cfg := everything()
				cfg.Sources = []linkcopy.Source{
					{
						Item:        &gone,
						Every:       1,
						Aggregation: telem.AggregationDecimate,
					},
					{
						Item:        item(keys[1]),
						Every:       1,
						Aggregation: telem.AggregationDecimate,
					},
				}
				t := here.newTask(ctx, "Copy", cfg)
				Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return remove(ctx, tx, p.Key, folder.Key, keys[2])
				})).To(Succeed())
				DeferCleanup(here.start(ctx, t))
				Eventually(here.statusOf).WithArguments(ctx, t).
					WithTimeout(10 * time.Second).
					Should(SatisfyAll(
						HaveField("Variant", status.VariantWarning),
						HaveField("Message", "1 "+kind+" deleted on this Core"),
					))
				here.arrive(ctx, other, keys[1:2], 1)
				Expect(here.copyOf(ctx, other, keys[0])).Error().
					To(MatchError(query.ErrNotFound))
			},
			Entry("a project",
				func(key project.Key, _ group.Key, _ channel.Key) linkcopy.Item {
					return linkcopy.Item{Variant: linkcopy.ProjectItem{Project: key}}
				},
				func(
					ctx context.Context,
					tx gorp.Tx,
					key project.Key,
					_ group.Key,
					_ channel.Key,
				) error {
					return here.Project.NewWriter(tx).Delete(ctx, key)
				}, "project"),
			Entry("a folder",
				func(_ project.Key, key group.Key, _ channel.Key) linkcopy.Item {
					return linkcopy.Item{Variant: linkcopy.GroupItem{Group: key}}
				},
				func(
					ctx context.Context,
					tx gorp.Tx,
					_ project.Key,
					key group.Key,
					held channel.Key,
				) error {
					// A folder that holds a channel cannot be deleted.
					if err := here.Channel.NewWriter(tx).
						Delete(ctx, held, false); err != nil {
						return err
					}
					return here.Group.NewWriter(tx).Delete(ctx, key)
				}, "folder"),
			Entry("a channel",
				func(_ project.Key, _ group.Key, key channel.Key) linkcopy.Item {
					return *item(key)
				},
				func(
					ctx context.Context,
					tx gorp.Tx,
					_ project.Key,
					_ group.Key,
					key channel.Key,
				) error {
					return here.Channel.NewWriter(tx).Delete(ctx, key, false)
				}, "channel"),
		)

		DescribeTable(
			"Should refuse a config",
			func(
				ctx SpecContext,
				sources func(folder group.Key) []linkcopy.Source,
				why string,
			) {
				racks := group.Group{Name: "Racks", Scope: resource.TypeRack}
				Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return here.Group.NewWriter(tx).Create(ctx, &racks)
				})).To(Succeed())
				cfg := everything()
				cfg.Sources = sources(racks.Key)
				Expect(here.LinkCopy.Config.Prepare(
					ctx, here.DB, uuid.New(), "Copy", encode(cfg),
				)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(why)),
				))
			},
			Entry("with the whole Core twice", func(group.Key) []linkcopy.Source {
				return []linkcopy.Source{
					{Every: 1, Aggregation: telem.AggregationDecimate},
					{Every: 2, Aggregation: telem.AggregationDecimate},
				}
			}, "sources.1.item: must not be in the list twice"),
			Entry("with a folder of racks", func(folder group.Key) []linkcopy.Source {
				return []linkcopy.Source{{
					Item:  &linkcopy.Item{Variant: linkcopy.GroupItem{Group: folder}},
					Every: 1, Aggregation: telem.AggregationDecimate,
				}}
			}, "sources.0.item: must be a folder of channels"),
			Entry("with extremes of 5 samples", func(group.Key) []linkcopy.Source {
				return []linkcopy.Source{
					{Every: 5, Aggregation: telem.AggregationMinMax},
				}
			}, "sources.0.every: must be an even number above 2"),
			Entry("with extremes of 2 samples", func(group.Key) []linkcopy.Source {
				return []linkcopy.Source{
					{Every: 2, Aggregation: telem.AggregationMinMax},
				}
			}, "sources.0.every: must be an even number above 2"),
			Entry("that keeps one of zero samples", func(group.Key) []linkcopy.Source {
				return []linkcopy.Source{{}}
			}, "every"),
		)

		It(
			"Should say that there is nothing to copy until there is",
			func(ctx SpecContext) {
				t := here.newTask(ctx, "Copy", everything())
				DeferCleanup(here.start(ctx, t))
				Eventually(here.statusOf).WithArguments(ctx, t).
					WithTimeout(10 * time.Second).
					Should(HaveField("Message", "No channels to copy yet"))
				keys := here.channels(ctx, nil, "p_01")
				here.store(ctx, keys, 1)
				here.arrive(ctx, other, keys, 1)
				Eventually(here.statusOf).WithArguments(ctx, t).
					WithTimeout(10 * time.Second).
					Should(HaveField("Variant", status.VariantSuccess))
			},
		)

		DescribeTable(
			"Should say why a start copies nothing",
			func(
				ctx SpecContext,
				sources func(ctx context.Context) []linkcopy.Source,
				variant status.Variant,
				why string,
			) {
				cfg := everything()
				cfg.Sources = sources(ctx)
				t := here.newTask(ctx, "Copy", cfg)
				DeferCleanup(here.start(ctx, t))
				Eventually(here.statusOf).WithArguments(ctx, t).
					WithTimeout(10 * time.Second).
					Should(SatisfyAll(
						HaveField("Variant", variant),
						HaveField("Description", ContainSubstring(why)),
					))
			},
			Entry(
				"with no source",
				func(context.Context) []linkcopy.Source { return nil },
				status.VariantError,
				"names no channels",
			),
			Entry(
				"with a virtual channel",
				func(ctx context.Context) []linkcopy.Source {
					ch := channel.Channel{
						Name: "virtual", DataType: telem.Int64T, Virtual: true,
					}
					Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return here.Channel.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					return []linkcopy.Source{
						{
							Item:        item(ch.Key()),
							Every:       1,
							Aggregation: telem.AggregationDecimate,
						},
					}
				},
				status.VariantWarning,
				"virtual is virtual, so it has no stored samples. Take",
			),
			Entry(
				"with an average of text",
				func(ctx context.Context) []linkcopy.Source {
					ch := channel.Channel{Name: "state", DataType: telem.StringT}
					Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return here.Channel.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					return []linkcopy.Source{{
						Item:        item(ch.Key()),
						Every:       2,
						Aggregation: telem.AggregationAverage,
					}}
				},
				status.VariantWarning,
				"state has no average, since its data type is string. Take",
			),
			Entry(
				"with an average of true and false",
				func(ctx context.Context) []linkcopy.Source {
					ch := channel.Channel{Name: "open", DataType: telem.BooleanT}
					Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return here.Channel.NewWriter(tx).Create(ctx, &ch)
					})).To(Succeed())
					return []linkcopy.Source{{
						Item:        item(ch.Key()),
						Every:       2,
						Aggregation: telem.AggregationAverage,
					}}
				},
				status.VariantWarning,
				"open has no average, since its data type is bool",
			),
		)
	})

	Describe("Deletes here", func() {
		remove := func(ctx context.Context, keys channel.Keys) {
			GinkgoHelper()
			Expect(here.Framer.DeleteTimeRange(
				ctx, keys, (2 * telem.SecondTS).Range(3*telem.SecondTS),
			)).To(Succeed())
		}
		It("Should cross at the next start when the task was stopped", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1, 2, 3)
			t := here.newTask(ctx, "Copy", everything())
			stop := here.start(ctx, t)
			here.arrive(ctx, other, keys, 1, 2, 3)
			stop()
			remove(ctx, keys)
			here.reopen(ctx)
			DeferCleanup(here.start(ctx, t))
			here.arrive(ctx, other, keys, 1, 3)
		})

		DescribeTable(
			"Should let samples cross that an import stores in place of the newest",
			func(ctx SpecContext, reopens bool) {
				keys := here.channels(ctx, nil, "p_01")
				here.store(ctx, keys, 1)
				here.store(ctx, keys, 5, 6)
				t := here.newTask(ctx, "Copy", everything())
				stop := here.start(ctx, t)
				here.arrive(ctx, other, keys, 1, 5, 6)
				stop()
				Expect(here.Framer.DeleteTimeRange(
					ctx, keys, (5 * telem.SecondTS).Range(9*telem.SecondTS),
				)).To(Succeed())
				if reopens {
					here.reopen(ctx)
				}
				w := MustOpen(here.Framer.OpenWriter(ctx, framer.WriterConfig{
					Keys: keys, Mode: framer.WriterModePersistOnly,
					ControlSubject: control.Subject{Name: "Recorder"},
				}))
				MustSucceed(w.Write(secondsFrame(w, keys, 3, 4)))
				Expect(w.Close()).To(Succeed())
				DeferCleanup(here.start(ctx, t))
				here.arrive(ctx, other, keys, 1, 3, 4)
			},
			Entry("while the task is stopped", false),
			Entry("after the Core started again", true),
		)

		DescribeTable(
			"Should let samples cross that an import stores after the newest went",
			func(
				ctx SpecContext,
				lose func(
					context.Context, *sender, testutil.Core, channel.Keys, *FaultyFS,
				),
				stops bool,
			) {
				fs := WrapFaultyFS(xfs.NewMem())
				from := &sender{
					Core:         testutil.ServeOnFS(ctx, "Core C", fs),
					saveInterval: here.saveInterval,
				}
				StartRun(from.beat)
				from.reopen(ctx)
				keys := from.channels(ctx, nil, "p_01")
				from.store(ctx, keys, 1)
				t := from.newTask(
					ctx,
					"Copy",
					wholeCore(from.LinkTo(ctx, other, "Lab")),
				)
				stop := from.start(ctx, t)
				lose(ctx, from, other, keys, fs)
				if stops {
					stop()
					from.reopen(ctx)
					stop = from.start(ctx, t)
				}
				DeferCleanup(stop)
				Expect(from.Stored(ctx, keys[0])).To(Equal([]int64{1}))
				w := MustOpen(from.Framer.OpenWriter(ctx, framer.WriterConfig{
					Keys: keys, Mode: framer.WriterModePersistOnly,
					ControlSubject: control.Subject{Name: "Recorder"},
				}))
				MustSucceed(w.Write(secondsFrame(w, keys, 3)))
				Expect(w.Close()).To(Succeed())
				from.arrive(ctx, other, keys, 1, 3, 5, 6)
			},
			Entry("in a failed sync", loseInSync, false),
			Entry("in a failed sync, and the Core started again", loseInSync, true),
			Entry("by a retention rule", expireNewest, false),
			Entry(
				"by a retention rule, and the Core started again",
				expireNewest,
				true,
			),
		)

		It("Should let samples cross that an import stores after a crash took the "+
			"newest, and before the copy starts", func(ctx SpecContext) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			here.store(ctx, keys, 5, 6)
			t := here.newTask(ctx, "Copy", wholeCore(here.LinkTo(ctx, other, "Lab")))
			stop := here.start(ctx, t)
			here.arrive(ctx, other, keys, 1, 5, 6)
			stop()
			here.close()
			// No factory hears of this loss, as in a crash.
			Expect(here.Framer.ExpireTimeRange(
				ctx, keys, (5 * telem.SecondTS).Range(9*telem.SecondTS),
			)).To(Succeed())
			here.reopen(ctx)
			w := MustOpen(here.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys: keys, Mode: framer.WriterModePersistOnly,
				ControlSubject: control.Subject{Name: "Recorder"},
			}))
			MustSucceed(w.Write(secondsFrame(w, keys, 3)))
			Expect(w.Close()).To(Succeed())
			DeferCleanup(here.start(ctx, t))
			here.arrive(ctx, other, keys, 1, 3, 5, 6)
		})

		It("Should not cross when the copy keeps deleted samples", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1, 2, 3)
			cfg := everything()
			cfg.KeepsDeleted = true
			DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", cfg)))
			here.arrive(ctx, other, keys, 1, 2, 3)
			remove(ctx, keys)
			here.store(ctx, keys, 9)
			here.arrive(ctx, other, keys, 1, 2, 3, 9)
		})

		DescribeTable(
			"Should cross only from when the copy no longer keeps deleted samples",
			func(ctx SpecContext, reopens bool) {
				keys := here.channels(ctx, nil, "p_01")
				here.store(ctx, keys, 1, 2, 3)
				cfg := everything()
				cfg.KeepsDeleted = true
				t := here.newTask(ctx, "Copy", cfg)
				stop := here.start(ctx, t)
				here.arrive(ctx, other, keys, 1, 2, 3)
				here.settle(ctx, keys, 3)
				stop()
				remove(ctx, keys)
				if reopens {
					here.reopen(ctx)
				}
				cfg.KeepsDeleted = false
				t.Config = encode(cfg)
				DeferCleanup(here.start(ctx, t))
				here.store(ctx, keys, 9)
				here.arrive(ctx, other, keys, 1, 2, 3, 9)
				Expect(here.Framer.DeleteTimeRange(
					ctx, keys, (3 * telem.SecondTS).Range(4*telem.SecondTS),
				)).To(Succeed())
				here.arrive(ctx, other, keys, 1, 2, 9)
			},
			Entry("after a stop", false),
			Entry("after the Core started again", true),
		)
	})

	It("Should copy the older samples once the task copies from an earlier time", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2, 3, 4)
		cfg := everything()
		cfg.From = 3 * telem.SecondTS
		t := here.newTask(ctx, "Copy", cfg)
		stop := here.start(ctx, t)
		here.arrive(ctx, other, keys, 3, 4)
		stop()
		cfg.From = 2 * telem.SecondTS
		t.Config = encode(cfg)
		DeferCleanup(here.start(ctx, t))
		here.arrive(ctx, other, keys, 2, 3, 4)
	})

	It("Should copy every sample with a new task after one from a later time", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2, 10)
		cfg := everything()
		cfg.From = 5 * telem.SecondTS
		first := here.newTask(ctx, "First", cfg)
		stop := here.start(ctx, first)
		here.arrive(ctx, other, keys, 10)
		stop()
		here.deleteTask(ctx, first)
		DeferCleanup(here.start(ctx, here.newTask(ctx, "Second", everything())))
		here.arrive(ctx, other, keys, 1, 2, 10)
	})

	It("Should copy a sample that came late between two starts", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		here.store(ctx, keys, 9)
		t := here.newTask(ctx, "Copy", everything())
		stop := here.start(ctx, t)
		here.arrive(ctx, other, keys, 1, 9)
		stop()
		here.store(ctx, keys, 5)
		DeferCleanup(here.start(ctx, t))
		here.arrive(ctx, other, keys, 1, 5, 9)
	})

	Describe("Unsent", func() {
		It("Should answer again and again while the progress saves", func(
			ctx SpecContext,
		) {
			here.saveInterval = telem.Millisecond
			here.reopen(ctx)
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			DeferCleanup(here.start(ctx, here.newTask(ctx, "Copy", everything())))
			here.arrive(ctx, other, keys, 1)
			here.settle(ctx, keys, 1)
			for range 2000 {
				Expect(here.factory.Unsent(ctx)).To(HaveLen(1))
			}
		})

		It("Should hold what the other Core does not have, also while stopped", func(
			ctx SpecContext,
		) {
			Expect(here.factory.Unsent(ctx)).To(BeEmpty())
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1, 2)
			t := here.newTask(ctx, "Copy", everything())
			stop := here.start(ctx, t)
			here.arrive(ctx, other, keys, 1, 2)
			here.settle(ctx, keys, 2)
			stop()
			here.store(ctx, keys, 8)
			Expect(here.factory.Unsent(ctx)).To(ConsistOf(SatisfyAll(
				HaveField("Task", "Copy"),
				HaveField("Channel", keys[0]),
				HaveField("TimeRange.Start", And(
					BeNumerically(">", 2*telem.SecondTS),
					BeNumerically("<=", 8*telem.SecondTS),
				)),
				HaveField("TimeRange.End", telem.TimeStampMax),
			)))
		})
	})
})
