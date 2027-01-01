// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration/pb"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	xcolor "github.com/synnaxlabs/x/color"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	It("Should round trip an enumeration with entries of each color", func() {
		named := color.Ref{Variant: color.NamedRef{Key: uuid.New()}}
		fixed := color.Ref{Variant: color.FixedRef{Value: xcolor.Color{R: 255, A: 255}}}
		e := enumeration.Enumeration{
			Key:  uuid.New(),
			Name: "Breaker",
			Entries: []enumeration.Entry{
				{Key: "closed", Value: 0, Name: "Closed"},
				{
					Key:      "tripped",
					Value:    1.5,
					Name:     "Tripped",
					Abnormal: true,
					Color:    &named,
				},
				{Key: "open", Value: -2, Name: "Open", Color: &fixed},
			},
		}
		translated := MustSucceed(pb.EnumerationToPB(e))
		Expect(pb.EnumerationFromPB(translated)).To(Equal(e))
	})

	It("Should round trip the uses of an enumeration", func() {
		e := enumeration.Enumeration{
			Key:     uuid.New(),
			Name:    "Breaker",
			Entries: []enumeration.Entry{{Key: "closed", Name: "Closed"}},
			Uses:    []resource.ID{{Type: resource.TypeEnumeration, Key: "valve"}},
		}
		translated := MustSucceed(pb.EnumerationToPB(e))
		Expect(pb.EnumerationFromPB(translated)).To(Equal(e))
	})
})
