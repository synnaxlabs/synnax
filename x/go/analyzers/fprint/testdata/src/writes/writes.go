// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writes

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
)

type builder struct{ strings.Builder }

type buffer struct{ *bytes.Buffer }

type logged struct {
	strings.Builder
	w io.Writer
}

type redirected struct{ strings.Builder }

func (r *redirected) Write(p []byte) (int, error) { return os.Stdout.Write(p) }

func noop() {}

func Writes(w io.Writer, f *os.File, sb *strings.Builder, bb *bytes.Buffer) error {
	fmt.Fprint(w, "x")           // want "fmt.Fprint drops its error"
	fmt.Fprintf(f, "%d", 1)      // want "fmt.Fprintf drops its error"
	fmt.Fprintln(os.Stderr, "x") // want "fmt.Fprintln drops its error"
	_, _ = fmt.Fprint(w, "x")    // want "fmt.Fprint drops its error"
	n, _ := fmt.Fprint(w, "x")   // want "fmt.Fprint drops its error"
	defer fmt.Fprint(w, "x")     // want "fmt.Fprint drops its error"
	(fmt.Fprint(w, "x"))         // want "fmt.Fprint drops its error"
	go fmt.Fprint(w, "x")        // want "fmt.Fprint drops its error"
	var r redirected
	fmt.Fprint(&r, "x") // want "fmt.Fprint drops its error"
	var sw io.Writer = sb
	fmt.Fprint(sw, "x") // want "fmt.Fprint drops its error"
	var aw interface{ Write(p []byte) (int, error) } = sb
	fmt.Fprint(aw, "x") // want "fmt.Fprint drops its error"

	fmt.Fprint(sb, "x")
	fmt.Fprintf(bb, "%d", n)
	_, _ = fmt.Fprintln(sb, "x")
	fmt.Fprint(&strings.Builder{}, "x")
	var b builder
	fmt.Fprint(&b, "x")
	var l logged
	fmt.Fprint(&l, "x")
	fmt.Fprint(buffer{bb}, "x")
	fmt.Fprint(&buffer{bb}, "x")
	fmt.Print("x")
	noop()
	if _, err := fmt.Fprint(w, "x"); err != nil {
		return err
	}
	_, err := fmt.Fprint(w, "x")
	return err
}
