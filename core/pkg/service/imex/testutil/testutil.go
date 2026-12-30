// Copyright 2026 Synnax Labs, Inc.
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

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/zip"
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
	// Service imports the envelopes.
	Service *imex.Service
	// Type names the record type in the error of a newer version.
	Type string
	// Path is the path of a valid envelope of the record type.
	Path string
	// Parent is the project that the specs import into.
	Parent resource.ID
}

// ItImports adds the specs that an import refuses a zero parent and an envelope of a
// newer version than the Core supports, and that it gives the record a new key.
// imports runs in each spec, so the suite can set up its parts later.
func ItImports(imports func() Imports) {
	ginkgo.It("Should reject a zero parent", func(ctx ginkgo.SpecContext) {
		i := imports()
		gomega.Expect(i.importEnvelope(ctx, i.Path, imex.ImportOptions{})).Error().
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
				"versions/testdata/import_bad_version.json",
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
			id := testutil.MustSucceed(
				i.importEnvelope(ctx, i.Path, imex.ImportOptions{Parent: i.Parent}),
			)
			gomega.Expect(id.Key).
				ToNot(gomega.Equal("11111111-2222-3333-4444-555555555555"))
		},
	)
}

func (i Imports) importEnvelope(
	ctx context.Context,
	path string,
	opts imex.ImportOptions,
) (id resource.ID, err error) {
	ginkgo.GinkgoHelper()
	env := LoadEnvelope(path)
	err = i.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
		id, err = i.Service.Import(ctx, tx, env, opts)
		return err
	})
	return id, err
}
