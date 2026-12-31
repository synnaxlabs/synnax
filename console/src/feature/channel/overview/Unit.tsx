// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type arc, channel } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Arc, Channel } from "@synnaxlabs/pluto";
import { unit } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import type { PartProps } from "@/feature/channel/overview/Header";
import { Arc as PlatformArc } from "@/platform/arc";
import { CSS } from "@/platform/css";
import { RecordPage } from "@/platform/record-page";

const UNKNOWN_NOTE = " Synnax does not know this unit, so it never converts it.";
const FAILED_NOTE =
  " Synnax could not find the automations and calculations that change.";

type ChoiceKey = "new" | "all";

/** One way to save a unit that the user typed. */
interface Choice {
  key: ChoiceKey;
  label: string;
  /** What the choice does to the samples. */
  note: string;
  confirm: string;
  edit: Pick<Channel.EditParams, "unit" | "unitLabels">;
  /**
   * The query for the programs that the choice changes. Null for the first unit of the
   * channel, since the programs from before it go on as they are.
   */
  query: arc.UnitChangesParams | null;
}

/** What happens to the stored samples in now, once new samples are in next. */
const keepNote = ({ virtual }: channel.Channel, now: string, next: string): string => {
  const refused = unit.find(next) != null && unit.Conversion.between(now, next) == null;
  const samples = virtual ? "" : `Stored samples stay in ${now}. `;
  return refused
    ? `${samples}Synnax cannot convert ${next} to ${now}.`
    : `${samples}Automations, calculations, and screens keep their numbers.`;
};

/**
 * @returns the ways to save a new unit of the channel: for its new samples only, and
 * for the samples that it has too.
 */
const propose = (ch: channel.Channel, next: string): Choice[] => {
  const { key: channelKey, unit: now, units = {}, virtual } = ch;
  const unitLabels = channel.findUnits(units, now).map((key) => ({ key, unit: next }));
  const labels = {
    new: next === "" ? "New samples have no unit" : `New samples are in ${next}`,
    all: next === "" ? "It never had a unit" : `It was always ${next}`,
  };
  if (now === "") {
    // The numbers of a program can still be in a unit that the channel had.
    const hadUnit = Object.values(units).some((text) => text !== "");
    const all: Choice = {
      key: "all",
      label: labels.all,
      note: "The numbers stay the same.",
      confirm: "Set unit",
      edit: { unitLabels },
      query: hadUnit ? { channel: channelKey, labels: unitLabels } : null,
    };
    if (virtual) return [all];
    const stored = hadUnit ? "stored samples with no unit" : "stored samples";
    return [
      {
        ...all,
        key: "new",
        label: labels.new,
        note: `The ${stored} stay as they are.`,
        edit: { unit: next },
        query: hadUnit ? { channel: channelKey, unit: next } : null,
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
      query: { channel: channelKey, unit: next },
    },
    {
      key: "all",
      label: labels.all,
      note: `This corrects a wrong unit. Samples in ${now} ${next === "" ? "will have no unit" : `become ${next}`}, and their numbers stay the same.`,
      confirm: remove ?? "Correct unit",
      edit: { unitLabels },
      query: { channel: channelKey, labels: unitLabels },
    },
  ];
};

/** The usual choice: a first unit is for every sample, and a later one for new ones. */
const usualChoice = ({ unit: now }: channel.Channel): ChoiceKey =>
  now === "" ? "all" : "new";

const EFFECTS_NOTES: Record<ChoiceKey, string> = {
  new: " These automations and calculations need attention:",
  all: " These automations and calculations change:",
};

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
  const { note, confirm, edit, query } =
    choices.find(({ key }) => key === picked) ?? choices[0];
  const known = unit.find(next);
  const { data, variant } = Arc.useResultUnitChanges(query);
  const { effects = [], hidden = 0 } = data ?? {};
  const affected = effects.length > 0 || hidden > 0;
  return (
    <>
      {choices.length > 1 && (
        <Select.Buttons<ChoiceKey>
          value={picked}
          onChange={setPicked}
          aria-label="Samples in the unit"
          className={CSS.BE("channel-overview", "choices")}
        >
          {choices.map(({ key, label }) => (
            <Select.Item<ChoiceKey> key={key} itemKey={key}>
              {label}
            </Select.Item>
          ))}
        </Select.Buttons>
      )}
      <Text.Text level="small" color={9} className={CSS.BE("channel-overview", "note")}>
        {known != null && spell(known)}
        {note}
        {known == null && next !== "" && UNKNOWN_NOTE}
        {variant === "error" && FAILED_NOTE}
        {affected && EFFECTS_NOTES[picked]}
      </Text.Text>
      {affected && (
        <Flex.Box y gap="medium" className={CSS.BE("channel-overview", "effects")}>
          <PlatformArc.AffectedPrograms effects={effects} />
          {hidden > 0 && (
            <Text.Text level="small" color={9}>
              {hidden}
              {effects.length > 0 && " more"} that you cannot open
            </Text.Text>
          )}
        </Flex.Box>
      )}
      <Flex.Box x gap="small" className={CSS.BE("channel-overview", "confirm")}>
        <Button.Button variant="outlined" onClick={onCancel}>
          Cancel
        </Button.Button>
        <Button.Button
          variant="filled"
          disabled={saving || variant === "loading"}
          onClick={() => onSave(edit)}
        >
          {confirm}
        </Button.Button>
      </Flex.Box>
    </>
  );
};

/** The unit of the channel, which a person sets, changes, or corrects. */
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
  const invalidateChanges = Arc.useInvalidateUnitChanges();
  if (!unit.measures(ch.dataType) || (!canEdit && ch.unit === "")) return null;
  const handleChange = (text: string): void => {
    const typed = unit.normalize(text);
    if (typed === ch.unit) return setDraft(null);
    // The programs can be others than when the user last typed this unit.
    for (const { query } of propose(ch, typed))
      if (query != null) invalidateChanges(query);
    setDraft(typed);
  };
  // The cached channel takes the unit before the Core answers.
  const next = draft === ch.unit ? null : draft;
  return (
    <RecordPage.Field
      name={<RecordPage.FieldName>Unit</RecordPage.FieldName>}
      draft={next != null}
    >
      <div className={CSS.BE("record-page", "field-value")}>
        <Input.Text
          value={next ?? ch.unit}
          onChange={handleChange}
          onlyChangeOnBlur
          variant="shadow"
          placeholder="None"
          disabled={!canEdit}
          aria-label="Unit"
          className={CSS.BE("channel-overview", "unit")}
        />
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
