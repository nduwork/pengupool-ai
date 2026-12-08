/** The host's token in a browser: the `#token=` of the link the host printed, kept for this tab. */
export function readToken(loc: Pick<Location, "hash" | "search" | "pathname"> = window.location): string {
  try {
    const hash = loc.hash.startsWith("#") ? loc.hash.slice(1) : "";
    const token = new URLSearchParams(hash).get("token") ?? new URLSearchParams(loc.search).get("token");
    if (token !== null && token !== "") {
      sessionStorage.setItem("pengupool.token", token);
      // Off the address bar and history: a previewed page's frame inherits this URL as its base.
      history.replaceState(null, "", loc.pathname);
      return token;
    }
    return sessionStorage.getItem("pengupool.token") ?? "";
  } catch {
    return "";
  }
}

/** What the sign-in page was given: a bare token, or the whole signed-in link the host printed. */
export function tokenFromPaste(text: string): string {
  const s = text.trim();
  const at = s.search(/[#?&]token=/);
  if (at < 0) return s;
  const raw = s.slice(at + "?token=".length).split(/[&#\s]/)[0];
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw; // a broken % escape: the host will refuse it, the page mustn't break on it
  }
}

/** Keeps a token typed on the sign-in page for this tab, as readToken does for a link's. */
export function saveToken(token: string): void {
  try {
    sessionStorage.setItem("pengupool.token", token);
  } catch {
    // Storage blocked: the tab still signs in, until it reloads.
  }
}

/** Copy sign-in link is offered only in the desktop app's window on this machine: there the main
 * process holds this host's own loopback address. In an SSH host's window that address is this
 * machine's forward, and in a browser it is whatever port the browser came in on (an ssh -L forward,
 * say), so a link built there could send a remote host's token to another port on that host. */
export function offersSignInLink(bridge: { environment: unknown; copySignIn?: unknown } | undefined): boolean {
  return bridge !== undefined && bridge.environment === null && bridge.copySignIn !== undefined;
}
