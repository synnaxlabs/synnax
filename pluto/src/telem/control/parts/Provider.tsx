// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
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
import { control } from "@/telem/control/aether";
import { useContext } from "@/telem/control/Controller";
import { EMPTY, type Snapshot, Store, userKeysOf } from "@/telem/control/parts/store";
import { User } from "@/user";

const Context = createContext<Store | null>(null);
Context.displayName = "Control.PartsContext";

/** @returns the store of the view around the caller, or null outside of one. */
export const useStore = (): Store | null => use(Context);

const subscribeNone = (): (() => void) => () => {};

/**
 * @returns what read returns, and undefined outside of a view. read returns the same
 * value while nothing changes.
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
  /** colors holds the colors that a person picked, by the color key of the holder. */
  colors?: Record<string, color.Color>;
}

/**
 * Provider follows who has control of each part of a view, such as a symbol. It sits
 * inside the controller of the view, around everything that shows control.
 */
export const Provider = ({
  colors = NO_COLORS,
  children,
}: ProviderProps): ReactElement => {
  const [store] = useState(() => new Store());
  const { needsControlOf, status } = useContext();
  const { reported: states } = Aether.useControlled({
    type: control.States.TYPE,
    schema: control.statesZ,
    props: { needsControlOf, colors },
    select: (state) => state.states,
  });
  const userKeys = userKeysOf(states);
  const { data: users } = User.useResultMultiple(
    userKeys.length === 0 ? null : { keys: userKeys },
  );
  useLayoutEffect(() => {
    const names = new Map(users?.map(({ key, name }) => [key, name]));
    store.update({ picked: colors, users: names }, states);
  }, [store, colors, users, states]);
  const { data: channels } = Channel.useResultMultiple(
    needsControlOf.length === 0 ? null : { where: { key: { in: needsControlOf } } },
  );
  useEffect(() => {
    const isShared = ({ virtual, concurrency }: channel.Channel): boolean =>
      virtual && concurrency === xControl.Concurrency.shared;
    store.setShared((channels ?? []).filter(isShared).map((ch) => ch.key));
  }, [store, channels]);
  // Nobody took a part when this view released it, as from the toolbar, or when its
  // writer ended.
  useEffect(() => {
    if (status !== "released" && status !== "failed") return;
    store.expectReturn();
    store.acknowledge();
  }, [store, status]);
  return <Context value={store}>{children}</Context>;
};

export interface UseActionsReturn {
  /** disabled is true while a person cannot take control, such as in edit mode. */
  disabled: boolean;
  /** isDenied returns whether the user may write none of the channels of these parts. */
  isDenied: (parts: string[]) => boolean;
  /**
   * takeParts gets control of only these parts, one step above who has them. It leaves
   * out each channel that the user may not write.
   */
  takeParts: (parts: string[], absolute?: boolean) => void;
  /** returnParts returns control of only these parts. */
  returnParts: (parts: string[]) => void;
}

/** @returns what takes and returns control of parts of the view. */
export const useActions = (): UseActionsReturn => {
  const store = use(Context);
  const { disabled, rights, takeChannels, returnChannels } = useContext();
  const channelsOf = (parts: string[]): channel.Key[] => store?.channelsOf(parts) ?? [];
  const writable = (parts: string[]): channel.Key[] =>
    channelsOf(parts).filter((key) => !rights.denied.includes(key));
  return {
    disabled: disabled || store == null,
    isDenied: (parts) => channelsOf(parts).length > 0 && writable(parts).length === 0,
    takeParts: (parts, absolute = false) =>
      takeChannels({ channels: writable(parts), absolute }),
    returnParts: (parts) => returnChannels(writable(parts)),
  };
};

/**
 * Sends a command, and returns false when it cannot go out: the user may not write the
 * channels of the part, or another has control of it. A person sees the reason.
 */
export type Guard = <A extends unknown[]>(
  send: (...args: A) => void,
) => (...args: A) => boolean;

export interface UsePartReturn {
  /** lost is true when another took the part from this view. */
  lost: boolean;
  guard: Guard;
}

/** Registers a part of a view that sends commands to channels. */
export const usePart = (
  key: string,
  name: string,
  channels: channel.Key[],
): UsePartReturn => {
  const store = use(Context);
  const { isDenied } = useActions();
  const addStatus = Status.useAdder();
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
      if (isDenied([key])) {
        addStatus({
          variant: "error",
          name,
          message: "Failed to command channel",
          description: control.DENIED,
        });
        return false;
      }
      if (store?.isBlocked(key) === true) {
        store.refuse(key);
        return false;
      }
      send(...args);
      return true;
    };
  return { lost, guard };
};
