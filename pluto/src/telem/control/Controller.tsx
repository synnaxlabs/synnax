// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { type PropsWithChildren, type ReactElement, useEffect } from "react";
import type { z } from "zod";

import { Aether } from "@/aether";
import { control } from "@/telem/control/aether";

export interface ControllerProps
  extends
    Omit<z.input<typeof control.controllerStateZ>, "needsControlOf">,
    PropsWithChildren {
  onStatusChange?: (status: control.Status) => void;
  name: string;
}

export interface ContextValue {
  key: string;
  /** disabled is true while the controller does not take control. */
  disabled: boolean;
  needsControlOf: channel.Key[];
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
 * commands, or it still has control.
 */
export const useNeeded = (): boolean => {
  const { needsControlOf, status } = useContext();
  return needsControlOf.length > 0 || status === "acquired";
};

export const Controller = ({
  children,
  onStatusChange,
  disabled = false,
  ...props
}: ControllerProps): ReactElement => {
  const memoProps = useMemoDeepEqual({ ...props, disabled });
  const [{ path }, { status, needsControlOf }, setState, methods] = Aether.use({
    type: control.Controller.TYPE,
    schema: control.controllerStateZ,
    initialState: memoProps,
    methods: control.controllerMethodsZ,
  });
  useEffect(() => {
    if (status != null) onStatusChange?.(status);
  }, [status, onStatusChange]);
  useEffect(() => {
    setState((state) => ({ ...state, ...memoProps }));
  }, [memoProps, setState]);
  useEffect(() => () => onStatusChange?.("released"), []);
  const key = path[path.length - 1];
  const value = {
    key,
    disabled,
    needsControlOf,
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
