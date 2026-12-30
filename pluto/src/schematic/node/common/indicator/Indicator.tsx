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
import { useMemoArray } from "@synnaxlabs/lyra/memo";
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

const NONE: channel.Key[] = [];

export type Problems = Reports.Problems;
export type Report = Reports.Report;

/** @returns whether there is a problem to show. */
export const isShown = ({
  stale = NONE,
  missing = NONE,
  unmatched = NONE,
  unreadable = NONE,
}: Partial<Problems>): boolean =>
  stale.length > 0 ||
  missing.length > 0 ||
  unmatched.length > 0 ||
  unreadable.length > 0;

const Context = createContext<Reports.Store | null>(null);
Context.displayName = "Schematic.Node.IndicatorContext";

// How long the first sample of a channel gets to arrive.
const GRACE = TimeSpan.seconds(1);

export interface ProviderProps extends PropsWithChildren {
  /** Whether the schematic shows. Its symbols leave while it does not. */
  visible: boolean;
}

/** Provider holds what is wrong with the symbols inside it. */
export const Provider = ({ visible, children }: ProviderProps): ReactElement => {
  const [store] = useState(Reports.createStore);
  // A hidden schematic has no symbols, and one that shows takes a moment to draw them.
  // It is a layout effect, so no reader sees the reports of a schematic that just hid.
  useLayoutEffect(() => {
    const release = store.wait();
    if (!visible) return release;
    const timeout = setTimeout(release, GRACE.milliseconds);
    return () => {
      clearTimeout(timeout);
      release();
    };
  }, [store, visible]);
  return <Context value={store}>{children}</Context>;
};

const subscribeNone = (): (() => void) => () => {};

/**
 * @returns the channels among silent, which have sent nothing, whose first sample is
 * late. Each has a second from when the symbol starts to read it, so a symbol shows no
 * problem while its first sample is on its way. Outside a Provider none has any time.
 */
export const useMissing = (silent: channel.Key[]): channel.Key[] => {
  const store = use(Context);
  const set = useMemoArray(silent.filter((ch) => primitive.isNonZero(ch)));
  const [late, setLate] = useState<readonly channel.Key[]>(NONE);
  if (set.length === 0 && late.length > 0) setLate(NONE);
  const isWaiting = store != null && set.some((ch) => !late.includes(ch));
  // The wait ends in the commit that reports the late channels.
  useLayoutEffect(() => {
    if (!isWaiting) return;
    const release = store.wait();
    const timeout = setTimeout(() => setLate(set), GRACE.milliseconds);
    return () => {
      clearTimeout(timeout);
      release();
    };
  }, [store, set, isWaiting]);
  return set.filter((ch) => store == null || late.includes(ch));
};

/** Reports what is wrong with a symbol or a line, by its key. Null for nothing. */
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
 * @returns what is wrong with each symbol and line of the schematic, by its key. It
 * keeps its last answer while a first sample can still arrive, and while the schematic
 * does not show.
 */
export const useReports = (): ReadonlyMap<string, Report> => {
  const store = use(Context);
  const [reports, setReports] = useState(NO_REPORTS);
  useEffect(() => {
    if (store == null) return;
    const read = scheduler.throttle(() => {
      if (!store.isWaiting()) setReports(new Map(store.all()));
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

/** @returns the badges that show the problems. */
export const badgesOf = ({
  stale,
  missing,
  unmatched,
  unreadable,
}: Problems): BadgesProps => ({
  stale: stale.length > 0,
  unknown: missing.length > 0 || unmatched.length > 0 || unreadable.length > 0,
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
  unreadable,
}: Problems): ReactElement | null => {
  const showsStale = !useIsRepeated("stale", stale);
  const showsMissing = !useIsRepeated("missing", missing);
  const showsUnmatched = !useIsRepeated("unmatched", unmatched);
  const showsUnreadable = !useIsRepeated("unreadable", unreadable);
  const showsUnknown = showsMissing || showsUnmatched || showsUnreadable;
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
