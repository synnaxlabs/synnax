// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Arc, Channel } from "@synnaxlabs/pluto";
import { unit } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { ConfirmEdit } from "@/feature/channel/overview/ConfirmEdit";
import type { PartProps } from "@/feature/channel/overview/Header";
import { UnitSource } from "@/feature/channel/overview/UnitSource";
import { useSplitUses } from "@/feature/channel/overview/useSplitUses";
import { Channel as PlatformChannel } from "@/platform/channel";
import { CSS } from "@/platform/css";
import { RecordPage } from "@/platform/record-page";
import { Task } from "@/platform/task";

const UNKNOWN_NOTE = " Synnax does not know this unit, so it never converts it.";

/** One way to save a unit that the user typed. */
interface Choice {
  key: PlatformChannel.UnitChoice;
  label: string;
  /** What the choice does to the samples. */
  note: string;
  confirm: string;
  edit: Pick<Channel.EditParams, "unit" | "unitLabels">;
}

/** Whether a sample of the channel is, or was, in a unit. */
const hadUnit = ({ units = {} }: channel.Channel): boolean =>
  Object.values(units).some((text) => text !== "");

const queryOf = (
  ch: channel.Channel,
  edit: Choice["edit"],
): Arc.AffectedProgramsQuery => ({ channel: { key: ch.key, ...edit } });

/** What happens to the stored samples in now, once new samples are in next. */
const keepNote = ({ virtual }: channel.Channel, now: string, next: string): string => {
  const samples = virtual ? "" : `Stored samples stay in ${now}. `;
  return PlatformChannel.isUnitRefused(now, next)
    ? `${samples}Synnax cannot convert ${next} to ${now}.`
    : `${samples}Automations, calculations, and screens keep their numbers.`;
};

/**
 * @returns the ways to save a new unit of the channel: for its new samples only, and
 * for the samples that it has too.
 */
const propose = (ch: channel.Channel, next: string): Choice[] => {
  const { unit: now, units = {}, virtual } = ch;
  const unitLabels = channel.findUnits(units, now).map((key) => ({ key, unit: next }));
  const labels = {
    new: next === "" ? "New samples have no unit" : `New samples are in ${next}`,
    all: next === "" ? "It never had a unit" : `It was always ${next}`,
  };
  if (now === "") {
    const all: Choice = {
      key: "all",
      label: labels.all,
      note: "The numbers stay the same.",
      confirm: "Set unit",
      edit: { unitLabels },
    };
    if (virtual) return [all];
    const stored = hadUnit(ch) ? "stored samples with no unit" : "stored samples";
    return [
      {
        ...all,
        key: "new",
        label: labels.new,
        note: `The ${stored} stay as they are.`,
        edit: { unit: next },
      },
      { ...all, note: `The ${stored} are in ${next} too. The numbers stay the same.` },
    ];
  }
  const remove = next === "" ? "Remove unit" : null;
  return [
    {
      key: "new",
      label: labels.new,
      note: keepNote(ch, now, next),
      confirm: remove ?? "Change unit",
      edit: { unit: next },
    },
    {
      key: "all",
      label: labels.all,
      note: `This corrects a wrong unit. Samples in ${now} ${next === "" ? "will have no unit" : `become ${next}`}, and their numbers stay the same.`,
      confirm: remove ?? "Correct unit",
      edit: { unitLabels },
    },
  ];
};

/** The usual choice: a first unit is for every sample, and a later one for new ones. */
const usualChoice = ({ unit: now }: channel.Channel): PlatformChannel.UnitChoice =>
  now === "" ? "all" : "new";

/** @returns the full name of a unit, so that MA is not taken for mA. */
const spell = ({ symbol, name }: unit.Unit): string =>
  name.toLowerCase() === symbol.toLowerCase() ? "" : `${symbol}: ${name}. `;

interface ChangeProps {
  ch: channel.Channel;
  /** The unit that the user typed. */
  next: string;
  saving: boolean;
  onSave: (edit: Choice["edit"]) => void;
  onCancel: () => void;
}

/** What a typed unit changes, and the button that saves it. */
const Change = ({ ch, next, saving, onSave, onCancel }: ChangeProps): ReactElement => {
  const [picked, setPicked] = useState(() => usualChoice(ch));
  const choices = propose(ch, next);
  const { note, confirm, edit } =
    choices.find(({ key }) => key === picked) ?? choices[0];
  const known = unit.find(next);
  return (
    <>
      {choices.length > 1 && (
        <Select.Buttons<PlatformChannel.UnitChoice>
          value={picked}
          onChange={setPicked}
          aria-label="Samples in the unit"
          className={CSS.BE("channel-overview", "choices")}
        >
          {choices.map(({ key, label }) => (
            <Select.Item<PlatformChannel.UnitChoice> key={key} itemKey={key}>
              {label}
            </Select.Item>
          ))}
        </Select.Buttons>
      )}
      <ConfirmEdit
        note={
          <>
            {known != null && spell(known)}
            {note}
            {known == null && next !== "" && UNKNOWN_NOTE}
          </>
        }
        title={PlatformChannel.UNIT_CHOICE_TITLES[picked]}
        query={queryOf(ch, edit)}
        label={confirm}
        saving={saving}
        onConfirm={() => onSave(edit)}
        onCancel={onCancel}
      />
    </>
  );
};

/**
 * The unit of the channel. A person sets, changes, or corrects it here, unless the task
 * that writes the channel gives it one.
 */
export const Unit = ({ ch, canEdit }: PartProps): ReactElement | null => {
  const [draft, setDraft] = useState<string | null>(null);
  // A failed change keeps the text, so the user can try again. Text typed while the
  // last change saves stays too.
  const { update, variant } = Channel.useEdit({
    afterSuccess: ({ data }) => {
      const saved = data.unit ?? data.unitLabels?.[0]?.unit;
      setDraft((prev) => (prev === saved ? null : prev));
    },
  });
  const invalidateChanges = Arc.useInvalidateAffectedPrograms();
  // A disabled input states no unit, and another task can write the channel.
  const writer = useSplitUses(ch.key)?.sources.find(
    ({ id, points }) =>
      id.type === "task" &&
      (points.length === 0 || points.some(({ disabled }) => !disabled)),
  )?.id.key;
  const stated = Task.useStatedUnit(writer, ch.key);
  if (!unit.measures(ch.dataType) || (!canEdit && ch.unit === "")) return null;
  const handleChange = (text: string): void => {
    const typed = unit.normalize(text);
    if (typed === ch.unit) return setDraft(null);
    // The programs can be others than when the user last typed this unit.
    for (const { edit } of propose(ch, typed)) invalidateChanges(queryOf(ch, edit));
    setDraft(typed);
  };
  // The cached channel takes the unit before the Core answers.
  const next = draft === ch.unit || stated != null ? null : draft;
  return (
    <RecordPage.Field
      name={<RecordPage.FieldName>Unit</RecordPage.FieldName>}
      draft={next != null}
    >
      <div className={CSS.BE("record-page", "field-value")}>
        {canEdit && stated == null ? (
          <Input.Text
            value={next ?? ch.unit}
            onChange={handleChange}
            onlyChangeOnBlur
            variant="shadow"
            placeholder="None"
            aria-label="Unit"
            className={CSS.BE("channel-overview", "unit")}
          />
        ) : (
          <Text.Text className={CSS.BE("channel-overview", "plain")}>
            {ch.unit === "" ? "None" : ch.unit}
          </Text.Text>
        )}
        {writer != null && stated != null && (
          <UnitSource stated={stated} taskKey={writer} unit={ch.unit} />
        )}
        {next != null && (
          <Change
            key={next}
            ch={ch}
            next={next}
            saving={variant === "loading"}
            onSave={(edit) => update({ key: ch.key, ...edit })}
            onCancel={() => setDraft(null)}
          />
        )}
      </div>
    </RecordPage.Field>
  );
};
