// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic

import (
	"context"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/x/set"
)

// menuKey is the function key that opens the context menu with Shift.
const menuKey = 10

// validateControlKeys returns an error wrapping validate.ErrValidation at the first
// control key of s that shares its function key and Shift with an earlier one, that is
// Shift+F10, or whose node s lacks or cannot press. A button node or a built-in symbol
// node has no part interaction to name.
func validateControlKeys(s Schematic) error {
	for i, k := range s.ControlKeys {
		p := keyPath(i)
		if slices.ContainsFunc(s.ControlKeys[:i], func(o ControlKey) bool {
			return o.Function == k.Function && o.Shifted == k.Shifted
		}) {
			return invalid(
				append(p, "function"),
				"another control key is %s",
				keyName(k),
			)
		}
		if k.Shifted && k.Function == menuKey {
			return invalid(append(p, "shifted"), "Shift+F10 opens the context menu")
		}
		n, ok := lo.Find(s.Nodes, func(n Node) bool { return n.Key == k.Node })
		if !ok {
			return invalid(
				append(p, "node"),
				"%q is not a node of the schematic",
				k.Node,
			)
		}
		switch cfg := n.Config.Variant.(type) {
		case ButtonNodeConfig:
			if k.Interaction != nil {
				return invalid(
					append(p, "interaction"),
					"button %q has no part interactions",
					k.Node,
				)
			}
		case SymbolNodeConfig:
			if _, ok = cfg.Spec.Variant.(symbol.BuiltinRef); ok &&
				k.Interaction != nil {
				return invalid(
					append(p, "interaction"),
					"the built-in symbol of %q has no part interactions",
					k.Node,
				)
			}
		default:
			return invalid(
				append(p, "node"),
				"%q is neither a button nor a symbol",
				k.Node,
			)
		}
	}
	return nil
}

// checkControlKeys returns an error wrapping validate.ErrValidation at the first
// control key of s that the custom symbol of its node cannot press. A nil only checks
// every key, and otherwise it checks the keys that prev lacks and the keys of the nodes
// whose keys only holds. It does not check a key of a missing symbol.
func (w Writer) checkControlKeys(
	ctx context.Context,
	s Schematic,
	prev []ControlKey,
	only set.Set[string],
) error {
	checked := func(k ControlKey) bool {
		return only == nil ||
			only.Contains(k.Node) ||
			!slices.ContainsFunc(prev, func(o ControlKey) bool { return sameKey(o, k) })
	}
	refs := make(map[string]symbol.Key)
	for _, k := range s.ControlKeys {
		if !checked(k) {
			continue
		}
		if ref, ok := customRef(s, k.Node); ok {
			refs[k.Node] = ref
		}
	}
	custom, err := w.customSymbols(ctx, lo.Uniq(lo.Values(refs)))
	if err != nil {
		return err
	}
	for i, k := range s.ControlKeys {
		ref, ok := refs[k.Node]
		if !ok || !checked(k) {
			continue
		}
		// The spec.key reference refuses the write of a symbol that does not exist.
		sym, ok := custom[ref]
		if !ok || presses(k, sym) {
			continue
		}
		if k.Interaction != nil {
			return invalid(
				append(keyPath(i), "interaction"),
				"%q names no part interaction of the symbol of %q",
				*k.Interaction,
				k.Node,
			)
		}
		return invalid(
			append(keyPath(i), "node"),
			"the symbol of %q has no whole-drawing interaction",
			k.Node,
		)
	}
	return nil
}

// dropKeyOrphans drops the control keys of s whose node draws a custom symbol of held
// that cannot press them, and reports whether it dropped any.
func dropKeyOrphans(s *Schematic, held map[symbol.Key]symbol.Symbol) bool {
	n := len(s.ControlKeys)
	s.ControlKeys = lo.Filter(s.ControlKeys, func(k ControlKey, _ int) bool {
		ref, ok := customRef(*s, k.Node)
		if !ok {
			return true
		}
		sym, ok := held[ref]
		return !ok || presses(k, sym)
	})
	return len(s.ControlKeys) != n
}

// presses reports whether sym has the interaction that k presses: the part interaction
// that k names, or a whole-drawing interaction when k names none.
func presses(k ControlKey, sym symbol.Symbol) bool {
	return slices.ContainsFunc(sym.Data.Interactions, func(in symbol.Interaction) bool {
		b := in.Base()
		if k.Interaction == nil {
			return b.Part == nil
		}
		return b.Key == *k.Interaction && b.Part != nil
	})
}

// customRef returns the key of the custom symbol that the node of s with key node
// draws.
func customRef(s Schematic, node string) (symbol.Key, bool) {
	n, ok := lo.Find(s.Nodes, func(n Node) bool { return n.Key == node })
	if !ok {
		return symbol.Key{}, false
	}
	cfg, ok := n.Config.Variant.(SymbolNodeConfig)
	if !ok {
		return symbol.Key{}, false
	}
	ref, ok := cfg.Spec.Variant.(symbol.CustomRef)
	return ref.Key, ok
}

func sameKey(a, b ControlKey) bool {
	return a.Function == b.Function &&
		a.Shifted == b.Shifted &&
		a.Node == b.Node &&
		lo.FromPtr(a.Interaction) == lo.FromPtr(b.Interaction) &&
		(a.Interaction == nil) == (b.Interaction == nil)
}

// keyName returns the name of the function key of k, such as Shift+F5.
func keyName(k ControlKey) string {
	f := "F" + strconv.Itoa(int(k.Function))
	if k.Shifted {
		return "Shift+" + f
	}
	return f
}

func keyPath(i int) []string { return []string{"control_keys", strconv.Itoa(i)} }
