// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/replication/Replication.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { Size, TimeSpan } from "@synnaxlabs/x";
import pluralize from "pluralize";
import { type PropsWithChildren, type ReactElement, useState } from "react";

import {
  type CoreState,
  type Item,
  preview,
  useCores,
} from "@/feature/replication/cores";
import {
  change,
  DEFAULT_DESTINATION,
  describe,
  type Detail,
  EVERY_SAMPLE,
  nameDetail,
  nameExcept,
  nameList,
  nameTarget,
  pairOf,
  type Policy,
  read,
  type Right,
  save,
  useStore,
} from "@/feature/replication/store";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { SavedData } from "@/platform/saved-data";

const B = "replication";
const WHOLE = "whole";

const DETAILS: Detail[] = [
  EVERY_SAMPLE,
  ...[10, 100, 1000].map((every): Detail => ({ every, aggregation: "average" })),
  { every: 10, aggregation: "decimate" },
];
const keyOf = ({ every, aggregation }: Detail): string => `${every} ${aggregation}`;
/** "Today" and "Yesterday" start a line elsewhere, and a month keeps its capital. */
const inSentence = (day: string): string =>
  /^(Today|Yesterday)\b/.test(day) ? day[0].toLowerCase() + day.slice(1) : day;
const capital = (text: string): string => text[0].toUpperCase() + text.slice(1);

const ICONS: Record<Item["kind"], ReactElement> = {
  project: <Icon.Project />,
  folder: <Icon.Group />,
  channel: <Icon.Channel />,
};

export interface PolicyParams {
  /** The Core that a person looks at. */
  seenAt: string;
  /** The policy to change. Absent for a new one. */
  policy?: Policy;
  /** The Cores that a new policy starts with. */
  from?: string[];
  to?: string;
}

/** The items that at least one of the Cores has, one for each path. */
const itemsOf = (cores: CoreState[]): Item[] => [
  ...new Map(
    cores.flatMap((c) => c.content?.items ?? []).map((i) => [i.path, i]),
  ).values(),
];

/** Reads as words in both forms: names while there are few, then a count. */
const summarize = (names: string[], one: string, none: string): string => {
  if (names.length === 0) return none;
  return names.length <= 2 ? nameList(names) : pluralize(one, names.length, true);
};

type Form = Pick<Policy, "target" | "except" | "detail"> & {
  from: string[];
  to: string;
};

interface FieldsProps {
  form: Form;
  onChange: (next: Partial<Form>) => void;
  cores: CoreState[];
  /** The one Core that sends, or absent when a person picks them. */
  fixed: boolean;
}

const FromField = ({ form, onChange, cores }: FieldsProps): ReactElement => {
  const others = cores.filter(({ name }) => name !== form.to).map(({ name }) => name);
  const isAll = others.every((name) => form.from.includes(name));
  return (
    <Select.Simple<string>
      multiple
      resourceName="Core"
      value={form.from}
      onChange={(from: string[]) => onChange({ from })}
      variant="floating"
      triggerProps={{
        "aria-label": "From",
        className: CSS.BE(B, "words"),
        hideTags: true,
        placeholder: summarize(form.from, "Core", "Pick Cores"),
      }}
      footer={
        isAll || others.length < 2 ? undefined : (
          <Button.Button
            variant="text"
            full="x"
            onClick={() => onChange({ from: others })}
          >
            All {others.length} linked Cores
          </Button.Button>
        )
      }
    >
      {others.map((name) => (
        <Select.Item key={name} itemKey={name}>
          <Icon.Core />
          {name}
        </Select.Item>
      ))}
    </Select.Simple>
  );
};

const PathItem = ({ item: { path, kind } }: { item: Item }): ReactElement => (
  <Select.Item itemKey={path}>
    {ICONS[kind]}
    {path.split("/").at(-1)}
    {path.includes("/") && (
      <Text.Text level="small" color={9} overflow="fade">
        {path.split("/").slice(0, -1).join(" / ")}
      </Text.Text>
    )}
  </Select.Item>
);

const TargetField = ({ form, onChange, cores, fixed }: FieldsProps): ReactElement => (
  <Select.Simple<string>
    resourceName="item"
    searchName="projects, folders, and channels"
    allowNone={false}
    value={form.target ?? WHOLE}
    onChange={(t: string) => onChange({ target: t === WHOLE ? null : t, except: [] })}
    variant="floating"
    triggerProps={{ "aria-label": "What to copy" }}
    disabled={fixed && form.from.length === 0}
  >
    <Select.Item itemKey={WHOLE}>
      <Icon.Core />
      Whole Core
    </Select.Item>
    {itemsOf(cores.filter(({ name }) => form.from.includes(name))).map((item) => (
      <PathItem key={item.path} item={item} />
    ))}
  </Select.Simple>
);

const DetailField = ({ form, onChange }: FieldsProps): ReactElement => (
  <Select.Simple<string>
    resourceName="detail"
    searchHidden
    allowNone={false}
    value={keyOf(form.detail)}
    onChange={(key: string) =>
      onChange({ detail: DETAILS.find((d) => keyOf(d) === key) ?? EVERY_SAMPLE })
    }
    variant="floating"
    triggerProps={{ "aria-label": "Detail" }}
  >
    {DETAILS.map((d) => (
      <Select.Item key={keyOf(d)} itemKey={keyOf(d)}>
        {capital(nameDetail(d))}
      </Select.Item>
    ))}
  </Select.Simple>
);

const ExceptField = ({ form, onChange, cores }: FieldsProps): ReactElement => (
  <Select.Simple<string>
    multiple
    resourceName="exception"
    searchName="projects, folders, and channels"
    value={form.except}
    onChange={(except: string[]) => onChange({ except })}
    variant="floating"
    triggerProps={{
      "aria-label": "Except",
      className: CSS.BE(B, "words"),
      hideTags: true,
      placeholder: summarize(form.except.map(nameTarget), "exception", "Nothing"),
    }}
  >
    {itemsOf(cores.filter(({ name }) => form.from.includes(name)))
      .filter(({ path }) => form.target == null || path.startsWith(`${form.target}/`))
      .map((item) => (
        <PathItem key={item.path} item={item} />
      ))}
  </Select.Simple>
);

const Labeled = ({
  label,
  children,
}: PropsWithChildren<{ label: string }>): ReactElement => (
  <Flex.Box y gap="small">
    <Text.Text color={10}>{label}</Text.Text>
    {children}
  </Flex.Box>
);

/** Direction 1: the form of the retention dialog, with labels. */
const LabelsForm = (props: FieldsProps): ReactElement => (
  <Flex.Box y className={CSS.BE(B, "form")}>
    {!props.fixed && (
      <Labeled label="From">
        <FromField {...props} />
      </Labeled>
    )}
    <Labeled label="Copy">
      <TargetField {...props} />
    </Labeled>
    <Labeled label="Detail">
      <DetailField {...props} />
    </Labeled>
    <Labeled label="Except">
      <ExceptField {...props} />
    </Labeled>
  </Flex.Box>
);

/** Direction 2: the sentence holds the fields. */
const SentenceForm = (props: FieldsProps): ReactElement => {
  const { form, fixed } = props;
  return (
    <div className={CSS.BE(B, "sentence")}>
      <Text.Text level="h4">Copy</Text.Text>
      <TargetField {...props} />
      <Text.Text level="h4">from{fixed && ` ${form.from[0]}`}</Text.Text>
      {!fixed && <FromField {...props} />}
      <Text.Text level="h4">to {form.to} as</Text.Text>
      <DetailField {...props} />
      <Text.Text level="h4">except</Text.Text>
      <ExceptField {...props} />
    </div>
  );
};

interface LineProps {
  name: string;
  form: Form;
  core?: CoreState;
  draftID: string;
}

/** The path is on the Core, or says what is missing there. */
const missingOf = ({ core, form }: Pick<LineProps, "core" | "form">): string[] => {
  const has = new Set(core?.content?.items.map(({ path }) => path));
  return [form.target, ...form.except].filter(
    (path): path is string => path != null && !has.has(path),
  );
};

/** Whether a Core gets the policy, has it already, or cannot get it. */
type Outcome = "gets" | "same" | "cannot";

const oldOf = (name: string, form: Form, policies: Policy[]): Policy | undefined =>
  policies.find((p) => p.from === name && p.to === form.to && p.target === form.target);

const isSame = (old: Policy, form: Form): boolean =>
  keyOf(old.detail) === keyOf(form.detail) && old.except.join() === form.except.join();

const outcomeOf = (
  name: string,
  form: Form,
  { policies, rights }: Pick<ReturnType<typeof read>, "policies" | "rights">,
  core?: CoreState,
): Outcome => {
  if (core?.content == null) return "cannot";
  if (form.target != null && missingOf({ core, form }).includes(form.target))
    return "cannot";
  if ((rights[name] ?? "write") !== "write") return "cannot";
  const old = oldOf(name, form, policies);
  return old != null && isSame(old, form) ? "same" : "gets";
};

const ORDER: Outcome[] = ["gets", "same", "cannot"];

interface RightProps {
  name: string;
  to: string;
  right: Right;
}

const MissingRight = ({ name, to, right }: RightProps): ReactElement => (
  <Flex.Box y gap="small" className={CSS.BE(B, "right")}>
    <Text.Text level="small" status="warning">
      {right === "view"
        ? `${name} may only view ${to}. To send data, it needs the role Engineer here. People at ${name} can then also edit ${to}, as far as their own role allows.`
        : `${name} cannot reach ${to}. Open the settings of its link and choose "Let ${name} reach this Core".`}
    </Text.Text>
    {right === "view" && (
      <Button.Button
        variant="outlined"
        size="small"
        onClick={() => change({ rights: { ...read().rights, [name]: "write" } })}
      >
        Give {name} the Engineer role
      </Button.Button>
    )}
  </Flex.Box>
);

/** What the policy does on one Core that sends. */
const CoreLine = ({ name, form, core, draftID }: LineProps): ReactElement => {
  const { policies, rights, destinations } = useStore();
  const now = useNow((n) => n.add(TimeSpan.MINUTE));
  const right = rights[name] ?? "write";
  let body: ReactElement;
  if (core?.content == null)
    body = (
      <Text.Text color={9}>
        {core?.away?.message ?? "Reading"}. It gets no policy. Nothing is saved for
        later.
      </Text.Text>
    );
  else {
    const missing = missingOf({ core, form });
    if (form.target != null && missing.includes(form.target))
      body = (
        <Text.Text color={9}>
          Has no &quot;{nameTarget(form.target)}&quot;. It gets no policy.
        </Text.Text>
      );
    else {
      const mine = policies.filter((p) => p.from === name && p.to === form.to);
      const old = oldOf(name, form, policies);
      const { channels, added, size, oldest, nearer } = preview(core.content, mine, {
        ...form,
        id: draftID,
        from: name,
      });
      const { start } = destinations[pairOf(name, form.to)] ?? DEFAULT_DESTINATION;
      body = (
        <Flex.Box y gap="small">
          <Text.Text color={11}>
            {pluralize("channel", channels, true)}
            {added > 0 && added < channels && `, ${added} of them new`}
          </Text.Text>
          {nearer.map(({ id, target, detail, except }) => (
            <Text.Text key={id} level="small" color={10}>
              {nameTarget(target)} keeps its own policy: {nameDetail(detail)}{" "}
              {nameExcept(except)}
            </Text.Text>
          ))}
          {added > 0 && size > 0 && start === "all" && (
            <Text.Text level="small" color={9}>
              Also sends about {new Size(Math.round(size)).toString("semantic")} of
              saved data
              {oldest != null &&
                `, back to ${inSentence(Telem.Text.describeDay(oldest, now))}`}
            </Text.Text>
          )}
          {old != null && !isSame(old, form) && (
            <Text.Text level="small" status="warning">
              Changes its policy: {nameDetail(old.detail)} {nameExcept(old.except)}{" "}
              becomes {nameDetail(form.detail)} {nameExcept(form.except)}
            </Text.Text>
          )}
          {old != null && isSame(old, form) && (
            <Text.Text level="small" color={9}>
              Has this policy already
            </Text.Text>
          )}
          {missing.map((path) => (
            <Text.Text key={path} level="small" status="warning">
              Has no &quot;{nameTarget(path)}&quot;, so that exception keeps nothing out
              there
            </Text.Text>
          ))}
          {right !== "write" && <MissingRight name={name} to={form.to} right={right} />}
        </Flex.Box>
      );
    }
  }
  return (
    <Flex.Box x align="start" className={CSS.BE(B, "core")}>
      <Text.Text weight={500} className={CSS.BE(B, "core-name")}>
        {name}
      </Text.Text>
      {body}
    </Flex.Box>
  );
};

/** Why no Core gets the policy, for the button that is off. */
const reasonOf = (outcomes: Outcome[], isNew: boolean): string => {
  if (outcomes.length === 0) return "Pick a Core first";
  if (!outcomes.includes("same")) return "No picked Core can get this policy now";
  if (!isNew) return "Nothing changed";
  return outcomes.includes("cannot")
    ? "Each Core that can get this policy has it already"
    : "Each Core has this policy already";
};

const Content = ({
  close,
  seenAt,
  policy,
  from = [],
  to = seenAt,
}: Modals.ContentProps<PolicyParams, void>): ReactElement => {
  const { data: cores } = useCores();
  const { form: direction, policies, rights } = useStore();
  const add = Status.useAdder();
  const [draft, setDraft] = useState<Form>({
    from: policy == null ? from : [policy.from],
    to: policy?.to ?? to,
    target: policy?.target ?? null,
    except: policy?.except ?? [],
    detail: policy?.detail ?? EVERY_SAMPLE,
  });
  // The Cores that got the policy since this dialog is open.
  const [done, setDone] = useState<string[]>([]);
  const isOut = draft.to !== seenAt;
  const fixed = policy != null || isOut;
  const all = cores ?? [];
  const coreOf = (name: string) => all.find((c) => c.name === name);
  const props: FieldsProps = {
    form: draft,
    onChange: (next) => {
      setDone([]);
      setDraft((prev) => ({ ...prev, ...next }));
    },
    cores: all,
    fixed,
  };
  const state = { policies, rights };
  const outcomes = draft.from.map((n) => outcomeOf(n, draft, state, coreOf(n)));
  const of = (outcome: Outcome): string[] =>
    draft.from.filter((_, i) => outcomes[i] === outcome);
  const gets = of("gets");
  const cannot = of("cannot");
  const sorted = ORDER.flatMap(of);
  const handleSave = (): void => {
    const { from: _, ...rest } = draft;
    if (policy != null && policy.target !== draft.target)
      change({ policies: read().policies.filter((p) => p.id !== policy.id) });
    gets.forEach((name) => save({ ...rest, from: name }));
    if (cannot.length > 0) {
      setDone((prev) => [...prev, ...gets]);
      return;
    }
    add({ variant: "success", message: "Saved replication policy" });
    close();
  };
  const Fields = direction === "labels" ? LabelsForm : SentenceForm;
  const outcome = (
    <Flex.Box y empty className={CSS.BE(B, "cores")}>
      {draft.from.length === 0 && (
        <SavedData.Blank>Pick the Cores that send their data here</SavedData.Blank>
      )}
      {cores != null &&
        sorted.map((name) => (
          <CoreLine
            key={name}
            name={name}
            form={draft}
            core={coreOf(name)}
            draftID={policy?.id ?? "draft"}
          />
        ))}
    </Flex.Box>
  );
  const title =
    draft.from.length === 1 || isOut
      ? `${draft.from[0]} to ${draft.to}`
      : `Several Cores to ${draft.to}`;
  return (
    <Modal.Frame className={CSS.cls(CSS.B(B), CSS.BM(B, direction))}>
      <Modal.Header icon={<Icon.Sync />}>{[title, "Replication policy"]}</Modal.Header>
      <Modals.Cards className={CSS.BE(B, "cards")}>
        <div className={CSS.BE(B, "side")}>
          <Fields {...props} />
        </div>
        {outcome}
      </Modals.Cards>
      <Modal.Footer>
        <Flex.Box y gap="tiny" className={CSS.BE(B, "foot")}>
          {done.length > 0 && gets.length === 0 ? (
            <Text.Text status={cannot.length > 0 ? "warning" : "success"}>
              Saved for {nameList(done)}.
              {cannot.length > 0 &&
                ` ${nameList(cannot)} ${cannot.length === 1 ? "gets" : "get"} no policy.`}
            </Text.Text>
          ) : (
            direction === "labels" &&
            gets.length > 0 && (
              <Text.Text color={11}>{describe(draft, gets, draft.to)}</Text.Text>
            )
          )}
          <Text.Text level="small" color={9}>
            New channels follow by themselves. The ranges go too.
          </Text.Text>
        </Flex.Box>
        <Nav.Bar.End x gap="medium">
          <Button.Button variant="outlined" onClick={() => close()}>
            {done.length > 0 ? "Close" : "Cancel"}
          </Button.Button>
          <Button.Button
            variant="filled"
            disabled={gets.length === 0}
            tooltip={
              gets.length > 0 || cores == null
                ? undefined
                : reasonOf(outcomes, policy == null)
            }
            onClick={handleSave}
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
          >
            {policy != null
              ? "Save"
              : gets.length > 1
                ? `Create ${gets.length} policies`
                : "Create policy"}
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

/** Opens a replication policy, or a new one. */
export const usePolicyModal = Modals.create<PolicyParams>(Content);
