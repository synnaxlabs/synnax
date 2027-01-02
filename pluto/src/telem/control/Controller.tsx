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
import { deep } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useEffect, useState } from "react";
import type { z } from "zod";

import { Access } from "@/access";
import { Aether } from "@/aether";
import { control } from "@/telem/control/aether";

export interface ControllerProps
  extends
    Omit<z.input<typeof control.controllerStateZ>, "needsControlOf" | "rights">,
    PropsWithChildren {
  onStatusChange?: (status: control.Status) => void;
  name: string;
}

export interface ContextValue {
  key: string;
  /** disabled is true while the controller does not take control. */
  disabled: boolean;
  needsControlOf: channel.Key[];
  /** rights holds which channels of needsControlOf the user may write, once known. */
  rights: control.Rights;
  acquire: () => void;
  release: () => void;
  /** takeChannels takes control of some channels, one step above their holder. */
  takeChannels: (take: control.Take) => void;
  /** returnChannels returns control of some channels. */
  returnChannels: (channels: channel.Key[]) => void;
  status: control.Status;
}

const NO_RIGHTS: control.Rights = { granted: [], denied: [] };

const [Context, useContext] = context.create<ContextValue>({
  defaultValue: {
    key: "",
    disabled: true,
    needsControlOf: [],
    rights: NO_RIGHTS,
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
  const { rights, status } = useContext();
  return rights.granted.length > 0 || status === "acquired";
};

/**
 * @returns which of the channels the user may write. While an answer loads, the last
 * one stays. When it cannot load, the Core decides, so each channel counts as granted.
 */
const useRights = (channels: channel.Key[], last: control.Rights): control.Rights => {
  const creatable = Access.useCreatableResult(
    channels.map((key) => framer.resourceID(key.toString())),
  );
  if (creatable === null) return { granted: channels, denied: [] };
  if (creatable === undefined) {
    const granted = last.granted.filter((key) => channels.includes(key));
    const denied = last.denied.filter((key) => channels.includes(key));
    return { granted, denied };
  }
  const keys = new Set(creatable.map(({ key }) => key));
  const isGranted = (key: channel.Key): boolean => keys.has(key.toString());
  return {
    granted: channels.filter(isGranted),
    denied: channels.filter((key) => !isGranted(key)),
  };
};

export const Controller = ({
  children,
  onStatusChange,
  disabled = false,
  ...props
}: ControllerProps): ReactElement => {
  // The controller reports the channels that the permission check needs, so its answer
  // goes back to the controller as state.
  const [rights, setRights] = useState(NO_RIGHTS);
  const {
    path,
    methods,
    reported: { status, needsControlOf },
  } = Aether.useControlled({
    type: control.Controller.TYPE,
    schema: control.controllerStateZ,
    props: { ...props, disabled, rights },
    methods: control.controllerMethodsZ,
    select: ({ status, needsControlOf }) => ({ status, needsControlOf }),
  });
  const nextRights = useRights(needsControlOf, rights);
  if (!deep.equal(rights, nextRights)) setRights(nextRights);
  useEffect(() => {
    onStatusChange?.(status ?? "released");
  }, [status, onStatusChange]);
  useEffect(() => () => onStatusChange?.("released"), []);
  const key = path[path.length - 1];
  const value = {
    key,
    disabled,
    needsControlOf,
    rights,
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
