import { Action, ActionPanel, Form, Icon } from "@raycast/api";
import { EmptyTVs, TVField, useRimokon, useRimokonAction } from "./ui";

export default function Command() {
  const data = useRimokon();
  const { run, busy } = useRimokonAction();
  if (!data.client || !data.tvs.length)
    return <EmptyTVs loading={data.loading} error={data.error} />;
  const rimokon = data.client;
  return (
    <Form
      isLoading={busy}
      actions={
        <ActionPanel>
          <Action.SubmitForm
            title="Cast Files"
            icon={Icon.Play}
            onSubmit={({ tv, files }: { tv: string; files: string[] }) =>
              run("Starting cast", async () => {
                await rimokon.cast(tv, files);
                return "Cast requested";
              })
            }
          />
        </ActionPanel>
      }
    >
      <TVField tvs={data.tvs} value={data.tv} onChange={data.setTV} />
      <Form.FilePicker
        id="files"
        title="Video files"
        allowMultipleSelection
        canChooseFiles
        canChooseDirectories={false}
      />
    </Form>
  );
}
