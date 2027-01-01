// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Schematic } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Symbol } from "@/feature/schematic/symbol";
import { Session } from "@/session";

/**
 * useSelected returns the selected elements that the schematic still holds. An undo or
 * another person can remove an element that the session still selects.
 */
export const useSelected = (): string[] =>
  Schematic.useExistingKeys({ keys: Session.Schematic.useSelectSelected() });

// Group boxes come only from grouping, so a change of symbol skips them.
/**
 * useSoleElement returns the key of the one element whose settings the toolbar shows:
 * the only selected one, or the group that the selection takes as a whole. It returns
 * null for any other selection.
 */
export const useSoleElement = (selected: string[]): string | null => {
  const group = Schematic.useWholeGroup({ keys: selected });
  return selected.length === 1 ? selected[0] : group;
};

/** useSelectedSymbols returns the selected symbols that can change. A group selected as
 * a whole shows its own settings, so its symbols do not count. */
export const useSelectedSymbols = (): Map<string, Schematic.Node.Config> => {
  const selected = Session.Schematic.useSelectSelected();
  const group = Schematic.useWholeGroup({ keys: selected });
  return useChangeableSymbols(group == null ? selected : []);
};

export const useChangeableSymbols = (
  selected: string[],
): Map<string, Schematic.Node.Config> => {
  const configs = Schematic.useConfigs({ keys: selected });
  const out = new Map<string, Schematic.Node.Config>();
  for (const [key, config] of configs)
    if (Schematic.Node.isConfig(config) && !Schematic.Node.GroupBox.isConfig(config))
      out.set(key, config);
  return out;
};

export interface SymbolName {
  /** The symbol that every config draws, if they all draw the same one. */
  symbol?: string;
  /** The key of that symbol when the user made it, so that they can edit it. */
  custom?: string;
  name: string;
}

export const useSymbolName = (
  configs: Map<string, Schematic.Node.Config>,
): SymbolName => {
  const symbolKeys = new Set(Array.from(configs.values(), Schematic.Node.symbolKey));
  const shared = symbolKeys.size === 1 ? configs.values().next().value : undefined;
  const ref = shared?.variant === "symbol" ? shared.spec : undefined;
  const specKey = ref?.type === "custom" ? ref.key : null;
  const { symbol: custom } = Schematic.Symbol.useResolved(specKey);
  if (shared == null) return { name: "Mixed" };
  const symbol = Schematic.Node.symbolKey(shared);
  if (specKey != null) return { symbol, custom: specKey, name: custom?.name ?? "" };
  if (ref != null) {
    const name = ref.type === "builtin" ? Schematic.Node.builtinLabel(ref.name) : null;
    return { symbol, name: name ?? "Missing symbol" };
  }
  return { symbol, name: Schematic.Node.resolveSpec(symbol).name };
};

/**
 * The canvas menu items for one symbol in edit mode: Change symbol, and Edit symbol
 * when it draws a symbol that the user made. Renders nothing for other targets, or when
 * the symbol cannot change.
 */
export const SymbolMenuItems = (): ReactElement | null => {
  const key = Schematic.useKey();
  const dispatch = Session.useDispatch();
  const { editable, target, keys } = Schematic.Menu.useContext();
  const changeable = useChangeableSymbols(editable && target === "symbol" ? keys : []);
  const { custom } = useSymbolName(changeable);
  const openEditor = Symbol.Edit.useModal();
  if (changeable.size === 0) return null;
  const handleChange = () => {
    dispatch(Session.Schematic.setChanging({ key, changing: true }));
    dispatch(Session.Nav.showBottom({}));
  };
  return (
    <>
      <Menu.Item itemKey="change-symbol" onClick={handleChange}>
        <Icon.Sync />
        Change symbol
      </Menu.Item>
      {custom != null && (
        <Menu.Item
          itemKey="edit-symbol"
          onClick={() => openEditor({ symbolKey: custom })}
        >
          <Icon.Edit />
          Edit symbol
        </Menu.Item>
      )}
    </>
  );
};
