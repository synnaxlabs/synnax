// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"context"
	"fmt"
	"io/fs"
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

const docsDir = "site/docs/src/docs"

// docsExample is a fenced Arc block of a docs page. The words after "arc" on the
// opening line of the fence say how the specs compile it:
//
//   - channels="a, b" names the channels that the block uses.
//   - types="a f32, b bool" gives the data types of channels. With no type, a channel
//     whose name ends in _cmd is u8, and any other channel is f64.
//   - module="lib.tank" makes the block a module that the other blocks of its page can
//     import from that path.
//   - error="E3001" says that the block must fail with that code.
//   - fragment says that the block is not a whole program. The specs skip it.
type docsExample struct {
	place, source, channels, types, module, code string
	fragment                                     bool
	// modules holds the source of each module of the page by its import path.
	modules map[string]string
}

var (
	docsFenceOpen = regexp.MustCompile("^( *)```arc(?: (.*))?$")
	docsFenceMeta = regexp.MustCompile(`(\w+)(?:="([^"]*)")?`)
	docsTypes     = map[string]types.Type{
		"bool": types.Bool(),
		"f32":  types.F32(),
		"f64":  types.F64(),
		"i64":  types.I64(),
		"str":  types.String(),
		"u8":   types.U8(),
	}
)

// parseDocsExamples returns the Arc blocks of the page at path.
func parseDocsExamples(path, page string) ([]docsExample, error) {
	var (
		examples []docsExample
		modules  = make(map[string]string)
		lines    = strings.Split(page, "\n")
	)
	for i := 0; i < len(lines); i++ {
		open := docsFenceOpen.FindStringSubmatch(lines[i])
		if open == nil {
			continue
		}
		ex := docsExample{place: fmt.Sprintf("%s:%d", path, i+1), modules: modules}
		for _, m := range docsFenceMeta.FindAllStringSubmatch(open[2], -1) {
			switch m[1] {
			case "bodies":
			case "channels":
				ex.channels = m[2]
			case "types":
				ex.types = m[2]
			case "module":
				ex.module = m[2]
			case "error":
				ex.code = m[2]
			case "fragment":
				ex.fragment = true
			default:
				return nil, errors.Newf("%s: unknown fence word %q", ex.place, m[1])
			}
		}
		var source strings.Builder
		for i++; i < len(lines) && strings.TrimSpace(lines[i]) != "```"; i++ {
			source.WriteString(strings.TrimPrefix(lines[i], open[1]) + "\n")
		}
		ex.source = source.String()
		if ex.module != "" {
			modules[ex.module] = ex.source
		}
		examples = append(examples, ex)
	}
	return examples, nil
}

func findDocsExamples() ([]docsExample, error) {
	var examples []docsExample
	err := fs.WalkDir(
		repository,
		docsDir,
		func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".mdx") {
				return err
			}
			page, err := fs.ReadFile(repository, path)
			if err != nil {
				return err
			}
			found, err := parseDocsExamples(path, string(page))
			examples = append(examples, found...)
			return err
		},
	)
	return examples, err
}

// splitDocsList returns the entries of the comma-separated list s.
func splitDocsList(s string) []string {
	return lo.FilterMap(strings.Split(s, ","), func(e string, _ int) (string, bool) {
		e = strings.TrimSpace(e)
		return e, e != ""
	})
}

func (e docsExample) channelTypes() (map[string]types.Type, error) {
	chs := make(map[string]types.Type)
	for _, name := range splitDocsList(e.channels) {
		chs[name] = types.F64()
		if strings.HasSuffix(name, "_cmd") {
			chs[name] = types.U8()
		}
	}
	for _, entry := range splitDocsList(e.types) {
		i := strings.LastIndexByte(entry, ' ')
		t, ok := docsTypes[entry[i+1:]]
		if i < 0 || !ok {
			return nil, errors.Newf(
				"%s: %q is not a channel and a type",
				e.place,
				entry,
			)
		}
		chs[entry[:i]] = t
	}
	return chs, nil
}

// newCoreModules returns the modules that the Core adds to the standard library, with
// the signatures that core/pkg/service/arc declares.
func newCoreModules() []*symbol.Symbol {
	str := types.String()
	optional := func(name string) types.Param {
		return types.Param{Name: name, Type: str, Value: ""}
	}
	module := func(name string, members ...*symbol.Symbol) *symbol.Symbol {
		m := &symbol.Symbol{Name: name, Kind: symbol.KindModule}
		for _, member := range members {
			m.AddChild(member)
		}
		return m
	}
	function := func(
		name string,
		exec symbol.ExecContext,
		outputs types.Params,
		inputs ...types.Param,
	) *symbol.Symbol {
		return &symbol.Symbol{
			Name:    name,
			Kind:    symbol.KindFunction,
			Exec:    exec,
			Trigger: symbol.TriggerOnly,
			Type: types.Function(
				types.FunctionProperties{Inputs: inputs, Outputs: outputs},
			),
		}
	}
	key := types.Params{{Name: "output", Type: str}}
	return []*symbol.Symbol{
		module(
			"ranges",
			function(
				"create",
				symbol.ExecBoth,
				key,
				types.Param{
					Name: "name",
					Type: str,
				},
				optional("parent"),
				optional("color"),
			),
			function("end", symbol.ExecBoth, key, types.Param{Name: "key", Type: str}),
		),
		module("status", function(
			"set", symbol.ExecBoth, key,
			optional("key_or_name"), optional("message"), optional("variant"),
		)),
		module("program", function(
			"exit", symbol.ExecFlow, nil, optional("message"), optional("variant"),
		)),
	}
}

func (e docsExample) compile(ctx context.Context) error {
	chs, err := e.channelTypes()
	if err != nil {
		return err
	}
	ambient := func() []*symbol.Symbol {
		syms := append(stl.NewSymbols(), newCoreModules()...)
		for name, t := range chs {
			syms = append(syms, &symbol.Symbol{
				Name: name,
				Kind: symbol.KindChannel,
				Type: types.Chan(t),
				ID:   len(syms),
			})
		}
		return syms
	}
	source := e.source
	if e.module != "" {
		source = "import " + e.module
	}
	loader := text.NewLoader(text.LoaderConfig{
		Source: func(_ context.Context, path string) (text.Module, error) {
			src, ok := e.modules[path]
			if !ok {
				return text.Module{}, errors.Wrapf(symbol.ErrModuleNotFound, "%q", path)
			}
			return text.Module{Text: text.Text{Raw: src}}, nil
		},
		Ambient: ambient,
	})
	root := symbol.NewRoot(nil, ambient(), symbol.WithModules(loader))
	_, err = arc.CompileText(ctx, arc.Text{Raw: source}, root)
	return err
}

var _ = Describe("Docs examples", func() {
	examples := MustSucceed(findDocsExamples())
	It("should find the Arc blocks in the docs", func() {
		Expect(examples).ToNot(BeEmpty())
	})
	DescribeTable(
		"should compile",
		func(ctx SpecContext, e docsExample) {
			err := e.compile(ctx)
			if e.code == "" {
				Expect(err).ToNot(HaveOccurred(), "%s\n%s", e.place, e.source)
				return
			}
			Expect(err).To(MatchError(ContainSubstring(e.code)))
		},
		lo.FilterMap(examples, func(e docsExample, _ int) (TableEntry, bool) {
			return Entry(e.place, e), !e.fragment
		}),
	)
})
