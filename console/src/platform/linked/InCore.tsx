// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Dialog } from "@synnaxlabs/lyra/dialog";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import {
  type Context,
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  use,
  useId,
  useLayoutEffect,
  useState,
  useSyncExternalStore,
} from "react";
import { createPortal } from "react-dom";

import { CSS } from "@/platform/css";
import { Palette } from "@/platform/palette";
import { Session } from "@/session";

// What a part takes from the place it is drawn in. All of it is about the UI. A context
// that is missing here breaks in plain sight, and can never reach the wrong Core.
const PLACE_CONTEXTS = [
  ...Dialog.CONTEXTS,
  ...List.CONTEXTS,
  ...Menu.CONTEXTS,
  ...Select.CONTEXTS,
  ...Shortcut.CONTEXTS,
  ...Palette.CONTEXTS,
] as Context<unknown>[];

interface Slot {
  core: string;
  host: HTMLElement;
  place: unknown[];
  children: ReactNode;
}

let slots: ReadonlyMap<string, Slot> = new Map();
const listeners = new Set<() => void>();

const subscribe = (listener: () => void): (() => void) => {
  listeners.add(listener);
  return () => listeners.delete(listener);
};

const setSlot = (key: string, slot: Slot | null): void => {
  const next = new Map(slots);
  if (slot == null) next.delete(key);
  else next.set(key, slot);
  slots = next;
  listeners.forEach((listener) => listener());
};

export interface InCoreProps extends PropsWithChildren {
  /** The key of the Core that the children belong to. */
  core: string;
}

const Placed = ({ core, children }: InCoreProps): ReactElement => {
  "use no memo"; // reads a fixed list of contexts in a loop
  const key = useId();
  const [host, setHost] = useState<HTMLElement | null>(null);
  const place = PLACE_CONTEXTS.map((context) => use(context));
  useLayoutEffect(() => {
    if (host != null) setSlot(key, { core, host, place, children });
  }, [key, core, host, children, ...place]);
  useLayoutEffect(() => () => setSlot(key, null), [key]);
  return <div ref={setHost} className={CSS.B("in-core")} />;
};

/**
 * Renders its children in the scope of a Core, at the place it is called from. A list
 * that several Cores share uses it for each item. The children take the client, the
 * session, and everything else of the Core from the real scope of that Core.
 */
export const InCore = ({ core, children }: InCoreProps): ReactNode =>
  Session.Linked.useKey() === core ? children : <Placed core={core}>{children}</Placed>;

/** Renders the parts that an {@link InCore} elsewhere gave to the enclosing Core. */
export const Slots = (): ReactElement => {
  const core = Session.Linked.useKey();
  const all = useSyncExternalStore(subscribe, () => slots);
  return (
    <>
      {[...all]
        .filter(([, slot]) => slot.core === core)
        .map(([key, { host, place, children }]) =>
          createPortal(
            PLACE_CONTEXTS.reduceRight<ReactNode>(
              (child, Provider, i) => <Provider value={place[i]}>{child}</Provider>,
              children,
            ),
            host,
            key,
          ),
        )}
    </>
  );
};
