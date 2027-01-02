// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { Project } from "@synnaxlabs/pluto";
import type { FC, ReactElement } from "react";

import type {
  AnyProps,
  NoneSelectedParams,
  NoneSelectedSource,
} from "@/platform/device/Empty";
import type { Integration } from "@/platform/device/integration";
import {
  Select as Base,
  type SelectConnect,
  type SelectSource,
} from "@/platform/device/Select";
import type { ConnectParams } from "@/platform/device/types";
import type { Modals } from "@/platform/modals";

export interface CreateSelectParams {
  /** Lists and reads the devices to select from. */
  source: SelectSource;
  /** Gives the label and icon of the select, and what its connect action connects. */
  integration: Pick<Integration, "title" | "icon">;
  /** The message when no device exists. */
  emptyContent: string;
  /** The type that the connect flow creates. Devices when absent. */
  resource?: resource.ID;
  /** Opens the connect form, which also configures a device. */
  useConnectModal: Modals.PromptHook<ConnectParams, string>;
  /** Reads the devices of the type. */
  useMultiple: (query: { limit?: number }) => readonly Project.Member[];
}

export interface CreatedSelect {
  /** Selects the device of a task form. */
  Select: FC;
  /** @returns what a task form with no device offers. */
  useNoneSelected: () => NoneSelectedParams;
}

/**
 * @returns a select for the devices of one type, and what a task form offers while it
 * has none of them.
 */
export const createSelect = ({
  source,
  integration,
  emptyContent,
  resource,
  useConnectModal,
  useMultiple,
}: CreateSelectParams): CreatedSelect => {
  const useConnect = (): SelectConnect => {
    const openConnect = useConnectModal();
    return { title: integration.title, open: () => openConnect(), resource };
  };
  const Any = ({ children }: AnyProps): ReactElement => {
    const isUsable = Project.useDocumentFilter();
    return children(useMultiple({}).some(isUsable));
  };
  const noneSelected: NoneSelectedSource = { retrieve: source.retrieve, Any };
  const useNoneSelected = (): NoneSelectedParams => ({
    emptyContent,
    connect: useConnect(),
    source: noneSelected,
  });
  const Select = (): ReactElement => {
    const openConnect = useConnectModal();
    const connect = useConnect();
    return (
      <Base
        source={source}
        onConfigure={(deviceKey) => void openConnect({ deviceKey })}
        emptyContent={emptyContent}
        label={integration.title}
        icon={integration.icon}
        connect={connect}
      />
    );
  };
  return { Select, useNoneSelected };
};
