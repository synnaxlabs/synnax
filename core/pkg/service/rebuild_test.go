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
	"reflect"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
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

	// stores returns the config stores of each service of l, by task type.
	stores := func(l *service.Layer) map[string]config.Store {
		GinkgoHelper()
		found := make(map[string]config.Store)
		for _, field := range reflect.ValueOf(l).Elem().Fields() {
			if !field.CanInterface() {
				continue
			}
			svc, ok := field.Interface().(interface{ Stores() []config.Store })
			if !ok {
				continue
			}
			for _, s := range svc.Stores() {
				found[s.Type()] = s
			}
		}
		Expect(found).To(HaveKey("ni_analog_read"))
		return found
	}

	// create stores a task named after the type of store, as a Core with older rules
	// could, and returns its key. The config holds only an auto start.
	create := func(ctx context.Context, store config.Store) task.Key {
		GinkgoHelper()
		key := uuid.New()
		Expect(gorp.WrapWriter[task.Key, *task.Task](node.DB).Set(ctx, &task.Task{
			Key:  key,
			Name: store.Type(),
			Type: store.Type(),
		})).To(Succeed())
		// The type of the record is only in the type of the store. No list by hand can
		// then miss a new kind of task.
		cfg := MustBeOK(reflect.TypeOf(store).Elem().FieldByName("cfg"))
		setKey := MustBeOK(cfg.Type.FieldByName("SetEntryKey"))
		record := reflect.New(setKey.Type.In(0).Elem())
		record.Elem().FieldByName("Key").Set(reflect.ValueOf(key))
		if start := record.Elem().FieldByName("AutoStart"); start.IsValid() {
			start.SetBool(true)
		}
		name := record.Type().Elem().Name()
		if custom, ok := record.Interface().(types.CustomTypeName); ok {
			name = custom.CustomTypeName()
		}
		Expect(node.DB.Set(
			ctx,
			append([]byte("gorp."+name), key[:]...),
			MustSucceed(node.DB.Encode(record.Interface())),
		)).To(Succeed())
		return key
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
		Expect(err).To(Succeed())
		Expect(closer.Close()).To(Succeed())
		return true
	}

	It("Should turn off the auto start of each kind of task", func(ctx SpecContext) {
		keys := make(map[string]task.Key)
		var starts []string
		inLayer(ctx, func(l *service.Layer) {
			for taskType, store := range stores(l) {
				key := create(ctx, store)
				keys[taskType] = key
				if MustSucceed(store.Read(ctx, node.DB, key))["auto_start"] == true {
					starts = append(starts, taskType)
				}
			}
			// The rules of today refuse a config with no more than an auto start.
			store := stores(l)["ni_analog_read"]
			Expect(store.Prepare(
				ctx,
				node.DB,
				uuid.New(),
				"ni_analog_read",
				msgpack.EncodedJSON{"auto_start": true},
			)).Error().To(MatchError(validate.ErrValidation))
		})
		slices.Sort(starts)
		Expect(starts).To(ContainElements("arc", "modbus_read", "ni_analog_read"))
		Expect(node.DB.Set(ctx, rebuiltKey, []byte{})).To(Succeed())

		inLayer(ctx, func(l *service.Layer) {
			for taskType, store := range stores(l) {
				Expect(store.Read(ctx, node.DB, keys[taskType])).
					ToNot(HaveKeyWithValue("auto_start", true), taskType)
				var t task.Task
				Expect(l.Task.NewRetrieve().
					Where(task.MatchKeys(keys[taskType])).
					Entry(&t).
					Exec(ctx, node.DB)).To(Succeed())
				Expect(t.ConfigHash).To(
					Equal(MustSucceed(store.Hash(ctx, node.DB, t.Key))),
					taskType,
				)
			}
			found := reports(ctx, l)
			Expect(found).To(HaveLen(1))
			Expect(found[0].Variant).To(Equal(status.VariantWarning))
			Expect(found[0].Description).
				To(ContainSubstring(strings.Join(starts, ", ")))
		})
		Expect(marked()).To(BeFalse())
	})

	It("Should keep one status when a rebuilt Core is rebuilt again", func(
		ctx SpecContext,
	) {
		inLayer(ctx, func(l *service.Layer) {
			create(ctx, stores(l)["modbus_read"])
		})
		Expect(node.DB.Set(ctx, rebuiltKey, []byte{})).To(Succeed())
		inLayer(ctx, func(l *service.Layer) {
			Expect(reports(ctx, l)).To(ConsistOf(
				HaveField("Description", ContainSubstring("modbus_read")),
			))
			create(ctx, stores(l)["ni_analog_read"])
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
		inLayer(ctx, func(l *service.Layer) {
			key = create(ctx, stores(l)["modbus_read"])
		})
		Expect(node.DB.Set(ctx, rebuiltKey, []byte{})).To(Succeed())
		for range 2 {
			inLayer(ctx, func(l *service.Layer) {
				Expect(stores(l)["modbus_read"].Read(ctx, node.DB, key)).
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
		inLayer(ctx, func(l *service.Layer) {
			key = create(ctx, stores(l)["modbus_read"])
		})
		inLayer(ctx, func(l *service.Layer) {
			Expect(stores(l)["modbus_read"].Read(ctx, node.DB, key)).
				To(HaveKeyWithValue("auto_start", true))
			Expect(reports(ctx, l)).To(BeEmpty())
		})
	})

	It("Should change nothing when the transaction does not commit", func(
		ctx SpecContext,
	) {
		stopped := errors.New("stopped")
		inLayer(ctx, func(l *service.Layer) {
			key := create(ctx, stores(l)["modbus_read"])
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				Expect(l.Task.DisableAutoStarts(ctx, tx)).To(Succeed())
				Expect(stores(l)["modbus_read"].Read(ctx, tx, key)).
					To(HaveKeyWithValue("auto_start", false))
				return stopped
			})).To(MatchError(stopped))
			Expect(stores(l)["modbus_read"].Read(ctx, node.DB, key)).
				To(HaveKeyWithValue("auto_start", true))
			Expect(reports(ctx, l)).To(BeEmpty())
		})
	})
})
