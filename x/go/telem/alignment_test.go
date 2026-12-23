// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem_test

import (
	"encoding/json/v2"
	"fmt"
	"math"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("NewAlignment", func() {
	It(
		"Should construct the alignment from the given domain and sample indexes",
		func() {
			align := telem.NewAlignment(2, 1)
			Expect(align.SampleIndex()).To(Equal(uint32(1)))
			Expect(align.DomainIndex()).To(Equal(uint32(2)))
		},
	)
	It("Should construct a zero alignment", func() {
		Expect(uint64(telem.NewAlignment(0, 0))).To(Equal(uint64(0)))
	})
})

var _ = Describe("Alignment", func() {
	Describe("DomainIndex", func() {
		It("Should return the domain index held in the upper 32 bits", func() {
			Expect(telem.NewAlignment(2, 1).DomainIndex()).To(Equal(uint32(2)))
		})
	})

	Describe("SampleIndex", func() {
		It("Should return the sample index held in the lower 32 bits", func() {
			Expect(telem.NewAlignment(2, 1).SampleIndex()).To(Equal(uint32(1)))
		})
	})

	Describe("MarshalJSONTo", func() {
		It("Should marshal the alignment as a JSON string", func() {
			a := telem.NewAlignment(2, 1)
			marshalled := MustSucceed(json.Marshal(a))
			Expect(string(marshalled)).To(Equal(fmt.Sprintf(`"%v"`, uint64(a))))
		})
	})

	Describe("UnmarshalJSONFrom", func() {
		It("Should unmarshal the alignment from a JSON string", func() {
			a := telem.NewAlignment(2, 1)
			marshalled := MustSucceed(json.Marshal(a))
			var unmarshalled telem.Alignment
			Expect(json.Unmarshal(marshalled, &unmarshalled)).To(Succeed())
			Expect(unmarshalled).To(Equal(a))
		})

		It("Should unmarshal the alignment from a number", func() {
			var unmarshalled telem.Alignment
			Expect(json.Unmarshal([]byte("123"), &unmarshalled)).To(Succeed())
			Expect(unmarshalled).To(Equal(telem.Alignment(123)))
		})

		It(
			"Should return an error and leave the alignment untouched on invalid input",
			func() {
				a := telem.NewAlignment(2, 1)
				Expect(json.Unmarshal([]byte(`"not-a-number"`), &a)).To(
					MatchError(ContainSubstring("invalid syntax")),
				)
				Expect(a).To(Equal(telem.NewAlignment(2, 1)))
			},
		)
	})

	Describe("AddSamples", func() {
		It("Should add to the alignment sample index", func() {
			Expect(
				telem.NewAlignment(2, 1).AddSamples(3).SampleIndex(),
			).To(Equal(uint32(4)))
		})
	})

	Describe("String", func() {
		It("Should return the string representation of the alignment", func() {
			Expect(telem.NewAlignment(5, 7).String()).To(Equal("5-7"))
		})
	})
})

var _ = Describe("Leading alignments", func() {
	const epoch = 1767225600 * telem.SecondTS // 2026-01-01T00:00:00Z
	DescribeTable("LeadingDomainAt", func(ts telem.TimeStamp, seconds int) {
		Expect(telem.LeadingDomainAt(ts)).
			To(Equal(telem.LeadingDomain + uint32(seconds)))
	},
		Entry("Should add no second at the least timestamp", telem.TimeStampMin, 0),
		Entry("Should add no second in 1970", telem.TimeStamp(0), 0),
		Entry("Should add no second just before 2026", epoch-1, 0),
		Entry("Should add no second at the start of 2026", epoch, 0),
		Entry("Should leave out a part of a second", epoch+2*telem.SecondTS-1, 1),
		Entry("Should add each second since 2026", epoch+90*telem.SecondTS, 90),
		Entry(
			"Should reach the middle of the leading domains",
			epoch+(1<<30-1)*telem.SecondTS,
			1<<30-1,
		),
		Entry(
			"Should start over past the middle",
			epoch+(1<<30+5)*telem.SecondTS,
			5,
		),
	)

	It("Should leave domains for a counter that starts at the last timestamp", func() {
		start := telem.LeadingDomainAt(telem.TimeStampMax)
		Expect(start).To(And(
			BeNumerically(">=", telem.LeadingDomain),
			BeNumerically("<", telem.LeadingDomain+1<<30),
		))
		Expect(telem.NewAlignmentCounter(start).Next()).
			To(Equal(telem.NewAlignment(start+1, 0)))
	})

	Describe("AlignmentCounter", func() {
		It("Should start at the domain after start", func() {
			c := telem.NewAlignmentCounter(telem.LeadingDomain)
			Expect(c.Next()).To(Equal(telem.NewAlignment(telem.LeadingDomain+1, 0)))
			Expect(c.Next()).To(Equal(telem.NewAlignment(telem.LeadingDomain+2, 0)))
		})

		It("Should hand out the last domain index", func() {
			c := telem.NewAlignmentCounter(math.MaxUint32 - 1)
			Expect(c.Next()).To(Equal(telem.NewAlignment(math.MaxUint32, 0)))
		})

		It("Should return an error once every domain is used", func() {
			c := telem.NewAlignmentCounter(math.MaxUint32 - 1)
			MustSucceed(c.Next())
			Expect(c.Next()).Error().
				To(MatchError(ContainSubstring("alignment domains exhausted")))
			Expect(c.Next()).Error().
				To(MatchError(ContainSubstring("alignment domains exhausted")))
		})

		It("Should hand out distinct domains to concurrent callers", func() {
			var (
				c        = telem.NewAlignmentCounter(telem.LeadingDomain)
				mu       sync.Mutex
				wg       sync.WaitGroup
				received = make(set.Set[telem.Alignment])
			)
			for range 100 {
				wg.Go(func() {
					defer GinkgoRecover()
					a := MustSucceed(c.Next())
					mu.Lock()
					defer mu.Unlock()
					received.Add(a)
				})
			}
			wg.Wait()
			Expect(received).To(HaveLen(100))
		})
	})
})
