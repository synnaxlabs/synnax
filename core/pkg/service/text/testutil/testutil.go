// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil creates text styles for specs, and references to them.
package testutil

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/text"
)

// Create creates a text style from s through svc and returns it with its key.
func Create(
	ctx context.Context,
	db *gorp.DB,
	svc *text.Service,
	s text.Style,
) text.Style {
	ginkgo.GinkgoHelper()
	styles := []text.Style{s}
	gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).CreateMany(ctx, styles)
	})).To(gomega.Succeed())
	return styles[0]
}

// Ref returns a reference to the text style s.
func Ref(s text.Style) text.Ref {
	return text.Ref{Variant: text.NamedRef{Key: s.Key}}
}

// Fixed returns a reference that holds a size and a weight with no name.
func Fixed(size uint8, weight uint16) text.Ref {
	return text.Ref{Variant: text.FixedRef{Size: size, Weight: weight}}
}

// Builtin returns a reference to the built-in text style with the given name.
func Builtin(name string) text.Ref {
	ginkgo.GinkgoHelper()
	for _, s := range text.Builtins() {
		if s.Name == name {
			return Ref(s)
		}
	}
	ginkgo.Fail("no built-in text style is named " + name)
	return text.Ref{}
}
