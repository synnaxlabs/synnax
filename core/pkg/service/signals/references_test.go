// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package signals_test

import (
	"runtime"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// refHolder uses channels, sits in labels, and places its output on a channel, as a
// calculation does.
type refHolder struct {
	Key      string
	Note     string
	Channels []channel.Key
	Labels   []uuid.UUID
	Output   channel.Key
}

func (h refHolder) GorpKey() string { return h.Key }

func (h refHolder) EncodeOrc(w *orc.Writer) error {
	w.String(h.Key)
	w.String(h.Note)
	w.Uint32(uint32(len(h.Channels)))
	for _, k := range h.Channels {
		w.Uint32(uint32(k))
	}
	w.Uint32(uint32(len(h.Labels)))
	for _, l := range h.Labels {
		w.Write(l[:])
	}
	w.Uint32(uint32(h.Output))
	return nil
}

func (h *refHolder) DecodeOrc(r *orc.Reader) (err error) {
	if h.Key, err = r.String(); err != nil {
		return err
	}
	if h.Note, err = r.String(); err != nil {
		return err
	}
	n, err := r.Uint32()
	if err != nil {
		return err
	}
	h.Channels = make([]channel.Key, n)
	for i := range h.Channels {
		k, err := r.Uint32()
		if err != nil {
			return err
		}
		h.Channels[i] = channel.Key(k)
	}
	if n, err = r.Uint32(); err != nil {
		return err
	}
	h.Labels = make([]uuid.UUID, n)
	for i := range h.Labels {
		if _, err = r.Read(h.Labels[i][:]); err != nil {
			return err
		}
	}
	out, err := r.Uint32()
	h.Output = channel.Key(out)
	return err
}

func refHolderReferences() []gorp.Reference[string, *refHolder] {
	return []gorp.Reference[string, *refHolder]{
		gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *refHolder, channel.Key]{
			Name:     "channels",
			Table:    "channel",
			OnDelete: gorp.Restrict,
			Kind:     gorp.Use,
			Targets:  func(h *refHolder) []channel.Key { return h.Channels },
		}),
		gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *refHolder, uuid.UUID]{
			Name:     "labels",
			Table:    "label",
			OnDelete: gorp.Cascade,
			Kind:     gorp.Place,
			Targets:  func(h *refHolder) []uuid.UUID { return h.Labels },
		}),
		gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *refHolder, channel.Key]{
			Name:     "output",
			Table:    "channel",
			OnDelete: gorp.Restrict,
			Kind:     gorp.Place,
			Targets: func(h *refHolder) []channel.Key {
				if h.Output == 0 {
					return nil
				}
				return []channel.Key{h.Output}
			},
		}),
	}
}

var _ = Describe("PublishReferenceChanges", Ordered, func() {
	var holders *gorp.Table[string, *refHolder]
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		holders = MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[string, *refHolder]{
			DB:         db,
			Name:       "signals_test_holder",
			References: refHolderReferences(),
		}))
		DeferCleanup(func() { Expect(holders.Close()).To(Succeed()) })
	})

	var (
		sigs    *signals.Provider
		receive func() [][]byte
		changes func() []string
	)
	BeforeEach(func(ctx SpecContext) {
		sigs = MustSucceed(signals.New(signals.Config{
			DB:      db,
			Channel: channelSvc,
			Framer:  nodeFramer,
		}))
		Expect(sigs.PublishReferenceChanges(ctx)).To(Succeed())
		StartRun(sigs.Run)
		ch := retrieveChannel(ctx, "sy_reference_change")
		Expect(ch.DataType).To(Equal(telem.StringT))
		// The streamer reads the channel as a task does.
		responses := openStreamer(ctx, ch.Key())
		receive = func() [][]byte {
			GinkgoHelper()
			return receiveSamples(responses)
		}
		changes = func() []string {
			GinkgoHelper()
			return lo.Map(receive(), func(s []byte, _ int) string { return string(s) })
		}
	})

	createChannel := func(ctx SpecContext) channel.Key {
		GinkgoHelper()
		ch := channel.Channel{Name: nextName(), DataType: telem.Float32T, Virtual: true}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch.Key()
	}
	createLabel := func(ctx SpecContext) uuid.UUID {
		GinkgoHelper()
		l := label.Label{Key: uuid.New(), Name: nextName(), Color: labelColor}
		Expect(gorp.NewCreate[uuid.UUID, *label.Label]().Entry(&l).Exec(ctx, db)).
			To(Succeed())
		return l.Key
	}
	set := func(ctx SpecContext, hs ...refHolder) {
		GinkgoHelper()
		Expect(
			holders.NewCreate().Entries(new(lo.ToSlicePtr(hs))).Exec(ctx, db),
		).To(Succeed())
	}
	channelID := func(k channel.Key) string {
		return resource.ID{Type: resource.TypeChannel, Key: gorp.FormatKey(k)}.String()
	}
	labelID := func(k uuid.UUID) string {
		return resource.ID{Type: resource.TypeLabel, Key: gorp.FormatKey(k)}.String()
	}

	It("Should write the target of each added link once", func(ctx SpecContext) {
		a, b, out := createChannel(ctx), createChannel(ctx), createChannel(ctx)
		l := createLabel(ctx)
		set(ctx, refHolder{
			Key:      nextName(),
			Channels: []channel.Key{a, b},
			Labels:   []uuid.UUID{l},
			Output:   out,
		})
		Expect(changes()).To(ConsistOf(
			channelID(a),
			channelID(b),
			channelID(out),
			labelID(l),
		))
	})

	It("Should write nothing for a write that keeps its targets", func(
		ctx SpecContext,
	) {
		a, b := createChannel(ctx), createChannel(ctx)
		h := refHolder{Key: nextName(), Channels: []channel.Key{a}}
		set(ctx, h)
		Expect(changes()).To(ConsistOf(channelID(a)))
		h.Note = "kept"
		set(ctx, h)
		set(ctx, refHolder{Key: nextName(), Channels: []channel.Key{b}})
		Expect(changes()).To(ConsistOf(channelID(b)))
	})

	It("Should write the removed targets of a delete", func(ctx SpecContext) {
		a := createChannel(ctx)
		h := refHolder{Key: nextName(), Channels: []channel.Key{a}}
		set(ctx, h)
		Expect(changes()).To(ConsistOf(channelID(a)))
		Expect(holders.NewDelete().
			Where(gorp.MatchKeys[string, *refHolder](h.Key)).
			Exec(ctx, db)).To(Succeed())
		Expect(changes()).To(ConsistOf(channelID(a)))
	})

	It("Should write the targets of the holders that a cascade deletes", func(
		ctx SpecContext,
	) {
		a, l := createChannel(ctx), createLabel(ctx)
		set(ctx, refHolder{
			Key:      nextName(),
			Channels: []channel.Key{a},
			Labels:   []uuid.UUID{l},
		})
		Expect(changes()).To(ConsistOf(channelID(a), labelID(l)))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return labelSvc.NewWriter(tx).Delete(ctx, l)
		})).To(Succeed())
		Expect(changes()).To(ConsistOf(channelID(a), labelID(l)))
	})

	It("Should write a target that two holders of one commit add once", func(
		ctx SpecContext,
	) {
		a := createChannel(ctx)
		first, second := nextName(), nextName()
		set(
			ctx,
			refHolder{Key: first, Channels: []channel.Key{a}},
			refHolder{Key: second, Channels: []channel.Key{a}},
		)
		Expect(changes()).To(Equal([]string{channelID(a)}))
	})

	It("Should write the old and the new target of a move", func(ctx SpecContext) {
		from, to := createLabel(ctx), createLabel(ctx)
		h := refHolder{Key: nextName(), Labels: []uuid.UUID{from}}
		set(ctx, h)
		Expect(changes()).To(ConsistOf(labelID(from)))
		h.Labels = []uuid.UUID{to}
		set(ctx, h)
		Expect(changes()).To(ConsistOf(labelID(from), labelID(to)))
	})

	It("Should write the channel of a calculation's output", func(ctx SpecContext) {
		out := createChannel(ctx)
		set(ctx, refHolder{Key: nextName(), Output: out})
		Expect(changes()).To(ConsistOf(channelID(out)))
	})

	It("Should find the target of each sample as its record", func(ctx SpecContext) {
		a := createChannel(ctx)
		set(ctx, refHolder{Key: nextName(), Channels: []channel.Key{a}})
		samples := receive()
		Expect(samples).To(HaveLen(1))
		ch := retrieveChannel(ctx, "sy_reference_change")
		// A client writer cannot open the channel, so it cannot forge a change.
		Expect(sigs.Publishes(ch.Key())).To(BeTrue())
		record := sigs.Records()[ch.Key()]
		Expect(record.Deleted).To(BeFalse())
		Expect(record.Of(samples[0])).To(Equal(resource.ID{
			Type: resource.TypeChannel,
			Key:  gorp.FormatKey(a),
		}))
		Expect(record.Of([]byte("channel"))).Error().
			To(MatchError(validate.ErrValidation))
	})
})

var _ = Describe("PublishReferenceChanges with a table of no resource type", func() {
	var (
		holders *gorp.Table[string, *refHolder]
		sigs    *signals.Provider
	)
	BeforeEach(func(ctx SpecContext) {
		// Holders of other specs stay in the table, and can have fewer labels.
		labelAt := func(i int) func(*refHolder) []uuid.UUID {
			return func(h *refHolder) []uuid.UUID {
				if i >= len(h.Labels) {
					return nil
				}
				return h.Labels[i : i+1]
			}
		}
		// The holder points at a label, which is a resource, and at an entry of the
		// UUID
		// table, which is not.
		holders = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *refHolder]{
			DB:   db,
			Name: "signals_test_holder",
			References: []gorp.Reference[string, *refHolder]{
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[string, *refHolder, uuid.UUID]{
						Name:     "label",
						Table:    "label",
						OnDelete: gorp.Restrict,
						Kind:     gorp.Use,
						Targets:  labelAt(0),
					},
				),
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[string, *refHolder, uuid.UUID]{
						Name:     "entry",
						Table:    uuidTableName,
						OnDelete: gorp.Restrict,
						Kind:     gorp.Use,
						Targets:  labelAt(1),
					},
				),
			},
		}))
		sigs = MustSucceed(signals.New(signals.Config{
			DB:      db,
			Channel: channelSvc,
			Framer:  nodeFramer,
		}))
	})

	It("Should fail for a table that the caller does not name", func(ctx SpecContext) {
		Expect(sigs.PublishReferenceChanges(ctx, "other")).To(MatchError(
			`[signals] - referenced table "signals_test_uuid" names no resource type`,
		))
	})

	It("Should announce only the resources that a record points at", func(
		ctx SpecContext,
	) {
		Expect(sigs.PublishReferenceChanges(ctx, uuidTableName)).To(Succeed())
		StartRun(sigs.Run)
		responses := openStreamer(
			ctx,
			retrieveChannel(ctx, "sy_reference_change").Key(),
		)
		l := label.Label{Key: uuid.New(), Name: nextName(), Color: labelColor}
		Expect(gorp.NewCreate[uuid.UUID, *label.Label]().Entry(&l).Exec(ctx, db)).
			To(Succeed())
		entry := testUUIDEntry{Key: uuid.New()}
		Expect(uuidTable.NewCreate().Entry(&entry).Exec(ctx, db)).To(Succeed())
		h := refHolder{Key: nextName(), Labels: []uuid.UUID{l.Key, entry.GorpKey()}}
		Expect(holders.NewCreate().Entry(&h).Exec(ctx, db)).To(Succeed())
		Expect(receiveSamples(responses)).To(HaveExactElements(BeEquivalentTo(
			resource.ID{Type: resource.TypeLabel, Key: gorp.FormatKey(l.Key)}.String(),
		)))
	})
})

var _ = Describe("PublishReferenceChanges beside a table", func() {
	It("Should write the set and the reference change of one commit in one frame", func(
		ctx SpecContext,
	) {
		holders := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[string, *refHolder]{
			DB:         db,
			Name:       "signals_test_frame_holder",
			References: refHolderReferences(),
		}))
		DeferCleanup(func() { Expect(holders.Close()).To(Succeed()) })
		sigs := MustSucceed(signals.New(signals.Config{
			DB:      db,
			Channel: channelSvc,
			Framer:  nodeFramer,
		}))
		setName := nextName()
		Expect(sigs.PublishTable(ctx, signals.TableConfig[string, *refHolder]{
			Changes:    holders.Changes,
			Resource:   testResource[string],
			SetName:    setName,
			DeleteName: nextName(),
		})).To(Succeed())
		Expect(sigs.PublishReferenceChanges(ctx)).To(Succeed())
		StartRun(sigs.Run)
		set := retrieveChannel(ctx, setName)
		ref := retrieveChannel(ctx, "sy_reference_change")
		responses := openStreamer(ctx, set.Key(), ref.Key())
		c := channel.Channel{Name: nextName(), DataType: telem.Float32T, Virtual: true}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		h := refHolder{Key: nextName(), Channels: []channel.Key{c.Key()}}
		Expect(holders.NewCreate().Entry(&h).Exec(ctx, db)).To(Succeed())
		var res framer.StreamerResponse
		Eventually(func() bool {
			select {
			case res = <-responses.Outlet():
				return !res.Frame.Empty()
			default:
				return false
			}
		}).Should(BeTrue())
		Expect(res.Frame.KeysSlice()).To(ConsistOf(set.Key(), ref.Key()))
	})
})

// feedBytes returns the bytes of the live objects that the methods of a reference feed
// allocated since runtime.MemProfileRate became 1.
func feedBytes() int64 {
	// The profile counts the frees of a collection from the next one on.
	runtime.GC()
	runtime.GC()
	n, _ := runtime.MemProfile(nil, true)
	records := make([]runtime.MemProfileRecord, n)
	for {
		var ok bool
		if n, ok = runtime.MemProfile(records, true); ok {
			break
		}
		records = make([]runtime.MemProfileRecord, n+n/2)
	}
	var held int64
	for _, r := range records[:n] {
		frames := runtime.CallersFrames(r.Stack())
		for {
			f, more := frames.Next()
			if strings.Contains(f.Function, "signals.(*referenceFeed).") {
				held += r.InUseBytes()
				break
			}
			if !more {
				break
			}
		}
	}
	return held
}

var _ = Describe("PublishReferenceChanges after a bulk commit", func() {
	const bulkTargets = 20_000
	It("Should free the room of a bulk commit once small commits follow", func(
		ctx SpecContext,
	) {
		holders := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[string, *refHolder]{
			DB:         db,
			Name:       "signals_test_bulk_holder",
			References: refHolderReferences(),
		}))
		DeferCleanup(func() { Expect(holders.Close()).To(Succeed()) })
		// The labels, their holder, and the channel exist before the provider runs, so
		// the delete of the holder is the only bulk commit that it sees.
		labels := make([]label.Label, bulkTargets)
		keys := make([]uuid.UUID, bulkTargets)
		for i := range labels {
			keys[i] = uuid.New()
			labels[i] = label.Label{Key: keys[i], Name: nextName(), Color: labelColor}
		}
		Expect(
			gorp.NewCreate[uuid.UUID, *label.Label]().Entries(new(lo.ToSlicePtr(labels))).
				Exec(ctx, db),
		).
			To(Succeed())
		bulk := refHolder{Key: nextName(), Labels: keys}
		Expect(holders.NewCreate().Entry(&bulk).Exec(ctx, db)).To(Succeed())
		c := channel.Channel{Name: nextName(), DataType: telem.Float32T, Virtual: true}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		sigs := MustSucceed(signals.New(signals.Config{
			DB:      db,
			Channel: channelSvc,
			Framer:  nodeFramer,
		}))
		Expect(sigs.PublishReferenceChanges(ctx)).To(Succeed())
		StartRun(sigs.Run)
		ref := retrieveChannel(ctx, "sy_reference_change")
		responses := openStreamer(ctx, ref.Key())
		// The bytes of the feed's own allocations leave out the store's room for the
		// bulk delete, which the heap holds for as long as the store wants.
		Expect(holders.NewDelete().
			Where(gorp.MatchKeys[string, *refHolder](bulk.Key)).
			Exec(ctx, db)).To(Succeed())
		Expect(receiveSamples(responses)).To(HaveLen(bulkTargets))
		Expect(feedBytes()).To(BeNumerically(">", 1<<20))
		for range 10 {
			h := refHolder{Key: nextName(), Channels: []channel.Key{c.Key()}}
			Expect(holders.NewCreate().Entry(&h).Exec(ctx, db)).To(Succeed())
			Expect(receiveSamples(responses)).To(HaveLen(1))
		}
		Expect(feedBytes()).To(BeNumerically("<", 256<<10))
	})
})

// labelColor is the color of the labels that the specs create.
var labelColor = color.Ref{Variant: color.FixedRef{}}
