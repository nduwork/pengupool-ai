/** The clipboard calls a secret clip needs (Electron's clipboard has them). */
export interface Clip {
  writeText(text: string): void;
  readText(): string;
  clear(): void;
}

/** Puts a sign-in token on the clipboard, where any program of this account can read it (pbpaste), and
 * takes it off again: after ms, and when the app quits, unless something else was copied since. One
 * timer: a second copy restarts it, so the first copy's timer can't clear the second early. */
export function secretClip(
  clip: Clip,
  ms = 30_000,
  later: (fn: () => void, ms: number) => unknown = setTimeout,
  cancel: (t: unknown) => void = (t) => clearTimeout(t as ReturnType<typeof setTimeout>),
): { copy(text: string): void; quit(): void } {
  let held = "";
  let timer: unknown;
  const clearIfHeld = (): void => {
    if (held !== "" && clip.readText() === held) clip.clear();
    held = "";
  };
  return {
    copy(text) {
      if (timer !== undefined) cancel(timer);
      held = text;
      clip.writeText(text);
      timer = later(() => {
        timer = undefined;
        clearIfHeld();
      }, ms);
    },
    quit() {
      if (timer !== undefined) cancel(timer);
      timer = undefined;
      clearIfHeld();
    },
  };
}
