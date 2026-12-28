// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type body struct {
	Name  string `json:"name"`
	Field string `json:"field"`
}

var _ = Describe("LoadEnvelope", func() {
	It("Should read a fixture and bind a codec so the envelope decodes", func() {
		env := LoadEnvelope("testdata/envelope.json")
		Expect(env.Version).To(Equal(imex.Version(1)))
		Expect(env.Type).To(Equal("test"))
		Expect(env.Name).To(Equal("fixture"))
		Expect(MustSucceed(env.Decode[body]())).
			To(Equal(body{Name: "fixture", Field: "value"}))
	})
})

var _ = Describe("WireRoundTrip", func() {
	It("Should preserve headers and bind a codec so the envelope decodes", func() {
		env := imex.Envelope{Version: 1, Type: "test", Name: "roundtrip"}
		r := body{Name: "roundtrip", Field: "value"}
		Expect(env.Encode(r)).To(Succeed())
		out := WireRoundTrip(env)
		Expect(out.Version).To(Equal(imex.Version(1)))
		Expect(out.Type).To(Equal("test"))
		Expect(out.Name).To(Equal("roundtrip"))
		Expect(MustSucceed(out.Decode[body]())).To(Equal(r))
	})
})

var _ = Describe("ExpectLifts", func() {
	It("Should pass for an importer that gives the same file", func(ctx SpecContext) {
		env := imex.Envelope{Version: 1, Type: "test", Name: "lifted"}
		Expect(env.Encode(struct{}{})).To(Succeed())
		ExpectLifts(ctx, records{}, env)
	})
	It("Should fail for an importer that gives another file", func(ctx SpecContext) {
		env := imex.Envelope{Version: 1, Type: "test", Name: "lifted"}
		Expect(env.Encode(body{Name: env.Name, Field: "value"})).To(Succeed())
		Expect(InterceptGomegaFailures(func() {
			ExpectLifts(ctx, records{}, env)
		})).To(HaveLen(1))
	})
})

var _ = Describe("Contents", func() {
	It("Should return the content of each file by its path", func() {
		env := imex.Envelope{Version: 1, Type: "test", Name: "fixture"}
		Expect(env.Encode(map[string]any{})).To(Succeed())
		Expect(Contents([]session.TreeFile{
			{Path: "tests/fixture.json", Envelope: env},
			{Path: "arc/interlock.arc", Text: new("x := 1\n")},
		})).To(Equal(zip.Files{
			"tests/fixture.json": []byte(
				"{\n  \"version\": 1,\n  \"type\": \"test\",\n  \"name\": \"fixture\"\n}\n",
			),
			"arc/interlock.arc": []byte("x := 1\n"),
		}))
	})
})

var _ = Describe("LoadBundle", func() {
	It("Should read every file in the tree keyed by path from the root", func() {
		Expect(LoadBundle("testdata/bundle")).To(SatisfyAll(
			HaveKey("manifest.json"),
			HaveKey("nested dir/member.json"),
			HaveKey("README.md"),
		))
	})

	It("Should read a member's bytes verbatim", func() {
		files := LoadBundle("testdata/bundle")
		var env imex.Envelope
		Expect(json.Unmarshal(files["nested dir/member.json"], &env)).To(Succeed())
		Expect(env.Name).To(Equal("member"))
	})
})

// records holds the name of each record under its ID. It imports envelopes of version 1
// under a project parent.
type records map[resource.ID]string

var _ imex.ImportExporter = records{}

func (r records) Decode(_ context.Context, env imex.Envelope) (imex.Write, error) {
	if env.Version > 1 {
		return nil, imex.NewErrUnsupportedVersion(env.Type, env.Version, 1)
	}
	return func(
		_ context.Context,
		_ gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		if _, err := project.KeyFromResourceID(opts.Parent); err != nil {
			return resource.ID{}, validate.PathedError(err, "parent")
		}
		id := resource.ID{Type: "test", Key: uuid.New().String()}
		if opts.Record != nil {
			id = *opts.Record
			if _, ok := r[id]; !ok {
				return resource.ID{}, query.ErrNotFound
			}
		}
		r[id] = env.Name
		return id, nil
	}, nil
}

func (r records) Export(
	_ context.Context,
	_ gorp.Snapshot,
	id resource.ID,
) (imex.Envelope, error) {
	env := imex.Envelope{Version: 1, Type: "test", Name: r[id]}
	return env, env.Encode(struct{}{})
}

func (records) Lift(
	_ context.Context,
	env imex.Envelope,
) (imex.Envelope, error) {
	if env.Version > 1 {
		return imex.Envelope{}, imex.NewErrUnsupportedVersion(env.Type, env.Version, 1)
	}
	out := imex.Envelope{Version: 1, Type: "test", Name: env.Name}
	return out, out.Encode(struct{}{})
}

func (records) Type() resource.Type { return "test" }

func (records) Match(map[string]any) bool { return false }

func (records) RequiresLinks() bool { return false }

func (records) Format(string) imex.Format {
	return imex.Format{Type: "test", Version: 1}
}

var _ = Describe("ItImports", func() {
	svc := imex.NewService()
	Expect(svc.RegisterImportExporter(records{})).To(Succeed())
	ItImports(func() Imports {
		return Imports{
			DB:      db,
			Service: svc,
			Type:    "test",
			Path:    "testdata/import.json",
			Parent:  project.ResourceID(uuid.New()),
		}
	})
})
