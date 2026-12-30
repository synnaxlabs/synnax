// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rack_test

import (
	"context"
	"encoding/binary"
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("SkipLostKeys", func() {
	// host is the host key that openStack opens the service with.
	const host = node.Key(1)
	var db *gorp.DB
	BeforeEach(func() {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
	})
	// create returns the key of a new rack of a service that it opens on db.
	create := func(ctx context.Context) rack.Key {
		GinkgoHelper()
		s := openStack(ctx, db, rack.ServiceConfig{})
		r := rack.Rack{Name: "rack"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return s.rack.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		Expect(s.Close()).To(Succeed())
		return r.Key
	}

	It("Should skip the next 256 keys", func(ctx SpecContext) {
		last := create(ctx)
		Expect(rack.SkipLostKeys(ctx, db.KV(), host)).To(Succeed())
		Expect(create(ctx)).To(Equal(last + 256 + 1))
	})

	DescribeTable(
		"Should never pass the largest key",
		func(ctx SpecContext, given, expected uint16) {
			counter := []byte("1.rack.counter")
			value := binary.LittleEndian.AppendUint64(nil, uint64(given))
			Expect(db.KV().Set(ctx, counter, value)).To(Succeed())
			Expect(rack.SkipLostKeys(ctx, db.KV(), host)).To(Succeed())
			b, closer := MustSucceed2(db.KV().Get(counter))
			Expect(binary.LittleEndian.Uint64(b)).To(BeEquivalentTo(expected))
			Expect(closer.Close()).To(Succeed())
		},
		Entry(
			"with 100 keys left",
			uint16(math.MaxUint16-100),
			uint16(math.MaxUint16-50),
		),
		Entry("with none left", uint16(math.MaxUint16), uint16(math.MaxUint16)),
	)
})
