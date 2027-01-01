// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/channel/Chooser.css";

import {
  type channel,
  type group,
  type resource,
  status,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Component } from "@synnaxlabs/lyra/component";
import { context } from "@synnaxlabs/lyra/context";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useAsyncEffect, useSpinner } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree } from "@synnaxlabs/lyra/tree";
import { Channel, Flux, Group, Resource, Synnax } from "@synnaxlabs/pluto";
import { destructor, search, sleep, TimeSpan } from "@synnaxlabs/x";
import {
  type ClipboardEvent,
  type KeyboardEvent,
  type MouseEvent,
  type PropsWithChildren,
  type ReactElement,
  useRef,
  useState,
} from "react";

import {
  type Branch,
  branchesOf,
  build,
  compact,
  find,
  isPlain,
  keysOf,
  type Line,
  narrow,
  type Order,
  projectIDs,
  ROOT,
  searchIn,
  type Sizes,
  toLines,
  toNodes,
} from "@/platform/channel/choices";
import { FOLDERS } from "@/platform/channel/folders";
import { CSS } from "@/platform/css";
import { SavedData } from "@/platform/saved-data";

const B = "channel-chooser";
const LINE_HEIGHT = 30;
const RETRY_WAIT = TimeSpan.seconds(2);

const EVERY_FOLDER = { where: FOLDERS };
const NO_CHANNELS: channel.Channel[] = [];
const NO_FOLDERS: group.Group[] = [];
const NO_PROJECTS: resource.Resource[] = [];

/** What a {@link Chooser} chooses from: channels in the tree of their folders. */
export interface Choices {
  /**
   * Absent until the channels load. The first tree is never one that an earlier chooser
   * left behind, so a caller can take its first choice from it.
   */
  root?: Branch;
  /** Why the channels did not load. It goes when a later read works. */
  error?: Flux.ErrorResult["status"];
}

/** The last read of the lists behind the choices. */
interface ChoicesRead extends Pick<Choices, "error"> {
  client: Client;
  query: Channel.ListQuery;
}

const isReadOf = (
  read: ChoicesRead | undefined,
  client: Client | null,
  query: Channel.ListQuery,
): read is ChoicesRead => read?.client === client && read.query === query;

/** Retrieves the channels of the query with the folders that hold them. */
export const useChoices = (query: Channel.ListQuery): Choices => {
  const client = Synnax.use();
  const [read, setRead] = useState<ChoicesRead>();
  useAsyncEffect(
    async (signal) => {
      if (client == null) return;
      while (!signal.aborted) {
        let error: Choices["error"];
        try {
          await Promise.all([
            Channel.retrieveList(client, query),
            client.groups.watch(EVERY_FOLDER).retrieve(),
          ]);
        } catch (exc) {
          error = Flux.errorResult("retrieve channels", exc).status;
        }
        if (signal.aborted) return;
        setRead({ client, query, error });
        if (error == null) return;
        await sleep.sleep(RETRY_WAIT);
      }
    },
    [client, query],
  );
  const channels = Channel.useResultList(query);
  const folders = Group.useResultList(EVERY_FOLDER);
  const ids = projectIDs(channels.data ?? NO_CHANNELS, folders.data ?? NO_FOLDERS);
  const projects = Resource.useResultMultiple(ids.length === 0 ? null : { ids });
  if (channels.variant === "error") return { error: channels.status };
  if (folders.variant === "error") return { error: folders.status };
  // A list that nobody watched for a while starts with an old answer.
  if (!isReadOf(read, client, query)) return {};
  if (read.error != null) return { error: read.error };
  if (channels.data == null || folders.data == null) return {};
  const names = new Map(
    (projects.data ?? NO_PROJECTS).map(({ key, name }) => [key, name]),
  );
  return { root: build(channels.data, folders.data, names) };
};

export interface UseSizesOptions extends Pick<SavedData.LoadOptions, "refresh"> {
  /** Whether to read nothing. */
  disabled?: boolean;
}

/** Reads the size of the saved data of each channel. */
export const useSizes = ({
  disabled = false,
  refresh,
}: UseSizesOptions = {}): SavedData.Loaded<Sizes> => {
  const client = Synnax.use();
  return SavedData.useLoaded(
    client == null || disabled ? null : client.key,
    async () => {
      const { channels } = await client!.diskUsage();
      return new Map(channels.map(({ key, size }) => [key, size]));
    },
    { refresh },
  );
};

interface LineContextValue {
  pick: (key: string) => void;
  preview: boolean;
  highlight?: string;
}

const [LineContext, useLineContext] = context.create<LineContextValue>({
  displayName: "Chooser.LineContext",
  providerName: "Chooser",
});

interface CountProps {
  line: Line;
}

const Count = ({ line: { picked, chosen, total } }: CountProps): ReactElement => {
  const some = picked === "some";
  return (
    <Text.Text
      level="small"
      color={9}
      className={CSS.cls(CSS.BE(B, "count"), some && CSS.BEM(B, "count", "partial"))}
    >
      {some && `${chosen.toLocaleString()} of `}
      {total.toLocaleString()}
    </Text.Text>
  );
};

const LineItem = (props: Tree.ItemRenderProps<string>): ReactElement | null => {
  const { itemKey } = props;
  const line = List.useItem<string, Line>(itemKey);
  const { pick, preview, highlight } = useLineContext("Chooser.LineItem");
  if (line == null) return null;
  const { name, project, channel: ch, picked, size } = line;
  const root = itemKey === ROOT;
  const folder = ch == null && !root;
  const Resolved = ch == null ? Icon.Group : Channel.resolveIcon(ch.payload);
  return (
    <Tree.Item
      {...props}
      className={CSS.cls(
        CSS.BE(B, "line"),
        root && !preview && CSS.BEM(B, "line", "root"),
      )}
    >
      {!preview && (
        <Input.Checkbox
          value={picked === "all"}
          indeterminate={picked === "some"}
          onChange={() => pick(itemKey)}
          size="small"
          aria-label={`Select ${name}`}
        />
      )}
      {!root && <Resolved />}
      <Text.Text
        level="small"
        weight={ch == null ? 500 : 450}
        color={10}
        overflow="fade"
        highlight={highlight}
      >
        {name}
      </Text.Text>
      {project != null && (
        <Text.Text level="small" color={9} overflow="fade">
          {project}
        </Text.Text>
      )}
      {folder && <Count line={line} />}
      {size != null && (
        <Text.Text
          level="small"
          color={size.isZero ? 7 : 9}
          className={CSS.BE(B, "size")}
        >
          {size.isZero ? "No data" : size.toString("semantic")}
        </Text.Text>
      )}
    </Tree.Item>
  );
};

const lineItem = Component.renderProp(LineItem);

const SEARCH_ICON = <Icon.Search color={9} />;

const NoLines = ({ children }: PropsWithChildren): ReactElement => (
  <Flex.Box center full>
    <Text.Text color={9}>{children}</Text.Text>
  </Flex.Box>
);

const NO_MATCH = <NoLines>No channels match</NoLines>;
const NOTHING_SELECTED = <NoLines>No channels selected</NoLines>;

const NONE: string[] = [];

// The lines come from one computation, so a change to any of them gives a new reader.
const subscribe = () => destructor.NOOP;

interface OrderButtonProps extends Required<Pick<ChooserProps, "sizes">> {
  order: Order;
  onChange: (order: Order) => void;
}

const OrderButton = ({
  order,
  onChange,
  sizes: { value, error, retry },
}: OrderButtonProps): ReactElement => {
  const shared = { variant: "text", size: "small", textColor: 9 } as const;
  if (error != null) {
    const { description } = status.fromException(error, "");
    return (
      <Button.Button
        {...shared}
        tooltip={`Failed to read the sizes. Click to try again. ${description}`}
        onClick={retry}
      >
        <Icon.Warning />
        Name
      </Button.Button>
    );
  }
  return (
    <Button.Button
      {...shared}
      disabled={value == null}
      tooltip={order === "name" ? "Show the largest first" : "Sort by name"}
      onClick={() => onChange(order === "name" ? "size" : "name")}
    >
      {order === "name" ? <Icon.Text /> : <Icon.Arrow.Down />}
      {order === "name" ? "Name" : "Largest first"}
    </Button.Button>
  );
};

/** What the chooser shows of its choices. */
interface Shown {
  branch: Branch;
  /** The names of a pasted list that no channel has. */
  missing: string[];
}

const show = (
  root: Branch,
  term: string,
  only: ReadonlySet<channel.Key> | null,
): Shown => {
  let branch = root;
  if (only != null) branch = narrow(branch, ({ channel: { key } }) => only.has(key));
  let missing: string[] = [];
  const searching = !search.isBlank(term);
  if (searching) {
    const found = searchIn(branch, term);
    ({ missing } = found);
    branch = narrow(branch, ({ key }) => found.leaves.has(key));
  }
  return { branch: compact(branch, searching || only != null), missing };
};

const nameRoot = (root: Line, searching: boolean, only: boolean): string => {
  if (searching)
    return root.total === 1 ? "1 match" : `${root.total.toLocaleString()} matches`;
  return only ? "Selected" : root.name;
};

/** @returns the text as a search. A copied list has one name on each line. */
const fromPaste = (text: string): string =>
  text
    .split(/[\r\n\t,]+/)
    .map((name) => name.trim())
    .filter((name) => name !== "")
    .join(", ");

export interface ChooserProps {
  choices: Choices;
  value: channel.Key[];
  onChange: (value: channel.Key[]) => void;
  /**
   * The size of the saved data of each channel. Without it, the chooser shows no sizes.
   */
  sizes?: SavedData.Loaded<Sizes>;
  /** Shows only the chosen channels, with no way to change the choice. */
  preview?: boolean;
}

/**
 * Chooses many channels: a tree of folders with a checkbox on each line. The first line
 * takes every channel, or every match of a search.
 */
export const Chooser = ({
  choices: { root, error },
  ...rest
}: ChooserProps): ReactElement => {
  const loading = useSpinner(root == null && error == null);
  if (root != null) return <Loaded root={root} {...rest} />;
  return (
    <Flex.Box center full>
      {error != null && <Status.Summary status={error} />}
      {loading && <Icon.Loading />}
    </Flex.Box>
  );
};

interface LoadedProps extends Omit<ChooserProps, "choices"> {
  root: Branch;
}

const Loaded = ({
  root,
  value,
  onChange,
  sizes,
  preview = false,
}: LoadedProps): ReactElement => {
  const selected = new Set(value);
  const [term, setTerm] = useState("");
  const [order, setOrder] = useState<Order>("name");
  // The channels that "Show selected" listed when it was pressed, so a line stays under
  // the pointer when its check goes.
  const [listed, setOnly] = useState<ReadonlySet<channel.Key> | null>(null);
  const only = preview ? selected : listed;
  const [open, setOpen] = useState<string[]>(() =>
    [...toLines(root, selected).values()]
      .filter(({ picked }) => picked === "some")
      .map(({ key }) => key),
  );
  // A search opens every folder, so it keeps the ones that the user closed.
  const [closed, setClosed] = useState<string[]>([]);
  const inputRef = useRef<HTMLInputElement>(null);
  const shift = useRef(false);
  const anchor = useRef<{ key: string; on: boolean } | null>(null);

  const searching = !search.isBlank(term);
  const filtered = searching || only != null;
  const { branch, missing } = show(root, term, only);
  const offered = new Set(keysOf(root));
  const unlisted = value.filter((key) => !offered.has(key));
  const lines = toLines(branch, selected, sizes?.value);
  const all = lines.get(ROOT)!;
  lines.set(ROOT, { ...all, name: nameRoot(all, searching, only != null) });
  const folders = branchesOf(branch).map(({ key }) => key);
  const expanded = filtered ? folders.filter((key) => !closed.includes(key)) : open;
  const nodes: Tree.Node[] =
    all.total === 0 ? [] : [{ key: ROOT }, ...toNodes(branch, order, lines)];
  const getItem = List.createGetItem<string, Line>(
    (key) => lines.get(key),
    (keys) => keys.flatMap((key) => lines.get(key) ?? []),
  );
  const tree = Tree.use({
    nodes,
    toggleOn: "caret",
    expanded,
    onExpandedChange: (next) => {
      const keys = typeof next === "function" ? next(expanded) : next;
      if (filtered) setClosed(folders.filter((key) => !keys.includes(key)));
      else setOpen(keys);
    },
  });

  const set = (keys: channel.Key[], on: boolean): void => {
    if (preview) return;
    const next = new Set(selected);
    for (const key of keys)
      if (on) next.add(key);
      else next.delete(key);
    onChange([...next]);
  };

  /** @returns the channels of the lines from one line to another. */
  const between = (from: string, to: string): channel.Key[] | undefined => {
    const { keys } = tree.shape;
    const [a, b] = [keys.indexOf(from), keys.indexOf(to)];
    if (a < 0 || b < 0) return undefined;
    return keys.slice(Math.min(a, b), Math.max(a, b) + 1).flatMap((key) => {
      const ch = lines.get(key)?.channel;
      if (ch != null) return [ch.key];
      // An open folder counts by its lines in the stretch, not whole.
      if (key === ROOT || expanded.includes(key)) return [];
      const folder = find(branch, key);
      return folder == null ? [] : keysOf(folder);
    });
  };

  const pick = (key: string): void => {
    const node = find(branch, key);
    if (node == null) return;
    const from = anchor.current;
    if (shift.current && from != null) {
      const stretch = between(from.key, key);
      if (stretch != null) {
        set(stretch, from.on);
        return;
      }
    }
    const on = lines.get(key)?.picked !== "all";
    anchor.current = { key, on };
    set(keysOf(node), on);
  };

  const changeTerm = (next: string): void => {
    setTerm(next);
    setClosed([]);
  };
  const clearTerm = (): void => {
    changeTerm("");
    inputRef.current?.focus();
  };
  const handleKeyDown = (e: KeyboardEvent): void => {
    if (!searching) return;
    if (e.key === "Escape") {
      e.preventDefault();
      e.stopPropagation();
      clearTerm();
    } else if (e.key === "Enter" && !e.metaKey && !e.ctrlKey) {
      e.preventDefault();
      set(keysOf(branch), true);
      inputRef.current?.select();
    }
  };
  const handlePaste = (e: ClipboardEvent): void => {
    const text = e.clipboardData.getData("text").trim();
    if (!/[\r\n\t]/.test(text)) return;
    e.preventDefault();
    changeTerm(fromPaste(text));
  };

  return (
    <Flex.Box y empty full className={CSS.B(B)}>
      <Flex.Box x align="center" className={CSS.BE(B, "search")}>
        <Input.Text
          ref={inputRef}
          size="small"
          level="h5"
          color={9}
          variant="text"
          grow
          startContent={SEARCH_ICON}
          endContent={
            term !== "" && (
              <Button.Button
                variant="text"
                size="small"
                square
                textColor={9}
                tooltip="Clear search"
                onClick={clearTerm}
              >
                <Icon.Close />
              </Button.Button>
            )
          }
          value={term}
          onChange={changeTerm}
          onKeyDown={handleKeyDown}
          onPaste={handlePaste}
          placeholder="Search channels..."
        />
        {sizes != null && (
          <OrderButton order={order} onChange={setOrder} sizes={sizes} />
        )}
      </Flex.Box>
      {missing.length > 0 && all.total > 0 && (
        <Text.Text level="small" status="warning" className={CSS.BE(B, "missing")}>
          Not found: {missing.join(", ")}
        </Text.Text>
      )}
      {unlisted.length > 0 && (
        <Flex.Box x align="center" justify="between" className={CSS.BE(B, "unlisted")}>
          <Text.Text level="small" status="warning">
            {unlisted.length === 1
              ? "1 selected channel is not in this list"
              : `${unlisted.length.toLocaleString()} selected channels are not in this list`}
          </Text.Text>
          {!preview && (
            <Button.Button
              variant="text"
              size="small"
              onClick={() => set(unlisted, false)}
            >
              Remove
            </Button.Button>
          )}
        </Flex.Box>
      )}
      <div
        className={CSS.BE(B, "lines")}
        onClickCapture={(e: MouseEvent) => {
          shift.current = e.shiftKey;
        }}
      >
        <LineContext
          value={{
            pick,
            preview,
            highlight: searching && isPlain(term) ? term : undefined,
          }}
        >
          <Tree.Tree<string, Line>
            {...tree}
            getItem={getItem}
            subscribe={subscribe}
            selected={NONE}
            onSelect={(_, { clicked }) => {
              if (clicked == null) return;
              if (clicked === ROOT || lines.get(clicked)?.channel != null)
                pick(clicked);
              else tree.toggle(clicked);
            }}
            itemHeight={LINE_HEIGHT}
            emptyContent={preview && value.length === 0 ? NOTHING_SELECTED : NO_MATCH}
            aria-label="Channels"
          >
            {lineItem}
          </Tree.Tree>
        </LineContext>
      </div>
      {!preview && (
        <Flex.Box x align="center" justify="between" className={CSS.BE(B, "foot")}>
          {value.length === 0 ? (
            <Text.Text level="small" color={9}>
              Nothing selected
            </Text.Text>
          ) : (
            <Button.Button
              variant="text"
              size="small"
              gap="small"
              tooltip="Clear selection"
              onClick={() => {
                onChange([]);
                setOnly(null);
              }}
            >
              {value.length.toLocaleString()} selected
              <Icon.Close />
            </Button.Button>
          )}
          {(value.length > 0 || only != null) && (
            <Button.Button
              variant="text"
              size="small"
              textColor={9}
              onClick={() => {
                setClosed([]);
                setOnly(only == null ? selected : null);
              }}
            >
              {only == null ? "Show selected" : "Show all"}
            </Button.Button>
          )}
        </Flex.Box>
      )}
    </Flex.Box>
  );
};
