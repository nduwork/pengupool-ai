import { useRef, useState, type ReactElement, type ReactNode } from "react";

import { cn } from "../../lib/utils";
import { Button } from "./button";

/** How long after arming a second click is still taken as part of the first gesture. */
export const ARM_GUARD_MS = 400;

/** Whether a click on an armed confirm acts: only a click of its own, never the second half of a
 *  double-click (detail > 1) nor one within ARM_GUARD_MS of arming, since the armed button appears
 *  under the pointer where the first click landed. */
export function confirmCounts(detail: number, armedAt: number, now: number): boolean {
  return detail <= 1 && now - armedAt >= ARM_GUARD_MS;
}

/** A destructive action that asks first: the first click arms it, a separate second click acts.
 *  Escape, or focus leaving it, disarms. While armed it carries data-armed, so the Sheet it sits in
 *  keeps Escape for it instead of closing (Radix hears Escape before React does). */
export function ConfirmButton({
  idle,
  idleLabel,
  armed: armedText,
  busy,
  disabled,
  onConfirm,
  idleClassName,
}: {
  idle: ReactNode; // what the button shows before it is armed (a word, or an icon)
  idleLabel: string; // its accessible name, which should end in "…": it asks before acting
  armed: string; // the armed button's text
  busy?: string; // text while onConfirm runs
  disabled?: boolean;
  onConfirm: () => void | Promise<void>;
  idleClassName?: string;
}): ReactElement {
  const [armed, setArmed] = useState(false);
  const [running, setRunning] = useState(false);
  const armedAt = useRef(0);
  if (!armed) {
    return (
      <button
        type="button"
        aria-label={idleLabel}
        title={idleLabel}
        disabled={disabled === true || running}
        className={cn("whitespace-nowrap", idleClassName)}
        onClick={() => {
          armedAt.current = Date.now();
          setArmed(true);
        }}
      >
        {running && busy !== undefined ? busy : idle}
      </button>
    );
  }
  return (
    <Button
      size="sm"
      variant="danger"
      data-armed=""
      autoFocus
      disabled={disabled === true || running}
      onBlur={() => setArmed(false)}
      onKeyDown={(e) => e.key === "Escape" && setArmed(false)}
      onClick={async (e) => {
        if (!confirmCounts(e.detail, armedAt.current, Date.now())) return;
        setRunning(true);
        setArmed(false);
        try {
          await onConfirm();
        } finally {
          setRunning(false);
        }
      }}
    >
      {armedText}
    </Button>
  );
}
