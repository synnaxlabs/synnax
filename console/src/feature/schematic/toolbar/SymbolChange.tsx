// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import { Schematic } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Symbol } from "@/feature/schematic/symbol";
import {
  useChangeableSymbols,
  useSymbolName,
} from "@/feature/schematic/toolbar/selection";
import type { SymbolsChangeProps } from "@/feature/schematic/toolbar/SymbolGrid";
import { useConfirmChange } from "@/feature/schematic/toolbar/useConfirmChange";
import { Toolbar } from "@/platform/toolbar";
import { Session } from "@/session";

const useSetChanging = (): ((changing: boolean) => void) => {
  const key = Schematic.useKey();
  const dispatch = Session.useDispatch();
  return (changing) => dispatch(Session.Schematic.setChanging({ key, changing }));
};

/**
 * Names the selected symbols in the toolbar header, and starts and ends a change of
 * them. Renders nothing when no selected symbol can change.
 */
export const SymbolSummary = (): ReactElement | null => {
  const changeable = useChangeableSymbols(Session.Schematic.useSelectSelected());
  const { name, custom } = useSymbolName(changeable);
  const changing = Session.Schematic.useSelectChanging();
  const setChanging = useSetChanging();
  const openEditor = Symbol.Edit.useModal();
  if (changeable.size === 0) return null;
  return (
    <Toolbar.Change
      noun="symbol"
      name={name}
      changing={changing}
      onChangingChange={setChanging}
    >
      {custom != null && (
        <Button.Button
          variant="text"
          size="small"
          textColor="var(--pluto-primary-p1)"
          aria-label="Edit symbol"
          tooltip="Edit the symbol for every node that draws it"
          onClick={() => openEditor({ symbolKey: custom })}
        >
          Edit
        </Button.Button>
      )}
    </Toolbar.Change>
  );
};

/**
 * @returns the props that make a pick in the symbols tab change the selected symbols,
 * or undefined while no change is on.
 */
export const useSymbolChange = (): SymbolsChangeProps | undefined => {
  const changeable = useChangeableSymbols(Session.Schematic.useSelectSelected());
  // Another client can edit the configs while the confirm asks, so it reads them again.
  const changeableRef = useSyncedRef(changeable);
  const { symbol } = useSymbolName(changeable);
  const changing = Session.Schematic.useSelectChanging();
  const setChanging = useSetChanging();
  const changeSymbol = Schematic.useChangeSymbol();
  const confirmChange = useConfirmChange();
  const handleError = Status.useErrorHandler();
  if (!changing) return undefined;
  return {
    // An alias has no item of its own, so the item that it stands for shows as current.
    value: symbol == null ? undefined : (Schematic.Node.ALIASES.get(symbol) ?? symbol),
    onChange: (input, spec) => {
      handleError(async () => {
        if (!(await confirmChange(() => changeableRef.current, input, spec))) return;
        changeSymbol(
          Array.from(changeableRef.current.keys(), (key) => ({ key, input, spec })),
        );
        setChanging(false);
      }, "Failed to change symbol");
    },
  };
};
