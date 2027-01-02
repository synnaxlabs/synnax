// Copyright 2027 Synnax Labs, Inc.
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
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gleak"
	"github.com/samber/lo"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/ranges"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// sender is a Core that copies channels to other ones.
type sender struct {
	testutil.Core
	runtime *runtime.Runtime
	// saveInterval is that of the next runtime.
	saveInterval telem.TimeSpan
	// isSlow makes the next runtime follow changes and try again only after an hour.
	isSlow bool
	// lines holds what carries each link that linkTo made.
	lines map[link.Key]*testutil.Proxy
	close func()
}

func serveSender(ctx context.Context, name string) *sender {
	GinkgoHelper()
	return openSender(ctx, testutil.Serve(ctx, name))
}

func openSender(ctx context.Context, c testutil.Core) *sender {
	GinkgoHelper()
	s := &sender{
		Core:         c,
		saveInterval: 50 * telem.Millisecond,
		lines:        make(map[link.Key]*testutil.Proxy),
	}
	s.reopen(ctx)
	return s
}

// linkTo links s to to over a line that cut and restore break and repair.
func (s *sender) linkTo(ctx context.Context, to testutil.Core, name string) link.Key {
	GinkgoHelper()
	key, line := s.LinkThrough(ctx, to, name)
	s.lines[key] = line
	return key
}

func (s *sender) cut(key link.Key) { s.lines[key].Cut() }

func (s *sender) restore(key link.Key) { s.lines[key].Restore() }

// policies is what a spec makes a sender copy over one link.
type policies struct {
	replication.Destination
	rules []replication.Rule
}

// wholeCore returns the policies that copy every channel that a spec makes.
func wholeCore(to link.Key) policies {
	return wholeCoreAs(to, replication.Samples{Variant: replication.AllSamples{}})
}

// wholeCoreAs returns the policies that copy samples of every channel.
func wholeCoreAs(to link.Key, samples replication.Samples) policies {
	return policies{
		Link:  to,
		rules: []replication.Rule{{Link: to, Everything: true, Samples: samples}},
	}
}

// only returns the policies that copy only the given parts, each with a policy of its
// own.
func only(to link.Key, parts ...resource.ID) policies {
	p := policies{Link: to}
	for _, part := range parts {
		p = p.with(part, replication.Samples{Variant: replication.AllSamples{}})
	}
	return p
}

// with returns p with one more policy, for samples of part.
func (p policies) with(part resource.ID, samples replication.Samples) policies {
	p.rules = append(slices.Clone(p.rules), replication.Rule{
		Link: p.Link, Targets: []resource.ID{part}, Samples: samples,
	})
	return p
}

// except returns p whose first policy leaves out parts.
func (p policies) except(parts ...resource.ID) policies {
	p.rules = slices.Clone(p.rules)
	p.rules[0].Except = parts
	return p
}

// reduced returns the samples with at most rate values a second.
func reduced(rate telem.Rate, aggregation telem.Aggregation) replication.Samples {
	return replication.Samples{Variant: replication.ReducedSamples{
		Rate: rate, Aggregation: aggregation,
	}}
}

// apply stores p in place of all policies of its link.
func (s *sender) apply(ctx context.Context, p policies) {
	GinkgoHelper()
	Expect(s.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var stored []replication.Rule
		if err := s.Replication.NewRetrieve().
			Entries(&stored).
			Exec(ctx, tx); err != nil {
			return err
		}
		w := s.Replication.NewWriter(tx)
		for _, r := range stored {
			if r.Link == p.Link {
				if err := w.Delete(ctx, r.Key); err != nil {
					return err
				}
			}
		}
		if err := w.SetDestination(ctx, p.Destination); err != nil {
			return err
		}
		rules := slices.Clone(p.rules)
		return w.CreateMany(ctx, &rules)
	})).To(Succeed())
}

// awaitPolicies waits until the runtime of s has read the policies of now. The look
// that drops the status of a link comes after a whole look, which saw them.
func (s *sender) awaitPolicies(ctx context.Context) {
	GinkgoHelper()
	spare := s.LinkDown(ctx, "Core Z")
	s.apply(ctx, wholeCore(spare))
	Eventually(func() error {
		_, err := s.statusOf(ctx, spare)
		return err
	}).WithTimeout(10 * time.Second).Should(Succeed())
	s.apply(ctx, policies{Link: spare})
	s.loseStatus(ctx, spare)
	s.deleteLink(ctx, spare)
}

// stopCopies stores to, deletes the policies of its link, and waits until nothing
// copies over that link. A new copy has no status yet, so the lack of one proves
// nothing.
func (s *sender) stopCopies(ctx context.Context, to replication.Destination) {
	GinkgoHelper()
	s.apply(ctx, policies{Destination: to})
	s.awaitPolicies(ctx)
}

// awaitWarning waits until the status of the copies over the link with key warns, as it
// does once a try failed.
func (s *sender) awaitWarning(ctx context.Context, key link.Key) {
	GinkgoHelper()
	Eventually(s.statusOf).WithArguments(ctx, key).
		WithTimeout(20 * time.Second).
		Should(HaveField("Variant", status.VariantWarning))
}

// reopen closes the runtime of s and opens a new one, as a restart of the Core does.
func (s *sender) reopen(ctx context.Context) {
	GinkgoHelper()
	if s.close != nil {
		s.close()
	} else {
		// One runtime at a time can hold the progress of a Core.
		Expect(s.ReplicationRuntime.Close()).To(Succeed())
	}
	follow, retry := 50*telem.Millisecond, 10*time.Millisecond
	if s.isSlow {
		follow, retry = telem.Hour, time.Hour
	}
	s.runtime = MustSucceed(runtime.Open(ctx, runtime.Config{
		// Ginkgo shows the log of a spec that fails.
		Instrumentation: JSONInstrumentation(GinkgoWriter),
		DB:              s.DB,
		Status:          s.Status,
		Replication:     s.Replication,
		Link:            s.Link,
		ClusterKey:      s.ClusterKey,
		Project:         s.Project,
		Group:           s.Group,
		Channel:         s.Channel,
		Framer:          s.Framer,
		Range:           s.Ranger,
		Pair:            s.RangeMetadata,
		Label:           s.Label,
		Color:           s.Color,
		SaveInterval:    s.saveInterval,
		FollowInterval:  follow,
		Retry: breaker.Config{
			BaseInterval: retry, MaxInterval: max(retry, 10*time.Second),
		},
	}))
	r := s.runtime
	stop := StartRun(r.Run)
	s.close = sync.OnceFunc(func() {
		GinkgoHelper()
		Expect(r.Close()).To(Succeed())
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

// openControlled opens a writer to keys on core once nobody else controls them. The
// writer of a copy keeps control for a moment after its link was cut, and the samples
// of a writer with no control are dropped with no error.
func openControlled(
	ctx context.Context,
	core testutil.Core,
	keys channel.Keys,
) (w *framer.Writer) {
	GinkgoHelper()
	Eventually(func() (err error) {
		w, err = core.Framer.OpenWriter(ctx, framer.WriterConfig{
			Keys:              keys,
			TimeGroups:        []channel.Keys{keys},
			ControlSubject:    control.Subject{Name: "Recorder"},
			ErrOnUnauthorized: new(true),
		})
		return err
	}).WithTimeout(20 * time.Second).Should(Succeed())
	return w
}

// deleteLink deletes the link with key and its policies.
func (s *sender) deleteLink(ctx context.Context, key link.Key) {
	GinkgoHelper()
	Expect(s.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return s.Link.NewWriter(tx).Delete(ctx, key)
	})).To(Succeed())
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

// memoryOf returns what s stores of its copy to to.
func (s *sender) memoryOf(
	ctx context.Context,
	to testutil.Core,
) (*runtime.Memory, error) {
	stored := gorp.WrapReader[uuid.UUID, *runtime.Memory](s.DB)
	return stored.Get(ctx, to.ClusterKey)
}

// memories returns how many records s stores of its copies, also of damaged ones.
func (s *sender) memories(context.Context) int {
	GinkgoHelper()
	return countEntries[uuid.UUID, *runtime.Memory](s.DB) +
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

// statusOf returns the status of the copies over the link with key.
func (s *sender) statusOf(
	ctx context.Context,
	key link.Key,
) (status.Status[runtime.Details], error) {
	var stat status.Status[runtime.Details]
	err := s.Status.NewRetrieve[runtime.Details]().
		Where(status.MatchKeys[runtime.Details](statusKey(key))).
		Entry(&stat).
		Exec(ctx, s.DB)
	return stat, err
}

// statusKey returns the key of the status of the copies over the link with key.
func statusKey(key link.Key) status.Key { return "replication:" + key.String() }

// loseStatus waits until the link with key has no status of its copies.
func (s *sender) loseStatus(ctx context.Context, key link.Key) {
	GinkgoHelper()
	Eventually(func() error {
		_, err := s.statusOf(ctx, key)
		return err
	}).WithTimeout(10*time.Second).Should(
		MatchError(query.ErrNotFound), s.describeCopies(ctx),
	)
}

// describeCopies returns what describes, for a wait that fails, the copies of s over
// each of its links.
func (s *sender) describeCopies(ctx context.Context) func() string {
	return func() string {
		var links []link.Link
		if err := s.Link.NewRetrieve().
			Entries(&links).
			Exec(ctx, s.DB); err != nil {
			return "The links do not load: " + err.Error()
		}
		var b strings.Builder
		fmt.Fprintf(&b, "The Core has %d links.\n", len(links))
		for _, l := range links {
			stat, err := s.statusOf(ctx, l.Key)
			if err != nil {
				fmt.Fprintf(&b, "%s has no status: %v\n", l.Name, err)
				continue
			}
			fmt.Fprintf(
				&b, "%s, %s at %s: %s. %s %+v\n",
				l.Name, stat.Variant, stat.Time, stat.Message, stat.Description,
				stat.Details,
			)
		}
		return b.String()
	}
}

// writerOf returns the key of the writer that has control on to of the copy of key.
func (s *sender) writerOf(
	ctx context.Context,
	to testutil.Core,
	key channel.Key,
) string {
	GinkgoHelper()
	held := MustSucceed(s.copyOf(ctx, to, key))
	states := to.Control.Retrieve(held.Key())
	if len(states) == 0 {
		return ""
	}
	return states[0].Subject.Key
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
	Eventually(s.runtime.Owed).WithArguments(ctx).WithTimeout(20 * time.Second).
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
			WithTimeout(20*time.Second).
			ShouldNot(BeZero(), s.describeCopies(ctx))
		held := MustSucceed(s.copyOf(ctx, to, key))
		Eventually(func() []int64 { return to.Stored(ctx, held.Key()) }).
			WithTimeout(20*time.Second).
			Should(Equal(values), s.describeCopies(ctx))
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
		line = here.linkTo(ctx, other, "Core B")
	})
	everything := func() policies { return wholeCore(line) }

	It("Should copy again what the other Core lost when it was rebuilt", func(
		ctx SpecContext,
	) {
		through := here.linkTo(ctx, other, "Lab")
		cfg := wholeCore(through)
		keys := here.channels(ctx, nil, "p_01", "p_02", "p_03")
		here.store(ctx, keys, 1, 2)
		here.apply(ctx, cfg)
		here.arrive(ctx, other, keys, 1, 2)
		deleteThere := func(key channel.Key, message string) {
			GinkgoHelper()
			here.cut(through)
			deleteChannel(ctx, other, MustSucceed(here.copyOf(ctx, other, key)).Key())
			here.restore(through)
			Eventually(here.statusOf).WithArguments(ctx, through).
				WithTimeout(10 * time.Second).
				Should(HaveField("Message", message))
		}
		deleteThere(keys[0], "1 channel was deleted on Lab")
		backup := other.Backup(ctx)
		deleteThere(keys[1], "2 channels were deleted on Lab")
		added := here.channels(ctx, nil, "p_04")
		here.store(ctx, added, 3)
		here.arrive(ctx, other, added, 3)

		here.cut(through)
		other = testutil.ServeRebuilt(ctx, "Lab", backup)
		here.lines[through].LeadTo(other)
		here.restore(through)
		here.arrive(ctx, other, keys[1:], 1, 2)
		here.arrive(ctx, other, added, 3)
		Expect(here.copyOf(ctx, other, keys[0])).Error().
			To(MatchError(query.ErrNotFound))
		Eventually(here.statusOf).WithArguments(ctx, through).
			WithTimeout(10 * time.Second).
			Should(HaveField("Message", "1 channel was deleted on Lab"))
		Eventually(here.memoryOf).WithArguments(ctx, other).
			WithTimeout(10 * time.Second).
			Should(HaveField("Store", other.Core.StoreKey()))
	})

	It("Should hold back what a rebuilt Core lost when a cut ends the start", func(
		ctx SpecContext,
	) {
		through := here.linkTo(ctx, other, "Lab")
		backup := other.Backup(ctx)
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		here.apply(ctx, wholeCore(through))
		here.arrive(ctx, other, keys, 1, 2)
		here.settle(ctx, keys, 2)
		here.cut(through)
		other = testutil.ServeRebuilt(ctx, "Lab", backup)
		here.lines[through].LeadTo(other)
		isMade := make(chan struct{})
		cut := sync.OnceFunc(func() {
			here.cut(through)
			close(isMade)
		})
		DeferCleanup(other.DB.Observe().OnChange(
			func(_ context.Context, c gorp.Commit) {
				for range other.Channel.Changes(c) {
					cut()
				}
			},
		))
		here.restore(through)
		Eventually(isMade).WithTimeout(20 * time.Second).Should(BeClosed())
		Eventually(here.statusOf).WithArguments(ctx, through).
			WithTimeout(20 * time.Second).
			Should(HaveField("Message", "The link is not connected"))
		Expect(here.runtime.Owed(ctx)).To(ConsistOf(SatisfyAll(
			HaveField("Channel", keys[0]),
			HaveField("TimeRange.Start", telem.TimeStamp(0)),
		)))
		here.restore(through)
		here.arrive(ctx, other, keys, 1, 2)
	})

	It("Should go on as soon as its link is up", func(ctx SpecContext) {
		through := here.linkTo(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		here.apply(ctx, wholeCore(through))
		here.arrive(ctx, other, keys, 1)
		here.cut(through)
		// From here on, only the link can end a wait in time.
		here.isSlow = true
		here.reopen(ctx)
		here.store(ctx, keys, 9)
		here.awaitWarning(ctx, through)
		here.restore(through)
		here.arrive(ctx, other, keys, 1, 9)
	})

	It("Should go on as soon as its link is up again after a cut", func(
		ctx SpecContext,
	) {
		here.isSlow = true
		here.reopen(ctx)
		through := here.linkTo(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		here.apply(ctx, wholeCore(through))
		here.arrive(ctx, other, keys, 1)
		here.cut(through)
		here.store(ctx, keys, 9)
		here.awaitWarning(ctx, through)
		here.restore(through)
		here.arrive(ctx, other, keys, 1, 9)
	})

	It("Should hold back a lost channel until a rebuilt Core takes it again", func(
		ctx SpecContext,
	) {
		through := here.linkTo(ctx, other, "Lab")
		backup := other.Backup(ctx)
		keys := here.channels(ctx, nil, "p_01", "p_02")
		here.store(ctx, keys, 1, 2)
		here.apply(ctx, wholeCore(through))
		here.arrive(ctx, other, keys, 1, 2)
		here.cut(through)
		other = testutil.ServeRebuilt(ctx, "Lab", backup)
		held := newChannel(ctx, other, channel.Channel{Name: "p_01"})
		here.lines[through].LeadTo(other)
		isHeldBack := ContainElement(SatisfyAll(
			HaveField("Channel", keys[0]),
			HaveField("TimeRange.Start", telem.TimeStamp(0)),
		))
		here.restore(through)
		here.arrive(ctx, other, keys[1:], 1, 2)
		Eventually(here.statusOf).WithArguments(ctx, through).
			WithTimeout(20 * time.Second).
			Should(HaveField("Message", "1 path is not free on Lab"))
		Expect(here.runtime.Owed(ctx)).To(isHeldBack)

		By("Holding it back also after a restart of this Core")
		here.reopen(ctx)
		Expect(here.runtime.Owed(ctx)).To(isHeldBack)
		here.store(ctx, keys, 3)
		here.arrive(ctx, other, keys[1:], 1, 2, 3)
		Expect(here.runtime.Owed(ctx)).To(isHeldBack)

		By("Copying it by itself once its path is free there")
		deleteChannel(ctx, other, held)
		here.arrive(ctx, other, keys, 1, 2, 3)
		Eventually(here.runtime.Owed).WithArguments(ctx).
			WithTimeout(20 * time.Second).
			ShouldNot(isHeldBack)
	})

	It("Should send ranges to a rebuilt Core that gets no channel", func(
		ctx SpecContext,
	) {
		through := here.linkTo(ctx, other, "Lab")
		backup := other.Backup(ctx)
		here.apply(ctx, wholeCore(through))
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
		here.cut(through)
		other = testutil.ServeRebuilt(ctx, "Lab", backup)
		here.lines[through].LeadTo(other)
		here.restore(through)
		arrives("After")
	})

	It("Should write no channel there when nothing changed here", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01", "p_02", "p_03")
		here.store(ctx, keys, 1)
		here.apply(ctx, everything())
		here.arrive(ctx, other, keys, 1)
		here.cut(line)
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
		here.restore(line)
		here.store(ctx, keys, 5)
		here.arrive(ctx, other, keys, 1, 5)
		// The samples and the name cross on their own, in any order.
		Eventually(here.copyOf).WithArguments(ctx, other, keys[1]).
			WithTimeout(10 * time.Second).
			Should(HaveField("Name", "p_04"))
		changed := MustSucceed(here.copyOf(ctx, other, keys[1]))
		Eventually(written).Should(Receive(Equal(changed.Key())))
		Expect(written).ToNot(Receive())
	})

	Describe("A change while the copy works", func() {
		var (
			keys  channel.Keys
			tanks group.Group
		)
		// writerOf returns the key of the writer that has control of the copy of key.
		writerOf := func(ctx context.Context, key channel.Key) string {
			GinkgoHelper()
			return here.writerOf(ctx, other, key)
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
			here.apply(ctx, everything().except(group.ResourceID(tanks.Key)))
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

		It("Should go on without a cut when an excluded folder is deleted", func(
			ctx SpecContext,
		) {
			before := writerOf(ctx, keys[0])
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Group.NewWriter(tx).Delete(ctx, tanks.Key)
			})).To(Succeed())
			Consistently(writerOf).WithArguments(ctx, keys[0]).
				WithTimeout(500 * time.Millisecond).
				Should(Equal(before))
		})

		It("Should not make a copy again that a person deleted there", func(
			ctx SpecContext,
		) {
			held := MustSucceed(here.copyOf(ctx, other, keys[0]))
			// The other Core refuses the delete while this one writes to the copy.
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
			Eventually(here.statusOf).WithArguments(ctx, line).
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

	It(
		"Should go on with the others when a channel with a policy becomes a metric",
		func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01", "p_02")
			here.store(ctx, keys, 1)
			here.apply(ctx, only(line, channel.ResourceIDsFromKeys(keys)...))
			here.arrive(ctx, other, keys, 1)
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Channel.NewWriter(tx).SetGroup(
					ctx, new(here.Metrics.Folder()), keys[0],
				)
			})).To(Succeed())
			Eventually(here.writerOf).WithArguments(ctx, other, keys[0]).
				WithTimeout(10 * time.Second).
				Should(BeEmpty())
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys[1:], 1, 5)
			here.arrive(ctx, other, keys[:1], 1)

			By("Going on with the others after a restart")
			here.reopen(ctx)
			here.store(ctx, keys, 9)
			here.arrive(ctx, other, keys[1:], 1, 5, 9)
		},
	)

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
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1)
			here.ApplyTo(ctx, keys[0], setPSI)
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys, 1, 5)
			Expect(here.copyOf(ctx, other, keys[0])).To(SatisfyAll(
				HaveField("Unit", firstPSI),
				HaveField("Units", units{firstPSI: "psi"}),
			))
			Expect(unitsOf(ctx, 0, 3)).To(Equal([]channel.UnitKey{0}))
			Expect(unitsOf(ctx, 3, 9)).To(Equal([]channel.UnitKey{firstPSI}))
			here.ApplyTo(ctx, keys[0], labelBar)
			Eventually(here.copyOf).WithArguments(ctx, other, keys[0]).
				WithTimeout(10 * time.Second).
				Should(HaveField("Units", units{0: "bar", firstPSI: "psi"}))
		})

		It("Should go on when a channel gets a unit, with no new attempt", func(
			ctx SpecContext,
		) {
			// An attempt that ends, or a wait for the next look, now ends the spec.
			here.isSlow = true
			here.reopen(ctx)
			keys = append(keys, here.channels(ctx, nil, "p_02")...)
			here.store(ctx, keys, 1)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1)
			here.ApplyTo(ctx, keys[0], setPSI, labelBar)
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys, 1, 5)
			here.store(ctx, keys, 6)
			here.arrive(ctx, other, keys, 1, 5, 6)
			Expect(here.copyOf(ctx, other, keys[0])).
				To(HaveField("Units", units{0: "bar", firstPSI: "psi"}))
			Expect(unitsOf(ctx, 0, 3)).To(Equal([]channel.UnitKey{0}))
			Expect(unitsOf(ctx, 3, 9)).To(Equal([]channel.UnitKey{firstPSI}))
			Eventually(here.statusOf).WithArguments(ctx, line).
				WithTimeout(10 * time.Second).
				Should(HaveField("Variant", status.VariantSuccess))
		})

		It("Should keep the unit that a person gives a copy of a channel without one",
			func(ctx SpecContext) {
				here.store(ctx, keys, 1)
				here.apply(ctx, everything())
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
			here.apply(ctx, everything())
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
			Eventually(here.statusOf).WithArguments(ctx, line).
				WithTimeout(10 * time.Second).
				Should(SatisfyAll(
					HaveField("Variant", status.VariantError),
					HaveField("Message", "1 channel not copied"),
					HaveField("Description", SatisfyAll(
						ContainSubstring("Core B refused the units of `p_01`"),
						ContainSubstring("Script"),
					)),
				))
			here.arrive(ctx, other, keys, 1)

			By("Going on once the writer there closes")
			Expect(script.Close()).To(Succeed())
			here.arrive(ctx, other, keys, 1, 5)
			Expect(unitsOf(ctx, 3, 9)).To(Equal([]channel.UnitKey{firstPSI}))
			Eventually(here.statusOf).WithArguments(ctx, line).
				WithTimeout(10 * time.Second).
				Should(HaveField("Variant", status.VariantSuccess))
		})

		It("Should wait for the units of its only channel, with what it owes", func(
			ctx SpecContext,
		) {
			here.store(ctx, keys, 1, 2)
			here.apply(ctx, everything())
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
				Eventually(here.statusOf).WithArguments(ctx, line).
					WithTimeout(10 * time.Second).
					Should(SatisfyAll(
						HaveField("Message", "1 channel not copied"),
						HaveField("Description", ContainSubstring("Script")),
					))
			}
			waits()

			By("Keeping a delete over a restart")
			Expect(here.Framer.DeleteTimeRange(
				ctx, keys, (2 * telem.SecondTS).Range(3*telem.SecondTS),
			)).To(Succeed())
			here.reopen(ctx)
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
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1, 2, 5, 6)
			Expect(unitsOf(ctx, 0, 4)).To(Equal([]channel.UnitKey{0}))
			Expect(unitsOf(ctx, 4, 9)).To(Equal([]channel.UnitKey{firstPSI}))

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
			// Sample 9 starts the third slot, so the second one goes out.
			here.store(ctx, keys, 5, 7, 9)
			here.apply(
				ctx, wholeCoreAs(line, reduced(0.25, telem.AggregationAverage)),
			)
			here.arrive(ctx, other, keys, 2, 6)
			Expect(unitsOf(ctx, 0, 4)).To(Equal([]channel.UnitKey{0}))
			Expect(unitsOf(ctx, 4, 9)).To(Equal([]channel.UnitKey{firstPSI}))
		})
	})

	Describe("A channel that was deleted there", func() {
		var keys channel.Keys
		BeforeEach(func(ctx SpecContext) {
			keys = here.channels(ctx, nil, "p_01", "p_02")
			here.store(ctx, keys, 1, 2)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1, 2)
			here.cut(line)
			deleteChannel(
				ctx,
				other,
				MustSucceed(here.copyOf(ctx, other, keys[0])).Key(),
			)
			here.reopen(ctx)
			here.restore(line)
		})

		It("Should stay deleted, while the channels of its clock go on", func(
			ctx SpecContext,
		) {
			here.store(ctx, keys, 5, 6)
			here.arrive(ctx, other, keys[1:], 1, 2, 5, 6)
			Expect(here.copyOf(ctx, other, keys[0])).Error().
				To(MatchError(query.ErrNotFound))
			Eventually(here.statusOf).WithArguments(ctx, line).
				WithTimeout(10 * time.Second).
				Should(SatisfyAll(
					HaveField("Variant", status.VariantError),
					HaveField("Message", "1 channel was deleted on Core B"),
					HaveField("Description", ContainSubstring("choose \"Copy again\"")),
				))
		})

		It("Should count no more once no policy covers it", func(ctx SpecContext) {
			here.apply(ctx, everything().except(channel.ResourceID(keys[0])))
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys[1:], 1, 2, 5)
			Eventually(here.memoryOf).WithArguments(ctx, other).
				WithTimeout(10 * time.Second).
				Should(HaveField("Deleted", BeEmpty()))
			Eventually(here.statusOf).WithArguments(ctx, line).
				WithTimeout(10 * time.Second).
				Should(SatisfyAll(
					HaveField("Variant", status.VariantSuccess),
					HaveField("Details.Channels", uint32(1)),
				))
		})

		It("Should stay deleted when the policies are made again", func(
			ctx SpecContext,
		) {
			here.stopCopies(ctx, replication.Destination{Link: line})
			here.apply(ctx, everything())
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys[1:], 1, 2, 5)
			Expect(here.copyOf(ctx, other, keys[0])).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should stay deleted when a person deletes the status", func(
			ctx SpecContext,
		) {
			here.close()
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Status.NewWriter(tx).Delete(ctx, statusKey(line))
			})).To(Succeed())
			here.reopen(ctx)
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys[1:], 1, 2, 5)
			Expect(here.copyOf(ctx, other, keys[0])).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("CopyAgain", func() {
		It("Should bring back with all its samples what was deleted there", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01", "p_02")
			here.store(ctx, keys, 1, 2)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1, 2)
			here.cut(line)
			deleteChannel(
				ctx,
				other,
				MustSucceed(here.copyOf(ctx, other, keys[0])).Key(),
			)
			here.restore(line)
			Eventually(here.statusOf).WithArguments(ctx, line).
				WithTimeout(10 * time.Second).
				Should(HaveField("Message", "1 channel was deleted on Core B"))
			Expect(here.runtime.CopyAgain(ctx, line)).To(Succeed())
			here.arrive(ctx, other, keys, 1, 2)
			here.store(ctx, keys, 5)
			here.arrive(ctx, other, keys, 1, 2, 5)
		})

		DescribeTable("Should bring back what went there and not what went here",
			func(ctx SpecContext, reopens bool) {
				keys := here.channels(ctx, nil, "p_01", "p_02")
				here.store(ctx, keys, 1, 2, 3, 4)
				here.apply(ctx, everything())
				here.arrive(ctx, other, keys, 1, 2, 3, 4)
				here.settle(ctx, keys, 4)
				here.cut(line)
				remove := func(c testutil.Core, key channel.Key, at telem.TimeStamp) {
					GinkgoHelper()
					Expect(c.Framer.DeleteTimeRange(
						ctx, channel.Keys{key}, (at * telem.SecondTS).SpanRange(1),
					)).To(Succeed())
				}
				remove(other, MustSucceed(here.copyOf(ctx, other, keys[0])).Key(), 3)
				deleteChannel(
					ctx,
					other,
					MustSucceed(here.copyOf(ctx, other, keys[1])).Key(),
				)
				remove(here.Core, keys[0], 1)
				remove(here.Core, keys[1], 1)
				Expect(here.runtime.CopyAgain(ctx, line)).To(Succeed())
				remove(here.Core, keys[0], 2)
				remove(here.Core, keys[1], 2)
				if reopens {
					here.reopen(ctx)
				}
				here.restore(line)
				here.arrive(ctx, other, keys, 3, 4)
			},
			Entry("while the link is down", false),
			Entry("after the Core started again with the link down", true),
		)

		DescribeTable("Should put averages in place of the samples there",
			func(ctx SpecContext, cuts, reopens bool) {
				keys := here.channels(ctx, nil, "p_01")
				here.store(ctx, keys, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
				here.apply(ctx, everything())
				here.arrive(ctx, other, keys, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
				here.settle(ctx, keys, 10)
				here.apply(
					ctx,
					wholeCoreAs(line, reduced(0.25, telem.AggregationAverage)),
				)
				Eventually(here.copyOf).WithArguments(ctx, other, keys[0]).
					WithTimeout(20 * time.Second).
					Should(HaveField("Origin.Reduced", true))
				if cuts {
					here.cut(line)
				}
				Expect(here.runtime.CopyAgain(ctx, line)).To(Succeed())
				if reopens {
					here.reopen(ctx)
				}
				if cuts {
					here.restore(line)
				}
				// The slot of 8 to 10 has not ended, so they stay there.
				here.arrive(ctx, other, keys, 2, 5, 8, 9, 10)
				here.store(ctx, keys, 11, 12, 13, 14, 15, 16)
				here.arrive(ctx, other, keys, 2, 5, 9, 13)
			},
			Entry("with the link up", false, false),
			Entry("while the link is down", true, false),
			Entry("after the Core started again with the link down", true, true),
		)

		It(
			"Should leave a link that can be asked for a read-back while it is down",
			func(
				ctx SpecContext,
			) {
				keys := here.channels(ctx, nil, "p_01")
				here.store(ctx, keys, 1)
				here.apply(ctx, everything())
				here.arrive(ctx, other, keys, 1)
				here.cut(line)
				Expect(here.runtime.CopyAgain(ctx, line)).To(Succeed())
				Expect(here.runtime.ReadBack(ctx, line, nil, false)).To(Succeed())
			},
		)

		It("Should refuse a link to a Core that another link copies to", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1)
			second := here.linkTo(ctx, other, "Core B again")
			Expect(here.runtime.CopyAgain(ctx, second)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("another link copies to the same Core")),
			))
		})

		It("Should refuse a link that leads back to this Core", func(ctx SpecContext) {
			myself := here.linkTo(ctx, here.Core, "Myself")
			Expect(here.runtime.CopyAgain(ctx, myself)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("The link leads back to this Core")),
			))
		})

		It("Should not come back with a save that starts while it forgets", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1)
			// No policy starts a new progress then.
			here.stopCopies(ctx, replication.Destination{Link: line})
			Expect(here.memories(ctx)).ToNot(BeZero())
			saved := make(chan struct{})
			var once sync.Once
			// CopyAgain waits for this listener after it stored the memory.
			DeferCleanup(here.DB.Observe().OnChange(
				func(context.Context, gorp.Commit) {
					defer GinkgoRecover()
					isLost := func() bool {
						GinkgoHelper()
						return len(MustSucceed(here.memoryOf(ctx, other)).Lost) > 0
					}
					if !isLost() {
						return
					}
					once.Do(func() {
						go func() {
							here.runtime.StopReadBack(ctx, line)
							close(saved)
						}()
						// The commit of the save waits too, but its record is stored.
						for range 100 {
							if !isLost() {
								return
							}
							time.Sleep(10 * time.Millisecond)
						}
					})
				},
			))
			Expect(here.runtime.CopyAgain(ctx, line)).To(Succeed())
			Eventually(saved).WithTimeout(10 * time.Second).Should(BeClosed())
			Expect(here.memoryOf(ctx, other)).To(SatisfyAll(
				HaveField("Link", line),
				HaveField("Lost", Equal([]channel.Key(keys))),
				HaveField("Positions", Equal(
					[]runtime.Position{{Channels: keys}},
				)),
			))
		})

		It("Should let the other links go on while the other Core does not answer",
			func(ctx SpecContext) {
				far := testutil.Serve(ctx, "Far")
				slow := here.linkTo(ctx, far, "Far")
				asked, release := far.HoldAnswers("/api/v1/connectivity/check")
				ended := make(chan error, 1)
				go func() { ended <- here.runtime.CopyAgain(ctx, slow) }()
				Eventually(asked).WithTimeout(10 * time.Second).Should(BeClosed())
				here.awaitPolicies(ctx)
				Expect(ended).ToNot(Receive())
				release()
				Eventually(ended).WithTimeout(30 * time.Second).
					Should(Receive(Succeed()))
			},
		)

		It("Should fail while it cannot tell which Core it is", func(ctx SpecContext) {
			Expect(here.runtime.CopyAgain(ctx, here.LinkDown(ctx, "Core C"))).
				To(MatchError(link.ErrDown))
		})
	})

	Describe("Preview", func() {
		It("Should give the size and the oldest sample of what a rule would copy", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01", "p_02", "p_03")
			here.store(ctx, keys[:1], 5, 6)
			here.store(ctx, keys[1:2], 3, 4)
			p := MustSucceed(here.runtime.Preview(ctx, replication.Rule{
				Link: line, Everything: true,
				Except:  []resource.ID{channel.ResourceID(keys[1])},
				Samples: replication.Samples{Variant: replication.AllSamples{}},
			}))
			Expect(p.Changes).To(Equal([]replication.Change{{Channels: 2}}))
			Expect(p.Size).To(BeNumerically(">=", 2*telem.Int64T.Density()))
			Expect(p.Oldest).To(HaveValue(Equal(5 * telem.SecondTS)))
			Expect(MustSucceed(here.runtime.Owed(ctx))).To(BeEmpty())
		})

		It(
			"Should give no oldest sample when nothing is stored",
			func(ctx SpecContext) {
				here.channels(ctx, nil, "p_01")
				p := MustSucceed(here.runtime.Preview(ctx, replication.Rule{
					Link: line, Everything: true,
					Samples: replication.Samples{Variant: replication.AllSamples{}},
				}))
				Expect(p.Changes).To(Equal([]replication.Change{{Channels: 1}}))
				Expect(p.Size).To(BeZero())
				Expect(p.Oldest).To(BeNil())
			},
		)

		It("Should give the size of the last hour alone", func(ctx SpecContext) {
			keys := here.channels(ctx, nil, "p_01", "p_02")
			now := int64(telem.Now() / telem.SecondTS)
			here.store(ctx, keys[:1], now-7200, now-5400, now-1800, now-600)
			here.store(ctx, keys[1:], now-1800)
			p := MustSucceed(here.runtime.Preview(ctx, replication.Rule{
				Link: line, Targets: []resource.ID{channel.ResourceID(keys[0])},
				Samples: reduced(2, telem.AggregationAverage),
			}))
			Expect(p.Size).To(BeNumerically(">", p.LastHour))
			Expect(p.LastHour).To(Equal(p.Size / 2))
		})

		It("Should refuse a rule that a save refuses", func(ctx SpecContext) {
			Expect(here.runtime.Preview(ctx, replication.Rule{
				Link: uuid.New(), Everything: true,
				Samples: replication.Samples{Variant: replication.AllSamples{}},
			})).Error().To(MatchError(validate.ErrValidation))
		})
	})

	It("Should let every commit go on when a link goes while its progress saves", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		here.apply(ctx, everything())
		here.arrive(ctx, other, keys, 1)
		saved, deleted := make(chan struct{}), make(chan error, 1)
		go func() {
			defer GinkgoRecover()
			deleted <- here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				go func() {
					here.runtime.StopReadBack(ctx, line)
					close(saved)
				}()
				// The save now waits for this transaction.
				Consistently(saved).WithTimeout(500 * time.Millisecond).
					ShouldNot(BeClosed())
				return here.Link.NewWriter(tx).Delete(ctx, line)
			})
		}()
		Eventually(deleted).WithTimeout(10 * time.Second).Should(Receive(BeNil()))
		Eventually(saved).WithTimeout(10 * time.Second).Should(BeClosed())
		Eventually(here.memories).WithArguments(ctx).
			WithTimeout(10 * time.Second).
			Should(BeZero())
	})

	Describe("The status", func() {
		var (
			keys channel.Keys
			toC  link.Key
		)
		// copyFirst makes a link over which the first sample was copied to to.
		copyFirst := func(ctx context.Context, to testutil.Core) {
			GinkgoHelper()
			keys = here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			toC = here.linkTo(ctx, to, "Core C")
			here.apply(ctx, wholeCore(toC))
			here.arrive(ctx, to, keys, 1)
		}
		// cleared waits until the samples arrive on to, and the warning goes.
		cleared := func(ctx context.Context, to testutil.Core, values ...int64) {
			GinkgoHelper()
			here.arrive(ctx, to, keys, values...)
			Eventually(here.statusOf).WithArguments(ctx, toC).
				WithTimeout(time.Minute).
				Should(HaveField("Variant", status.VariantSuccess))
		}

		It("Should say while another writer has control there", func(ctx SpecContext) {
			copyFirst(ctx, other)
			here.cut(toC)
			held := MustSucceed(here.copyOf(ctx, other, keys[0]))
			// Of two writers with one authority, the one that opened first has control.
			operator := MustSucceed(other.Framer.OpenWriter(
				context.WithoutCancel(ctx),
				framer.WriterConfig{
					Keys:           channel.Keys{held.Key()},
					ControlSubject: control.Subject{Name: "Operator"},
				},
			))
			here.restore(toC)
			values := []int64{1}
			// A sample from before the copy streams goes there as a late one, which the
			// operator does not keep out.
			says := func() (string, error) {
				next := values[len(values)-1] + 1
				here.store(ctx, keys, next)
				values = append(values, next)
				stat, err := here.statusOf(ctx, toC)
				return string(stat.Variant) + ": " + stat.Message, err
			}
			Eventually(says).WithTimeout(20 * time.Second).
				WithPolling(200 * time.Millisecond).
				Should(Equal("warning: Another writer controls copies on Core C"))

			By("Showing first what waits for a person")
			newChannel(ctx, other, channel.Channel{Name: "p_02"})
			here.channels(ctx, nil, "p_02")
			Eventually(says).WithTimeout(20 * time.Second).
				WithPolling(200 * time.Millisecond).
				Should(Equal("error: 1 path is not free on Core C"))
			Consistently(says).WithTimeout(2 * time.Second).
				WithPolling(200 * time.Millisecond).
				Should(Equal("error: 1 path is not free on Core C"))
			here.apply(ctx, only(toC, channel.ResourceID(keys[0])))
			Expect(operator.Close()).To(Succeed())
			cleared(ctx, other, values...)
		})

		It("Should count a channel whose older samples wait", func(
			ctx SpecContext,
		) {
			target, setFree := testutil.ServeOnDisk(ctx, "Core C")
			setFree(0)
			keys = here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			toC = here.linkTo(ctx, target, "Core C")
			here.apply(ctx, wholeCore(toC))
			Eventually(here.statusOf).WithArguments(ctx, toC).
				WithTimeout(10 * time.Second).
				Should(HaveField("Details", SatisfyAll(
					HaveField("Channels", uint32(1)),
					HaveField("Owing", uint32(1)),
					HaveField("Newest", BeZero()),
				)))
		})

		It("Should say while the disk there is full", func(ctx SpecContext) {
			target, setFree := testutil.ServeOnDisk(ctx, "Core C")
			copyFirst(ctx, target)
			setFree(0)
			here.store(ctx, keys, 2)
			Eventually(here.statusOf).WithArguments(ctx, toC).
				WithTimeout(20 * time.Second).
				Should(SatisfyAll(
					HaveField("Variant", status.VariantError),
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
				stat, err := here.statusOf(ctx, toC)
				return string(stat.Variant) + ": " + stat.Message, err
			}).WithTimeout(30 * time.Second).WithPolling(80 * time.Millisecond).
				Should(Equal("warning: The connection to Core C is too slow"))
			setRate(0)
			cleared(ctx, target, values...)
			last := telem.TimeStamp(values[len(values)-1]) * telem.SecondTS
			Expect(here.runtime.Owed(ctx)).
				To(HaveEach(HaveField("TimeRange.Start", BeNumerically(">", last))))
		}, SpecTimeout(2*time.Minute))
	})

	It("Should pause live samples for at most five round trips for a new channel", func(
		ctx SpecContext,
	) {
		const roundTrip = 300 * time.Millisecond
		through := here.linkTo(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		here.apply(ctx, wholeCore(through))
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
		here.lines[through].SetRoundTrip(roundTrip)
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

	It("Should refuse a second link that copies to one Core", func(ctx SpecContext) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		here.apply(ctx, everything())
		here.arrive(ctx, other, keys, 1)
		second := here.linkTo(ctx, other, "Core B again")
		here.apply(ctx, wholeCore(second))
		Eventually(here.statusOf).WithArguments(ctx, second).
			WithTimeout(20 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Message", "Another link already copies to the same Core"),
				HaveField("Description", ContainSubstring("Core B leads to")),
			))
		Consistently(here.statusOf).WithArguments(ctx, second).
			WithTimeout(time.Second).
			Should(HaveField("Variant", status.VariantError))
		here.store(ctx, keys, 2)
		here.arrive(ctx, other, keys, 1, 2)

		By("Copying over the second one once the first one is deleted")
		here.deleteLink(ctx, line)
		here.store(ctx, keys, 3)
		here.arrive(ctx, other, keys, 1, 2, 3)
		Eventually(here.statusOf).WithArguments(ctx, second).
			WithTimeout(10 * time.Second).
			Should(HaveField("Variant", status.VariantSuccess))
	})

	It("Should copy over a second link once the first leads to another Core", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		first := here.LinkTo(ctx, other, "Lab")
		here.apply(ctx, wholeCore(first))
		here.arrive(ctx, other, keys, 1)
		here.settle(ctx, keys, 1)
		third := testutil.Serve(ctx, "Core C")
		here.PointTo(ctx, first, third)
		here.arrive(ctx, third, keys, 1)
		here.apply(ctx, wholeCore(here.linkTo(ctx, other, "Lab again")))
		here.store(ctx, keys, 2)
		here.arrive(ctx, other, keys, 1, 2)
		here.arrive(ctx, third, keys, 1, 2)
	})

	DescribeTable("Should copy nothing over a link whose progress it cannot read",
		func(
			ctx SpecContext,
			corrupt func(context.Context, *gorp.DB),
			owedFrom telem.TimeStamp,
		) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1)
			here.close()
			corrupt(ctx, here.DB)
			here.reopen(ctx)
			third := testutil.Serve(ctx, "Core C")
			here.apply(ctx, wholeCore(here.linkTo(ctx, third, "Core C")))
			here.store(ctx, keys, 5)
			Eventually(here.statusOf).WithArguments(ctx, line).
				WithTimeout(20 * time.Second).
				Should(SatisfyAll(
					HaveField("Variant", status.VariantError),
					HaveField("Message", "Cannot read what is already copied"),
					HaveField("Description", SatisfyAll(
						ContainSubstring("Retention rules here keep the samples"),
						ContainSubstring("choose \"Copy again\""),
					)),
				))
			Expect(here.runtime.Owed(ctx)).To(ContainElement(SatisfyAll(
				HaveField("Link", "Core B"),
				HaveField("TimeRange.Start", BeNumerically("<=", owedFrom)),
			)))

			By("Copying to the others")
			here.arrive(ctx, third, keys, 1, 5)
			here.arrive(ctx, other, keys, 1)

			By("Copying again once a person asks for it")
			Expect(here.runtime.CopyAgain(ctx, line)).To(Succeed())
			here.arrive(ctx, other, keys, 1, 5)
			Eventually(here.memoryOf).WithArguments(ctx, other).
				WithTimeout(10 * time.Second).
				Should(HaveField("Link", line))
		},
		Entry(
			"of the channels",
			testutil.Corrupt[uuid.UUID, *runtime.Memory],
			telem.TimeStamp(0),
		),
		Entry(
			"of the ranges",
			testutil.Corrupt[uuid.UUID, *ranges.Memory],
			5*telem.SecondTS,
		),
	)

	DescribeTable("Should end the progress with its link",
		func(ctx SpecContext, restarts bool) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			here.store(ctx, keys, 5)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1, 5)
			here.cut(line)
			// The link still owes this sample, between two that it copied.
			here.store(ctx, keys, 3)
			if restarts {
				here.close()
			}
			here.deleteLink(ctx, line)
			if restarts {
				here.reopen(ctx)
			}
			Eventually(here.memories).WithArguments(ctx).
				WithTimeout(10 * time.Second).
				Should(BeZero())
			Expect(here.statusOf(ctx, line)).Error().To(MatchError(query.ErrNotFound))
			here.apply(ctx, wholeCore(here.linkTo(ctx, other, "Again")))
			here.arrive(ctx, other, keys, 1, 3, 5)
		},
		Entry("when a person deletes the link", false),
		Entry("when the Core stopped before it could", true),
	)

	It("Should save soon that a sample came late while the copy works", func(
		ctx SpecContext,
	) {
		here.saveInterval = telem.Hour
		here.reopen(ctx)
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		here.store(ctx, keys, 5)
		here.apply(ctx, everything())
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
		here.apply(ctx, everything())
		Eventually(here.memoryOf).WithArguments(ctx, other).
			WithTimeout(20 * time.Second).
			Should(HaveField("Link", line))
		Eventually(here.statusOf).WithArguments(ctx, line).
			WithTimeout(20 * time.Second).
			Should(SatisfyAll(
				HaveField("Message", "Nothing waits to be copied"),
				HaveField("Details.Channels", uint32(1)),
			))
	})

	DescribeTable("Should not say that nothing waits before it compared",
		func(ctx SpecContext, start func(context.Context)) {
			keys := here.channels(ctx, nil, "p_01", "p_02")
			here.store(ctx, keys, 1)
			here.apply(ctx, only(line, channel.ResourceID(keys[0])))
			here.arrive(ctx, other, keys[:1], 1)
			Eventually(here.statusOf).WithArguments(ctx, line).
				WithTimeout(10 * time.Second).
				Should(HaveField("Message", "Nothing waits to be copied"))
			asked, release := other.HoldAnswers("/api/v1/connectivity/check")
			start(ctx)
			Eventually(asked).WithTimeout(10 * time.Second).Should(BeClosed())
			Eventually(here.statusOf).WithArguments(ctx, line).
				WithTimeout(5 * time.Second).
				Should(HaveField("Message", "Comparing with the other Core"))
			release()
			Eventually(here.statusOf).WithArguments(ctx, line).
				WithTimeout(20 * time.Second).
				Should(HaveField("Message", "Nothing waits to be copied"))
		},
		Entry("after a person chose to copy again", func(ctx context.Context) {
			GinkgoHelper()
			Expect(here.runtime.CopyAgain(ctx, line)).To(Succeed())
			Expect(here.statusOf(ctx, line)).
				To(HaveField("Message", "Comparing with the other Core"))
		}),
		Entry("after this Core started again", func(ctx context.Context) {
			GinkgoHelper()
			here.reopen(ctx)
		}),
		Entry("after a policy covers one more channel", func(ctx context.Context) {
			GinkgoHelper()
			here.apply(ctx, everything())
		}),
	)

	It("Should show at once that a policy changed, and a problem even so", func(
		ctx SpecContext,
	) {
		// The worker looks at the change only after an hour.
		here.isSlow = true
		here.reopen(ctx)
		through := here.linkTo(ctx, other, "Lab")
		keys := here.channels(ctx, nil, "p_01", "p_02")
		here.store(ctx, keys, 1)
		here.apply(ctx, only(through, channel.ResourceID(keys[0])))
		here.arrive(ctx, other, keys[:1], 1)
		Eventually(here.statusOf).WithArguments(ctx, through).
			WithTimeout(10 * time.Second).
			Should(HaveField("Message", "Nothing waits to be copied"))
		here.channels(ctx, nil, "p_03")
		Consistently(here.statusOf).WithArguments(ctx, through).
			WithTimeout(2500 * time.Millisecond).
			Should(HaveField("Message", "Nothing waits to be copied"))
		here.apply(ctx, wholeCore(through))
		Eventually(here.statusOf).WithArguments(ctx, through).
			WithTimeout(5 * time.Second).
			Should(HaveField("Message", "Comparing with the other Core"))
		here.cut(through)
		here.store(ctx, keys, 9)
		here.awaitWarning(ctx, through)
	})

	It("Should show soon that no late sample waits any more", func(ctx SpecContext) {
		here.saveInterval = telem.Hour
		here.reopen(ctx)
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		here.store(ctx, keys, 5)
		here.apply(ctx, everything())
		here.arrive(ctx, other, keys, 1, 5)
		says := func(message string) {
			GinkgoHelper()
			Eventually(here.statusOf).WithArguments(ctx, line).
				WithTimeout(10 * time.Second).
				Should(HaveField("Message", message))
		}
		says("Nothing waits to be copied")
		asked, release := other.HoldAnswers("/api/v1/frame/write")
		here.store(ctx, keys, 3)
		Eventually(asked).WithTimeout(10 * time.Second).Should(BeClosed())
		says("Copying older samples")
		release()
		here.arrive(ctx, other, keys, 1, 3, 5)
		says("Nothing waits to be copied")
	})

	It("Should stop asking for what a person just did", func(ctx SpecContext) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		here.apply(ctx, everything())
		here.arrive(ctx, other, keys, 1)
		here.cut(line)
		deleteChannel(
			ctx, other, MustSucceed(here.copyOf(ctx, other, keys[0])).Key(),
		)
		here.restore(line)
		Eventually(here.statusOf).WithArguments(ctx, line).
			WithTimeout(20 * time.Second).
			Should(HaveField("Description", ContainSubstring(`choose "Copy again"`)))
		other.HoldAnswers("/api/v1/connectivity/check")
		Expect(here.runtime.CopyAgain(ctx, line)).To(Succeed())
		Expect(here.statusOf(ctx, line)).
			To(HaveField("Message", "Comparing with the other Core"))
	})

	It("Should show the time of the newest copied sample once there is one", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		here.apply(ctx, everything())
		Eventually(here.statusOf).WithArguments(ctx, line).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Name", "Core B"),
				HaveField("Details.Link", line),
				HaveField("Details.Channels", uint32(1)),
				HaveField("Details.Newest", BeZero()),
			))
		here.store(ctx, keys, 5)
		here.arrive(ctx, other, keys, 5)
		Eventually(here.statusOf).WithArguments(ctx, line).
			WithTimeout(10 * time.Second).
			Should(HaveField(
				"Details.Newest", BeNumerically(">=", 5*telem.SecondTS),
			))
	})

	It(
		"Should delete the status of a link whose last policy went right before the Core "+
			"stopped",
		func(ctx SpecContext) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1)
			Eventually(here.statusOf).WithArguments(ctx, line).
				WithTimeout(10 * time.Second).
				Should(HaveField("Message", "Nothing waits to be copied"))
			here.close()
			here.apply(ctx, policies{Link: line})
			here.reopen(ctx)
			here.loseStatus(ctx, line)
		},
	)

	Describe("A link that is not connected", func() {
		notConnected := SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "The link is not connected"),
			HaveField("Description", "The copies go on by themselves when it is "+
				"connected again. Settings shows why it is not."),
		)

		It("Should show in the status from the start", func(ctx SpecContext) {
			here.channels(ctx, nil, "p_01")
			toC := here.LinkDown(ctx, "Core C")
			here.apply(ctx, wholeCore(toC))
			Eventually(here.statusOf).WithArguments(ctx, toC).
				WithTimeout(20 * time.Second).
				Should(SatisfyAll(HaveField("Name", "Core C"), notConnected))
		})

		It("Should show in the status while the copy works", func(ctx SpecContext) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1)
			here.cut(line)
			Eventually(here.statusOf).WithArguments(ctx, line).
				WithTimeout(20 * time.Second).
				Should(notConnected)

			By("Copying a channel of that time once the link is back")
			added := here.channels(ctx, nil, "p_02")
			here.store(ctx, added, 2)
			here.restore(line)
			here.arrive(ctx, other, added, 2)
		})
	})

	It("Should refuse a link that leads back to this Core", func(ctx SpecContext) {
		myself := here.linkTo(ctx, here.Core, "Myself")
		here.apply(ctx, wholeCore(myself))
		Eventually(here.statusOf).WithArguments(ctx, myself).
			WithTimeout(10 * time.Second).
			Should(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Message", "The link leads back to this Core"),
			))
	})

	Describe("Samples", func() {
		It("Should apply the nearest policy to each channel", func(ctx SpecContext) {
			keys := here.channels(ctx, nil, "all", "half", "none")
			here.store(ctx, keys, 1, 2, 3, 4)
			here.apply(ctx, everything().
				except(channel.ResourceID(keys[2])).
				with(
					channel.ResourceID(keys[1]),
					reduced(0.5, telem.AggregationDecimate),
				))
			here.arrive(ctx, other, keys[:1], 1, 2, 3, 4)
			here.arrive(ctx, other, keys[1:2], 1, 2, 4)
			Expect(here.copyOf(ctx, other, keys[2])).Error().
				To(MatchError(query.ErrNotFound))
		})

		It("Should copy averages and extremes, and note it on their copies", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "all", "mean", "ends")
			// Sample 12 starts the third slot, so the second one goes out.
			here.store(ctx, keys, 4, 5, 6, 7, 8, 9, 10, 11, 12)
			here.apply(ctx, everything().
				with(
					channel.ResourceID(keys[1]),
					reduced(0.25, telem.AggregationAverage),
				).
				with(
					channel.ResourceID(keys[2]),
					reduced(0.5, telem.AggregationMinMax),
				))
			here.arrive(ctx, other, keys[:1], 4, 5, 6, 7, 8, 9, 10, 11, 12)
			here.arrive(ctx, other, keys[1:2], 5, 9)
			here.arrive(ctx, other, keys[2:], 4, 7, 8, 11)
			for i, reduced := range []bool{false, true, true} {
				Expect(here.copyOf(ctx, other, keys[i])).
					To(HaveField("Origin.Reduced", reduced))
			}
		})

		It("Should note on a copy that it gets averages from now on", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1, 2)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1, 2)
			Expect(
				here.copyOf(ctx, other, keys[0]),
			).To(HaveField("Origin.Reduced", false))
			here.settle(ctx, keys, 2)
			here.apply(
				ctx, wholeCoreAs(line, reduced(0.5, telem.AggregationAverage)),
			)
			Eventually(here.copyOf).WithArguments(ctx, other, keys[0]).
				WithTimeout(20 * time.Second).
				Should(HaveField("Origin.Reduced", true))
			here.store(ctx, keys, 10, 11, 12)
			here.arrive(ctx, other, keys, 1, 2, 10)
			here.settle(ctx, keys, 11)
			here.cut(line)
			here.apply(ctx, everything())
			here.restore(line)
			here.store(ctx, keys, 21, 22)
			here.arrive(ctx, other, keys, 1, 2, 10, 12, 21, 22)
			Expect(
				here.copyOf(ctx, other, keys[0]),
			).To(HaveField("Origin.Reduced", true))
		})

		It("Should copy the first sample of each slot of text", func(
			ctx SpecContext,
		) {
			text := channel.Channel{Name: "state", DataType: telem.StringT}
			Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return here.Channel.NewWriter(tx).Create(ctx, &text)
			})).To(Succeed())
			w := MustSucceed(here.openWriter(ctx, channel.Keys{text.Key()}))
			MustSucceed(w.Write(framer.Frame{}.
				Append(w.Clocks()[text.Key()], telem.NewSeriesSecondsTSV(2, 3, 4)).
				Append(text.Key(), telem.NewSeriesV("idle", "fill", "fire"))))
			Expect(w.Close()).To(Succeed())
			here.apply(
				ctx, wholeCoreAs(line, reduced(0.5, telem.AggregationAverage)),
			)
			Eventually(here.copyOf).WithArguments(ctx, other, text.Key()).
				WithTimeout(20 * time.Second).
				Should(HaveField("Origin.Reduced", false))
			held := MustSucceed(here.copyOf(ctx, other, text.Key()))
			Eventually(func() []string {
				return other.StoredAs[string](ctx, held.Key())
			}).WithTimeout(20 * time.Second).Should(Equal([]string{"idle", "fire"}))
		})

		DescribeTable("Should warn when all that the policies name is deleted",
			func(ctx SpecContext, names ...string) {
				tanks := group.Group{Name: "Tanks", Scope: resource.TypeChannel}
				Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return here.Group.NewWriter(tx).Create(ctx, &tanks)
				})).To(Succeed())
				keys := here.channels(ctx, &tanks.Key, names...)
				here.apply(ctx, only(line, group.ResourceID(tanks.Key)))
				Eventually(here.statusOf).WithArguments(ctx, line).
					WithTimeout(10 * time.Second).
					Should(HaveField("Variant", status.VariantSuccess))
				Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
					for _, key := range keys {
						if err := here.Channel.NewWriter(tx).
							Delete(ctx, key, false); err != nil {
							return err
						}
					}
					return here.Group.NewWriter(tx).Delete(ctx, tanks.Key)
				})).To(Succeed())
				Eventually(here.statusOf).WithArguments(ctx, line).
					WithTimeout(10 * time.Second).
					Should(SatisfyAll(
						HaveField("Variant", status.VariantWarning),
						HaveField("Message", "The policies name nothing to copy"),
					))
			},
			Entry("a folder with a channel", "p_01"),
			Entry("an empty folder"),
		)

		It(
			"Should say that there is nothing to copy until there is",
			func(ctx SpecContext) {
				here.apply(ctx, everything())
				Eventually(here.statusOf).WithArguments(ctx, line).
					WithTimeout(10 * time.Second).
					Should(HaveField("Message", "No channels to copy yet"))
				keys := here.channels(ctx, nil, "p_01")
				here.store(ctx, keys, 1)
				here.arrive(ctx, other, keys, 1)
				Eventually(here.statusOf).WithArguments(ctx, line).
					WithTimeout(10 * time.Second).
					Should(HaveField("Variant", status.VariantSuccess))
			},
		)
	})

	Describe("What this Core loses while a policy leaves the channel out", func() {
		// The samples from 3 s on are gone here, so storage does not report the one at
		// 1 s as late. The other Core has room for it before the ones that it keeps.
		replaceAll := func(ctx SpecContext, keys channel.Keys) {
			GinkgoHelper()
			Expect(here.Framer.DeleteTimeRange(ctx, keys, telem.TimeRangeMax)).
				To(Succeed())
			here.store(ctx, keys, 1)
		}

		It("Should not hide a new sample from a copy that still works", func(
			ctx SpecContext,
		) {
			here.isSlow = true
			here.reopen(ctx)
			keys := here.channels(ctx, nil, "p_01", "p_02")
			here.store(ctx, keys, 3, 4, 8)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 3, 4, 8)
			here.settle(ctx, keys, 8)
			here.apply(ctx, everything().except(channel.ResourceID(keys[0])))
			By("Waiting until the policies are read again")
			third := testutil.Serve(ctx, "Core C")
			here.apply(ctx, only(
				here.linkTo(ctx, third, "Core C"), channel.ResourceID(keys[1]),
			))
			here.arrive(ctx, third, keys[1:], 3, 4, 8)
			replaceAll(ctx, keys[:1])
			here.arrive(ctx, other, keys[:1], 1, 3, 4, 8)
		})

		It("Should not hide a new sample from the copy that starts next", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01", "p_02")
			here.store(ctx, keys, 3, 4, 8)
			w := MustOpen(here.openWriter(ctx, keys))
			MustSucceed(w.Write(secondsFrame(w, keys, 9)))
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 3, 4, 8, 9)
			here.settle(ctx, keys, 9)
			Expect(w.Close()).To(Succeed())
			here.apply(ctx, everything().except(channel.ResourceID(keys[0])))
			Eventually(here.writerOf).WithArguments(ctx, other, keys[0]).
				WithTimeout(10 * time.Second).
				Should(BeEmpty())
			replaceAll(ctx, keys[:1])
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys[:1], 1, 3, 4, 8, 9)
		})
	})

	It(
		"Should leave out a sample inside a stretch that only the other Core kept, until "+
			"a person deletes that stretch there and copies again",
		func(ctx SpecContext) {
			keys := here.channels(ctx, nil, "p_01", "p_02")
			// The newest second goes first, and the rest as one stretch.
			here.store(ctx, keys, 1, 2, 8, 9)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1, 2, 8, 9)
			here.settle(ctx, keys, 9)
			here.lose(ctx, keys[:1])
			here.store(ctx, keys[:1], 5)
			By("Waiting until a later sample of the channel arrives")
			here.store(ctx, keys[:1], 12)
			here.arrive(ctx, other, keys[:1], 1, 2, 8, 9, 12)
			here.settle(ctx, keys, 9)
			held := MustSucceed(here.copyOf(ctx, other, keys[0])).Key()
			Expect(other.Stored(ctx, held)).To(Equal([]int64{1, 2, 8, 9, 12}))
			Expect(other.Framer.DeleteTimeRange(
				ctx, channel.Keys{held}, telem.SecondTS.Range(9*telem.SecondTS),
			)).To(Succeed())
			Expect(here.runtime.CopyAgain(ctx, line)).To(Succeed())
			here.arrive(ctx, other, keys[:1], 5, 9, 12)
		},
	)

	Describe("Deletes here", func() {
		remove := func(ctx context.Context, keys channel.Keys) {
			GinkgoHelper()
			Expect(here.Framer.DeleteTimeRange(
				ctx, keys, (2 * telem.SecondTS).Range(3*telem.SecondTS),
			)).To(Succeed())
		}
		It("Should cross once the link is back", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1, 2, 3)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1, 2, 3)
			here.cut(line)
			remove(ctx, keys)
			here.reopen(ctx)
			here.restore(line)
			here.arrive(ctx, other, keys, 1, 3)
		})

		DescribeTable(
			"Should let samples cross that an import stores in place of the newest",
			func(ctx SpecContext, reopens bool) {
				keys := here.channels(ctx, nil, "p_01")
				here.store(ctx, keys, 1)
				here.store(ctx, keys, 5, 6)
				here.apply(ctx, everything())
				here.arrive(ctx, other, keys, 1, 5, 6)
				here.cut(line)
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
				here.restore(line)
				here.arrive(ctx, other, keys, 1, 3, 4)
			},
			Entry("while the link is down", false),
			Entry("after the Core started again", true),
		)

		DescribeTable(
			"Should let samples cross that an import stores after the newest went",
			func(
				ctx SpecContext,
				lose func(
					context.Context, *sender, testutil.Core, channel.Keys, *FaultyFS,
				),
				restarts bool,
			) {
				fs := WrapFaultyFS(xfs.NewMem())
				from := openSender(ctx, testutil.ServeOnFS(ctx, "Core C", fs))
				keys := from.channels(ctx, nil, "p_01")
				from.store(ctx, keys, 1)
				from.apply(ctx, wholeCore(from.linkTo(ctx, other, "Lab")))
				lose(ctx, from, other, keys, fs)
				if restarts {
					from.reopen(ctx)
				}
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
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1, 5, 6)
			here.cut(line)
			here.close()
			// No runtime hears of this loss, as in a crash.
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
			here.restore(line)
			here.arrive(ctx, other, keys, 1, 3, 5, 6)
		})

		It("Should cross for each of many channels, and not when a rule took the "+
			"samples", func(ctx SpecContext) {
			// A delete takes from at most 500 channels at once.
			keys := here.channels(ctx, nil, lo.Times(501, func(i int) string {
				return fmt.Sprintf("p_%03d", i)
			})...)
			here.store(ctx, keys, 1, 2, 3)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1, 2, 3)
			Expect(here.Framer.ExpireTimeRange(
				ctx, keys, (1 * telem.SecondTS).Range(2*telem.SecondTS),
			)).To(Succeed())
			remove(ctx, keys)
			here.store(ctx, keys, 9)
			here.arrive(ctx, other, keys, 1, 3, 9)
			for _, key := range []channel.Key{keys[0], keys[500]} {
				Expect(here.Stored(ctx, key)).To(Equal([]int64{3, 9}))
			}
		})

		It("Should not cross when the other Core keeps deleted samples", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1, 2, 3)
			cfg := everything()
			cfg.KeepDeleted = true
			here.apply(ctx, cfg)
			here.arrive(ctx, other, keys, 1, 2, 3)
			remove(ctx, keys)
			here.store(ctx, keys, 9)
			here.arrive(ctx, other, keys, 1, 2, 3, 9)
		})

		DescribeTable(
			"Should cross only from when the other Core no longer keeps them",
			func(ctx SpecContext, reopens bool) {
				keys := here.channels(ctx, nil, "p_01")
				here.store(ctx, keys, 1, 2, 3)
				cfg := everything()
				cfg.KeepDeleted = true
				here.apply(ctx, cfg)
				here.arrive(ctx, other, keys, 1, 2, 3)
				here.settle(ctx, keys, 3)
				here.cut(line)
				remove(ctx, keys)
				if reopens {
					here.reopen(ctx)
				}
				cfg.KeepDeleted = false
				here.apply(ctx, cfg)
				here.restore(line)
				here.store(ctx, keys, 9)
				here.arrive(ctx, other, keys, 1, 2, 3, 9)
				Expect(here.Framer.DeleteTimeRange(
					ctx, keys, (3 * telem.SecondTS).Range(4*telem.SecondTS),
				)).To(Succeed())
				here.arrive(ctx, other, keys, 1, 2, 9)
			},
			Entry("while the link is down", false),
			Entry("after the Core started again", true),
		)

		DescribeTable("Should keep there what was deleted here while deletes were kept",
			func(ctx SpecContext, reopens bool) {
				keys := here.channels(ctx, nil, "p_01")
				here.store(ctx, keys, 1, 2, 3)
				cfg := everything()
				cfg.KeepDeleted = reopens
				here.apply(ctx, cfg)
				here.arrive(ctx, other, keys, 1, 2, 3)
				here.settle(ctx, keys, 3)
				here.cut(line)
				if reopens {
					here.reopen(ctx)
				} else {
					cfg.KeepDeleted = true
					here.apply(ctx, cfg)
				}
				here.awaitPolicies(ctx)
				remove(ctx, keys)
				cfg.KeepDeleted = false
				here.apply(ctx, cfg)
				here.restore(line)
				here.store(ctx, keys, 9)
				here.arrive(ctx, other, keys, 1, 2, 3, 9)
				By("Making a later delete cross, which an earlier one would do first")
				Expect(here.Framer.DeleteTimeRange(
					ctx, keys, (3 * telem.SecondTS).Range(4*telem.SecondTS),
				)).To(Succeed())
				here.arrive(ctx, other, keys, 1, 2, 9)
			},
			Entry("after the Core started again without the link", true),
			Entry("after a person set it without the link", false),
		)

		DescribeTable("Should cross when made right after a change of a policy",
			func(ctx SpecContext, cfg policies, before, after []int64) {
				cfg.Link = line
				for i := range cfg.rules {
					cfg.rules[i].Link = line
				}
				here.isSlow = true
				here.reopen(ctx)
				keys := here.channels(ctx, nil, "p_01")
				here.store(ctx, keys, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
				here.apply(ctx, cfg)
				here.arrive(ctx, other, keys, before...)
				By("Changing a policy right after the runtime looked, so that it waits")
				here.awaitPolicies(ctx)
				here.apply(ctx, cfg)
				Expect(here.Framer.DeleteTimeRange(
					ctx, keys, telem.SecondTS.Range(5*telem.SecondTS),
				)).To(Succeed())
				here.store(ctx, keys, 3)
				here.arrive(ctx, other, keys, after...)
			},
			Entry("in full detail", wholeCore(link.Key{}),
				[]int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, []int64{3, 5, 6, 7, 8, 9, 10}),
			Entry("as averages",
				wholeCoreAs(
					link.Key{}, reduced(0.25, telem.AggregationAverage),
				),
				[]int64{2, 5}, []int64{3, 6}),
		)

		It("Should cross when made right after a change while the link is down", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1, 2, 3, 4, 5)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1, 2, 3, 4, 5)
			here.settle(ctx, keys, 5)
			here.cut(line)
			here.awaitPolicies(ctx)
			here.apply(ctx, everything())
			Expect(here.Framer.DeleteTimeRange(
				ctx, keys, telem.SecondTS.Range(3*telem.SecondTS),
			)).To(Succeed())
			here.restore(line)
			here.arrive(ctx, other, keys, 3, 4, 5)
		})

		It(
			"Should not cross by a move of its channel into a folder that a policy covers",
			func(ctx SpecContext) {
				tanks := group.Group{Name: "Tanks", Scope: resource.TypeChannel}
				Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return here.Group.NewWriter(tx).Create(ctx, &tanks)
				})).To(Succeed())
				move := func(to *group.Key, keys ...channel.Key) {
					GinkgoHelper()
					Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
						return here.Channel.NewWriter(tx).SetGroup(ctx, to, keys...)
					})).To(Succeed())
				}
				keys := here.channels(ctx, nil, "p_01")
				here.store(ctx, keys, 1, 2, 3, 4, 5)
				cfg := everything().except(group.ResourceID(tanks.Key))
				here.apply(ctx, cfg)
				here.arrive(ctx, other, keys, 1, 2, 3, 4, 5)
				here.settle(ctx, keys, 5)
				move(&tanks.Key, keys...)
				By("Cutting the link, as the worker of a link that is up looks at once")
				here.cut(line)
				here.awaitPolicies(ctx)
				here.apply(ctx, cfg)
				Expect(here.Framer.DeleteTimeRange(
					ctx, keys, telem.SecondTS.Range(3*telem.SecondTS),
				)).To(Succeed())
				move(nil, keys...)
				here.restore(line)
				here.store(ctx, keys, 9)
				here.arrive(ctx, other, keys, 1, 2, 3, 4, 5, 9)
				By("Making a later delete cross, which an earlier one would do first")
				Expect(here.Framer.DeleteTimeRange(
					ctx, keys, (4 * telem.SecondTS).Range(5*telem.SecondTS),
				)).To(Succeed())
				here.arrive(ctx, other, keys, 1, 2, 3, 5, 9)
			},
		)

		DescribeTable(
			"Should not cross when made right after a move to where no policy covers it",
			func(ctx SpecContext, movesFolder bool) {
				tanks := group.Group{Name: "Tanks", Scope: resource.TypeChannel}
				pumps := group.Group{Name: "Pumps", Scope: resource.TypeChannel}
				Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
					w := here.Group.NewWriter(tx)
					if err := w.Create(ctx, &tanks); err != nil {
						return err
					}
					return w.Create(ctx, &pumps)
				})).To(Succeed())
				keys := here.channels(ctx, &pumps.Key, "p_01")
				move := func(to *group.Key) {
					GinkgoHelper()
					Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
						if !movesFolder {
							if to == nil {
								to = &pumps.Key
							}
							return here.Channel.NewWriter(tx).SetGroup(ctx, to, keys...)
						}
						var parent *resource.ID
						if to != nil {
							parent = new(group.ResourceID(*to))
						}
						return here.Group.NewWriter(tx).
							SetParent(ctx, parent, pumps.Key)
					})).To(Succeed())
				}
				here.store(ctx, keys, 1, 2, 3, 4, 5)
				here.apply(ctx, everything().except(group.ResourceID(tanks.Key)))
				here.arrive(ctx, other, keys, 1, 2, 3, 4, 5)
				here.settle(ctx, keys, 5)
				By("Cutting the link, as the worker of a link that is up looks at once")
				here.cut(line)
				here.awaitPolicies(ctx)
				move(&tanks.Key)
				Expect(here.Framer.DeleteTimeRange(
					ctx, keys, telem.SecondTS.Range(3*telem.SecondTS),
				)).To(Succeed())
				move(nil)
				here.restore(line)
				here.store(ctx, keys, 9)
				here.arrive(ctx, other, keys, 1, 2, 3, 4, 5, 9)
				By("Making a later delete cross, which an earlier one would do first")
				Expect(here.Framer.DeleteTimeRange(
					ctx, keys, (4 * telem.SecondTS).Range(5*telem.SecondTS),
				)).To(Succeed())
				here.arrive(ctx, other, keys, 1, 2, 3, 5, 9)
			},
			Entry("of its channel", false),
			Entry("of its folder", true),
		)

		DescribeTable(
			"Should never cross for samples that go while no policy covers them",
			func(
				ctx SpecContext,
				lose func(context.Context, channel.Keys),
				restarts bool,
			) {
				keys := here.channels(ctx, nil, "p_01", "p_02")
				here.store(ctx, keys, 1, 2, 3)
				here.apply(ctx, everything())
				here.arrive(ctx, other, keys, 1, 2, 3)
				here.settle(ctx, keys, 3)
				here.apply(ctx, everything().except(channel.ResourceID(keys[0])))
				Eventually(here.writerOf).WithArguments(ctx, other, keys[0]).
					WithTimeout(10 * time.Second).
					Should(BeEmpty())
				lose(ctx, keys)
				here.arrive(ctx, other, keys[1:], 1)
				if restarts {
					here.reopen(ctx)
				}
				here.apply(ctx, everything())
				here.store(ctx, keys, 9)
				here.arrive(ctx, other, keys[1:], 1, 9)
				here.arrive(ctx, other, keys[:1], 1, 2, 3, 9)
				By("Making a later delete cross, which an earlier one would do first")
				Expect(here.Framer.DeleteTimeRange(
					ctx, keys, telem.SecondTS.Range(2*telem.SecondTS),
				)).To(Succeed())
				here.arrive(ctx, other, keys[1:], 9)
				here.arrive(ctx, other, keys[:1], 2, 3, 9)
			},
			Entry("by a person", func(ctx context.Context, keys channel.Keys) {
				GinkgoHelper()
				Expect(here.Framer.DeleteTimeRange(
					ctx, keys, (2 * telem.SecondTS).Range(4*telem.SecondTS),
				)).To(Succeed())
			}, false),
			Entry("by a person, and the Core started again",
				func(ctx context.Context, keys channel.Keys) {
					GinkgoHelper()
					Expect(here.Framer.DeleteTimeRange(
						ctx, keys, (2 * telem.SecondTS).Range(4*telem.SecondTS),
					)).To(Succeed())
				}, true),
		)

		It("Should let samples cross that an import stores after a channel with no "+
			"policy lost its newest", func(ctx SpecContext) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			here.store(ctx, keys, 5, 6)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1, 5, 6)
			here.settle(ctx, keys, 6)
			here.apply(ctx, everything().except(channel.ResourceID(keys[0])))
			Eventually(here.writerOf).WithArguments(ctx, other, keys[0]).
				WithTimeout(10 * time.Second).
				Should(BeEmpty())
			Expect(here.Framer.ExpireTimeRange(
				ctx, keys, (5 * telem.SecondTS).Range(9*telem.SecondTS),
			)).To(Succeed())
			w := MustOpen(here.Framer.OpenWriter(ctx, framer.WriterConfig{
				Keys: keys, Mode: framer.WriterModePersistOnly,
				ControlSubject: control.Subject{Name: "Recorder"},
			}))
			MustSucceed(w.Write(secondsFrame(w, keys, 3)))
			Expect(w.Close()).To(Succeed())
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1, 3, 5, 6)
		})
	})

	It("Should copy the older samples once the copy starts from an earlier time", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2, 3, 4)
		p := everything()
		p.From = 3 * telem.SecondTS
		here.apply(ctx, p)
		here.arrive(ctx, other, keys, 3, 4)
		p.From = 2 * telem.SecondTS
		here.apply(ctx, p)
		here.arrive(ctx, other, keys, 2, 3, 4)
	})

	It("Should copy every sample once policies made again start earlier", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1, 2)
		here.store(ctx, keys, 10)
		p := everything()
		p.From = 5 * telem.SecondTS
		here.apply(ctx, p)
		here.arrive(ctx, other, keys, 10)
		here.settle(ctx, keys, 10)
		// Nothing is left to send, so what started too early would be there.
		here.arrive(ctx, other, keys, 10)
		here.stopCopies(ctx, p.Destination)
		here.store(ctx, keys, 6)
		here.apply(ctx, everything())
		here.arrive(ctx, other, keys, 1, 2, 6, 10)
	})

	DescribeTable("Should copy a sample that came late",
		func(ctx SpecContext, whileAway func(SpecContext)) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			here.store(ctx, keys, 9)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1, 9)
			here.settle(ctx, keys, 9)
			here.cut(line)
			here.store(ctx, keys, 5)
			whileAway(ctx)
			here.restore(line)
			here.arrive(ctx, other, keys, 1, 5, 9)
		},
		Entry("while the link was down", func(SpecContext) {}),
		Entry("before the Core started again", func(ctx SpecContext) {
			here.reopen(ctx)
		}),
	)

	It("Should let this Core write after a save meets a look at the policies", func(
		ctx SpecContext,
	) {
		keys := here.channels(ctx, nil, "p_01")
		here.store(ctx, keys, 1)
		here.apply(ctx, everything())
		here.arrive(ctx, other, keys, 1)
		Eventually(here.statusOf).WithArguments(ctx, line).
			WithTimeout(10 * time.Second).
			Should(HaveField("Message", "Nothing waits to be copied"))
		// Without a policy, no worker saves.
		here.apply(ctx, policies{Link: line})
		here.loseStatus(ctx, line)
		waitsIn := func(outer, inner string) {
			GinkgoHelper()
			Eventually(gleak.Goroutines).WithTimeout(10 * time.Second).
				Should(ContainElement(HaveField("Backtrace", SatisfyAll(
					ContainSubstring(outer), ContainSubstring(inner),
				))))
		}
		tx := DeferClose(here.DB.OpenTx())

		By("Looking at the policies, which waits for the transaction")
		Expect(here.runtime.CopyAgain(ctx, uuid.New())).
			To(MatchError(link.ErrDown))
		waitsIn("(*Runtime).cover", "(*DB).WithSnapshot")

		By("Saving the progress, which waits for it too")
		saved := make(chan error, 1)
		go func() { saved <- here.runtime.ReadBack(ctx, line, nil, false) }()
		waitsIn("(*progress).save", "(*DB).OpenTx")

		Expect(tx.Close()).To(Succeed())
		Eventually(saved).WithTimeout(10 * time.Second).Should(Receive(BeNil()))
	})

	Describe("Owed", func() {
		It("Should answer again and again while the progress saves", func(
			ctx SpecContext,
		) {
			here.saveInterval = telem.Millisecond
			here.reopen(ctx)
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1)
			here.settle(ctx, keys, 1)
			for range 2000 {
				Expect(here.runtime.Owed(ctx)).To(HaveLen(1))
			}
		})

		It("Should hold what the other Core does not have, also without the link", func(
			ctx SpecContext,
		) {
			Expect(here.runtime.Owed(ctx)).To(BeEmpty())
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1, 2)
			here.apply(ctx, everything())
			here.arrive(ctx, other, keys, 1, 2)
			here.settle(ctx, keys, 2)
			here.cut(line)
			here.store(ctx, keys, 8)
			owed := MustSucceed(here.runtime.Owed(ctx))
			Expect(owed).To(HaveEach(SatisfyAll(
				HaveField("Link", "Core B"),
				HaveField("Channel", keys[0]),
				HaveField("TimeRange.Start", BeNumerically(">", 2*telem.SecondTS)),
			)))
			Expect(owed).To(ContainElement(
				HaveField("TimeRange", WithTransform(func(tr telem.TimeRange) bool {
					return tr.ContainsStamp(8 * telem.SecondTS)
				}, BeTrue())),
			))
			Expect(owed).
				To(ContainElement(HaveField("TimeRange.End", telem.TimeStampMax)))
		})

		It("Should hold every sample of a link that never connected", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1, 2)
			p := wholeCore(here.LinkDown(ctx, "Core C"))
			p.From = 2 * telem.SecondTS
			here.apply(ctx, p)
			Expect(here.runtime.Owed(ctx)).To(ConsistOf(runtime.Owed{
				Link: "Core C", Channel: keys[0],
				TimeRange: p.From.Range(telem.TimeStampMax),
			}))
		})

		It("Should follow the start of the copies, also without the link", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01")
			here.store(ctx, keys, 1, 2, 5, 6)
			cfg := everything()
			cfg.From = 5 * telem.SecondTS
			here.apply(ctx, cfg)
			here.arrive(ctx, other, keys, 5, 6)
			here.settle(ctx, keys, 6)
			here.cut(line)
			holds := func(at telem.TimeStamp) bool {
				GinkgoHelper()
				return lo.SomeBy(
					MustSucceed(here.runtime.Owed(ctx)),
					func(o runtime.Owed) bool { return o.TimeRange.ContainsStamp(at) },
				)
			}
			Expect(holds(telem.SecondTS)).To(BeFalse())
			cfg.From = 0
			here.apply(ctx, cfg)
			Expect(holds(telem.SecondTS)).To(BeTrue())
			Expect(holds(5 * telem.SecondTS)).To(BeFalse())
			cfg.From = 20 * telem.SecondTS
			here.apply(ctx, cfg)
			Expect(holds(19 * telem.SecondTS)).To(BeFalse())
			Expect(holds(20 * telem.SecondTS)).To(BeTrue())
		})

		It("Should hold nothing of a channel that no policy covers", func(
			ctx SpecContext,
		) {
			keys := here.channels(ctx, nil, "p_01", "p_02")
			here.store(ctx, keys, 1)
			here.apply(ctx, everything().except(channel.ResourceID(keys[0])))
			Expect(here.runtime.Owed(ctx)).
				To(HaveExactElements(HaveField("Channel", keys[1])))
		})
	})
})
