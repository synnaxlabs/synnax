// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/cluster/replication/PolicyDialog.css";

import type { channel, replication } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { compare, errors, Size, strings, TimeSpan } from "@synnaxlabs/x";
import { type MouseEvent, type ReactElement, useEffect, useRef, useState } from "react";

import {
  type Choice,
  marksOf,
  NOTHING,
  tick,
  widen,
} from "@/feature/cluster/replication/choice";
import { clashesOf } from "@/feature/cluster/replication/clash";
import {
  CoresProvider,
  type OpenCore,
  useCores,
} from "@/feature/cluster/replication/Cores";
import { DetailFields } from "@/feature/cluster/replication/Detail";
import {
  awayText,
  choicesOf,
  copiesSomething,
  createDraft,
  type Draft,
  draftOf,
  EVERYTHING,
  goneFrom,
  isNothing,
  laterText,
  refusalText,
  sendersOf,
  storedOf,
  storeRefusalText,
  without,
} from "@/feature/cluster/replication/draft";
import {
  newDataText,
  savedDataText,
  stoppedText,
  sumEffects,
} from "@/feature/cluster/replication/effect";
import {
  check,
  type Contents,
  type Pair,
  pickedFor,
  type Picks,
  pickText,
  type Question,
  type Request,
  retrieveContents,
  savePicks,
  savePolicy,
} from "@/feature/cluster/replication/exchange";
import { countText, EVERY_CORE } from "@/feature/cluster/replication/lines";
import {
  createChoices,
  type Item,
  mergeTrees,
} from "@/feature/cluster/replication/tree";
import { type Outcome, useOutcomes } from "@/feature/cluster/replication/useOutcomes";
import { Channel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { SavedData } from "@/platform/saved-data";

const B = "cluster-policy-dialog";

/** The option that stands for every Core. No cluster has this key. */
const EVERY = "every";

/** How long the channels wait for a Core that does not answer. */
const LIMIT = TimeSpan.seconds(4);

/** The number of Cores from which on a person needs a search. */
const MANY = 9;

const nothingToRetry = (): void => {};

/** A Core that can send, as the Cores that get the copies know it. */
interface Sender {
  cluster: string;
  name: string;
  /** Present when this Core has a link to it. */
  core?: OpenCore;
}

const byName = compare.by<{ name: string }, string>(
  ({ name }) => name,
  compare.natural,
);

/** @returns every Core that one of the given Cores has a link to. */
const availableFor = (
  to: readonly OpenCore[],
  cores: readonly OpenCore[],
): Sender[] => {
  const byKey = new Map(cores.map((core) => [core.cluster, core]));
  const senders = new Map<string, Sender>();
  to.forEach(({ cluster: own, reading }) =>
    reading?.links.forEach(({ name, status }) => {
      const cluster = status?.details.cluster;
      if (cluster == null || cluster === own) return;
      const core = byKey.get(cluster);
      senders.set(cluster, { cluster, name: core?.name ?? name, core });
    }),
  );
  return [...senders.values()].sort(byName);
};

/** @returns whether a Core has a link to the Core with the given cluster key. */
const isLinkedTo = ({ reading }: OpenCore, cluster: string): boolean =>
  reading?.links.some(({ status }) => status?.details.cluster === cluster) === true;

const reasonOf = ({ core }: Sender): string => {
  if (core == null) return "Not linked to this Core";
  return core.reason ?? "Connecting";
};

interface FromProps {
  senders: readonly Sender[];
  isEvery: boolean;
  value: readonly string[];
  onChange: (next: Pick<Draft, "isEvery" | "from">) => void;
}

const From = ({ senders, isEvery, value, onChange }: FromProps): ReactElement => {
  const handleChange = (next: string[]): void => {
    const isNowEvery = next.includes(EVERY) && !isEvery;
    onChange({
      isEvery: isNowEvery,
      from: isNowEvery ? [] : next.filter((key) => key !== EVERY),
    });
  };
  return (
    <Input.Item label="From" padHelpText={false} className={CSS.BE(B, "from")}>
      <Select.Simple<string>
        multiple
        resourceName="Core"
        searchHidden={senders.length < MANY}
        value={isEvery ? [EVERY] : [...value]}
        onChange={handleChange}
        variant="floating"
        triggerProps={{ "aria-label": "From" }}
      >
        <Select.Item itemKey={EVERY}>{EVERY_CORE}</Select.Item>
        {senders.map(({ cluster, name }) => (
          <Select.Item key={cluster} itemKey={cluster}>
            {name}
          </Select.Item>
        ))}
      </Select.Simple>
    </Input.Item>
  );
};

interface ToProps {
  cores: readonly OpenCore[];
  value: readonly string[];
  /** Absent for a policy that is saved, as it stays on its Core. */
  onChange?: (next: string[]) => void;
}

const To = ({ cores, value, onChange }: ToProps): ReactElement => (
  <Input.Item label="To" padHelpText={false} className={CSS.BE(B, "to")}>
    {onChange == null ? (
      <Text.Text overflow="fade" className={CSS.BE(B, "fixed")}>
        {cores.find(({ cluster }) => cluster === value[0])?.name}
      </Text.Text>
    ) : (
      <Select.Simple<string>
        multiple
        resourceName="Core"
        searchHidden={cores.length < MANY}
        allowNone={false}
        value={[...value]}
        onChange={onChange}
        variant="floating"
        triggerProps={{ "aria-label": "To" }}
      >
        {cores.map(({ key, cluster, name }) => (
          <Select.Item key={key} itemKey={cluster ?? ""}>
            {name}
          </Select.Item>
        ))}
      </Select.Simple>
    )}
  </Input.Item>
);

interface ContentsReaderProps {
  core: OpenCore;
  onRead: (cluster: string, contents: Contents | Error) => void;
}

/** Reads once what a Core can send. */
const ContentsReader = ({ core, onRead }: ContentsReaderProps): null => {
  const { client, cluster } = core;
  useEffect(() => {
    if (client == null || cluster == null) return;
    let isStopped = false;
    retrieveContents(client, cluster)
      .catch((e: unknown) => errors.fromUnknown(e))
      .then((contents) => {
        if (!isStopped) onRead(cluster, contents);
      })
      .catch(console.error);
    return () => {
      isStopped = true;
    };
  }, [client, cluster]);
  return null;
};

interface HeadingProps {
  children: string;
  isNumber?: boolean;
}

const Heading = ({ children, isNumber = false }: HeadingProps): ReactElement => (
  <Text.Text
    level="small"
    color={9}
    overflow="fade"
    className={isNumber ? CSS.BE(B, "number") : undefined}
  >
    {children}
  </Text.Text>
);

interface AmountProps {
  children: string;
}

const Amount = ({ children }: AmountProps): ReactElement => (
  <Text.Text className={CSS.BE(B, "number")}>{children}</Text.Text>
);

interface ReasonProps {
  children: string;
  isError?: boolean;
}

const Reason = ({ children, isError = false }: ReasonProps): ReactElement => (
  <Text.Text
    color={9}
    status={isError ? "error" : undefined}
    className={CSS.BE(B, "reason")}
  >
    {children}
  </Text.Text>
);

/** One Core in the table of what goes to another one. */
interface Entry {
  sender: Sender;
  /** Absent for a Core that cannot send now. */
  pair?: Pair;
  /** Why it cannot send now. */
  reason?: string;
  /** Why the Core that gets the copies would refuse the policy for this one. */
  clash?: string;
  /** What it holds, to name what it refuses. */
  tree?: readonly Item[];
}

interface EntryLineProps {
  entry: Entry;
  outcome?: Outcome;
}

const EntryLine = ({
  entry: { sender, pair, reason, clash, tree = [] },
  outcome,
}: EntryLineProps): ReactElement => {
  const { effect, error } = outcome ?? {};
  if (clash != null)
    return (
      <>
        <Text.Text overflow="fade">{sender.name}</Text.Text>
        <Reason isError>{clash}</Reason>
      </>
    );
  return (
    <>
      <Text.Text overflow="fade">{sender.name}</Text.Text>
      {reason != null && <Reason>{reason}</Reason>}
      {pair != null && error != null && (
        <Reason isError>{refusalText(error, pair.choice, tree)}</Reason>
      )}
      {pair != null && effect != null && effect.channels === 0 && (
        <Reason>None of these channels</Reason>
      )}
      {pair != null && effect != null && effect.channels > 0 && (
        <>
          <Amount>{effect.channels.toLocaleString()}</Amount>
          <Amount>{newDataText(effect)}</Amount>
          <Amount>{savedDataText(effect)}</Amount>
        </>
      )}
      {pair != null && outcome == null && <Reason>Counting</Reason>}
    </>
  );
};

interface OutcomeTableProps {
  to: OpenCore;
  entries: readonly Entry[];
  outcomes: ReadonlyMap<string, Outcome>;
}

/** What goes to one Core from each of the others. */
const OutcomeTable = ({ to, entries, outcomes }: OutcomeTableProps): ReactElement => {
  const effects = entries.flatMap(({ pair, clash }) => {
    const effect = pair && outcomes.get(pair.key)?.effect;
    return clash != null || effect == null || effect.channels === 0 ? [] : [effect];
  });
  const total = sumEffects(effects);
  return (
    <div className={CSS.BE(B, "table")} role="group" aria-label={`To ${to.name}`}>
      <Heading>{`To ${to.name}`}</Heading>
      <Heading isNumber>Channels</Heading>
      <Heading isNumber>New data</Heading>
      <Heading isNumber>Saved data</Heading>
      {entries.map((entry) => (
        <EntryLine
          key={entry.sender.cluster}
          entry={entry}
          outcome={entry.pair && outcomes.get(entry.pair.key)}
        />
      ))}
      {effects.length > 1 && (
        <>
          <Text.Text weight={500}>Total</Text.Text>
          <Amount>{total.channels.toLocaleString()}</Amount>
          <Amount>{newDataText(total)}</Amount>
          <Amount>{savedDataText(total)}</Amount>
        </>
      )}
    </div>
  );
};

interface QuestionFieldProps {
  question: Question;
  value?: string;
  onChange: (key: string, project: string) => void;
}

const QuestionField = ({
  question,
  value,
  onChange,
}: QuestionFieldProps): ReactElement => {
  const { key, text, reason, options } = question;
  const note = pickText(question, value);
  return (
    <Flex.Box y gap="small">
      <Text.Text>{text}</Text.Text>
      {reason != null && (
        <Status.Description level="small" color={9}>
          {reason}
        </Status.Description>
      )}
      <Select.Simple<string>
        resourceName="project"
        allowNone={false}
        variant="floating"
        value={value}
        onChange={(next: string) => onChange(key, next)}
        className={CSS.BE(B, "project")}
      >
        {options.map(({ key, name }) => (
          <Select.Item key={key} itemKey={key}>
            {name}
          </Select.Item>
        ))}
      </Select.Simple>
      {note != null && (
        <Text.Text level="small" color={9}>
          {note}
        </Text.Text>
      )}
    </Flex.Box>
  );
};

/** @returns the entries of the table of one Core, and why some of them cannot send. */
const entriesFor = (
  to: OpenCore,
  senders: readonly Sender[],
  choices: ReadonlyMap<string, Choice>,
  trees: ReadonlyMap<string, readonly Item[]>,
): Entry[] =>
  senders
    .filter(({ cluster }) => cluster !== to.cluster)
    .map((sender) => {
      const { core, cluster, name } = sender;
      const choice = choices.get(cluster) ?? NOTHING;
      if (core?.client == null)
        return { sender, reason: `${reasonOf(sender)}. ${awayText(choice)}` };
      const back = core.reading?.links.find(
        ({ status }) => status?.details.cluster === to.cluster,
      );
      if ((core.reading != null && back == null) || !isLinkedTo(to, cluster))
        return { sender, reason: `${name} has no link to ${to.name}` };
      if (back == null) return { sender, reason: "Connecting" };
      if (isNothing(choice)) return { sender, reason: "None of these channels" };
      return {
        sender,
        tree: trees.get(cluster),
        pair: {
          key: `${cluster}/${to.cluster}`,
          from: core,
          to,
          client: core.client,
          link: back.key,
          choice,
        },
      };
    });

/** A Core that did not take the policy, and why. */
interface Refusal {
  cluster: string;
  name: string;
  reason: string;
}

const uncheckedText = (names: readonly string[]): string | undefined => {
  if (names.length === 0) return undefined;
  return (
    `${strings.naturalLanguageJoin([...names])} did not say in time whether the ` +
    "paths of the copies are free. The policy shows it if one is not."
  );
};

const emptyText = (senders: readonly Sender[], readable: readonly Sender[]): string => {
  if (senders.length === 0) return "Select the Cores that send";
  return readable.length === 0 ? "None of these Cores is connected" : "No channels";
};

export interface PolicyParams {
  /** The policy to change. Absent for a new one. */
  policy?: replication.policy.Policy;
  /** The cluster key of the Core that gets the copies. Defaults to this Core. */
  to?: string;
  /** The cluster keys of the Cores that a new policy starts with. */
  from?: string[];
}

/**
 * Keeps the dialog from the second click of a double click on a line of the list. The
 * first one opens it, so the second one would change what is under the pointer.
 */
const useClickGuard = (): Pick<
  Modal.FrameProps,
  "onMouseDownCapture" | "onClickCapture"
> => {
  const isClickedRef = useRef(false);
  const handlePress = (ev: MouseEvent): void => {
    if (ev.detail > 1 && !isClickedRef.current) {
      ev.preventDefault();
      ev.stopPropagation();
      return;
    }
    isClickedRef.current = true;
  };
  return { onMouseDownCapture: handlePress, onClickCapture: handlePress };
};

interface EditorProps extends PolicyParams {
  here: string;
  close: () => void;
}

const Editor = ({
  policy,
  to: given,
  from,
  here,
  close,
}: EditorProps): ReactElement => {
  const cores = useCores();
  const clickGuard = useClickGuard();
  const handleError = Status.useErrorHandler();
  const addStatus = Status.useAdder();
  const target = given ?? here;
  const [draft, setDraft] = useState<Draft>(() => {
    if (policy != null) return draftOf(policy, target);
    const draft = createDraft(target);
    return from == null ? draft : { ...draft, isEvery: false, from };
  });
  const [contents, setContents] = useState<ReadonlyMap<string, Contents | Error>>(
    () => new Map(),
  );
  const [hasWaited, setHasWaited] = useState(false);
  useEffect(() => {
    const timeout = setTimeout(() => setHasWaited(true), LIMIT.milliseconds);
    return () => clearTimeout(timeout);
  }, []);
  const [questions, setQuestions] = useState<Question[]>([]);
  const [picks, setPicks] = useState<Picks>({});
  const [isSaving, setIsSaving] = useState(false);
  const [refusals, setRefusals] = useState<Refusal[]>([]);

  const receivers = cores.filter(
    ({ cluster }) => cluster && draft.to.includes(cluster),
  );
  const available = availableFor(receivers, cores);
  const byCluster = new Map(available.map((sender) => [sender.cluster, sender]));
  const senders = sendersOf(draft, [...byCluster.keys()])
    // A Core sends to others only, so the one that gets all the copies is no sender.
    .filter(
      (cluster) =>
        receivers.length === 0 || receivers.some((to) => to.cluster !== cluster),
    )
    .map((cluster): Sender => {
      const core = cores.find((c) => c.cluster === cluster);
      const name = core?.name ?? "Unknown Core";
      return byCluster.get(cluster) ?? { cluster, name, core };
    })
    .sort(byName);
  const readable = senders.filter(({ core }) => core?.client != null);
  const trees = new Map(
    senders.flatMap(({ cluster }) => {
      const read = contents.get(cluster);
      return read == null || read instanceof Error ? [] : [[cluster, read.tree]];
    }),
  );
  const hasAnswers = readable.every(({ cluster }) => contents.has(cluster));
  const isReady = receivers.length > 0 && (hasAnswers || hasWaited);
  const merged = mergeTrees(trees);
  const { root, numbers, lines } = createChoices(merged);
  const wasEvery = policy?.every === true;
  const choices = choicesOf(
    draft,
    senders.map(({ cluster }) => cluster),
    merged,
    wasEvery,
  );
  const shown = new Map([...choices].filter(([core]) => trees.has(core)));
  const { ticked, partial } = marksOf(merged, shown);
  const isAllTicked = numbers.size > 0 && ticked.size === numbers.size;
  const isWhole = [...shown.values()].every(({ everything }) => everything);
  const marked = new Set(partial);
  if (isAllTicked && !isWhole) marked.add(Channel.ROOT);
  const sizes = new Map<channel.Key, Size>();
  lines.forEach(({ key, on }) => {
    const number = numbers.get(key);
    if (number == null) return;
    let sum = Size.ZERO;
    on.forEach(({ id }, core) => {
      const read = contents.get(core);
      if (read == null || read instanceof Error) return;
      sum = sum.add(read.sizes.get(Number(id.key)) ?? Size.ZERO);
    });
    sizes.set(number, sum);
  });

  const handleChange = (next: Partial<Draft>): void => {
    // A question is about the draft that was checked.
    setQuestions([]);
    setRefusals([]);
    setDraft((prev) => ({ ...prev, ...next }));
  };
  const handleChannels = (
    _: channel.Key[],
    { lines: keys, on }: Channel.Change,
  ): void => {
    const next = new Map(draft.choices);
    choices.forEach((choice, core) => {
      const tree = trees.get(core);
      if (tree == null) return;
      if (keys.includes(Channel.ROOT)) next.set(core, on ? EVERYTHING : NOTHING);
      else {
        const ids = keys.flatMap((key) => lines.get(key)?.on.get(core)?.id ?? []);
        next.set(core, tick(tree, choice, ids, on));
      }
    });
    handleChange({ choices: on ? widen(trees, next) : next });
  };

  // A new policy names no Core that the one with the policy has no link to. One that is
  // saved keeps what it names, as the link can come back.
  const canSendTo = (to: OpenCore, cluster: string): boolean =>
    policy != null || isLinkedTo(to, cluster);
  const stored = new Map(
    receivers.map((to) => [
      to.cluster,
      storedOf(
        new Map([...choices].filter(([core]) => canSendTo(to, core))),
        draft.isEvery,
        to.cluster ?? "",
      ),
    ]),
  );
  const hasChannels =
    isReady &&
    receivers.length > 0 &&
    [...choices.values()].some((choice) => !isNothing(choice));
  const isComplete = hasChannels && [...stored.values()].every(copiesSomething);
  const clashesFor = (to: OpenCore): ReadonlyMap<string, string> => {
    const what = stored.get(to.cluster);
    // The policy that is being saved comes back as one of the others.
    if (what == null || isSaving) return new Map();
    const others = to.reading?.policies.filter(({ key }) => key !== policy?.key) ?? [];
    return clashesOf(
      what,
      others,
      senders.map(({ cluster }) => cluster),
      trees,
    );
  };
  const tables = receivers.map((to) => {
    const clashes = clashesFor(to);
    return {
      to,
      entries: entriesFor(
        to,
        senders.filter(({ cluster }) => !draft.isEvery || canSendTo(to, cluster)),
        choices,
        trees,
      ).map((entry) => ({ ...entry, clash: clashes.get(entry.sender.cluster) })),
    };
  });
  const requests = tables.flatMap(({ entries }) =>
    entries.flatMap(({ pair }): Request[] =>
      pair == null ? [] : [{ ...pair, samples: draft.samples, policy: policy?.key }],
    ),
  );
  const outcomes = useOutcomes(hasChannels ? requests : []);
  const isRefused =
    requests.some(({ key }) => outcomes.get(key)?.error != null) ||
    tables.some(({ entries }) => entries.some(({ clash }) => clash != null));
  const isAnswered = questions.every(({ key }) => key in picks);
  const gone = senders.flatMap(({ cluster, name }) => {
    const tree = trees.get(cluster);
    const choice = choices.get(cluster);
    if (tree == null || choice == null) return [];
    const ids = goneFrom(choice, tree);
    return ids.length === 0 ? [] : [{ cluster, name, choice, ids }];
  });
  const notes = [
    ...new Set([...stored.values()].map((what) => laterText(what, draft.isEvery))),
    ...tables.flatMap(({ entries }) =>
      entries.map(({ pair }) => {
        const effect = pair && outcomes.get(pair.key)?.effect;
        return effect == null ? null : stoppedText(effect, pair?.to.name ?? "");
      }),
    ),
  ].filter((note) => note != null);

  const names = new Map(senders.map(({ cluster, name }) => [cluster, name]));
  /** Saves the policy on each Core. @returns what each one that refused it says. */
  const save = async (unchecked: string[]): Promise<Refusal[]> => {
    const results = await Promise.all(
      tables.map(async ({ to, entries }): Promise<Refusal | null> => {
        const { cluster, name } = to;
        const what = cluster == null ? undefined : stored.get(cluster);
        if (to.client == null || cluster == null || what == null)
          return { cluster: cluster ?? "", name, reason: "It is not connected" };
        try {
          // First the projects, as a copy that starts before them goes to another one.
          await Promise.all(
            entries.map(async ({ pair }) => {
              if (pair != null)
                await savePicks(pair, pickedFor(pair, questions, picks));
            }),
          );
          await savePolicy(to.client, what, draft.samples, policy);
        } catch (e) {
          return {
            cluster: cluster ?? "",
            name,
            reason: storeRefusalText(errors.fromUnknown(e), what, names, trees),
          };
        }
        addStatus({
          variant: unchecked.length > 0 ? "warning" : "success",
          name,
          message: "Saved replication policy",
          description: uncheckedText(unchecked),
        });
        return null;
      }),
    );
    return results.filter((result) => result != null);
  };
  const checkAndSave = async (): Promise<void> => {
    const { questions: open, unchecked } = await check(requests, questions, picks);
    if (open.length > 0) {
      // The answers that were given stay, as the check goes by them.
      const keys = new Set(open.map(({ key }) => key));
      setQuestions([...questions.filter(({ key }) => !keys.has(key)), ...open]);
      setPicks(
        Object.fromEntries(Object.entries(picks).filter(([key]) => !keys.has(key))),
      );
      return;
    }
    const refused = await save(unchecked);
    if (refused.length === 0) {
      close();
      return;
    }
    setRefusals(refused);
    // A Core that has the policy now must not get it again with the next save.
    setDraft((prev) => ({ ...prev, to: refused.map(({ cluster }) => cluster) }));
  };
  const handleSave = (): void =>
    handleError(async () => {
      setIsSaving(true);
      setRefusals([]);
      let failure: Error | undefined;
      try {
        await checkAndSave();
      } catch (e) {
        failure = errors.fromUnknown(e);
      }
      setIsSaving(false);
      if (failure != null) throw failure;
    }, "Failed to save the policy");

  return (
    <Modal.Frame className={CSS.B(B)} {...clickGuard}>
      <Modal.Header icon={<Icon.Sync />}>
        {policy == null ? "Replication policy.Create" : "Replication policy.Edit"}
      </Modal.Header>
      {readable.map(
        ({ cluster, core }) =>
          core != null && (
            <ContentsReader
              key={cluster}
              core={core}
              onRead={(key, read) =>
                setContents((prev) => new Map(prev).set(key, read))
              }
            />
          ),
      )}
      <Modals.Cards className={CSS.BE(B, "cards")}>
        <div className={CSS.BE(B, "side")}>
          {isReady && numbers.size === 0 ? (
            <SavedData.Blank>{emptyText(senders, readable)}</SavedData.Blank>
          ) : (
            <Channel.Chooser
              choices={{ root: isReady ? root : undefined }}
              sizes={{ value: sizes, current: true, retry: nothingToRetry }}
              value={[...ticked].flatMap((key) => numbers.get(key) ?? [])}
              partial={marked}
              onChange={handleChannels}
            />
          )}
        </div>
        <div className={CSS.BE(B, "fields")}>
          <div className={CSS.BE(B, "grid")}>
            <From
              senders={[
                ...available,
                ...senders.filter(({ cluster }) => !byCluster.has(cluster)),
              ]}
              isEvery={draft.isEvery}
              value={senders.map(({ cluster }) => cluster)}
              onChange={handleChange}
            />
            <To
              cores={cores.filter(({ client }) => client != null)}
              value={draft.to}
              onChange={policy == null ? (to) => handleChange({ to }) : undefined}
            />
            <DetailFields
              value={draft.samples}
              onChange={(samples) => handleChange({ samples })}
            />
          </div>
        </div>
        <div className={CSS.BE(B, "outcome")}>
          {!hasChannels && (
            <SavedData.Blank>Select channels to see what is copied</SavedData.Blank>
          )}
          {hasChannels && questions.length > 0 && (
            <Flex.Box y gap="huge" className={CSS.BE(B, "questions")}>
              {questions.map((question) => (
                <QuestionField
                  key={question.key}
                  question={question}
                  value={picks[question.key]}
                  onChange={(key, project) => setPicks({ ...picks, [key]: project })}
                />
              ))}
            </Flex.Box>
          )}
          {hasChannels && questions.length === 0 && (
            <>
              {tables.map(({ to, entries }) => (
                <OutcomeTable
                  key={to.key}
                  to={to}
                  entries={entries}
                  outcomes={outcomes}
                />
              ))}
              {gone.map(({ cluster, name, choice, ids }) => (
                <Flex.Box
                  key={cluster}
                  x
                  align="center"
                  justify="between"
                  className={CSS.BE(B, "gone")}
                >
                  <Text.Text level="small" color={9}>
                    {`${countText(ids)} of ${name} cannot be copied any more`}
                  </Text.Text>
                  <Button.Button
                    size="small"
                    variant="text"
                    onClick={() =>
                      handleChange({
                        choices: new Map(draft.choices).set(
                          cluster,
                          without(choice, ids),
                        ),
                      })
                    }
                  >
                    Remove
                  </Button.Button>
                </Flex.Box>
              ))}
              {notes.length > 0 && (
                <Flex.Box y className={CSS.BE(B, "notes")}>
                  {notes.map((note) => (
                    <Text.Text key={note} level="small" color={9}>
                      {note}
                    </Text.Text>
                  ))}
                </Flex.Box>
              )}
            </>
          )}
        </div>
      </Modals.Cards>
      {refusals.length > 0 && (
        <div role="alert" className={CSS.BE(B, "refusals")}>
          {refusals.map(({ cluster, name, reason }) => (
            <Text.Text key={cluster} status="error">
              {`${name} did not save the policy. ${strings.completeSentence(reason)}`}
            </Text.Text>
          ))}
        </div>
      )}
      <Modal.Footer>
        <Nav.Bar.End x gap="medium">
          <Button.Button variant="outlined" onClick={() => close()}>
            Cancel
          </Button.Button>
          <Button.Button
            variant="filled"
            disabled={!isComplete || isRefused || !isAnswered}
            status={isSaving ? "loading" : undefined}
            onClick={handleSave}
            command={Shortcut.SUBMIT_COMMAND}
            shortcut
          >
            {policy == null ? "Create policy" : "Save"}
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

const Loaded = (props: Omit<EditorProps, "here">): ReactElement | null => {
  const [{ cluster }] = useCores();
  return cluster == null ? null : <Editor here={cluster} {...props} />;
};

const PolicyDialog = ({
  close,
  ...params
}: Modals.ContentProps<PolicyParams, void>): ReactElement => (
  <CoresProvider>
    <Loaded close={() => close()} {...params} />
  </CoresProvider>
);

/** Opens the dialog that makes a policy, or changes the given one. */
export const usePolicyDialog = Modals.create<PolicyParams>(PolicyDialog);
