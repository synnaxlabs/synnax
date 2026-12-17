// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package set_test

import (
	"math"
	"math/rand/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/set"
)

var _ = Describe("Integer", func() {
	var s set.Integer[int]

	BeforeEach(func() {
		s = set.Integer[int]{}
	})

	Describe("Insert", func() {
		It("Should insert a single element into an empty set", func() {
			s.Insert(42)
			Expect(s.Size()).To(Equal(1))
			Expect(s.Contains(42)).To(BeTrue())
		})

		It("Should insert a contiguous ascending sequence as one interval", func() {
			s.Insert(0, 1, 2, 3, 4)
			Expect(s).To(HaveLen(1))
			Expect(s.Size()).To(Equal(5))
		})

		It("Should insert non-contiguous elements as separate intervals", func() {
			s.Insert(1, 3, 5)
			Expect(s).To(HaveLen(3))
			Expect(s.Size()).To(Equal(3))
		})

		It("Should be idempotent for duplicate insertions", func() {
			s.Insert(1, 2, 3)
			s.Insert(1, 2, 3)
			Expect(s.Size()).To(Equal(3))
			Expect(s).To(HaveLen(1))
		})

		It("Should be a no-op with no arguments", func() {
			s.Insert(1, 2, 3)
			s.Insert()
			Expect(s.Size()).To(Equal(3))
		})

		It("Should handle unsorted contiguous input", func() {
			s.Insert(7, 3, 4, 1, 2, 5, 6)
			Expect(s.Size()).To(Equal(7))
			Expect(s).To(HaveLen(1))
		})

		It("Should handle unsorted non-contiguous input", func() {
			s.Insert(50, 20, 40, 10, 30)
			Expect(s.Size()).To(Equal(5))
			Expect(s).To(HaveLen(5))
		})

		It("Should handle unsorted input with duplicates", func() {
			s.Insert(10, 5, 5, 8, 1, 3, 8, 2, 4)
			Expect(s.Size()).To(Equal(7))
			expected := []int{1, 2, 3, 4, 5, 8, 10}
			for _, num := range expected {
				Expect(s.Contains(num)).To(BeTrue())
			}
		})

		It("Should handle negative numbers", func() {
			s.Insert(-3, -2, -1)
			Expect(s.Size()).To(Equal(3))
			Expect(s).To(HaveLen(1))
			Expect(s.Contains(-3)).To(BeTrue())
			Expect(s.Contains(-1)).To(BeTrue())
			Expect(s.Contains(0)).To(BeFalse())
		})

		It("Should handle a mix of negative and positive numbers", func() {
			s.Insert(-2, -1, 0, 1, 2)
			Expect(s.Size()).To(Equal(5))
			Expect(s).To(HaveLen(1))
			for i := -2; i <= 2; i++ {
				Expect(s.Contains(i)).To(BeTrue())
			}
		})

		It("Should handle non-contiguous negative and positive ranges", func() {
			s.Insert(-5, -4, -3, 3, 4, 5)
			Expect(s.Size()).To(Equal(6))
			Expect(s).To(HaveLen(2))
		})

		It("Should compress adjacent intervals on left insertion", func() {
			s.Insert(5, 6, 7)
			s.Insert(4)
			Expect(s).To(HaveLen(1))
			Expect(s.Size()).To(Equal(4))
			Expect(s.Contains(4)).To(BeTrue())
		})

		It("Should compress adjacent intervals on right insertion", func() {
			s.Insert(5, 6, 7)
			s.Insert(8)
			Expect(s).To(HaveLen(1))
			Expect(s.Size()).To(Equal(4))
			Expect(s.Contains(8)).To(BeTrue())
		})

		It("Should bridge two intervals when the gap is filled", func() {
			s.Insert(1, 2, 3)
			s.Insert(5, 6, 7)
			Expect(s).To(HaveLen(2))
			s.Insert(4)
			Expect(s).To(HaveLen(1))
			Expect(s.Size()).To(Equal(7))
		})

		It("Should merge overlapping insertions", func() {
			s.Insert(1, 2, 3, 4, 5)
			s.Insert(3, 4, 5, 6, 7)
			Expect(s).To(HaveLen(1))
			Expect(s.Size()).To(Equal(7))
		})

		It("Should extend an existing interval to the left", func() {
			s.Insert(5, 6, 7, 8, 9)
			s.Insert(3, 4, 5)
			Expect(s).To(HaveLen(1))
			Expect(s.Size()).To(Equal(7))
			Expect(s.Contains(3)).To(BeTrue())
		})

		It("Should extend an existing interval to the right", func() {
			s.Insert(5, 6, 7, 8, 9)
			s.Insert(8, 9, 10, 11)
			Expect(s).To(HaveLen(1))
			Expect(s.Size()).To(Equal(7))
			Expect(s.Contains(11)).To(BeTrue())
		})

		It(
			"Should handle inserting a range fully contained in an existing interval",
			func() {
				s.Insert(1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
				s.Insert(4, 5, 6)
				Expect(s).To(HaveLen(1))
				Expect(s.Size()).To(Equal(10))
			},
		)

		It(
			"Should handle inserting a range that spans multiple existing intervals",
			func() {
				s.Insert(0, 1, 2)
				s.Insert(5, 6, 7)
				s.Insert(10, 11, 12)
				Expect(s).To(HaveLen(3))
				s.Insert(0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12)
				Expect(s).To(HaveLen(1))
				Expect(s.Size()).To(Equal(13))
			},
		)

		It("Should handle zero", func() {
			s.Insert(0)
			Expect(s.Size()).To(Equal(1))
			Expect(s.Contains(0)).To(BeTrue())
			Expect(s.Contains(-1)).To(BeFalse())
			Expect(s.Contains(1)).To(BeFalse())
		})
	})

	Describe("Remove", func() {
		It("Should remove a single element from the middle of a range", func() {
			s.Insert(0, 1, 2, 3, 4, 5, 6, 7, 8, 9)
			s.Remove(5)
			Expect(s).To(HaveLen(2))
			Expect(s.Size()).To(Equal(9))
			Expect(s.Contains(5)).To(BeFalse())
			Expect(s.Contains(4)).To(BeTrue())
			Expect(s.Contains(6)).To(BeTrue())
		})

		It("Should remove from the start of a range", func() {
			s.Insert(0, 1, 2, 3, 4)
			s.Remove(0)
			Expect(s).To(HaveLen(1))
			Expect(s.Size()).To(Equal(4))
			Expect(s.Contains(0)).To(BeFalse())
			Expect(s.Contains(1)).To(BeTrue())
		})

		It("Should remove from the end of a range", func() {
			s.Insert(0, 1, 2, 3, 4)
			s.Remove(4)
			Expect(s).To(HaveLen(1))
			Expect(s.Size()).To(Equal(4))
			Expect(s.Contains(4)).To(BeFalse())
			Expect(s.Contains(3)).To(BeTrue())
		})

		It("Should remove an entire range", func() {
			s.Insert(0, 1, 2)
			s.Insert(5, 6, 7)
			s.Remove(0, 1, 2)
			Expect(s).To(HaveLen(1))
			Expect(s.Size()).To(Equal(3))
			Expect(s.Contains(0)).To(BeFalse())
			Expect(s.Contains(5)).To(BeTrue())
		})

		It("Should remove a contiguous sub-range from the middle", func() {
			s.Insert(0, 1, 2, 3, 4, 5, 6, 7, 8, 9)
			s.Remove(3, 4, 5, 6)
			Expect(s).To(HaveLen(2))
			Expect(s.Size()).To(Equal(6))
			Expect(s.Contains(2)).To(BeTrue())
			Expect(s.Contains(3)).To(BeFalse())
			Expect(s.Contains(6)).To(BeFalse())
			Expect(s.Contains(7)).To(BeTrue())
		})

		It("Should remove elements spanning multiple ranges", func() {
			s.Insert(0, 1, 2, 3, 4)
			s.Insert(10, 11, 12, 13, 14)
			s.Remove(3, 4, 10, 11)
			Expect(s).To(HaveLen(2))
			Expect(s.Size()).To(Equal(6))
			Expect(s.Contains(2)).To(BeTrue())
			Expect(s.Contains(3)).To(BeFalse())
			Expect(s.Contains(10)).To(BeFalse())
			Expect(s.Contains(12)).To(BeTrue())
		})

		It("Should be idempotent for non-existent elements", func() {
			s.Insert(1, 2, 3)
			s.Remove(10, 20, 30)
			Expect(s.Size()).To(Equal(3))
		})

		It("Should be a no-op on an empty set", func() {
			s.Remove(1, 2, 3)
			Expect(s).To(BeEmpty())
		})

		It("Should be a no-op with no arguments", func() {
			s.Insert(1, 2, 3)
			s.Remove()
			Expect(s.Size()).To(Equal(3))
		})

		It("Should remove all elements", func() {
			s.Insert(0, 1, 2, 3, 4)
			s.Remove(0, 1, 2, 3, 4)
			Expect(s).To(BeEmpty())
			Expect(s.Size()).To(Equal(0))
		})

		It("Should handle removing negative numbers", func() {
			s.Insert(-5, -4, -3, -2, -1)
			s.Remove(-3)
			Expect(s).To(HaveLen(2))
			Expect(s.Size()).To(Equal(4))
			Expect(s.Contains(-3)).To(BeFalse())
			Expect(s.Contains(-4)).To(BeTrue())
			Expect(s.Contains(-2)).To(BeTrue())
		})

		It("Should handle a mix of existing and non-existent elements", func() {
			s.Insert(1, 2, 3, 4, 5)
			s.Remove(2, 4, 10, 20)
			Expect(s.Size()).To(Equal(3))
			Expect(s.Contains(2)).To(BeFalse())
			Expect(s.Contains(4)).To(BeFalse())
			Expect(s.Contains(1)).To(BeTrue())
			Expect(s.Contains(3)).To(BeTrue())
			Expect(s.Contains(5)).To(BeTrue())
		})
	})

	Describe("Contains", func() {
		It("Should return true for the first element of a range", func() {
			s.Insert(5, 6, 7, 8, 9)
			Expect(s.Contains(5)).To(BeTrue())
		})

		It("Should return true for the last element of a range", func() {
			s.Insert(5, 6, 7, 8, 9)
			Expect(s.Contains(9)).To(BeTrue())
		})

		It("Should return true for a middle element of a range", func() {
			s.Insert(5, 6, 7, 8, 9)
			Expect(s.Contains(7)).To(BeTrue())
		})

		It("Should return false just before the start of a range", func() {
			s.Insert(5, 6, 7, 8, 9)
			Expect(s.Contains(4)).To(BeFalse())
		})

		It("Should return false just after the end of a range", func() {
			s.Insert(5, 6, 7, 8, 9)
			Expect(s.Contains(10)).To(BeFalse())
		})

		It("Should return false for elements in gaps between ranges", func() {
			s.Insert(1, 2, 3)
			s.Insert(7, 8, 9)
			Expect(s.Contains(5)).To(BeFalse())
		})

		It("Should return false for elements before all ranges", func() {
			s.Insert(10, 11, 12)
			Expect(s.Contains(0)).To(BeFalse())
		})

		It("Should return false for elements after all ranges", func() {
			s.Insert(1, 2, 3)
			Expect(s.Contains(100)).To(BeFalse())
		})

		It("Should return false on an empty set", func() {
			Expect(s.Contains(0)).To(BeFalse())
			Expect(s.Contains(42)).To(BeFalse())
		})

		It("Should handle negative numbers", func() {
			s.Insert(-5, -4, -3)
			Expect(s.Contains(-5)).To(BeTrue())
			Expect(s.Contains(-3)).To(BeTrue())
			Expect(s.Contains(-6)).To(BeFalse())
			Expect(s.Contains(-2)).To(BeFalse())
		})

		It("Should handle a single-element range", func() {
			s.Insert(42)
			Expect(s.Contains(42)).To(BeTrue())
			Expect(s.Contains(41)).To(BeFalse())
			Expect(s.Contains(43)).To(BeFalse())
		})

		It("Should handle multiple ranges with exact boundary checks", func() {
			s.Insert(1, 2, 3)
			s.Insert(10, 11, 12)
			s.Insert(20, 21, 22)
			Expect(s.Contains(1)).To(BeTrue())
			Expect(s.Contains(3)).To(BeTrue())
			Expect(s.Contains(4)).To(BeFalse())
			Expect(s.Contains(9)).To(BeFalse())
			Expect(s.Contains(10)).To(BeTrue())
			Expect(s.Contains(12)).To(BeTrue())
			Expect(s.Contains(13)).To(BeFalse())
			Expect(s.Contains(19)).To(BeFalse())
			Expect(s.Contains(20)).To(BeTrue())
			Expect(s.Contains(22)).To(BeTrue())
			Expect(s.Contains(23)).To(BeFalse())
		})
	})

	Describe("Size", func() {
		It("Should return 0 for an empty set", func() {
			Expect(s.Size()).To(Equal(0))
		})

		It("Should return 1 for a single element", func() {
			s.Insert(42)
			Expect(s.Size()).To(Equal(1))
		})

		It("Should return the correct size for a single contiguous range", func() {
			s.Insert(0, 1, 2, 3, 4, 5, 6, 7, 8, 9)
			Expect(s.Size()).To(Equal(10))
		})

		It("Should return the correct size for multiple ranges", func() {
			s.Insert(0, 1, 2)
			s.Insert(5, 6, 7)
			s.Insert(10, 11, 12)
			Expect(s.Size()).To(Equal(9))
		})

		It("Should increase after insertions", func() {
			Expect(s.Size()).To(Equal(0))
			s.Insert(1, 2, 3)
			Expect(s.Size()).To(Equal(3))
			s.Insert(5, 6)
			Expect(s.Size()).To(Equal(5))
		})

		It("Should decrease after removals", func() {
			s.Insert(0, 1, 2, 3, 4)
			Expect(s.Size()).To(Equal(5))
			s.Remove(2)
			Expect(s.Size()).To(Equal(4))
			s.Remove(0, 1, 3, 4)
			Expect(s.Size()).To(Equal(0))
		})

		It("Should not change for duplicate insertions", func() {
			s.Insert(1, 2, 3)
			Expect(s.Size()).To(Equal(3))
			s.Insert(1, 2, 3)
			Expect(s.Size()).To(Equal(3))
		})

		It("Should not change for removing non-existent elements", func() {
			s.Insert(1, 2, 3)
			Expect(s.Size()).To(Equal(3))
			s.Remove(10, 20)
			Expect(s.Size()).To(Equal(3))
		})
	})

	Describe("Bounds of the type", func() {
		It("Should hold the largest value of the type", func() {
			var u set.Integer[uint8]
			u.Insert(254, 255)
			Expect(u.Contains(254)).To(BeTrue())
			Expect(u.Contains(255)).To(BeTrue())
			Expect(u.Contains(0)).To(BeFalse())
			Expect(u.Size()).To(Equal(uint8(2)))
		})

		It("Should not join the largest and the smallest values", func() {
			var i set.Integer[int8]
			i.Insert(math.MaxInt8, math.MinInt8)
			Expect(i).To(HaveLen(2))
			Expect(i.Contains(math.MaxInt8)).To(BeTrue())
			Expect(i.Contains(math.MinInt8)).To(BeTrue())
			Expect(i.Contains(0)).To(BeFalse())
		})

		It("Should remove the largest value of the type", func() {
			var u set.Integer[uint32]
			u.Insert(math.MaxUint32-2, math.MaxUint32-1, math.MaxUint32)
			u.Remove(math.MaxUint32)
			Expect(u.Contains(math.MaxUint32)).To(BeFalse())
			Expect(u.Contains(math.MaxUint32 - 1)).To(BeTrue())
			Expect(u.Size()).To(Equal(uint32(2)))
		})
	})

	It("Should hold the same integers as a map set", func() {
		r := rand.New(rand.NewPCG(1, 2))
		var u set.Integer[uint8]
		ref := set.New[uint8]()
		for range 2000 {
			nums := make([]uint8, r.IntN(6))
			start := uint8(r.IntN(256))
			for j := range nums {
				nums[j] = start + uint8(j)
			}
			if r.IntN(2) == 0 {
				u.Insert(nums...)
				ref.Add(nums...)
			} else {
				u.Remove(nums...)
				ref.Remove(nums...)
			}
			for n := range 256 {
				Expect(u.Contains(uint8(n))).To(Equal(ref.Contains(uint8(n))))
			}
		}
	})
})
