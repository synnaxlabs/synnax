// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package index_test

import (
	"cmp"
	"math"
	"runtime"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp/internal/index"
	"github.com/synnaxlabs/x/search"
)

// heapAlloc returns the live heap after two collections.
func heapAlloc() int64 {
	runtime.GC()
	runtime.GC()
	var s runtime.MemStats
	runtime.ReadMemStats(&s)
	return int64(s.HeapAlloc)
}

// heapLeft returns the bytes by which stage grows the live heap: the least of several
// runs, each after an open. The live heap also holds what other goroutines, such as the
// HTTP poll of Ginkgo in a parallel run, have at that moment. That differs from run to
// run, and what an index keeps does not. The caller must use the values that open and
// stage read after heapLeft, so that they stay live.
func heapLeft(open, stage func()) int64 {
	const runs = 5
	least := int64(math.MaxInt64)
	for range runs {
		open()
		before := heapAlloc()
		stage()
		least = min(least, heapAlloc()-before)
	}
	return least
}

// bytesPerScope returns the heap bytes that one run of stage in txn and the abort of
// txn allocate, after a first run. MemStats counts the allocations of every goroutine,
// and in a parallel run Ginkgo polls its server over HTTP every 500 ms. Those
// allocations only add bytes, so the least of several short windows is the cost of
// stage alone. Storage that grows across runs passes retained within a few runs, and
// reset then drops it, so each window holds a new allocation.
func bytesPerScope(txn *scope, stage func()) uint64 {
	const (
		windows = 10
		runs    = 10
	)
	run := func() {
		stage()
		txn.end(false)
	}
	run()
	least := uint64(math.MaxUint64)
	for range windows {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for range runs {
			run()
		}
		runtime.ReadMemStats(&after)
		least = min(least, (after.TotalAlloc-before.TotalAlloc)/runs)
	}
	return least
}

const (
	// retained is the room for staged changes that the indexes of big transactions
	// keep.
	retained = 16
	bigTx    = 5000
	// pinLimit is the most heap that one big transaction may leave behind.
	pinLimit = 16 << 10
	// steadyTx is the number of keys that each transaction of a steady load stages.
	steadyTx = 512
)

var _ = Describe("Staged storage across transactions", func() {
	It("Should keep room for the 1,024 staged keys that Gorp gives", func() {
		m := index.NewMulti[*scope, int, string](index.DefaultRetained)
		_, finish := m.Populate()
		finish(nil)
		txn := &scope{}
		stage := func(n int) func() {
			return func() {
				for k := range n {
					m.Stage(txn, k, nil)
				}
			}
		}
		Expect(index.DefaultRetained).To(Equal(1024))
		Expect(bytesPerScope(txn, stage(1024))).To(BeNumerically("<", 64))
		Expect(bytesPerScope(txn, stage(1025))).To(BeNumerically(">", 1024))
	})

	It("Should keep room for 1,024 staged values in a Lookup", func() {
		l := index.NewLookup[*scope, int, string](index.DefaultRetained)
		_, finish := l.Populate()
		finish(nil)
		values := make([]string, 1025)
		for k := range values {
			values[k] = "v" + strconv.Itoa(k)
		}
		txn := &scope{}
		stage := func(n int) func() {
			return func() {
				for k, v := range values[:n] {
					l.Stage(txn, k, v)
				}
			}
		}
		Expect(bytesPerScope(txn, stage(1024))).To(BeNumerically("<", 64))
		Expect(bytesPerScope(txn, stage(1025))).To(BeNumerically(">", 1024))
	})

	It("Should keep room for 1,024 staged texts in a Search", func() {
		s := index.NewSearch[*scope, int](index.DefaultRetained)
		_, finish := s.Populate()
		finish(nil)
		texts := make([]search.Text, 1025)
		for k := range texts {
			texts[k] = search.Text{Primary: []string{"name-" + strconv.Itoa(k)}}
		}
		txn := &scope{}
		stage := func(n int) func() {
			return func() {
				for k, t := range texts[:n] {
					s.Stage(txn, k, t)
				}
			}
		}
		Expect(bytesPerScope(txn, stage(1024))).To(BeNumerically("<", 64))
		Expect(bytesPerScope(txn, stage(1025))).To(BeNumerically(">", 1024))
	})

	DescribeTable(
		"Should reuse its staged storage across transactions of one size",
		func(newEngine func() engine) {
			e := newEngine()
			_, finish := e.Populate()
			finish(nil)
			values := make([]string, steadyTx)
			for k := range values {
				values[k] = "v" + strconv.Itoa(k)
			}
			txn := &scope{}
			Expect(bytesPerScope(txn, func() {
				for k, v := range values {
					e.Stage(txn, k, v)
				}
			})).To(BeNumerically("<", 64))
		},
		Entry("Lookup", func() engine {
			return index.NewLookup[*scope, int, string](index.DefaultRetained)
		}),
		Entry("Sorted", func() engine {
			return index.NewSorted[*scope, int, string](
				cmp.Compare[int],
				index.DefaultRetained,
			)
		}),
	)
})

var _ = Describe("Memory a big transaction leaves behind", func() {
	It(
		"Should not pin the keys of a scope that deletes and restages keys in none",
		func() {
			var m *index.Multi[*scope, int, string]
			left := heapLeft(func() {
				m = index.NewMulti[*scope, int, string](retained)
				insert, finish := m.Populate()
				for k := range bigTx {
					insert(k, nil)
				}
				finish(nil)
			}, func() {
				txn := &scope{}
				for k := range bigTx {
					m.StageDelete(txn, k)
				}
				for k := range bigTx {
					m.Stage(txn, k, nil)
				}
				txn.end(true)
				small := &scope{}
				m.StageDelete(small, 0)
				m.Stage(small, 0, nil)
				small.end(true)
			})
			Expect(m.Holding(nil, false)).To(HaveLen(bigTx))
			Expect(left).To(BeNumerically("<", pinLimit))
		},
	)

	It("Should keep one entry and no memory for a key staged many times", func() {
		var (
			l *index.Lookup[*scope, int, string]
			m *index.Multi[*scope, int, string]
		)
		left := heapLeft(func() {
			l = index.NewLookup[*scope, int, string](retained)
			_, finishLookup := l.Populate()
			finishLookup(nil)
			m = index.NewMulti[*scope, int, string](retained)
			_, finishMulti := m.Populate()
			finishMulti(nil)
		}, func() {
			txn := &scope{}
			for i := range bigTx {
				v := "v" + strconv.Itoa(i)
				l.Stage(txn, 1, v)
				switch i % 3 {
				case 0:
					m.Stage(txn, 1, []string{v})
				case 1:
					m.Stage(txn, 1, nil)
				default:
					m.StageDelete(txn, 1)
				}
			}
			txn.end(true)
		})
		last := "v" + strconv.Itoa(bigTx-1)
		Expect(l.Get(nil, last)).To(ConsistOf(1))
		Expect(l.Get(nil, "v0")).To(BeEmpty())
		// The last stage, at bigTx-1, stages no value.
		Expect((bigTx - 1) % 3).To(Equal(1))
		Expect(m.Holding(nil, false)).To(ConsistOf(1))
		Expect(m.Holding(nil, true)).To(BeEmpty())
		Expect(left).To(BeNumerically("<", pinLimit))
	})

	It("Should keep every key of a big scope and a small one after it", func() {
		m := index.NewMulti[*scope, int, string](index.DefaultRetained)
		insert, finish := m.Populate()
		for k := range 3000 {
			insert(k, nil)
		}
		finish(nil)
		txn := &scope{}
		for k := range 3000 {
			m.StageDelete(txn, k)
		}
		for k := 3000; k < 6000; k++ {
			m.Stage(txn, k, nil)
		}
		for k := 6000; k < 8000; k++ {
			m.Stage(txn, k, []string{"a"})
		}
		txn.end(true)
		small := &scope{}
		m.Stage(small, 1, nil)
		m.StageDelete(small, 6000)
		Expect(m.Holding(small, false)).To(HaveLen(3001))
		small.end(true)
		Expect(m.Holding(nil, false)).To(HaveLen(3001))
		Expect(m.Get(nil, "a")).To(HaveLen(1999))
	})

	It(
		"Should not pin the keys of a scope that creates and deletes new keys",
		func() {
			var m *index.Multi[*scope, int, string]
			left := heapLeft(func() {
				m = index.NewMulti[*scope, int, string](retained)
				_, finish := m.Populate()
				finish(nil)
			}, func() {
				txn := &scope{}
				for k := range bigTx {
					m.Stage(txn, k, nil)
				}
				for k := range bigTx {
					m.StageDelete(txn, k)
				}
				txn.end(true)
			})
			Expect(m.Holding(nil, false)).To(BeEmpty())
			Expect(left).To(BeNumerically("<", pinLimit))
		},
	)

	It(
		"Should not pin the forward map of a Sorted scope that creates and deletes",
		func() {
			var s *index.Sorted[*scope, int, string]
			names := make([]string, bigTx)
			for k := range bigTx {
				names[k] = "name-" + strconv.Itoa(k)
			}
			left := heapLeft(func() {
				s = index.NewSorted[*scope, int, string](cmp.Compare[int], retained)
				_, finish := s.Populate()
				finish(nil)
			}, func() {
				txn := &scope{}
				for k := range bigTx {
					s.Stage(txn, k, names[k])
				}
				for k := range bigTx {
					s.StageDelete(txn, k)
				}
				txn.end(true)
			})
			Expect(s.Len()).To(BeZero())
			Expect(left).To(BeNumerically("<", pinLimit))
			runtime.KeepAlive(names)
		},
	)

	It("Should not pin the texts of a big Search scope", func() {
		var s *index.Search[*scope, int]
		texts := make([]search.Text, bigTx)
		for k := range bigTx {
			texts[k] = search.Text{Primary: []string{"name-" + strconv.Itoa(k)}}
		}
		left := heapLeft(func() {
			s = index.NewSearch[*scope, int](retained)
			_, finish := s.Populate()
			finish(nil)
		}, func() {
			txn := &scope{}
			for k := range bigTx {
				s.Stage(txn, k, texts[k])
			}
			txn.end(false)
		})
		Expect(left).To(BeNumerically("<", pinLimit))
		runtime.KeepAlive(s)
		runtime.KeepAlive(texts)
	})
})
