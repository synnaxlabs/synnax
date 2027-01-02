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
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// LoadEnvelope reads the wire-format envelope fixture at path and unmarshals it into an
// imex.Envelope, binding the codec Decode needs.
func LoadEnvelope(path string) imex.Envelope {
	ginkgo.GinkgoHelper()
	return read(testutil.MustSucceed(os.ReadFile(filepath.Clean(path))))
}

// WireRoundTrip marshals env to JSON and back, binding the codec Decode needs. Exported
// envelopes carry a body but no codec, so a decode must first pass through the wire.
func WireRoundTrip(env imex.Envelope) imex.Envelope {
	ginkgo.GinkgoHelper()
	return read(testutil.MustSucceed(json.Marshal(env)))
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
	itReplaces(imports)
	itLifts(imports)
}

// itReplaces adds the specs of ItImports for a record that the options name.
func itReplaces(imports func() Imports) {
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
}

// itLifts adds the specs of ItImports for Format and Lift.
func itLifts(imports func() Imports) {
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

// ItDecodes adds the specs of decode, which decodes the files of type t at version
// latest: that the record takes the name of the envelope, has no key, and matches want,
// and that decode refuses a version that the Core does not read. fields are the
// settings in the file, such as `"path":"1,0"`, or "" for a type that has none.
func ItDecodes[R any](
	t resource.Type,
	latest imex.Version,
	decode func(context.Context, imex.Envelope) (R, error),
	fields string,
	want types.GomegaMatcher,
) {
	if fields != "" {
		fields = "," + fields
	}
	file := func(version imex.Version) imex.Envelope {
		ginkgo.GinkgoHelper()
		return read(fmt.Appendf(
			nil,
			`{"version":%d,"type":%q,"name":"Fridge","key":%q%s}`,
			version,
			t,
			uuid.New(),
			fields,
		))
	}
	ginkgo.It(
		"Should decode the settings of a file under the name of the envelope",
		func(ctx ginkgo.SpecContext) {
			env := file(latest)
			env.Name = "Cryostat"
			gomega.Expect(decode(ctx, env)).To(gomega.SatisfyAll(
				gomega.HaveField("Key", uuid.Nil()),
				gomega.HaveField("Name", "Cryostat"),
				want,
			))
		},
	)
	ginkgo.It(
		"Should refuse a version that the Core does not read",
		func(ctx ginkgo.SpecContext) {
			gomega.Expect(decode(ctx, file(99))).Error().To(gomega.SatisfyAll(
				gomega.MatchError(validate.ErrValidation),
				gomega.MatchError(gomega.ContainSubstring(
					"this Core supports %q up to version", t,
				)),
				gomega.MatchError(
					gomega.ContainSubstring("the file has version 99"),
				),
			))
		},
	)
}

// Devices holds the parts of the import specs that each device type shares.
type Devices struct {
	// Tx is the transaction that each import writes on.
	Tx gorp.Tx
	// Service imports and exports the devices.
	Service imex.ImportExporter
	// Stored is a stored Global device in no group.
	Stored resource.ID
	// Rack is the rack of a new device.
	Rack resource.ID
}

// ItImportsDevices adds the import specs of a device type that a person sets up: those
// of an import over a stored device, and that an import with no record makes a device
// with a new key on the rack of the options. devices runs in each spec.
func ItImportsDevices(devices func(ginkgo.SpecContext) Devices) {
	itReplacesDevices(devices)
	ginkgo.It(
		"Should make a device with a new key on the rack of the options",
		func(ctx ginkgo.SpecContext) {
			d := devices(ctx)
			text := d.renamed(ctx)
			id := testutil.MustSucceed(
				d.write(ctx, read(text), imex.ImportOptions{Tree: true, Rack: d.Rack}),
			)
			gomega.Expect(id).To(gomega.SatisfyAll(
				gomega.HaveField("Type", d.Service.Type()),
				gomega.HaveField("Key", gomega.Not(gomega.Equal(d.Stored.Key))),
			))
			gomega.Expect(d.text(ctx, id)).To(gomega.MatchJSON(text))
		},
	)
	ginkgo.It("Should refuse a new device with no rack", func(ctx ginkgo.SpecContext) {
		d := devices(ctx)
		gomega.Expect(
			d.write(ctx, read(d.renamed(ctx)), imex.ImportOptions{Tree: true}),
		).Error().To(gomega.SatisfyAll(
			gomega.MatchError(validate.ErrValidation),
			gomega.MatchError(gomega.ContainSubstring("rack: pick the rack")),
		))
	})
}

// ItImportsFoundDevices adds the import specs of a device type that only a scan makes:
// those of an import over a stored device, and that an import with no record is
// refused. devices runs in each spec.
func ItImportsFoundDevices(devices func(ginkgo.SpecContext) Devices) {
	itReplacesDevices(devices)
	ginkgo.It(
		"Should refuse a device that no scan found",
		func(ctx ginkgo.SpecContext) {
			d := devices(ctx)
			gomega.Expect(d.write(
				ctx, read(d.renamed(ctx)), imex.ImportOptions{Tree: true, Rack: d.Rack},
			)).Error().To(gomega.SatisfyAll(
				gomega.MatchError(validate.ErrValidation),
				gomega.MatchError(gomega.ContainSubstring(fmt.Sprintf(
					`no %s named "Cryostat" is in Global`, resource.Noun(d.Stored.Type),
				))),
			))
		},
	)
}

// itReplacesDevices adds the specs of an import over a stored device, and of the form
// of its files.
func itReplacesDevices(devices func(ginkgo.SpecContext) Devices) {
	ginkgo.It("Should report the form of its files", func(ctx ginkgo.SpecContext) {
		d := devices(ctx)
		stored := testutil.MustSucceed(d.Service.Export(ctx, d.Tx, d.Stored))
		gomega.Expect(d.Service.Type()).To(gomega.Equal(d.Stored.Type))
		gomega.Expect(d.Service.Match(map[string]any{"name": "Fridge"})).
			To(gomega.BeFalse())
		gomega.Expect(d.Service.RequiresLinks()).To(gomega.BeFalse())
		gomega.Expect(d.Service.Format("")).To(gomega.SatisfyAll(
			gomega.HaveField("Type", d.Stored.Type),
			gomega.HaveField("Version", stored.Version),
		))
	})
	ginkgo.It("Should lift a file of today to itself", func(ctx ginkgo.SpecContext) {
		d := devices(ctx)
		ExpectLifts(
			ctx, d.Service, testutil.MustSucceed(d.Service.Export(ctx, d.Tx, d.Stored)),
		)
	})
	ginkgo.It(
		"Should store a file over the device that the options name",
		func(ctx ginkgo.SpecContext) {
			d := devices(ctx)
			text := d.renamed(ctx)
			gomega.Expect(d.write(
				ctx,
				d.over(ctx, text),
				imex.ImportOptions{Tree: true, Record: &d.Stored},
			)).To(gomega.Equal(d.Stored))
			gomega.Expect(d.text(ctx, d.Stored)).To(gomega.MatchJSON(text))
		},
	)
	ginkgo.It(
		"Should return not found for a device to replace that does not exist",
		func(ctx ginkgo.SpecContext) {
			d := devices(ctx)
			gone := resource.ID{Type: d.Stored.Type, Key: uuid.New().String()}
			gomega.Expect(d.write(
				ctx,
				d.over(ctx, d.renamed(ctx)),
				imex.ImportOptions{Tree: true, Record: &gone},
			)).Error().To(gomega.MatchError(query.ErrNotFound))
		},
	)
	ginkgo.DescribeTable("Should refuse a file and leave the device as it is",
		func(ctx ginkgo.SpecContext, opts imex.ImportOptions, message string) {
			d := devices(ctx)
			before := d.text(ctx, d.Stored)
			opts.Record = &d.Stored
			env := d.over(ctx, d.renamed(ctx))
			gomega.Expect(d.write(ctx, env, opts)).Error().To(gomega.SatisfyAll(
				gomega.MatchError(validate.ErrValidation),
				gomega.MatchError(gomega.ContainSubstring(message)),
			))
			gomega.Expect(d.text(ctx, d.Stored)).To(gomega.MatchJSON(before))
		},
		ginkgo.Entry("a file that is not of a tree",
			imex.ImportOptions{}, "cannot be imported by itself"),
		ginkgo.Entry("a group that does not exist",
			imex.ImportOptions{Tree: true, Group: new(uuid.New())}, "group: "),
	)
}

// renamed returns the text of the file of the stored device, under the name Cryostat.
func (d Devices) renamed(ctx context.Context) []byte {
	ginkgo.GinkgoHelper()
	var body map[string]any
	gomega.Expect(json.Unmarshal(d.text(ctx, d.Stored), &body)).To(gomega.Succeed())
	body["name"] = "Cryostat"
	return testutil.MustSucceed(json.Marshal(body))
}

// read returns the envelope of text, a file.
func read(text []byte) imex.Envelope {
	ginkgo.GinkgoHelper()
	var env imex.Envelope
	gomega.Expect(json.Unmarshal(text, &env)).To(gomega.Succeed())
	return env
}

// over returns the envelope of text with the fields of the stored device that a file
// leaves out, as an apply over the device decodes it.
func (d Devices) over(ctx context.Context, text []byte) imex.Envelope {
	ginkgo.GinkgoHelper()
	env := read(text)
	stored := testutil.MustSucceed(d.Service.Export(ctx, d.Tx, d.Stored))
	return testutil.MustSucceed(env.Keep(stored, nil, nil))
}

// text returns the file of the device id.
func (d Devices) text(ctx context.Context, id resource.ID) []byte {
	ginkgo.GinkgoHelper()
	env := testutil.MustSucceed(d.Service.Export(ctx, d.Tx, id))
	return testutil.MustSucceed(json.Marshal(env))
}

func (d Devices) write(
	ctx context.Context,
	env imex.Envelope,
	opts imex.ImportOptions,
) (resource.ID, error) {
	write, err := d.Service.Decode(ctx, env)
	if err != nil {
		return resource.ID{}, err
	}
	return write(ctx, d.Tx, opts)
}
