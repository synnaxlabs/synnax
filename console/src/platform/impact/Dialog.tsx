// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/impact/Dialog.css";

import {
  AccessDeniedError,
  type channel,
  impact,
  isConnectionError,
  PlanChangedError,
  resource,
  type Synnax as Client,
  ValidationError,
} from "@synnaxlabs/client";
import { Timeout, Unreachable } from "@synnaxlabs/freighter";
import { Badge } from "@synnaxlabs/lyra/badge";
import { Button } from "@synnaxlabs/lyra/button";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Header } from "@synnaxlabs/lyra/header";
import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Note } from "@synnaxlabs/lyra/note";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Triggers as PTriggers } from "@synnaxlabs/lyra/triggers";
import { Synnax } from "@synnaxlabs/pluto";
import { compare, type record, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import {
  type ReactElement,
  type ReactNode,
  useEffect,
  useId,
  useLayoutEffect,
  useReducer,
  useRef,
  useState,
} from "react";

import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { Tree } from "@/platform/tree";
import { Triggers } from "@/platform/triggers";

/** The inputs of the dialog: the channels to delete, and their names. */
export interface DialogParams {
  channels: channel.Key[];
  names: string[];
}

const ITEM_HEIGHT = Component.HEIGHTS.large;
const DISPLAY_ITEMS = 8;
/** Past this many entries, every group but the first starts closed. */
const MANY_ENTRIES = 100;
/** A spinner shows only after this long, so a fast load shows none. */
const SPINNER_DELAY = TimeSpan.milliseconds(150);
/** A spinner that shows stays at least this long, so it never flashes. */
const SPINNER_MIN = TimeSpan.milliseconds(300);

/** The effects that the dialog groups its entries by. Each has a hidden count. */
type GroupEffect = "restrict" | "cascade" | "detach" | "delete";

interface GroupSpec {
  effect: GroupEffect;
  title: string;
  /** note says what the group's effect means, under its records. */
  note?: string;
}

const groupsOf = (plural: boolean): GroupSpec[] => [
  { effect: "restrict", title: "Blocks the delete" },
  { effect: "cascade", title: plural ? "Deleted with them" : "Deleted with it" },
  { effect: "detach", title: plural ? "Loses a channel" : "Loses the channel" },
  {
    effect: "delete",
    title: plural ? "Older deleted channels" : "Older deleted channel",
    note: plural
      ? "A new channel with one of their names will not reconnect the records that " +
        "show them."
      : "A new channel with its name will not reconnect the records that show it.",
  },
];

/** Picks maps the text form of the record of each picked entry to its pick. */
type Picks = Record<string, impact.Effect>;

const recordKey = (e: impact.Entry): string => resource.idToString(e.record);

/**
 * How the user clears a blocker: a selector when it offers drop, a check when it offers
 * only delete, and nothing in the dialog when it offers neither.
 */
type PickKind = "choice" | "check" | "stuck";

const kindOf = (e: impact.Entry): PickKind => {
  if (e.choices.includes("drop")) return "choice";
  if (e.choices.includes("delete")) return "check";
  return "stuck";
};

/** Reports whether the caller may pick to delete the record of e with the change. */
const deletable = (e: impact.Entry): boolean => e.choices.includes("delete");

const picksOf = (picks: Picks): impact.Pick[] =>
  Object.entries(picks).map(([key, effect]) => ({
    record: resource.parseID(key),
    effect,
  }));

const messageOf = (names: string[]): string =>
  names.length === 1 ? `Delete channel ${names[0]}` : `Delete ${names.length} channels`;

const descriptionOf = (names: string[], empty: boolean): string => {
  const one = names.length === 1;
  const text = one
    ? "Deletes the channel and its data."
    : "Deletes the channels and their data.";
  const permanence = "This action cannot be undone.";
  if (!empty) return `${text} ${permanence}`;
  return `${text} Nothing else uses ${one ? "it" : "them"}. ${permanence}`;
};

const failureOf = (names: string[]): string =>
  names.length === 1 ? "Failed to delete channel" : "Failed to delete channels";

const deniedOf = (names: string[]): string =>
  names.length === 1
    ? `Cannot delete channel ${names[0]}`
    : `Cannot delete ${names.length} channels`;

/** Returns the next step when a blocker that the user cannot see has no delete. */
const hiddenBlocksOf = (plural: boolean): string => {
  const channel = plural ? "the channels" : "the channel";
  return (
    `A record that you cannot see uses ${channel} and cannot be deleted with it. ` +
    `Ask someone who can see it to remove ${channel} from it.`
  );
};

/** Returns the line for count records that keep a display link to the channel. */
const keptOf = (count: number, plural: boolean): string => {
  const channel = plural ? "a channel" : "the channel";
  return count === 1
    ? `1 more record keeps a link and shows ${channel} as deleted.`
    : `${count} more records keep a link and show ${channel} as deleted.`;
};

const blockedOf = (count: number): string =>
  count === 1 ? "1 record blocks the delete" : `${count} records block the delete`;

/**
 * Returns what to do about the blockers, counted by kind. The user removes the channel
 * from each stuck one.
 */
const blockedNextOf = (
  { choice, check, stuck }: Record<PickKind, number>,
  plural: boolean,
): string => {
  const count = choice + check + stuck;
  const channel = plural ? "channels" : "channel";
  if (stuck === count)
    return count === 1
      ? `Remove the ${channel} from it, or cancel.`
      : `Remove the ${channel} from each one, or cancel.`;
  const options = `"${CHOICE_NAMES.drop}" or "${CHOICE_NAMES.delete}"`;
  const pick =
    choice === 0
      ? `Check "${PICK_LABEL}"`
      : check === 0
        ? `Select ${options}`
        : `Check "${PICK_LABEL}", or select ${options},`;
  if (stuck > 0)
    return `${pick} where it shows, remove the ${channel} from the rest, or cancel.`;
  return count === 1 ? `${pick}, or cancel.` : `${pick} on each one, or cancel.`;
};

/** What failed: listing the records, or the delete itself. */
type Step = "plan" | "apply";

const DENIED: Record<Step, string> = {
  plan:
    "Your role cannot see a record that this delete names. Ask an admin for access, " +
    "then try again.",
  apply:
    "Your role cannot change a record that this delete changes. Ask an admin for " +
    "access or to delete it for you, or cancel.",
};

const UNREACHABLE: Record<Step, string> = {
  plan: "Check the connection to the Core, then try again.",
  apply: "Check the connection to the Core, then press Delete again.",
};

/** The next step when the Core may have the delete but no answer came back. */
const UNANSWERED =
  "The Core can still apply the delete. The Channels list shows the outcome.";

/** Reports whether err leaves the Core holding a request that it can still apply. */
const unanswered = (err: unknown): boolean =>
  Timeout.matches(err) || (err instanceof Unreachable && err.delivered);

/**
 * Returns why err failed step: our sentence with the next step when one helps, then the
 * error's own text and cause chain, as Status.fromException gives them. A denial gives
 * our sentence alone, since its text names users and records by key.
 */
const reasonOf = (err: unknown, step: Step): string => {
  if (AccessDeniedError.matches(err)) return DENIED[step];
  const { description } = Status.fromException(err, "");
  if (!isConnectionError(err)) return description;
  if (step === "apply" && unanswered(err)) return `${UNANSWERED} ${description}`;
  return `${UNREACHABLE[step]} ${description}`;
};

/** A plan with the records it names, as the dialog shows it. */
interface View {
  plan: impact.Plan;
  resources: Map<string, resource.Resource>;
  /** fresh holds each record that the plan lists and the plan before it did not. */
  fresh: Set<string>;
  /** freshHidden holds each effect whose hidden count grew since the plan before. */
  freshHidden: Set<GroupEffect>;
}

const GROUP_EFFECTS: GroupEffect[] = ["restrict", "cascade", "detach", "delete"];

/**
 * Returns the view of plan, with the records that its entries name. An entry with a
 * path names a deleted channel, so it names no record to retrieve. A record that
 * previous does not list is fresh.
 */
const createView = async (
  client: Client,
  plan: impact.Plan,
  previous: impact.Plan | null,
): Promise<View> => {
  const ids = plan.entries.filter((e) => e.path == null).map((e) => e.record);
  const found = ids.length === 0 ? [] : await client.resources.retrieve(ids);
  const fresh = new Set<string>();
  const freshHidden = new Set<GroupEffect>();
  if (previous != null) {
    const listed = new Set(previous.entries.map(recordKey));
    for (const e of plan.entries)
      if (!listed.has(recordKey(e))) fresh.add(recordKey(e));
    for (const effect of GROUP_EFFECTS)
      if (plan.hidden[effect] > previous.hidden[effect]) freshHidden.add(effect);
  }
  return {
    plan,
    resources: new Map(found.map((r) => [resource.idToString(r.id), r])),
    fresh,
    freshHidden,
  };
};

interface ResolvedEntry {
  key: string;
  entry: impact.Entry;
  resource?: resource.Resource;
  fresh: boolean;
}

/**
 * Icons for the records that no tree item shows, such as a channel's status or a
 * deleted channel.
 */
const TYPE_ICONS: Partial<Record<resource.Type, Icon.FC>> = {
  status: Icon.Status,
  channel: Icon.Channel,
};

/** Returns the name of the record of r, or the path of the deleted channel. */
const nameOf = (r: Pick<ResolvedEntry, "entry" | "resource">): string =>
  r.resource?.name ?? r.entry.path ?? r.entry.record.key;

/** Orders entries by name, then by record, so equal names keep one order. */
const ENTRY_ORDER = compare.chain<ResolvedEntry>(
  compare.by(nameOf),
  compare.by((r) => r.key),
);

interface FooterStatus {
  variant: "error" | "loading";
  message: string;
  description?: string;
}

const UPDATING: FooterStatus = { variant: "loading", message: "Updating the records" };

/**
 * Returns whether to show a spinner for a load: from SPINNER_DELAY after loading starts
 * until it stops, and for at least SPINNER_MIN.
 */
const useSpinner = (loading: boolean): boolean => {
  const [shownAt, setShownAt] = useState<TimeStamp | null>(null);
  useEffect(() => {
    if (loading && shownAt == null) {
      const timer = setTimeout(
        () => setShownAt(TimeStamp.now()),
        SPINNER_DELAY.milliseconds,
      );
      return () => clearTimeout(timer);
    }
    if (loading || shownAt == null) return;
    const left = SPINNER_MIN.milliseconds - TimeStamp.since(shownAt).milliseconds;
    const timer = setTimeout(() => setShownAt(null), Math.max(0, left));
    return () => clearTimeout(timer);
  }, [loading, shownAt]);
  return shownAt != null;
};

/** Matches the checks and the selector triggers of the picks, in document order. */
const PICK_CONTROLS = `.${CSS.BE("impact", "pick")} :is(input, button)`;

/** The label of every check that deletes a blocking record too. */
const PICK_LABEL = "Delete too";

/** The mark of a record that blocked a delete. */
const USES = "Uses the channel";
/** STOPS names the stop of a running task that a pick deletes, before the delete. */
const STOPS = "A running task stops first.";
/** STAYS_STOPPED names the stop of a running task that a pick drops a channel from. */
const STAYS_STOPPED = "A running task stops and stays stopped.";

/** The note of each pick that stops a running task. */
const TASK_NOTES: Partial<Record<impact.Effect, string>> = {
  drop: STAYS_STOPPED,
  delete: STOPS,
};

/** Returns the stop note of the hidden check, which may delete count hidden tasks. */
const hiddenStopsOf = (count: number): string =>
  count === 1
    ? "If it is a running task, it stops first."
    : "A running task among them stops first.";

/** Says why the record of a pick control blocks, or what else its pick does. */
interface PickNotes {
  /** mark says why the record blocks, after a delete that did not pick it. */
  mark?: string;
  /** note names what the pick does besides the delete, such as a stop. */
  note?: string;
}

/** Returns the id of the text that describes the pick control of id. */
const describedByOf = (id: string, { mark, note }: PickNotes): string | undefined =>
  mark != null ? `${id}-mark` : note != null ? `${id}-note` : undefined;

interface PickFrameProps extends PickNotes {
  /** id is the id of the pick control, which the notes take their ids from. */
  id: string;
  children: ReactNode;
}

/**
 * Lays out a pick control after its mark and note. The notes are hidden from a screen
 * reader, which reads them once, as the control's description.
 */
const PickFrame = ({ id, mark, note, children }: PickFrameProps): ReactElement => (
  <Flex.Box x align="center" gap="small" className={CSS.BE("impact", "pick")}>
    {mark != null && (
      <Text.Text
        id={`${id}-mark`}
        level="small"
        aria-hidden
        className={CSS.BE("impact", "error")}
      >
        {mark}
      </Text.Text>
    )}
    {note != null && (
      <Text.Text id={`${id}-note`} level="small" color={9} aria-hidden>
        {note}
      </Text.Text>
    )}
    {children}
  </Flex.Box>
);

interface CheckProps extends PickNotes {
  label: string;
  /** nameID is the id of the text that names the record, read before the label. */
  nameID?: string;
  picked: boolean;
  indeterminate?: boolean;
  disabled: boolean;
  onChange: (picked: boolean) => void;
}

const Check = ({
  label,
  nameID,
  picked,
  indeterminate,
  disabled,
  onChange,
  ...notes
}: CheckProps): ReactElement => {
  const id = useId();
  return (
    <PickFrame id={id} {...notes}>
      <Flex.Box x align="center" gap="small" className={CSS.BE("impact", "control")}>
        <Input.Checkbox
          id={id}
          className={CSS.BE("impact", "box")}
          aria-labelledby={nameID == null ? `${id}-label` : `${nameID} ${id}-label`}
          aria-describedby={describedByOf(id, notes)}
          value={picked}
          indeterminate={indeterminate}
          disabled={disabled}
          onChange={onChange}
        />
        <Text.Text
          el="label"
          id={`${id}-label`}
          htmlFor={id}
          level="small"
          aria-hidden
          className={CSS.cls(CSS.BE("impact", "label"), disabled && CSS.M("disabled"))}
        >
          {label}
        </Text.Text>
      </Flex.Box>
    </PickFrame>
  );
};

/** The name of each pick that a selector offers. */
const CHOICE_NAMES = {
  cancel: "Blocks the delete",
  drop: "Remove from task",
  delete: "Delete task",
} as const satisfies Partial<Record<impact.Effect, string>>;

type Choice = keyof typeof CHOICE_NAMES;

const CHOICE_ORDER: Choice[] = ["cancel", "drop", "delete"];

const CHOICE_ICONS: Record<Choice, Icon.ReactElement> = {
  cancel: <Icon.Lock />,
  drop: <Icon.Disconnect />,
  delete: <Icon.Delete />,
};

const choiceDescriptionOf = (choice: Choice, plural: boolean): string => {
  switch (choice) {
    case "cancel":
      return "Nothing is deleted.";
    case "drop":
      return plural
        ? "The task stays without each entry that uses a deleted channel."
        : "The task stays without each entry that uses the channel.";
    case "delete":
      return "The task is deleted too.";
  }
};

interface ChoiceSelectProps extends PickNotes {
  /** name names the record, read before the pick. */
  name: string;
  choices: impact.Effect[];
  value: impact.Effect;
  plural: boolean;
  disabled: boolean;
  onChange: (effect: impact.Effect) => void;
}

/** A selector for the pick of a record that offers a choice besides delete. */
const ChoiceSelect = ({
  name,
  choices,
  value,
  plural,
  disabled,
  onChange,
  ...notes
}: ChoiceSelectProps): ReactElement => {
  const id = useId();
  return (
    <PickFrame id={id} {...notes}>
      <Select.Simple<impact.Effect>
        className={CSS.BE("impact", "control")}
        value={value}
        onChange={onChange}
        resourceName="pick"
        allowNone={false}
        searchHidden
        variant="floating"
        disabled={disabled}
        triggerProps={{
          id,
          size: "small",
          // The trigger's name is this label, then the name of the pick.
          "aria-label": name,
          "aria-describedby": describedByOf(id, notes),
        }}
      >
        {CHOICE_ORDER.filter((c) => choices.includes(c)).map((c) => (
          <Select.Item<impact.Effect>
            key={c}
            itemKey={c}
            label={CHOICE_NAMES[c]}
            textValue={CHOICE_NAMES[c]}
          >
            {CHOICE_ICONS[c]}
            {CHOICE_NAMES[c]}
            <Select.ItemDescription>
              {choiceDescriptionOf(c, plural)}
            </Select.ItemDescription>
          </Select.Item>
        ))}
      </Select.Simple>
    </PickFrame>
  );
};

interface EntryProps {
  resolved: ResolvedEntry;
  index: number;
  translate?: number;
  /** pick is the user's pick for the entry, cancel when there is none. */
  pick: impact.Effect;
  unpicked: boolean;
  plural: boolean;
  disabled: boolean;
  onPick: (keys: string[], effect: impact.Effect) => void;
}

const Entry = ({
  resolved: { key, entry, resource: res, fresh },
  index,
  translate,
  pick,
  unpicked,
  plural,
  disabled,
  onPick,
}: EntryProps): ReactElement => {
  const id = useId();
  const Item = Tree.useItems()[entry.record.type] ?? Tree.DefaultItem;
  const TypeIcon = TYPE_ICONS[entry.record.type];
  const name = nameOf({ entry, resource: res });
  const treeIcon = res == null ? undefined : Item.icon(res);
  const icon = treeIcon ?? (TypeIcon == null ? null : <TypeIcon />);
  const mark = unpicked ? USES : undefined;
  const note = entry.record.type === "task" ? TASK_NOTES[pick] : undefined;
  let control: ReactNode = null;
  if (entry.effect === "restrict")
    switch (kindOf(entry)) {
      case "choice":
        control = (
          <ChoiceSelect
            name={name}
            choices={entry.choices}
            value={pick}
            plural={plural}
            mark={mark}
            note={note}
            disabled={disabled}
            onChange={(effect) => onPick([key], effect)}
          />
        );
        break;
      case "check":
        control = (
          <Check
            label={PICK_LABEL}
            nameID={`${id}-name`}
            picked={pick === "delete"}
            mark={mark}
            note={note}
            disabled={disabled}
            onChange={(v) => onPick([key], v ? "delete" : "cancel")}
          />
        );
        break;
      case "stuck":
        control = unpicked && (
          <Text.Text level="small" className={CSS.BE("impact", "error")}>
            {USES}
          </Text.Text>
        );
    }
  return (
    <List.Item<string>
      itemKey={key}
      index={index}
      translate={translate}
      className={CSS.BE("impact", "entry")}
      align="center"
      gap="medium"
    >
      <span className={CSS.BE("impact", "icon")}>{icon}</span>
      <Text.Text id={`${id}-name`} overflow="fade" grow>
        {name}
      </Text.Text>
      {fresh && <Badge.Badge status="warning">New</Badge.Badge>}
      {control}
    </List.Item>
  );
};

/** The list key of the item for a group's records that the user cannot see. */
const HIDDEN_KEY = "hidden";

interface HiddenEntryProps {
  index: number;
  translate?: number;
  count: number;
  /** fresh is true when the count grew since the plan before. */
  fresh: boolean;
  /** pick is the check for the records, absent when the user picks nothing for them. */
  pick?: Omit<CheckProps, "label" | "nameID" | "indeterminate">;
}

/** The item for the records of a group that the user cannot see. */
const HiddenEntry = ({
  index,
  translate,
  count,
  fresh,
  pick,
}: HiddenEntryProps): ReactElement => {
  const id = useId();
  return (
    <List.Item<string>
      itemKey={HIDDEN_KEY}
      index={index}
      translate={translate}
      className={CSS.BE("impact", "entry")}
      align="center"
      gap="medium"
    >
      <span className={CSS.BE("impact", "icon")}>
        <Icon.Hidden />
      </span>
      <Text.Text id={`${id}-name`} overflow="fade" grow>
        {count === 1 ? "1 record you cannot see" : `${count} records you cannot see`}
      </Text.Text>
      {fresh && <Badge.Badge status="warning">New</Badge.Badge>}
      {pick != null && <Check label={PICK_LABEL} nameID={`${id}-name`} {...pick} />}
    </List.Item>
  );
};

interface GroupProps {
  title: string;
  note?: string;
  entries: ResolvedEntry[];
  picks: Picks;
  unpicked: Set<string>;
  initiallyOpen: boolean;
  /** pickable is true for the records that block the delete, which the user picks. */
  pickable: boolean;
  plural: boolean;
  onPick: (keys: string[], effect: impact.Effect) => void;
  /** onPickAll picks delete on the records of keys, or puts back their picks. */
  onPickAll: (keys: string[], picked: boolean) => void;
  /** hidden is the number of the group's records that the user cannot see. */
  hidden: number;
  /** hiddenFresh is true when the hidden count grew since the plan before. */
  hiddenFresh: boolean;
  /** hiddenCheck is the check for the hidden records of a pickable group. */
  hiddenCheck: HiddenCheck;
  /** disabled locks every check of the group. */
  disabled: boolean;
}

/** The check for the hidden records that block the delete. */
interface HiddenCheck {
  picked: boolean;
  /** unpicked is true after a delete that the unpicked hidden records blocked. */
  unpicked: boolean;
  onChange: (picked: boolean) => void;
}

const Group = ({
  title,
  note,
  entries,
  picks,
  unpicked,
  initiallyOpen,
  pickable,
  plural,
  onPick,
  onPickAll,
  hidden,
  hiddenFresh,
  hiddenCheck,
  disabled,
}: GroupProps): ReactElement => {
  const [open, setOpen] = useState(initiallyOpen);
  const byKey = new Map(entries.map((e) => [e.key, e]));
  const items: record.Keyed<string>[] =
    hidden > 0 ? [...entries, { key: HIDDEN_KEY }] : entries;
  const { data, getItem } = List.useStaticData<string, record.Keyed<string>>({
    data: items,
  });
  // The hidden records share one check, so they count as one pick.
  const hiddenPicks = pickable && hidden > 0 ? 1 : 0;
  const checkable = pickable ? entries.filter((e) => deletable(e.entry)) : [];
  const pickCount = checkable.length + hiddenPicks;
  const pickedCount =
    checkable.filter((e) => picks[e.key] === "delete").length +
    (hiddenPicks > 0 && hiddenCheck.picked ? 1 : 0);
  const scrolls = items.length > DISPLAY_ITEMS;
  const scrollsClass = scrolls && CSS.M("scrolls");
  const choices = pickable && entries.some((e) => kindOf(e.entry) === "choice");
  return (
    <section
      className={CSS.cls(CSS.BE("impact", "group"), choices && CSS.M("choices"))}
      aria-label={title}
    >
      <Header.Group size="large" open={open} onOpenChange={setOpen}>
        {title}
        <Text.Text level="tiny" color={9}>
          {entries.length + hidden}
        </Text.Text>
      </Header.Group>
      {open && pickable && pickCount > 1 && (
        <Flex.Box
          x
          align="center"
          justify="end"
          gap="small"
          className={CSS.cls(CSS.BE("impact", "all"), scrollsClass)}
        >
          <Check
            label="Delete all too"
            picked={pickedCount === pickCount}
            indeterminate={pickedCount > 0 && pickedCount < pickCount}
            disabled={disabled}
            onChange={(v) => {
              onPickAll(
                checkable.map((e) => e.key),
                v,
              );
              if (hiddenPicks > 0) hiddenCheck.onChange(v);
            }}
          />
        </Flex.Box>
      )}
      {open && (
        <List.Frame<string, record.Keyed<string>>
          data={data}
          getItem={getItem}
          itemHeight={ITEM_HEIGHT}
          virtual
        >
          <List.Scroll
            displayItems={DISPLAY_ITEMS}
            className={CSS.BE("impact", "scroll")}
            {...(scrolls && {
              tabIndex: 0,
              role: "region",
              "aria-label": `${title}, ${entries.length + hidden} records`,
            })}
          >
            <List.Items<string>>
              {({ key, index, translate }) =>
                key === HIDDEN_KEY ? (
                  <HiddenEntry
                    key={key}
                    index={index}
                    translate={translate}
                    count={hidden}
                    fresh={hiddenFresh}
                    pick={
                      pickable
                        ? {
                            picked: hiddenCheck.picked,
                            mark: hiddenCheck.unpicked
                              ? hidden === 1
                                ? USES
                                : "Use the channel"
                              : undefined,
                            note: hiddenCheck.picked
                              ? hiddenStopsOf(hidden)
                              : undefined,
                            disabled,
                            onChange: hiddenCheck.onChange,
                          }
                        : undefined
                    }
                  />
                ) : (
                  <Entry
                    key={key}
                    resolved={byKey.get(key) as ResolvedEntry}
                    index={index}
                    translate={translate}
                    pick={picks[key] ?? "cancel"}
                    unpicked={unpicked.has(key)}
                    plural={plural}
                    disabled={disabled}
                    onPick={onPick}
                  />
                )
              }
            </List.Items>
          </List.Scroll>
        </List.Frame>
      )}
      {open && note != null && (
        <Text.Text level="small" color={9} className={CSS.BE("impact", "note")}>
          {note}
        </Text.Text>
      )}
    </section>
  );
};

interface EntriesProps extends Pick<
  GroupProps,
  "picks" | "unpicked" | "onPick" | "onPickAll" | "hiddenCheck" | "disabled"
> {
  view: View;
  plural: boolean;
}

const Entries = ({ view, plural, ...rest }: EntriesProps): ReactElement => {
  const many = view.plan.entries.length > MANY_ENTRIES;
  const groups = groupsOf(plural);
  const first = groups.find(
    ({ effect }) =>
      view.plan.hidden[effect] > 0 ||
      view.plan.entries.some((e) => e.effect === effect),
  );
  return (
    <Flex.Box y gap="small" className={CSS.BE("impact", "entries")}>
      {groups.map(({ effect, title, note }) => {
        const entries = view.plan.entries
          .filter((e) => e.effect === effect)
          .map((entry) => ({
            key: recordKey(entry),
            entry,
            resource: view.resources.get(recordKey(entry)),
            fresh: view.fresh.has(recordKey(entry)),
          }))
          .toSorted(ENTRY_ORDER);
        const hidden = view.plan.hidden[effect];
        if (entries.length === 0 && hidden === 0) return null;
        const initiallyOpen = !many || effect === first?.effect;
        return (
          <Group
            key={effect}
            title={title}
            note={note}
            entries={entries}
            pickable={effect === "restrict"}
            plural={plural}
            hidden={hidden}
            hiddenFresh={view.freshHidden.has(effect)}
            initiallyOpen={initiallyOpen}
            {...rest}
          />
        );
      })}
    </Flex.Box>
  );
};

/** Request is the input of a plan. */
interface Request {
  picks: Picks;
  /** hiddenPick is the pick for the hidden records that block the delete. */
  hiddenPick?: impact.Effect;
}

/** Settled is the request that a plan answered, with why the plan failed. */
interface Settled {
  request: Request;
  error: string | null;
}

/** Selection is what the user picked, and the plan request that the picks make. */
interface Selection {
  picks: Picks;
  /** hiddenPicked is true when the user checked the hidden records that block. */
  hiddenPicked: boolean;
  /** saved holds the picks that "Delete all too" replaced, for its uncheck. */
  saved: Picks;
  /**
   * request is the input of the plan to show. Only a pick, a retry, or a refused token
   * sets it, so a plan that drops picks plans nothing more.
   */
  request: Request;
}

type SelectionAction =
  /** pick sets the pick of each record of keys, and cancel clears it. */
  | { type: "pick"; keys: string[]; effect: impact.Effect }
  /**
   * pickAll picks delete on each record of keys and saves the pick that it replaces, or
   * restores the saved picks.
   */
  | { type: "pickAll"; keys: string[]; picked: boolean }
  | { type: "pickHidden"; picked: boolean }
  /** keep drops each pick whose record the plan does not list. */
  | { type: "keep"; plan: impact.Plan }
  /** request plans again with the current picks. */
  | { type: "request" };

const INITIAL_SELECTION: Selection = {
  picks: {},
  hiddenPicked: false,
  saved: {},
  request: { picks: {} },
};

const requestOf = (picks: Picks, hiddenPicked: boolean): Request => ({
  picks,
  hiddenPick: hiddenPicked ? "delete" : undefined,
});

const updateSelection = (s: Selection, action: SelectionAction): Selection => {
  switch (action.type) {
    case "pick": {
      const picks = { ...s.picks };
      const saved = { ...s.saved };
      for (const key of action.keys) {
        if (action.effect === "cancel") delete picks[key];
        else picks[key] = action.effect;
        delete saved[key];
      }
      return { ...s, picks, saved, request: requestOf(picks, s.hiddenPicked) };
    }
    case "pickAll": {
      const picks = { ...s.picks };
      const saved = { ...s.saved };
      for (const key of action.keys)
        if (action.picked) {
          const prior = picks[key];
          if (prior != null && prior !== "delete") saved[key] = prior;
          picks[key] = "delete";
        } else {
          const prior = saved[key];
          if (prior == null) delete picks[key];
          else picks[key] = prior;
          delete saved[key];
        }
      return { ...s, picks, saved, request: requestOf(picks, s.hiddenPicked) };
    }
    case "pickHidden":
      return {
        ...s,
        hiddenPicked: action.picked,
        request: requestOf(s.picks, action.picked),
      };
    case "keep": {
      const listed = new Set(action.plan.entries.map(recordKey));
      const kept = Object.entries(s.picks).filter(([key]) => listed.has(key));
      const keptSaved = Object.entries(s.saved).filter(([key]) => listed.has(key));
      // A plan with no hidden blocker drops the hidden pick, so the hidden pick goes
      // out only while a hidden record blocks.
      const hiddenPicked = s.hiddenPicked && action.plan.hidden.restrict > 0;
      if (
        kept.length === Object.keys(s.picks).length &&
        keptSaved.length === Object.keys(s.saved).length &&
        hiddenPicked === s.hiddenPicked
      )
        return s;
      return {
        ...s,
        picks: Object.fromEntries(kept),
        saved: Object.fromEntries(keptSaved),
        hiddenPicked,
      };
    }
    case "request":
      return { ...s, request: requestOf(s.picks, s.hiddenPicked) };
  }
};

const Dialog = ({
  channels,
  names,
  close,
}: Modals.ContentProps<DialogParams, void>): ReactElement => {
  const client = Synnax.use();
  const addStatus = Status.useAdder();
  const [change] = useState(() => impact.deleteChannels(channels));
  const [selection, dispatch] = useReducer(updateSelection, INITIAL_SELECTION);
  const { picks, hiddenPicked, request } = selection;
  // shownPlan is the plan that the user saw when the Core refused a stale token, which
  // the next plan marks its new entries against.
  const shownPlan = useRef<impact.Plan | null>(null);
  const [view, setView] = useState<View | null>(null);
  const [settled, setSettled] = useState<Settled | null>(null);
  // A plan runs until one answers the current request, which each pick, retry, and
  // refused token replaces.
  const answered = settled != null && settled.request === request;
  const planning = !answered;
  const planError = answered ? settled.error : null;
  const [changed, setChanged] = useState(false);
  const [unpicked, setUnpicked] = useState<Set<string>>(() => new Set());
  const [applying, setApplying] = useState(false);
  const [footer, setFooter] = useState<FooterStatus | null>(null);
  const [hiddenUnpicked, setHiddenUnpicked] = useState(false);
  const frameRef = useRef<HTMLDivElement>(null);
  const focused = useRef(false);
  const titleID = useId();
  // The checks lock while an apply runs, which takes the focus from a focused check. It
  // goes back once the apply ends.
  const refocus = useRef<HTMLElement | null>(null);
  useLayoutEffect(() => {
    if (applying) return;
    refocus.current?.focus();
    refocus.current = null;
  }, [applying]);
  Modals.useBusy(applying);
  const listing = useSpinner(view == null && planError == null);
  // The dialog stays unseen until its first plan arrives or the spinner shows, so a
  // plan inside the spinner delay opens the dialog at its final size. Lyra places a
  // modal by its size, so it shows two frames later, once that place settles. Once
  // shown, it stays shown, also while a retry plans again.
  const ready = view != null || planError != null || listing;
  const [painted, setPainted] = useState(false);
  useEffect(() => {
    if (!ready || painted) return;
    let second = 0;
    const first = requestAnimationFrame(() => {
      second = requestAnimationFrame(() => setPainted(true));
    });
    return () => {
      cancelAnimationFrame(first);
      cancelAnimationFrame(second);
    };
  }, [ready, painted]);
  const updating = useSpinner(planning && view != null);
  const plural = names.length > 1;

  useAsyncEffect(
    async (signal) => {
      if (client == null) return;
      let next: View | null = null;
      let failure: unknown = null;
      const shown = shownPlan.current;
      try {
        const planned = await client.impact.plan(change, {
          picks: picksOf(request.picks),
          hidden: request.hiddenPick,
        });
        next = await createView(client, planned, shown);
      } catch (e) {
        failure = e;
      }
      if (signal.aborted) return;
      if (next == null) {
        setSettled({ request, error: reasonOf(failure, "plan") });
        return;
      }
      shownPlan.current = null;
      const planned = next;
      setSettled({ request, error: null });
      dispatch({ type: "keep", plan: planned.plan });
      setView((prev) => {
        if (prev == null || shown != null) return planned;
        return { ...planned, fresh: prev.fresh, freshHidden: prev.freshHidden };
      });
    },
    [client, change, request],
  );

  // The retry button unmounts, so focus moves to the modal's native dialog instead of
  // the page.
  const handleRetry = () => {
    frameRef.current?.closest("dialog")?.focus();
    dispatch({ type: "request" });
  };

  // A pick clears the marks that a blocked delete left on its records.
  const clearMarks = (keys: string[]) => {
    setUnpicked((prev) => {
      const next = new Set(prev);
      for (const key of keys) next.delete(key);
      return next;
    });
    setFooter(null);
  };

  const handlePick = (keys: string[], effect: impact.Effect) => {
    clearMarks(keys);
    dispatch({ type: "pick", keys, effect });
  };

  const handlePickAll = (keys: string[], picked: boolean) => {
    clearMarks(keys);
    dispatch({ type: "pickAll", keys, picked });
  };

  const handleHidden = (picked: boolean) => {
    setHiddenUnpicked(false);
    setFooter(null);
    dispatch({ type: "pickHidden", picked });
  };

  const handleDelete = async () => {
    if (client == null || view == null) return;
    // Each pick but cancel clears its entry as a blocker, and cancel leaves no pick.
    const blockers = view.plan.entries.filter(
      (e) => e.effect === "restrict" && picks[recordKey(e)] == null,
    );
    const hiddenBlockers = hiddenPicked ? 0 : view.plan.hidden.restrict;
    const blocking = blockers.length + hiddenBlockers;
    if (blocking > 0) {
      const kinds: Record<PickKind, number> = {
        choice: 0,
        check: hiddenBlockers,
        stuck: 0,
      };
      for (const e of blockers) kinds[kindOf(e)]++;
      setUnpicked(new Set(blockers.map(recordKey)));
      setHiddenUnpicked(hiddenBlockers > 0);
      setFooter({
        variant: "error",
        message: blockedOf(blocking),
        description: blockedNextOf(kinds, plural),
      });
      return;
    }
    refocus.current =
      document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setApplying(true);
    setFooter(null);
    let applied: impact.Plan | null = null;
    let failure: unknown = null;
    try {
      applied = await client.impact.apply(change, {
        token: view.plan.token,
        picks: picksOf(picks),
        hidden: requestOf(picks, hiddenPicked).hiddenPick,
      });
    } catch (e) {
      failure = e;
    }
    setApplying(false);
    if (applied != null) {
      for (const e of view.plan.entries)
        if (picks[recordKey(e)] === "drop")
          addStatus({
            variant: "success",
            name: nameOf({ entry: e, resource: view.resources.get(recordKey(e)) }),
            message: plural
              ? "Removed channels from task"
              : "Removed channel from task",
            description: "Start the task to use the change.",
          });
      close();
      return;
    }
    // Every listed blocker is picked by now, so a refused apply that carries the hidden
    // pick comes from a hidden blocker with no delete. The Core's text names its key.
    if (
      hiddenPicked &&
      view.plan.hidden.restrict > 0 &&
      ValidationError.matches(failure)
    ) {
      setFooter({
        variant: "error",
        message: deniedOf(names),
        description: hiddenBlocksOf(plural),
      });
      return;
    }
    if (!(failure instanceof PlanChangedError)) {
      setFooter({
        variant: "error",
        message: AccessDeniedError.matches(failure)
          ? deniedOf(names)
          : unanswered(failure)
            ? "No answer from the Core"
            : failureOf(names),
        description: reasonOf(failure, "apply"),
      });
      return;
    }
    // The Core refused a stale token. The plan effect loads the current plan once, with
    // its own failure text and Try again, and marks what is new against this plan.
    shownPlan.current = view.plan;
    setChanged(true);
    dispatch({ type: "keep", plan: impact.planOf(failure) });
    dispatch({ type: "request" });
  };

  // A held spinner hides a failure until it ends, so the two never show together. A
  // failure shows where its spinner showed: the first plan's in the body, in place of
  // the list, and a later plan's in the footer, under the list it would update.
  const failure = listing || updating ? null : planError;
  const listFailed = failure != null && view == null;
  const shown = listing || listFailed ? null : view;
  const plan = shown?.plan;
  const status = updating ? UPDATING : footer;
  // Once the first records show, focus goes to the first pick control. With none it
  // stays on the dialog, so Enter never deletes.
  useEffect(() => {
    if (focused.current || !painted || shown == null) return;
    focused.current = true;
    frameRef.current?.querySelector<HTMLElement>(PICK_CONTROLS)?.focus();
  }, [painted, shown]);
  const empty =
    plan != null &&
    plan.entries.length === 0 &&
    plan.kept === 0 &&
    Object.values(plan.hidden).every((count) => count === 0);

  return (
    <Modal.Frame
      ref={frameRef}
      className={CSS.cls(CSS.B("impact"), !painted && CSS.BM("impact", "unpainted"))}
      aria-labelledby={titleID}
    >
      <Modal.Header icon={<Icon.Channel />} closeDisabled={applying}>
        Channel.Delete
      </Modal.Header>
      <Modal.Body gap="medium" className={CSS.BE("impact", "body")}>
        {changed && (
          <Note.Note variant="warning" role="alert">
            <Text.Text level="small">
              These records changed. Check them again.
            </Text.Text>
          </Note.Note>
        )}
        <Text.Text level="h3" weight={450} id={titleID}>
          {messageOf(names)}
        </Text.Text>
        <Text.Text weight={450}>{descriptionOf(names, empty)}</Text.Text>
        {listing && (
          <Status.Summary
            variant="loading"
            message="Listing the records that this delete touches"
          />
        )}
        {listFailed && (
          <Flex.Box
            y
            align="start"
            gap="medium"
            role="alert"
            className={CSS.BE("impact", "failure")}
          >
            <Status.Summary
              variant="error"
              message="Failed to list the records that this delete touches"
              description={failure}
              center={false}
            />
            <Button.Button variant="outlined" onClick={handleRetry}>
              <Icon.Refresh />
              Try again
            </Button.Button>
          </Flex.Box>
        )}
        {shown != null && !empty && (
          <Entries
            view={shown}
            plural={plural}
            picks={picks}
            unpicked={unpicked}
            onPick={handlePick}
            onPickAll={handlePickAll}
            hiddenCheck={{
              picked: hiddenPicked,
              unpicked: hiddenUnpicked,
              onChange: handleHidden,
            }}
            disabled={applying}
          />
        )}
        {plan != null && plan.kept > 0 && (
          <Text.Text level="small" color={9}>
            {keptOf(plan.kept, plural)}
          </Text.Text>
        )}
      </Modal.Body>
      <Modal.Footer>
        {/* A live region stays mounted, so a screen reader reads each status. */}
        <Nav.Bar.Start role="status" className={CSS.BE("impact", "status")}>
          {failure != null && !listFailed ? (
            <Status.Summary variant="error" description={failure} center={false}>
              Failed to update the records
              <Button.Button
                variant="text"
                size="tiny"
                className={CSS.BE("impact", "retry")}
                onClick={handleRetry}
              >
                Try again
              </Button.Button>
            </Status.Summary>
          ) : (
            status != null && (
              <Status.Summary
                variant={status.variant}
                message={status.message}
                description={status.description}
                center={false}
              />
            )
          )}
        </Nav.Bar.Start>
        <Nav.Bar.End x align="center">
          <Button.Button
            variant="outlined"
            triggerIndicator={PTriggers.ESCAPE}
            disabled={applying}
            onClick={() => close()}
          >
            Cancel
          </Button.Button>
          <Button.Button
            variant="filled"
            status={applying ? "loading" : "error"}
            disabled={shown == null || failure != null || planning || updating}
            trigger={Triggers.SAVE}
            triggerIndicator
            onClick={() => void handleDelete()}
          >
            Delete
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

/**
 * Opens a dialog that plans the delete of channels, shows every record that it touches,
 * takes the user's picks, and applies it.
 */
export const useDialog = Modals.create<DialogParams>(Dialog);
