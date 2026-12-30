// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package vectors_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	. "github.com/synnaxlabs/synnax/pkg/service/testutil/vectors"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

type pet struct {
	Key  int32
	Kind string
}

func (p pet) GorpKey() int32 { return p.Key }

// petRetrieve retrieves pets by value, as the Retrieve of a generated service does.
type petRetrieve struct{ gorp.Retrieve[int32, *pet] }

func (r petRetrieve) SkipMissingKeys() petRetrieve {
	return petRetrieve{r.Retrieve.SkipMissingKeys()}
}

func (r petRetrieve) Where(f gorp.Filter[int32, *pet]) petRetrieve {
	return petRetrieve{r.Retrieve.Where(f)}
}

func (r petRetrieve) Entries(pets *[]pet) petRetrieve {
	return petRetrieve{gorp.BindValues(r.Retrieve, pets)}
}

var _ = Describe("Read", func() {
	It("Should read the records and cases of an entity", func() {
		v := MustSucceed(Read[ranger.Range, ranger.Where]("ranges"))
		Expect(v.Records).ToNot(BeEmpty())
		Expect(v.Cases).ToNot(BeEmpty())
	})

	DescribeTable(
		"Should read the nearest file",
		func(wd string) {
			root := GinkgoT().TempDir()
			writeFile := func(dir, name string) {
				GinkgoHelper()
				dir = filepath.Join(root, dir, "testdata", "filter")
				Expect(os.MkdirAll(dir, 0o750)).To(Succeed())
				Expect(os.WriteFile(
					filepath.Join(dir, "vectors.json"),
					fmt.Appendf(nil, `{"pets": {"cases": [{"name": %q}]}}`, name),
					0o600,
				)).To(Succeed())
			}
			writeFile("", "far")
			writeFile("core", "near")
			wd = filepath.Join(root, wd)
			Expect(os.MkdirAll(wd, 0o750)).To(Succeed())
			GinkgoT().Chdir(wd)
			v := MustSucceed(Read[pet, string]("pets"))
			Expect(v.Cases).To(Equal([]Case[string]{{Name: "near"}}))
		},
		Entry("in the working directory", "core"),
		Entry("in a parent of the working directory", "core/pkg/service"),
	)

	It("Should return an error in a folder with no file in it or a parent", func() {
		GinkgoT().Chdir(GinkgoT().TempDir())
		wd := MustSucceed(os.Getwd())
		Expect(Read[ranger.Range, ranger.Where]("ranges")).Error().To(SatisfyAll(
			MatchError(fs.ErrNotExist),
			MatchError(ContainSubstring(
				"no testdata/filter/vectors.json in %s or a parent",
				wd,
			)),
		))
	})

	It("Should return an error for an entity with no vectors", func() {
		Expect(Read[ranger.Range, ranger.Where]("dogs")).Error().
			To(MatchError("no filter vectors for dogs"))
	})

	It("Should return an error for a record with an unknown member", func() {
		Expect(Read[struct{}, ranger.Where]("ranges")).Error().
			To(MatchError(ContainSubstring("unknown object member name")))
	})
})

var _ = Describe("Aliases", func() {
	It("Should return the alias of each record and an empty alias for others", func() {
		v := MustSucceed(Read[ranger.Range, ranger.Where]("ranges"))
		e := lo.FirstOrEmpty(lo.Entries(v.Records))
		Expect(Aliases(v, []ranger.Range{e.Value, {Key: uuid.New()}})).
			To(Equal([]string{e.Key, ""}))
	})
})

var _ = Describe("Create", func() {
	It("Should create each record", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		v := Vectors[pet, string]{Records: map[string]pet{
			"rex":   {Key: 1, Kind: "dog"},
			"felix": {Key: 2, Kind: "cat"},
		}}
		Create(ctx, db, v)
		var res []pet
		Expect(gorp.BindValues(gorp.NewRetrieve[int32, *pet](), &res).Exec(ctx, db)).
			To(Succeed())
		Expect(res).To(ConsistOf(lo.Values(v.Records)))
	})
})

var _ = Describe("Distinct", func() {
	It("Should return each distinct value once", func() {
		v := Vectors[pet, string]{Records: map[string]pet{
			"rex":   {Key: 1, Kind: "dog"},
			"fido":  {Key: 2, Kind: "dog"},
			"felix": {Key: 3, Kind: "cat"},
		}}
		Expect(Distinct(v, func(p pet) string { return p.Kind })).
			To(ConsistOf("dog", "cat"))
	})
})

var _ = Describe("Entries", func() {
	It("Should return one entry for each case", func() {
		v := MustSucceed(Read[ranger.Range, ranger.Where]("ranges"))
		Expect(v.Entries()).To(HaveLen(len(v.Cases)))
	})
})

var _ = Describe("DescribeCases", func() {
	var tx gorp.Tx
	v := Vectors[pet, string]{
		Records: map[string]pet{
			"rex":   {Key: 1, Kind: "dog"},
			"fido":  {Key: 2, Kind: "dog"},
			"felix": {Key: 3, Kind: "cat"},
		},
		Cases: []Case[string]{
			{Name: "dogs", Where: "dog", Expected: []string{"rex", "fido"}},
			{Name: "cats", Where: "cat", Expected: []string{"felix"}},
			{Name: "none", Where: "fish", Expected: []string{}},
		},
	}

	BeforeEach(func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		tx = DeferClose(db.OpenTx())
		Expect(
			gorp.WrapWriter[int32, *pet](
				tx,
			).Set(ctx, lo.ToSlicePtr(lo.Values(v.Records))...),
		).
			To(Succeed())
	})

	DescribeCases(
		v,
		func(kind string) (gorp.Filter[int32, *pet], error) {
			return gorp.Match(func(_ gorp.Context, p *pet) (bool, error) {
				return p.Kind == kind, nil
			}), nil
		},
		func() petRetrieve { return petRetrieve{gorp.NewRetrieve[int32, *pet]()} },
		func() gorp.Snapshot { return tx },
	)
})

var _ = Describe("ItRejectsInvalidLines", func() {
	ItRejectsInvalidLines(ranger.MatchWhere, "name")
})
