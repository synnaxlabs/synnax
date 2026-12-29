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
import { primitive, scheduler, TimeSpan } from "@synnaxlabs/x";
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

import { CSS } from "@/css";
import { Reports } from "@/schematic/node/common/indicator/reports";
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

export type Problems = Reports.Problems;
export type Report = Reports.Report;

/** @returns whether there is a problem to show. */
export const isShown = ({ stale, missing, unmatched }: Problems): boolean =>
  stale.length > 0 || missing.length > 0 || unmatched.length > 0;

const Context = createContext<Reports.Store | null>(null);
Context.displayName = "Schematic.Node.IndicatorContext";

// How long the first samples get to arrive after a schematic shows.
const SETTLE = TimeSpan.seconds(1);

export interface ProviderProps extends PropsWithChildren {
  /** Whether the schematic shows. Its symbols leave while it does not. */
  visible: boolean;
}

/** Provider holds what is wrong with the symbols inside it. */
export const Provider = ({ visible, children }: ProviderProps): ReactElement => {
  const [store] = useState(Reports.createStore);
  // Symbols that show again wait for their samples again.
  useEffect(() => {
    if (!visible) return;
    const timeout = setTimeout(() => store.setSettled(true), SETTLE.milliseconds);
    return () => {
      clearTimeout(timeout);
      store.setSettled(false);
    };
  }, [store, visible]);
  return <Context value={store}>{children}</Context>;
};

const subscribeNone = (): (() => void) => () => {};

const NONE: channel.Key[] = [];

/**
 * @returns the channels among silent, which have sent nothing, whose first sample is
 * late. There are none for a second after the schematic shows, so a symbol shows no
 * problem while its first sample is on its way.
 */
export const useMissing = (silent: channel.Key[]): channel.Key[] => {
  const store = use(Context);
  const set = silent.filter((ch) => primitive.isNonZero(ch));
  const late = useSyncExternalStore(
    store?.subscribe ?? subscribeNone,
    () => set.length > 0 && (store == null || store.isSettled()),
  );
  return late ? set : NONE;
};

/** Reports what is wrong with a symbol, by the key of its node. Null for nothing. */
export const useReport = (key: string, report: Report | null): void => {
  const store = use(Context);
  // A layout effect, so a symbol with no name never repeats a badge for a frame.
  useLayoutEffect(
    () => (report == null ? undefined : store?.report(key, report)),
    [store, key, report],
  );
};

// How often the reader of all reports draws again at most. The channels of one failed
// task go stale one after another.
const READ_PERIOD = TimeSpan.milliseconds(250);
const NO_REPORTS: ReadonlyMap<string, Report> = new Map();

/**
 * @returns what is wrong with each symbol of the schematic, by the key of its node. It
 * is empty for a second after the schematic opens, and keeps its last answer for a
 * second after the schematic shows again.
 */
export const useReports = (): ReadonlyMap<string, Report> => {
  const store = use(Context);
  const [reports, setReports] = useState(NO_REPORTS);
  useEffect(() => {
    if (store == null) return;
    const read = scheduler.throttle(() => {
      if (store.isSettled()) setReports(new Map(store.all()));
    }, READ_PERIOD);
    read();
    const unsubscribe = store.subscribe(read);
    return () => {
      unsubscribe();
      read.cancel();
    };
  }, [store]);
  return reports;
};

const badgesOf = ({ stale, missing, unmatched }: Problems): BadgesProps => ({
  stale: stale.length > 0,
  unknown: missing.length > 0 || unmatched.length > 0,
});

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
export const Named = ({ beside = "name", ...problems }: NamedProps): ReactElement => (
  <div
    className={CSS.cls(
      CSS.B("node-indicator"),
      CSS.BM("node-indicator", `beside-${beside}`),
    )}
  >
    <Badges {...badgesOf(problems)} />
  </div>
);

// useIsRepeated returns whether the symbols with a name already show the problem of
// every channel in channels.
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
export const Unnamed = ({
  stale,
  missing,
  unmatched,
}: Problems): ReactElement | null => {
  const showsStale = !useIsRepeated("stale", stale);
  const showsMissing = !useIsRepeated("missing", missing);
  const showsUnmatched = !useIsRepeated("unmatched", unmatched);
  if (!showsStale && !showsMissing && !showsUnmatched) return null;
  return (
    <div
      className={CSS.cls(
        CSS.B("node-indicator"),
        CSS.BM("node-indicator", "beside-body"),
      )}
    >
      <Badges stale={showsStale} unknown={showsMissing || showsUnmatched} />
    </div>
  );
};
