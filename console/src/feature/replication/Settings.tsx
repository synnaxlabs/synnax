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
import { Input } from "@synnaxlabs/lyra/input";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import pluralize from "pluralize";
import { type ReactElement, useState } from "react";

import { type CoreState, useCores } from "@/feature/replication/cores";
import {
  change,
  DEFAULT_DESTINATION,
  nameDetail,
  nameExcept,
  nameList,
  nameTarget,
  pairOf,
  type Policy,
  remove,
  useStore,
} from "@/feature/replication/store";
import { useDestinationModal } from "@/feature/replication/useDestinationModal";
import { usePolicyModal } from "@/feature/replication/usePolicyModal";
import { CSS } from "@/platform/css";
import { Page } from "@/platform/page";

const B = "replication";

const Since = ({ time }: { time: TimeStamp }): ReactElement => {
  const now = useNow((n) => n.add(TimeSpan.MINUTE));
  const day = Telem.Text.describeDay(time, now);
  const at = Telem.Text.formatTime(time, TimeSpan.MINUTE);
  return (
    <Text.Text level="small" color={9}>
      since {day === "Today" ? at : `${day} ${at}`}
    </Text.Text>
  );
};

interface PolicyLineProps {
  policy: Policy;
  seenAt: string;
}

const PolicyLine = ({ policy, seenAt }: PolicyLineProps): ReactElement => {
  const open = usePolicyModal();
  const { target, detail, except } = policy;
  return (
    <div className={CSS.BE(B, "policy")}>
      <Button.Button
        variant="text"
        className={CSS.BE(B, "open")}
        onClick={() => open({ seenAt, policy })}
      >
        <span className={CSS.BE(B, "what")}>
          {nameTarget(target)}
          {target?.includes("/") === true && (
            <Text.Text level="small" color={9}>
              {target.split("/").slice(0, -1).join(" / ")}
            </Text.Text>
          )}
        </span>
        <Text.Text color={10}>{nameDetail(detail)}</Text.Text>
        <Text.Text color={9} overflow="fade">
          {nameExcept(except)}
        </Text.Text>
      </Button.Button>
      <Button.Button
        variant="text"
        size="small"
        textColor={9}
        tooltip="Delete policy"
        aria-label="Delete policy"
        onClick={() => remove(policy.id)}
      >
        <Icon.Delete />
      </Button.Button>
    </div>
  );
};

const START = { all: "", year: "data from a year ago on", now: "only new data" };

interface GroupProps {
  /** The other Core. */
  core: CoreState;
  /** Whether the other Core sends to the one that a person looks at. */
  incoming: boolean;
  seenAt: string;
  policies: Policy[];
}

const Group = ({ core, incoming, seenAt, policies }: GroupProps): ReactElement => {
  const { name, away, late, lateSince } = core;
  const { destinations } = useStore();
  const openSettings = useDestinationModal();
  const openPolicy = usePolicyModal();
  const [open, setOpen] = useState<boolean>();
  const from = incoming ? name : seenAt;
  const to = incoming ? seenAt : name;
  const { start, keepDeleted } = destinations[pairOf(from, to)] ?? DEFAULT_DESTINATION;
  const hint = [START[start], keepDeleted ? "keeps what is deleted there" : ""]
    .filter((s) => s !== "")
    .join(", ");
  const isLate = late != null;
  const shown = open ?? true;
  const cannotRead = away != null && incoming;
  return (
    <Page.Card>
      <Flex.Box x align="center" justify="between" className={CSS.BE(B, "head")}>
        <Button.Button
          variant="text"
          disabled={cannotRead}
          onClick={() => setOpen(!shown)}
          aria-expanded={shown}
        >
          {!cannotRead && (shown ? <Icon.Caret.Down /> : <Icon.Caret.Right />)}
          <Text.Text weight={500}>
            {incoming ? "From" : "To"} {name}
          </Text.Text>
          {!shown && (
            <Text.Text color={9}>
              {pluralize("policy", policies.length, true)}
            </Text.Text>
          )}
        </Button.Button>
        <Flex.Box x align="center" gap="medium">
          {hint !== "" && !cannotRead && (
            <Text.Text level="small" color={9}>
              {hint}
            </Text.Text>
          )}
          {away != null ? (
            <>
              <Status.Summary variant="warning" message={away.message} />
              {away.since != null && <Since time={away.since} />}
            </>
          ) : isLate ? (
            <>
              <Status.Summary variant="warning" message={late} />
              {lateSince != null && <Since time={lateSince} />}
            </>
          ) : (
            <Status.Summary variant="success" message="Up to date" />
          )}
          {!cannotRead && (
            <>
              <Button.Button
                variant="text"
                size="small"
                tooltip="New policy"
                aria-label={`New policy ${incoming ? "from" : "to"} ${name}`}
                onClick={() => openPolicy({ seenAt, from: [from], to })}
              >
                <Icon.Add />
              </Button.Button>
              <Button.Button
                variant="text"
                size="small"
                tooltip="Settings of all its policies"
                aria-label={`Settings ${incoming ? "from" : "to"} ${name}`}
                onClick={() => openSettings({ from, to })}
              >
                <Icon.Settings />
              </Button.Button>
            </>
          )}
        </Flex.Box>
      </Flex.Box>
      {cannotRead ? (
        <Text.Text color={9} className={CSS.BE(B, "note")}>
          {away.message === "Needs an update"
            ? `${name} has another release, so its policies cannot be read.`
            : `${name} is away, so its policies cannot be read.`}
        </Text.Text>
      ) : (
        shown &&
        policies.map((p) => <PolicyLine key={p.id} policy={p} seenAt={seenAt} />)
      )}
    </Page.Card>
  );
};

const rankOf = ({ away, late }: CoreState): number => {
  if (away != null) return 0;
  return late != null ? 1 : 2;
};

interface SideProps {
  seenAt: string;
  cores: CoreState[];
}

const matches = (term: string, core: CoreState, policies: Policy[]): boolean => {
  const text = [core.name, ...policies.map((p) => p.target ?? "Whole Core")].join(" ");
  return text.toLowerCase().includes(term.trim().toLowerCase());
};

const Incoming = ({ seenAt, cores }: SideProps): ReactElement => {
  const { policies } = useStore();
  const openPolicy = usePolicyModal();
  const [term, setTerm] = useState("");
  const to = policies.filter((p) => p.to === seenAt);
  const others = cores
    .filter(({ name }) => name !== seenAt)
    .toSorted((a, b) => rankOf(a) - rankOf(b) || a.name.localeCompare(b.name));
  const of = (name: string) => to.filter((p) => p.from === name);
  const away = others.filter((c) => c.away != null);
  const sending = others.filter((c) => c.away == null && of(c.name).length > 0);
  const silent = others.filter((c) => c.away == null && of(c.name).length === 0);
  const late = sending.filter((c) => c.late != null);
  const counts = [
    `${pluralize("Core", sending.length, true)} ${sending.length === 1 ? "sends" : "send"} here`,
    late.length > 0 && `${late.length} late`,
    away.length > 0 && `${away.length} cannot be read`,
  ].filter((s): s is string => s !== false);
  return (
    <Flex.Box y gap="medium">
      <Flex.Box x align="center" justify="between">
        <Flex.Box x align="center" gap="large">
          <Text.Text level="h5">Coming in</Text.Text>
          <Text.Text color={9}>{counts.join(", ")}</Text.Text>
        </Flex.Box>
        <Button.Button
          variant="filled"
          onClick={() => openPolicy({ seenAt, to: seenAt })}
        >
          <Icon.Add />
          New policy
        </Button.Button>
      </Flex.Box>
      {others.length > 1 && (
        <Input.Text
          value={term}
          onChange={setTerm}
          placeholder="Search Cores and what they send"
          startContent={<Icon.Search color={9} />}
        />
      )}
      {[...away, ...sending]
        .filter((c) => matches(term, c, away.includes(c) ? [] : of(c.name)))
        .map((c) => (
          <Group key={c.name} core={c} incoming seenAt={seenAt} policies={of(c.name)} />
        ))}
      {silent.length > 0 && term === "" && (
        <Text.Text color={9}>
          {silent.length === 1 ? "Sends" : "Send"} nothing here:{" "}
          {nameList(silent.map(({ name }) => name))}
        </Text.Text>
      )}
    </Flex.Box>
  );
};

const Outgoing = ({ seenAt, cores }: SideProps): ReactElement => {
  const { policies } = useStore();
  const from = policies.filter((p) => p.from === seenAt);
  const others = cores.filter(
    ({ name }) => name !== seenAt && from.some((p) => p.to === name),
  );
  return (
    <Flex.Box y gap="medium">
      <Text.Text level="h5">Going out</Text.Text>
      {others.map((c) => (
        <Group
          key={c.name}
          core={c}
          incoming={false}
          seenAt={seenAt}
          policies={from.filter((p) => p.to === c.name)}
        />
      ))}
      {others.length === 0 && (
        <Text.Text color={9}>{seenAt} sends nothing to another Core.</Text.Text>
      )}
    </Flex.Box>
  );
};

interface SwitchProps {
  label: string;
  options: [key: string, name: string][];
  value: string;
  onChange: (key: string) => void;
}

const Switch = ({ label, options, value, onChange }: SwitchProps): ReactElement => (
  <Flex.Box x align="center" gap="small">
    <Text.Text color={9}>{label}</Text.Text>
    {options.map(([key, name]) => (
      <Button.Button
        key={key}
        size="small"
        variant={key === value ? "outlined" : "text"}
        onClick={() => onChange(key)}
      >
        {name}
      </Button.Button>
    ))}
  </Flex.Box>
);

/** What comes in from other Cores, and what goes out to them. */
export const Settings = (): ReactElement => {
  const { data: cores, error } = useCores();
  const { form } = useStore();
  const [at, setAt] = useState("here");
  const here = cores?.find(({ isHere }) => isHere);
  const isEngine = at === "engine";
  const seenAt = isEngine ? "Engine" : (here?.name ?? "");
  // Engine has a link only to this Core.
  const known = (cores ?? []).filter(
    ({ isHere, name }) => !isEngine || isHere || name === "Engine",
  );
  return (
    <Flex.Box y gap="huge">
      <Flex.Box y gap="small">
        <Flex.Box x align="center" gap="huge">
          <Switch
            label="Demo, the dialog:"
            options={[
              ["labels", "Labels"],
              ["sentence", "Sentence"],
            ]}
            value={form}
            onChange={(f) => change({ form: f as typeof form })}
          />
          <Switch
            label="Seen at:"
            options={[
              ["here", here?.name ?? "This Core"],
              ["engine", "Engine"],
            ]}
            value={at}
            onChange={setAt}
          />
        </Flex.Box>
        <Text.Text level="small" color={9}>
          The policies are only in this page. Nothing is copied, and a reload starts
          again.
        </Text.Text>
      </Flex.Box>
      {cores == null ? (
        <Text.Text color={9}>{error?.message ?? "Reading the Cores"}</Text.Text>
      ) : (
        <>
          {!isEngine && <Incoming seenAt={seenAt} cores={known} />}
          <Outgoing seenAt={seenAt} cores={known} />
          {isEngine && (
            <Text.Text color={9}>Nothing comes in from another Core.</Text.Text>
          )}
        </>
      )}
    </Flex.Box>
  );
};
