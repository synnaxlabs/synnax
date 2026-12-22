// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codegen_test

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/codegen"
	"github.com/synnaxlabs/oracle/format"
	. "github.com/synnaxlabs/x/testutil"
)

// fixture writes a minimal repoRoot containing buf.yaml,
// buf.gen.yaml, and one .proto file. The gen template lists no
// plugins so `buf generate` runs successfully without producing any
// output, which is all we need to exercise the cache.
func fixture() string {
	GinkgoHelper()
	root := MustSucceed(os.MkdirTemp("", "buf-fixture"))
	DeferCleanup(func() {
		Expect(os.RemoveAll(root)).To(Succeed())
	})
	Expect(os.MkdirAll(filepath.Join(root, "x"), 0o755)).To(Succeed())
	Expect(
		os.WriteFile(filepath.Join(root, "buf.yaml"), []byte("version: v2\n"), 0o644),
	).To(Succeed())
	Expect(
		os.WriteFile(
			filepath.Join(root, "buf.gen.yaml"),
			[]byte("version: v2\n"),
			0o644,
		),
	).To(Succeed())
	Expect(os.WriteFile(
		filepath.Join(root, "x", "a.proto"),
		[]byte(`syntax = "proto3";`+"\n"+`package x;`+"\n"),
		0o644,
	)).To(Succeed())
	return root
}

// goFormatters returns a registry that runs gofmt over .go files.
func goFormatters() *format.Registry {
	r := format.NewRegistry()
	r.Register(".go", format.NewGo())
	return r
}

var _ = Describe("FindPbGoFiles", func() {
	It("Should find buf outputs and skip other files and directories", func() {
		root := GinkgoT().TempDir()
		write := func(rel string) {
			GinkgoHelper()
			full := filepath.Join(root, rel)
			Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
			Expect(os.WriteFile(full, []byte("package x\n"), 0o644)).To(Succeed())
		}
		write("x/a.pb.go")
		write("x/a_grpc.pb.go")
		write("x/a.go")
		write("x/a.pb.ts")
		write("vendor/v.pb.go")
		write("node_modules/n.pb.go")
		write(".oracle/o.pb.go")
		Expect(codegen.FindPbGoFiles(root)).To(ConsistOf(
			filepath.Join(root, "x/a.pb.go"),
			filepath.Join(root, "x/a_grpc.pb.go"),
		))
	})

	It("Should find buf outputs when the repo root is named build", func() {
		root := filepath.Join(GinkgoT().TempDir(), "build")
		full := filepath.Join(root, "x", "a.pb.go")
		Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(Succeed())
		Expect(os.WriteFile(full, []byte("package x\n"), 0o644)).To(Succeed())
		Expect(codegen.FindPbGoFiles(root)).To(ConsistOf(full))
	})

	It("Should return an error for a missing directory", func() {
		missing := filepath.Join(GinkgoT().TempDir(), "missing")
		Expect(codegen.FindPbGoFiles(missing)).Error().
			To(MatchError(fs.ErrNotExist))
	})
})

var _ = Describe("RunBufGenerate", func() {
	BeforeEach(func() {
		if _, err := exec.LookPath("buf"); err != nil {
			Skip("buf not on PATH")
		}
	})

	It(
		"Should be a cache hit on the second run when nothing changed",
		func(ctx SpecContext) {
			root := fixture()
			cache := format.LoadCache(root)

			first := MustSucceed(
				codegen.RunBufGenerate(ctx, root, nil, goFormatters(), cache),
			)
			Expect(
				first.Cached,
			).To(BeFalse(), "first run cannot be cached: no prior stamp")

			second := MustSucceed(
				codegen.RunBufGenerate(ctx, root, nil, goFormatters(), cache),
			)
			Expect(
				second.Cached,
			).To(BeTrue(), "second run with identical inputs must hit the stamp cache")
		},
	)

	It("Should re-run when a .proto file changes", func(ctx SpecContext) {
		root := fixture()
		cache := format.LoadCache(root)
		MustSucceed(codegen.RunBufGenerate(ctx, root, nil, goFormatters(), cache))

		Expect(os.WriteFile(
			filepath.Join(root, "x", "a.proto"),
			[]byte(`syntax = "proto3";`+"\n"+`package x;`+"\n"+`message M {}`+"\n"),
			0o644,
		)).To(Succeed())

		result := MustSucceed(
			codegen.RunBufGenerate(ctx, root, nil, goFormatters(), cache),
		)
		Expect(result.Cached).To(BeFalse())
	})

	It(
		"Should re-run when changedProtos is non-empty even if the stamp matches",
		func(ctx SpecContext) {
			root := fixture()
			cache := format.LoadCache(root)
			MustSucceed(codegen.RunBufGenerate(ctx, root, nil, goFormatters(), cache))

			// Stamp is fresh; nil changedProtos would be a cache hit.
			// Passing a non-empty changedProtos forces a re-run so the
			// caller can scope generation to a slice of changed files.
			result := MustSucceed(
				codegen.RunBufGenerate(
					ctx, root, []string{"x/a.proto"}, goFormatters(), cache,
				),
			)
			Expect(result.Cached).To(BeFalse())
		},
	)

	It("Should return an error when a buf config does not read", func(ctx SpecContext) {
		root := fixture()
		Expect(os.Mkdir(filepath.Join(root, "buf.lock"), 0o755)).To(Succeed())
		cache := format.LoadCache(root)
		Expect(codegen.RunBufGenerate(
			ctx, root, nil, goFormatters(), cache,
		)).Error().To(MatchError(ContainSubstring("read buf.lock")))
	})
})

// pluginFixture returns a fixture with the protos x/a.proto and x/b.proto, whose
// buf.gen.yaml runs a local plugin that logs each request it gets, and a function that
// reports whether a logged request names a proto.
func pluginFixture() (root string, requested func(proto string) bool) {
	GinkgoHelper()
	root = fixture()
	log := filepath.Join(root, "requests.log")
	plugin := filepath.Join(root, "plugin.sh")
	Expect(os.WriteFile(
		plugin, []byte("#!/bin/sh\ncat >> '"+log+"'\n"), 0o755,
	)).To(Succeed())
	Expect(os.WriteFile(
		filepath.Join(root, "buf.gen.yaml"),
		[]byte("version: v2\nplugins:\n  - local: "+plugin+"\n    out: gen\n"),
		0o644,
	)).To(Succeed())
	Expect(os.WriteFile(
		filepath.Join(root, "x", "b.proto"),
		[]byte(`syntax = "proto3";`+"\n"+`package x;`+"\n"),
		0o644,
	)).To(Succeed())
	return root, func(proto string) bool {
		GinkgoHelper()
		dir := MustSucceed(os.OpenRoot(root))
		defer func() { Expect(dir.Close()).To(Succeed()) }()
		b, err := dir.ReadFile("requests.log")
		if os.IsNotExist(err) {
			return false
		}
		Expect(err).ToNot(HaveOccurred())
		return strings.Contains(string(b), proto)
	}
}

var _ = Describe("RunBufGenerate scoping", func() {
	BeforeEach(func() {
		if _, err := exec.LookPath("buf"); err != nil {
			Skip("buf not on PATH")
		}
	})

	It(
		"Should generate a changed proto that changedProtos does not name",
		func(ctx SpecContext) {
			root, requested := pluginFixture()
			cache := format.LoadCache(root)
			MustSucceed(codegen.RunBufGenerate(ctx, root, nil, goFormatters(), cache))
			Expect(os.Remove(filepath.Join(root, "requests.log"))).To(Succeed())
			for _, name := range []string{"a", "b"} {
				Expect(os.WriteFile(
					filepath.Join(root, "x", name+".proto"),
					[]byte(`syntax = "proto3";`+"\n"+`package x;`+"\n"+
						`message `+name+` {}`+"\n"),
					0o644,
				)).To(Succeed())
			}
			MustSucceed(codegen.RunBufGenerate(
				ctx, root, []string{"x/a.proto"}, goFormatters(), cache,
			))
			Expect(requested("x/b.proto")).To(BeTrue())
		},
	)

	It(
		"Should generate every proto when an output drifted",
		func(ctx SpecContext) {
			root, requested := pluginFixture()
			cache := format.LoadCache(root)
			MustSucceed(codegen.RunBufGenerate(ctx, root, nil, goFormatters(), cache))
			Expect(os.Remove(filepath.Join(root, "requests.log"))).To(Succeed())
			Expect(os.WriteFile(
				filepath.Join(root, "x", "b.pb.go"), []byte("package x\n"), 0o644,
			)).To(Succeed())
			MustSucceed(codegen.RunBufGenerate(
				ctx, root, []string{"x/a.proto"}, goFormatters(), cache,
			))
			Expect(requested("x/b.proto")).To(BeTrue())
		},
	)

	It("Should scope a run to changedProtos when nothing else changed",
		func(ctx SpecContext) {
			root, requested := pluginFixture()
			cache := format.LoadCache(root)
			MustSucceed(codegen.RunBufGenerate(ctx, root, nil, goFormatters(), cache))
			Expect(os.Remove(filepath.Join(root, "requests.log"))).To(Succeed())
			Expect(os.WriteFile(
				filepath.Join(root, "x", "a.proto"),
				[]byte(`syntax = "proto3";`+"\n"+`package x;`+"\n"+`message A {}`+"\n"),
				0o644,
			)).To(Succeed())
			MustSucceed(codegen.RunBufGenerate(
				ctx, root, []string{"x/a.proto"}, goFormatters(), cache,
			))
			Expect(requested("x/a.proto")).To(BeTrue())
			Expect(requested("x/b.proto")).To(BeFalse())
		},
	)

	It("Should scope the run after the previous run formatted its outputs",
		func(ctx SpecContext) {
			root, requested := pluginFixture()
			Expect(os.WriteFile(
				filepath.Join(root, "x", "b.pb.go"),
				[]byte("package x\n\nvar  B = 1\n"),
				0o644,
			)).To(Succeed())
			cache := format.LoadCache(root)
			MustSucceed(codegen.RunBufGenerate(ctx, root, nil, goFormatters(), cache))
			Expect(os.Remove(filepath.Join(root, "requests.log"))).To(Succeed())
			Expect(os.WriteFile(
				filepath.Join(root, "x", "a.proto"),
				[]byte(`syntax = "proto3";`+"\n"+`package x;`+"\n"+`message A {}`+"\n"),
				0o644,
			)).To(Succeed())
			MustSucceed(codegen.RunBufGenerate(
				ctx, root, []string{"x/a.proto"}, goFormatters(), cache,
			))
			Expect(requested("x/a.proto")).To(BeTrue())
			Expect(requested("x/b.proto")).To(BeFalse())
		},
	)

	It("Should leave the output stamp stale when a format fails",
		func(ctx SpecContext) {
			root := fixture()
			cache := format.LoadCache(root)
			MustSucceed(codegen.RunBufGenerate(ctx, root, nil, goFormatters(), cache))
			Expect(os.WriteFile(
				filepath.Join(
					root,
					"x",
					"b.pb.go",
				),
				[]byte("package x\n\nvar = \n"),
				0o644,
			)).To(Succeed())
			for range 2 {
				Expect(codegen.RunBufGenerate(
					ctx, root, nil, goFormatters(), cache,
				)).Error().To(MatchError(ContainSubstring("format buf outputs")))
			}
		},
	)
})

var _ = Describe("RunBufGenerate formatting", func() {
	var (
		root string
		dir  *os.Root
	)

	BeforeEach(func() {
		if _, err := exec.LookPath("buf"); err != nil {
			Skip("buf not on PATH")
		}
		root = fixture()
		dir = MustSucceed(os.OpenRoot(root))
		DeferCleanup(dir.Close)
	})

	write := func(rel, content string) {
		GinkgoHelper()
		Expect(dir.WriteFile(rel, []byte(content), 0o644)).To(Succeed())
	}

	It("Should format the buf outputs", func(ctx SpecContext) {
		write("x/a.pb.go", "package x\n\nvar  A = 1\n")
		write("x/b.pb.go", "package x\n\nvar B = 1\n")
		cache := format.LoadCache(root)
		MustSucceed(codegen.RunBufGenerate(ctx, root, nil, goFormatters(), cache))
		Expect(dir.ReadFile("x/a.pb.go")).To(Equal([]byte("package x\n\nvar A = 1\n")))
		Expect(dir.ReadFile("x/b.pb.go")).To(Equal([]byte("package x\n\nvar B = 1\n")))
	})

	It("Should return an error when an output does not format", func(ctx SpecContext) {
		write("x/a.pb.go", "package x\n\nvar = \n")
		cache := format.LoadCache(root)
		Expect(codegen.RunBufGenerate(
			ctx, root, nil, goFormatters(), cache,
		)).Error().To(MatchError(And(
			ContainSubstring("format buf outputs"),
			ContainSubstring(filepath.Join(root, "x", "a.pb.go")),
		)))
		Expect(dir.ReadFile("x/a.pb.go")).To(Equal([]byte("package x\n\nvar = \n")))
	})

	It("Should return an error when an output is read-only", func(ctx SpecContext) {
		write("x/a.pb.go", "package x\n\nvar  A = 1\n")
		Expect(dir.Chmod("x/a.pb.go", 0o444)).To(Succeed())
		cache := format.LoadCache(root)
		for range 2 {
			Expect(codegen.RunBufGenerate(
				ctx, root, nil, goFormatters(), cache,
			)).Error().To(MatchError(fs.ErrPermission))
		}
		Expect(dir.ReadFile("x/a.pb.go")).To(Equal([]byte("package x\n\nvar  A = 1\n")))
	})
})
