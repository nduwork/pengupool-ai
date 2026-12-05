import { useApp } from "./ctx";

/** The capability a host on macOS adds to hello.ok (protocol.CapHostMacOS). */
export const HOST_MACOS = "host.macos";

/**
 * Whether a macOS-only action (Open in Terminal, Move to Trash, Reveal) is offered: only when the
 * connected host said in hello.ok that it runs on macOS. Read from the connection each render, never
 * asked or cached, so a page opened before the socket was up still learns it once connected.
 */
export const isMacHost = (capabilities: readonly string[] | undefined): boolean => capabilities?.includes(HOST_MACOS) === true;

export function useHostIsMac(): boolean {
  return isMacHost(useApp().conn.status.capabilities);
}
