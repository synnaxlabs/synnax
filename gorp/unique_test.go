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
	"sync"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

type uniqueSibling struct{ Parent, Name string }

type uniqueItem struct {
	Key    uint32
	Folder string
	Name   string
	// Exempt entries hold no value.
	Exempt bool
}

func (i uniqueItem) GorpKey() uint32 { return i.Key }

type uniqueFolder struct {
	Key    string
	Parent string
	Name   string
}

func (f uniqueFolder) GorpKey() string { return f.Key }

const uniqueSpaceName = "namespace.item"

func newItemIndex() *gorp.UniqueIndex[uint32, *uniqueItem, uniqueSibling] {
	return gorp.NewUniqueIndex(
		"sibling",
		uniqueSpaceName,
		func(i *uniqueItem) (uniqueSibling, bool) {
			return uniqueSibling{Parent: i.Folder, Name: i.Name}, !i.Exempt
		},
	)
}

func newFolderIndex() *gorp.UniqueIndex[string, *uniqueFolder, uniqueSibling] {
	return gorp.NewUniqueIndex(
		"sibling",
		uniqueSpaceName,
		func(f *uniqueFolder) (uniqueSibling, bool) {
			return uniqueSibling{Parent: f.Parent, Name: f.Name}, true
		},
	)
}

func newItemFolderRef() *gorp.KeyReference[uint32, *uniqueItem, string] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[uint32, *uniqueItem, string]{
		Name:     "folder",
		Table:    "folder",
		OnDelete: gorp.Detach,
		Kind:     gorp.Place,
		Targets: func(i *uniqueItem) []string {
			if i.Folder == "" {
				return nil
			}
			return []string{i.Folder}
		},
		Detach: func(i *uniqueItem, _ string) { i.Folder = "" },
	})
}

// expectClash expects err to be the UniqueError of a write of name at the top, whose
// value holder holds.
func expectClash(err error, holder gorp.Target, name string) {
	GinkgoHelper()
	Expect(err).To(MatchError(query.ErrUniqueViolation))
	var clash gorp.UniqueError
	Expect(errors.As(err, &clash)).To(BeTrue())
	Expect(clash).To(Equal(gorp.UniqueError{
		Space:  uniqueSpaceName,
		Holder: holder,
		Value:  uniqueSibling{Name: name},
	}))
}

var _ = Describe("UniqueIndex", func() {
	var (
		db      *gorp.DB
		items   *gorp.Table[uint32, *uniqueItem]
		folders *gorp.Table[string, *uniqueFolder]
		openDB  = func() {
			GinkgoHelper()
			db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
			StartRun(db.Run)
		}
		openFolders = func(ctx SpecContext) {
			GinkgoHelper()
			folders = MustOpen(
				gorp.OpenTable(ctx, gorp.TableConfig[string, *uniqueFolder]{
					DB:      db,
					Name:    "folder",
					Indexes: []gorp.Index[string, *uniqueFolder]{newFolderIndex()},
				}),
			)
		}
		openItems = func(ctx SpecContext) {
			GinkgoHelper()
			items = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *uniqueItem]{
				DB:         db,
				Name:       "item",
				Indexes:    []gorp.Index[uint32, *uniqueItem]{newItemIndex()},
				References: []gorp.Reference[uint32, *uniqueItem]{newItemFolderRef()},
			}))
		}
		createItem = func(ctx context.Context, tx gorp.Tx, i *uniqueItem) error {
			return items.NewCreate().Entry(i).Exec(ctx, tx)
		}
		createFolder = func(ctx context.Context, tx gorp.Tx, f *uniqueFolder) error {
			return folders.NewCreate().Entry(f).Exec(ctx, tx)
		}
		itemTarget = func(k uint32) gorp.Target { return gorp.NewTarget("item", k) }
	)

	Describe("One table", func() {
		BeforeEach(func(ctx SpecContext) {
			openDB()
			openFolders(ctx)
			openItems(ctx)
		})

		It("Should refuse a second entry with the same value", func(ctx SpecContext) {
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt"})).To(Succeed())
			expectClash(
				createItem(ctx, db, &uniqueItem{Key: 2, Name: "pt"}),
				itemTarget(1),
				"pt",
			)
		})

		It("Should allow the same name under two parents", func(ctx SpecContext) {
			Expect(createFolder(ctx, db, &uniqueFolder{Key: "a", Name: "a"})).
				To(Succeed())
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt"})).To(Succeed())
			Expect(createItem(ctx, db, &uniqueItem{Key: 2, Folder: "a", Name: "pt"})).
				To(Succeed())
		})

		It("Should let an entry write the value it holds", func(ctx SpecContext) {
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt"})).To(Succeed())
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt"})).To(Succeed())
		})

		It("Should see a value staged in the same transaction", func(ctx SpecContext) {
			err := db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := createItem(
					ctx,
					tx,
					&uniqueItem{Key: 1, Name: "pt"},
				); err != nil {
					return err
				}
				return createItem(ctx, tx, &uniqueItem{Key: 2, Name: "pt"})
			})
			expectClash(err, itemTarget(1), "pt")
			Expect(items.NewRetrieve().Count(ctx, db)).To(BeZero())
		})

		It("Should free a value when its entry is deleted", func(ctx SpecContext) {
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt"})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := items.NewDelete().
					Where(gorp.MatchKeys[uint32, *uniqueItem](1)).
					Exec(ctx, tx); err != nil {
					return err
				}
				return createItem(ctx, tx, &uniqueItem{Key: 2, Name: "pt"})
			})).To(Succeed())
			expectClash(
				createItem(ctx, db, &uniqueItem{Key: 3, Name: "pt"}),
				itemTarget(2),
				"pt",
			)
		})

		It("Should free the old value of a changed entry", func(ctx SpecContext) {
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt"})).To(Succeed())
			Expect(items.NewUpdate().
				Where(gorp.MatchKeys[uint32, *uniqueItem](1)).
				Change(func(_ gorp.Context, i *uniqueItem) *uniqueItem {
					i.Name = "pt_2"
					return i
				}).
				Exec(ctx, db)).To(Succeed())
			Expect(createItem(ctx, db, &uniqueItem{Key: 2, Name: "pt"})).To(Succeed())
			expectClash(
				createItem(ctx, db, &uniqueItem{Key: 3, Name: "pt_2"}),
				itemTarget(1),
				"pt_2",
			)
		})

		It("Should keep the value of a write that fails", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := createItem(
					ctx,
					tx,
					&uniqueItem{Key: 1, Name: "pt"},
				); err != nil {
					return err
				}
				return errors.New("abort")
			})).To(MatchError("abort"))
			Expect(createItem(ctx, db, &uniqueItem{Key: 2, Name: "pt"})).To(Succeed())
		})

		It("Should never check an exempt entry", func(ctx SpecContext) {
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt"})).To(Succeed())
			Expect(createItem(ctx, db, &uniqueItem{Key: 2, Name: "pt", Exempt: true})).
				To(Succeed())
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt", Exempt: true})).
				To(Succeed())
			Expect(createItem(ctx, db, &uniqueItem{Key: 3, Name: "pt"})).To(Succeed())
		})

		It("Should skip the check in an unchecked writer", func(ctx SpecContext) {
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt"})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return items.NewUncheckedWriter(tx).
					Set(ctx, &uniqueItem{Key: 2, Name: "pt"})
			})).To(Succeed())
		})

		It("Should fail one of two concurrent writes", func(ctx SpecContext) {
			var (
				wg   sync.WaitGroup
				errs = make([]error, 2)
			)
			for i := range errs {
				wg.Go(func() {
					errs[i] = db.WithTx(ctx, func(tx gorp.Tx) error {
						return createItem(ctx, tx, &uniqueItem{
							Key:  uint32(i + 1),
							Name: "pt",
						})
					})
				})
			}
			wg.Wait()
			failed := 0
			for _, err := range errs {
				if err != nil {
					Expect(err).To(MatchError(query.ErrUniqueViolation))
					failed++
				}
			}
			Expect(failed).To(Equal(1))
			Expect(items.NewRetrieve().Count(ctx, db)).To(Equal(1))
		})
	})

	Describe("Two tables in one space", func() {
		BeforeEach(func(ctx SpecContext) {
			openDB()
			openFolders(ctx)
			openItems(ctx)
		})

		It("Should refuse an item that a folder's value holds", func(ctx SpecContext) {
			Expect(createFolder(ctx, db, &uniqueFolder{Key: "a", Name: "pt"})).
				To(Succeed())
			expectClash(
				createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt"}),
				gorp.NewTarget("folder", "a"),
				"pt",
			)
		})

		It("Should refuse a folder that an item's value holds", func(ctx SpecContext) {
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt"})).To(Succeed())
			expectClash(
				createFolder(ctx, db, &uniqueFolder{Key: "a", Name: "pt"}),
				itemTarget(1),
				"pt",
			)
		})

		It("Should see a value staged in the other table", func(ctx SpecContext) {
			err := db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := createFolder(
					ctx,
					tx,
					&uniqueFolder{Key: "a", Name: "pt"},
				); err != nil {
					return err
				}
				return createItem(ctx, tx, &uniqueItem{Key: 1, Name: "pt"})
			})
			expectClash(err, gorp.NewTarget("folder", "a"), "pt")
		})

		It("Should fail a detach onto a taken value", func(ctx SpecContext) {
			Expect(createFolder(ctx, db, &uniqueFolder{Key: "a", Name: "a"})).
				To(Succeed())
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt"})).To(Succeed())
			Expect(createItem(ctx, db, &uniqueItem{Key: 2, Folder: "a", Name: "pt"})).
				To(Succeed())
			err := folders.NewDelete().
				Where(gorp.MatchKeys[string, *uniqueFolder]("a")).
				Exec(ctx, db)
			expectClash(err, itemTarget(1), "pt")
			Expect(folders.NewRetrieve().Count(ctx, db)).To(Equal(1))
		})

		It("Should stop checking a table after it closes", func(ctx SpecContext) {
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt"})).To(Succeed())
			Expect(items.Close()).To(Succeed())
			Expect(createFolder(ctx, db, &uniqueFolder{Key: "a", Name: "pt"})).
				To(Succeed())
		})
	})

	Describe("Holder", func() {
		var itemIndex *gorp.UniqueIndex[uint32, *uniqueItem, uniqueSibling]
		BeforeEach(func(ctx SpecContext) {
			openDB()
			openFolders(ctx)
			itemIndex = newItemIndex()
			items = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *uniqueItem]{
				DB:         db,
				Name:       "item",
				Indexes:    []gorp.Index[uint32, *uniqueItem]{itemIndex},
				References: []gorp.Reference[uint32, *uniqueItem]{newItemFolderRef()},
			}))
		})

		It("Should find the holder of a value in any table of the space", func(
			ctx SpecContext,
		) {
			Expect(
				createFolder(ctx, db, &uniqueFolder{Key: "a", Name: "a"}),
			).To(Succeed())
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Folder: "a", Name: "pt"})).
				To(Succeed())
			holder, found := MustSucceed2(
				itemIndex.Holder(ctx, db, uniqueSibling{Name: "a"}),
			)
			Expect(found).To(BeTrue())
			Expect(holder).To(Equal(gorp.NewTarget("folder", "a")))
			holder, found = MustSucceed2(
				itemIndex.Holder(ctx, db, uniqueSibling{Parent: "a", Name: "pt"}),
			)
			Expect(found).To(BeTrue())
			Expect(holder).To(Equal(itemTarget(1)))
			_, found = MustSucceed2(
				itemIndex.Holder(ctx, db, uniqueSibling{Name: "pt"}),
			)
			Expect(found).To(BeFalse())
		})

		It("Should see a value staged in the snapshot", func(ctx SpecContext) {
			tx := db.OpenTx()
			defer func() { Expect(tx.Close()).To(Succeed()) }()
			Expect(
				createItem(ctx, tx, &uniqueItem{Key: 2, Name: "staged"}),
			).To(Succeed())
			holder, found := MustSucceed2(
				itemIndex.Holder(ctx, tx, uniqueSibling{Name: "staged"}),
			)
			Expect(found).To(BeTrue())
			Expect(holder).To(Equal(itemTarget(2)))
			_, found = MustSucceed2(
				itemIndex.Holder(ctx, db, uniqueSibling{Name: "staged"}),
			)
			Expect(found).To(BeFalse())
		})

		It("Should not find a holder that the transaction renamed", func(
			ctx SpecContext,
		) {
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "old"})).To(Succeed())
			tx := db.OpenTx()
			defer func() { Expect(tx.Close()).To(Succeed()) }()
			Expect(createItem(ctx, tx, &uniqueItem{Key: 1, Name: "new"})).To(Succeed())
			_, found := MustSucceed2(
				itemIndex.Holder(ctx, tx, uniqueSibling{Name: "old"}),
			)
			Expect(found).To(BeFalse())
			holder, found := MustSucceed2(
				itemIndex.Holder(ctx, db, uniqueSibling{Name: "old"}),
			)
			Expect(found).To(BeTrue())
			Expect(holder).To(Equal(itemTarget(1)))
		})

		It("Should not find a holder that the transaction deleted", func(
			ctx SpecContext,
		) {
			pt := uniqueSibling{Name: "pt"}
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt"})).To(Succeed())
			tx := db.OpenTx()
			defer func() { Expect(tx.Close()).To(Succeed()) }()
			Expect(items.NewDelete().
				Where(gorp.MatchKeys[uint32, *uniqueItem](1)).
				Exec(ctx, tx)).To(Succeed())
			_, found := MustSucceed2(itemIndex.Holder(ctx, tx, pt))
			Expect(found).To(BeFalse())
			_, found = MustSucceed2(itemIndex.Holder(ctx, db, pt))
			Expect(found).To(BeTrue())
		})

		It("Should fail when the entry does not decode", func(ctx SpecContext) {
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt"})).To(Succeed())
			corrupt[uint32, *uniqueItem](ctx, db, 1)
			Expect(itemIndex.Holder(ctx, db, uniqueSibling{Name: "pt"})).Error().
				To(MatchError(ContainSubstring("failed to decode")))
		})

		It("Should fail on a transaction that ended", func(ctx SpecContext) {
			tx := db.OpenTx()
			Expect(tx.Close()).To(Succeed())
			Expect(itemIndex.Holder(ctx, tx, uniqueSibling{Name: "pt"})).Error().
				To(MatchError(txEnded))
		})

		Describe("Against storage", func() {
			var (
				kvs   kv.DB
				other *gorp.DB
			)
			write := func(ctx SpecContext, i *uniqueItem) {
				GinkgoHelper()
				Expect(gorp.NewCreate[uint32, *uniqueItem]().Entry(i).Exec(ctx, other)).
					To(Succeed())
			}
			openShared := func(ctx SpecContext, store kv.DB) {
				GinkgoHelper()
				db = gorp.Wrap(store, gorp.WithCodec(msgpack.Codec))
				StartRun(db.Run)
				itemIndex = newItemIndex()
				items = MustOpen(
					gorp.OpenTable(ctx, gorp.TableConfig[uint32, *uniqueItem]{
						DB:      db,
						Name:    "item",
						Indexes: []gorp.Index[uint32, *uniqueItem]{itemIndex},
					}),
				)
			}
			// The index of db does not see the writes of other.
			BeforeEach(func(ctx SpecContext) {
				kvs = DeferClose(memkv.New())
				other = gorp.Wrap(kvs, gorp.WithCodec(msgpack.Codec))
				write(ctx, &uniqueItem{Key: 1, Name: "pt"})
			})

			It("Should scan the table when the index failed to populate", func(
				ctx SpecContext,
			) {
				openShared(
					ctx,
					&failOnceDB{DB: kvs, err: errors.New("populate failed")},
				)
				tx := db.OpenTx()
				Expect(itemIndex.Key(ctx, tx, uniqueSibling{Name: "pt"})).
					Error().To(MatchError(gorp.ErrIndexInvalid))
				Expect(tx.Close()).To(Succeed())
				holder, found := MustSucceed2(
					itemIndex.Holder(ctx, db, uniqueSibling{Name: "pt"}),
				)
				Expect(found).To(BeTrue())
				Expect(holder).To(Equal(itemTarget(1)))
				_, found = MustSucceed2(
					itemIndex.Holder(ctx, db, uniqueSibling{Name: "free"}),
				)
				Expect(found).To(BeFalse())
			})

			It("Should find only what storage holds around a commit that fails", func(
				ctx SpecContext,
			) {
				store := &commitHook{}
				openShared(ctx, DeferClose(store.open()))
				Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "old"})).
					To(Succeed())
				expectStored := func() {
					GinkgoHelper()
					holder, found := MustSucceed2(
						itemIndex.Holder(ctx, db, uniqueSibling{Name: "old"}),
					)
					Expect(found).To(BeTrue())
					Expect(holder).To(Equal(itemTarget(1)))
					for _, name := range []string{"new", "added"} {
						_, found = MustSucceed2(
							itemIndex.Holder(ctx, db, uniqueSibling{Name: name}),
						)
						Expect(found).To(BeFalse())
					}
				}
				errCommit := errors.New("commit failed")
				inFlight := 0
				store.fail = errCommit
				store.during = func() {
					inFlight++
					expectStored()
				}
				Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "new"})).
					To(MatchError(errCommit))
				Expect(createItem(ctx, db, &uniqueItem{Key: 2, Name: "added"})).
					To(MatchError(errCommit))
				Expect(inFlight).To(Equal(2))
				expectStored()
			})

			It("Should skip an indexed entry that storage no longer holds", func(
				ctx SpecContext,
			) {
				openShared(ctx, kvs)
				pt := uniqueSibling{Name: "pt"}
				_, found := MustSucceed2(itemIndex.Holder(ctx, db, pt))
				Expect(found).To(BeTrue())
				write(ctx, &uniqueItem{Key: 1, Name: "new"})
				_, found = MustSucceed2(itemIndex.Holder(ctx, db, pt))
				Expect(found).To(BeFalse())
				Expect(gorp.NewDelete[uint32, *uniqueItem]().
					Where(gorp.MatchKeys[uint32, *uniqueItem](1)).
					Exec(ctx, other)).To(Succeed())
				_, found = MustSucceed2(itemIndex.Holder(ctx, db, pt))
				Expect(found).To(BeFalse())
			})
		})
	})

	Describe("Key", func() {
		var itemIndex *gorp.UniqueIndex[uint32, *uniqueItem, uniqueSibling]
		BeforeEach(func(ctx SpecContext) {
			openDB()
			openFolders(ctx)
			itemIndex = newItemIndex()
			items = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *uniqueItem]{
				DB:         db,
				Name:       "item",
				Indexes:    []gorp.Index[uint32, *uniqueItem]{itemIndex},
				References: []gorp.Reference[uint32, *uniqueItem]{newItemFolderRef()},
			}))
			Expect(
				createFolder(ctx, db, &uniqueFolder{Key: "a", Name: "a"}),
			).To(Succeed())
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Folder: "a", Name: "pt"})).
				To(Succeed())
		})

		It("Should return the key of the entry of its table that holds a value", func(
			ctx SpecContext,
		) {
			tx := db.OpenTx()
			defer func() { Expect(tx.Close()).To(Succeed()) }()
			k, found := MustSucceed2(
				itemIndex.Key(ctx, tx, uniqueSibling{Parent: "a", Name: "pt"}),
			)
			Expect(found).To(BeTrue())
			Expect(k).To(BeEquivalentTo(1))
			_, found = MustSucceed2(itemIndex.Key(ctx, tx, uniqueSibling{Name: "a"}))
			Expect(found).To(BeFalse())
		})

		It("Should see a value that the transaction staged", func(ctx SpecContext) {
			tx := db.OpenTx()
			defer func() { Expect(tx.Close()).To(Succeed()) }()
			Expect(
				createItem(ctx, tx, &uniqueItem{Key: 2, Name: "staged"}),
			).To(Succeed())
			k, found := MustSucceed2(
				itemIndex.Key(ctx, tx, uniqueSibling{Name: "staged"}),
			)
			Expect(found).To(BeTrue())
			Expect(k).To(BeEquivalentTo(2))
		})

		It("Should allocate nothing for a value that no entry holds", func(
			ctx SpecContext,
		) {
			tx := db.OpenTx()
			defer func() { Expect(tx.Close()).To(Succeed()) }()
			missing := uniqueSibling{Name: "missing"}
			var (
				found bool
				err   error
			)
			allocs := testing.AllocsPerRun(100, func() {
				_, found, err = itemIndex.Key(ctx, tx, missing)
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(found).To(BeFalse())
			Expect(allocs).To(BeZero())
		})
	})

	Describe("Taken", func() {
		var itemIndex *gorp.UniqueIndex[uint32, *uniqueItem, uniqueSibling]
		BeforeEach(func(ctx SpecContext) {
			openDB()
			openFolders(ctx)
			itemIndex = newItemIndex()
			items = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *uniqueItem]{
				DB:         db,
				Name:       "item",
				Indexes:    []gorp.Index[uint32, *uniqueItem]{itemIndex},
				References: []gorp.Reference[uint32, *uniqueItem]{newItemFolderRef()},
			}))
			Expect(
				createFolder(ctx, db, &uniqueFolder{Key: "a", Name: "a"}),
			).To(Succeed())
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Folder: "a", Name: "pt"})).
				To(Succeed())
		})

		It("Should return the holder of a value in any table of the space", func(
			ctx SpecContext,
		) {
			tx := db.OpenTx()
			defer func() { Expect(tx.Close()).To(Succeed()) }()
			holder, found := MustSucceed2(
				itemIndex.Taken(ctx, tx, uniqueSibling{Name: "a"}),
			)
			Expect(found).To(BeTrue())
			Expect(holder).To(Equal(gorp.NewTarget("folder", "a")))
			holder, found = MustSucceed2(
				itemIndex.Taken(ctx, tx, uniqueSibling{Parent: "a", Name: "pt"}),
			)
			Expect(found).To(BeTrue())
			Expect(holder).To(Equal(itemTarget(1)))
			_, found = MustSucceed2(itemIndex.Taken(ctx, tx, uniqueSibling{Name: "pt"}))
			Expect(found).To(BeFalse())
		})

		It("Should see a value that the transaction staged in another table", func(
			ctx SpecContext,
		) {
			tx := db.OpenTx()
			Expect(
				createFolder(ctx, tx, &uniqueFolder{Key: "b", Name: "staged"}),
			).To(Succeed())
			holder, found := MustSucceed2(
				itemIndex.Taken(ctx, tx, uniqueSibling{Name: "staged"}),
			)
			Expect(found).To(BeTrue())
			Expect(holder).To(Equal(gorp.NewTarget("folder", "b")))
			Expect(tx.Close()).To(Succeed())
			tx = db.OpenTx()
			defer func() { Expect(tx.Close()).To(Succeed()) }()
			_, found = MustSucceed2(
				itemIndex.Taken(ctx, tx, uniqueSibling{Name: "staged"}),
			)
			Expect(found).To(BeFalse())
		})

		It("Should allocate nothing for a value that no entry holds", func(
			ctx SpecContext,
		) {
			tx := db.OpenTx()
			defer func() { Expect(tx.Close()).To(Succeed()) }()
			missing := uniqueSibling{Name: "missing"}
			var (
				found bool
				err   error
			)
			allocs := testing.AllocsPerRun(100, func() {
				_, found, err = itemIndex.Taken(ctx, tx, missing)
			})
			Expect(err).ToNot(HaveOccurred())
			Expect(found).To(BeFalse())
			Expect(allocs).To(BeZero())
		})
	})

	Describe("Filters", func() {
		var itemIndex *gorp.UniqueIndex[uint32, *uniqueItem, uniqueSibling]
		BeforeEach(func(ctx SpecContext) {
			openDB()
			openFolders(ctx)
			itemIndex = newItemIndex()
			items = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *uniqueItem]{
				DB:         db,
				Name:       "item",
				Indexes:    []gorp.Index[uint32, *uniqueItem]{itemIndex},
				References: []gorp.Reference[uint32, *uniqueItem]{newItemFolderRef()},
			}))
			Expect(createFolder(ctx, db, &uniqueFolder{Key: "a", Name: "a"})).
				To(Succeed())
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Folder: "a", Name: "pt"})).
				To(Succeed())
			Expect(createItem(ctx, db, &uniqueItem{Key: 2, Name: "pt"})).To(Succeed())
			Expect(
				createItem(ctx, db, &uniqueItem{Key: 3, Name: "free", Exempt: true}),
			).
				To(Succeed())
		})
		holdingFunc := func(values ...uniqueSibling) gorp.Filter[uint32, *uniqueItem] {
			return itemIndex.FilterFunc(func(gorp.Context) ([]uniqueSibling, error) {
				return values, nil
			})
		}
		keysAt := func(
			ctx SpecContext,
			snap gorp.Snapshot,
			f gorp.Filter[uint32, *uniqueItem],
		) []uint32 {
			GinkgoHelper()
			var res []*uniqueItem
			Expect(items.NewRetrieve().Where(f).Entries(&res).Exec(ctx, snap)).
				To(Succeed())
			return lo.Map(res, func(i *uniqueItem, _ int) uint32 { return i.Key })
		}

		Describe("Filter", func() {
			It("Should match the entries of the table that hold the values", func(
				ctx SpecContext,
			) {
				Expect(keysAt(ctx, db, itemIndex.Filter(
					uniqueSibling{Parent: "a", Name: "pt"},
					uniqueSibling{Name: "pt"},
					uniqueSibling{Name: "a"},
				))).To(ConsistOf(uint32(1), uint32(2)))
			})

			It("Should never match an entry that holds no value", func(
				ctx SpecContext,
			) {
				Expect(keysAt(ctx, db, itemIndex.Filter(uniqueSibling{Name: "free"}))).
					To(BeEmpty())
			})

			It("Should match a value staged in the snapshot, and only in the snapshot",
				func(ctx SpecContext) {
					tx := db.OpenTx()
					defer func() { Expect(tx.Close()).To(Succeed()) }()
					Expect(createItem(ctx, tx, &uniqueItem{Key: 4, Name: "staged"})).
						To(Succeed())
					staged := itemIndex.Filter(uniqueSibling{Name: "staged"})
					Expect(keysAt(ctx, tx, staged)).To(ConsistOf(uint32(4)))
					Expect(keysAt(ctx, db, staged)).To(BeEmpty())
				})
		})

		Describe("FilterFunc", func() {
			It("Should match the entries of the table that hold the values", func(
				ctx SpecContext,
			) {
				Expect(keysAt(ctx, db, holdingFunc(
					uniqueSibling{Parent: "a", Name: "pt"},
					uniqueSibling{Name: "pt"},
					uniqueSibling{Name: "a"},
				))).To(ConsistOf(uint32(1), uint32(2)))
			})

			It("Should never match an entry that holds no value", func(
				ctx SpecContext,
			) {
				Expect(keysAt(ctx, db, holdingFunc(uniqueSibling{Name: "free"}))).
					To(BeEmpty())
			})

			It("Should read the values when the query runs", func(ctx SpecContext) {
				var values []uniqueSibling
				f := itemIndex.FilterFunc(func(gorp.Context) ([]uniqueSibling, error) {
					return values, nil
				})
				values = []uniqueSibling{{Name: "pt"}}
				Expect(keysAt(ctx, db, f)).To(ConsistOf(uint32(2)))
			})

			It("Should match a value staged in the snapshot, and only in the snapshot",
				func(ctx SpecContext) {
					tx := db.OpenTx()
					defer func() { Expect(tx.Close()).To(Succeed()) }()
					Expect(createItem(ctx, tx, &uniqueItem{Key: 4, Name: "staged"})).
						To(Succeed())
					Expect(keysAt(ctx, tx, holdingFunc(uniqueSibling{Name: "staged"}))).
						To(ConsistOf(uint32(4)))
					Expect(keysAt(ctx, db, holdingFunc(uniqueSibling{Name: "staged"}))).
						To(BeEmpty())
				})

			It("Should return the error of the function", func(ctx SpecContext) {
				errValues := errors.New("values")
				f := itemIndex.FilterFunc(func(gorp.Context) ([]uniqueSibling, error) {
					return nil, errValues
				})
				var res []*uniqueItem
				Expect(items.NewRetrieve().Where(f).Entries(&res).Exec(ctx, db)).
					To(MatchError(errValues))
			})

			It("Should allocate at most once to build the filter", func(
				ctx SpecContext,
			) {
				values := func(gorp.Context) ([]uniqueSibling, error) {
					return []uniqueSibling{{Name: "pt"}}, nil
				}
				var f gorp.Filter[uint32, *uniqueItem]
				Expect(testing.AllocsPerRun(100, func() {
					f = itemIndex.FilterFunc(values)
				})).To(BeNumerically("<=", 1))
				Expect(keysAt(ctx, db, f)).To(ConsistOf(uint32(2)))
			})
		})
	})

	Describe("Stored duplicates", func() {
		BeforeEach(func(ctx SpecContext) {
			openDB()
			Expect(gorp.NewCreate[uint32, *uniqueItem]().
				Entries(&[]*uniqueItem{{Key: 1, Name: "pt"}, {Key: 2, Name: "pt"}}).
				Exec(ctx, db)).To(Succeed())
			openFolders(ctx)
			openItems(ctx)
		})

		It("Should keep each holder of a duplicate writable", func(ctx SpecContext) {
			Expect(createItem(ctx, db, &uniqueItem{Key: 2, Name: "pt"})).To(Succeed())
			Expect(createItem(ctx, db, &uniqueItem{Key: 1, Name: "pt"})).To(Succeed())
		})

		It("Should refuse a move into the duplicate", func(ctx SpecContext) {
			Expect(createItem(ctx, db, &uniqueItem{Key: 2, Name: "pt_2"})).To(Succeed())
			expectClash(
				createItem(ctx, db, &uniqueItem{Key: 2, Name: "pt"}),
				itemTarget(1),
				"pt",
			)
		})
	})

	Describe("Name", func() {
		It("Should return the name of the index", func() {
			Expect(newItemIndex().Name()).To(Equal("sibling"))
		})
	})

	Describe("Open", func() {
		BeforeEach(func() { openDB() })

		It("Should fail a space of another type", func(ctx SpecContext) {
			openFolders(ctx)
			Expect(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *uniqueItem]{
				DB:   db,
				Name: "item",
				Indexes: []gorp.Index[uint32, *uniqueItem]{
					gorp.NewUniqueIndex(
						"name",
						uniqueSpaceName,
						func(i *uniqueItem) (string, bool) { return i.Name, true },
					),
				},
			})).Error().To(MatchError(ContainSubstring(
				`space "namespace.item" holds values of another type`,
			)))
		})

		It("Should fail two indexes of one table in one space", func(ctx SpecContext) {
			Expect(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *uniqueItem]{
				DB:   db,
				Name: "item",
				Indexes: []gorp.Index[uint32, *uniqueItem]{
					newItemIndex(),
					newItemIndex(),
				},
			})).Error().To(MatchError(ContainSubstring(
				`table item already has an index in space "namespace.item"`,
			)))
		})

		It("Should fail when a populate failed", func(ctx SpecContext) {
			Expect(gorp.NewCreate[uint32, *uniqueItem]().
				Entry(&uniqueItem{Key: 1, Name: "pt"}).
				Exec(ctx, db)).To(Succeed())
			corrupt[uint32, *uniqueItem](ctx, db, 1)
			openFolders(ctx)
			openItems(ctx)
			Expect(createItem(ctx, db, &uniqueItem{Key: 2, Name: "pt"})).
				To(MatchError(gorp.ErrIndexInvalid))
		})
	})
})
