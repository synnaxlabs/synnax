// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, framer } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { array } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useEffect, useState } from "react";
import type { z } from "zod";

import { Access } from "@/access";
import { Aether } from "@/aether";
import { control } from "@/telem/control/aether";

export interface ControllerProps
  extends
    Omit<z.input<typeof control.controllerStateZ>, "needsControlOf" | "denied">,
    PropsWithChildren {
  onStatusChange?: (status: control.Status) => void;
  name: string;
}

export interface ContextValue {
  key: string;
  /** disabled is true while the controller does not take control. */
  disabled: boolean;
  needsControlOf: channel.Key[];
  /** denied holds the channels of needsControlOf that the user may not write. */
  denied: channel.Key[];
  acquire: () => void;
  release: () => void;
  /** takeChannels takes control of some channels, one step above their holder. */
  takeChannels: (take: control.Take) => void;
  /** returnChannels returns control of some channels. */
  returnChannels: (channels: channel.Key[]) => void;
  status: control.Status;
}

const [Context, useContext] = context.create<ContextValue>({
  defaultValue: {
    key: "",
    disabled: true,
    needsControlOf: [],
    denied: [],
    acquire: () => {},
    release: () => {},
    takeChannels: () => {},
    returnChannels: () => {},
    status: "released",
  },
  displayName: "Control.Context",
});
export { useContext };

/**
 * @returns whether a view needs a way to take or return control: something in it sends
 * commands that the user may send, or it still has control.
 */
export const useNeeded = (): boolean => {
  const { needsControlOf, denied, status } = useContext();
  return needsControlOf.length > denied.length || status === "acquired";
};

/** @returns the channels that the user may not write. */
const useDenied = (channels: channel.Key[]): channel.Key[] => {
  const denied = new Set(
    Access.useCreateDenied(
      channels.map((key) => framer.resourceID(key.toString())),
    ).map(({ key }) => key),
  );
  return channels.filter((key) => denied.has(key.toString()));
};

export const Controller = ({
  children,
  onStatusChange,
  disabled = false,
  ...props
}: ControllerProps): ReactElement => {
  // The controller reports the channels that the permission check needs, so its answer
  // goes back to the controller as state.
  const [denied, setDenied] = useState<channel.Key[]>([]);
  const {
    path,
    methods,
    reported: { status, needsControlOf },
  } = Aether.useControlled({
    type: control.Controller.TYPE,
    schema: control.controllerStateZ,
    props: { ...props, disabled, denied },
    methods: control.controllerMethodsZ,
    select: ({ status, needsControlOf }) => ({ status, needsControlOf }),
  });
  const nextDenied = useDenied(needsControlOf);
  if (!array.equalUnordered(denied, nextDenied)) setDenied(nextDenied);
  useEffect(() => {
    onStatusChange?.(status ?? "released");
  }, [status, onStatusChange]);
  useEffect(() => () => onStatusChange?.("released"), []);
  const key = path[path.length - 1];
  const value = {
    key,
    disabled,
    needsControlOf,
    denied,
    acquire: methods.acquire,
    release: methods.release,
    takeChannels: methods.takeChannels,
    returnChannels: methods.returnChannels,
    status: status ?? "released",
  };
  return (
    <Context value={value}>
      <Aether.Composite path={path}>{children}</Aether.Composite>
    </Context>
  );
};
