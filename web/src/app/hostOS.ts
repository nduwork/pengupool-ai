import { useEffect, useState } from "react";

import { useApp } from "./ctx";

let asked: Promise<string> | null = null;

/** The host's OS as settings.get reports it ("darwin", "linux"), asked once per page; "" until known. */
export function useHostOS(): string {
  const app = useApp();
  const [os, setOS] = useState("");
  useEffect(() => {
    asked ??= app.conn.request<{ os?: string }>("settings.get").then(
      (r) => r?.os ?? "",
      () => "",
    );
    void asked.then(setOS);
  }, []);
  return os;
}

/** Whether a macOS-only action (Open in Terminal, Move to Trash) is offered: on a Mac host, or while the host's OS isn't known yet. */
export const macActions = (os: string): boolean => os === "" || os === "darwin";
