import { Action, ActionPanel, Icon, List } from "@raycast/api";
import { EmptyTVs, TVFilter, useRimokon, useRimokonAction } from "./ui";

export default function Command() {
  const data = useRimokon(true);
  const { run, busy } = useRimokonAction();
  if (!data.client || !data.tvs.length)
    return <EmptyTVs loading={data.loading} error={data.error} />;
  const rimokon = data.client;
  return (
    <List
      isLoading={busy}
      searchBarAccessory={
        <TVFilter tvs={data.tvs} value={data.tv} onChange={data.setTV} />
      }
      searchBarPlaceholder="Find a scene"
    >
      <List.EmptyView
        title="No scenes available"
        description="Create a scene in Rimokon's scenes folder. Use a simple name that does not conflict with a command."
        icon={Icon.Play}
      />
      <List.Section
        title="Selected TV for lines that don't name a TV"
        subtitle="Cast controls use the current player. CAST_HOST can redirect play."
      >
        {data.scenes.map((scene) => (
          <List.Item
            key={scene}
            title={scene}
            icon={Icon.Play}
            actions={
              <ActionPanel>
                <Action
                  title="Run Scene"
                  onAction={() =>
                    run("Running scene", async () => {
                      await rimokon.runScene(data.tv, scene);
                      return "Scene completed";
                    })
                  }
                />
              </ActionPanel>
            }
          />
        ))}
      </List.Section>
    </List>
  );
}
