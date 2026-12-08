/** The clipboard calls copySecret needs (Electron's clipboard has them). */
export interface Clip {
  writeText(text: string): void;
  readText(): string;
  clear(): void;
}

/** Copies a sign-in token. Any program of this account can read the clipboard (pbpaste), so it is
 * cleared after ms unless something else was copied since. */
export function copySecret(clip: Clip, text: string, ms = 30_000, later: (fn: () => void, ms: number) => unknown = setTimeout): void {
  clip.writeText(text);
  later(() => {
    if (clip.readText() === text) clip.clear();
  }, ms);
}
