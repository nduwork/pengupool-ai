import { useEffect, useState, type FormEvent, type ReactElement } from "react";

import { Button } from "../components/ui/button";
import { Input } from "../components/ui/controls";
import { tokenFromPaste } from "../client/token";
import { Mascot } from "./Mascot";

const CODE = "rounded bg-muted px-1.5 py-0.5 font-mono";

/** The browser's sign-in, shown when the page has no token or the host refused it (a restarted host
 * issues a new one). The token, or the whole link `pengupool-ai serve` printed, is pasted here: never
 * put in a link, so it stays out of the browser's history. */
export function Login({ stale, refusals, onSignIn }: { stale: boolean; refusals: number; onSignIn: (token: string) => void }): ReactElement {
  const [text, setText] = useState("");
  const [pending, setPending] = useState(false); // a try the host hasn't answered: no alert meanwhile
  const [tried, setTried] = useState(false); // a token pasted here, not one the tab kept from before
  useEffect(() => setPending(false), [refusals]);
  useEffect(() => {
    const before = document.title;
    document.title = "Sign in · PenguPool";
    return () => {
      document.title = before;
    };
  }, []);
  const submit = (e: FormEvent): void => {
    e.preventDefault();
    const token = tokenFromPaste(text);
    if (token === "") return;
    setPending(true);
    setTried(true);
    onSignIn(token);
  };
  return (
    <main className="flex min-h-screen items-center justify-center bg-background px-4">
      <form onSubmit={submit} className="flex w-full max-w-sm flex-col gap-4 rounded-lg border border-border bg-raised p-6">
        <h1 className="flex items-center gap-2 text-title font-semibold">
          <Mascot className="size-6" />
          Sign in to PenguPool
        </h1>
        <p id="login-help" className="text-body text-muted-foreground">
          Paste the token <code className={CODE}>pengupool-ai serve</code> printed, or the whole link. In the PenguPool app: Settings › SSH hosts › This window in a browser › Copy token.
        </p>
        {stale && !pending ? (
          <p key={refusals} id="login-error" role="alert" className="text-body text-danger">
            {tried
              ? "That token doesn’t sign in. Check it was copied whole; the host also issues a new one each time it starts."
              : "This tab’s sign-in no longer works: the host issues a new token each time it starts. Paste the new one."}
          </p>
        ) : null}
        <label className="flex flex-col gap-1 text-label">
          Token
          {/* A one-time code to password managers: the token changes every start, so it is never worth saving. */}
          <Input
            type="password"
            autoComplete="one-time-code"
            spellCheck={false}
            autoFocus
            value={text}
            aria-invalid={stale && !pending}
            aria-describedby={stale && !pending ? "login-error login-help" : "login-help"}
            onChange={(e) => setText(e.target.value)}
          />
        </label>
        <Button type="submit" variant="default" disabled={tokenFromPaste(text) === ""}>
          Sign in
        </Button>
      </form>
    </main>
  );
}
