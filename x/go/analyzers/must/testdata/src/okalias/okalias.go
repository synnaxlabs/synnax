// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package okalias

import (
	xtestutil "github.com/synnaxlabs/x/testutil"
)

func Expect(any) Assertion             { return Assertion{} }
func BeTrue() any                      { return nil }
func Eventually(args ...any) Assertion { return Assertion{} }
func Succeed() any                     { return nil }

type Assertion struct{}

func (Assertion) To(any)     {}
func (Assertion) Should(any) {}
func (Assertion) ToNot(any)  {}

type Gomega struct{}

func (Gomega) Expect(any) Assertion { return Assertion{} }

func get() (int, bool)            { return 0, true }
func getTwo() (int, string, bool) { return 0, "", true }
func write() (int, bool, error)   { return 0, true, nil }
func getInts() (int, int)         { return 0, 0 }
func getFirst() (bool, int)       { return true, 0 }

func flagged() {
	v, ok := get() // want `^Expect\(ok\)\.To\(BeTrue\(\)\) can be replaced with MustBeOK$`
	Expect(ok).To(BeTrue())
	_ = v

	_, found := get() // want `^Expect\(found\)\.Should\(BeTrue\(\)\) can be replaced with MustBeOK$`
	Expect(found).Should(BeTrue())

	w, wOK := get() // want "can be replaced with MustBeOK"
	_ = w + 1
	Expect(wOK).To(BeTrue())

	var x int
	x, xOK := get() // want "can be replaced with MustBeOK"
	Expect(xOK).To(BeTrue())
	_ = x
	_ = xtestutil.MustSucceed[int]
}

func notFlagged() {
	m := map[string]int{}
	_, inMapOK := m["a"]
	Expect(inMapOK).To(BeTrue())

	var a any
	_, isIntOK := a.(int)
	Expect(isIntOK).To(BeTrue())

	v, ok := get()
	Expect(ok).To(BeTrue())
	_ = v
	_ = ok

	_, _, twoOK := getTwo()
	Expect(twoOK).To(BeTrue())

	_, skippedOK := xtestutil.MustSucceed2(write())
	Expect(skippedOK).To(BeTrue())

	_, changed := get()
	Expect(changed).To(BeTrue())

	firstOK, _ := getFirst()
	Expect(firstOK).To(BeTrue())

	_, deniedOK := get()
	Expect(deniedOK).ToNot(BeTrue())

	_, n := getInts()
	Expect(n).To(BeTrue())

	var g Gomega
	_, gOK := get()
	g.Expect(gOK).To(BeTrue())

	Eventually(func() {
		_, eOK := get()
		Expect(eOK).To(BeTrue())
	}).Should(Succeed())
}
