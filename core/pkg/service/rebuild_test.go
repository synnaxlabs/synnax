// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("First start of a rebuilt Core", func() {
	const message = "Auto start is off after the restore"
	var (
		node       testutil.Node
		rebuiltKey = []byte("core.rebuilt")
	)
	BeforeEach(func(ctx SpecContext) { node = testutil.NewNode(ctx) })

	// inLayer opens the services on node, runs f, and closes them.
	inLayer := func(ctx context.Context, f func(l *service.Layer)) {
		GinkgoHelper()
		l := MustSucceed(svclayer.Open(ctx, node))
		defer func() { Expect(l.Close(ctx)).To(Succeed()) }()
		f(l)
	}

	// create creates a task of type typ, with typ as its name.
	create := func(
		ctx context.Context,
		l *service.Layer,
		typ string,
		cfg msgpack.EncodedJSON,
	) task.Task {
		GinkgoHelper()
		t := task.Task{Name: typ, Type: typ, Config: cfg}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		return t
	}

	createModbusRead := func(ctx context.Context, l *service.Layer) task.Task {
		GinkgoHelper()
		return create(ctx, l, "modbus_read", msgpack.EncodedJSON{"auto_start": true})
	}

	retrieve := func(
		ctx context.Context,
		snap gorp.Snapshot,
		l *service.Layer,
		key task.Key,
	) (t task.Task) {
		GinkgoHelper()
		Expect(l.Task.NewRetrieve().
			Where(task.MatchKeys(key)).
			Entry(&t).
			Exec(ctx, snap)).To(Succeed())
		return t
	}

	reports := func(ctx context.Context, l *service.Layer) []status.Status[any] {
		GinkgoHelper()
		var all []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().Entries(&all).Exec(ctx, node.DB)).
			To(Succeed())
		return slices.DeleteFunc(all, func(s status.Status[any]) bool {
			return s.Message != message
		})
	}

	marked := func() bool {
		GinkgoHelper()
		_, closer, err := node.DB.Get(rebuiltKey)
		if errors.Is(err, query.ErrNotFound) {
			return false
		}
		Expect(err).ToNot(HaveOccurred())
		Expect(closer.Close()).To(Succeed())
		return true
	}

	It("Should turn off the auto start of tasks of several types", func(
		ctx SpecContext,
	) {
		var starts []task.Task
		var scan task.Task
		inLayer(ctx, func(l *service.Layer) {
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name:   "automation",
				Source: arc.Source{Variant: arc.TextSource{}},
			}}}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Arc.NewWriter(tx).Create(ctx, &a)
			})).To(Succeed())
			starts = []task.Task{
				create(ctx, l, "arc", msgpack.EncodedJSON{
					"arc_key":    a.Base().Key.String(),
					"auto_start": true,
				}),
				createModbusRead(ctx, l),
				create(ctx, l, "ni_analog_read", msgpack.EncodedJSON{
					"auto_start": true,
				}),
			}
			scan = create(ctx, l, "modbus_scan", msgpack.EncodedJSON{"rate": 1})
		})
		Expect(node.DB.Set(ctx, rebuiltKey, []byte{})).To(Succeed())

		hashes := make(map[task.Key]string)
		inLayer(ctx, func(l *service.Layer) {
			for _, created := range starts {
				t := retrieve(ctx, node.DB, l, created.Key)
				Expect(t.Config).To(HaveKeyWithValue("auto_start", false), t.Type)
				Expect(t.ConfigHash).ToNot(Equal(created.ConfigHash), t.Type)
				hashes[t.Key] = t.ConfigHash
			}
			t := retrieve(ctx, node.DB, l, scan.Key)
			Expect(t.Config).To(Equal(scan.Config))
			Expect(t.ConfigHash).To(Equal(scan.ConfigHash))
			Expect(reports(ctx, l)).To(ConsistOf(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Description", ContainSubstring(
					"a person: arc, modbus_read, ni_analog_read.",
				)),
			)))
		})
		Expect(marked()).To(BeFalse())

		By("Keeping the hashes at the next start, which syncs them with the configs")
		inLayer(ctx, func(l *service.Layer) {
			for key, hash := range hashes {
				Expect(retrieve(ctx, node.DB, l, key).ConfigHash).To(Equal(hash))
			}
		})
	})

	It("Should keep one status when a rebuilt Core is rebuilt again", func(
		ctx SpecContext,
	) {
		inLayer(ctx, func(l *service.Layer) { createModbusRead(ctx, l) })
		Expect(node.DB.Set(ctx, rebuiltKey, []byte{})).To(Succeed())
		inLayer(ctx, func(l *service.Layer) {
			Expect(reports(ctx, l)).To(ConsistOf(
				HaveField("Description", ContainSubstring("a person: modbus_read.")),
			))
			create(ctx, l, "ni_analog_read", msgpack.EncodedJSON{"auto_start": true})
		})
		Expect(node.DB.Set(ctx, rebuiltKey, []byte{})).To(Succeed())
		inLayer(ctx, func(l *service.Layer) {
			Expect(reports(ctx, l)).To(ConsistOf(
				HaveField("Description", ContainSubstring("a person: ni_analog_read.")),
			))
		})
	})

	It("Should keep the tasks off after a first start that ended early", func(
		ctx SpecContext,
	) {
		var key task.Key
		inLayer(ctx, func(l *service.Layer) { key = createModbusRead(ctx, l).Key })
		Expect(node.DB.Set(ctx, rebuiltKey, []byte{})).To(Succeed())
		for range 2 {
			inLayer(ctx, func(l *service.Layer) {
				Expect(retrieve(ctx, node.DB, l, key).Config).
					To(HaveKeyWithValue("auto_start", false))
				Expect(reports(ctx, l)).To(HaveLen(1))
			})
		}
	})

	It("Should leave the auto start that a person turns on again", func(
		ctx SpecContext,
	) {
		inLayer(ctx, func(*service.Layer) {})
		Expect(node.DB.Set(ctx, rebuiltKey, []byte{})).To(Succeed())
		inLayer(ctx, func(l *service.Layer) { Expect(reports(ctx, l)).To(BeEmpty()) })
		Expect(marked()).To(BeFalse())
		var key task.Key
		inLayer(ctx, func(l *service.Layer) { key = createModbusRead(ctx, l).Key })
		inLayer(ctx, func(l *service.Layer) {
			Expect(retrieve(ctx, node.DB, l, key).Config).
				To(HaveKeyWithValue("auto_start", true))
			Expect(reports(ctx, l)).To(BeEmpty())
		})
	})

	It("Should change nothing when the transaction does not commit", func(
		ctx SpecContext,
	) {
		stopped := errors.New("stopped")
		inLayer(ctx, func(l *service.Layer) {
			created := createModbusRead(ctx, l)
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				Expect(l.Task.DisableAutoStarts(ctx, tx)).To(Succeed())
				Expect(retrieve(ctx, tx, l, created.Key).Config).
					To(HaveKeyWithValue("auto_start", false))
				return stopped
			})).To(MatchError(stopped))
			t := retrieve(ctx, node.DB, l, created.Key)
			Expect(t.Config).To(HaveKeyWithValue("auto_start", true))
			Expect(t.ConfigHash).To(Equal(created.ConfigHash))
			Expect(reports(ctx, l)).To(BeEmpty())
		})
	})
})
