// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { List } from "@synnaxlabs/lyra/list";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import {
  ContextMenu as Base,
  type ContextMenuProps as BaseProps,
} from "@/feature/range/ContextMenu";

export interface ContextMenuProps
  extends Menu.ContextMenuMenuProps, Pick<BaseProps, "onStartChild" | "onNext"> {}

/** The range menu for the items of a range list. */
export const ContextMenu = ({
  keys,
  target,
  onStartChild,
  onNext,
}: ContextMenuProps): ReactElement => (
  <Base
    keys={keys}
    onRename={(r) => Text.edit(List.itemNameID(r.key), target)}
    onStartChild={onStartChild}
    onNext={onNext}
  />
);
