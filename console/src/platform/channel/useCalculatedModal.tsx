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
  type channel,
  group,
  project,
  type resource,
  status,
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
import { Channel, type Code, Group } from "@synnaxlabs/pluto";
import { primitive } from "@synnaxlabs/x";
import { useRef, useState } from "react";

import { Analytics } from "@/platform/analytics";
import { DescriptionField } from "@/platform/channel/DescriptionField";
import { ExpressionEditor } from "@/platform/channel/ExpressionEditor";
import { FolderSelect } from "@/platform/channel/FolderSelect";
import {
  RESET_HELP,
  resets,
  SelectOperation,
  SelectReset,
  WINDOW_HELP,
  WindowInput,
} from "@/platform/channel/OperationFields";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { Session } from "@/session";

const path = Channel.calculatedFormPath;

export interface CalculatedModalParams {
  /** The folder of the channel. Absent, it sits at the top of the open project. */
  group?: group.Key;
}

const NAME_INPUT_PROPS: Partial<Input.TextProps> = {
  autoFocus: true,
  level: "h2",
  variant: "text",
  placeholder: "Channel name",
  "aria-label": "Channel name",
};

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

/** @returns the record that gives the expression its project. */
const editorResource = (
  folder?: group.Key | null,
  open?: project.Key,
): resource.ID | undefined => {
  if (folder != null) return group.resourceID(folder);
  return open == null ? undefined : project.resourceID(open);
};

interface UseProjectReturn {
  project?: project.Key;
  /** Whether the project is still unknown. */
  loading: boolean;
}

/** @returns the project that holds the folder, or the open project with no folder. */
const useProject = (
  folder?: group.Key | null,
  open?: project.Key,
): UseProjectReturn => {
  const { data, variant } = Group.useResultAncestors(
    folder == null ? null : { keys: [folder] },
  );
  if (folder == null) return { project: open, loading: false };
  return {
    project: data?.find(({ parent }) => parent?.type === "project")?.parent?.key,
    loading: variant === "loading",
  };
};

const Calculated = ({
  group: initialFolder,
  close,
}: Modals.ContentProps<CalculatedModalParams, void>) => {
  const { capture } = Analytics.use();
  const nameRef = useRef<HTMLInputElement>(null);
  const open = Session.Project.useSelectOptionalSelected();
  const initialValues = { ...Channel.ZERO_CALCULATED_FORM_VALUES, project: open };
  const {
    form,
    variant,
    save,
    status: stat,
  } = Channel.useCalculatedForm({
    query: null,
    initialValues: { ...initialValues, group: initialFolder },
    afterSave: ({ reset, get }) => {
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
  const operationType = Form.useFieldValue(path.operations[0].type, {
    optional: true,
    ctx: form,
  });
  const folder = Form.useFieldValue(path.group, { optional: true, ctx: form });
  const resource = editorResource(folder, open);
  // The language server names the channels that the expression reads as the user types.
  const [typedReads, setTypedReads] = useState<string[] | null>(null);
  const { project, loading: projectLoading } = useProject(folder, open);
  const primaryQuery =
    typedReads == null || projectLoading ? null : readsQuery(typedReads, project);
  // The form keeps a choice that the expression stops reading, as the next edit can
  // read it again. Until then the field shows no choice, and the save names none.
  const primary = Form.useFieldValue(path.primary, { ctx: form });
  const primaryChannel = Channel.useResult(
    primitive.isZero(primary) ? null : { key: primary, includePath: true },
  ).data;
  // Two projects can hold a channel at one path, and a new channel can change projects.
  const primaryElsewhere =
    !projectLoading &&
    primaryChannel?.project != null &&
    primaryChannel.project !== project;
  const primaryUnread =
    typedReads != null &&
    primaryChannel?.path != null &&
    (primaryElsewhere || !typedReads.includes(primaryChannel.path));
  const handleSave = () => {
    form.set(path.primaryUnread, primaryUnread);
    save();
  };
  return (
    <Modal.Frame className={CSS.B("channel", "edit", "calculated")}>
      <Modal.Header icon={<Icon.Channel />}>Channel.Create.Calculated</Modal.Header>
      <Modal.Body justify="start">
        <Form.Form<typeof Channel.calculatedFormSchema> {...form}>
          <Form.TextField
            path={path.name}
            showLabel={false}
            padHelpText={false}
            inputProps={{ ...NAME_INPUT_PROPS, ref: nameRef }}
          />
          <Form.Field path={path.group} label="Folder">
            {({ value, onChange }) => (
              <FolderSelect value={value} onChange={onChange} project={open} />
            )}
          </Form.Field>
          <Form.Field path={path.expression} grow>
            {({ value, onChange }) => (
              <ExpressionEditor
                // The editor reads its resource only on mount.
                key={resource?.key}
                value={value}
                onChange={onChange}
                resource={resource}
                onSemanticTokensChange={(tokens, text) =>
                  setTypedReads(readsOf(tokens, text))
                }
              />
            )}
          </Form.Field>
          <Flex.Box x className={CSS.B("operations")} align="start">
            <Form.Field path={path.operations[0].type} label="Operation">
              {(p) => <SelectOperation {...p} />}
            </Form.Field>
            {resets(operationType) && (
              <>
                <Form.Field
                  path={path.operations[0].duration}
                  label="Window"
                  helpText={WINDOW_HELP}
                  className={CSS.BE("operations", "window")}
                >
                  {(p) => <WindowInput {...p} />}
                </Form.Field>
                <Form.Field
                  path={path.operations[0].reset}
                  label="Reset channel"
                  helpText={RESET_HELP}
                  grow
                >
                  {(p) => <SelectReset {...p} grow />}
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
          <Flex.Box x align="center" gap="small">
            <Input.Switch value={createMore} onChange={setCreateMore} />
            <Text.Text color={9}>Create more</Text.Text>
          </Flex.Box>
          <Flex.Box x align="center">
            <Button.Button
              status={status.keepVariants(variant, "loading")}
              command={Shortcut.SUBMIT_COMMAND}
              shortcut
              variant="filled"
              onClick={handleSave}
            >
              Create
            </Button.Button>
          </Flex.Box>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

export const useCalculatedModal = Modals.create<CalculatedModalParams>(Calculated);
