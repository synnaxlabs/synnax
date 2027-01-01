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
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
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

type device struct {
	Key   uuid.UUID `json:"-"`
	Name  string    `json:"name"`
	Field string    `json:"field"`
}

func decodeDevice(_ context.Context, env imex.Envelope) (device, error) {
	if env.Version != 1 {
		return device{}, imex.NewErrUnsupportedVersion(env.Type, env.Version, 1)
	}
	d, err := env.Decode[device]()
	d.Name = env.Name
	return d, err
}

var _ = Describe("ItDecodes", func() {
	Describe("a type with settings", func() {
		ItDecodes(
			resource.TypeSerialPort,
			1,
			decodeDevice,
			`"field":"value"`,
			HaveField("Field", "value"),
		)
	})

	Describe("a type with no settings", func() {
		ItDecodes(
			resource.TypeSerialPort,
			1,
			decodeDevice,
			"",
			HaveField("Field", BeEmpty()),
		)
	})
})

// devices holds the devices of one type under their IDs. An import makes a new one
// unless found is true, as for a type that only a scan makes.
type devices struct {
	stored map[resource.ID]device
	found  bool
}

var _ imex.ImportExporter = devices{}

func (devices) Type() resource.Type { return resource.TypeSerialPort }

func (devices) Match(map[string]any) bool { return false }

func (devices) RequiresLinks() bool { return false }

func (devices) Format(string) imex.Format {
	return imex.Format{Type: resource.TypeSerialPort, Version: 1}
}

func (d devices) Export(
	_ context.Context,
	_ gorp.Snapshot,
	id resource.ID,
) (imex.Envelope, error) {
	env := imex.Envelope{
		Version: 1, Type: string(d.Type()), Name: d.stored[id].Name,
	}
	return env, env.Encode(d.stored[id])
}

func (d devices) Lift(ctx context.Context, env imex.Envelope) (imex.Envelope, error) {
	decoded, err := decodeDevice(ctx, env)
	if err != nil {
		return imex.Envelope{}, err
	}
	out := imex.Envelope{Version: 1, Type: string(d.Type()), Name: decoded.Name}
	return out, out.Encode(decoded)
}

func (d devices) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	decoded, err := decodeDevice(ctx, env)
	if err != nil {
		return nil, err
	}
	return func(
		_ context.Context,
		_ gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		if err := opts.CheckTree(d.Type()); err != nil {
			return resource.ID{}, err
		}
		if opts.Group != nil {
			return resource.ID{}, validate.PathedError(validate.ErrValidation, "group")
		}
		id := resource.ID{Type: d.Type(), Key: uuid.New().String()}
		if opts.Record != nil {
			id = *opts.Record
			if _, ok := d.stored[id]; !ok {
				return resource.ID{}, query.ErrNotFound
			}
		} else if d.found {
			return resource.ID{}, hardware.NewNotFoundError(env.Name, d.Type(), opts)
		} else if _, _, err := hardware.OwnersOf(opts); err != nil {
			return resource.ID{}, err
		}
		d.stored[id] = decoded
		return id, nil
	}, nil
}

var _ = Describe("Device imports", func() {
	open := func(found bool) func(SpecContext) Devices {
		return func(SpecContext) Devices {
			GinkgoHelper()
			id := resource.ID{Type: resource.TypeSerialPort, Key: uuid.New().String()}
			return Devices{
				Tx: DeferClose(db.OpenTx()),
				Service: devices{
					found: found,
					stored: map[resource.ID]device{
						id: {Name: "Fridge", Field: "value"},
					},
				},
				Stored: id,
				Rack:   rack.Key(1).ResourceID(),
			}
		}
	}

	Describe("ItImportsDevices", func() { ItImportsDevices(open(false)) })

	Describe("ItImportsFoundDevices", func() { ItImportsFoundDevices(open(true)) })
})
