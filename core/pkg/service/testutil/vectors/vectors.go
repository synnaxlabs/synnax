// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package vectors reads the filter vectors of the Core and the TypeScript client.
package vectors

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// Case is a filter case: the records, by alias, that Where matches.
type Case[W any] struct {
	// Name names the case in spec output.
	Name string `json:"name"`
	// Where is the filter under test.
	Where W `json:"where"`
	// Expected holds the aliases of the records that Where matches, in any order.
	Expected []string `json:"expected"`
	// ServerComputed is for the TypeScript matches. The Core computes every case.
	ServerComputed bool `json:"server_computed"`
}

// Vectors holds the records of one entity, keyed by alias, and its filter cases.
type Vectors[R, W any] struct {
	// Records holds the records to create before each case, keyed by alias.
	Records map[string]R `json:"records"`
	// Cases are the filters to run against Records.
	Cases []Case[W] `json:"cases"`
}

// Entries returns a table entry for each case of v. The entry has the name of the case
// and passes the case to the spec body.
func (v Vectors[R, W]) Entries() []ginkgo.TableEntry {
	return lo.Map(v.Cases, func(c Case[W], _ int) ginkgo.TableEntry {
		return ginkgo.Entry(c.Name, c)
	})
}

// Retrieve is a retrieve query of the records R that a filter F matches.
type Retrieve[Q, F, R any] interface {
	SkipMissingKeys() Q
	Where(filter F) Q
	Entries(entries *[]R) Q
	Exec(ctx context.Context, snap gorp.Snapshot) error
}

// DescribeCases declares a spec for each case of v. The spec builds the filter of the
// case with match, runs the query that retrieve returns on the snapshot that snap
// returns, and expects the records of the case.
func DescribeCases[K gorp.Key, R gorp.Entry[K], W, F any, Q Retrieve[Q, F, R]](
	v Vectors[R, W],
	match func(W) (F, error),
	retrieve func() Q,
	snap func() gorp.Snapshot,
) bool {
	ginkgo.GinkgoHelper()
	return ginkgo.DescribeTable(
		"Should match the case",
		func(ctx ginkgo.SpecContext, c Case[W]) {
			f := testutil.MustSucceed(match(c.Where))
			var res []R
			gomega.Expect(retrieve().
				SkipMissingKeys().
				Where(f).
				Entries(&res).
				Exec(ctx, snap())).To(gomega.Succeed())
			gomega.Expect(Aliases(v, res)).To(gomega.ConsistOf(c.Expected))
		},
		v.Entries(),
	)
}

// ItRejectsInvalidLines adds the specs that match rejects a filter with an invalid
// regex and a line that sets no operator. field is the JSON name of a string field of
// W.
func ItRejectsInvalidLines[W, F any](match func(W) (F, error), field string) {
	ginkgo.GinkgoHelper()
	decode := func(raw string) W {
		ginkgo.GinkgoHelper()
		var w W
		gomega.Expect(json.Unmarshal([]byte(raw), &w)).To(gomega.Succeed())
		return w
	}
	ginkgo.It("Should return a path error for an invalid regex", func() {
		w := decode(`{"or":[{"key":{"in":[]}},{"` + field + `":{"regex":"(a"}}]}`)
		gomega.Expect(match(w)).Error().To(gomega.SatisfyAll(
			gomega.BeAssignableToTypeOf(validate.PathError{}),
			gomega.MatchError(
				"or.1."+field+".regex: error parsing regexp: missing closing ): `(a`: "+
					"validation error",
			),
		))
	})
	ginkgo.It("Should reject a line that sets no operator", func() {
		gomega.Expect(match(decode(`{"` + field + `":{}}`))).
			Error().
			To(gomega.SatisfyAll(
				gomega.BeAssignableToTypeOf(validate.PathError{}),
				gomega.MatchError(filter.ErrNoOperator),
			))
	})
}

// Create creates each record of v in db, one transaction per record.
func Create[
	K gorp.Key,
	R gorp.Entry[K],
	W any,
	PR interface {
		*R
		gorp.Entry[K]
	},
](
	ctx context.Context,
	db *gorp.DB,
	v Vectors[R, W],
) {
	ginkgo.GinkgoHelper()
	for _, r := range v.Records {
		gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[K, PR]().Entry(&r).Exec(ctx, tx)
		})).To(gomega.Succeed())
	}
}

// Distinct returns each distinct value that get returns for the records of v.
func Distinct[R, W any, T comparable](v Vectors[R, W], get func(R) T) []T {
	return lo.Uniq(lo.MapToSlice(v.Records, func(_ string, r R) T { return get(r) }))
}

// Aliases returns the alias in v of each record in records, found by its key. A record
// that is not in v has an empty alias.
func Aliases[K gorp.Key, R gorp.Entry[K], W any](
	v Vectors[R, W],
	records []R,
) []string {
	byKey := make(map[K]string, len(v.Records))
	for alias, r := range v.Records {
		byKey[r.GorpKey()] = alias
	}
	return lo.Map(records, func(r R, _ int) string { return byKey[r.GorpKey()] })
}

// Read reads the filter vectors of the entity, such as "ranges", which the TypeScript
// client shares. It takes testdata/filter/vectors.json from the working directory or
// from its nearest parent that has the file. It returns an error if none has it, if the
// entity has no vectors, or if a vector has an unknown member.
func Read[R, W any](entity string) (Vectors[R, W], error) {
	var v Vectors[R, W]
	b, err := readNearest("testdata/filter/vectors.json")
	if err != nil {
		return v, err
	}
	var entities map[string]jsontext.Value
	if err := json.Unmarshal(b, &entities); err != nil {
		return v, err
	}
	raw, ok := entities[entity]
	if !ok {
		return v, errors.Newf("no filter vectors for %s", entity)
	}
	if err := json.Unmarshal(raw, &v, json.RejectUnknownMembers(true)); err != nil {
		return Vectors[R, W]{}, err
	}
	return v, nil
}

// readNearest reads the file at path in the working directory, or in its nearest parent
// that has the file.
func readNearest(path string) ([]byte, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	for dir := wd; ; dir = filepath.Dir(dir) {
		b, err := fs.ReadFile(os.DirFS(dir), path)
		if err == nil || !errors.Is(err, fs.ErrNotExist) {
			return b, err
		}
		if dir == filepath.Dir(dir) {
			return nil, errors.Wrapf(
				fs.ErrNotExist,
				"no %s in %s or a parent",
				path,
				wd,
			)
		}
	}
}
