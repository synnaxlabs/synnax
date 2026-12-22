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
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	svcresource "github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type resource struct {
	Name  string `json:"name"`
	Field string `json:"field"`
}

var _ = Describe("LoadEnvelope", func() {
	It("Should read a fixture and bind a codec so the envelope decodes", func() {
		env := LoadEnvelope("testdata/envelope.json")
		Expect(env.Version).To(Equal(imex.Version(1)))
		Expect(env.Type).To(Equal("test"))
		Expect(env.Name).To(Equal("fixture"))
		Expect(MustSucceed(env.Decode[resource]())).
			To(Equal(resource{Name: "fixture", Field: "value"}))
	})
})

var _ = Describe("WireRoundTrip", func() {
	It("Should preserve headers and bind a codec so the envelope decodes", func() {
		env := imex.Envelope{Version: 1, Type: "test", Name: "roundtrip"}
		r := resource{Name: "roundtrip", Field: "value"}
		Expect(env.Encode(r)).To(Succeed())
		out := WireRoundTrip(env)
		Expect(out.Version).To(Equal(imex.Version(1)))
		Expect(out.Type).To(Equal("test"))
		Expect(out.Name).To(Equal("roundtrip"))
		Expect(MustSucceed(out.Decode[resource]())).To(Equal(r))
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

// importer imports envelopes of version 1 under a project parent and mints a new key.
type importer struct{}

var _ imex.Importer = importer{}

func (importer) Decode(_ context.Context, env imex.Envelope) (imex.Write, error) {
	if env.Version > 1 {
		return nil, imex.NewErrUnsupportedVersion(env.Type, env.Version, 1)
	}
	return func(
		_ context.Context,
		_ gorp.Tx,
		opts imex.ImportOptions,
	) (svcresource.ID, error) {
		if _, err := project.KeyFromResourceID(opts.Parent); err != nil {
			return svcresource.ID{}, validate.PathedError(err, "parent")
		}
		return svcresource.ID{Type: "test", Key: uuid.New().String()}, nil
	}, nil
}

func (importer) Match(map[string]any) bool { return false }

func (importer) RequiresLinks() bool { return false }

var _ = Describe("ItImports", func() {
	svc := imex.NewService()
	Expect(svc.RegisterImporter("test", importer{})).To(Succeed())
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
