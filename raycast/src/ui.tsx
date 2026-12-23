import {
  Action,
  ActionPanel,
  Form,
  Icon,
  List,
  LocalStorage,
  Toast,
  getPreferenceValues,
  openExtensionPreferences,
  showToast,
} from "@raycast/api";
import { useEffect, useRef, useState } from "react";
import {
  RimokonClient,
  RimokonError,
  findRimokon,
  selectedTV,
  type TV,
} from "./rimokon";

export const selectionKey = "selected-tv";

export function safeMessage(error: unknown): string {
  return error instanceof RimokonError
    ? error.message
    : "Rimokon could not complete the request. Check your Rimokon installation.";
}

export function useRimokon(loadScenes = false) {
  const [client, setClient] = useState<RimokonClient>();
  const [tvs, setTVs] = useState<TV[]>([]);
  const [tv, setTV] = useState("");
  const [scenes, setScenes] = useState<string[]>([]);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    let active = true;
    async function load() {
      try {
        const preferences = getPreferenceValues<{ rimokonPath?: string }>();
        const rimokon = new RimokonClient(
          await findRimokon(preferences.rimokonPath),
        );
        const [devices, saved] = await Promise.all([
          rimokon.tvs(),
          LocalStorage.getItem<string>(selectionKey),
        ]);
        const availableScenes = loadScenes ? await rimokon.scenes() : [];
        if (!active) return;
        setClient(rimokon);
        setTVs(devices);
        setTV(selectedTV(devices, saved));
        setScenes(availableScenes);
      } catch (e) {
        if (active) setError(safeMessage(e));
      } finally {
        if (active) setLoading(false);
      }
    }
    void load();
    return () => {
      active = false;
    };
  }, [loadScenes]);
  return { client, tvs, tv, setTV, scenes, error, loading };
}

// One command at a time, even if Return is pressed again while a toast is
// updating. A failed or interrupted command is never retried automatically.
export function useRimokonAction() {
  const inFlight = useRef(false);
  const [busy, setBusy] = useState(false);
  async function run(title: string, perform: () => Promise<string | void>) {
    if (inFlight.current) return;
    inFlight.current = true;
    setBusy(true);
    let toast: Toast | undefined;
    try {
      toast = await showToast({ title, style: Toast.Style.Animated });
      const result = await perform();
      toast.style = Toast.Style.Success;
      toast.title = result || "Rimokon command completed";
    } catch (error) {
      if (toast) {
        toast.style = Toast.Style.Failure;
        toast.title = "Rimokon command failed";
        toast.message = safeMessage(error);
      } else {
        await showToast({
          style: Toast.Style.Failure,
          title: "Rimokon command failed",
          message: safeMessage(error),
        });
      }
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  }
  return { run, busy };
}

export function tvTitle(tv: TV): string {
  return tv.name.replace(/_/g, " ").replace(/\b\w/g, (c) => c.toUpperCase());
}

export function orderedTVs(tvs: TV[], selected: string): TV[] {
  return [...tvs].sort(
    (a, b) => Number(b.name === selected) - Number(a.name === selected),
  );
}

export function EmptyTVs({
  loading,
  error,
}: {
  loading: boolean;
  error: string;
}) {
  return (
    <List isLoading={loading}>
      {!loading && (
        <List.EmptyView
          title={error ? "Rimokon unavailable" : "No TVs configured"}
          description={
            error || "Run rimokon setup in Terminal, then reopen this command."
          }
          icon={Icon.Monitor}
          actions={
            <ActionPanel>
              <Action
                title="Open Extension Preferences"
                onAction={openExtensionPreferences}
              />
            </ActionPanel>
          }
        />
      )}
    </List>
  );
}

export function TVField({
  tvs,
  value,
  onChange,
}: {
  tvs: TV[];
  value: string;
  onChange: (value: string) => void;
}) {
  return (
    <Form.Dropdown id="tv" title="TV" value={value} onChange={onChange}>
      <Form.Dropdown.Item value="" title="Choose a TV" />
      {orderedTVs(tvs, value).map((tv) => (
        <Form.Dropdown.Item
          key={tv.name}
          value={tv.name}
          title={tvTitle(tv)}
          icon={Icon.Monitor}
        />
      ))}
    </Form.Dropdown>
  );
}

export function TVFilter({
  tvs,
  value,
  onChange,
}: {
  tvs: TV[];
  value: string;
  onChange: (value: string) => void;
}) {
  return (
    <List.Dropdown tooltip="Choose a TV" value={value} onChange={onChange}>
      <List.Dropdown.Item value="" title="Choose a TV" />
      {orderedTVs(tvs, value).map((tv) => (
        <List.Dropdown.Item
          key={tv.name}
          value={tv.name}
          title={tvTitle(tv)}
          icon={Icon.Monitor}
        />
      ))}
    </List.Dropdown>
  );
}

export function PowerCommand({ on }: { on: boolean }) {
  const data = useRimokon();
  const { run, busy } = useRimokonAction();
  if (!data.client || !data.tvs.length)
    return <EmptyTVs loading={data.loading} error={data.error} />;
  const rimokon = data.client;
  const title = on ? "Turn TV on" : "Turn TV off";
  return (
    <List isLoading={busy} searchBarPlaceholder="Choose a TV">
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
                title={title}
                icon={Icon.Power}
                onAction={() =>
                  run(title, async () => {
                    await rimokon.power(tv.name, on);
                    return `${tvTitle(tv)}: power ${on ? "on" : "off"} requested`;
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
