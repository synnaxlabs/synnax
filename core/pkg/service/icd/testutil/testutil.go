// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil provides test helpers for working with ICDs.
package testutil

import (
	"context"
	"strings"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Create stores ic in tx. It gives an ICD that has the name of ic another name first,
// so the specs of one store can each create an ICD whose name their errors contain. The
// tasks that read the renamed ICD do not see the change.
func Create(ctx context.Context, tx gorp.Tx, icds *icd.Service, ic *icd.ICD) error {
	var taken []icd.ICD
	if err := icds.NewRetrieve().
		Where(icd.Match(func(_ gorp.Context, _ icd.Retrieve, e *icd.ICD) (bool, error) {
			return e.Name == ic.Name, nil
		})).
		Entries(&taken).
		Exec(ctx, tx); err != nil {
		return err
	}
	w := gorp.WrapWriter[icd.Key, *icd.ICD](tx)
	for _, old := range taken {
		old.Name = uuid.New().String()
		if err := w.Set(ctx, &old); err != nil {
			return err
		}
	}
	return icds.NewWriter(tx).Create(ctx, ic)
}

// ExpectStates checks that the states of f link the enumeration named name, read from
// snap through enumerations. The enumeration holds the value and name of each of
// entries, in order, and f has one word for each entry, with its name as the text.
func ExpectStates(
	ctx context.Context,
	snap gorp.Snapshot,
	enumerations *enumeration.Service,
	f icd.JSONField,
	name string,
	entries ...enumeration.Entry,
) {
	ginkgo.GinkgoHelper()
	st := icd.StatesOf(f)
	gomega.Expect(st).ToNot(gomega.BeNil(), "field %s has no states", f.Base().Name)
	var e enumeration.Enumeration
	gomega.Expect(enumerations.NewRetrieve().
		Where(enumeration.MatchKeys(st.Enumeration)).
		Entry(&e).
		Exec(ctx, snap)).To(gomega.Succeed())
	gomega.Expect(e.Name).To(gomega.Equal(name))
	gomega.Expect(lo.Map(e.Entries, valueAndName)).
		To(gomega.Equal(lo.Map(entries, valueAndName)))
	gomega.Expect(st.Words).To(gomega.Equal(lo.Map(
		e.Entries,
		func(en enumeration.Entry, _ int) icd.Word {
			return icd.Word{Text: en.Name, Entry: en.Key}
		},
	)))
}

func valueAndName(e enumeration.Entry, _ int) enumeration.Entry {
	return enumeration.Entry{Value: e.Value, Name: e.Name}
}

// KeepAt returns the keep of a check that goes on past each error at a path that starts
// with prefix, such as "targets.0.".
func KeepAt(prefix string) func(err error) bool {
	return func(err error) bool {
		p, ok := errors.AsType[validate.PathError](err)
		return ok && strings.HasPrefix(strings.Join(p.Path, ".")+".", prefix)
	}
}
