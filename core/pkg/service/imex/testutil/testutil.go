// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil provides helpers for testing imex exporters and importers.
package testutil

import (
	"context"
	"encoding/json/v2"
	"io/fs"
	"os"
	"path/filepath"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/testutil"
)

// LoadEnvelope reads the wire-format envelope fixture at path and unmarshals it into an
// imex.Envelope, binding the codec Decode needs.
func LoadEnvelope(path string) imex.Envelope {
	ginkgo.GinkgoHelper()
	raw := testutil.MustSucceed(os.ReadFile(filepath.Clean(path)))
	var env imex.Envelope
	gomega.Expect(json.Unmarshal(raw, &env)).To(gomega.Succeed())
	return env
}

// WireRoundTrip marshals env to JSON and back, binding the codec Decode needs. Exported
// envelopes carry a body but no codec, so a decode must first pass through the wire.
func WireRoundTrip(env imex.Envelope) imex.Envelope {
	ginkgo.GinkgoHelper()
	b := testutil.MustSucceed(json.Marshal(env))
	var out imex.Envelope
	gomega.Expect(json.Unmarshal(b, &out)).To(gomega.Succeed())
	return out
}

// Contents returns the content of each file of a tree by its path, as an import takes
// them.
func Contents(tree []session.TreeFile) zip.Files {
	ginkgo.GinkgoHelper()
	files := make(zip.Files, len(tree))
	for _, f := range tree {
		files[f.Path] = []byte(testutil.MustSucceed(f.Content()))
	}
	return files
}

// LoadBundle reads the bundle directory rooted at dir into the zip.Files an import
// takes, keyed by slash-separated path from the root. Every regular file in the tree is
// a member, directories included; an empty directory contributes nothing, matching what
// an archive carries.
func LoadBundle(dir string) zip.Files {
	ginkgo.GinkgoHelper()
	files := zip.Files{}
	bundle := os.DirFS(dir)
	gomega.Expect(fs.WalkDir(
		bundle,
		".",
		func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := fs.ReadFile(bundle, path)
			if err != nil {
				return err
			}
			files[path] = data
			return nil
		},
	)).To(gomega.Succeed())
	return files
}

// Imports holds the parts of the import specs that each record type shares.
type Imports struct {
	// DB is the database that each import runs in a transaction of.
	DB *gorp.DB
	// Service imports the envelopes and exports the records.
	Service *imex.Service
	// Type is the record type.
	Type string
	// Path is the path of a valid envelope of the record type.
	Path string
	// Parent is the project that the specs import into.
	Parent resource.ID
}

// ExpectLifts asserts that env, the export of a record, lifts to the same file.
func ExpectLifts(
	ctx context.Context,
	importer interface {
		Lift(ctx context.Context, env imex.Envelope) (imex.Envelope, error)
	},
	env imex.Envelope,
) {
	ginkgo.GinkgoHelper()
	lifted := testutil.MustSucceed(importer.Lift(ctx, WireRoundTrip(env)))
	gomega.Expect(string(testutil.MustSucceed(json.Marshal(lifted)))).
		To(gomega.Equal(string(testutil.MustSucceed(json.Marshal(env)))))
}

// ItImports adds the specs that an import refuses a zero parent and an envelope of a
// newer version than the Core supports, that it gives the record a new key or replaces
// the record that the options name, that Format matches the exported files, and that an
// exported file lifts to itself. imports runs in each spec, so the suite can set up its
// parts later.
func ItImports(imports func() Imports) {
	ginkgo.It("Should reject a zero parent", func(ctx ginkgo.SpecContext) {
		i := imports()
		gomega.Expect(
			i.importEnvelope(ctx, LoadEnvelope(i.Path), imex.ImportOptions{}),
		).Error().
			To(gomega.SatisfyAll(
				gomega.MatchError(gomega.ContainSubstring(
					`parent: must be a project, got ""`,
				)),
				gomega.MatchError(gomega.ContainSubstring("validation error")),
			))
	})
	ginkgo.It(
		"Should reject an envelope newer than the supported version",
		func(ctx ginkgo.SpecContext) {
			i := imports()
			gomega.Expect(i.importEnvelope(
				ctx,
				LoadEnvelope("versions/testdata/import_bad_version.json"),
				imex.ImportOptions{Parent: i.Parent},
			)).Error().To(gomega.SatisfyAll(
				gomega.MatchError(gomega.ContainSubstring(
					"this Core supports %q up to version", i.Type,
				)),
				gomega.MatchError(
					gomega.ContainSubstring("the file has version 99"),
				),
			))
		},
	)
	ginkgo.It(
		"Should generate a fresh key, discarding the key on the wire",
		func(ctx ginkgo.SpecContext) {
			i := imports()
			id := testutil.MustSucceed(i.importEnvelope(
				ctx, LoadEnvelope(i.Path), imex.ImportOptions{Parent: i.Parent},
			))
			gomega.Expect(id.Key).
				ToNot(gomega.Equal("11111111-2222-3333-4444-555555555555"))
		},
	)
	ginkgo.It(
		"Should replace the record that the options name",
		func(ctx ginkgo.SpecContext) {
			i := imports()
			opts := imex.ImportOptions{Parent: i.Parent}
			env := LoadEnvelope(i.Path)
			id := testutil.MustSucceed(i.importEnvelope(ctx, env, opts))
			env.Name, opts.Record = "Replaced", &id
			gomega.Expect(i.importEnvelope(ctx, env, opts)).To(gomega.Equal(id))
			gomega.Expect(i.Service.Export(ctx, i.DB, id)).
				To(gomega.HaveField("Name", "Replaced"))
		},
	)
	ginkgo.It(
		"Should return not found for a record to replace that does not exist",
		func(ctx ginkgo.SpecContext) {
			i := imports()
			gomega.Expect(i.importEnvelope(
				ctx,
				LoadEnvelope(i.Path),
				imex.ImportOptions{Parent: i.Parent, Record: &resource.ID{
					Type: resource.Type(i.Type), Key: uuid.New().String(),
				}},
			)).Error().To(gomega.MatchError(query.ErrNotFound))
		},
	)
	ginkgo.It(
		"Should report the form of the files that an export writes",
		func(ctx ginkgo.SpecContext) {
			i := imports()
			id := testutil.MustSucceed(i.importEnvelope(
				ctx, LoadEnvelope(i.Path), imex.ImportOptions{Parent: i.Parent},
			))
			env := testutil.MustSucceed(i.Service.Export(ctx, i.DB, id))
			gomega.Expect(i.Service.Format(env)).To(gomega.SatisfyAll(
				gomega.HaveField("Type", id.Type),
				gomega.HaveField("Version", env.Version),
			))
		},
	)
	ginkgo.It(
		"Should lift an exported file to the same file",
		func(ctx ginkgo.SpecContext) {
			i := imports()
			id := testutil.MustSucceed(i.importEnvelope(
				ctx, LoadEnvelope(i.Path), imex.ImportOptions{Parent: i.Parent},
			))
			ExpectLifts(
				ctx, i.Service, testutil.MustSucceed(i.Service.Export(ctx, i.DB, id)),
			)
		},
	)
	ginkgo.It(
		"Should refuse to lift an envelope newer than the supported version",
		func(ctx ginkgo.SpecContext) {
			gomega.Expect(imports().Service.Lift(
				ctx, LoadEnvelope("versions/testdata/import_bad_version.json"),
			)).Error().To(gomega.MatchError(
				gomega.ContainSubstring("and the file has version"),
			))
		},
	)
}

func (i Imports) importEnvelope(
	ctx context.Context,
	env imex.Envelope,
	opts imex.ImportOptions,
) (id resource.ID, err error) {
	err = i.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
		id, err = i.Service.Import(ctx, tx, env, opts)
		return err
	})
	return id, err
}
