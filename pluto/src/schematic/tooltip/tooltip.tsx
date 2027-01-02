// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/tooltip/tooltip.css";

import { channel } from "@synnaxlabs/client";
import { Description } from "@synnaxlabs/lyra/description";
import { Divider } from "@synnaxlabs/lyra/divider";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import type { Theming } from "@synnaxlabs/lyra/theming";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import {
  type destructor,
  location,
  type primitive,
  strings,
  TimeSpan,
} from "@synnaxlabs/x";
import {
  createContext,
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  use,
  useEffect,
  useState,
} from "react";

import { Channel } from "@/channel";
import { CSS } from "@/css";
import type { Node } from "@/schematic/node";
import { Synnax } from "@/synnax";
import { LatestSample } from "@/vis/latestSample";

export const ReadoutText = ({ label }: { label: string }): ReactElement => (
  <Text.Text level="small" variant="numeric" color={11}>
    {label}
  </Text.Text>
);

// hide hides the hover tooltip, and returns a destructor that shows it again.
const HideContext = createContext<(() => destructor.Destructor) | null>(null);
HideContext.displayName = "Tooltip.HideContext";

const HiddenContext = createContext(false);
HiddenContext.displayName = "Tooltip.HiddenContext";

/** Provider lets the parts of a schematic hide its hover tooltip. */
export const Provider = ({ children }: PropsWithChildren): ReactElement => {
  const [hiders, setHiders] = useState(0);
  const hide = (): destructor.Destructor => {
    setHiders((n) => n + 1);
    return () => setHiders((n) => n - 1);
  };
  return (
    <HideContext value={hide}>
      <HiddenContext value={hiders > 0}>{children}</HiddenContext>
    </HideContext>
  );
};

/**
 * Hides the hover tooltip of the schematic around the caller while hidden is true, such
 * as while a node shows a menu where the tooltip would cover it.
 */
export const useHidden = (hidden: boolean): void => {
  const hide = use(HideContext);
  useEffect(() => {
    if (!hidden || hide == null) return;
    return hide();
  }, [hidden, hide]);
};

/** useIsHidden returns whether a part of the schematic hides its hover tooltip. */
export const useIsHidden = (): boolean => use(HiddenContext);

export interface PanelProps {
  anchor: HTMLElement;
  config: Node.Config;
  /** stateChannels are the channels that the symbol reads its values from. */
  stateChannels: channel.Key[];
  /** commandChannels are the channels that the symbol writes commands to. */
  commandChannels: channel.Key[];
  /** Shows first, such as why the symbol has no data. It waits for no channel. */
  header?: ReactElement | null;
  /** Whether header says that a channel of the symbol was deleted. */
  deletedExplained?: boolean;
}

const PREFER: Tooltip.FrameProps["prefer"] = [
  { targetCorner: location.BOTTOM_CENTER, dialogCorner: location.TOP_CENTER },
  { targetCorner: location.TOP_CENTER, dialogCorner: location.BOTTOM_CENTER },
];
const LIST_CLASS = CSS.BE("schematic-tooltip", "list");

type KeysOf<C> = C extends object ? keyof C : never;
type Field = KeysOf<Node.Config>;

const FIELD_ROWS: { field: Field; label?: string }[] = [
  { field: "mode" },
  { field: "onClickDelay" },
  { field: "stalenessTimeout", label: "Stale timeout" },
];

const SPAN_FIELDS = new Set<Field>(["onClickDelay", "stalenessTimeout"]);

const kindIcon = (ch: channel.Channel): Icon.FC | null => {
  if (ch.calculated) return Icon.Calculation;
  if (ch.virtual) return Icon.Virtual;
  return null;
};

interface RowProps {
  label: ReactNode;
  value: ReactNode;
  labelColor?: Theming.Shade;
  valueClassName?: string;
  valueVariant?: Text.Variant;
}

const Row = ({
  label,
  value,
  labelColor,
  valueClassName,
  valueVariant,
}: RowProps): ReactElement => (
  <Description.Item>
    <Description.Label color={labelColor}>{label}</Description.Label>
    <Description.Value variant={valueVariant} className={valueClassName}>
      {value}
    </Description.Value>
  </Description.Item>
);

interface SampleAgeProps {
  channel: channel.Key;
}

const FrameDivider = (): ReactElement => (
  <Divider.Divider x className={CSS.BE("schematic-tooltip", "divider")} />
);

// Mounted only once the tooltip shows, so a mouse sweep creates no worker component. A
// channel with no known sample, such as a command channel that stores nothing, has no
// age to show.
const SampleAge = ({ channel }: SampleAgeProps): ReactElement | null => {
  const time = LatestSample.use({ channel })?.time;
  // The hook counts on the local clock, so the stamp moves by the measured skew.
  const { clockSkew } = Synnax.useConnectionStatus().details;
  const since = Telem.Text.useTimeSpanSince(time?.add(clockSkew) ?? 0).toString(
    "semantic",
  );
  if (time == null) return null;
  return (
    <>
      <FrameDivider />
      <Description.List level="small" justify="between" className={LIST_CLASS}>
        <Row
          valueClassName={CSS.BE("schematic-tooltip", "sample-age")}
          valueVariant="numeric"
          label={
            <>
              <Icon.TimeOutline />
              Sample age
            </>
          }
          value={since}
        />
      </Description.List>
    </>
  );
};

/** Shows a symbol's configuration beside its element. */
export const Panel = ({
  anchor,
  config,
  stateChannels,
  commandChannels,
  header,
  deletedExplained = false,
}: PanelProps): ReactElement | null => {
  const { delay, isWarm, markClosed } = Tooltip.useConfig();
  const [visible, setVisible] = useState(false);
  useEffect(() => {
    if (isWarm()) return setVisible(true);
    const timeout = setTimeout(
      () => setVisible(true),
      new TimeSpan(delay).milliseconds,
    );
    return () => clearTimeout(timeout);
  }, []);
  useEffect(() => (visible ? markClosed : undefined), [visible]);
  const values: Partial<Record<Field, primitive.Value>> = config;
  // Channels the symbol already streams come first, so the sample age row, which
  // follows the first one, adds no subscription.
  const channelRows = [
    ...stateChannels.map((key) => ({ key, role: "state" })),
    ...commandChannels.map((key) => ({ key, role: "command" })),
  ];
  const keys = channelRows.map(({ key }) => key);
  // The symbol reads the same answers, so the tooltip and the symbol agree.
  const deleted = Channel.useDeletedKeys(keys);
  // The header then says it all: the symbol has no channel left to name or to time out.
  const isGone =
    deletedExplained && keys.length > 0 && keys.every((key) => deleted.has(key));
  // A null query holds the fetch until the delay passes, so mouse sweeps fire nothing.
  const { data } = Channel.useResultMultiple(
    visible && keys.length > 0 ? { where: { key: { in: keys } } } : null,
  );
  if (!visible || (keys.length > 0 && data == null && header == null)) return null;
  const channels = channelRows.flatMap(({ key, role }) => {
    const RoleIcon = role === "command" ? Icon.Control : Icon.Channel;
    const ch = data?.find((c) => c.key === key);
    if (ch == null) {
      // A retrieve also leaves out a channel the user cannot read.
      if (!deleted.has(key) || isGone) return [];
      return (
        <Row
          key={`${role}-${key}`}
          labelColor={9}
          label={
            <>
              <RoleIcon />
              {Channel.DELETED_TEXT}
            </>
          }
          value={undefined}
        />
      );
    }
    const KindIcon = kindIcon(ch);
    return (
      <Row
        key={`${role}-${key}`}
        labelColor={10}
        label={
          <>
            <RoleIcon />
            {channel.displayName(ch)}
          </>
        }
        value={
          <>
            {KindIcon != null && <KindIcon />}
            {ch.dataType.toString(true)}
          </>
        }
      />
    );
  });
  const followed = keys
    .map((key) => data?.find((c) => c.key === key))
    .find((c) => c != null);
  const fields = FIELD_ROWS.flatMap(({ field, label }) => {
    const value = values[field];
    if (value == null) return [];
    // A control that reads no state has nothing to time out.
    if (field === "stalenessTimeout" && (isGone || values.stateChannel === 0))
      return [];
    // A zero click delay means none, so the row would only be noise.
    if (field === "onClickDelay" && value === 0) return [];
    const text = SPAN_FIELDS.has(field)
      ? new TimeSpan(Number(value)).toString("full")
      : String(value);
    return <Row key={field} label={label ?? strings.toSentence(field)} value={text} />;
  });
  const rows = channels.length + fields.length;
  if (rows === 0 && header == null) return null;
  return (
    <Tooltip.Frame
      anchor={anchor}
      prefer={PREFER}
      className={CSS.B("schematic-tooltip")}
    >
      {header}
      {header != null && rows > 0 && <FrameDivider />}
      {channels.length > 0 && (
        <Description.List level="small" justify="between" className={LIST_CLASS}>
          {channels}
        </Description.List>
      )}
      {channels.length > 0 && fields.length > 0 && <FrameDivider />}
      {fields.length > 0 && (
        <Description.List level="small" justify="between" className={LIST_CLASS}>
          {fields}
        </Description.List>
      )}
      {followed != null && <SampleAge key={followed.key} channel={followed.key} />}
    </Tooltip.Frame>
  );
};
