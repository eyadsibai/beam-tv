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
            title="Set Volume"
            icon={Icon.SpeakerUp}
            onSubmit={({ tv, level }: { tv: string; level: string }) =>
              run("Setting volume", () => rimokon.volume(tv, level))
            }
          />
          <Action.SubmitForm
            title="Volume up"
            icon={Icon.SpeakerUp}
            onSubmit={({ tv }: { tv: string }) =>
              run("Increasing volume", () => rimokon.volume(tv, "up"))
            }
          />
          <Action.SubmitForm
            title="Volume Down"
            icon={Icon.SpeakerDown}
            onSubmit={({ tv }: { tv: string }) =>
              run("Decreasing volume", () => rimokon.volume(tv, "down"))
            }
          />
          <Action.SubmitForm
            title="Mute"
            icon={Icon.SpeakerOff}
            onSubmit={({ tv }: { tv: string }) =>
              run("Muting", () => rimokon.mute(tv, true))
            }
          />
          <Action.SubmitForm
            title="Unmute"
            icon={Icon.Speaker}
            onSubmit={({ tv }: { tv: string }) =>
              run("Unmuting", () => rimokon.mute(tv, false))
            }
          />
          <Action.SubmitForm
            title="Read Current Volume"
            onSubmit={({ tv }: { tv: string }) =>
              run(
                "Reading volume",
                async () => `Volume: ${await rimokon.volume(tv)}`,
              )
            }
          />
        </ActionPanel>
      }
    >
      <TVField tvs={data.tvs} value={data.tv} onChange={data.setTV} />
      <Form.TextField id="level" title="Volume" placeholder="0–100" />
      <Form.Description text="Volume goes to the TV or its linked speaker, as in Rimokon. Open Actions for volume up, down, mute, and unmute." />
    </Form>
  );
}
