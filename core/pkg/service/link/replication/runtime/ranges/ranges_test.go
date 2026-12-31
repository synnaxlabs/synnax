// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ranges_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/ranges"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/remote"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/breaker"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const arrival = 20 * time.Second

// statusKey is the key of the status with the progress to a Core.
func statusKey(there uuid.UUID) status.Key {
	return "link_copy_ranges:" + there.String()
}

// bench is a Core whose ranges a task copies to another Core.
type bench struct {
	here, there testutil.Core
	registry    *ranges.Registry
	close       func()
	link        link.Key
	proxy       *testutil.Proxy
	task        task.Task
	// changed gets a value when the Core behind the link is not the target any more.
	changed chan struct{}
}

func (b *bench) config() ranges.Config {
	return ranges.Config{
		DB:         b.here.DB,
		Status:     b.here.Status,
		Task:       b.here.Task,
		Link:       b.here.Link,
		Range:      b.here.Ranger,
		Pair:       b.here.RangeMetadata,
		Label:      b.here.Label,
		Color:      b.here.Color,
		ClusterKey: b.here.ClusterKey,
		Retry:      breaker.Config{BaseInterval: 10 * time.Millisecond, Scale: 1},
	}
}

// open closes the registry and opens a new one, as a restart of the Core does.
func (b *bench) open(ctx context.Context) {
	GinkgoHelper()
	if b.close != nil {
		b.close()
	}
	registry := MustSucceed(ranges.Open(ctx, b.config()))
	b.registry = registry
	b.close = sync.OnceFunc(func() {
		GinkgoHelper()
		Expect(registry.Close()).To(Succeed())
	})
	DeferCleanup(b.close)
}

func (b *bench) newTask(ctx context.Context, name string) task.Task {
	GinkgoHelper()
	t := task.Task{
		Key: uuid.New(), Rack: new(b.here.Rack.EmbeddedKey), Name: name,
		Type: "link_copy", Config: map[string]any{},
	}
	Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&t).Exec(ctx, b.here.DB)).
		To(Succeed())
	return t
}

func (b *bench) deleteTask(ctx context.Context) {
	GinkgoHelper()
	Expect(b.here.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return b.here.Task.NewWriter(tx).Delete(ctx, b.task.Key, false)
	})).To(Succeed())
}

// start copies the ranges that ended after from until stop.
func (b *bench) start(ctx context.Context, from telem.TimeStamp) (stop func()) {
	GinkgoHelper()
	return b.startTo(ctx, remote.Identity{
		ClusterKey: b.there.ClusterKey, StoreKey: b.there.Core.StoreKey(),
	}, from)
}

func (b *bench) startTo(
	ctx context.Context,
	id remote.Identity,
	from telem.TimeStamp,
) (stop func()) {
	GinkgoHelper()
	core := remote.NewCore(b.here.Link, b.link)
	// The ctx of a spec ends before its cleanups, and a task outlives neither.
	end := b.registry.Start(context.WithoutCancel(ctx), ranges.Target{
		Core: core, Identity: id, Task: b.task, Link: b.link, From: from,
		OnChange: func() { b.changed <- struct{}{} },
	})
	stop = sync.OnceFunc(func() {
		end()
		core.Close()
	})
	DeferCleanup(stop)
	return stop
}

func inTx(ctx context.Context, c testutil.Core, f func(gorp.Tx) error) {
	GinkgoHelper()
	Expect(c.DB.WithTx(ctx, f)).To(Succeed())
}

func seconds(start, end int64) telem.TimeRange {
	return telem.TimeRange{
		Start: telem.TimeStamp(start) * telem.SecondTS,
		End:   telem.TimeStamp(end) * telem.SecondTS,
	}
}

func createRange(
	ctx context.Context,
	c testutil.Core,
	r ranger.Range,
) ranger.Range {
	GinkgoHelper()
	if r.TimeRange.IsZero() {
		r.TimeRange = seconds(10, 20)
	}
	inTx(ctx, c, func(tx gorp.Tx) error {
		return c.Ranger.NewWriter(tx).Create(ctx, &r)
	})
	return r
}

func edit(
	ctx context.Context,
	c testutil.Core,
	key ranger.Key,
	field string,
	value any,
) {
	GinkgoHelper()
	inTx(ctx, c, func(tx gorp.Tx) error {
		return c.Ranger.NewWriter(tx).Apply(ctx, key, ranger.NewSetAction(
			ranger.SetPayload{Path: []string{field}, Value: value},
		))
	})
}

func deleteRange(ctx context.Context, c testutil.Core, key ranger.Key) {
	GinkgoHelper()
	inTx(ctx, c, func(tx gorp.Tx) error {
		return c.Ranger.NewWriter(tx).Delete(ctx, key)
	})
}

func setPair(ctx context.Context, c testutil.Core, p metadata.Pair) {
	GinkgoHelper()
	inTx(ctx, c, func(tx gorp.Tx) error {
		return c.RangeMetadata.NewWriter(tx).Create(ctx, p)
	})
}

func createLabel(ctx context.Context, c testutil.Core, name string) label.Key {
	GinkgoHelper()
	l := label.Label{Name: name, Color: fixed(1, 2, 3)}
	inTx(ctx, c, func(tx gorp.Tx) error {
		return c.Label.NewWriter(tx).Create(ctx, &l)
	})
	return l.Key
}

func fixed(r, g, b uint8) color.Ref {
	return color.Ref{
		Variant: color.FixedRef{Value: xcolor.Color{R: r, G: g, B: b, A: 1}},
	}
}

// find returns the range of c with key.
func find(
	ctx context.Context,
	c testutil.Core,
	key ranger.Key,
) (r ranger.Range, err error) {
	err = c.Ranger.NewRetrieve().
		Where(ranger.MatchKeys(key)).
		Entry(&r).
		Exec(ctx, c.DB)
	return r, err
}

// held returns the range on the other Core with key, once it is there.
func (b *bench) held(ctx context.Context, key ranger.Key) (r ranger.Range) {
	GinkgoHelper()
	Eventually(func() (err error) {
		r, err = find(ctx, b.there, key)
		return err
	}).WithTimeout(arrival).Should(Succeed())
	return r
}

func labelNames(ctx context.Context, c testutil.Core, r ranger.Range) []string {
	GinkgoHelper()
	var held []label.Label
	Expect(c.Label.NewRetrieve().
		Where(label.MatchKeys(r.Labels...)).
		Entries(&held).
		Exec(ctx, c.DB)).To(Succeed())
	return lo.Map(held, func(l label.Label, _ int) string { return l.Name })
}

func pairsOf(
	ctx context.Context,
	c testutil.Core,
	key ranger.Key,
) map[string]string {
	GinkgoHelper()
	held := MustSucceed(c.RangeMetadata.NewReader(c.DB).List(ctx, key))
	return lo.SliceToMap(
		held, func(p metadata.Pair) (string, string) { return p.Key, p.Value },
	)
}

// memory returns what the Core stores of its ranges on the other one.
func (b *bench) memory(ctx context.Context) (*ranges.Memory, error) {
	stored := gorp.WrapReader[uuid.UUID, *ranges.Memory](b.here.DB)
	return stored.Get(ctx, b.there.ClusterKey)
}

// progress returns the status with the progress.
func (b *bench) progress(ctx context.Context) (status.Status[any], error) {
	var s status.Status[any]
	err := b.here.Status.NewRetrieve[any]().
		Where(status.MatchKeys[any](statusKey(b.there.ClusterKey))).
		Entry(&s).
		Exec(ctx, b.here.DB)
	return s, err
}

// settled waits until no range waits.
func (b *bench) settled(ctx context.Context) {
	GinkgoHelper()
	Eventually(b.memory).WithArguments(ctx).WithTimeout(arrival).Should(SatisfyAll(
		HaveField("Task", b.task.Key),
		HaveField("Walked", HaveValue(Equal(uuid.Max()))),
		HaveField("Added", BeEmpty()),
		HaveField("Changed", BeEmpty()),
	))
}

// forgotten waits until no status holds the progress.
func (b *bench) forgotten(ctx context.Context) {
	GinkgoHelper()
	Eventually(func() error {
		_, err := b.progress(ctx)
		return err
	}).WithTimeout(arrival).Should(MatchError(query.ErrNotFound))
}

var _ = Describe("Ranges", func() {
	var b *bench
	BeforeEach(func(ctx SpecContext) {
		b = &bench{
			here: testutil.Serve(ctx, "Engine"), there: testutil.Serve(ctx, "Lab"),
			changed: make(chan struct{}, 1),
		}
		b.link, b.proxy = b.here.LinkThrough(ctx, b.there, "Lab")
		b.task = b.newTask(ctx, "Copy to Lab")
		// One registry at a time can hold the progress of a Core.
		Expect(b.here.LinkCopyFactory.Close()).To(Succeed())
		b.open(ctx)
	})

	Describe("What crosses", func() {
		It("Should copy a range with its labels, metadata, and origin", func(
			ctx SpecContext,
		) {
			r := createRange(ctx, b.here, ranger.Range{
				Name:      "Hot fire",
				TimeRange: seconds(10, 20),
				Color:     new(fixed(9, 8, 7)),
				Labels:    []label.Key{createLabel(ctx, b.here, "Passed")},
			})
			setPair(ctx, b.here, metadata.Pair{Range: r.Key, Key: "part", Value: "A1"})
			b.start(ctx, 0)
			b.settled(ctx)
			held := b.held(ctx, r.Key)
			Expect(held).To(SatisfyAll(
				HaveField("Name", "Hot fire"),
				HaveField("TimeRange", r.TimeRange),
				HaveField("Color", r.Color),
				HaveField("Origin", HaveValue(Equal(b.here.ClusterKey))),
			))
			Expect(labelNames(ctx, b.there, held)).To(ConsistOf("Passed"))
			Expect(pairsOf(ctx, b.there, r.Key)).
				To(Equal(map[string]string{"part": "A1"}))
		})
		It("Should copy a range that is in progress, and its end after", func(
			ctx SpecContext,
		) {
			b.start(ctx, 0)
			b.settled(ctx)
			r := createRange(ctx, b.here, ranger.Range{
				Name: "Hot fire",
				TimeRange: telem.TimeRange{
					Start: 1_000_000_001, End: telem.TimeStampMax,
				},
			})
			Expect(b.held(ctx, r.Key).TimeRange).To(Equal(r.TimeRange))
			done := telem.TimeRange{
				Start: 1_000_000_001,
				End:   1_800_000_000_000_000_001,
			}
			edit(ctx, b.here, r.Key, "time_range", done)
			Eventually(find).WithArguments(ctx, b.there, r.Key).
				WithTimeout(arrival).
				Should(HaveField("TimeRange", done))
		})
		It("Should keep here what ended before the start or came from elsewhere", func(
			ctx SpecContext,
		) {
			before := []ranger.Key{
				createRange(ctx, b.here, ranger.Range{
					Name: "Old", TimeRange: seconds(10, 20),
				}).Key,
				createRange(ctx, b.here, ranger.Range{
					Name: "Copied", TimeRange: seconds(30, 40), Origin: new(uuid.New()),
				}).Key,
			}
			b.start(ctx, 20*telem.SecondTS)
			b.settled(ctx)
			after := []ranger.Key{
				createRange(ctx, b.here, ranger.Range{
					Name: "Also old", TimeRange: seconds(11, 20),
				}).Key,
				createRange(ctx, b.here, ranger.Range{
					Name: "Also copied", TimeRange: seconds(30, 40),
					Origin: new(uuid.New()),
				}).Key,
			}
			last := createRange(ctx, b.here, ranger.Range{
				Name: "New", TimeRange: seconds(10, 21),
			})
			b.held(ctx, last.Key)
			b.settled(ctx)
			for _, key := range slices.Concat(before, after) {
				Expect(find(ctx, b.there, key)).
					Error().To(MatchError(query.ErrNotFound))
			}
		})
		It("Should keep the attached configuration here", func(ctx SpecContext) {
			r := createRange(ctx, b.here, ranger.Range{Name: "Hot fire"})
			inTx(ctx, b.here, func(tx gorp.Tx) error {
				return b.here.Ranger.NewWriter(tx).AttachConfiguration(
					ctx, r.Key, ranger.Configuration{},
				)
			})
			b.start(ctx, 0)
			Expect(b.held(ctx, r.Key).Configuration).To(BeNil())
		})
		It("Should leave alone a range of the same key that was made there", func(
			ctx SpecContext,
		) {
			r := createRange(ctx, b.here, ranger.Range{Name: "Here"})
			createRange(ctx, b.there, ranger.Range{Key: r.Key, Name: "There"})
			b.start(ctx, 0)
			b.settled(ctx)
			Expect(MustSucceed(find(ctx, b.there, r.Key)).Name).To(Equal("There"))
		})
	})

	Describe("A change", func() {
		var r ranger.Range
		BeforeEach(func(ctx SpecContext) {
			r = createRange(ctx, b.here, ranger.Range{
				Name: "Hot fire", Color: new(fixed(9, 8, 7)),
				Labels: []label.Key{createLabel(ctx, b.here, "Passed")},
			})
			setPair(ctx, b.here, metadata.Pair{Range: r.Key, Key: "part", Value: "A1"})
			b.start(ctx, 0)
			b.settled(ctx)
		})
		It("Should replace the values that this Core owns, and keep the others", func(
			ctx SpecContext,
		) {
			edit(ctx, b.there, r.Key, "name", "Edited there")
			extra := createLabel(ctx, b.there, "Reviewed")
			edit(ctx, b.there, r.Key, "labels",
				append(MustSucceed(find(ctx, b.there, r.Key)).Labels, extra))
			setPair(
				ctx,
				b.there,
				metadata.Pair{Range: r.Key, Key: "note", Value: "good"},
			)
			inTx(ctx, b.here, func(tx gorp.Tx) error {
				return b.here.RangeMetadata.NewWriter(tx).Apply(
					ctx, metadata.Pair{Range: r.Key, Key: "part"}.GorpKey(),
					metadata.NewSetAction(metadata.SetPayload{Path: []string{"value"}, Value: "A2"}),
				)
			})
			setPair(ctx, b.here, metadata.Pair{Range: r.Key, Key: "shift", Value: "2"})
			Eventually(func() map[string]string {
				return pairsOf(ctx, b.there, r.Key)
			}).WithTimeout(arrival).Should(Equal(map[string]string{
				"part": "A2", "shift": "2", "note": "good",
			}))
			held := MustSucceed(find(ctx, b.there, r.Key))
			Expect(held.Name).To(Equal("Hot fire"))
			Expect(labelNames(ctx, b.there, held)).To(ConsistOf("Passed", "Reviewed"))
		})
		It("Should take the color away there when it goes here", func(ctx SpecContext) {
			inTx(ctx, b.here, func(tx gorp.Tx) error {
				return b.here.Ranger.NewWriter(tx).Apply(
					ctx, r.Key, ranger.NewRemoveAction(ranger.RemovePayload{
						Path: []string{}, Key: "color",
					}),
				)
			})
			Eventually(find).WithArguments(ctx, b.there, r.Key).
				WithTimeout(arrival).
				Should(HaveField("Color", BeNil()))
		})
		It("Should delete nothing there", func(ctx SpecContext) {
			gone := createRange(ctx, b.here, ranger.Range{Name: "Gone"})
			b.held(ctx, gone.Key)
			deleteRange(ctx, b.here, gone.Key)
			edit(ctx, b.here, r.Key, "labels", []label.Key{})
			inTx(ctx, b.here, func(tx gorp.Tx) error {
				return b.here.RangeMetadata.NewWriter(tx).Delete(ctx, r.Key, "part")
			})
			edit(ctx, b.here, r.Key, "name", "Last change")
			Eventually(find).WithArguments(ctx, b.there, r.Key).
				WithTimeout(arrival).
				Should(HaveField("Name", "Last change"))
			held := MustSucceed(find(ctx, b.there, r.Key))
			Expect(labelNames(ctx, b.there, held)).To(ConsistOf("Passed"))
			Expect(pairsOf(ctx, b.there, r.Key)).To(HaveKeyWithValue("part", "A1"))
			Expect(MustSucceed(find(ctx, b.there, gone.Key)).Name).To(Equal("Gone"))
		})
		It("Should not bring back a range that a person deleted there", func(
			ctx SpecContext,
		) {
			deleteRange(ctx, b.there, r.Key)
			edit(ctx, b.here, r.Key, "name", "Changed")
			marker := createRange(ctx, b.here, ranger.Range{Name: "Marker"})
			b.held(ctx, marker.Key)
			b.settled(ctx)
			Expect(find(ctx, b.there, r.Key)).
				Error().To(MatchError(query.ErrNotFound))
		})
		It("Should not bring back a deleted range when its label is deleted here", func(
			ctx SpecContext,
		) {
			deleteRange(ctx, b.there, r.Key)
			inTx(ctx, b.here, func(tx gorp.Tx) error {
				return b.here.Label.NewWriter(tx).Delete(ctx, r.Labels...)
			})
			Expect(MustSucceed(find(ctx, b.here, r.Key)).Labels).To(BeEmpty())
			marker := createRange(ctx, b.here, ranger.Range{Name: "Marker"})
			b.held(ctx, marker.Key)
			b.settled(ctx)
			Expect(find(ctx, b.there, r.Key)).
				Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Labels and colors", func() {
		It("Should use the label there that has the name", func(ctx SpecContext) {
			there := createLabel(ctx, b.there, "Passed")
			r := createRange(ctx, b.here, ranger.Range{
				Name:   "Hot fire",
				Labels: []label.Key{createLabel(ctx, b.here, "Passed")},
			})
			b.start(ctx, 0)
			Expect(b.held(ctx, r.Key).Labels).To(Equal([]label.Key{there}))
		})
		It("Should turn a named color that is not there into its light value", func(
			ctx SpecContext,
		) {
			own := color.Named{
				Name:  "Ours",
				Light: xcolor.Color{R: 4, G: 5, B: 6, A: 1},
			}
			inTx(ctx, b.here, func(tx gorp.Tx) error {
				return b.here.Color.NewWriter(tx).Create(ctx, &own)
			})
			shared := color.Named{Key: uuid.New(), Name: "Shared", Light: own.Light}
			for _, c := range []testutil.Core{b.here, b.there} {
				inTx(ctx, c, func(tx gorp.Tx) error {
					made := shared
					return c.Color.NewWriter(tx).Create(ctx, &made)
				})
			}
			named := func(key color.Key) *color.Ref {
				return &color.Ref{Variant: color.NamedRef{Key: key}}
			}
			first := createRange(ctx, b.here, ranger.Range{
				Name: "Ours", Color: named(own.Key),
			})
			second := createRange(ctx, b.here, ranger.Range{
				Name: "Shared", Color: named(shared.Key),
			})
			b.start(ctx, 0)
			Expect(b.held(ctx, first.Key).Color).To(HaveValue(Equal(fixed(4, 5, 6))))
			Expect(b.held(ctx, second.Key).Color).To(Equal(named(shared.Key)))
		})
	})

	Describe("Parents", func() {
		It("Should send a parent first, whatever its time", func(ctx SpecContext) {
			top := createRange(ctx, b.here, ranger.Range{
				Name: "Campaign", TimeRange: seconds(1, 2),
			})
			setPair(
				ctx,
				b.here,
				metadata.Pair{Range: top.Key, Key: "part", Value: "A1"},
			)
			middle := createRange(ctx, b.here, ranger.Range{
				Name: "Day", TimeRange: seconds(1, 3), Parent: &top.Key,
			})
			child := createRange(ctx, b.here, ranger.Range{
				Name: "Hot fire", TimeRange: seconds(10, 20), Parent: &middle.Key,
			})
			b.start(ctx, 5*telem.SecondTS)
			Expect(b.held(ctx, child.Key).Parent).To(HaveValue(Equal(middle.Key)))
			Expect(b.held(ctx, middle.Key).Parent).To(HaveValue(Equal(top.Key)))
			b.settled(ctx)
			Expect(pairsOf(ctx, b.there, top.Key)).To(HaveKeyWithValue("part", "A1"))
		})
		It("Should put a child at the top when its parent was deleted there", func(
			ctx SpecContext,
		) {
			parent := createRange(ctx, b.here, ranger.Range{Name: "Campaign"})
			b.start(ctx, 0)
			b.settled(ctx)
			deleteRange(ctx, b.there, parent.Key)
			child := createRange(ctx, b.here, ranger.Range{
				Name: "Hot fire", Parent: &parent.Key,
			})
			Expect(b.held(ctx, child.Key).Parent).To(BeNil())
			Expect(find(ctx, b.there, parent.Key)).
				Error().To(MatchError(query.ErrNotFound))
		})
		It("Should set a parent there only while the range has none", func(
			ctx SpecContext,
		) {
			first := createRange(ctx, b.here, ranger.Range{Name: "First"})
			second := createRange(ctx, b.here, ranger.Range{Name: "Second"})
			child := createRange(ctx, b.here, ranger.Range{Name: "Hot fire"})
			b.start(ctx, 0)
			b.settled(ctx)
			edit(ctx, b.here, child.Key, "parent", first.Key)
			Eventually(find).WithArguments(ctx, b.there, child.Key).
				WithTimeout(arrival).
				Should(HaveField("Parent", HaveValue(Equal(first.Key))))
			edit(ctx, b.here, child.Key, "parent", second.Key)
			edit(ctx, b.here, child.Key, "name", "Moved")
			Eventually(find).WithArguments(ctx, b.there, child.Key).
				WithTimeout(arrival).
				Should(SatisfyAll(
					HaveField("Name", "Moved"),
					HaveField("Parent", HaveValue(Equal(first.Key))),
				))
		})
	})

	Describe("A cut", func() {
		It("Should send the metadata of a range that is there without it", func(
			ctx SpecContext,
		) {
			r := createRange(ctx, b.here, ranger.Range{Name: "Hot fire"})
			setPair(ctx, b.here, metadata.Pair{Range: r.Key, Key: "part", Value: "A1"})
			// A cut after the create and before the metadata leaves this.
			createRange(ctx, b.there, ranger.Range{
				Key: r.Key, Name: "Hot fire", Origin: &b.here.ClusterKey,
			})
			b.start(ctx, 0)
			b.settled(ctx)
			Expect(pairsOf(ctx, b.there, r.Key)).
				To(Equal(map[string]string{"part": "A1"}))
		})
		It("Should keep one entry for many edits, and send the last values", func(
			ctx SpecContext,
		) {
			r := createRange(ctx, b.here, ranger.Range{Name: "Hot fire"})
			b.start(ctx, 0)
			b.settled(ctx)
			b.proxy.Cut()
			made := createRange(ctx, b.here, ranger.Range{Name: "During the cut"})
			for i := range 200 {
				edit(ctx, b.here, r.Key, "name", fmt.Sprintf("Edit %d", i))
				edit(ctx, b.here, made.Key, "name", fmt.Sprintf("Name %d", i))
			}
			Eventually(b.memory).WithArguments(ctx).WithTimeout(arrival).
				Should(SatisfyAll(
					HaveField("Added", Equal([]ranger.Key{made.Key})),
					HaveField("Changed", Equal([]ranger.Key{r.Key})),
				))
			Expect(b.progress(ctx)).To(HaveField("Variant", status.VariantInfo))
			b.proxy.Restore()
			b.settled(ctx)
			Expect(MustSucceed(find(ctx, b.there, r.Key)).Name).To(Equal("Edit 199"))
			Expect(MustSucceed(find(ctx, b.there, made.Key)).Name).
				To(Equal("Name 199"))
		})
		It("Should keep what changes while the task is stopped", func(ctx SpecContext) {
			r := createRange(ctx, b.here, ranger.Range{Name: "Hot fire"})
			stop := b.start(ctx, 0)
			b.settled(ctx)
			stop()
			made := createRange(ctx, b.here, ranger.Range{Name: "While stopped"})
			edit(ctx, b.here, r.Key, "name", "Changed")
			b.open(ctx)
			b.start(ctx, 0)
			b.held(ctx, made.Key)
			b.settled(ctx)
			Expect(MustSucceed(find(ctx, b.there, r.Key)).Name).To(Equal("Changed"))
		})
	})

	Describe("The first walk", func() {
		It("Should go on after a restart where it was", func(ctx SpecContext) {
			many := make([]ranger.Range, 2000)
			for i := range many {
				many[i] = ranger.Range{
					Name: fmt.Sprintf("Range %d", i), TimeRange: seconds(10, 20),
				}
			}
			inTx(ctx, b.here, func(tx gorp.Tx) error {
				return b.here.Ranger.NewWriter(tx).CreateMany(ctx, &many)
			})
			b.proxy.SetRoundTrip(100 * time.Millisecond)
			stop := b.start(ctx, 0)
			count := func() (int, error) {
				return b.there.Ranger.NewRetrieve().
					Where(ranger.MatchOriginCore(b.here.ClusterKey)).
					Count(ctx, b.there.DB)
			}
			Eventually(count).WithTimeout(arrival).Should(BeNumerically(">", 0))
			stop()
			b.open(ctx)
			walked := MustSucceed(b.memory(ctx)).Walked
			Expect(walked).ToNot(BeNil())
			Expect(*walked).ToNot(Equal(uuid.Max()))
			Expect(MustSucceed(count())).To(BeNumerically("<", len(many)))
			b.proxy.SetRoundTrip(0)
			b.start(ctx, 0)
			b.settled(ctx)
			Expect(count()).To(Equal(len(many)))
		})
		It("Should not bring back what a person deleted there ahead of it", func(
			ctx SpecContext,
		) {
			// One part of the walk holds 500 ranges, and the walk starts at the last
			// byte of a key. So the child is in the first part, and the others are not.
			parent := ranger.Range{
				Key:       uuid.MustParse("00000000-0000-4000-8000-ffffffffffff"),
				Name:      "Parent",
				TimeRange: seconds(10, 20),
			}
			child := ranger.Range{
				Key:       uuid.MustParse("ffffffff-ffff-4fff-bfff-000000000000"),
				Name:      "Child",
				TimeRange: seconds(10, 20),
				Parent:    &parent.Key,
			}
			many := make([]ranger.Range, 499)
			for i := range many {
				many[i] = ranger.Range{
					Name: fmt.Sprintf("Range %d", i), TimeRange: seconds(10, 20),
				}
			}
			many = append([]ranger.Range{parent, child}, many...)
			inTx(ctx, b.here, func(tx gorp.Tx) error {
				return b.here.Ranger.NewWriter(tx).CreateMany(ctx, &many)
			})
			setPair(ctx, b.here, metadata.Pair{
				Range: parent.Key, Key: "part", Value: "A1",
			})
			// The metadata of a range goes one round trip after it, so the pass goes on
			// while the person deletes the range.
			b.proxy.SetRoundTrip(500 * time.Millisecond)
			b.start(ctx, 0)
			b.held(ctx, parent.Key)
			added := ranger.Range{
				Key:       uuid.MustParse("00000000-0000-4000-8001-ffffffffffff"),
				Name:      "New",
				TimeRange: seconds(10, 20),
			}
			inTx(ctx, b.here, func(tx gorp.Tx) error {
				if err := b.here.Ranger.NewWriter(tx).Create(ctx, &added); err != nil {
					return err
				}
				return b.here.RangeMetadata.NewWriter(tx).Create(ctx, metadata.Pair{
					Range: added.Key, Key: "part", Value: "A1",
				})
			})
			deleteRange(ctx, b.there, parent.Key)
			b.held(ctx, added.Key)
			deleteRange(ctx, b.there, added.Key)
			b.proxy.SetRoundTrip(0)
			b.settled(ctx)
			Expect(MustSucceed(b.memory(ctx)).Sent).To(BeEmpty())
			// The other Core deletes the child with its parent.
			for _, key := range []ranger.Key{parent.Key, child.Key, added.Key} {
				Expect(find(ctx, b.there, key)).
					Error().To(MatchError(query.ErrNotFound))
			}
		})
		It("Should not bring back a deleted parent that ended before the start", func(
			ctx SpecContext,
		) {
			parent := createRange(ctx, b.here, ranger.Range{
				Name: "Campaign", TimeRange: seconds(10, 20),
			})
			first := createRange(ctx, b.here, ranger.Range{
				Name: "First", TimeRange: seconds(40, 50), Parent: &parent.Key,
			})
			stop := b.start(ctx, 30*telem.SecondTS)
			b.held(ctx, first.Key)
			b.settled(ctx)
			// The other Core deletes the first child with its parent.
			deleteRange(ctx, b.there, parent.Key)
			second := createRange(ctx, b.here, ranger.Range{
				Name: "Second", TimeRange: seconds(60, 70), Parent: &parent.Key,
			})
			Expect(b.held(ctx, second.Key).Parent).To(BeNil())
			b.settled(ctx)
			stop()
			b.open(ctx)
			Expect(MustSucceed(b.memory(ctx)).Sent).
				To(Equal([]ranger.Key{parent.Key}))
			older := createRange(ctx, b.here, ranger.Range{
				Name: "Older", TimeRange: seconds(5, 15), Parent: &parent.Key,
			})
			b.start(ctx, 2*telem.SecondTS)
			Expect(b.held(ctx, older.Key).Parent).To(BeNil())
			b.settled(ctx)
			for _, key := range []ranger.Key{parent.Key, first.Key} {
				Expect(find(ctx, b.there, key)).
					Error().To(MatchError(query.ErrNotFound))
			}
			deleteRange(ctx, b.here, parent.Key)
			Eventually(b.memory).WithArguments(ctx).WithTimeout(arrival).
				Should(HaveField("Sent", BeEmpty()))
		})
		It("Should not bring back a deleted parent that an earlier task sent", func(
			ctx SpecContext,
		) {
			parent := createRange(ctx, b.here, ranger.Range{
				Name: "Campaign", TimeRange: seconds(10, 20),
			})
			createChild := func(name string) ranger.Range {
				GinkgoHelper()
				return createRange(ctx, b.here, ranger.Range{
					Name: name, TimeRange: seconds(40, 50), Parent: &parent.Key,
				})
			}
			createChild("First")
			stop := b.start(ctx, 30*telem.SecondTS)
			b.settled(ctx)
			stop()
			b.deleteTask(ctx)
			b.forgotten(ctx)
			b.task = b.newTask(ctx, "Second")
			b.start(ctx, 30*telem.SecondTS)
			b.settled(ctx)
			Expect(find(ctx, b.there, parent.Key)).To(HaveField("Name", "Campaign"))
			deleteRange(ctx, b.there, parent.Key)
			last := createChild("Last")
			Expect(b.held(ctx, last.Key).Parent).To(BeNil())
			b.settled(ctx)
			Expect(find(ctx, b.there, parent.Key)).
				Error().To(MatchError(query.ErrNotFound))
		})
		It("Should send the older ranges when the start moves back", func(
			ctx SpecContext,
		) {
			older := createRange(ctx, b.here, ranger.Range{
				Name: "Older", TimeRange: seconds(10, 20),
			})
			oldest := createRange(ctx, b.here, ranger.Range{
				Name: "Oldest", TimeRange: seconds(1, 2),
			})
			sent := createRange(ctx, b.here, ranger.Range{
				Name: "Sent", TimeRange: seconds(40, 50),
			})
			stop := b.start(ctx, 30*telem.SecondTS)
			b.settled(ctx)
			deleteRange(ctx, b.there, sent.Key)
			stop()
			b.start(ctx, 5*telem.SecondTS)
			b.held(ctx, older.Key)
			b.settled(ctx)
			for _, key := range []ranger.Key{oldest.Key, sent.Key} {
				Expect(find(ctx, b.there, key)).
					Error().To(MatchError(query.ErrNotFound))
			}
		})
	})

	Describe("The progress", func() {
		var (
			r    ranger.Range
			stop func()
		)
		BeforeEach(func(ctx SpecContext) {
			r = createRange(ctx, b.here, ranger.Range{Name: "Hot fire"})
			stop = b.start(ctx, 0)
			b.settled(ctx)
			deleteRange(ctx, b.there, r.Key)
		})
		It("Should say whose it is and that nothing waits", func(ctx SpecContext) {
			Expect(b.progress(ctx)).To(SatisfyAll(
				HaveField("Name", "Copy to Lab"),
				HaveField("Message", "Progress of the ranges to Lab"),
				HaveField("Description", "The other Core has every range."),
				HaveField("Variant", status.VariantInfo),
			))
			Expect(b.memory(ctx)).To(SatisfyAll(
				HaveField("Task", b.task.Key),
				HaveField("Link", b.link),
			))
		})
		It("Should end with its task, and hold no change after", func(ctx SpecContext) {
			stop()
			b.deleteTask(ctx)
			b.forgotten(ctx)
			edit(ctx, b.here, r.Key, "name", "Changed")
			createRange(ctx, b.here, ranger.Range{Name: "After"})
			b.open(ctx)
			Expect(b.progress(ctx)).Error().To(MatchError(query.ErrNotFound))
		})
		It(
			"Should end at an open when its task went in a crash",
			func(ctx SpecContext) {
				stop()
				b.close()
				b.deleteTask(ctx)
				b.open(ctx)
				b.forgotten(ctx)
			},
		)
		It("Should make again what a Core lost that was rebuilt from a backup", func(
			ctx SpecContext,
		) {
			kept := createRange(ctx, b.here, ranger.Range{Name: "Kept"})
			b.settled(ctx)
			b.held(ctx, kept.Key)
			backup := b.there.Backup(ctx)
			lost := createRange(ctx, b.here, ranger.Range{Name: "Lost"})
			edit(ctx, b.here, kept.Key, "name", "Renamed")
			b.held(ctx, lost.Key)
			b.settled(ctx)
			b.proxy.Cut()
			b.there = testutil.ServeRebuilt(ctx, "Lab", backup)
			b.proxy.LeadTo(b.there)
			b.proxy.Restore()

			By("Sending nothing to it before the task starts again")
			late := createRange(ctx, b.here, ranger.Range{Name: "Late"})
			Eventually(b.changed).WithTimeout(arrival).Should(Receive())
			Expect(find(ctx, b.there, late.Key)).
				Error().To(MatchError(query.ErrNotFound))

			By("Making the ranges after")
			stop()
			b.start(ctx, 0)
			b.held(ctx, lost.Key)
			b.held(ctx, late.Key)
			b.settled(ctx)
			Expect(find(ctx, b.there, kept.Key)).To(HaveField("Name", "Renamed"))
			Expect(b.memory(ctx)).
				To(HaveField("Store", b.there.Core.StoreKey()))
		})
		It("Should change a parent from before the start on a rebuilt Core", func(
			ctx SpecContext,
		) {
			stop()
			parent := createRange(ctx, b.here, ranger.Range{
				Name: "Campaign", TimeRange: seconds(10, 20),
			})
			child := createRange(ctx, b.here, ranger.Range{
				Name: "First", TimeRange: seconds(40, 50), Parent: &parent.Key,
			})
			stop = b.start(ctx, 30*telem.SecondTS)
			b.held(ctx, child.Key)
			b.settled(ctx)
			backup := b.there.Backup(ctx)
			edit(ctx, b.here, parent.Key, "name", "Renamed")
			b.settled(ctx)
			stop()
			b.proxy.Cut()
			b.there = testutil.ServeRebuilt(ctx, "Lab", backup)
			b.proxy.LeadTo(b.there)
			b.proxy.Restore()
			b.start(ctx, 30*telem.SecondTS)
			Eventually(find).WithArguments(ctx, b.there, parent.Key).
				WithTimeout(arrival).
				Should(HaveField("Name", "Renamed"))
		})
		It("Should start again for another task, with what was deleted there", func(
			ctx SpecContext,
		) {
			stop()
			b.deleteTask(ctx)
			b.task = b.newTask(ctx, "Second copy")
			b.start(ctx, 0)
			b.held(ctx, r.Key)
			b.settled(ctx)
			Expect(b.memory(ctx)).To(HaveField("Task", b.task.Key))
		})
		It(
			"Should go on when a person deleted its status",
			func(ctx SpecContext) {
				stop()
				inTx(ctx, b.here, func(tx gorp.Tx) error {
					return b.here.Status.NewWriter(tx).
						Delete(ctx, statusKey(b.there.ClusterKey))
				})
				b.start(ctx, 0)
				next := createRange(ctx, b.here, ranger.Range{Name: "Next"})
				b.held(ctx, next.Key)
				b.settled(ctx)
				Expect(find(ctx, b.there, r.Key)).
					Error().To(MatchError(query.ErrNotFound))
				Eventually(b.progress).WithArguments(ctx).WithTimeout(arrival).
					Should(SatisfyAll(
						HaveField("Name", b.task.Name),
						HaveField("Message", ranges.Message("Lab")),
					))
			},
		)
		It("Should say why it cannot read its progress", func(ctx SpecContext) {
			Expect(b.registry.Unread()).To(Succeed())
			stop()
			b.close()
			testutil.Corrupt[uuid.UUID, *ranges.Memory](ctx, b.here.DB)
			b.open(ctx)
			Expect(b.registry.Unread()).To(MatchError(ContainSubstring(
				"all codecs failed to decode",
			)))
		})
		It("Should erase a progress that it cannot read", func(ctx SpecContext) {
			stop()
			b.close()
			testutil.Corrupt[uuid.UUID, *ranges.Memory](ctx, b.here.DB)
			b.open(ctx)
			Expect(
				b.registry.Cores(b.here.DB),
			).To(Equal([]uuid.UUID{b.there.ClusterKey}))
			inTx(ctx, b.here, func(tx gorp.Tx) error {
				return b.registry.Erase(ctx, tx, b.there.ClusterKey)
			})
			Expect(b.registry.Cores(b.here.DB)).To(BeEmpty())
			Expect(b.progress(ctx)).Error().To(MatchError(query.ErrNotFound))
		})
		It("Should end when its task copies to another Core", func(ctx SpecContext) {
			stop()
			b.startTo(ctx, remote.Identity{ClusterKey: uuid.New()}, 0)
			b.forgotten(ctx)
		})
		It("Should save many changes about once a second", func(ctx SpecContext) {
			b.proxy.Cut()
			var saves atomic.Int64
			key := statusKey(b.there.ClusterKey)
			DeferCleanup(b.here.DB.Observe().OnChange(
				func(_ context.Context, c gorp.Commit) {
					for _, ch := range c.Changes {
						if strings.Contains(ch.Record.Key, key) {
							saves.Add(1)
							return
						}
					}
				},
			))
			began := time.Now()
			made := make([]ranger.Key, 500)
			for i := range made {
				made[i] = createRange(ctx, b.here, ranger.Range{Name: "Many"}).Key
			}
			Eventually(b.memory).WithArguments(ctx).WithTimeout(arrival).
				Should(HaveField("Added", ConsistOf(made)))
			Expect(saves.Load()).To(SatisfyAll(
				BeNumerically(">", 0),
				BeNumerically("<=", 2+int64(time.Since(began)/time.Second)),
			))
		})
	})

	Describe("What the other Core refuses", func() {
		It("Should name the range, and send the others", func(ctx SpecContext) {
			// An older release stored it.
			bad := ranger.Range{
				Key:       uuid.New(),
				Name:      "No start",
				TimeRange: seconds(0, 20),
			}
			Expect(gorp.NewCreate[ranger.Key, *ranger.Range]().
				Entry(&bad).
				Exec(ctx, b.here.DB)).To(Succeed())
			child := createRange(ctx, b.here, ranger.Range{
				Name: "Child", Parent: &bad.Key,
			})
			good := createRange(ctx, b.here, ranger.Range{Name: "Good"})
			b.start(ctx, 0)
			b.held(ctx, good.Key)
			Expect(b.held(ctx, child.Key).Parent).To(BeNil())
			Eventually(b.progress).WithArguments(ctx).WithTimeout(arrival).
				Should(SatisfyAll(
					HaveField("Variant", status.VariantWarning),
					HaveField("Description", ContainSubstring(
						"The other Core refused No start: ",
					)),
				))
			Expect(b.memory(ctx)).
				To(HaveField("Added", Equal([]ranger.Key{bad.Key})))
			Expect(b.registry.Refused(b.there.ClusterKey)).To(Equal(1))
			Expect(b.registry.Refused(uuid.New())).To(BeZero())
			edit(ctx, b.here, bad.Key, "time_range", seconds(5, 20))
			b.held(ctx, bad.Key)
			b.settled(ctx)
			Expect(b.registry.Refused(b.there.ClusterKey)).To(BeZero())
			Expect(b.progress(ctx)).To(HaveField("Variant", status.VariantInfo))
		})
		It("Should forget a refused range that a person deletes here", func(
			ctx SpecContext,
		) {
			// An older release stored it.
			bad := ranger.Range{
				Key: uuid.New(), Name: "No start", TimeRange: seconds(0, 20),
			}
			Expect(gorp.NewCreate[ranger.Key, *ranger.Range]().
				Entry(&bad).
				Exec(ctx, b.here.DB)).To(Succeed())
			b.start(ctx, 0)
			Eventually(b.registry.Refused).WithArguments(b.there.ClusterKey).
				WithTimeout(arrival).
				Should(Equal(1))
			deleteRange(ctx, b.here, bad.Key)
			Eventually(b.registry.Refused).WithArguments(b.there.ClusterKey).
				WithTimeout(arrival).
				Should(BeZero())
			b.settled(ctx)
			Expect(b.progress(ctx)).To(HaveField("Variant", status.VariantInfo))
		})
		It("Should name five refused ranges, and count the others", func(
			ctx SpecContext,
		) {
			// An older release stored them.
			for i := range 7 {
				Expect(gorp.NewCreate[ranger.Key, *ranger.Range]().
					Entry(&ranger.Range{
						Key: uuid.New(), Name: fmt.Sprintf("Bad %d", i),
						TimeRange: seconds(0, 20),
					}).
					Exec(ctx, b.here.DB)).To(Succeed())
			}
			b.start(ctx, 0)
			Eventually(b.progress).WithArguments(ctx).WithTimeout(arrival).
				Should(HaveField("Description", SatisfyAll(
					ContainSubstring("The other Core refused Bad 4: "),
					Not(ContainSubstring("Bad 5")),
					ContainSubstring("It also refused 2 ranges."),
				)))
		})
		It("Should send the other changes of a child whose parent is refused", func(
			ctx SpecContext,
		) {
			// An older release stored it.
			bad := ranger.Range{
				Key: uuid.New(), Name: "No start", TimeRange: seconds(0, 20),
			}
			Expect(gorp.NewCreate[ranger.Key, *ranger.Range]().
				Entry(&bad).
				Exec(ctx, b.here.DB)).To(Succeed())
			child := createRange(ctx, b.here, ranger.Range{
				Name: "Moved", Parent: &bad.Key,
			})
			createRange(ctx, b.there, ranger.Range{
				Key: child.Key, Name: "Child", Origin: &b.here.ClusterKey,
			})
			b.start(ctx, 0)
			Eventually(find).WithArguments(ctx, b.there, child.Key).
				WithTimeout(arrival).
				Should(SatisfyAll(
					HaveField("Name", "Moved"), HaveField("Parent", BeNil()),
				))
			Eventually(b.registry.Refused).WithArguments(b.there.ClusterKey).
				WithTimeout(arrival).
				Should(Equal(1))
		})
		It("Should send much metadata in parts, and name a range with too much", func(
			ctx SpecContext,
		) {
			big := make([]ranger.Range, 5)
			for i := range big {
				big[i] = createRange(ctx, b.here, ranger.Range{Name: "Big"})
				setPair(ctx, b.here, metadata.Pair{
					Range: big[i].Key, Key: "log", Value: strings.Repeat("a", 1<<20),
				})
			}
			huge := createRange(ctx, b.here, ranger.Range{Name: "Huge"})
			setPair(ctx, b.here, metadata.Pair{
				Range: huge.Key, Key: "log", Value: strings.Repeat("a", 5<<20),
			})
			b.start(ctx, 0)
			Eventually(b.progress).WithArguments(ctx).WithTimeout(arrival).
				Should(SatisfyAll(
					HaveField("Description", ContainSubstring(
						"The other Core refused Huge: it is larger than 4 MiB",
					)),
				))
			Expect(b.memory(ctx)).To(SatisfyAll(
				HaveField("Added", BeEmpty()),
				HaveField("Changed", Equal([]ranger.Key{huge.Key})),
			))
			for _, r := range big {
				Expect(pairsOf(ctx, b.there, r.Key)).
					To(HaveKeyWithValue("log", HaveLen(1<<20)))
			}
			By("Not making the range again once a person deleted it there")
			deleteRange(ctx, b.there, huge.Key)
			edit(ctx, b.here, huge.Key, "name", "Still huge")
			b.settled(ctx)
			Expect(find(ctx, b.there, huge.Key)).
				Error().To(MatchError(query.ErrNotFound))
		})
		It(
			"Should send nothing to another Core behind the link",
			func(ctx SpecContext) {
				r := createRange(ctx, b.here, ranger.Range{Name: "Hot fire"})
				b.startTo(ctx, remote.Identity{ClusterKey: uuid.New()}, 0)
				Eventually(b.changed).WithTimeout(arrival).Should(Receive())
				Expect(find(ctx, b.there, r.Key)).
					Error().To(MatchError(query.ErrNotFound))
			},
		)
	})
})

var _ = Describe("Config", func() {
	DescribeTable("Should refuse an Open without", func(
		ctx SpecContext,
		drop func(*ranges.Config),
		field string,
	) {
		b := &bench{here: testutil.Serve(ctx, "Engine")}
		cfg := b.config()
		drop(&cfg)
		Expect(ranges.Open(ctx, cfg)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation), MatchError(ContainSubstring(field)),
		))
	},
		Entry("a DB", func(c *ranges.Config) { c.DB = nil }, "db"),
		Entry("a Status", func(c *ranges.Config) { c.Status = nil }, "status"),
		Entry("a Task", func(c *ranges.Config) { c.Task = nil }, "task"),
		Entry("a Link", func(c *ranges.Config) { c.Link = nil }, "link"),
		Entry("a Range", func(c *ranges.Config) { c.Range = nil }, "range"),
		Entry("a Pair", func(c *ranges.Config) { c.Pair = nil }, "pair"),
		Entry("a Label", func(c *ranges.Config) { c.Label = nil }, "label"),
		Entry("a Color", func(c *ranges.Config) { c.Color = nil }, "color"),
		Entry("a ClusterKey", func(c *ranges.Config) {
			c.ClusterKey = uuid.Nil()
		}, "cluster_key"),
	)
})

var _ = Describe("Message", func() {
	It("Should name the other Core", func() {
		Expect(ranges.Message("Lab")).To(Equal("Progress of the ranges to Lab"))
	})
})
