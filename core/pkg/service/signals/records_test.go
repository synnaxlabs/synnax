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
	"encoding/binary"
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Records", func() {
	var sigs *signals.Provider
	BeforeEach(func() {
		sigs = MustSucceed(signals.New(signals.Config{
			DB:      db,
			Channel: channelSvc,
			Framer:  nodeFramer,
		}))
	})

	It("Should find the entry of each set and delete sample", func(ctx SpecContext) {
		setName, deleteName := nextName(), nextName()
		Expect(sigs.PublishTable(ctx, signals.TableConfig[uuid.UUID, *testUUIDEntry]{
			Changes:    uuidTable.Changes,
			Resource:   testResource[uuid.UUID],
			SetName:    setName,
			DeleteName: deleteName,
		})).To(Succeed())
		StartRun(sigs.Run)
		set, del := retrieveChannel(ctx, setName), retrieveChannel(ctx, deleteName)
		sets, deletes := openStreamer(ctx, set.Key()), openStreamer(ctx, del.Key())
		e := testUUIDEntry{Key: uuid.New(), Name: "record"}
		Expect(uuidTable.NewCreate().Entry(&e).Exec(ctx, db)).To(Succeed())
		Expect(uuidTable.NewDelete().
			Where(gorp.MatchKeys[uuid.UUID, *testUUIDEntry](e.Key)).
			Exec(ctx, db)).To(Succeed())
		records := sigs.Records()
		setSample := receiveSamples(sets)[0]
		Expect(records[set.Key()].Of(setSample)).To(Equal(testResource(e.Key)))
		deleteSample := receiveSamples(deletes)[0]
		Expect(records[del.Key()].Of(deleteSample)).To(Equal(testResource(e.Key)))
	})

	It("Should mark only the delete channel of a table as deleted", func(
		ctx SpecContext,
	) {
		setName, deleteName, actionName := nextName(), nextName(), nextName()
		Expect(sigs.PublishTable(ctx, signals.TableConfig[uuid.UUID, *testUUIDEntry]{
			Changes:    uuidTable.Changes,
			Resource:   testResource[uuid.UUID],
			SetName:    setName,
			DeleteName: deleteName,
		})).To(Succeed())
		Expect(sigs.PublishActions(ctx, signals.ActionConfig[uuid.UUID, action]{
			Name:     actionName,
			Actions:  actions.NewState[uuid.UUID, action](db),
			Resource: testResource[uuid.UUID],
		})).To(Succeed())
		records := sigs.Records()
		Expect(records[retrieveChannel(ctx, deleteName).Key()].Deleted).To(BeTrue())
		Expect(records[retrieveChannel(ctx, setName).Key()].Deleted).To(BeFalse())
		Expect(records[retrieveChannel(ctx, actionName).Key()].Deleted).To(BeFalse())
	})

	It("Should find the entry of a numeric key delete sample", func(ctx SpecContext) {
		deleteName := nextName()
		Expect(sigs.PublishTable(ctx, signals.TableConfig[uint32, *testNumericEntry]{
			Changes:     numTable.Changes,
			Resource:    testResource[uint32],
			DeleteName:  deleteName,
			SetDisabled: new(true),
		})).To(Succeed())
		recordOf := sigs.Records()[retrieveChannel(ctx, deleteName).Key()].Of
		Expect(recordOf(binary.LittleEndian.AppendUint32(nil, 42))).
			To(Equal(testResource(uint32(42))))
	})

	It("Should fail on a numeric key delete sample of the wrong length", func(
		ctx SpecContext,
	) {
		deleteName := nextName()
		Expect(sigs.PublishTable(ctx, signals.TableConfig[uint32, *testNumericEntry]{
			Changes:     numTable.Changes,
			Resource:    testResource[uint32],
			DeleteName:  deleteName,
			SetDisabled: new(true),
		})).To(Succeed())
		recordOf := sigs.Records()[retrieveChannel(ctx, deleteName).Key()].Of
		Expect(recordOf([]byte{42, 0})).Error().
			To(MatchError(ContainSubstring("delete sample has 2 bytes")))
	})

	It("Should find the entry of a string key delete sample", func(ctx SpecContext) {
		deleteName := nextName()
		Expect(sigs.PublishTable(ctx, signals.TableConfig[string, *testStringEntry]{
			Changes:     stringTable.Changes,
			Resource:    testResource[string],
			DeleteName:  deleteName,
			SetDisabled: new(true),
		})).To(Succeed())
		recordOf := sigs.Records()[retrieveChannel(ctx, deleteName).Key()].Of
		Expect(recordOf([]byte("entry-key"))).To(Equal(testResource("entry-key")))
	})

	It("Should read the key of a set sample with SetKey", func(ctx SpecContext) {
		setName, key := nextName(), uuid.New()
		Expect(sigs.PublishTable(ctx, signals.TableConfig[uuid.UUID, *testUUIDEntry]{
			Changes:    uuidTable.Changes,
			Resource:   testResource[uuid.UUID],
			SetKey:     func([]byte) (uuid.UUID, error) { return key, nil },
			SetName:    setName,
			DeleteName: nextName(),
		})).To(Succeed())
		recordOf := sigs.Records()[retrieveChannel(ctx, setName).Key()].Of
		Expect(recordOf([]byte(`"custom"`))).To(Equal(testResource(key)))
	})

	Describe("Set samples", func() {
		var setName string
		BeforeEach(func(ctx SpecContext) {
			setName = nextName()
			Expect(sigs.PublishTable(
				ctx,
				signals.TableConfig[uuid.UUID, *testUUIDEntry]{
					Changes:    uuidTable.Changes,
					Resource:   testResource[uuid.UUID],
					SetName:    setName,
					DeleteName: nextName(),
				},
			)).To(Succeed())
		})

		It("Should fail on a sample with no key", func(ctx SpecContext) {
			recordOf := sigs.Records()[retrieveChannel(ctx, setName).Key()].Of
			Expect(recordOf([]byte(`{"name":"keyless"}`))).Error().
				To(MatchError(ContainSubstring("sample has no key")))
		})

		It("Should fail on a sample that is not JSON", func(ctx SpecContext) {
			recordOf := sigs.Records()[retrieveChannel(ctx, setName).Key()].Of
			Expect(recordOf([]byte("not json"))).Error().
				To(MatchError(ContainSubstring("invalid character")))
		})
	})

	It("Should find the entry that an action batch edits", func(ctx SpecContext) {
		name := nextName()
		Expect(sigs.PublishActions(ctx, signals.ActionConfig[uuid.UUID, action]{
			Name:     name,
			Actions:  actions.NewState[uuid.UUID, action](db),
			Resource: testResource[uuid.UUID],
		})).To(Succeed())
		key := uuid.New()
		sample := MustSucceed(json.Marshal(scoped{
			Key:     key,
			Actions: []action{{Type: "rename", Payload: "next"}},
		}))
		recordOf := sigs.Records()[retrieveChannel(ctx, name).Key()].Of
		Expect(recordOf(sample)).To(Equal(testResource(key)))
	})

	It("Should publish the channels of a table", func(ctx SpecContext) {
		setName, deleteName := nextName(), nextName()
		Expect(sigs.PublishTable(ctx, signals.TableConfig[uuid.UUID, *testUUIDEntry]{
			Changes:    uuidTable.Changes,
			Resource:   testResource[uuid.UUID],
			SetName:    setName,
			DeleteName: deleteName,
		})).To(Succeed())
		Expect(sigs.Publishes(retrieveChannel(ctx, setName).Key())).To(BeTrue())
		Expect(sigs.Publishes(retrieveChannel(ctx, deleteName).Key())).To(BeTrue())
	})

	It("Should publish the channel of a JSON publisher", func(ctx SpecContext) {
		name := nextName()
		MustOpen(sigs.PublishJSON(ctx, signals.JSONPublisherConfig[string]{
			Observable: observe.New[string](),
			SetName:    name,
		}))
		Expect(sigs.Publishes(retrieveChannel(ctx, name).Key())).To(BeTrue())
	})

	It("Should publish both channels of an observable after its pipeline closes", func(
		ctx SpecContext,
	) {
		setName, deleteName := nextName(), nextName()
		closer := MustSucceed(sigs.PublishFromObservable(
			ctx,
			signals.ObservablePublisherConfig{
				Observable: observe.New[[]signals.Change](),
				SetChannel: channel.Channel{Handle: setName, DataType: telem.JSONT},
				DeleteChannel: channel.Channel{
					Handle:   deleteName,
					DataType: telem.UUIDT,
				},
			},
		))
		Expect(closer.Close()).To(Succeed())
		Expect(sigs.Publishes(retrieveChannel(ctx, setName).Key())).To(BeTrue())
		Expect(sigs.Publishes(retrieveChannel(ctx, deleteName).Key())).To(BeTrue())
	})

	It("Should not publish a channel that it did not create", func(ctx SpecContext) {
		ch := channel.Channel{Handle: nextName(), DataType: telem.JSONT, Virtual: true}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		Expect(sigs.Publishes(ch.Key())).To(BeFalse())
	})

	It("Should hold no channel of a JSON publisher", func(ctx SpecContext) {
		MustOpen(sigs.PublishJSON(ctx, signals.JSONPublisherConfig[string]{
			Observable: observe.New[string](),
			SetName:    nextName(),
		}))
		Expect(sigs.Records()).To(BeEmpty())
	})
})

var _ = Describe("UnmarshalEntryKey", func() {
	It("Should return the key of the entry that a JSON sample holds", func() {
		e := testStringEntry{Key: "entry", Value: 3}
		sample := MustSucceed(json.Marshal(e))
		Expect(signals.UnmarshalEntryKey[string, *testStringEntry](sample)).
			To(Equal("entry"))
	})

	It("Should fail on a sample that is not JSON", func() {
		Expect(signals.UnmarshalEntryKey[string, *testStringEntry]([]byte("{"))).
			Error().To(MatchError(ContainSubstring("unexpected EOF")))
	})

	It("Should return a validation error for a null sample", func() {
		Expect(signals.UnmarshalEntryKey[string, *testStringEntry]([]byte("null"))).
			Error().To(MatchError(validate.ErrValidation))
	})
})
