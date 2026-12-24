import { Action, ActionPanel, Icon, List, LocalStorage } from "@raycast/api";
import {
  EmptyTVs,
  orderedTVs,
  selectionKey,
  tvTitle,
  useRimokon,
  useRimokonAction,
} from "./ui";

export default function Command() {
  const data = useRimokon();
  const { run, busy } = useRimokonAction();
  if (!data.client || !data.tvs.length)
    return <EmptyTVs loading={data.loading} error={data.error} />;
  return (
    <List isLoading={busy} searchBarPlaceholder="Choose the TV for Raycast">
      {orderedTVs(data.tvs, data.tv).map((tv) => (
        <List.Item
          key={tv.name}
          title={tvTitle(tv)}
          subtitle={tv.kind}
          icon={Icon.Monitor}
          accessories={tv.name === data.tv ? [{ text: "Selected" }] : []}
          actions={
            <ActionPanel>
              <Action
                title="Select TV in Raycast"
                onAction={() =>
                  run("Selecting TV", async () => {
                    await LocalStorage.setItem(selectionKey, tv.name);
                    data.setTV(tv.name);
                    return `${tvTitle(tv)} selected in Raycast`;
                  })
                }
              />
            </ActionPanel>
          }
        />
      ))}
    </List>
  );
}
