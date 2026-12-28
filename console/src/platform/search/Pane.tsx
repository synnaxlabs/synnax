// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, project, rack, ranger, status } from "@synnaxlabs/client";
import { Color } from "@synnaxlabs/lyra/color";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import {
  Channel,
  Color as PColor,
  Errors,
  Project,
  Rack,
  Ranger,
} from "@synnaxlabs/pluto";
import { type color, errors, primitive, TimeRange, TimeSpan } from "@synnaxlabs/x";
import { Fragment, type ReactElement, type ReactNode } from "react";

import { CSS } from "@/platform/css";
import { Palette } from "@/platform/palette";

// A result can be deleted while it is highlighted, and a read can fail.
const Failed = ({ error }: Errors.FallbackProps): ReactElement => {
  // A read wraps the error of the Core, which says why the read failed.
  const cause = Array.from(errors.causes(error)).at(-1);
  return (
    <Status.Summary
      variant="error"
      level="small"
      center={false}
      message="Failed to load details"
      description={errors.fromUnknown(cause ?? error).message}
    />
  );
};

export interface DetailProps {
  icon?: ReactNode;
  title: ReactNode;
  /** Names the kind of result, such as its type. */
  aside?: ReactNode;
  /** The facts. They can suspend, and a failed read shows in their place. */
  children?: ReactNode;
}

/** The head of a pane, which lines up with the first result, then its facts. */
export const Detail = ({ icon, title, aside, children }: DetailProps): ReactElement => (
  <>
    <Flex.Box
      x
      align="center"
      justify="between"
      gap="medium"
      className={CSS.BE("palette", "pane-head")}
    >
      <Text.Text weight={500} color={11} gap="medium" overflow="fade">
        {icon}
        {title}
      </Text.Text>
      {aside != null && (
        <Text.Text level="small" color={9} gap="medium">
          {aside}
        </Text.Text>
      )}
    </Flex.Box>
    {children != null && (
      <Flex.Box y gap="medium" className={CSS.BE("palette", "pane-body")}>
        <Errors.SuspenseBoundary loading={null} FallbackComponent={Failed}>
          {children}
        </Errors.SuspenseBoundary>
      </Flex.Box>
    )}
  </>
);

export interface Field {
  /** Names the value only when the value cannot name itself. */
  label?: string;
  value: ReactNode;
}

/**
 * The facts of a result, one under the next. A fact with no value is left out. Each is
 * an item of the {@link Detail} itself, so one that can shrink does in a short pane.
 */
export const Fields = ({ fields }: { fields: Field[] }): ReactElement => (
  <>
    {fields.map(({ label, value }, i) => {
      if (value == null || value === "") return null;
      const body =
        typeof value === "string" ? (
          <Text.Text level="small" color={10}>
            {value}
          </Text.Text>
        ) : (
          value
        );
      if (label == null) return <Fragment key={i}>{body}</Fragment>;
      return (
        <Flex.Box key={i} y gap="tiny">
          <Text.Text level="small" color={9}>
            {label}
          </Text.Text>
          {body}
        </Flex.Box>
      );
    })}
  </>
);

/**
 * The description of a result, first among its facts: the line breaks its author typed,
 * up to three lines, with the matched words marked.
 */
export const Description = ({ children }: { children: string }): ReactElement => {
  const term = Palette.useTerm();
  return (
    <Text.Text
      level="small"
      color={10}
      highlight={term}
      lineClamp={3}
      className={CSS.BE("palette", "pane-description")}
    >
      {children}
    </Text.Text>
  );
};

/** The most entries a list shows before it counts the rest. */
const SHOWN = 4;

const More = ({ count }: { count: number }): ReactElement | null =>
  count > 0 ? (
    <Text.Text level="small" color={9} className={CSS.BE("palette", "entry-detail")}>
      and {count} more
    </Text.Text>
  ) : null;

export interface EntryProps {
  /** Names the kind of thing. Its tint, if any, is the thing's own color. */
  icon?: ReactNode;
  children: ReactNode;
}

/** One fact in a pane: an icon that names its kind, then body text. */
export const Entry = ({ icon, children }: EntryProps): ReactElement => (
  <Flex.Box x align="center" gap="medium" className={CSS.BE("palette", "entry")}>
    {icon != null && <span className={CSS.BE("palette", "icon")}>{icon}</span>}
    {typeof children === "string" ? (
      <Text.Text level="small" color={10} overflow="fade">
        {children}
      </Text.Text>
    ) : (
      children
    )}
  </Flex.Box>
);

export interface ChannelListProps {
  keys: channel.Key[];
  /** The color each channel draws in, marked as the legend of the plot marks it. */
  colors?: Map<channel.Key, color.Color | undefined>;
}

/** The names of the channels, first ones first, then how many more. */
export const ChannelList = ({
  keys,
  colors,
}: ChannelListProps): ReactElement | null => {
  const unique = [...new Set(keys.filter((k) => k !== 0))];
  const { data } = Channel.useResultMultiple(
    unique.length > 0 ? { where: { key: { in: unique } } } : null,
  );
  if (unique.length === 0) return null;
  const byKey = new Map(data?.map((ch) => [ch.key, ch]));
  const shown = unique.slice(0, SHOWN);
  return (
    <Flex.Box y gap={0}>
      {shown.map((key) => {
        const ch = byKey.get(key);
        const ChannelIcon = Channel.resolveIcon(ch?.payload);
        const c = colors?.get(key);
        return (
          <Entry
            key={key}
            icon={
              c == null ? (
                <ChannelIcon />
              ) : (
                <Color.Swatch
                  value={c}
                  size="tiny"
                  variant="text"
                  draggable={false}
                  tabIndex={-1}
                />
              )
            }
          >
            {ch?.name ?? ""}
          </Entry>
        );
      })}
      <More count={unique.length - shown.length} />
    </Flex.Box>
  );
};

/** The ranges a visualization shows: saved ranges by name, windows by their span. */
export const RangeList = ({ refs }: { refs: ranger.Ref[] }): ReactElement | null => {
  const keys = refs.flatMap((r) => (r.variant === "key" ? [r.key] : []));
  const { data } = Ranger.useResultMultiple(keys.length > 0 ? { keys } : null);
  const resolve = PColor.useResolve();
  if (refs.length === 0) return null;
  const byKey = new Map(data?.map((r) => [r.key, r]));
  const shown = refs.slice(0, SHOWN);
  return (
    <Flex.Box y gap={0}>
      {shown.map((ref) => {
        if (ref.variant === "key") {
          const range = byKey.get(ref.key);
          return (
            <Entry
              key={ref.key}
              icon={<Icon.Range {...Icon.tint(resolve(range?.color))} />}
            >
              {range?.name ?? ""}
            </Entry>
          );
        }
        const { window } = ref;
        if (window.variant === "dynamic")
          return (
            <Entry key={`rolling/${window.timeSpan}`} icon={<Icon.Dynamic />}>
              {`Rolling ${new TimeSpan(window.timeSpan).toString()}`}
            </Entry>
          );
        const range = new TimeRange(
          BigInt(window.timeRange.start),
          BigInt(window.timeRange.end),
        );
        return (
          <Entry
            key={`static/${window.timeRange.start}/${window.timeRange.end}`}
            icon={<Icon.Range />}
          >
            <Telem.Text.TimeRange level="small" color={10}>
              {range}
            </Telem.Text.TimeRange>
          </Entry>
        );
      })}
      <More count={refs.length - shown.length} />
    </Flex.Box>
  );
};

const ProjectNameBase = ({ projectKey }: { projectKey: project.Key }): ReactElement => {
  const { name } = Project.use({ key: projectKey });
  return (
    <Entry icon={<Icon.Project />} key={projectKey}>
      {name}
    </Entry>
  );
};

/** The name of the project that holds a visualization, or why it failed to load. */
export const ProjectName = ({
  projectKey,
}: {
  projectKey: project.Key;
}): ReactElement => (
  <Errors.SuspenseBoundary loading={null} FallbackComponent={Failed}>
    <ProjectNameBase projectKey={projectKey} />
  </Errors.SuspenseBoundary>
);

export interface ControlFieldsProps {
  icon: Icon.ReactElement;
  /** What the visualization holds, such as "3 symbols". */
  summary: string;
  controls: channel.Key[];
  reads: channel.Key[];
  project?: project.Key;
}

/** The facts of a visualization that commands channels, such as a schematic. */
export const ControlFields = ({
  icon,
  summary,
  controls,
  reads,
  project,
}: ControlFieldsProps): ReactElement => (
  <Fields
    fields={[
      { value: <Entry icon={icon}>{summary}</Entry> },
      {
        label: "Controls",
        value: controls.length > 0 ? <ChannelList keys={controls} /> : null,
      },
      {
        label: "Reads",
        value: reads.length > 0 ? <ChannelList keys={reads} /> : null,
      },
      { value: project != null ? <ProjectName projectKey={project} /> : null },
    ]}
  />
);

/** The name of the rack that runs a task. */
export const RackName = ({ rackKey }: { rackKey: rack.Key }): ReactElement | null => {
  const rck = Rack.useResult({ key: rackKey }).data;
  if (rck == null) return null;
  return <Entry icon={<Icon.Rack />}>{rck.name}</Entry>;
};

/** Says that the saved configuration differs from the one the Driver has. */
export const Drifted = (): ReactElement => (
  <Flex.Box x align="center" gap="medium" className={CSS.BE("palette", "entry")}>
    <span className={CSS.BE("palette", "icon")}>
      <Status.Indicator variant="warning">
        <Icon.Refresh />
      </Status.Indicator>
    </span>
    <Text.Text level="small" color={10}>
      Changed since deploy
    </Text.Text>
  </Flex.Box>
);

/** A state: its dot, its message, and why, when the state says why. */
export const State = ({ status: s }: { status: status.Status }): ReactElement => (
  <Flex.Box y gap={0}>
    <Entry icon={<Status.Indicator variant={s.variant} />}>{s.message}</Entry>
    {primitive.isNonZero(s.description) && (
      <Status.Description
        level="small"
        color={9}
        className={CSS.BE("palette", "entry-detail")}
      >
        {s.description}
      </Status.Description>
    )}
  </Flex.Box>
);

const taskState = (s: status.Status, running: boolean): status.Status => {
  if (s.variant === "error" || s.variant === "warning" || s.variant === "loading")
    return s;
  if (running) return { ...s, variant: "success", message: "Running" };
  if (s.variant === "disabled") return s;
  return { ...s, variant: "disabled", message: "Stopped", description: "" };
};

export interface TaskStateProps {
  status: status.Status;
  running: boolean;
}

/**
 * The state of a task: a problem first, as its row shows it, then running or stopped.
 */
export const TaskState = ({ status: s, running }: TaskStateProps): ReactElement => (
  <State status={taskState(s, running)} />
);
