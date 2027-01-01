// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:ignore performnace

package config_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"sync"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	arcversions "github.com/synnaxlabs/synnax/pkg/service/arc/task/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/task/config/legacy"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// testType is the task type the suite registers its store under. The record type
// is the Arc task config, picked because it has schema defaults and validation.
const testType = "arc_task"

// keysWithPrefix returns the keys in the suite's DB that start with prefix.
func keysWithPrefix(prefix string) []string {
	GinkgoHelper()
	iter := MustSucceed(db.OpenIterator(kv.IterPrefix([]byte(prefix))))
	var keys []string
	for ok := iter.First(); ok; ok = iter.Next() {
		keys = append(keys, string(iter.Key()))
	}
	Expect(iter.Close()).To(Succeed())
	return keys
}

var _ = Describe("Service", func() {
	var (
		svc   *config.Service[arctask.Config, *arctask.Config]
		tasks *tasktestutil.Tasks
	)
	BeforeEach(func(ctx SpecContext) {
		svc = MustOpen(config.OpenService(
			ctx,
			config.ServiceConfig[arctask.Config, *arctask.Config]{
				DB:            db,
				Type:          testType,
				Ladder:        arcversions.ConfigLadder,
				SetEntryKey:   (*arctask.Config).SetKey,
				PatchEntry:    (*arctask.Config).Patch,
				HashEntry:     (*arctask.Config).HashContent,
				ValidateEntry: (*arctask.Config).Validate,
			},
		))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     db,
			Stores: []config.Store{svc},
		}))
	})
	createTask := func(ctx SpecContext) uuid.UUID {
		GinkgoHelper()
		return MustSucceed(tasks.Create(ctx, svc, msgpack.EncodedJSON{
			"arc_key": uuid.New().String(),
		}))
	}

	Describe("OpenService", func() {
		It("Should store records and migrations under the name of the record type",
			func(ctx SpecContext) {
				createTask(ctx)
				Expect(keysWithPrefix("gorp.arc_config")).
					To(HaveEach(HaveLen(len("gorp.arc_config") + len(uuid.UUID{}))))
				Expect(keysWithPrefix("gorp.migration.arc_config")).
					To(Equal([]string{"gorp.migration.arc_config"}))
			})

		It("Should reject a config missing the DB", func(ctx SpecContext) {
			Expect(config.OpenService(
				ctx,
				config.ServiceConfig[arctask.Config, *arctask.Config]{
					Type:        testType,
					SetEntryKey: (*arctask.Config).SetKey,
					PatchEntry:  (*arctask.Config).Patch,
					HashEntry:   (*arctask.Config).HashContent,
				},
			)).Error().To(MatchError(ContainSubstring("db: must be non-nil")))
		})

		It("Should reject a config missing the type", func(ctx SpecContext) {
			Expect(config.OpenService(
				ctx,
				config.ServiceConfig[arctask.Config, *arctask.Config]{
					DB:          db,
					SetEntryKey: (*arctask.Config).SetKey,
					PatchEntry:  (*arctask.Config).Patch,
					HashEntry:   (*arctask.Config).HashContent,
				},
			)).Error().To(MatchError(ContainSubstring("type: required")))
		})

		It(
			"Should reject a config missing the set entry key hook",
			func(ctx SpecContext) {
				Expect(config.OpenService(
					ctx,
					config.ServiceConfig[arctask.Config, *arctask.Config]{
						DB:     db,
						Type:   testType,
						Ladder: arcversions.ConfigLadder,
					},
				)).Error().To(MatchError(ContainSubstring("set_entry_key: must be non-nil")))
			},
		)

		It(
			"Should reject hash references without the tables they read",
			func(ctx SpecContext) {
				Expect(config.OpenService(
					ctx,
					config.ServiceConfig[arctask.Config, *arctask.Config]{
						DB:          db,
						Type:        testType,
						Ladder:      arcversions.ConfigLadder,
						SetEntryKey: (*arctask.Config).SetKey,
						PatchEntry:  (*arctask.Config).Patch,
						HashEntry:   (*arctask.Config).HashContent,
						HashReferences: func(
							context.Context,
							gorp.Snapshot,
							*arctask.Config,
							*content.Hash,
						) error {
							return nil
						},
					},
				)).Error().To(MatchError(ContainSubstring(
					"hashed_tables: must be set exactly when hash_references is set",
				)))
			},
		)

		It(
			"Should reject check references without the tables they read",
			func(ctx SpecContext) {
				Expect(config.OpenService(
					ctx,
					config.ServiceConfig[arctask.Config, *arctask.Config]{
						DB:          db,
						Type:        testType,
						Ladder:      arcversions.ConfigLadder,
						SetEntryKey: (*arctask.Config).SetKey,
						PatchEntry:  (*arctask.Config).Patch,
						HashEntry:   (*arctask.Config).HashContent,
						CheckReferences: func(
							context.Context,
							gorp.Snapshot,
							*arctask.Config,
						) error {
							return nil
						},
					},
				)).Error().To(MatchError(ContainSubstring(
					"check_references: requires hashed_tables",
				)))
			},
		)

		It(
			"Should reject a check of units without the tables it reads",
			func(ctx SpecContext) {
				Expect(config.OpenService(
					ctx,
					config.ServiceConfig[arctask.Config, *arctask.Config]{
						DB:          db,
						Type:        testType,
						Ladder:      arcversions.ConfigLadder,
						SetEntryKey: (*arctask.Config).SetKey,
						PatchEntry:  (*arctask.Config).Patch,
						HashEntry:   (*arctask.Config).HashContent,
						CheckUnits: func(
							context.Context,
							gorp.Snapshot,
							*arctask.Config,
						) error {
							return nil
						},
					},
				)).Error().To(MatchError(ContainSubstring(
					"check_units: requires hashed_tables",
				)))
			},
		)

		It(
			"Should reject detach references without the tables they read",
			func(ctx SpecContext) {
				Expect(config.OpenService(
					ctx,
					config.ServiceConfig[arctask.Config, *arctask.Config]{
						DB:          db,
						Type:        testType,
						Ladder:      arcversions.ConfigLadder,
						SetEntryKey: (*arctask.Config).SetKey,
						PatchEntry:  (*arctask.Config).Patch,
						HashEntry:   (*arctask.Config).HashContent,
						DetachReferences: func(
							context.Context,
							gorp.Snapshot,
							*arctask.Config,
						) (bool, error) {
							return false, nil
						},
					},
				)).Error().To(MatchError(ContainSubstring(
					"detach_references: requires hashed_tables",
				)))
			},
		)

		It("Should reject a config missing the ladder", func(ctx SpecContext) {
			Expect(config.OpenService(
				ctx,
				config.ServiceConfig[arctask.Config, *arctask.Config]{
					DB:          db,
					Type:        testType,
					SetEntryKey: (*arctask.Config).SetKey,
					PatchEntry:  (*arctask.Config).Patch,
					HashEntry:   (*arctask.Config).HashContent,
				},
			)).Error().To(MatchError(ContainSubstring(
				"ladder.decode: must be non-nil",
			)))
		})
	})

	Describe("Type", func() {
		It("Should report the configured task type", func() {
			Expect(svc.Type()).To(Equal(testType))
		})
	})

	Describe("Prepare", func() {
		It("Should store a decoded config under the given key", func(
			ctx SpecContext,
		) {
			arcKey := uuid.New()
			key := MustSucceed(tasks.Create(ctx, svc, msgpack.EncodedJSON{
				"arc_key":     arcKey.String(),
				"performance": "high",
			}))
			data := MustSucceed(svc.Read(ctx, db, key))
			Expect(data["key"]).To(Equal(key.String()))
			Expect(data["arc_key"]).To(Equal(arcKey.String()))
			Expect(data["performance"]).To(Equal("high"))
		})

		It("Should apply schema defaults to absent fields", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc, msgpack.EncodedJSON{
				"arc_key": uuid.New().String(),
			}))
			data := MustSucceed(svc.Read(ctx, db, key))
			Expect(data["performance"]).To(Equal("auto"))
		})

		It("Should return the record as Read returns it once stored", func(
			ctx SpecContext,
		) {
			key := createTask(ctx)
			rec := MustSucceed(svc.Prepare(ctx, db, key, "", msgpack.EncodedJSON{
				"arc_key": uuid.New().String(),
			}))
			Expect(MustSucceed(rec.Data())["performance"]).To(Equal("auto"))
			Expect(rec.Write(ctx, db)).To(Succeed())
			Expect(
				MustSucceed(rec.Data()),
			).To(Equal(MustSucceed(svc.Read(ctx, db, key))))
		})

		It("Should not write the record before Write", func(ctx SpecContext) {
			key := uuid.New()
			MustSucceed(svc.Prepare(ctx, db, key, "", msgpack.EncodedJSON{
				"arc_key": uuid.New().String(),
			}))
			Expect(svc.Read(ctx, db, key)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should not store a record whose key is not a task's key", func(
			ctx SpecContext,
		) {
			key := uuid.New()
			rec := MustSucceed(svc.Prepare(ctx, db, key, "", msgpack.EncodedJSON{
				"arc_key": uuid.New().String(),
			}))
			Expect(rec.Write(ctx, db)).
				To(MatchError(ContainSubstring("key: task %s does not exist", key)))
			Expect(svc.Read(ctx, db, key)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should overwrite the record stored under the same key", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc, msgpack.EncodedJSON{
				"arc_key":     uuid.New().String(),
				"performance": "high",
			}))
			Expect(MustSucceed(svc.Prepare(ctx, db, key, "", msgpack.EncodedJSON{
				"arc_key":     uuid.New().String(),
				"performance": "low",
			})).Write(ctx, db)).To(Succeed())
			data := MustSucceed(svc.Read(ctx, db, key))
			Expect(data["performance"]).To(Equal("low"))
		})

		It("Should return a validation error when the data does not decode", func(
			ctx SpecContext,
		) {
			Expect(svc.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"arc_key": 123,
			})).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should return the record's validation error when it fails validation", func(
			ctx SpecContext,
		) {
			Expect(svc.Prepare(ctx, db, uuid.New(), "", msgpack.EncodedJSON{
				"arc_key":     uuid.New().String(),
				"performance": "BOGUS",
			})).Error().To(MatchError(ContainSubstring("invalid performance: BOGUS")))
		})
	})

	Describe("Edit", func() {
		set := func(path []string, value any) patch.Cursor {
			GinkgoHelper()
			return MustSucceed(patch.Begin(patch.Set{
				Path:  append([]string{"config"}, path...),
				Value: value,
			})).Next()
		}

		It("Should apply the actions to the stored record", func(ctx SpecContext) {
			key := createTask(ctx)
			rec, changed := MustSucceed2(svc.Edit(
				ctx,
				db,
				key,
				"",
				[]patch.Cursor{set([]string{"performance"}, "high")},
			))
			Expect(changed).To(BeFalse())
			Expect(rec.Write(ctx, db)).To(Succeed())
			data := MustSucceed(svc.Read(ctx, db, key))
			Expect(data["performance"]).To(Equal("high"))
			Expect(MustSucceed(rec.Data())).To(Equal(data))
		})

		It("Should report a change when a removal leaves a default", func(
			ctx SpecContext,
		) {
			key := createTask(ctx)
			rec, changed := MustSucceed2(svc.Edit(
				ctx,
				db,
				key,
				"",
				[]patch.Cursor{MustSucceed(patch.Begin(patch.Remove{
					Path: []string{"config"},
					Key:  "performance",
				})).Next()},
			))
			Expect(changed).To(BeTrue())
			Expect(MustSucceed(rec.Data())["performance"]).To(Equal("auto"))
		})

		It("Should reject an empty performance", func(ctx SpecContext) {
			key := createTask(ctx)
			Expect(svc.Edit(
				ctx,
				db,
				key,
				"",
				[]patch.Cursor{set([]string{"performance"}, "")},
			)).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should report a change when a value lacks a member", func(
			ctx SpecContext,
		) {
			key := createTask(ctx)
			arc := uuid.New()
			rec, changed := MustSucceed2(svc.Edit(ctx, db, key, "", []patch.Cursor{
				set(nil, map[string]any{"arc_key": arc.String()}),
			}))
			Expect(changed).To(BeTrue())
			Expect(MustSucceed(rec.Data())).To(SatisfyAll(
				HaveKeyWithValue("arc_key", arc.String()),
				HaveKeyWithValue("performance", "auto"),
			))
		})

		It("Should report a change when an action changes the key", func(
			ctx SpecContext,
		) {
			key := createTask(ctx)
			rec, changed := MustSucceed2(svc.Edit(ctx, db, key, "", []patch.Cursor{
				set([]string{"key"}, uuid.New().String()),
			}))
			Expect(changed).To(BeTrue())
			Expect(MustSucceed(rec.Data())).To(HaveKeyWithValue("key", key.String()))
		})

		It("Should hash the record as Hash does once written", func(ctx SpecContext) {
			key := createTask(ctx)
			rec := MustSucceed(svc.Prepare(ctx, db, key, "", msgpack.EncodedJSON{
				"arc_key":     uuid.New().String(),
				"performance": "high",
			}))
			Expect(rec.Write(ctx, db)).To(Succeed())
			Expect(rec.Hash()).To(HaveLen(16))
			Expect(MustSucceed(svc.Hash(ctx, db, key))).To(Equal(rec.Hash()))
		})

		It("Should hash records with the same content under other keys equally", func(
			ctx SpecContext,
		) {
			arc := uuid.New().String()
			first := MustSucceed(
				svc.Prepare(ctx, db, createTask(ctx), "", msgpack.EncodedJSON{
					"arc_key": arc,
				}),
			)
			second := MustSucceed(
				svc.Prepare(ctx, db, createTask(ctx), "", msgpack.EncodedJSON{
					"arc_key": arc,
				}),
			)
			third := MustSucceed(
				svc.Prepare(ctx, db, createTask(ctx), "", msgpack.EncodedJSON{
					"arc_key":     arc,
					"performance": "high",
				}),
			)
			Expect(first.Hash()).To(Equal(second.Hash()))
			Expect(first.Hash()).ToNot(Equal(third.Hash()))
		})

		It("Should reject a path to a member the record does not declare", func(
			ctx SpecContext,
		) {
			Expect(svc.Edit(ctx, db, createTask(ctx), "", []patch.Cursor{
				set([]string{"performnace"}, "high"),
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the path names no editable field")),
			))
		})

		It("Should reject a value holding a member the record does not declare", func(
			ctx SpecContext,
		) {
			Expect(svc.Edit(ctx, db, createTask(ctx), "", []patch.Cursor{
				set(nil, map[string]any{
					"arc_key":     uuid.New().String(),
					"performnace": "high",
				}),
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(
					ContainSubstring(`unknown object member name "performnace"`),
				),
			))
		})

		It("Should return the record's validation error when it fails validation", func(
			ctx SpecContext,
		) {
			Expect(svc.Edit(ctx, db, createTask(ctx), "", []patch.Cursor{
				set([]string{"performance"}, "BOGUS"),
			})).Error().To(MatchError(ContainSubstring("invalid performance: BOGUS")))
		})

		It("Should return not found for a missing record", func(ctx SpecContext) {
			Expect(svc.Edit(ctx, db, uuid.New(), "", []patch.Cursor{
				set([]string{"performance"}, "high"),
			})).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Validate", func() {
		It("Should drop a member the record does not declare", func(
			ctx SpecContext,
		) {
			key := MustSucceed(tasks.Create(ctx, svc, msgpack.EncodedJSON{
				"arc_key": uuid.New().String(),
				"extra":   true,
			}))
			Expect(MustSucceed(svc.Read(ctx, db, key))).ToNot(HaveKey("extra"))
		})

		Context("With a resolve hook", func() {
			type (
				write   = func(context.Context, gorp.Tx) error
				resolve = func(
					context.Context,
					gorp.Snapshot,
					string,
					*arctask.Config,
					*arctask.Config,
				) (write, error)
			)
			// openResolving opens the store on a DB of its own, as two stores of one
			// type cannot share a DB.
			openResolving := func(
				ctx SpecContext,
				resolve resolve,
			) (*config.Service[arctask.Config, *arctask.Config], *tasktestutil.Tasks, *gorp.DB) {
				GinkgoHelper()
				db := DeferClose(gorp.Wrap(memkv.New()))
				StartRun(db.Run)
				resolving := MustOpen(config.OpenService(
					ctx,
					config.ServiceConfig[arctask.Config, *arctask.Config]{
						DB:            db,
						Type:          testType,
						Ladder:        arcversions.ConfigLadder,
						SetEntryKey:   (*arctask.Config).SetKey,
						PatchEntry:    (*arctask.Config).Patch,
						HashEntry:     (*arctask.Config).HashContent,
						ResolveEntry:  resolve,
						ValidateEntry: (*arctask.Config).Validate,
					},
				))
				return resolving, MustOpen(tasktestutil.OpenTasks(
					ctx,
					tasktestutil.TasksConfig{
						DB:     db,
						Stores: []config.Store{resolving},
					},
				)), db
			}
			data := func() msgpack.EncodedJSON {
				return msgpack.EncodedJSON{
					"arc_key":     uuid.New().String(),
					"performance": "low",
				}
			}

			It("Should store the entry the hook resolves, before validating it", func(
				ctx SpecContext,
			) {
				resolving, tasks, db := openResolving(ctx, func(
					_ context.Context,
					snap gorp.Snapshot,
					_ string,
					_, c *arctask.Config,
				) (write, error) {
					Expect(snap).ToNot(BeNil())
					c.Performance = "low"
					return nil, nil
				})
				key := MustSucceed(tasks.Create(ctx, resolving, msgpack.EncodedJSON{
					"arc_key":     uuid.New().String(),
					"performance": "BOGUS",
				}))
				data := MustSucceed(resolving.Read(ctx, db, key))
				Expect(data["performance"]).To(Equal("low"))
			})

			It("Should return the hook's error and store nothing", func(
				ctx SpecContext,
			) {
				resolving, _, db := openResolving(ctx, func(
					context.Context,
					gorp.Snapshot,
					string,
					*arctask.Config,
					*arctask.Config,
				) (write, error) {
					return nil, errors.New("resolve failed")
				})
				key := uuid.New()
				Expect(resolving.Prepare(ctx, db, key, "", data())).Error().
					To(MatchError("resolve failed"))
				Expect(resolving.Read(ctx, db, key)).Error().
					To(MatchError(query.ErrNotFound))
			})

			It("Should give the hook the name of the task", func(ctx SpecContext) {
				var names []string
				resolving, tasks, db := openResolving(ctx, func(
					_ context.Context,
					_ gorp.Snapshot,
					name string,
					_, _ *arctask.Config,
				) (write, error) {
					names = append(names, name)
					return nil, nil
				})
				key := MustSucceed(tasks.Create(ctx, resolving, data()))
				MustSucceed2(resolving.Edit(ctx, db, key, "Pump", nil))
				Expect(names).
					To(Equal([]string{MustSucceed(tasks.Name(ctx, key)), "Pump"}))
			})

			It("Should give the hook the stored entry on an edit, and none on a create",
				func(ctx SpecContext) {
					var stored []*arctask.Config
					resolving, tasks, db := openResolving(ctx, func(
						_ context.Context,
						_ gorp.Snapshot,
						_ string,
						s, _ *arctask.Config,
					) (write, error) {
						stored = append(stored, s)
						return nil, nil
					})
					created := data()
					key := MustSucceed(tasks.Create(ctx, resolving, created))
					MustSucceed2(resolving.Edit(ctx, db, key, "", nil))
					Expect(stored).To(HaveLen(2))
					Expect(stored[0]).To(BeNil())
					Expect(stored[1].GorpKey()).To(Equal(key))
					Expect(stored[1].ArcKey.String()).To(Equal(created["arc_key"]))
				},
			)

			It(
				"Should run the hook's write on the record write, before the entry",
				func(
					ctx SpecContext,
				) {
					var (
						resolving *config.Service[arctask.Config, *arctask.Config]
						stored    []bool
					)
					resolving, tasks, db := openResolving(ctx, func(
						_ context.Context,
						_ gorp.Snapshot,
						_ string,
						_, c *arctask.Config,
					) (write, error) {
						key := c.GorpKey()
						return func(ctx context.Context, tx gorp.Tx) error {
							_, err := resolving.Read(ctx, tx, key)
							stored = append(stored, err == nil)
							return nil
						}, nil
					})
					MustSucceed(resolving.Prepare(ctx, db, uuid.New(), "", data()))
					Expect(stored).To(BeEmpty())
					MustSucceed(tasks.Create(ctx, resolving, data()))
					Expect(stored).To(Equal([]bool{false}))
				},
			)

			It("Should fail the record write with the error of the hook's write", func(
				ctx SpecContext,
			) {
				resolving, tasks, _ := openResolving(ctx, func(
					context.Context,
					gorp.Snapshot,
					string,
					*arctask.Config,
					*arctask.Config,
				) (write, error) {
					return func(context.Context, gorp.Tx) error {
						return errors.New("write failed")
					}, nil
				})
				Expect(tasks.Create(ctx, resolving, data())).Error().
					To(MatchError("write failed"))
			})
		})
	})

	Describe("Export", func() {
		var env imex.Envelope
		BeforeEach(func() {
			env = imex.Envelope{
				Version: svc.Format().Version,
				Type:    testType,
				Name:    "Pump",
			}
		})

		It("Should encode the stored record as the body", func(ctx SpecContext) {
			arcKey := uuid.New()
			key := MustSucceed(tasks.Create(ctx, svc, msgpack.EncodedJSON{
				"arc_key": arcKey.String(),
			}))
			Expect(svc.Export(ctx, db, key, &env)).To(Succeed())
			Expect(string(MustSucceed(json.Marshal(env)))).To(SatisfyAll(
				ContainSubstring(`"name":"Pump"`),
				ContainSubstring(fmt.Sprintf(`"arc_key":%q`, arcKey)),
			))
		})

		It("Should leave out each field that the ladder marks", func(ctx SpecContext) {
			ladder := arcversions.ConfigLadder
			ladder.Omit = []string{"arc_key"}
			// Two stores of one record type cannot share a DB.
			markedDB := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(markedDB.Run)
			marked := MustOpen(config.OpenService(
				ctx,
				config.ServiceConfig[arctask.Config, *arctask.Config]{
					DB:            markedDB,
					Type:          testType,
					Ladder:        ladder,
					SetEntryKey:   (*arctask.Config).SetKey,
					PatchEntry:    (*arctask.Config).Patch,
					HashEntry:     (*arctask.Config).HashContent,
					ValidateEntry: (*arctask.Config).Validate,
				},
			))
			markedTasks := MustOpen(
				tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
					DB:     markedDB,
					Stores: []config.Store{marked},
				}),
			)
			key := MustSucceed(markedTasks.Create(ctx, marked, msgpack.EncodedJSON{
				"arc_key": uuid.New().String(),
			}))
			Expect(marked.Export(ctx, markedDB, key, &env)).To(Succeed())
			Expect(string(MustSucceed(json.Marshal(env)))).To(SatisfyAll(
				ContainSubstring(`"performance"`),
				Not(ContainSubstring(`"arc_key"`)),
			))
		})

		It("Should let an export's encoder options reach the record's fields", func(
			ctx SpecContext,
		) {
			key := createTask(ctx)
			Expect(svc.Export(ctx, db, key, &env)).To(Succeed())
			rename := json.WithMarshalers(json.MarshalToFunc(
				func(enc *jsontext.Encoder, _ uuid.UUID) error {
					return enc.WriteToken(jsontext.String("renamed"))
				},
			))
			Expect(string(MustSucceed(json.Marshal(env, rename)))).
				To(ContainSubstring(`"arc_key":"renamed"`))
		})

		It("Should return not found for a missing record and keep the envelope", func(
			ctx SpecContext,
		) {
			before := env
			Expect(svc.Export(ctx, db, uuid.New(), &env)).
				To(MatchError(query.ErrNotFound))
			Expect(env).To(Equal(before))
		})
	})

	Describe("Read", func() {
		It("Should return not found for a missing record", func(ctx SpecContext) {
			Expect(svc.Read(ctx, db, uuid.New())).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("DisableAutoStart", func() {
		disable := func(ctx context.Context, key uuid.UUID) (disabled bool, err error) {
			err = db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				disabled, err = svc.DisableAutoStart(ctx, tx, key)
				return err
			})
			return disabled, err
		}

		It("Should turn off the auto start once, and keep the rest", func(
			ctx SpecContext,
		) {
			arcKey := uuid.New().String()
			key := MustSucceed(tasks.Create(ctx, svc, msgpack.EncodedJSON{
				"arc_key":    arcKey,
				"auto_start": true,
			}))
			Expect(disable(ctx, key)).To(BeTrue())
			Expect(svc.Read(ctx, db, key)).To(SatisfyAll(
				HaveKeyWithValue("auto_start", false),
				HaveKeyWithValue("arc_key", arcKey),
			))
			Expect(disable(ctx, key)).To(BeFalse())
		})

		It("Should turn off the auto start of a record that the rules refuse", func(
			ctx SpecContext,
		) {
			c := arctask.Config{ArcKey: uuid.New(), Performance: "retired"}
			key := uuid.New()
			c.SetKey(key)
			c.AutoStart = true
			Expect(c.Validate()).To(MatchError(validate.ErrValidation))
			Expect(gorp.WrapWriter[uuid.UUID, *arctask.Config](db).Set(ctx, &c)).
				To(Succeed())
			Expect(disable(ctx, key)).To(BeTrue())
			Expect(svc.Read(ctx, db, key)).To(SatisfyAll(
				HaveKeyWithValue("auto_start", false),
				HaveKeyWithValue("performance", "retired"),
			))
		})

		It("Should return not found for a missing record", func(ctx SpecContext) {
			Expect(disable(ctx, uuid.New())).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Delete", func() {
		It("Should remove a stored record idempotently", func(ctx SpecContext) {
			key := MustSucceed(tasks.Create(ctx, svc, msgpack.EncodedJSON{
				"arc_key": uuid.New().String(),
			}))
			Expect(svc.Delete(ctx, db, key)).To(Succeed())
			Expect(svc.Read(ctx, db, key)).Error().
				To(MatchError(query.ErrNotFound))
			Expect(svc.Delete(ctx, db, key)).To(Succeed())
		})

		It("Should remove multiple records in one call", func(ctx SpecContext) {
			k1, k2 := createTask(ctx), createTask(ctx)
			Expect(svc.Delete(ctx, db, k1, k2)).To(Succeed())
			Expect(svc.Read(ctx, db, k1)).Error().
				To(MatchError(query.ErrNotFound))
			Expect(svc.Read(ctx, db, k2)).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Normalize", func() {
		var versioned *config.Service[arctask.Config, *arctask.Config]
		BeforeEach(func(ctx SpecContext) {
			configDB := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(configDB.Run)
			versioned = MustOpen(config.OpenService(
				ctx,
				config.ServiceConfig[arctask.Config, *arctask.Config]{
					DB:            configDB,
					Type:          "versioned_test",
					Ladder:        arcversions.ConfigLadder,
					LegacyVersion: 1,
					SetEntryKey:   (*arctask.Config).SetKey,
					PatchEntry:    (*arctask.Config).Patch,
					HashEntry:     (*arctask.Config).HashContent,
					Legacy: &legacy.Rewrite{
						Post: func(cfg msgpack.EncodedJSON) {
							legacy.RenameKey(cfg, "module", "arc_key")
						},
					},
				},
			))
		})

		It("Should reject a version above the ladder's latest", func(ctx SpecContext) {
			Expect(
				versioned.Decode(
					ctx,
					arcversions.Latest+1,
					msgpack.EncodedJSON{},
				),
			).Error().
				To(MatchError(ContainSubstring(fmt.Sprintf(
					"version: this Core supports \"versioned_test\" up to version %d, "+
						"and the file has version %d: validation error",
					arcversions.Latest,
					arcversions.Latest+1,
				))))
		})

		It("Should decode current-version data into the current shape", func(
			ctx SpecContext,
		) {
			arcKey := uuid.New()
			out := MustSucceed(MustSucceed(versioned.Decode(ctx,
				arcversions.Latest,
				msgpack.EncodedJSON{"arc_key": arcKey.String(), "unknown": 1},
			)).Normalize(ctx, db))
			Expect(out).To(HaveKeyWithValue("arc_key", arcKey.String()))
			Expect(out).ToNot(HaveKey("unknown"))
		})

		It(
			"Should run the legacy rewrite on a legacy version, then decode at the "+
				"ladder's first version",
			func(ctx SpecContext) {
				arcKey := uuid.New()
				out := MustSucceed(
					MustSucceed(versioned.Decode(ctx, 0, msgpack.EncodedJSON{
						"module":     arcKey.String(),
						"dataSaving": true,
					})).Normalize(ctx, db),
				)
				Expect(out).To(HaveKeyWithValue("arc_key", arcKey.String()))
				Expect(out).To(HaveKeyWithValue("data_saving_disabled", false))
				Expect(out).ToNot(HaveKey("module"))
			},
		)

		It("Should apply era normalization alone when no legacy rewrite is set", func(
			ctx SpecContext,
		) {
			configDB := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(configDB.Run)
			eraOnly := MustOpen(config.OpenService(
				ctx,
				config.ServiceConfig[arctask.Config, *arctask.Config]{
					DB:          configDB,
					Type:        "era_only_test",
					Ladder:      arcversions.ConfigLadder,
					SetEntryKey: (*arctask.Config).SetKey,
					PatchEntry:  (*arctask.Config).Patch,
					HashEntry:   (*arctask.Config).HashContent,
				},
			))
			arcKey := uuid.New()
			out := MustSucceed(MustSucceed(eraOnly.Decode(ctx, 0, msgpack.EncodedJSON{
				"arcKey":     arcKey.String(),
				"dataSaving": false,
			})).Normalize(ctx, db))
			Expect(out).To(HaveKeyWithValue("arc_key", arcKey.String()))
			Expect(out).To(HaveKeyWithValue("data_saving_disabled", true))
		})

		It("Should apply the store's defaults to the normalized config", func(
			ctx SpecContext,
		) {
			out := MustSucceed(MustSucceed(svc.Decode(ctx,
				arcversions.Latest,
				msgpack.EncodedJSON{"arc_key": uuid.New().String()},
			)).Normalize(ctx, db))
			Expect(out).To(HaveKeyWithValue("performance", "auto"))
		})

		It("Should keep an explicit zero at the latest version", func(
			ctx SpecContext,
		) {
			out := MustSucceed(MustSucceed(svc.Decode(ctx,
				arcversions.Latest,
				msgpack.EncodedJSON{"arc_key": uuid.New().String(), "performance": ""},
			)).Normalize(ctx, db))
			Expect(out).To(HaveKeyWithValue("performance", ""))
		})

		It("Should keep an explicit zero when the legacy version is the latest", func(
			ctx SpecContext,
		) {
			configDB := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(configDB.Run)
			latestLegacy := MustOpen(config.OpenService(
				ctx,
				config.ServiceConfig[arctask.Config, *arctask.Config]{
					DB:            configDB,
					Type:          "latest_legacy_test",
					Ladder:        arcversions.ConfigLadder,
					LegacyVersion: arcversions.Latest,
					SetEntryKey:   (*arctask.Config).SetKey,
					PatchEntry:    (*arctask.Config).Patch,
					HashEntry:     (*arctask.Config).HashContent,
				},
			))
			out := MustSucceed(MustSucceed(latestLegacy.Decode(ctx,
				arcversions.Latest,
				msgpack.EncodedJSON{"arc_key": uuid.New().String(), "performance": ""},
			)).Normalize(ctx, db))
			Expect(out).To(HaveKeyWithValue("performance", ""))
		})

		It("Should fill the defaults of a legacy config", func(ctx SpecContext) {
			out := MustSucceed(MustSucceed(versioned.Decode(ctx, 0, msgpack.EncodedJSON{
				"module":      uuid.New().String(),
				"performance": "",
			})).Normalize(ctx, db))
			Expect(out).To(HaveKeyWithValue("performance", "auto"))
		})

		It("Should run the legacy rewrite on a version below the ladder's first", func(
			ctx SpecContext,
		) {
			arcKey := uuid.New()
			out := MustSucceed(MustSucceed(versioned.Decode(ctx,
				arcversions.ConfigLadder.First-1,
				msgpack.EncodedJSON{"module": arcKey.String()},
			)).Normalize(ctx, db))
			Expect(out).To(HaveKeyWithValue("arc_key", arcKey.String()))
		})

		It("Should reject data that does not decode at its version", func(
			ctx SpecContext,
		) {
			Expect(
				versioned.Decode(
					ctx,
					arcversions.Latest,
					msgpack.EncodedJSON{"arc_key": 12},
				),
			).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("decoding versioned_test config")),
				))
		})

		Context("With a reconcile hook", func() {
			var (
				reconciling *config.Service[arctask.Config, *arctask.Config]
				reconcile   func(context.Context, gorp.Tx, *arctask.Config) error
				reconDB     *gorp.DB
			)
			BeforeEach(func(ctx SpecContext) {
				reconDB = DeferClose(gorp.Wrap(memkv.New()))
				StartRun(reconDB.Run)
				reconciling = MustOpen(config.OpenService(
					ctx,
					config.ServiceConfig[arctask.Config, *arctask.Config]{
						DB:          reconDB,
						Type:        "reconcile_test",
						Ladder:      arcversions.ConfigLadder,
						SetEntryKey: (*arctask.Config).SetKey,
						PatchEntry:  (*arctask.Config).Patch,
						HashEntry:   (*arctask.Config).HashContent,
						ReconcileEntry: func(
							ctx context.Context,
							tx gorp.Tx,
							c *arctask.Config,
						) error {
							return reconcile(ctx, tx, c)
						},
					},
				))
			})

			It("Should reconcile the entry with a write the transaction holds", func(
				ctx SpecContext,
			) {
				key := []byte("reconcile_test_performance")
				reconcile = func(_ context.Context, tx gorp.Tx, c *arctask.Config) error {
					v, closer, err := tx.Get(key)
					if err != nil {
						return err
					}
					c.Performance = arctask.Performance(v)
					return closer.Close()
				}
				var out msgpack.EncodedJSON
				Expect(reconDB.WithTx(ctx, func(tx gorp.Tx) (err error) {
					if err := tx.Set(ctx, key, []byte("low")); err != nil {
						return err
					}
					out, err = MustSucceed(reconciling.Decode(
						ctx,
						arcversions.Latest,
						msgpack.EncodedJSON{"arc_key": uuid.New().String()},
					)).Normalize(ctx, tx)
					return err
				})).To(Succeed())
				Expect(out).To(HaveKeyWithValue("performance", "low"))
			})

			It("Should reconcile the entry after applying its defaults", func(
				ctx SpecContext,
			) {
				reconcile = infallible(func(c *arctask.Config) {
					Expect(c.Performance).To(Equal(arctask.PerformanceAuto))
					c.Performance = arctask.PerformanceHigh
				})
				out := MustSucceed(MustSucceed(reconciling.Decode(ctx, 0,
					msgpack.EncodedJSON{"arcKey": uuid.New().String()},
				)).Normalize(ctx, reconDB))
				Expect(out).To(HaveKeyWithValue("performance", "high"))
			})

			It("Should return the hook's error", func(ctx SpecContext) {
				reconcile = func(context.Context, gorp.Tx, *arctask.Config) error {
					return errors.New("reconcile failed")
				}
				Expect(MustSucceed(reconciling.Decode(ctx, arcversions.Latest,
					msgpack.EncodedJSON{"arc_key": uuid.New().String()},
				)).Normalize(ctx, reconDB)).Error().To(MatchError("reconcile failed"))
			})

			It(
				"Should not reconcile a prepared or edited entry",
				func(ctx SpecContext) {
					reconcileTasks := MustOpen(tasktestutil.OpenTasks(
						ctx,
						tasktestutil.TasksConfig{
							DB:     reconDB,
							Stores: []config.Store{reconciling},
						},
					))
					reconcile = func(context.Context, gorp.Tx, *arctask.Config) error {
						return errors.New("ran the reconcile hook outside Normalize")
					}
					key := MustSucceed(reconcileTasks.Create(ctx, reconciling,
						msgpack.EncodedJSON{"arc_key": uuid.New().String()},
					))
					cursor := MustSucceed(patch.Begin(patch.Set{
						Path:  []string{"config", "performance"},
						Value: "high",
					})).Next()
					rec, _ := MustSucceed2(reconciling.Edit(
						ctx, reconDB, key, "", []patch.Cursor{cursor},
					))
					Expect(MustSucceed(rec.Data())).To(
						HaveKeyWithValue("performance", "high"),
					)
				},
			)
		})
	})

	Describe("Decode", func() {
		var (
			decoding  *config.Service[arctask.Config, *arctask.Config]
			reconcile func(context.Context, gorp.Tx, *arctask.Config) error
			upgrade   func(*arctask.Config)
			// migrated holds the old entry that each call of MigrateEntry got.
			migrated []msgpack.EncodedJSON
			// imported holds the name that each call of ImportEntry for an older
			// file got.
			imported []string
			// latest holds the name of each call for a file of the latest version.
			latest    []string
			importErr error
		)
		BeforeEach(func(ctx SpecContext) {
			migrated, imported, latest, importErr = nil, nil, nil, nil
			upgrade = func(*arctask.Config) {}
			reconcile = func(context.Context, gorp.Tx, *arctask.Config) error {
				return errors.New("ran the reconcile hook in Decode")
			}
			configDB := DeferClose(gorp.Wrap(memkv.New()))
			StartRun(configDB.Run)
			decoding = MustOpen(config.OpenService(
				ctx,
				config.ServiceConfig[arctask.Config, *arctask.Config]{
					DB:            configDB,
					Type:          "decode_test",
					Ladder:        arcversions.ConfigLadder,
					LegacyVersion: 1,
					SetEntryKey:   (*arctask.Config).SetKey,
					PatchEntry:    (*arctask.Config).Patch,
					HashEntry:     (*arctask.Config).HashContent,
					UpgradeEntry:  func(c *arctask.Config) { upgrade(c) },
					ReconcileEntry: func(
						ctx context.Context,
						tx gorp.Tx,
						c *arctask.Config,
					) error {
						return reconcile(ctx, tx, c)
					},
					MigrateEntry: func(
						_ context.Context,
						_ gorp.Tx,
						old msgpack.EncodedJSON,
						_ *arctask.Config,
					) error {
						migrated = append(migrated, old)
						return nil
					},
					ImportEntry: func(
						_ context.Context,
						_ gorp.Tx,
						name string,
						_ imex.ImportOptions,
						older bool,
						c *arctask.Config,
					) error {
						if !older {
							latest = append(latest, name)
							return nil
						}
						imported = append(imported, name)
						c.Performance = arctask.PerformanceLow
						return importErr
					},
					Legacy: &legacy.Rewrite{
						Post: func(cfg msgpack.EncodedJSON) {
							legacy.RenameKey(cfg, "module", "arc_key")
						},
						Validate: func(cfg msgpack.EncodedJSON) error {
							if _, ok := cfg["broken"]; ok {
								return errors.New("broken legacy config")
							}
							return nil
						},
					},
				},
			))
		})

		It("Should change an older entry on an import alone, after it reconciles", func(
			ctx SpecContext,
		) {
			reconcile = infallible(func(c *arctask.Config) {
				c.Performance = arctask.PerformanceHigh
			})
			decoded := MustSucceed(decoding.Decode(ctx, 0, msgpack.EncodedJSON{
				"module": uuid.New().String(),
			}))
			Expect(decoded.Normalize(ctx, db)).
				To(HaveKeyWithValue("performance", string(arctask.PerformanceHigh)))
			Expect(imported).To(BeEmpty())
			Expect(decoded.Import(ctx, db, "Tank farm", imex.ImportOptions{})).
				To(HaveKeyWithValue("performance", string(arctask.PerformanceLow)))
			Expect(imported).To(Equal([]string{"Tank farm"}))
		})

		It("Should finish the change of an older entry with its old data", func(
			ctx SpecContext,
		) {
			reconcile = infallible(func(*arctask.Config) {
				Expect(migrated).ToNot(BeEmpty())
			})
			arcKey := uuid.New().String()
			older := MustSucceed(decoding.Decode(ctx, 0, msgpack.EncodedJSON{
				"module": arcKey,
			}))
			MustSucceed(older.Normalize(ctx, db))
			MustSucceed(older.Import(ctx, db, "Tank farm", imex.ImportOptions{}))
			Expect(migrated).To(HaveExactElements(
				HaveKeyWithValue("arc_key", arcKey),
				HaveKeyWithValue("arc_key", arcKey),
			))
		})

		It("Should import an entry of the latest version as it normalizes it", func(
			ctx SpecContext,
		) {
			reconcile = infallible(func(*arctask.Config) {})
			decoded := MustSucceed(decoding.Decode(
				ctx, arcversions.Latest, msgpack.EncodedJSON{},
			))
			Expect(decoded.Import(ctx, db, "Tank farm", imex.ImportOptions{})).
				To(Equal(MustSucceed(decoded.Normalize(ctx, db))))
			Expect(migrated).To(BeEmpty())
			Expect(imported).To(BeEmpty())
			Expect(latest).To(Equal([]string{"Tank farm"}))
		})

		It("Should return the error of an import", func(ctx SpecContext) {
			reconcile = infallible(func(*arctask.Config) {})
			importErr = errors.New("no import")
			decoded := MustSucceed(decoding.Decode(ctx, 0, msgpack.EncodedJSON{}))
			Expect(decoded.Import(ctx, db, "Tank farm", imex.ImportOptions{})).
				Error().To(MatchError(importErr))
		})

		It("Should defer reconciliation to Normalize", func(ctx SpecContext) {
			arcKey := uuid.New()
			decoded := MustSucceed(decoding.Decode(ctx, 0, msgpack.EncodedJSON{
				"module": arcKey.String(),
			}))
			reconcile = infallible(func(c *arctask.Config) {
				c.Performance = arctask.PerformanceHigh
			})
			out := MustSucceed(decoded.Normalize(ctx, db))
			Expect(out).To(HaveKeyWithValue("arc_key", arcKey.String()))
			Expect(out).To(HaveKeyWithValue("performance", "high"))
		})

		It("Should upgrade an entry from an older version only", func(
			ctx SpecContext,
		) {
			upgrade = func(c *arctask.Config) { c.Performance = arctask.PerformanceHigh }
			reconcile = infallible(func(*arctask.Config) {})
			arcKey := uuid.New().String()
			By("Upgrading an entry from an older version")
			older := MustSucceed(decoding.Decode(ctx, 0, msgpack.EncodedJSON{
				"module": arcKey,
			}))
			Expect(MustSucceed(older.Normalize(ctx, db))).
				To(HaveKeyWithValue("performance", "high"))
			By("Keeping an entry at the latest version as it is")
			latest := MustSucceed(decoding.Decode(
				ctx,
				arcversions.Latest,
				msgpack.EncodedJSON{"arc_key": arcKey},
			))
			Expect(MustSucceed(latest.Normalize(ctx, db))).
				ToNot(HaveKeyWithValue("performance", "high"))
		})

		It("Should decode the record's fields with the given options", func(
			ctx SpecContext,
		) {
			arcKey := uuid.New()
			swap := json.WithUnmarshalers(json.UnmarshalFromFunc(
				func(dec *jsontext.Decoder, key *uuid.UUID) error {
					if _, err := dec.ReadToken(); err != nil {
						return err
					}
					*key = arcKey
					return nil
				},
			))
			decoded := MustSucceed(decoding.Decode(
				ctx,
				arcversions.Latest,
				msgpack.EncodedJSON{"arc_key": uuid.New().String()},
				swap,
			))
			reconcile = infallible(func(*arctask.Config) {})
			Expect(MustSucceed(decoded.Normalize(ctx, db))).
				To(HaveKeyWithValue("arc_key", arcKey.String()))
		})

		It("Should reject a version above the ladder's latest", func(ctx SpecContext) {
			Expect(decoding.Decode(
				ctx, arcversions.Latest+1, msgpack.EncodedJSON{},
			)).Error().To(MatchError(ContainSubstring(fmt.Sprintf(
				"this Core supports \"decode_test\" up to version %d, and the file "+
					"has version %d",
				arcversions.Latest,
				arcversions.Latest+1,
			))))
		})

		It("Should reject a legacy config the rewrite does not accept", func(
			ctx SpecContext,
		) {
			Expect(decoding.Decode(ctx, 0, msgpack.EncodedJSON{"broken": true})).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"decoding decode_test config: broken legacy config",
				)),
			))
		})

		It("Should reject data that does not decode at its version", func(
			ctx SpecContext,
		) {
			Expect(decoding.Decode(
				ctx, arcversions.Latest, msgpack.EncodedJSON{"arc_key": 12},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("decoding decode_test config")),
			))
		})
	})

	Describe("Format", func() {
		It("Should report the latest version and the links of the ladder", func() {
			Expect(svc.Format()).To(Equal(imex.Format{
				Type:    resource.TypeTask,
				Version: arcversions.Latest,
				Links:   []imex.Link{{Path: "arc_key", Type: resource.TypeArc}},
				Updates: true,
			}))
		})
	})
})

var _ = Describe("Registry", func() {
	var store config.Store
	BeforeEach(func(ctx SpecContext) {
		store = MustOpen(config.OpenService(
			ctx,
			config.ServiceConfig[arctask.Config, *arctask.Config]{
				DB:          db,
				Type:        testType,
				Ladder:      arcversions.ConfigLadder,
				SetEntryKey: (*arctask.Config).SetKey,
				PatchEntry:  (*arctask.Config).Patch,
				HashEntry:   (*arctask.Config).HashContent,
			},
		))
	})

	Describe("NewRegistry", func() {
		It("Should route each store by its type", func() {
			reg := MustSucceed(config.NewRegistry(store))
			Expect(reg.IsZero()).To(BeFalse())
			Expect(MustBeOK(reg.Store(testType))).To(BeIdenticalTo(store))
			Expect(reg.Types()).To(ConsistOf(testType))
		})

		It("Should reject two stores declaring the same type", func() {
			Expect(config.NewRegistry(store, store)).Error().
				To(MatchError(ContainSubstring("registered twice")))
		})
	})

	Describe("Store", func() {
		It("Should return false for an unclaimed type", func() {
			reg := MustSucceed(config.NewRegistry(store))
			_, ok := reg.Store("unclaimed")
			Expect(ok).To(BeFalse())
		})
	})

	Describe("IsZero", func() {
		It("Should report true for a never-constructed registry", func() {
			Expect(config.Registry{}.IsZero()).To(BeTrue())
		})
	})
})

// target is a record that the detach reference of the "With a detach reference" specs
// points at.
type target struct {
	Key  uuid.UUID
	Name string
}

func (t target) GorpKey() uuid.UUID { return t.Key }

const targetTable = "config_target"

// ownedTarget is a record that a target owns.
type ownedTarget struct {
	Key   uuid.UUID
	Owner uuid.UUID
}

func (t ownedTarget) GorpKey() uuid.UUID { return t.Key }

var _ = Describe("TableName", func() {
	It("Should name the table after the task type", func() {
		Expect(config.TableName("modbus_read")).To(Equal("modbus_read_config"))
	})
})

var _ = Describe("With a detach reference", func() {
	var (
		ldb     *gorp.DB
		targets *gorp.Table[uuid.UUID, *target]
	)
	reference := func() gorp.Reference[uuid.UUID, *arctask.Config] {
		return gorp.NewKeyReference(
			gorp.KeyReferenceConfig[uuid.UUID, *arctask.Config, uuid.UUID]{
				Name:     "arc_key",
				Table:    targetTable,
				OnDelete: gorp.Detach,
				Kind:     gorp.Use,
				Targets: func(c *arctask.Config) []uuid.UUID {
					if c.ArcKey == uuid.Nil() {
						return nil
					}
					return []uuid.UUID{c.ArcKey}
				},
				Detach: func(c *arctask.Config, _ uuid.UUID) { c.ArcKey = uuid.Nil() },
			},
		)
	}
	openService := func(
		ctx SpecContext,
		cfgs ...config.ServiceConfig[arctask.Config, *arctask.Config],
	) *config.Service[arctask.Config, *arctask.Config] {
		GinkgoHelper()
		return MustOpen(config.OpenService(
			ctx,
			append([]config.ServiceConfig[arctask.Config, *arctask.Config]{{
				DB:          ldb,
				Type:        testType,
				Ladder:      arcversions.ConfigLadder,
				SetEntryKey: (*arctask.Config).SetKey,
				PatchEntry:  (*arctask.Config).Patch,
				HashEntry:   (*arctask.Config).HashContent,
				References: []gorp.Reference[uuid.UUID, *arctask.Config]{
					reference(),
				},
			}}, cfgs...)...,
		))
	}
	createTarget := func(ctx SpecContext) target {
		GinkgoHelper()
		t := target{Key: uuid.New()}
		Expect(targets.NewCreate().Entry(&t).Exec(ctx, ldb)).To(Succeed())
		return t
	}
	BeforeEach(func(ctx SpecContext) {
		ldb = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(ldb.Run)
		targets = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *target]{
			DB:   ldb,
			Name: targetTable,
		}))
	})

	Describe("Normalize", func() {
		normalize := func(ctx SpecContext, arcKey uuid.UUID) msgpack.EncodedJSON {
			GinkgoHelper()
			return MustSucceed(MustSucceed(openService(ctx).Decode(
				ctx,
				arcversions.Latest,
				msgpack.EncodedJSON{"arc_key": arcKey.String()},
			)).Normalize(ctx, ldb))
		}

		It(
			"Should zero a reference whose target does not exist",
			func(ctx SpecContext) {
				Expect(
					normalize(ctx, uuid.New())["arc_key"],
				).To(Equal(uuid.Nil().String()))
			},
		)

		It("Should keep a reference whose target exists", func(ctx SpecContext) {
			t := createTarget(ctx)
			Expect(normalize(ctx, t.Key)["arc_key"]).To(Equal(t.Key.String()))
		})

		It("Should drop a reference with no target after the steps that read it", func(
			ctx SpecContext,
		) {
			var read []uuid.UUID
			svc := openService(
				ctx,
				config.ServiceConfig[arctask.Config, *arctask.Config]{
					MigrateEntry: func(
						_ context.Context,
						_ gorp.Tx,
						_ msgpack.EncodedJSON,
						c *arctask.Config,
					) error {
						read = append(read, c.ArcKey)
						return nil
					},
					ImportEntry: func(
						_ context.Context,
						_ gorp.Tx,
						_ string,
						_ imex.ImportOptions,
						_ bool,
						c *arctask.Config,
					) error {
						read = append(read, c.ArcKey)
						return nil
					},
				},
			)
			key := uuid.New()
			older := func() config.Decoded {
				GinkgoHelper()
				return MustSucceed(svc.Decode(
					ctx,
					arcversions.ConfigLadder.First-1,
					msgpack.EncodedJSON{"arc_key": key.String()},
				))
			}
			dropped := HaveKeyWithValue("arc_key", uuid.Nil().String())
			Expect(older().Normalize(ctx, ldb)).To(dropped)
			Expect(
				older().Import(ctx, ldb, "Tank farm", imex.ImportOptions{}),
			).To(dropped)
			Expect(read).To(HaveExactElements(key, key, key))
		})

		It("Should return the error of a move after an older entry migrates", func(
			ctx SpecContext,
		) {
			read := channel.Key(1)
			migrated := false
			svc := openService(
				ctx,
				config.ServiceConfig[arctask.Config, *arctask.Config]{
					MigrateEntry: func(
						context.Context,
						gorp.Tx,
						msgpack.EncodedJSON,
						*arctask.Config,
					) error {
						migrated = true
						return nil
					},
					InlineReads: func(*arctask.Config) []*channel.Key {
						return []*channel.Key{&read}
					},
				},
			)
			older := MustSucceed(svc.Decode(
				ctx, arcversions.ConfigLadder.First-1, msgpack.EncodedJSON{},
			))
			errMove := errors.New("no move")
			Expect(older.Import(ctx, ldb, "Tank farm", imex.ImportOptions{
				Move: func(
					context.Context, gorp.Tx, uint8, []gorp.Target,
				) (map[gorp.Target]gorp.Target, error) {
					return nil, errMove
				},
			})).Error().To(MatchError(errMove))
			Expect(migrated).To(BeTrue())
		})
	})

	Describe("Registry.DeviceChannels", func() {
		var (
			svc   *config.Service[arctask.Config, *arctask.Config]
			tasks *tasktestutil.Tasks
			reg   config.Registry
			// points holds the points of each config by the target that it names.
			points      map[uuid.UUID][]config.Point
			left, right resource.ID
		)
		// at returns a point for ch on device.
		at := func(device resource.ID, ch channel.Key) config.Point {
			return config.Point{Device: device, Channel: ch}
		}
		createDevice := func(ctx SpecContext) resource.ID {
			GinkgoHelper()
			return resource.ID{
				Type: targetTable,
				Key:  createTarget(ctx).Key.String(),
			}
		}
		// create stores a config that names device and has the points ps.
		create := func(ctx SpecContext, device resource.ID, ps ...config.Point) {
			GinkgoHelper()
			key := uuid.MustParse(device.Key)
			points[key] = append(points[key], ps...)
			MustSucceed(tasks.Create(
				ctx,
				svc,
				msgpack.EncodedJSON{"arc_key": device.Key},
			))
		}
		BeforeEach(func(ctx SpecContext) {
			points = make(map[uuid.UUID][]config.Point)
			svc = openService(
				ctx,
				config.ServiceConfig[arctask.Config, *arctask.Config]{
					Points: func(c *arctask.Config) []config.Point { return points[c.ArcKey] },
				},
			)
			tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
				DB:     ldb,
				Stores: []config.Store{svc},
			}))
			reg = MustSucceed(config.NewRegistry(svc))
			left, right = createDevice(ctx), createDevice(ctx)
		})

		It("Should return the channels of the points on the devices, once each", func(
			ctx SpecContext,
		) {
			create(ctx, left, at(left, 1), at(left, 2), at(left, 1), at(right, 3))
			create(ctx, right, at(right, 1), at(right, 4))
			Expect(reg.DeviceChannels(ctx, ldb, ldb, []resource.ID{left})).
				To(ConsistOf(channel.Key(1), channel.Key(2)))
			Expect(reg.DeviceChannels(ctx, ldb, ldb, []resource.ID{left, right})).
				To(ConsistOf(channel.Key(1), channel.Key(2), channel.Key(4)))
		})

		It("Should count a skipped point and leave out a point with no channel", func(
			ctx SpecContext,
		) {
			create(
				ctx,
				left,
				config.Point{Device: left, Channel: 1, Disabled: true},
				at(left, 0),
			)
			Expect(reg.DeviceChannels(ctx, ldb, ldb, []resource.ID{left})).
				To(ConsistOf(channel.Key(1)))
		})

		It("Should read the configs that the snapshot holds", func(ctx SpecContext) {
			create(ctx, left, at(left, 1))
			tx := DeferClose(ldb.OpenTx())
			Expect(targets.NewDelete().
				Where(gorp.MatchKeys[uuid.UUID, *target](uuid.MustParse(left.Key))).
				Exec(ctx, tx)).To(Succeed())
			Expect(reg.DeviceChannels(ctx, ldb, tx, []resource.ID{left})).To(BeEmpty())
			Expect(reg.DeviceChannels(ctx, ldb, ldb, []resource.ID{left})).
				To(ConsistOf(channel.Key(1)))
		})

		It("Should return none for a device that no config names, or for no device",
			func(ctx SpecContext) {
				create(ctx, left, at(left, 1))
				Expect(reg.DeviceChannels(ctx, ldb, ldb, []resource.ID{right})).
					To(BeEmpty())
				Expect(reg.DeviceChannels(ctx, ldb, ldb, nil)).To(BeEmpty())
			},
		)
	})

	Describe("OnRewrite", func() {
		var (
			svc   *config.Service[arctask.Config, *arctask.Config]
			tasks *tasktestutil.Tasks
			t     target
			key   uuid.UUID
		)
		BeforeEach(func(ctx SpecContext) {
			svc = openService(ctx)
			tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
				DB:     ldb,
				Stores: []config.Store{svc},
			}))
			t = createTarget(ctx)
			key = MustSucceed(tasks.Create(ctx, svc, msgpack.EncodedJSON{
				"arc_key": t.Key.String(),
			}))
		})
		deleteTarget := func(ctx SpecContext, tx gorp.Tx) error {
			return targets.NewDelete().
				Where(gorp.MatchKeys[uuid.UUID, *target](t.Key)).
				Exec(ctx, tx)
		}
		configHash := func(ctx SpecContext, tx gorp.Tx) string {
			GinkgoHelper()
			var res task.Task
			Expect(tasks.NewRetrieve().
				Where(task.MatchKeys(key)).
				Entry(&res).
				Exec(ctx, tx)).To(Succeed())
			return res.ConfigHash
		}

		It(
			"Should run the hook in the delete's transaction after the detach",
			func(ctx SpecContext) {
				var (
					detached []uuid.UUID
					arcKeys  []any
				)
				svc.SetHooks(config.Hooks{
					OnRewrite: func(ctx context.Context, tx gorp.Tx, k uuid.UUID) error {
						detached = append(detached, k)
						arcKeys = append(
							arcKeys,
							MustSucceed(svc.Read(ctx, tx, k))["arc_key"],
						)
						return nil
					},
				})
				Expect(deleteTarget(ctx, ldb)).To(Succeed())
				Expect(detached).To(Equal([]uuid.UUID{key}))
				Expect(arcKeys).To(Equal([]any{uuid.Nil().String()}))
			},
		)

		It("Should fail the delete when the hook fails", func(ctx SpecContext) {
			svc.SetHooks(config.Hooks{
				OnRewrite: func(context.Context, gorp.Tx, uuid.UUID) error {
					return errors.New("hook failed")
				},
			})
			Expect(deleteTarget(ctx, ldb)).To(MatchError("hook failed"))
			Expect(targets.NewRetrieve().
				Where(gorp.MatchKeys[uuid.UUID, *target](t.Key)).
				Exists(ctx, ldb)).To(BeTrue())
		})

		It(
			"Should let the task service store the new config hash in the delete's "+
				"transaction",
			func(ctx SpecContext) {
				before := configHash(ctx, ldb)
				tx := DeferClose(ldb.OpenTx())
				Expect(deleteTarget(ctx, tx)).To(Succeed())
				Expect(configHash(ctx, tx)).ToNot(Equal(before))
				Expect(configHash(ctx, ldb)).To(Equal(before))
			},
		)
	})

	Describe("LinksAnyOwner", func() {
		DescribeTable(
			"Should say whether a record can use a target that another record owns",
			func(ctx SpecContext, linksAny bool, stores OmegaMatcher) {
				const table = "config_owned_target"
				owned := MustOpen(gorp.OpenTable(
					ctx,
					gorp.TableConfig[uuid.UUID, *ownedTarget]{
						DB:   ldb,
						Name: table,
						References: []gorp.Reference[uuid.UUID, *ownedTarget]{
							gorp.NewKeyReference(gorp.KeyReferenceConfig[
								uuid.UUID, *ownedTarget, uuid.UUID,
							]{
								Name:     "owner",
								Table:    targetTable,
								OnDelete: gorp.Cascade,
								Kind:     gorp.Place,
								Owner:    true,
								Targets: func(t *ownedTarget) []uuid.UUID {
									return []uuid.UUID{t.Owner}
								},
							}),
						},
					},
				))
				t := ownedTarget{Key: uuid.New(), Owner: createTarget(ctx).Key}
				Expect(owned.NewCreate().Entry(&t).Exec(ctx, ldb)).To(Succeed())
				svc := openService(
					ctx,
					config.ServiceConfig[arctask.Config, *arctask.Config]{
						LinksAnyOwner: linksAny,
						References: []gorp.Reference[uuid.UUID, *arctask.Config]{
							gorp.NewKeyReference(gorp.KeyReferenceConfig[
								uuid.UUID, *arctask.Config, uuid.UUID,
							]{
								Name:     "arc_key",
								Table:    table,
								OnDelete: gorp.Restrict,
								Kind:     gorp.Use,
								Targets: func(c *arctask.Config) []uuid.UUID {
									return []uuid.UUID{c.ArcKey}
								},
							}),
						},
					},
				)
				tasks := MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
					DB:     ldb,
					Stores: []config.Store{svc},
				}))
				Expect(tasks.Create(ctx, svc, msgpack.EncodedJSON{
					"arc_key": t.Key.String(),
				})).Error().To(stores)
			},
			Entry(
				"by default",
				false,
				MatchError(ContainSubstring("cannot reference")),
			),
			Entry("with it", true, Succeed()),
		)
	})

	Describe("HashReferences", func() {
		var (
			svc   *config.Service[arctask.Config, *arctask.Config]
			tasks *tasktestutil.Tasks
			t     target
			key   uuid.UUID
		)
		setTarget := func(ctx SpecContext, name string) {
			GinkgoHelper()
			t.Name = name
			Expect(targets.NewCreate().Entry(&t).Exec(ctx, ldb)).To(Succeed())
		}
		BeforeEach(func(ctx SpecContext) {
			svc = MustOpen(config.OpenService(
				ctx,
				config.ServiceConfig[arctask.Config, *arctask.Config]{
					DB:          ldb,
					Type:        testType,
					Ladder:      arcversions.ConfigLadder,
					SetEntryKey: (*arctask.Config).SetKey,
					PatchEntry:  (*arctask.Config).Patch,
					HashEntry:   (*arctask.Config).HashContent,
					References: []gorp.Reference[uuid.UUID, *arctask.Config]{
						reference(),
					},
					HashedTables: []string{targetTable},
					HashReferences: func(
						ctx context.Context,
						snap gorp.Snapshot,
						c *arctask.Config,
						h *content.Hash,
					) error {
						var used target
						if err := gorp.BindValue(targets.NewRetrieve().
							Where(gorp.MatchKeys[uuid.UUID, *target](c.ArcKey)), &used).
							Exec(ctx, snap); err != nil {
							return err
						}
						h.String(used.Name)
						return nil
					},
					CheckReferences: func(
						ctx context.Context,
						snap gorp.Snapshot,
						c *arctask.Config,
					) error {
						var used target
						if err := gorp.BindValue(targets.NewRetrieve().
							Where(gorp.MatchKeys[uuid.UUID, *target](c.ArcKey)), &used).
							Exec(ctx, snap); err != nil {
							return err
						}
						if used.Name == "broken" {
							return errors.Wrap(
								validate.ErrValidation,
								"target is broken",
							)
						}
						return nil
					},
					CheckUnits: func(
						ctx context.Context,
						snap gorp.Snapshot,
						c *arctask.Config,
					) error {
						var used target
						if err := gorp.BindValue(targets.NewRetrieve().
							Where(gorp.MatchKeys[uuid.UUID, *target](c.ArcKey)), &used).
							Exec(ctx, snap); err != nil {
							return err
						}
						if used.Name == "other unit" {
							return validate.Errorf("target takes another unit")
						}
						return nil
					},
					DetachReferences: func(
						ctx context.Context,
						snap gorp.Snapshot,
						c *arctask.Config,
					) (bool, error) {
						var used target
						if err := gorp.BindValue(targets.NewRetrieve().
							Where(gorp.MatchKeys[uuid.UUID, *target](c.ArcKey)), &used).
							Exec(ctx, snap); err != nil {
							return false, err
						}
						if used.Name != "detach" ||
							c.Performance == arctask.PerformanceHigh {
							return false, nil
						}
						c.Performance = arctask.PerformanceHigh
						return true, nil
					},
				},
			))
			tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
				DB:     ldb,
				Stores: []config.Store{svc},
			}))
			t = target{Key: uuid.New()}
			setTarget(ctx, "a")
			key = MustSucceed(tasks.Create(ctx, svc, msgpack.EncodedJSON{
				"arc_key": t.Key.String(),
			}))
		})

		It("Should cover the content of a used record in the hash", func(
			ctx SpecContext,
		) {
			before := MustSucceed(svc.Hash(ctx, ldb, key))
			setTarget(ctx, "b")
			Expect(MustSucceed(svc.Hash(ctx, ldb, key))).ToNot(Equal(before))
			setTarget(ctx, "a")
			Expect(MustSucceed(svc.Hash(ctx, ldb, key))).To(Equal(before))
		})

		It(
			"Should run the target hook in the write's transaction with the key of "+
				"the record",
			func(ctx SpecContext) {
				var (
					set    []uuid.UUID
					hashes []string
				)
				svc.SetHooks(config.Hooks{
					OnTargetSet: func(ctx context.Context, tx gorp.Tx, k uuid.UUID) error {
						set = append(set, k)
						hashes = append(hashes, MustSucceed(svc.Hash(ctx, tx, k)))
						return nil
					},
				})
				before := MustSucceed(svc.Hash(ctx, ldb, key))
				setTarget(ctx, "b")
				Expect(set).To(Equal([]uuid.UUID{key}))
				Expect(hashes).To(HaveExactElements(Not(Equal(before))))
			},
		)

		It("Should take its hooks while a record that it uses changes", func(
			ctx SpecContext,
		) {
			var wg sync.WaitGroup
			wg.Go(func() {
				defer GinkgoRecover()
				setTarget(ctx, "b")
			})
			svc.SetHooks(config.Hooks{
				OnTargetSet: func(context.Context, gorp.Tx, uuid.UUID) error {
					return nil
				},
			})
			wg.Wait()
		})

		It("Should fail the write when the target hook fails", func(ctx SpecContext) {
			svc.SetHooks(config.Hooks{
				OnTargetSet: func(context.Context, gorp.Tx, uuid.UUID) error {
					return errors.New("hook failed")
				},
			})
			t.Name = "b"
			Expect(targets.NewCreate().Entry(&t).Exec(ctx, ldb)).
				To(MatchError("hook failed"))
		})

		Describe("Check", func() {
			It("Should succeed when the record fits what it references", func(
				ctx SpecContext,
			) {
				Expect(svc.Check(ctx, ldb, key)).To(Succeed())
			})

			It("Should return the error of the check references hook", func(
				ctx SpecContext,
			) {
				svc.SetHooks(config.Hooks{
					OnTargetSet: func(context.Context, gorp.Tx, uuid.UUID) error {
						return nil
					},
				})
				setTarget(ctx, "broken")
				Expect(svc.Check(ctx, ldb, key)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("target is broken")),
				))
			})

			It(
				"Should return the error of the check units hook, with which a task can "+
					"start",
				func(ctx SpecContext) {
					svc.SetHooks(config.Hooks{
						OnTargetSet: func(context.Context, gorp.Tx, uuid.UUID) error {
							return nil
						},
					})
					setTarget(ctx, "other unit")
					Expect(svc.Check(ctx, ldb, key)).To(SatisfyAll(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("target takes another unit")),
					))
					Expect(svc.CheckStart(ctx, ldb, key)).To(Succeed())
					setTarget(ctx, "broken")
					Expect(svc.CheckStart(ctx, ldb, key)).
						To(MatchError(ContainSubstring("target is broken")))
				},
			)

			It("Should return not found for a key with no record", func(
				ctx SpecContext,
			) {
				Expect(svc.Check(ctx, ldb, uuid.New())).
					To(MatchError(query.ErrNotFound))
			})
		})

		Describe("Prepare and Edit", func() {
			BeforeEach(func() {
				svc.SetHooks(config.Hooks{
					OnTargetSet: func(context.Context, gorp.Tx, uuid.UUID) error {
						return nil
					},
				})
			})

			It("Should not run the detach hook when it prepares a new record", func(
				ctx SpecContext,
			) {
				setTarget(ctx, "detach")
				rec := MustSucceed(svc.Prepare(ctx, ldb, key, "", msgpack.EncodedJSON{
					"arc_key": t.Key.String(),
				}))
				Expect(MustSucceed(rec.Data())).
					To(HaveKeyWithValue("performance", "auto"))
			})

			It("Should store a created task with the parts that the hook would remove",
				func(ctx SpecContext) {
					setTarget(ctx, "detach")
					created := MustSucceed(tasks.Create(ctx, svc, msgpack.EncodedJSON{
						"arc_key": t.Key.String(),
					}))
					Expect(MustSucceed(svc.Read(ctx, ldb, created))).
						To(HaveKeyWithValue("performance", "auto"))
				},
			)

			DescribeTable("Should report a change when the detach hook removes a part",
				func(ctx SpecContext, name string, changed bool, performance string) {
					setTarget(ctx, name)
					rec, edited := MustSucceed2(svc.Edit(ctx, ldb, key, "", nil))
					Expect(edited).To(Equal(changed))
					Expect(MustSucceed(rec.Data())).
						To(HaveKeyWithValue("performance", performance))
				},
				Entry("for a target that the hook detaches", "detach", true, "high"),
				Entry("for a target that the hook keeps", "b", false, "auto"),
			)
		})

		Describe("Detach", func() {
			// detach runs Detach on key in a transaction of its own.
			detach := func(ctx context.Context, key uuid.UUID) (bool, error) {
				var detached bool
				err := ldb.WithTx(ctx, func(tx gorp.Tx) error {
					var err error
					detached, err = svc.Detach(ctx, tx, key)
					return err
				})
				return detached, err
			}
			BeforeEach(func() {
				svc.SetHooks(config.Hooks{
					OnTargetSet: func(context.Context, gorp.Tx, uuid.UUID) error {
						return nil
					},
				})
			})

			It("Should store the record without the parts that the hook removes",
				func(ctx SpecContext) {
					setTarget(ctx, "detach")
					Expect(detach(ctx, key)).To(BeTrue())
					Expect(MustSucceed(svc.Read(ctx, ldb, key))).
						To(HaveKeyWithValue("performance", "high"))
				},
			)

			It("Should leave a record that the hook does not change", func(
				ctx SpecContext,
			) {
				Expect(detach(ctx, key)).To(BeFalse())
				Expect(MustSucceed(svc.Read(ctx, ldb, key))).
					To(HaveKeyWithValue("performance", "auto"))
			})

			It("Should return not found for a key with no record", func(
				ctx SpecContext,
			) {
				Expect(detach(ctx, uuid.New())).Error().
					To(MatchError(query.ErrNotFound))
			})
		})
	})

	Describe("OpenService", func() {
		It(
			"Should drop missing targets from stored records when it opens",
			func(ctx SpecContext) {
				raw := MustOpen(
					gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *arctask.Config]{
						DB:   ldb,
						Name: config.TableName(testType),
					}),
				)
				stored := arctask.Config{ArcKey: uuid.New()}
				stored.SetKey(uuid.New())
				Expect(raw.NewCreate().Entry(&stored).Exec(ctx, ldb)).To(Succeed())
				Expect(raw.Close()).To(Succeed())
				svc := openService(ctx)
				Expect(MustSucceed(svc.Read(ctx, ldb, stored.GorpKey()))["arc_key"]).
					To(Equal(uuid.Nil().String()))
			},
		)
	})
})

var _ = Describe("Holders", func() {
	holders := config.NewHolders("arc_drift")

	It("Should return the task whose config record a target names", func() {
		key := uuid.New()
		id := MustBeOK(holders.TaskOf(gorp.NewTarget(config.TableName(testType), key)))
		Expect(id).To(Equal(task.ResourceID(key)))
	})

	It("Should return the task whose record in a named table a target names", func() {
		key := uuid.New()
		Expect(MustBeOK(holders.TaskOf(gorp.NewTarget("arc_drift", key)))).
			To(Equal(task.ResourceID(key)))
	})

	It("Should return false for a table whose records stand for no task", func() {
		_, ok := holders.TaskOf(gorp.NewTarget("task", uuid.New()))
		Expect(ok).To(BeFalse())
	})

	It("Should return the task of a config record as its record", func() {
		key := uuid.New()
		Expect(holders.RecordOf(gorp.NewTarget(config.TableName(testType), key))).
			To(Equal(task.ResourceID(key)))
	})

	It("Should return any other holder as itself", func() {
		key := uuid.New()
		Expect(holders.RecordOf(gorp.NewTarget("schematic", key))).To(Equal(
			resource.ID{Type: resource.TypeSchematic, Key: key.String()},
		))
	})
})

// infallible returns a reconcile hook that applies f and never fails.
func infallible(
	f func(*arctask.Config),
) func(context.Context, gorp.Tx, *arctask.Config) error {
	return func(_ context.Context, _ gorp.Tx, c *arctask.Config) error {
		f(c)
		return nil
	}
}
