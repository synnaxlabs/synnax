// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package surface

import (
	"bytes"
	"context"
	"encoding/json"
	"go/scanner"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// Affected returns the first path of changed that can change what the package pkg
// builds, or "" when none can. The paths of changed and pkg are slash-separated and
// relative to the roots of the checkouts base and head. A path can change the build
// when it is a go.mod, go.sum, or go.work file, a file that a package pkg imports
// embeds, or a file in the directory of such a package. A test file cannot, and neither
// can a Go file whose changes are only comments that are not directives.
func Affected(
	ctx context.Context,
	base, head, pkg string,
	changed []string,
) (file string, err error) {
	dirs, embeds := make(set.Set[string]), make(set.Set[string])
	for _, root := range []string{base, head} {
		if err = addInputs(ctx, root, pkg, dirs, embeds); err != nil {
			return "", err
		}
	}
	baseRoot, err := os.OpenRoot(base)
	if err != nil {
		return "", err
	}
	defer func() {
		if err = errors.Combine(err, baseRoot.Close()); err != nil {
			file = ""
		}
	}()
	headRoot, err := os.OpenRoot(head)
	if err != nil {
		return "", err
	}
	defer func() {
		if err = errors.Combine(err, headRoot.Close()); err != nil {
			file = ""
		}
	}()
	for _, p := range changed {
		var ok bool
		if ok, err = affects(baseRoot, headRoot, p, dirs, embeds); err != nil {
			return "", err
		}
		if ok {
			return p, nil
		}
	}
	return "", nil
}

func affects(
	base, head *os.Root,
	p string,
	dirs, embeds set.Set[string],
) (bool, error) {
	switch path.Base(p) {
	case "go.mod", "go.sum", "go.work":
		return true, nil
	}
	if embeds.Contains(p) {
		return true, nil
	}
	if !dirs.Contains(path.Dir(p)) || strings.HasSuffix(p, "_test.go") {
		return false, nil
	}
	if !strings.HasSuffix(p, ".go") {
		return true, nil
	}
	a, errA := base.ReadFile(filepath.FromSlash(p))
	b, errB := head.ReadFile(filepath.FromSlash(p))
	if errors.Is(errA, os.ErrNotExist) || errors.Is(errB, os.ErrNotExist) {
		return true, nil
	}
	if err := errors.Combine(errA, errB); err != nil {
		return false, err
	}
	return !sameCode(a, b), nil
}

// addInputs adds the directory of each package that pkg imports from inside root to
// dirs, and each file those packages embed to embeds. It skips the standard library and
// the module cache without resolving their links, which can fail on Windows.
func addInputs(
	ctx context.Context,
	root, pkg string,
	dirs, embeds set.Set[string],
) error {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(
		ctx,
		"go",
		"list",
		"-deps",
		"-json=Dir,EmbedFiles,Module",
		".",
	)
	cmd.Dir = filepath.Join(root, filepath.FromSlash(pkg))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return errors.Wrapf(err, "go list in %s: %s", cmd.Dir, stderr.String())
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p struct {
			Dir        string
			EmbedFiles []string
			Module     *module
		}
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if !p.Module.local() {
			continue
		}
		dir, err := filepath.EvalSymlinks(p.Dir)
		if err != nil {
			return err
		}
		// A replace can point outside root, on Windows even to another drive, where Rel
		// fails.
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		if rel == ".." || strings.HasPrefix(rel, "../") {
			continue
		}
		dirs.Add(rel)
		for _, f := range p.EmbedFiles {
			embeds.Add(path.Join(rel, f))
		}
	}
}

// module is the module of a package as go list prints it.
type module struct {
	Main    bool
	Replace *struct{ Version string }
}

// local reports whether m is a main module or one replaced by a local directory. A
// package of the standard library has no module.
func (m *module) local() bool {
	return m != nil && (m.Main || m.Replace != nil && m.Replace.Version == "")
}

type lexeme struct {
	tok token.Token
	lit string
}

// sameCode reports whether the Go source files a and b hold the same tokens when
// comments that are not directives are left out. When a directive comes before the
// package clause, the text before the clause must match too: a blank line or a block
// comment there decides whether Go reads a build constraint. A file that imports "C"
// keeps every comment, since cgo reads them.
func sameCode(a, b []byte) bool {
	la, ha, okA := lex(a)
	lb, hb, okB := lex(b)
	return okA && okB && slices.Equal(la, lb) && bytes.Equal(ha, hb)
}

// lex returns the tokens of src and, when a directive comes before the package clause,
// the text before that clause.
func lex(src []byte) ([]lexeme, []byte, bool) {
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	failed := false
	var s scanner.Scanner
	s.Init(
		file,
		src,
		func(token.Position, string) { failed = true },
		scanner.ScanComments,
	)
	var (
		out             []lexeme
		header          []byte
		cgo, inHeader   = false, true
		headerDirective bool
	)
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if inHeader && tok == token.PACKAGE {
			inHeader = false
			if headerDirective {
				header = src[:file.Offset(pos)]
			}
		}
		if inHeader && tok == token.COMMENT && directive(lit) {
			headerDirective = true
		}
		if tok == token.STRING && lit == `"C"` {
			cgo = true
		}
		out = append(out, lexeme{tok: tok, lit: lit})
	}
	if !cgo {
		out = slices.DeleteFunc(out, func(l lexeme) bool {
			return l.tok == token.COMMENT && !directive(l.lit)
		})
	}
	return out, header, !failed
}

// directive matches the comments that the Go toolchain reads: //go:build, //go:embed,
// and any other //name:value, //line, //extern, //export, and // +build.
func directive(c string) bool {
	if strings.HasPrefix(c, "/*line ") || strings.HasPrefix(c, "// +build") {
		return true
	}
	c, ok := strings.CutPrefix(c, "//")
	if !ok {
		return false
	}
	for _, p := range []string{"line ", "extern ", "export "} {
		if strings.HasPrefix(c, p) {
			return true
		}
	}
	name, value, ok := strings.Cut(c, ":")
	if !ok || name == "" || value == "" || !lowerAlnum(value[0]) {
		return false
	}
	for i := range len(name) {
		if !lowerAlnum(name[i]) {
			return false
		}
	}
	return true
}

func lowerAlnum(c byte) bool { return 'a' <= c && c <= 'z' || '0' <= c && c <= '9' }
