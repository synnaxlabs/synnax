// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fault_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

type addrFault struct{}

func (addrFault) RuntimeError() {}

func (addrFault) Error() string { return "runtime error: fault at an address" }

func (addrFault) Addr() uintptr { return 0xdead }

type record struct{ v int }

var (
	sink    int
	nilRec  *record
	zero    = 0
	indices []int
	nilMap  map[string]int
)

// recoverFrom runs f and returns the value it panics with.
func recoverFrom(f func()) (recovered any) {
	defer func() { recovered = recover() }()
	f()
	return nil
}

var _ = Describe("Guard", func() {
	var exits *ExitRecorder
	BeforeEach(func() { exits = &ExitRecorder{} })

	Describe("Check", func() {
		DescribeTable("Should exit with code 2 on a hardware fault on Windows",
			func(recovered func() any) {
				exits.Guard("windows").Check(recovered())
				Expect(exits.Codes()).To(Equal([]int{2}))
			},
			Entry("a nil pointer dereference panic value", func() any {
				return HardwareFault
			}),
			Entry("an error that wraps a nil pointer dereference", func() any {
				return errors.Wrap(HardwareFault, "recovered by wazero")
			}),
			Entry("a fault that carries its address", func() any {
				return addrFault{}
			}),
		)

		It("Should exit on Windows on the value of a real nil pointer dereference",
			func() {
				if runtime.GOOS == "windows" {
					Skip(
						"recovering a real hardware fault on Windows can corrupt the heap",
					)
				}
				exits.Guard("windows").Check(recoverFrom(func() { sink = nilRec.v }))
				Expect(exits.Codes()).To(Equal([]int{2}))
			},
		)

		It("Should not exit on a hardware fault on other OSes", func() {
			exits.Guard("linux").Check(HardwareFault)
			exits.Guard("darwin").Check(HardwareFault)
			Expect(exits.Codes()).To(BeEmpty())
		})

		It("Should check as the OS that the process runs on by default", func() {
			exits.Guard("").Check(HardwareFault)
			if runtime.GOOS == "windows" {
				Expect(exits.Codes()).To(Equal([]int{2}))
			} else {
				Expect(exits.Codes()).To(BeEmpty())
			}
		})

		DescribeTable("Should not exit on a software panic",
			func(os string, f func()) {
				exits.Guard(os).Check(recoverFrom(f))
				Expect(exits.Codes()).To(BeEmpty())
			},
			Entry("a string on Windows", "windows", func() { panic("cat") }),
			Entry("an error on Windows", "windows", func() {
				panic(errors.New("cat"))
			}),
			Entry("an index out of range on Windows", "windows", func() {
				sink = indices[zero]
			}),
			Entry("a divide by zero on Windows", "windows", func() { sink = 1 / zero }),
			Entry("a write to a nil map on Windows", "windows", func() {
				nilMap["cat"] = 1
			}),
			Entry("a string on Linux", "linux", func() { panic("cat") }),
			Entry("an index out of range on Linux", "linux", func() {
				sink = indices[zero]
			}),
		)

		It("Should not exit when nothing panicked", func() {
			exits.Guard("windows").Check(nil)
			Expect(exits.Codes()).To(BeEmpty())
		})
	})

	Describe("Handler", func() {
		serve := func(ctx context.Context, os string, value any) {
			GinkgoHelper()
			h := exits.Guard(os).Handler(
				http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
					panic(value)
				}),
			)
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", http.NoBody)
			Expect(func() { h.ServeHTTP(httptest.NewRecorder(), req) }).
				To(PanicWith(value))
		}

		It("Should exit on a hardware fault on Windows", func(ctx SpecContext) {
			serve(ctx, "windows", HardwareFault)
			Expect(exits.Codes()).To(Equal([]int{2}))
		})

		It("Should leave a hardware fault to net/http on other OSes", func(
			ctx SpecContext,
		) {
			serve(ctx, "linux", HardwareFault)
			Expect(exits.Codes()).To(BeEmpty())
		})

		DescribeTable("Should leave a software panic to net/http",
			func(ctx SpecContext, os string) {
				serve(ctx, os, "boom")
				Expect(exits.Codes()).To(BeEmpty())
			},
			Entry("on Windows", "windows"),
			Entry("on Linux", "linux"),
		)

		It("Should serve with the handler when it does not panic", func(
			ctx SpecContext,
		) {
			h := exits.Guard("windows").Handler(
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusTeapot)
				}),
			)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequestWithContext(
				ctx, http.MethodGet, "/", http.NoBody,
			))
			Expect(rec.Code).To(Equal(http.StatusTeapot))
			Expect(exits.Codes()).To(BeEmpty())
		})
	})
})
