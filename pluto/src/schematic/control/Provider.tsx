// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { type color, control as xControl, primitive } from "@synnaxlabs/x";
import {
  createContext,
  type PropsWithChildren,
  type ReactElement,
  use,
  useEffect,
  useLayoutEffect,
  useState,
  useSyncExternalStore,
} from "react";

import { Aether } from "@/aether";
import { Channel } from "@/channel";
import { EMPTY, type Snapshot, Store, userKeysOf } from "@/schematic/control/store";
import { Control } from "@/telem/control";
import { control } from "@/telem/control/aether";
import { User } from "@/user";

const Context = createContext<Store | null>(null);
Context.displayName = "Schematic.ControlContext";

/** @returns the store of the schematic around the caller, or null outside of one. */
export const useStore = (): Store | null => use(Context);

const subscribeNone = (): (() => void) => () => {};

/**
 * @returns what read returns, and undefined outside of a schematic. read returns the
 * same value while nothing changes.
 */
export const useRead = <T,>(read: (store: Store) => T): T | undefined => {
  const store = use(Context);
  return useSyncExternalStore(store?.subscribe ?? subscribeNone, () =>
    store == null ? undefined : read(store),
  );
};

/** @returns who has control of a part. */
export const useSnapshot = (part: string): Snapshot =>
  useRead((store) => store.get(part)) ?? EMPTY;

const NO_COLORS: Record<string, color.Color> = {};

export interface ProviderProps extends PropsWithChildren {
  /** authority is what the schematic commands a free part with. */
  authority: xControl.Authority;
  /** colors holds the colors that a person picked, by the color key of the holder. */
  colors?: Record<string, color.Color>;
}

/**
 * Provider follows who has control of each part of a schematic. It sits inside the
 * controller of the schematic, around the schematic and its legend.
 */
export const Provider = ({
  authority,
  colors = NO_COLORS,
  children,
}: ProviderProps): ReactElement => {
  const [store] = useState(() => new Store());
  const { needsControlOf, status } = Control.useContext();
  const [, { states }, setState] = Aether.use({
    type: control.States.TYPE,
    schema: control.statesZ,
    initialState: { states: [], needsControlOf, colors },
  });
  useEffect(() => {
    setState((prev) => ({ ...prev, needsControlOf, colors }));
  }, [needsControlOf, colors, setState]);
  const userKeys = userKeysOf(states);
  const { data: users } = User.useResultMultiple(
    userKeys.length === 0 ? null : { keys: userKeys },
  );
  useLayoutEffect(() => {
    const names = new Map(users?.map(({ key, name }) => [key, name]));
    store.update({ authority, picked: colors, users: names }, states);
  }, [store, authority, colors, users, states]);
  const { data: channels } = Channel.useResultMultiple(
    needsControlOf.length === 0 ? null : { where: { key: { in: needsControlOf } } },
  );
  useEffect(() => {
    const isShared = ({ virtual, concurrency }: channel.Channel): boolean =>
      virtual && concurrency === xControl.Concurrency.shared;
    store.setShared((channels ?? []).filter(isShared).map((ch) => ch.key));
  }, [store, channels]);
  // A release from anywhere, such as the toolbar, is not a loss.
  useEffect(() => {
    if (status !== "released") return;
    store.expectReturn();
    store.acknowledge();
  }, [store, status]);
  return <Context value={store}>{children}</Context>;
};

export interface UseActionsReturn {
  /** disabled is true while a person cannot take control, such as in edit mode. */
  disabled: boolean;
  /** takeParts gets control of only these parts, one step above who has them. */
  takeParts: (parts: string[], absolute?: boolean) => void;
  /** returnParts returns control of only these parts. */
  returnParts: (parts: string[]) => void;
}

/** @returns what takes and returns control of parts of the schematic. */
export const useActions = (): UseActionsReturn => {
  const store = use(Context);
  const { disabled, takeChannels, returnChannels } = Control.useContext();
  return {
    disabled: disabled || store == null,
    takeParts: (parts, absolute = false) => {
      if (store == null) return;
      takeChannels({ channels: store.channelsOf(parts), absolute });
    },
    returnParts: (parts) => {
      if (store == null) return;
      store.expectReturn(parts);
      returnChannels(store.channelsOf(parts));
    },
  };
};

/** Sends a command, and returns false when another has control and it cannot go out. */
export type Guard = <A extends unknown[]>(
  send: (...args: A) => void,
) => (...args: A) => boolean;

export interface UsePartReturn {
  /** lost is true when another took the part from this schematic. */
  lost: boolean;
  guard: Guard;
}

/** Registers a symbol that sends commands to channels. */
export const usePart = (
  key: string,
  name: string,
  channels: channel.Key[],
): UsePartReturn => {
  const store = use(Context);
  // A string compares by value, so a new list of the same channels changes nothing.
  const joined = channels.filter(primitive.isNonZero).join(",");
  useLayoutEffect(() => {
    if (store == null || joined === "") return;
    return store.register(key, { name, channels: joined.split(",").map(Number) });
  }, [store, key, name, joined]);
  const lost = useRead((s) => s.get(key).lost) ?? false;
  const guard: Guard =
    (send) =>
    (...args) => {
      if (store?.isBlocked(key) === true) {
        store.refuse(key);
        return false;
      }
      send(...args);
      return true;
    };
  return { lost, guard };
};
