// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package series_test

import (
	"math"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/series"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ProgramState", func() {
	var s *series.ProgramState

	BeforeEach(func() {
		s = series.NewProgramState()
	})

	Describe("Store", func() {
		It("Should return a non-zero handle", func() {
			h := s.Store(telem.NewSeriesV[float32](1.0, 2.0))
			Expect(h).ToNot(BeZero())
		})

		It("Should return unique handles for successive stores", func() {
			h1 := s.Store(telem.NewSeriesV[float32](1.0))
			h2 := s.Store(telem.NewSeriesV[float32](2.0))
			h3 := s.Store(telem.NewSeriesV[int32](3))
			Expect(h1).ToNot(Equal(h2))
			Expect(h2).ToNot(Equal(h3))
		})

		It("Should return monotonically increasing handles", func() {
			h1 := s.Store(telem.NewSeriesV[int32](1))
			h2 := s.Store(telem.NewSeriesV[int32](2))
			h3 := s.Store(telem.NewSeriesV[int32](3))
			Expect(h2).To(Equal(h1 + 1))
			Expect(h3).To(Equal(h2 + 1))
		})

		It("Should store empty series", func() {
			h := s.Store(telem.NewSeriesV[float32]())
			ser := MustBeOK(s.Get(h))
			Expect(ser.Len()).To(Equal(int64(0)))
		})

		It("Should store series with boundary float values", func() {
			ser := telem.NewSeriesV(
				math.MaxFloat64, math.SmallestNonzeroFloat64, math.Inf(1), math.NaN(),
			)
			h := s.Store(ser)
			retrieved := MustBeOK(s.Get(h))
			Expect(retrieved.Len()).To(Equal(int64(4)))
			Expect(retrieved.ValueAt[float64](0)).To(Equal(math.MaxFloat64))
			Expect(math.IsNaN(retrieved.ValueAt[float64](3))).To(BeTrue())
		})

		It("Should store series with max/min integer values", func() {
			ser := telem.NewSeriesV[int32](math.MaxInt32, math.MinInt32)
			h := s.Store(ser)
			retrieved := MustBeOK(s.Get(h))
			Expect(retrieved.ValueAt[int32](0)).To(Equal(int32(math.MaxInt32)))
			Expect(retrieved.ValueAt[int32](1)).To(Equal(int32(math.MinInt32)))
		})

		It("Should handle many successive stores", func() {
			handles := make([]uint32, 1000)
			for i := range handles {
				handles[i] = s.Store(telem.NewSeriesV(int32(i)))
			}
			for i, h := range handles {
				ser := MustBeOK(s.Get(h))
				Expect(ser.ValueAt[int32](0)).To(Equal(int32(i)))
			}
		})

		It("Should store different data types", func() {
			h1 := s.Store(telem.NewSeriesV[uint8](255))
			h2 := s.Store(telem.NewSeriesV[int64](math.MaxInt64))
			h3 := s.Store(telem.NewSeriesV[float32](3.14))
			Expect(MustBeOK(s.Get(h1)).DataType).To(Equal(telem.Uint8T))
			Expect(MustBeOK(s.Get(h2)).DataType).To(Equal(telem.Int64T))
			Expect(MustBeOK(s.Get(h3)).DataType).To(Equal(telem.Float32T))
		})
	})

	Describe("Get", func() {
		It("Should retrieve a previously stored series", func() {
			original := telem.NewSeriesV(3.14, 2.71)
			h := s.Store(original)
			retrieved := MustBeOK(s.Get(h))
			Expect(retrieved).To(MatchSeries(original))
		})

		It("Should return false for an unknown handle", func() {
			_, ok := s.Get(999)
			Expect(ok).To(BeFalse())
		})

		It("Should return false for handle zero", func() {
			_, ok := s.Get(0)
			Expect(ok).To(BeFalse())
		})

		It("Should retrieve different series by their handles", func() {
			s1 := telem.NewSeriesV[int32](10, 20)
			s2 := telem.NewSeriesV[float32](1.5)
			h1 := s.Store(s1)
			h2 := s.Store(s2)
			Expect(MustBeOK(s.Get(h1))).To(MatchSeries(s1))
			Expect(MustBeOK(s.Get(h2))).To(MatchSeries(s2))
		})

		It("Should return false for a handle that was cleared", func() {
			h := s.Store(telem.NewSeriesV[float32](1.0))
			s.Clear()
			_, ok := s.Get(h)
			Expect(ok).To(BeFalse())
		})

		It("Should return false for max uint32 handle", func() {
			_, ok := s.Get(math.MaxUint32)
			Expect(ok).To(BeFalse())
		})
	})

	Describe("Mutable", func() {
		It("Should return the stored series of a handle", func() {
			ser := telem.NewSeriesV[int64](1, 2)
			h := s.Store(ser)
			Expect(MustBeOK(s.Mutable(h))).To(Equal(ser))
		})

		It("Should return false for an unknown handle", func() {
			_, ok := s.Mutable(42)
			Expect(ok).To(BeFalse())
		})

		It("Should copy a view one time", func() {
			shared := telem.NewSeriesV[int64](1, 2)
			h := s.StoreView(shared)
			MustBeOK(s.Mutable(h)).SetValueAt(0, int64(9))
			MustBeOK(s.Mutable(h)).SetValueAt(1, int64(8))
			Expect(MustBeOK(s.Get(h)).Unmarshal[int64]()).To(Equal([]int64{9, 8}))
			Expect(shared.Unmarshal[int64]()).To(Equal([]int64{1, 2}))
		})

		It("Should count the copy of a view toward MaxBytes", func() {
			h := s.StoreView(telem.MakeSeries(telem.Uint8T, series.MaxBytes/2+1))
			s.Store(
				telem.MakeSeries(telem.Uint8T, series.MaxBytes/2-series.HandleBytes*2),
			)
			Expect(func() { s.Mutable(h) }).To(PanicWith(series.ErrLimit))
		})
	})

	Describe("SetString", func() {
		It("Should set a sample of the series of a handle", func() {
			h := s.Store(telem.NewSeriesV("a", "b"))
			s.SetString(h, 1, "long")
			Expect(MustBeOK(s.Get(h)).Unmarshal[string]()).
				To(Equal([]string{"a", "long"}))
		})

		It("Should do nothing for an unknown handle", func() {
			s.SetString(999, 0, "a")
			Expect(s.Get(999)).Error().To(BeFalse())
		})

		It("Should not write to the memory that a view shares", func() {
			held := telem.NewSeriesV("a", "b")
			h := s.StoreView(held)
			s.SetString(h, 0, "c")
			Expect(held.Unmarshal[string]()).To(Equal([]string{"a", "b"}))
			Expect(MustBeOK(s.Get(h)).Unmarshal[string]()).
				To(Equal([]string{"c", "b"}))
		})

		It("Should count the growth of a series toward MaxBytes", func() {
			h := s.Store(telem.NewSeriesV(""))
			half := strings.Repeat("a", series.MaxBytes/2)
			s.SetString(h, 0, half)
			s.SetString(h, 0, half)
			Expect(func() { s.SetString(h, 0, half+half) }).
				To(PanicWith(series.ErrLimit))
		})

		It("Should count the whole copy of a view toward MaxBytes", func() {
			held := telem.NewSeriesV("", strings.Repeat("a", series.MaxBytes))
			h := s.StoreView(held)
			Expect(func() { s.SetString(h, 0, "b") }).To(PanicWith(series.ErrLimit))
		})
	})

	Describe("Limits", func() {
		It("Should hold one small series for each of 100,000 samples", func() {
			ser := telem.NewSeriesV[uint8](1)
			for range 100_000 {
				s.Store(ser)
			}
		})

		It("Should count only the handle of a view", func() {
			half := telem.MakeSeries(telem.Uint8T, series.MaxBytes/2-series.HandleBytes)
			for range 100 {
				s.StoreView(half)
			}
		})

		It("Should panic with ErrLimit when views pass MaxBytes", func() {
			ser := telem.NewSeriesV[uint8](1)
			Expect(func() {
				for range series.MaxBytes/series.HandleBytes + 1 {
					s.StoreView(ser)
				}
			}).To(PanicWith(series.ErrLimit))
		})

		It("Should panic with ErrLimit past MaxBytes", func() {
			half := telem.MakeSeries(telem.Uint8T, series.MaxBytes/2-series.HandleBytes)
			s.Store(half)
			s.Store(half)
			Expect(func() { s.Store(telem.NewSeriesV[uint8](1)) }).
				To(PanicWith(series.ErrLimit))
		})

		It("Should accept series again after Clear", func() {
			half := telem.MakeSeries(telem.Uint8T, series.MaxBytes/2-series.HandleBytes)
			s.Store(half)
			s.Store(half)
			s.Clear()
			Expect(s.Store(telem.NewSeriesV[uint8](1))).To(Equal(uint32(1)))
		})
	})

	Describe("Clear", func() {
		It("Should remove all stored series", func() {
			h := s.Store(telem.NewSeriesV[float32](1.0))
			s.Clear()
			_, ok := s.Get(h)
			Expect(ok).To(BeFalse())
		})

		It("Should reset the counter so new handles start from 1", func() {
			s.Store(telem.NewSeriesV[float32](1.0))
			s.Store(telem.NewSeriesV[float32](2.0))
			s.Clear()
			h := s.Store(telem.NewSeriesV[float32](3.0))
			Expect(h).To(Equal(uint32(1)))
		})

		It("Should allow storing new series after clear", func() {
			s.Store(telem.NewSeriesV[float32](1.0))
			s.Clear()
			h := s.Store(telem.NewSeriesV[int64](42))
			retrieved := MustBeOK(s.Get(h))
			Expect(retrieved).To(MatchSeries(telem.NewSeriesV[int64](42)))
		})

		It("Should be safe to call on an already empty state", func() {
			Expect(func() { s.Clear() }).ToNot(Panic())
		})

		It("Should be safe to call multiple times consecutively", func() {
			s.Store(telem.NewSeriesV[int32](1))
			s.Clear()
			s.Clear()
			s.Clear()
			h := s.Store(telem.NewSeriesV[int32](2))
			Expect(h).To(Equal(uint32(1)))
		})

		It("Should clear all handles from a large store", func() {
			for range 500 {
				s.Store(telem.NewSeriesV[int32](1))
			}
			s.Clear()
			_, ok := s.Get(1)
			Expect(ok).To(BeFalse())
			_, ok = s.Get(500)
			Expect(ok).To(BeFalse())
		})
	})

	Describe("Release", func() {
		It("Should delete each handle made since the mark", func() {
			kept := s.Store(telem.NewSeriesV[int32](1))
			m := s.Mark()
			made := s.Store(telem.NewSeriesV[int32](2))
			view := s.StoreView(telem.NewSeriesV[int32](3))
			s.Release(m)
			Expect(MustBeOK(s.Get(kept))).To(MatchSeriesDataV[int32](1))
			_, ok := s.Get(made)
			Expect(ok).To(BeFalse())
			_, ok = s.Get(view)
			Expect(ok).To(BeFalse())
		})

		It(
			"Should not treat a series that reuses the handle of a view as a view",
			func() {
				m := s.Mark()
				view := s.StoreView(telem.NewSeriesV[int32](1))
				s.Release(m)
				stored := telem.NewSeriesV[int32](2)
				Expect(s.Store(stored)).To(Equal(view))
				MustBeOK(s.Mutable(view)).SetValueAt[int32](0, 3)
				Expect(stored).To(MatchSeriesDataV[int32](3))
			},
		)

		It("Should return the bytes of the freed handles to MaxBytes", func() {
			big := telem.Series{
				DataType: telem.Uint8T,
				Data:     make([]byte, series.MaxBytes-series.HandleBytes),
			}
			m := s.Mark()
			s.Store(big)
			s.Release(m)
			s.Store(big)
			Expect(func() { s.StoreView(big) }).To(PanicWith(series.ErrLimit))
		})
	})

	Describe("NewProgramState", func() {
		It("Should create a state where first handle is 1", func() {
			h := s.Store(telem.NewSeriesV[uint8](255))
			Expect(h).To(Equal(uint32(1)))
		})
	})

	Describe("TakeUnitOverflow", func() {
		It("Should return true one time", func() {
			s := series.NewProgramState()
			Expect(s.TakeUnitOverflow()).To(BeFalse())
			s.SetUnitOverflow()
			Expect(s.TakeUnitOverflow()).To(BeTrue())
			s.Clear()
			s.SetUnitOverflow()
			Expect(s.TakeUnitOverflow()).To(BeFalse())
		})
	})
})
