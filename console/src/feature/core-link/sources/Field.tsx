// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/core-link/sources/Field.css";

import type { link } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Component } from "@synnaxlabs/lyra/component";
import { context } from "@synnaxlabs/lyra/context";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { useSpinner } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree } from "@synnaxlabs/lyra/tree";
import {
  Channel as PChannel,
  type Flux,
  Group,
  Resource,
  Synnax,
} from "@synnaxlabs/pluto";
import { type Aggregation, type deep, destructor, search, state } from "@synnaxlabs/x";
import { type MouseEvent, type ReactElement, useRef, useState } from "react";

import {
  aggregationsOf,
  type Choice,
  CORE,
  EVERY_SAMPLE,
  keyOf,
  MAX_EVERY,
  nameChoice,
  reductionOf,
  setChoice,
} from "@/feature/core-link/sources/choice";
import {
  build,
  isMadeHere,
  type Line,
  summarize,
  toLines,
  unlistedOf,
} from "@/feature/core-link/sources/tree";
import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";

const B = "copy-sources";
const LINE_HEIGHT = 36;

const STORED = { where: { virtual: false, builtin: { eq: false } } } as const;
const EVERY_FOLDER = { where: Channel.FOLDERS };

// A press on an option would blur the number below it, which commits the number and
// closes the select before the click.
const keepFocus = (e: MouseEvent): void => e.preventDefault();

/** The option of a line that follows the line above it. */
const FOLLOW = "follow";
const EXCLUDED = "none";
const OFFERED = [1, 10, 100, 1000];
const GROUP_SIZE = "Samples per group";

const AGGREGATIONS: Record<Aggregation, ReactElement> = {
  decimate: (
    <>
      <Icon.Downsample />
      First sample
    </>
  ),
  average: (
    <>
      <Icon.Wave.Sine />
      Average
    </>
  ),
  min_max: (
    <>
      <Icon.Waveform />
      Min/max
    </>
  ),
};

interface Choices {
  root?: Channel.Branch;
  error?: Flux.ErrorResult["status"];
}

/** Retrieves the channels that a copy can take, with what holds them. */
const useChoices = (): Choices => {
  const { details } = Synnax.useConnectionStatus();
  const channels = PChannel.useResultList(STORED);
  const folders = Group.useResultList(EVERY_FOLDER);
  const ids = Channel.projectIDs(channels.data ?? [], folders.data ?? []);
  const projects = Resource.useResultMultiple(ids.length === 0 ? null : { ids });
  for (const result of [channels, folders])
    if (result.variant === "error") return { error: result.status };
  if (channels.data == null || folders.data == null) return {};
  return {
    root: build(
      channels.data.filter((ch) => isMadeHere(ch, details.clusterKey)),
      folders.data,
      new Map((projects.data ?? []).map(({ id, name }) => [id.key, name])),
    ),
  };
};

interface ChoiceSelectProps {
  line: Line;
  onChange: (choice: Choice | null) => void;
  preview: boolean;
}

const ChoiceSelect = ({
  line: { name, channel, choice, isOwn, holder },
  onChange,
  preview,
}: ChoiceSelectProps): ReactElement => {
  const [visible, setVisible] = useState(false);
  const { every, aggregation: held } = choice === "none" ? EVERY_SAMPLE : choice;
  // A choice of every sample has no groups, so what stands for one waits for a number.
  const [waiting, setWaiting] = useState<Aggregation | null>(null);
  const aggregation = waiting ?? held;
  const aggregations = aggregationsOf(channel);
  // A pick closes the select, which blurs the number: the pick wins over a typed one.
  const picked = useRef(false);
  const handleVisibleChange = (arg: state.SetArg<boolean>): void => {
    const next = state.resolve(arg, visible);
    if (next) picked.current = false;
    else setWaiting(null);
    setVisible(next);
  };
  let value = choice === "none" ? EXCLUDED : String(every);
  if (!isOwn && holder != null) value = FOLLOW;
  const handleChange = (next: string): void => {
    picked.current = true;
    if (next === FOLLOW) onChange(null);
    else if (next === EXCLUDED) onChange(EXCLUDED);
    else onChange(reductionOf(Number(next), aggregation));
    setWaiting(null);
  };
  const handleNumber = (every: number): void => {
    if (picked.current) return;
    onChange(reductionOf(every, aggregation));
    handleVisibleChange(false);
  };
  const handleAggregation = (next: Aggregation): void => {
    if (every === 1) setWaiting(next);
    else onChange(reductionOf(every, next));
  };
  const offered =
    choice === "none" || OFFERED.includes(every) || !isOwn
      ? OFFERED
      : [...OFFERED, every].toSorted((a, b) => a - b);
  return (
    <Select.Simple<string>
      resourceName="choice"
      value={value}
      onChange={handleChange}
      allowNone={false}
      searchHidden
      variant="floating"
      preview={preview}
      visible={visible}
      onVisibleChange={handleVisibleChange}
      className={CSS.cls(
        CSS.BE(B, "choice"),
        value === FOLLOW && CSS.BEM(B, "choice", "followed"),
      )}
      dialogProps={{ className: CSS.BE(B, "choices") }}
      triggerProps={{
        variant: "shadow",
        size: "small",
        "aria-label": `Samples of ${name}`,
      }}
      footer={
        <Flex.Box y gap="small" className={CSS.BE(B, "more")}>
          {aggregations.length > 1 && (
            <Select.Buttons<Aggregation>
              value={aggregation}
              onChange={handleAggregation}
              size="small"
              role="group"
              aria-label="What stands for each group of samples"
            >
              {aggregations.map((key) => (
                <Select.Item key={key} itemKey={key} onMouseDown={keepFocus}>
                  {AGGREGATIONS[key]}
                </Select.Item>
              ))}
            </Select.Buttons>
          )}
          <Input.Item x grow label={GROUP_SIZE} padHelpText={false} align="center">
            <Input.Numeric
              size="small"
              aria-label={GROUP_SIZE}
              value={every}
              onChange={handleNumber}
              bounds={{ lower: 1, upper: MAX_EVERY }}
              integer
              showDragHandle={false}
            />
          </Input.Item>
        </Flex.Box>
      }
    >
      {holder != null && (
        <Select.Item
          itemKey={FOLLOW}
          label={nameChoice(choice)}
          onMouseDown={keepFocus}
        >
          Same as {holder}
        </Select.Item>
      )}
      {offered.map((n) => (
        <Select.Item key={String(n)} itemKey={String(n)} onMouseDown={keepFocus}>
          {nameChoice(reductionOf(n, aggregation))}
        </Select.Item>
      ))}
      <Select.Item itemKey={EXCLUDED} onMouseDown={keepFocus}>
        {nameChoice(EXCLUDED)}
      </Select.Item>
    </Select.Simple>
  );
};

interface LineContextValue {
  choose: (key: string, choice: Choice | null) => void;
  preview: boolean;
  highlight?: string;
}

const [LineContext, useLineContext] = context.create<LineContextValue>({
  displayName: "CoreLink.LineContext",
  providerName: "CoreLink.SourcesField",
});

const iconOf = ({ key, channel }: Line): ReactElement => {
  if (channel != null) {
    const Resolved = PChannel.resolveIcon(channel.payload);
    return <Resolved />;
  }
  if (key === CORE) return <Icon.Core />;
  return key.startsWith("project/") ? <Icon.Project /> : <Icon.Group />;
};

const LineItem = (props: Tree.ItemRenderProps<string>): ReactElement | null => {
  const { itemKey } = props;
  const line = List.useItem<string, Line>(itemKey);
  const { choose, preview, highlight } = useLineContext("CoreLink.LineItem");
  if (line == null) return null;
  const { name, channel, copied, total } = line;
  return (
    <Tree.Item
      {...props}
      className={CSS.cls(
        CSS.BE(B, "line"),
        itemKey === CORE && CSS.BEM(B, "line", "root"),
        copied === 0 && CSS.BEM(B, "line", "excluded"),
      )}
    >
      {iconOf(line)}
      <Text.Text
        level="small"
        weight={channel == null ? 500 : 450}
        overflow="fade"
        highlight={highlight}
        className={CSS.BE(B, "name")}
      >
        {name}
      </Text.Text>
      {channel == null && (
        <Text.Text level="small" color={9} className={CSS.BE(B, "count")}>
          {copied > 0 && copied < total && `${copied.toLocaleString()} of `}
          {total.toLocaleString()}
        </Text.Text>
      )}
      <ChoiceSelect
        line={line}
        onChange={(next) => choose(itemKey, next)}
        preview={preview}
      />
    </Tree.Item>
  );
};

const lineItem = Component.renderProp(LineItem);

const NO_MATCH = (
  <Flex.Box center full>
    <Text.Text color={9}>No channels match</Text.Text>
  </Flex.Box>
);

const NONE: string[] = [];

// The lines come from one computation, so a change to any of them gives a new reader.
const subscribe = () => destructor.NOOP;

const toNodes = ({ branches, leaves }: Channel.Branch): Tree.Node[] => [
  ...branches.map((b) => ({ key: b.key, children: toNodes(b) })),
  ...leaves.map(({ key }) => ({ key })),
];

/** @returns the lines that hold a line with its own choice, or else a sole project. */
const initiallyOpen = (
  root: Channel.Branch,
  lines: ReadonlyMap<string, Line>,
): string[] => {
  const holds = (branch: Channel.Branch): boolean =>
    [...branch.leaves, ...branch.branches].some(({ key }) => lines.get(key)!.isOwn) ||
    branch.branches.some(holds);
  const open = Channel.branchesOf(root)
    .filter(holds)
    .map(({ key }) => key);
  if (open.length === 0 && root.branches.length === 1) return [root.branches[0].key];
  return open;
};

interface ChooserProps {
  root: Channel.Branch;
  value: link.copy.Source[];
  onChange: (value: link.copy.Source[]) => void;
  preview: boolean;
}

const Chooser = ({ root, value, onChange, preview }: ChooserProps): ReactElement => {
  const lines = toLines(root, value);
  const [term, setTerm] = useState("");
  const [open, setOpen] = useState(() => initiallyOpen(root, lines));
  // A search opens every line, so it keeps the ones that the user closed.
  const [closed, setClosed] = useState<string[]>([]);
  const searching = !search.isBlank(term);
  let shown = root;
  let missing = NONE;
  if (searching) {
    const found = Channel.searchIn(root, term);
    ({ missing } = found);
    shown = Channel.narrow(root, ({ key }) => found.leaves.has(key));
  }
  const folders = Channel.branchesOf(shown).map(({ key }) => key);
  const expanded = searching ? folders.filter((key) => !closed.includes(key)) : open;
  const children = toNodes(shown);
  const unlisted = unlistedOf(lines, value);
  const getItem = List.createGetItem<string, Line>(
    (key) => lines.get(key),
    (keys) => keys.flatMap((key) => lines.get(key) ?? []),
  );
  const tree = Tree.use({
    nodes:
      searching && children.length === 0
        ? []
        : [...(searching ? [] : [{ key: CORE }]), ...children],
    toggleOn: "caret",
    expanded,
    onExpandedChange: (next) => {
      const keys = typeof next === "function" ? next(expanded) : next;
      if (searching) setClosed(folders.filter((key) => !keys.includes(key)));
      else setOpen(keys);
    },
  });
  return (
    <Flex.Box y empty full className={CSS.B(B)}>
      <Channel.Search
        term={term}
        onTermChange={(next) => {
          setTerm(next);
          setClosed([]);
        }}
        missing={children.length > 0 ? missing : NONE}
      />
      {unlisted.length > 0 && (
        <Flex.Box x align="center" justify="between" className={CSS.BE(B, "unlisted")}>
          <Text.Text level="small" status="warning">
            {unlisted.length === 1
              ? "1 choice is for something that is not in this list"
              : `${unlisted.length.toLocaleString()} choices are for things that are not in this list`}
          </Text.Text>
          {!preview && (
            <Button.Button
              variant="text"
              size="small"
              onClick={() =>
                onChange(value.filter(({ item }) => lines.has(keyOf(item))))
              }
            >
              Remove
            </Button.Button>
          )}
        </Flex.Box>
      )}
      <div className={CSS.BE(B, "lines")}>
        <LineContext
          value={{
            choose: (key, choice) => onChange(setChoice(value, key, choice)),
            preview,
            highlight: searching && Channel.isPlain(term) ? term : undefined,
          }}
        >
          <Tree.Tree<string, Line>
            {...tree}
            getItem={getItem}
            subscribe={subscribe}
            selected={NONE}
            onSelect={(_, { clicked }) => {
              if (clicked != null && folders.includes(clicked)) tree.toggle(clicked);
            }}
            itemHeight={LINE_HEIGHT}
            emptyContent={NO_MATCH}
            aria-label="What to copy"
          >
            {lineItem}
          </Tree.Tree>
        </LineContext>
      </div>
      <Flex.Box x align="center" className={CSS.BE(B, "foot")}>
        <Text.Text level="small" color={9}>
          {summarize(lines.get(CORE)!)}
        </Text.Text>
      </Flex.Box>
    </Flex.Box>
  );
};

/** Props for {@link Field}. */
export interface FieldProps {
  path: deep.Target<link.copy.Source[]>;
}

/**
 * Chooses what a copy takes: the tree of this Core with one choice on each line. A line
 * without its own choice follows the nearest line above that has one. The field fills
 * the box that holds it.
 */
export const Field = ({ path }: FieldProps): ReactElement => {
  const { root, error } = useChoices();
  const loading = useSpinner(root == null && error == null);
  return (
    <Form.Field<link.copy.Source[]>
      path={path}
      showLabel={false}
      padHelpText={false}
      className={CSS.BE(B, "field")}
    >
      {({ value, onChange, preview = false }) =>
        root == null ? (
          <Flex.Box center full>
            {error != null && <Status.Summary status={error} />}
            {loading && <Icon.Loading />}
          </Flex.Box>
        ) : (
          <Chooser root={root} value={value} onChange={onChange} preview={preview} />
        )
      }
    </Form.Field>
  );
};
