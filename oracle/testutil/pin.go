// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/analyzer"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/versions"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

// The schemas of the fixture that writePinFixture writes.
const (
	pinColorV0 = `
Color struct {
	r uint8

	@go marshal
}
`
	pinColorV1 = `
Color = v0.Color

Band struct {
	color Color

	@go marshal
}
`
	pinColor = `
@go output "x/go/color"

Color struct {
	r uint8

	@go marshal
}

Band struct {
	color Color

	@go marshal
}
`
	pinLogV0 = `
import "schemas/x/versions/color/v0"

Note struct {
	tint color.Color

	@go marshal
}

Log struct {
	key uuid @key
	note Note

	@go marshal
}
`
	pinLogV1 = `
import "schemas/x/versions/color/v1"

Note = v0.Note

Log struct {
	key uuid @key
	note Note
	colors color.Color[]
	bands color.Band[]

	@go marshal
}
`
	pinLogV2 = `
Note = v0.Note

Log = v1.Log
`
	pinLog = `
import "schemas/x/color"

@go output "core/pkg/service/log"

Note struct {
	tint color.Color

	@go marshal
}

Log struct {
	key uuid @key
	note Note
	colors color.Color[]
	bands color.Band[]

	@go marshal
}
`
)

// writePinFixture writes a log whose v0 declares Note against color v0 and whose v1
// declares Log against color v1, where color v1 only aliases v0's Color. With frozen
// set, a log v2 aliases both, freezing v1.
func writePinFixture(root string, frozen bool) {
	ginkgo.GinkgoHelper()
	write := func(rel, content string) {
		ginkgo.GinkgoHelper()
		full := filepath.Join(root, rel)
		gomega.Expect(os.MkdirAll(filepath.Dir(full), 0o755)).To(gomega.Succeed())
		gomega.Expect(os.WriteFile(full, []byte(content), 0o644)).To(gomega.Succeed())
	}
	write("schemas/x/versions/color/v0.oracle", pinColorV0)
	write("schemas/x/versions/color/v1.oracle", pinColorV1)
	write("schemas/x/color.oracle", pinColor)
	write("schemas/synnax/versions/log/v0.oracle", pinLogV0)
	write("schemas/synnax/versions/log/v1.oracle", pinLogV1)
	if frozen {
		write("schemas/synnax/versions/log/v2.oracle", pinLogV2)
	}
	write("schemas/synnax/log.oracle", pinLog)
}

// MustPinRequest writes the fixture of writePinFixture to a temporary directory and
// analyzes it.
func MustPinRequest(frozen bool) *plugin.Request {
	ginkgo.GinkgoHelper()
	root := ginkgo.GinkgoT().TempDir()
	writePinFixture(root, frozen)
	chains := xtestutil.MustSucceed(versions.Discover(root))
	loader := analyzer.NewStandardFileLoader(root)
	table, diag := analyzer.Analyze(
		[]string{"schemas/x/color", "schemas/synnax/log"},
		loader,
		nil,
	)
	gomega.Expect(diag.Ok()).To(gomega.BeTrue(), diag.String())
	return &plugin.Request{
		Resolutions: table,
		RepoRoot:    root,
		Versions:    versions.NewResolver(chains, loader),
	}
}
