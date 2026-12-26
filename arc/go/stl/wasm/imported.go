// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package wasm

import (
	"github.com/synnaxlabs/x/set"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// ImportedOnly returns rt with a NewHostModuleBuilder that leaves out each function
// that guest does not import. wazero compiles every function of a host module again for
// each runtime, and a guest imports few of them.
func ImportedOnly(rt wazero.Runtime, guest wazero.CompiledModule) wazero.Runtime {
	imports := make(set.Set[hostName])
	for _, f := range guest.ImportedFunctions() {
		if module, name, ok := f.Import(); ok {
			imports.Add(hostName{module: module, name: name})
		}
	}
	return importedOnly{Runtime: rt, imports: imports}
}

type hostName struct{ module, name string }

type importedOnly struct {
	wazero.Runtime
	imports set.Set[hostName]
}

func (r importedOnly) NewHostModuleBuilder(name string) wazero.HostModuleBuilder {
	return &hostModule{
		HostModuleBuilder: r.Runtime.NewHostModuleBuilder(name),
		name:              name,
		imports:           r.imports,
	}
}

type hostModule struct {
	wazero.HostModuleBuilder
	name    string
	imports set.Set[hostName]
}

func (m *hostModule) NewFunctionBuilder() wazero.HostFunctionBuilder {
	return &hostFunction{module: m}
}

// hostFunction keeps the steps that build a function until Export gives its name.
type hostFunction struct {
	module *hostModule
	steps  []func(wazero.HostFunctionBuilder)
}

func (f *hostFunction) step(
	s func(wazero.HostFunctionBuilder),
) wazero.HostFunctionBuilder {
	f.steps = append(f.steps, s)
	return f
}

func (f *hostFunction) WithGoFunction(
	fn api.GoFunction,
	params, results []api.ValueType,
) wazero.HostFunctionBuilder {
	return f.step(func(b wazero.HostFunctionBuilder) {
		b.WithGoFunction(fn, params, results)
	})
}

func (f *hostFunction) WithGoModuleFunction(
	fn api.GoModuleFunction,
	params, results []api.ValueType,
) wazero.HostFunctionBuilder {
	return f.step(func(b wazero.HostFunctionBuilder) {
		b.WithGoModuleFunction(fn, params, results)
	})
}

func (f *hostFunction) WithFunc(fn any) wazero.HostFunctionBuilder {
	return f.step(func(b wazero.HostFunctionBuilder) { b.WithFunc(fn) })
}

func (f *hostFunction) WithName(name string) wazero.HostFunctionBuilder {
	return f.step(func(b wazero.HostFunctionBuilder) { b.WithName(name) })
}

func (f *hostFunction) WithParameterNames(names ...string) wazero.HostFunctionBuilder {
	return f.step(func(b wazero.HostFunctionBuilder) { b.WithParameterNames(names...) })
}

func (f *hostFunction) WithResultNames(names ...string) wazero.HostFunctionBuilder {
	return f.step(func(b wazero.HostFunctionBuilder) { b.WithResultNames(names...) })
}

func (f *hostFunction) Export(name string) wazero.HostModuleBuilder {
	if f.module.imports.Contains(hostName{module: f.module.name, name: name}) {
		b := f.module.HostModuleBuilder.NewFunctionBuilder()
		for _, s := range f.steps {
			s(b)
		}
		b.Export(name)
	}
	return f.module
}

var (
	_ wazero.Runtime             = importedOnly{}
	_ wazero.HostModuleBuilder   = (*hostModule)(nil)
	_ wazero.HostFunctionBuilder = (*hostFunction)(nil)
)
