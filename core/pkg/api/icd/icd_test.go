// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd_test

import (
	"bytes"
	"context"
	"os"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apiicd "github.com/synnaxlabs/synnax/pkg/api/icd"
	"github.com/synnaxlabs/synnax/pkg/api/idempotency"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// displayLimit is the most bytes of a document that a sample shows.
const displayLimit = 16 << 10

var icdType = resource.ID{Type: resource.TypeICD}

var _ = Describe("ICD", func() {
	Describe("Create", func() {
		Describe("With an idempotency key", func() {
			var (
				u   user.User
				key string
			)
			BeforeEach(func(ctx SpecContext) {
				u = createUser(ctx)
				grantOn(ctx, u.ResourceID(), access.ActionCreate, icdType)
				grantOn(ctx, u.ResourceID(), access.ActionRetrieve, icdType)
				key = uuid.New().String()
			})
			send := func(ctx context.Context, name string) (apiicd.CreateResponse, error) {
				return create(KeyedCtx(AuthedCtx(ctx, u), key), apiicd.CreateRequest{
					ICDs: []icd.ICD{{Name: name}},
				})
			}

			It("Should return the same ICD for a retry", func(ctx SpecContext) {
				first := MustSucceed(send(ctx, key))
				second := MustSucceed(send(ctx, key))
				Expect(second.ICDs).To(HaveLen(1))
				Expect(second.ICDs[0].Key).To(Equal(first.ICDs[0].Key))
			})

			It("Should send no broadcast for a retry", func(ctx SpecContext) {
				MustSucceed(send(ctx, key))
				rec := &Recorder[icd.Key, icd.Action]{}
				DeferCleanup(svc.ICD.OnAction(rec.Record))
				MustSucceed(send(ctx, key))
				Expect(rec.Snapshot()).To(BeEmpty())
			})

			It("Should return a not found error for a deleted ICD", func(
				ctx SpecContext,
			) {
				first := MustSucceed(send(ctx, key))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.ICD.NewWriter(tx).Delete(ctx, first.ICDs[0].Key)
				})).To(Succeed())
				Expect(send(ctx, key)).Error().To(MatchError(query.ErrNotFound))
			})

			It("Should deny a retry without retrieve on the ICD", func(
				ctx SpecContext,
			) {
				u = createUser(ctx)
				grantOn(ctx, u.ResourceID(), access.ActionCreate, icdType)
				first := MustSucceed(send(ctx, key))
				Expect(send(ctx, key)).Error().To(
					Denied(u, access.ActionRetrieve, icd.ResourceID(first.ICDs[0].Key)),
				)
			})

			It("Should return a mismatch for another request", func(ctx SpecContext) {
				MustSucceed(send(ctx, key))
				Expect(
					send(ctx, "other"),
				).Error().
					To(MatchError(idempotency.ErrMismatch))
			})
		})

		It("Should create an ICD when create is granted", func(ctx SpecContext) {
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionCreate, icdType)
			res := MustSucceed(create(
				AuthedCtx(ctx, u),
				apiicd.CreateRequest{ICDs: []icd.ICD{{Name: uuid.New().String()}}},
			))
			Expect(res.ICDs).To(HaveLen(1))
			Expect(res.ICDs[0].Key).ToNot(BeZero())
		})

		It("Should stamp the dispatch key onto the create broadcast", func(
			ctx SpecContext,
		) {
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionCreate, icdType)
			rec := &Recorder[icd.Key, icd.Action]{}
			DeferCleanup(svc.ICD.OnAction(rec.Record))
			MustSucceed(create(
				AuthedCtx(ctx, u),
				apiicd.CreateRequest{
					ICDs:        []icd.ICD{{Name: uuid.New().String()}},
					DispatchKey: "dk-create",
				},
			))
			frames := rec.Snapshot()
			Expect(frames).To(HaveLen(1))
			Expect(frames[0].DispatchKey).To(Equal("dk-create"))
		})

		It("Should reject a create that is not granted", func(ctx SpecContext) {
			Expect(create(
				AuthedCtx(ctx, createUser(ctx)),
				apiicd.CreateRequest{ICDs: []icd.ICD{{Name: uuid.New().String()}}},
			)).Error().To(MatchError(access.ErrDenied))
		})
	})

	Describe("Retrieve", func() {
		It("Should order by name and resume past a cursor", func(ctx SpecContext) {
			b := createICD(ctx, "b")
			a := createICD(ctx, "a")
			u := createUser(ctx)
			grantOn(
				ctx,
				u.ResourceID(),
				access.ActionRetrieve,
				b.ResourceID(),
				a.ResourceID(),
			)
			byName := func(descending bool, after *apiicd.Cursor) []icd.Key {
				GinkgoHelper()
				res := MustSucceed(retrieve(
					AuthedCtx(ctx, u),
					apiicd.RetrieveRequest{
						Where: &icd.Where{
							Key: &filter.Set[icd.Key]{In: []icd.Key{a.Key, b.Key}},
						},
						After: after,
						Order: &apiicd.Order{
							Field:      apiicd.OrderFieldName,
							Descending: descending,
						},
					},
				))
				return lo.Map(res.ICDs, func(e icd.ICD, _ int) icd.Key { return e.Key })
			}
			Expect(byName(false, nil)).To(Equal([]icd.Key{a.Key, b.Key}))
			Expect(byName(true, nil)).To(Equal([]icd.Key{b.Key, a.Key}))
			pastA := &apiicd.Cursor{Key: a.Key, Name: &a.Name}
			Expect(byName(false, pastA)).To(Equal([]icd.Key{b.Key}))
			pastB := &apiicd.Cursor{Key: b.Key, Name: &b.Name}
			Expect(byName(true, pastB)).To(Equal([]icd.Key{a.Key}))
		})

		DescribeTable("Should reject an ordered request",
			func(ctx SpecContext, req apiicd.RetrieveRequest, message string) {
				u := createUser(ctx)
				Expect(retrieve(AuthedCtx(ctx, u), req)).Error().To(SatisfyAll(
					BeAssignableToTypeOf(validate.PathError{}),
					MatchError(message),
				))
			},
			Entry(
				"that resumes an order by name without a name",
				apiicd.RetrieveRequest{
					Order: &apiicd.Order{Field: apiicd.OrderFieldName},
					After: &apiicd.Cursor{Key: uuid.New()},
				},
				"after.name: is required to resume an order by name: validation error",
			),
			Entry(
				"that sorts a search",
				apiicd.RetrieveRequest{
					SearchTerm: "a",
					Order:      &apiicd.Order{Field: apiicd.OrderFieldName},
				},
				"order: a search sorts by relevance: validation error",
			),
		)

		It("Should retrieve ICDs by key when retrieve is granted", func(
			ctx SpecContext,
		) {
			ic := createICD(ctx, "Engine")
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionRetrieve, ic.ResourceID())
			res := MustSucceed(retrieve(
				AuthedCtx(ctx, u),
				apiicd.RetrieveRequest{
					Where: &icd.Where{Key: &filter.Set[icd.Key]{In: []icd.Key{ic.Key}}},
				},
			))
			Expect(res.ICDs).To(HaveExactElements(HaveField("Name", "Engine")))
		})

		It("Should leave out the ICDs that the subject cannot retrieve", func(
			ctx SpecContext,
		) {
			shown := createICD(ctx, "Shown")
			createICD(ctx, "Unshown")
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionRetrieve, shown.ResourceID())
			res := MustSucceed(retrieve(AuthedCtx(ctx, u), apiicd.RetrieveRequest{}))
			Expect(res.ICDs).To(HaveExactElements(HaveField("Key", shown.Key)))
		})

		It("Should reject a retrieve that is not granted", func(ctx SpecContext) {
			ic := createICD(ctx, uuid.New().String())
			Expect(retrieve(
				AuthedCtx(ctx, createUser(ctx)),
				apiicd.RetrieveRequest{
					Where: &icd.Where{Key: &filter.Set[icd.Key]{In: []icd.Key{ic.Key}}},
				},
			)).Error().To(MatchError(access.ErrDenied))
		})

		Describe("Uses", func() {
			var (
				u            user.User
				ic           icd.ICD
				saved, draft task.Task
			)
			createUsing := func(ctx SpecContext, r *rack.Key) task.Task {
				GinkgoHelper()
				t := task.Task{
					Type: kafka.WriteTaskType,
					Rack: r,
					Name: uuid.New().String(),
					Config: msgpack.EncodedJSON{"targets": []any{
						map[string]any{
							"key":   "plant",
							"topic": "plant",
							"icd":   ic.Key.String(),
							"message": map[string]any{
								"message": ic.Messages[0].Key.String(),
							},
						},
					}},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Task.NewWriter(tx).Create(ctx, &t)
				})).To(Succeed())
				return t
			}
			withUses := func(include bool) apiicd.RetrieveRequest {
				return apiicd.RetrieveRequest{
					Where: &icd.Where{
						Key: &filter.Set[icd.Key]{In: []icd.Key{ic.Key}},
					},
					IncludeUses: include,
				}
			}
			BeforeEach(func(ctx SpecContext) {
				ic = icd.ICD{Name: uuid.New().String(), Messages: []icd.Message{{
					Key:     uuid.New(),
					Name:    "Setpoint",
					Payload: icd.Payload{Variant: icd.JSONPayload{}},
				}}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.ICD.NewWriter(tx).Create(ctx, &ic)
				})).To(Succeed())
				saved = createUsing(ctx, new(svc.Rack.EmbeddedKey))
				draft = createUsing(ctx, nil)
				u = createUser(ctx)
				grantOn(ctx, u.ResourceID(), access.ActionRetrieve, ic.ResourceID())
			})

			It("Should fill the uses with the tasks and drafts that use the ICD", func(
				ctx SpecContext,
			) {
				grantOn(
					ctx,
					u.ResourceID(),
					access.ActionRetrieve,
					task.ResourceID(saved.Key),
					task.ResourceID(draft.Key),
				)
				res := MustSucceed(retrieve(AuthedCtx(ctx, u), withUses(true)))
				Expect(res.ICDs).To(HaveLen(1))
				Expect(res.ICDs[0].Uses).To(ConsistOf(
					task.ResourceID(saved.Key),
					task.ResourceID(draft.Key),
				))
			})

			It("Should leave out the tasks that the caller cannot read", func(
				ctx SpecContext,
			) {
				grantOn(
					ctx,
					u.ResourceID(),
					access.ActionRetrieve,
					task.ResourceID(saved.Key),
				)
				res := MustSucceed(retrieve(AuthedCtx(ctx, u), withUses(true)))
				Expect(res.ICDs).To(HaveLen(1))
				Expect(res.ICDs[0].Uses).
					To(Equal([]resource.ID{task.ResourceID(saved.Key)}))
			})

			It("Should give empty uses when the caller can read no task", func(
				ctx SpecContext,
			) {
				res := MustSucceed(retrieve(AuthedCtx(ctx, u), withUses(true)))
				Expect(res.ICDs).To(HaveLen(1))
				Expect(res.ICDs[0].Uses).To(Equal([]resource.ID{}))
			})

			It("Should leave uses nil when the request does not ask for them", func(
				ctx SpecContext,
			) {
				grantOn(
					ctx,
					u.ResourceID(),
					access.ActionRetrieve,
					task.ResourceID(saved.Key),
				)
				res := MustSucceed(retrieve(AuthedCtx(ctx, u), withUses(false)))
				Expect(res.ICDs).To(HaveLen(1))
				Expect(res.ICDs[0].Uses).To(BeNil())
			})
		})
	})

	Describe("Check", func() {
		It("Should return every problem in an ICD", func(ctx SpecContext) {
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionRetrieve, icdType)
			res := MustSucceed(check(
				AuthedCtx(ctx, u),
				apiicd.CheckRequest{ICD: icd.ICD{}},
			))
			Expect(res.Problems).To(Equal([]errors.Payload{{
				Type: "sy.validation.path",
				Data: `{"error":{"type":"sy.validation","data":"name is required"},` +
					`"path":["name"]}`,
			}}))
		})

		It("Should return no problems for a valid ICD", func(ctx SpecContext) {
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionRetrieve, icdType)
			res := MustSucceed(check(
				AuthedCtx(ctx, u),
				apiicd.CheckRequest{ICD: icd.ICD{Name: "Bus"}},
			))
			Expect(res.Problems).To(BeEmpty())
		})

		It("Should check an ICD that the subject can retrieve", func(ctx SpecContext) {
			ic := createICD(ctx, "Bus")
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionRetrieve, ic.ResourceID())
			ic.Name = ""
			res := MustSucceed(check(AuthedCtx(ctx, u), apiicd.CheckRequest{ICD: ic}))
			Expect(res.Problems).To(HaveLen(1))
			Expect(errors.NewCodec(validate.ErrorProvider()).Decode(res.Problems[0])).
				To(MatchError("name: name is required"))
		})

		Describe("Entry values", func() {
			var halved icd.ICD
			BeforeEach(func(ctx SpecContext) {
				valve := []enumeration.Enumeration{
					{
						Name: uuid.New().String(),
						Entries: []enumeration.Entry{
							{Key: "half", Value: 0.5, Name: "Half"},
						},
					},
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.Enumeration.NewWriter(tx).CreateMany(ctx, valve)
				})).To(Succeed())
				halved = icd.ICD{Name: uuid.New().String(), Messages: []icd.Message{{
					Name: "Status",
					Payload: icd.Payload{Variant: icd.JSONPayload{
						Fields: []icd.JSONField{{Variant: icd.IntegerJSONField{
							Name: "v", Scale: 1, Pointer: "/v", States: &icd.States{
								Enumeration: valve[0].Key,
								Words:       []icd.Word{{Text: "MID", Entry: "half"}},
							},
						}}},
					}},
				}}}
			})

			It("Should check the entry values of a field against its enumeration",
				func(ctx SpecContext) {
					u := createUser(ctx)
					grantOn(ctx, u.ResourceID(), access.ActionRetrieve, icdType)
					grantOn(
						ctx,
						u.ResourceID(),
						access.ActionRetrieve,
						resource.ID{Type: resource.TypeEnumeration},
					)
					res := MustSucceed(check(
						AuthedCtx(ctx, u),
						apiicd.CheckRequest{ICD: halved},
					))
					Expect(res.Problems).To(HaveLen(1))
					Expect(errors.NewCodec(validate.ErrorProvider()).
						Decode(res.Problems[0])).To(MatchError(
						"messages.0.payload.fields.0.states.words.0.entry: entry " +
							`"Half" value 0.5 is not a whole number`,
					))
				},
			)

			It("Should leave out an enumeration that the subject cannot retrieve",
				func(ctx SpecContext) {
					u := createUser(ctx)
					grantOn(ctx, u.ResourceID(), access.ActionRetrieve, icdType)
					res := MustSucceed(check(
						AuthedCtx(ctx, u),
						apiicd.CheckRequest{ICD: halved},
					))
					Expect(res.Problems).To(BeEmpty())
				},
			)
		})

		It("Should reject a check of an ICD it cannot retrieve", func(ctx SpecContext) {
			granted := createICD(ctx, "Granted")
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionRetrieve, granted.ResourceID())
			Expect(check(
				AuthedCtx(ctx, u),
				apiicd.CheckRequest{ICD: createICD(ctx, uuid.New().String())},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should reject a check that is not granted", func(ctx SpecContext) {
			Expect(check(
				AuthedCtx(ctx, createUser(ctx)),
				apiicd.CheckRequest{ICD: icd.ICD{Name: "Bus"}},
			)).Error().To(MatchError(access.ErrDenied))
		})
	})

	Describe("Shapes", func() {
		It("Should return the shapes of the JSON documents", func(ctx SpecContext) {
			res := MustSucceed(shapes(ctx, apiicd.ShapesRequest{Documents: [][]byte{
				[]byte(`{"pressure":1.5}`),
				[]byte(`{"pressure":2.5}`),
			}}))
			Expect(res.Shapes).To(HaveLen(1))
			Expect(res.Shapes[0].Fields).To(HaveLen(1))
			Expect(res.Shapes[0].Fields[0].Pointer).To(Equal("/pressure"))
			Expect(res.Shapes[0].Fields[0].Type).To(Equal(payload.JSONTypeNumber))
		})

		It("Should give a shape only for the JSON documents", func(ctx SpecContext) {
			res := MustSucceed(shapes(ctx, apiicd.ShapesRequest{Documents: [][]byte{
				[]byte("ok"),
				[]byte(`{"v":1}`),
			}}))
			Expect(res.Samples).To(Equal([]apiicd.Sample{
				{Format: payload.FormatText, Payload: "ok"},
				{Format: payload.FormatJSON, Payload: `{"v":1}`},
			}))
			Expect(res.Shapes).To(HaveLen(1))
			Expect(res.Shapes[0].Fields[0].Pointer).To(Equal("/v"))
		})

		It("Should return nothing for no documents", func(ctx SpecContext) {
			res := MustSucceed(shapes(ctx, apiicd.ShapesRequest{}))
			Expect(res.Samples).To(BeEmpty())
			Expect(res.Shapes).To(BeEmpty())
		})

		DescribeTable(
			"Should show a document as a person reads it",
			func(ctx SpecContext, doc []byte, sample apiicd.Sample) {
				res := MustSucceed(shapes(
					ctx,
					apiicd.ShapesRequest{Documents: [][]byte{doc}},
				))
				Expect(res.Samples).To(Equal([]apiicd.Sample{sample}))
			},
			Entry(
				"JSON as text",
				[]byte(`{"v":1}`),
				apiicd.Sample{Format: payload.FormatJSON, Payload: `{"v":1}`},
			),
			Entry(
				"text",
				[]byte("ok"),
				apiicd.Sample{Format: payload.FormatText, Payload: "ok"},
			),
			Entry(
				"bytes that are not text as hex digits",
				[]byte{0xff, 0x01},
				apiicd.Sample{Format: payload.FormatBinary, Payload: "ff01"},
			),
			Entry(
				"the start of a document over the limit",
				bytes.Repeat([]byte("a"), displayLimit+1),
				apiicd.Sample{
					Format:    payload.FormatText,
					Payload:   strings.Repeat("a", displayLimit),
					Truncated: true,
				},
			),
		)
	})

	Describe("Dispatch", func() {
		rename := []icd.Action{icd.NewSetAction(icd.SetPayload{
			Path:  []string{"name"},
			Value: "New",
		})}

		It("Should apply the actions when update is granted", func(ctx SpecContext) {
			ic := createICD(ctx, "Old")
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionUpdate, ic.ResourceID())
			MustSucceed(dispatch(
				AuthedCtx(ctx, u),
				apiicd.DispatchRequest{Key: ic.Key, DispatchKey: "dk", Actions: rename},
			))
			Expect(retrieveICD(ctx, ic.Key).Name).To(Equal("New"))
		})

		It("Should reject a dispatch that is not granted", func(ctx SpecContext) {
			ic := createICD(ctx, "Fixed")
			Expect(dispatch(
				AuthedCtx(ctx, createUser(ctx)),
				apiicd.DispatchRequest{Key: ic.Key, DispatchKey: "dk", Actions: rename},
			)).Error().To(MatchError(access.ErrDenied))
			Expect(retrieveICD(ctx, ic.Key).Name).To(Equal("Fixed"))
		})

		It("Should return the dispatch error", func(ctx SpecContext) {
			u := createUser(ctx)
			key := uuid.New()
			grantOn(ctx, u.ResourceID(), access.ActionUpdate, icd.ResourceID(key))
			Expect(dispatch(
				AuthedCtx(ctx, u),
				apiicd.DispatchRequest{Key: key, DispatchKey: "dk", Actions: rename},
			)).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Import", func() {
		It("Should import a DBC file when update is granted", func(ctx SpecContext) {
			ic := createICD(ctx, uuid.New().String())
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionUpdate, ic.ResourceID())
			data := MustSucceed(os.ReadFile("../../service/icd/testdata/basic.dbc"))
			res := MustSucceed(importFile(
				AuthedCtx(ctx, u),
				apiicd.ImportRequest{
					Key:    ic.Key,
					Format: icd.ImportFormatDBC,
					Data:   data,
				},
			))
			Expect(res.ICD.Key).To(Equal(ic.Key))
			Expect(lo.Map(res.ICD.Messages, func(m icd.Message, _ int) string {
				return m.Name
			})).To(ConsistOf("Engine", "Battery", "Imu", "Position", "Bulk"))
		})

		It("Should stamp the dispatch key onto the create broadcast", func(
			ctx SpecContext,
		) {
			ic := createICD(ctx, "Echo")
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionUpdate, ic.ResourceID())
			rec := &Recorder[icd.Key, icd.Action]{}
			DeferCleanup(svc.ICD.OnAction(rec.Record))
			data := MustSucceed(os.ReadFile("../../service/icd/testdata/basic.dbc"))
			res := MustSucceed(importFile(
				AuthedCtx(ctx, u),
				apiicd.ImportRequest{
					Key:         ic.Key,
					Format:      icd.ImportFormatDBC,
					Data:        data,
					DispatchKey: "dk-import",
				},
			))
			frames := rec.Snapshot()
			Expect(frames).To(HaveLen(1))
			Expect(frames[0].DispatchKey).To(Equal("dk-import"))
			Expect(frames[0].Actions).To(Equal([]icd.Action{
				icd.NewCreateAction(icd.CreatePayload{ICD: res.ICD}),
			}))
		})

		It("Should number the taken name of a new ICD on request", func(
			ctx SpecContext,
		) {
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionCreate, icdType)
			createICD(ctx, "Fridge bus")
			req := apiicd.ImportRequest{
				Name:   "Fridge bus",
				Format: icd.ImportFormatDBC,
				Data: MustSucceed(
					os.ReadFile("../../service/icd/testdata/basic.dbc"),
				),
			}
			Expect(importFile(AuthedCtx(ctx, u), req)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("Fridge bus already exists")),
			))
			req.RenameIfTaken = true
			res := MustSucceed(importFile(AuthedCtx(ctx, u), req))
			Expect(res.ICD.Name).To(Equal("Fridge bus (1)"))
		})

		It("Should reject an import that is not granted", func(ctx SpecContext) {
			ic := createICD(ctx, uuid.New().String())
			Expect(importFile(
				AuthedCtx(ctx, createUser(ctx)),
				apiicd.ImportRequest{Key: ic.Key, Format: icd.ImportFormatDBC},
			)).Error().To(MatchError(access.ErrDenied))
		})

		It("Should import a file as a new ICD when create is granted", func(
			ctx SpecContext,
		) {
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionCreate, icdType)
			key := uuid.New()
			data := MustSucceed(os.ReadFile("../../service/icd/testdata/basic.dbc"))
			res := MustSucceed(importFile(
				AuthedCtx(ctx, u),
				apiicd.ImportRequest{
					Key:    key,
					Name:   key.String(),
					Format: icd.ImportFormatDBC,
					Data:   data,
				},
			))
			Expect(res.ICD.Key).To(Equal(key))
			Expect(res.ICD.Name).To(Equal(key.String()))
			Expect(lo.Map(res.ICD.Messages, func(m icd.Message, _ int) string {
				return m.Name
			})).To(ConsistOf("Engine", "Battery", "Imu", "Position", "Bulk"))
			Expect(retrieveICD(ctx, key)).To(Equal(res.ICD))
		})

		It("Should leave no ICD when the file of a new ICD does not parse", func(
			ctx SpecContext,
		) {
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionCreate, icdType)
			key := uuid.New()
			Expect(importFile(
				AuthedCtx(ctx, u),
				apiicd.ImportRequest{
					Key:    key,
					Name:   "Broken",
					Format: icd.ImportFormatCSV,
					Data:   []byte("color\n"),
				},
			)).Error().To(MatchError(HavePrefix(`row 1: unknown column "color": `)))
			var ic icd.ICD
			Expect(svc.ICD.NewRetrieve().
				Where(icd.MatchKeys(key)).
				Entry(&ic).
				Exec(ctx, db)).To(MatchError(query.ErrNotFound))
		})

		It("Should reject an import as a new ICD when create is not granted", func(
			ctx SpecContext,
		) {
			data := MustSucceed(os.ReadFile("../../service/icd/testdata/basic.dbc"))
			Expect(importFile(
				AuthedCtx(ctx, createUser(ctx)),
				apiicd.ImportRequest{
					Key:    uuid.New(),
					Name:   uuid.New().String(),
					Format: icd.ImportFormatDBC,
					Data:   data,
				},
			)).Error().To(MatchError(access.ErrDenied))
		})
	})

	Describe("Delete", func() {
		It("Should delete an ICD when delete is granted", func(ctx SpecContext) {
			ic := createICD(ctx, "Doomed")
			u := createUser(ctx)
			grantOn(ctx, u.ResourceID(), access.ActionDelete, ic.ResourceID())
			MustSucceed(del(
				AuthedCtx(ctx, u),
				apiicd.DeleteRequest{Keys: []icd.Key{ic.Key}},
			))
			Expect(svc.ICD.NewRetrieve().
				Where(icd.MatchKeys(ic.Key)).
				Exists(ctx, db)).To(BeFalse())
		})

		It("Should reject a delete that is not granted", func(ctx SpecContext) {
			ic := createICD(ctx, "Kept")
			Expect(del(
				AuthedCtx(ctx, createUser(ctx)),
				apiicd.DeleteRequest{Keys: []icd.Key{ic.Key}},
			)).Error().To(MatchError(access.ErrDenied))
		})
	})
})
