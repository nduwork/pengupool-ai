import type { Nav } from "../app/ctx";

/** What the owner has set up, as far as the host says. */
export interface Setup {
  /** Where Git is ("Installed", or "Not checked" when the check failed); "" when it is missing. */
  git: string;
  /** The host is a Mac, where Git comes with Apple's Command Line Tools and its own install dialog. */
  mac: boolean;
  /** The first ready agent and its version ("Claude Code 2.1.4"); "" when none is installed. */
  agent: string;
  /** The model used for triage (it passed its check before Use); "" when none is. */
  decision: string;
  /** The Agent permissions choice: "" not decided yet, "allowed" or "off". */
  permissions: string;
  /** The GitHub account signed in ("" none; null while gh answers, which can take a while), and whether
   * the GitHub CLI is installed at all. */
  github: string | null;
  ghCli: boolean;
}

export interface Step {
  id: string;
  label: string;
  done: boolean;
  /** Done: the current value. Not done: why it matters. */
  detail: string;
  /** The action's label when not done. */
  action: string;
  /** Where it is done: a page, and a Settings section. */
  nav: Nav;
  section?: string;
}

export const stepsOf = (s: Setup): Step[] => [
  {
    id: "git",
    label: "Git",
    done: s.git !== "",
    // Said before macOS's own dialog appears, so it isn't a surprise.
    detail: s.git !== "" ? s.git : s.mac ? "macOS will ask to install its Command Line Tools" : "Not installed",
    action: "Set up",
    nav: "settings",
    section: "agents",
  },
  { id: "agent", label: "Agent", done: s.agent !== "", detail: s.agent !== "" ? s.agent : "No agent installed", action: "Set up", nav: "settings", section: "agents" },
  { id: "decision", label: "Decision model", done: s.decision !== "", detail: s.decision !== "" ? s.decision : "Required for memory and triage", action: "Set up", nav: "settings", section: "models" },
  {
    id: "permissions",
    label: "Agent permissions",
    done: s.permissions !== "",
    detail: s.permissions === "allowed" ? "Allowed" : s.permissions === "off" ? "Asking each time" : "Not decided",
    action: "Decide",
    nav: "settings",
    section: "agents",
  },
  {
    id: "github",
    label: "GitHub",
    done: s.github !== null && s.github !== "",
    detail: s.github === null ? "Checking…" : s.github !== "" ? s.github : s.ghCli ? "For clones, pull requests, sync and updates" : "Install the GitHub CLI, then sign in",
    action: s.ghCli ? "Sign in" : "Set up",
    nav: "settings",
    section: "github",
  },
];
