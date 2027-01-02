// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

type chainEnum struct{ Key string }

func (e chainEnum) GorpKey() string { return e.Key }

type chainFormat struct {
	Key   string
	Enums []string
	Links []string
	Home  string
}

func (f chainFormat) GorpKey() string { return f.Key }

type chainJob struct {
	Key     string
	Formats []string
	Placed  string
}

func (j chainJob) GorpKey() string { return j.Key }

// keyRef returns a reference of kind named name to the table named table, whose targets
// are the keys that targets returns.
func keyRef[E gorp.Entry[string]](
	name, table string,
	kind gorp.LinkKind,
	targets func(E) []string,
) gorp.Reference[string, E] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[string, E, string]{
		Name:     name,
		Table:    table,
		OnDelete: gorp.Restrict,
		Kind:     kind,
		Targets:  targets,
	})
}

var _ = Describe("OnTargetSet through a chain of references", func() {
	var (
		db      *gorp.DB
		enums   *gorp.Table[string, *chainEnum]
		formats *gorp.Table[string, *chainFormat]
		jobs    *gorp.Table[string, *chainJob]
		// hooked holds "table:key" for each hook run, in order.
		hooked []string
		// hookErr is what each hook of the job table returns.
		hookErr error
		// formatWatched is true when the format table watches the enum table.
		formatWatched bool
	)
	openJobs := func(ctx SpecContext) {
		GinkgoHelper()
		jobs = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *chainJob]{
			DB:   db,
			Name: "job",
			References: []gorp.Reference[string, *chainJob]{
				keyRef("formats", "format", gorp.Use, func(j *chainJob) []string {
					return j.Formats
				}),
				keyRef("placed", "format", gorp.Place, func(j *chainJob) []string {
					if j.Placed == "" {
						return nil
					}
					return []string{j.Placed}
				}),
			},
			OnTargetSet: map[string]func(context.Context, gorp.Tx, *chainJob) error{
				"enum": func(_ context.Context, _ gorp.Tx, j *chainJob) error {
					hooked = append(hooked, "job:"+j.Key)
					return hookErr
				},
			},
		}))
	}
	createEnum := func(ctx SpecContext, key string) {
		GinkgoHelper()
		Expect(enums.NewCreate().Entry(&chainEnum{Key: key}).Exec(ctx, db)).
			To(Succeed())
	}
	createFormat := func(ctx SpecContext, f *chainFormat) {
		GinkgoHelper()
		Expect(formats.NewCreate().Entry(f).Exec(ctx, db)).To(Succeed())
	}
	createJob := func(ctx SpecContext, j *chainJob) {
		GinkgoHelper()
		Expect(jobs.NewCreate().Entry(j).Exec(ctx, db)).To(Succeed())
	}
	// setEnum writes the enum "e1" again and returns the hooks it ran.
	setEnum := func(ctx SpecContext) []string {
		GinkgoHelper()
		hooked = nil
		createEnum(ctx, "e1")
		return hooked
	}
	BeforeEach(func() { formatWatched, hookErr = false, nil })
	JustBeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		enums = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *chainEnum]{
			DB:   db,
			Name: "enum",
		}))
		formatHooks := map[string]func(context.Context, gorp.Tx, *chainFormat) error{}
		if formatWatched {
			formatHooks["enum"] = func(_ context.Context, _ gorp.Tx, f *chainFormat) error {
				hooked = append(hooked, "format:"+f.Key)
				return nil
			}
		}
		formats = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *chainFormat]{
			DB:   db,
			Name: "format",
			References: []gorp.Reference[string, *chainFormat]{
				keyRef("enums", "enum", gorp.Use, func(f *chainFormat) []string {
					return f.Enums
				}),
				keyRef("links", "format", gorp.Use, func(f *chainFormat) []string {
					return f.Links
				}),
				keyRef("home", "enum", gorp.Place, func(f *chainFormat) []string {
					if f.Home == "" {
						return nil
					}
					return []string{f.Home}
				}),
			},
			OnTargetSet: formatHooks,
		}))
		openJobs(ctx)
		createEnum(ctx, "e1")
	})

	It("Should run the hook of an entry that holds the target through another entry",
		func(ctx SpecContext) {
			createFormat(ctx, &chainFormat{Key: "f1", Enums: []string{"e1"}})
			createJob(ctx, &chainJob{Key: "j1", Formats: []string{"f1"}})
			Expect(setEnum(ctx)).To(Equal([]string{"job:j1"}))
		})

	It("Should run the hook of an entry that holds the target through two paths once",
		func(ctx SpecContext) {
			createFormat(ctx, &chainFormat{Key: "f1", Enums: []string{"e1"}})
			createFormat(ctx, &chainFormat{Key: "f2", Enums: []string{"e1"}})
			createJob(ctx, &chainJob{Key: "j1", Formats: []string{"f1", "f2"}})
			Expect(setEnum(ctx)).To(Equal([]string{"job:j1"}))
		})

	It("Should run the hook of an entry that uses an entry placed in the target", func(
		ctx SpecContext,
	) {
		createFormat(ctx, &chainFormat{Key: "f1", Home: "e1"})
		createJob(ctx, &chainJob{Key: "j1", Formats: []string{"f1"}})
		Expect(setEnum(ctx)).To(Equal([]string{"job:j1"}))
	})

	DescribeTable(
		"Should not run the hook of an entry that is only placed in the chain",
		func(ctx SpecContext, format chainFormat) {
			format.Key = "f1"
			createFormat(ctx, &format)
			createJob(ctx, &chainJob{Key: "j1", Placed: "f1"})
			Expect(setEnum(ctx)).To(BeEmpty())
		},
		Entry("in an entry that uses the target", chainFormat{Enums: []string{"e1"}}),
		Entry("in an entry placed in the target", chainFormat{Home: "e1"}),
	)

	It(
		"Should run the hook once of an entry placed in one chain that uses a longer one",
		func(ctx SpecContext) {
			createFormat(ctx, &chainFormat{Key: "f1", Enums: []string{"e1"}})
			createFormat(ctx, &chainFormat{Key: "f2", Links: []string{"f1"}})
			createJob(ctx, &chainJob{
				Key:     "j1",
				Formats: []string{"f2"},
				Placed:  "f1",
			})
			Expect(setEnum(ctx)).To(Equal([]string{"job:j1"}))
		},
	)

	It("Should follow the tables that are open at each write", func(ctx SpecContext) {
		createFormat(ctx, &chainFormat{Key: "f1", Enums: []string{"e1"}})
		createJob(ctx, &chainJob{Key: "j1", Formats: []string{"f1"}})
		Expect(setEnum(ctx)).To(Equal([]string{"job:j1"}))
		Expect(jobs.Close()).To(Succeed())
		Expect(setEnum(ctx)).To(BeEmpty())
		openJobs(ctx)
		Expect(setEnum(ctx)).To(Equal([]string{"job:j1"}))
	})

	Describe("HoldTargetHooks", func() {
		// setEnums writes the enums with the given keys through tx.
		setEnums := func(ctx SpecContext, tx gorp.Tx, keys ...string) {
			GinkgoHelper()
			for _, key := range keys {
				Expect(enums.NewCreate().Entry(&chainEnum{Key: key}).Exec(ctx, tx)).
					To(Succeed())
			}
		}
		JustBeforeEach(func(ctx SpecContext) {
			createEnum(ctx, "e2")
			createFormat(ctx, &chainFormat{Key: "f1", Enums: []string{"e1", "e2"}})
			createFormat(ctx, &chainFormat{Key: "f2", Enums: []string{"e2"}})
			createJob(ctx, &chainJob{Key: "j1", Formats: []string{"f1"}})
			createJob(ctx, &chainJob{Key: "j2", Formats: []string{"f2"}})
			hooked = nil
		})

		It("Should run the hook of each entry once, after the function", func(
			ctx SpecContext,
		) {
			tx := DeferClose(db.OpenTx())
			Expect(gorp.HoldTargetHooks(ctx, tx, func() error {
				setEnums(ctx, tx, "e1", "e2", "e1")
				Expect(hooked).To(BeEmpty())
				return nil
			})).To(Succeed())
			Expect(hooked).To(Equal([]string{"job:j1", "job:j2"}))
			setEnums(ctx, tx, "e1", "e1")
			Expect(hooked).To(Equal([]string{"job:j1", "job:j2", "job:j1", "job:j1"}))
		})

		It("Should run the hooks of a call inside another after the outer one", func(
			ctx SpecContext,
		) {
			tx := DeferClose(db.OpenTx())
			Expect(gorp.HoldTargetHooks(ctx, tx, func() error {
				Expect(gorp.HoldTargetHooks(ctx, tx, func() error {
					setEnums(ctx, tx, "e1")
					return nil
				})).To(Succeed())
				Expect(hooked).To(BeEmpty())
				setEnums(ctx, tx, "e1")
				return nil
			})).To(Succeed())
			Expect(hooked).To(Equal([]string{"job:j1"}))
		})

		It("Should run no hook of an entry that the function deletes", func(
			ctx SpecContext,
		) {
			tx := DeferClose(db.OpenTx())
			Expect(gorp.HoldTargetHooks(ctx, tx, func() error {
				setEnums(ctx, tx, "e2")
				return jobs.NewDelete().
					Where(gorp.MatchKeys[string, *chainJob]("j1")).
					Exec(ctx, tx)
			})).To(Succeed())
			Expect(hooked).To(Equal([]string{"job:j2"}))
		})

		It("Should run no hook when the function fails, and hold no later one", func(
			ctx SpecContext,
		) {
			tx := DeferClose(db.OpenTx())
			failed := errors.New("failed")
			Expect(gorp.HoldTargetHooks(ctx, tx, func() error {
				setEnums(ctx, tx, "e2")
				return failed
			})).To(MatchError(failed))
			Expect(hooked).To(BeEmpty())
			setEnums(ctx, tx, "e1")
			Expect(hooked).To(Equal([]string{"job:j1"}))
		})

		It("Should return the error of a hook", func(ctx SpecContext) {
			hookErr = errors.New("hook failed")
			tx := DeferClose(db.OpenTx())
			Expect(gorp.HoldTargetHooks(ctx, tx, func() error {
				setEnums(ctx, tx, "e2")
				return nil
			})).To(MatchError(hookErr))
			Expect(hooked).To(Equal([]string{"job:j1"}))
		})

		It("Should panic for a DB", func(ctx SpecContext) {
			Expect(func() {
				Expect(gorp.HoldTargetHooks(ctx, db, func() error { return nil })).
					To(Succeed())
			}).To(PanicWith(ContainSubstring("needs a transaction")))
		})
	})

	Context("When the format table watches the enum table", func() {
		BeforeEach(func() { formatWatched = true })

		It("Should run the hooks of nearer holders first", func(ctx SpecContext) {
			createFormat(ctx, &chainFormat{Key: "f1", Enums: []string{"e1"}})
			createJob(ctx, &chainJob{Key: "j1", Formats: []string{"f1"}})
			Expect(setEnum(ctx)).To(Equal([]string{"format:f1", "job:j1"}))
		})

		It("Should pass through an entry placed in the target with no hook", func(
			ctx SpecContext,
		) {
			createFormat(ctx, &chainFormat{Key: "f1", Home: "e1"})
			createJob(ctx, &chainJob{Key: "j1", Formats: []string{"f1"}})
			Expect(setEnum(ctx)).To(Equal([]string{"job:j1"}))
		})

		It("Should run each hook once through a cycle of Use references", func(
			ctx SpecContext,
		) {
			createFormat(ctx, &chainFormat{Key: "f2"})
			createFormat(ctx, &chainFormat{
				Key:   "f1",
				Enums: []string{"e1"},
				Links: []string{"f2"},
			})
			createFormat(ctx, &chainFormat{Key: "f2", Links: []string{"f1"}})
			Expect(setEnum(ctx)).To(Equal([]string{"format:f1", "format:f2"}))
		})
	})
})

type hookTarget struct{ Key string }

func (t hookTarget) GorpKey() string { return t.Key }

type hookHolderA struct {
	Key    string
	Target string
}

func (h hookHolderA) GorpKey() string { return h.Key }

type hookHolderB struct {
	Key    string
	Target string
}

func (h hookHolderB) GorpKey() string { return h.Key }

// openBreakerHolder opens a table of E, named name, whose entries use a target and
// whose hook records the key of each entry it runs for.
func openBreakerHolder[E gorp.Entry[string]](
	ctx SpecContext,
	db *gorp.DB,
	name string,
	targetOf func(E) string,
	ran *[]string,
) *gorp.Table[string, E] {
	GinkgoHelper()
	ref := gorp.NewKeyReference(gorp.KeyReferenceConfig[string, E, string]{
		Name:     "target",
		Table:    "hook_target",
		OnDelete: gorp.Restrict,
		Kind:     gorp.Use,
		Targets: func(e E) []string {
			if t := targetOf(e); t != "" {
				return []string{t}
			}
			return nil
		},
	})
	return MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, E]{
		DB:         db,
		Name:       name,
		References: []gorp.Reference[string, E]{ref},
		OnTargetSet: map[string]func(context.Context, gorp.Tx, E) error{
			"hook_target": func(_ context.Context, _ gorp.Tx, e E) error {
				*ran = append(*ran, e.GorpKey())
				return nil
			},
		},
	}))
}

var _ = Describe("OnTargetSet across two holder tables", func() {
	It("Should run the hook of a later table when an earlier one holds no entry", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		targets := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *hookTarget]{
			DB:   db,
			Name: "hook_target",
		}))
		var ran []string
		openBreakerHolder(
			ctx, db, "hook_a",
			func(h *hookHolderA) string { return h.Target },
			&ran,
		)
		holdersB := openBreakerHolder(
			ctx, db, "hook_b",
			func(h *hookHolderB) string { return h.Target },
			&ran,
		)
		Expect(targets.NewCreate().Entry(&hookTarget{Key: "t1"}).Exec(ctx, db)).
			To(Succeed())
		Expect(holdersB.NewCreate().
			Entry(&hookHolderB{Key: "b1", Target: "t1"}).
			Exec(ctx, db)).To(Succeed())
		ran = nil
		Expect(targets.NewCreate().Entry(&hookTarget{Key: "t1"}).Exec(ctx, db)).
			To(Succeed())
		Expect(ran).To(ConsistOf("b1"))
	})
})
