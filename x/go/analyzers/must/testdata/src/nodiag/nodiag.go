// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package nodiag

import (
	"github.com/synnaxlabs/x/diagnostics"
) // want "missing diagnostics testutil import"

func Expect(any) Assertion             { return Assertion{} }
func BeTrue() any                      { return nil }
func BeFalse() any                     { return nil }
func Eventually(args ...any) Assertion { return Assertion{} }

type Assertion struct{}

func (Assertion) To(any, ...any)     {}
func (Assertion) Should(any, ...any) {}
func (Assertion) ToNot(any, ...any)  {}

type Gomega struct{}

func (Gomega) Expect(any) Assertion { return Assertion{} }

type result struct{}

func (result) Ok() bool    { return true }
func (result) Empty() bool { return true }

type program struct{ diags diagnostics.Diagnostics }

func flagged(p *program, files *diagnostics.Files) {
	var d diagnostics.Diagnostics
	Expect(d.Ok()).To(BeTrue())        // want `^Expect\(d\.Ok\(\)\)\.To\(BeTrue\(\)\) can be replaced with Expect\(d\)\.To\(HaveNoDiagnostics\(\)\)$`
	Expect(d.Empty()).Should(BeTrue()) // want `^Expect\(d\.Empty\(\)\)\.Should\(BeTrue\(\)\) can be replaced with Expect\(d\)\.Should\(HaveNoDiagnostics\(\)\)$`
	ptr := &p.diags
	Expect(ptr.Ok()).Should(BeTrue())                   // want "can be replaced with Expect"
	Expect(ptr.Empty()).To(BeTrue())                    // want "can be replaced with Expect"
	Expect(p.diags.Ok()).To(BeTrue(), "no diagnostics") // want "can be replaced with Expect"
	Expect(files.Ok()).To(BeTrue())                     // want "can be replaced with Expect"
	Expect(ptr == nil || ptr.Ok()).To(BeTrue())         // want `^Expect\(ptr == nil \|\| ptr\.Ok\(\)\)\.To\(BeTrue\(\)\) can be replaced with Expect\(ptr\)\.To\(HaveNoDiagnostics\(\)\)$`
	Expect(nil == files || files.Ok()).Should(BeTrue()) // want "can be replaced with Expect"
	Expect(ptr == nil || ptr.Empty()).To(BeTrue())      // want "can be replaced with Expect"
	Eventually(func() {
		Expect(files.Ok()).To(BeTrue()) // want "can be replaced with Expect"
	})
}

func notFlagged(
	d diagnostics.Diagnostics,
	r result,
	ptr, other *diagnostics.Diagnostics,
) {
	Expect(ptr != nil && ptr.Ok()).To(BeTrue())
	Expect(ptr == nil || isOK()).To(BeTrue())
	Expect(ptr != nil || ptr.Ok()).To(BeTrue())
	Expect(isOK() || ptr.Ok()).To(BeTrue())
	Expect(other == nil || ptr.Ok()).To(BeTrue())
	Expect(r.Ok()).To(BeTrue())
	Expect(r.Empty()).To(BeTrue())
	Expect(d.Ok()).To(BeFalse())
	Expect(d.Empty()).Should(BeFalse())
	var g Gomega
	g.Expect(d.Ok()).To(BeTrue())
	Expect(d.Ok()).ToNot(BeTrue())
	Expect(isOK()).To(BeTrue())
	Expect(diagnostics.Empty()).To(BeTrue())
	var i interface{ Ok() bool }
	Expect(i.Ok()).To(BeTrue())
}

func isOK() bool { return true }

func valid(x *diagnostics.Diagnostics) bool { return x == nil || x.Ok() }
