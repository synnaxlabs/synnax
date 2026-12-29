// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/common/indicator/Indicator.css";

import type { channel } from "@synnaxlabs/client";
import { Badge } from "@synnaxlabs/lyra/badge";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { primitive } from "@synnaxlabs/x";
import {
  createContext,
  type PropsWithChildren,
  type ReactElement,
  use,
  useLayoutEffect,
  useState,
  useSyncExternalStore,
} from "react";

import { CSS } from "@/css";
import { Shown } from "@/schematic/node/common/indicator/shown";
import { Staleness } from "@/vis/staleness";

/** Unknown shows that a state has no data, or names no entry. */
const Unknown = (): ReactElement => (
  <Badge.Badge
    status="warning"
    className={CSS.B("unknown-badge")}
    role="img"
    aria-label="Unknown"
  >
    <Status.Indicator variant="warning">
      <Icon.QuestionMark className={CSS.BE("unknown-badge", "icon")} />
    </Status.Indicator>
  </Badge.Badge>
);

export interface BadgesProps {
  stale: boolean;
  unknown?: boolean;
}

/** Badges shows the stale and unknown badges side by side. */
export const Badges = ({ stale, unknown = false }: BadgesProps): ReactElement => (
  <Flex.Box x align="center" gap="tiny">
    {stale && <Staleness.Badge />}
    {unknown && <Unknown />}
  </Flex.Box>
);

export type Problems = Shown.Problems;

/** @returns whether there is a problem to show. */
export const isShown = ({ stale, unknown }: Problems): boolean =>
  stale.length > 0 || unknown.length > 0;

const Context = createContext<Shown.Store | null>(null);
Context.displayName = "Schematic.Node.IndicatorContext";

/** Provider holds which problems the named symbols inside it show. */
export const Provider = ({ children }: PropsWithChildren): ReactElement => {
  const [store] = useState(Shown.createStore);
  return <Context value={store}>{children}</Context>;
};

export interface NamedProps extends Problems {
  /** What the badges sit beside. Defaults to the name. */
  beside?: "name" | "body";
}

/**
 * Named shows the badges of a symbol beside its name, on the side away from the symbol.
 * Render it in the item that holds the name. A name inside the drawing has no room
 * beside it, so render it beside the body there. It takes no room, so a badge that
 * comes or goes moves nothing.
 */
export const Named = ({
  stale,
  unknown,
  beside = "name",
}: NamedProps): ReactElement => {
  const store = use(Context);
  useLayoutEffect(() => store?.add({ stale, unknown }), [store, stale, unknown]);
  return (
    <div
      className={CSS.cls(
        CSS.B("node-indicator"),
        CSS.BM("node-indicator", `beside-${beside}`),
      )}
    >
      <Badges stale={stale.length > 0} unknown={unknown.length > 0} />
    </div>
  );
};

const subscribeNone = (): (() => void) => () => {};

// useIsRepeated returns whether the named symbols already show the problem of every
// channel in channels.
const useIsRepeated = (problem: keyof Problems, channels: channel.Key[]): boolean => {
  const store = use(Context);
  return useSyncExternalStore(store?.subscribe ?? subscribeNone, () =>
    channels.every((ch) => primitive.isNonZero(ch) && store?.has(problem, ch) === true),
  );
};

/**
 * Unnamed shows the badges of a symbol that shows no name at the right of its body. It
 * leaves out a problem that a named symbol shows for the same channel.
 */
export const Unnamed = ({ stale, unknown }: Problems): ReactElement | null => {
  const showsStale = !useIsRepeated("stale", stale);
  const showsUnknown = !useIsRepeated("unknown", unknown);
  if (!showsStale && !showsUnknown) return null;
  return (
    <div
      className={CSS.cls(
        CSS.B("node-indicator"),
        CSS.BM("node-indicator", "beside-body"),
      )}
    >
      <Badges stale={showsStale} unknown={showsUnknown} />
    </div>
  );
};
