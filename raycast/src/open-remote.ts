import { open, showToast, Toast, closeMainWindow } from "@raycast/api";
import { openRemote } from "./rimokon";
import { safeMessage } from "./ui";

export default async function Command() {
  try {
    await openRemote(open);
    await closeMainWindow();
  } catch (error) {
    await showToast({
      style: Toast.Style.Failure,
      title: "Could not open Rimokon Remote",
      message: safeMessage(error),
    });
  }
}
