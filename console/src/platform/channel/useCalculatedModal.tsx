// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/channel/CalculatedModal.css";

import {
  channel,
  DataType,
  group,
  impact,
  project,
  type resource,
  status,
  TimeSpan,
} from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Arc, Channel, Code, Group, Synnax } from "@synnaxlabs/pluto";
import { primitive } from "@synnaxlabs/x";
import { useEffect, useRef, useState } from "react";

import { Analytics } from "@/platform/analytics";
import { DescriptionField } from "@/platform/channel/DescriptionField";
import { FolderSelect } from "@/platform/channel/FolderSelect";
import { UnitUses } from "@/platform/channel/UnitUses";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Impact } from "@/platform/impact";
import { Modals } from "@/platform/modals";
import { Session } from "@/session";

const path = Channel.calculatedFormPath;

export interface CalculatedModalParams {
  channelKey?: channel.Key;
  /**
   * The folder that a new channel sits in. Absent, it sits at the top of the open
   * project.
   */
  group?: group.Key;
}

const BOOLEAN_QUERY: Channel.ListQuery = {
  where: { dataType: { eq: DataType.BOOLEAN } },
};

const NAME_INPUT_PROPS: Partial<Input.TextProps> = {
  autoFocus: true,
  level: "h2",
  variant: "text",
  placeholder: "Channel name",
  "aria-label": "Channel name",
};

const EXTRA_MENU_ITEMS = <ContextMenu.ReloadConsoleItem />;

// Key 0 means no primary input: the samples of all inputs set the output times.
const AUTO_OPTION = (
  <Flex.Box className={CSS.BE("calculated", "auto")} full="x">
    <Select.Item<channel.Key> itemKey={0} textValue="Auto" label="Auto">
      <Icon.Time />
      <Text.Text>Auto</Text.Text>
      <Select.ItemDescription>
        Follows the rates of the inputs. Best for most needs.
      </Select.ItemDescription>
    </Select.Item>
  </Flex.Box>
);

interface ExpressionEditorProps
  extends Input.Control<string>, Pick<Code.EditorProps, "resource"> {
  /** stored is true when the form edits a calculation that the Core stores. */
  stored: boolean;
  /** Called with the names of the channels that the expression reads as typed. */
  onReadsChange: (names: string[]) => void;
}

/**
 * @returns the channels that the expression reads, as bare names or as paths. The
 * language server marks each name of a path such as `stand.pt_01` as its own token.
 */
const readsOf = (tokens: Code.SemanticToken[], text: string): string[] => {
  const reads: string[] = [];
  let end = -1;
  for (const { type, text: name, offset } of tokens) {
    if (type !== "channel") continue;
    if (reads.length > 0 && text.slice(end, offset).trim() === ".")
      reads[reads.length - 1] += `.${name}`;
    else reads.push(name);
    end = offset + name.length;
  }
  return [...new Set(reads)];
};

/**
 * @returns the query of the channels that reads names in the project, or null for no
 * channels. The Core reads a bare name as the channel of that name at the top level, as
 * a path. With no project, reads names global channels, and no project can hold a
 * channel at the path of a global one.
 */
const readsQuery = (
  reads: string[],
  project?: project.Key,
): Channel.ListQuery | null =>
  reads.length === 0 ? null : { where: { path: { in: reads } }, project };

const NO_READS = "The expression reads no channels";

const ExpressionEditor = ({
  value,
  onChange,
  stored,
  resource,
  onReadsChange,
}: ExpressionEditorProps) => {
  const editor = useRef<Code.EditorHandle>(null);
  // The editor reads its value only on mount, so it takes each value the form sets,
  // such as the stored expression after a rename of a channel that it reads.
  useEffect(() => {
    editor.current?.setValue(value);
  }, [value]);
  return (
    <Flex.Box grow className={CSS.B("calculated", "editor")}>
      <Code.Editor
        ref={editor}
        initialValue={value}
        language={Arc.NAME}
        // The Core edits the stored expression on a channel rename, and the form brings
        // that text here, so the language server must not edit it too.
        stored={stored}
        onValueChange={onChange}
        onSemanticTokensChange={(tokens, text) => onReadsChange(readsOf(tokens, text))}
        extraMenuItems={EXTRA_MENU_ITEMS}
        isBlock
        resource={resource}
        bordered
        rounded
      />
    </Flex.Box>
  );
};

/** @returns the record that gives the expression its project. */
const editorResource = (
  channelKey?: channel.Key,
  folder?: group.Key | null,
  open?: project.Key,
): resource.ID | undefined => {
  if (primitive.isNonZero(channelKey)) return channel.resourceID(channelKey);
  if (folder != null) return group.resourceID(folder);
  return open == null ? undefined : project.resourceID(open);
};

interface UseProjectReturn {
  project?: project.Key;
  /** Whether the project is still unknown. */
  loading: boolean;
}

/**
 * @returns the project of a stored channel. For a new channel, the project that holds
 * the folder, or the open project if there is no folder.
 */
const useProject = (
  channelKey?: channel.Key,
  folder?: group.Key | null,
  open?: project.Key,
): UseProjectReturn => {
  const isEdit = primitive.isNonZero(channelKey);
  const stored = Channel.useResult(isEdit ? { key: channelKey } : null);
  const folders = Group.useResultAncestors(
    isEdit || folder == null ? null : { keys: [folder] },
  );
  let project = open;
  if (isEdit) project = stored.data?.project;
  else if (folder != null)
    project = folders.data?.find(({ parent }) => parent?.type === "project")?.parent
      ?.key;
  return {
    project,
    loading: stored.variant === "loading" || folders.variant === "loading",
  };
};

const Calculated = ({
  channelKey,
  group: initialFolder,
  close,
}: Modals.ContentProps<CalculatedModalParams, void>) => {
  const isEdit = primitive.isNonZero(channelKey);
  const { capture } = Analytics.use();
  const nameRef = useRef<HTMLInputElement>(null);
  const client = Synnax.use();
  const planRename = Impact.useDialog();
  const handleError = Status.useErrorHandler();
  const open = Session.Project.useSelectOptionalSelected();
  const initialValues = { ...Channel.ZERO_CALCULATED_FORM_VALUES, project: open };
  const {
    form,
    variant,
    save,
    saveAsync,
    status: stat,
  } = Channel.useCalculatedForm({
    query: primitive.isZero(channelKey) ? null : { key: channelKey },
    initialValues: { ...initialValues, group: initialFolder },
    afterSave: ({ reset, get }) => {
      // handleSave closes the editor of an edit, which can wait for a rename to apply.
      if (isEdit) return;
      capture("channel_created", { calculated: true });
      if (!createMore) {
        close();
        return;
      }
      // The next channel goes into the same folder.
      reset({ ...initialValues, group: get(path.group).value });
      nameRef.current?.focus();
    },
  });
  Modals.useBusy(variant === "loading");
  const [createMore, setCreateMore] = useState(false);
  const units = Form.useFieldValue(path.units, { ctx: form });
  const operationType = Form.useFieldValue(path.operations[0].type, {
    optional: true,
    ctx: form,
  });
  const name = Form.useFieldValue(path.name, { ctx: form });
  const storedReads = Form.useFieldValue(path.reads, { ctx: form });
  // The language server names the channels that the expression reads as the user
  // types. Until its first answer, the picker lists the reads of the stored expression.
  const [typedReads, setTypedReads] = useState<string[] | null>(null);
  const folder = Form.useFieldValue(path.group, { optional: true, ctx: form });
  const resource = editorResource(channelKey, folder, open);
  const { project, loading: projectLoading } = useProject(channelKey, folder, open);
  let primaryQuery: Channel.ListQuery | null = null;
  if (typedReads != null)
    primaryQuery = projectLoading ? null : readsQuery(typedReads, project);
  else if (storedReads.length > 0)
    primaryQuery = { where: { key: { in: storedReads } } };
  // The form keeps a choice that the expression stops reading, as the next edit can
  // read it again. Until then the field shows no choice, and the save names none.
  const primary = Form.useFieldValue(path.primary, { ctx: form });
  const { touched } = Form.useFieldState(path.expression, { ctx: form });
  const primaryChannel = Channel.useResult(
    primitive.isZero(primary) ? null : { key: primary, includePath: true },
  ).data;
  // Two projects can hold a channel at one path, and a new channel can change projects.
  const primaryElsewhere =
    !projectLoading &&
    primaryChannel?.project != null &&
    primaryChannel.project !== project;
  const primaryUnread =
    touched &&
    typedReads != null &&
    primaryChannel?.path != null &&
    (primaryElsewhere || !typedReads.includes(primaryChannel.path));
  // A rename edits the text that names the channel, so it plans first. On Rename, the
  // other edits save before the rename, so an edit that the Core refuses renames
  // nothing.
  const handleSave = () => {
    form.set(path.primaryUnread, primaryUnread);
    if (channelKey == null || !isEdit || client == null) {
      save();
      return;
    }
    handleError(async () => {
      const { name: current } = await client.channels.retrieve(channelKey);
      if (name !== current && (await form.validateAsync())) {
        const applied = await planRename({
          change: impact.renameChannel(channelKey, name),
          names: [current],
          beforeApply: saveAsync,
        });
        if (applied != null) close();
        return;
      }
      if (await saveAsync()) close();
    }, "Failed to save calculated channel");
  };
  return (
    <Modal.Frame className={CSS.B("channel", "edit", "calculated")}>
      <Modal.Header icon={<Icon.Channel />}>
        {isEdit ? `${name}.Edit` : "Channel.Create.Calculated"}
      </Modal.Header>
      <Modal.Body justify="start">
        <Form.Form<typeof Channel.calculatedFormSchema> {...form}>
          <Form.TextField
            path={path.name}
            showLabel={false}
            padHelpText={false}
            inputProps={{ ...NAME_INPUT_PROPS, ref: nameRef }}
          />
          {!isEdit && (
            <Form.Field path={path.group} label="Folder">
              {({ value, onChange }) => (
                <FolderSelect value={value} onChange={onChange} project={open} />
              )}
            </Form.Field>
          )}
          <Form.Field path={path.expression} grow>
            {({ value, onChange }) => (
              <ExpressionEditor
                // The editor reads its resource only on mount.
                key={resource?.key}
                value={value}
                onChange={onChange}
                stored={isEdit}
                resource={resource}
                onReadsChange={setTypedReads}
              />
            )}
          </Form.Field>
          <UnitUses
            uses={units}
            onFollow={(key) =>
              form.set(
                path.units,
                units.filter((u) => u.channel !== key),
              )
            }
          />
          <Flex.Box x className={CSS.B("operations")} align="start">
            <Form.Field path={path.operations[0].type} label="Operation">
              {(p) => (
                <Select.Buttons {...p}>
                  <Select.Item itemKey="none">None</Select.Item>
                  <Select.Item itemKey="min">Min</Select.Item>
                  <Select.Item itemKey="max">Max</Select.Item>
                  <Select.Item itemKey="avg">Average</Select.Item>
                  <Select.Item itemKey="derivative">Derivative</Select.Item>
                </Select.Buttons>
              )}
            </Form.Field>
            {operationType !== "derivative" && operationType !== "none" && (
              <>
                <Form.Field
                  path={path.operations[0].duration}
                  label="Window"
                  helpText="Resets the value after this duration. Zero disables the reset."
                  className={CSS.BE("operations", "window")}
                >
                  {({ value, onChange }) => (
                    <Input.TimeSpan
                      inline
                      value={Number(new TimeSpan(value).valueOf())}
                      onChange={(ns) => onChange(new TimeSpan(ns))}
                    />
                  )}
                </Form.Field>
                <Form.Field
                  path={path.operations[0].reset}
                  label="Reset channel"
                  helpText="Resets the calculation when this boolean channel is triggered"
                  grow
                >
                  {({ value, onChange }) => (
                    <Channel.SelectSingle
                      value={value}
                      onChange={(v: channel.Key | null | undefined) =>
                        onChange(v ?? undefined)
                      }
                      query={BOOLEAN_QUERY}
                      grow
                      allowNone
                    />
                  )}
                </Form.Field>
              </>
            )}
          </Flex.Box>
          <Form.Field path={path.primary} label="Primary input">
            {({ value, onChange }) => (
              <Channel.SelectSingle
                value={primaryUnread ? 0 : value}
                query={primaryQuery}
                emptyContent={projectLoading ? "" : NO_READS}
                onChange={(v: channel.Key | null) => onChange(v ?? 0)}
                allowNone
                full="x"
                icon={<Icon.Time />}
                footer={AUTO_OPTION}
              />
            )}
          </Form.Field>
          <DescriptionField />
        </Form.Form>
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.Start>
          {variant !== "success" && <Status.Summary status={stat} center={false} />}
        </Nav.Bar.Start>
        <Nav.Bar.End align="center" gap="large">
          {!isEdit && (
            <Flex.Box x align="center" gap="small">
              <Input.Switch value={createMore} onChange={setCreateMore} />
              <Text.Text color={9}>Create more</Text.Text>
            </Flex.Box>
          )}
          <Flex.Box x align="center">
            <Button.Button
              status={status.keepVariants(variant, "loading")}
              command={Shortcut.SUBMIT_COMMAND}
              shortcut
              variant="filled"
              onClick={handleSave}
            >
              {isEdit ? "Save" : "Create"}
            </Button.Button>
          </Flex.Box>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

export const useCalculatedModal = Modals.create<CalculatedModalParams>(Calculated);
