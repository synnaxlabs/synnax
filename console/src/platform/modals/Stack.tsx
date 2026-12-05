// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import { memo, type PropsWithChildren, type ReactElement } from "react";

import { CLOSE_COMMAND } from "@/platform/modals/commands";
import { Modal } from "@/platform/modals/Modal";
import { Session } from "@/session";

const CloseHandler = (): null => {
  const store = Session.Modals.useStore("Modals.Stack");
  Shortcut.useCommand(CLOSE_COMMAND, () => store.closeTop());
  return null;
};

interface LayerProps {
  entry: Session.Modals.Entry;
  top: boolean;
}

const Layer = memo(({ entry, top }: LayerProps): ReactElement => {
  const { key, ...rest } = entry;
  return (
    <Triggers.Scope active={top}>
      <Shortcut.Area active={top}>
        <CloseHandler />
        <Modal key={key} {...rest} />
      </Shortcut.Area>
    </Triggers.Scope>
  );
});
Layer.displayName = "Layer";

/**
 * Renders the open modals over its children. Only the top modal hears keys, and Mod+W
 * closes it.
 */
export const Stack = ({ children }: PropsWithChildren): ReactElement => {
  const stack = Session.Modals.useStack();
  const empty = stack.length === 0;
  return (
    <>
      {stack.map((entry, i) => (
        <Layer key={entry.key} entry={entry} top={i === stack.length - 1} />
      ))}
      <Triggers.Scope active={empty}>
        <Shortcut.Area active={empty}>{children}</Shortcut.Area>
      </Triggers.Scope>
    </>
  );
};
