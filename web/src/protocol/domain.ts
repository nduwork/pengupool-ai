// Pool state as internal/protocol/domain.go sends it in state.snapshot / state.delta.

export interface Repo {
  id: string;
  name: string;
  path: string;
  kind: string;
  url?: string;
  git: boolean;
  node_id?: string;
  created_at: string;
}

export interface SkillFile {
  name: string;
  description?: string;
  license?: string;
  compatibility?: string;
  allowed_tools?: string;
  metadata?: Record<string, string>;
  digest: string;
  problem?: string;
}

/** A public repository a helper was adapted from. */
export interface Credit {
  name: string;
  url: string;
}

export interface Skill {
  id: string;
  name: string;
  path: string;
  method?: string;
  description?: string;
  capabilities?: string[];
  /** Preferred agent. */
  harness?: string;
  /** Agents it can only run on; empty: any. */
  requires?: string[];
  source: string;
  commit?: string;
  files?: SkillFile[];
  profiles?: string[];
  /** Listed in the map's Helper pool. */
  on_map?: boolean;
  key?: string;
  /** Helper group on the Helpers page; empty: ungrouped. */
  group?: string;
  /** Sources it was adapted from. Display only. */
  credits?: Credit[];
  created_at: string;
}

export interface Task {
  id: string;
  title: string;
  objective: string;
  repo_id: string;
  harness: string;
  capabilities?: string[];
  state: string;
  team_id?: string;
  failure?: string;
  created_at: string;
  updated_at: string;
}

export interface ProposedMember {
  skill_id?: string;
  name: string;
  role: string;
  assignment: string;
  coordinator?: boolean;
  model?: string;
  /** Empty: the team's default agent. */
  harness?: string;
}

export interface Proposal {
  id: string;
  task_id: string;
  version: number;
  members: ProposedMember[];
  provider: string;
  model?: string;
  confidence: number;
  fallback?: boolean;
  warnings?: string[];
  gaps?: string[];
  created_at: string;
}

export interface Member {
  session_id: string;
  name: string;
  role: string;
  skill_id?: string;
  /** A builder's repository (empty: the team's). */
  repo_id?: string;
  assignment?: string;
  worktree?: string;
  branch?: string;
  base_commit?: string;
  coordinator?: boolean;
  state: string;
  parent?: string;
  /** Its worktree is the folder the owner picked: PenguPool never removes it. */
  owner_folder?: boolean;
}

export interface Team {
  id: string;
  name: string;
  task_id?: string;
  repo_id?: string;
  /** Further repositories the team works in (its builders). */
  repos?: string[];
  harness: string;
  /** The team's job; it evolves, edited in place (a direction change). */
  goal?: string;
  /** What each member session spent while on the team, in USD, as its harness reports it. */
  cost_by?: Record<string, number>;
  /** The owner's budget for the team's job; unset: the app shows an estimate. */
  budget_usd?: number;
  members: Member[];
  state: string;
  ios_access: boolean;
  /** True: the lead may not decide members' waiting items from the owner's Compass (default: it may). */
  no_lead_compass?: boolean;
  created_at: string;
}

export interface FormationChange {
  op: "add" | "remove";
  skill_id?: string;
  repo_id?: string;
  session_id?: string;
  assignment?: string;
  reason?: string;
  /** The member who asked; empty: the owner. */
  requested_by?: string;
  /** add: the agent to run it on, and its model; empty: the defaults. */
  harness?: string;
  model?: string;
  /** add, a helper: the member it goes under; empty: the main member. */
  parent?: string;
  /** add, a builder: the folder the owner picked (an existing linked worktree), or a new worktree the
   *  owner makes while adding it (branch, new_branch, from). PenguPool never picks one itself. */
  folder?: string;
  branch?: string;
  new_branch?: boolean;
  from?: string;
}

export interface Approval {
  id: string;
  /** launch | formation | permission | ask */
  kind: string;
  team_id?: string;
  change?: FormationChange;
  task_id?: string;
  version?: number;
  session_id?: string;
  tool?: string;
  detail?: string;
  /** An agent's ask: its choices, and the owner's answer (one of them or their own words). */
  options?: string[];
  answer?: string;
  answered_by?: string;
  /** Answered "owner via <session>": the owner's own prompt in that session, clipped and redacted. */
  owner_words?: string;
  /** Decided per Compass: the line it followed (then answered_by is "lead per Compass line <uid>"). */
  line_uid?: string;
  /** The owner called this per-Compass answer wrong. */
  wrong?: boolean;
  state: string;
  created_at: string;
  expires_at?: string;
}

/** A lead's per-Compass decision of a member's waiting item (answer.per_compass), newest first. */
export interface PerCompass {
  /** The ask id, or "checkin:<gate id>". */
  item: string;
  team_id: string;
  /** The member who waited. */
  session_id: string;
  /** The lead's session id. */
  lead: string;
  question: string;
  outcome: "answered" | "refused";
  /** The answer given, "proceed" for a check-in, or the refusal reason. */
  detail: string;
  line_uid?: string;
  version: string;
  at: string;
}

export interface TeamMessage {
  id: string;
  team_id: string;
  from: string;
  to: string;
  text: string;
  /** queued | delivered | failed */
  state: string;
  reason?: string;
  at: string;
  /** host | native (Claude's own SendMessage) | channel; absent: host. */
  via?: string;
  /** tell | ask | done | blocked; absent: tell. */
  type?: string;
  /** The ask this answers. */
  reply_to?: string;
  /** An ask that waited too long went to triage, then to the owner's Needs you. */
  escalated_at?: string;
  /** An ask the owner or triage closed without the recipient's answer. */
  settled_at?: string;
  /** When it reached the recipient; records from before 0.9.23 have none. */
  delivered_at?: string;
  /** The triage model's check of a task a parent sent a child. */
  triage?: Triage;
}

/** The record of the triage model's pick for one task send. */
export interface Triage {
  /** The triage model's kind: jev or ollama. */
  provider: string;
  model?: string;
  /** The recipient the sender named. */
  named?: string;
  /** The member triage picked. */
  pick?: string;
  /** A calibrated model's probability for its pick. */
  probability?: number;
  /** agreed | rerouted (delivered to triage's pick) | unsure (a calibrated pick below the route threshold: sent as addressed) | overridden (the sender kept its own pick) | unavailable (no usable answer: sent as addressed) */
  outcome: string;
  override?: string;
  cause?: string;
  latency_ms: number;
}

export interface NodeView {
  id: string;
  name: string;
  kind: string;
  address?: string;
  status: string;
  reason?: string;
  hub?: string;
  auth?: "key" | "password";
  identity_file?: string;
  saved_password?: boolean;
  version?: string;
  outdated?: boolean;
  /** The host daemon holds this SSH host's owner token, pasted by the owner (in memory only). */
  signed_in?: boolean;
}

export interface Domain {
  repos: Repo[];
  skills: Skill[];
  tasks: Task[];
  proposals: Proposal[];
  teams: Team[];
  approvals: Approval[];
  messages: TeamMessage[];
  nodes: NodeView[];
  /** A newer PenguPool release, when the host's update check found one. */
  update?: Update;
}

/** The host's update check (update.check): the newest release and whether it is newer. */
export interface Update {
  current: string;
  latest?: string;
  tag?: string;
  newer: boolean;
  url?: string;
  /** Release notes, plain text, at most 2 KB. */
  notes?: string;
  asset?: string;
  /** A Linux host: the command that installs the release (no self-update). */
  install?: string;
  error?: string;
}

export const EMPTY_DOMAIN: Domain = {
  repos: [],
  skills: [],
  tasks: [],
  proposals: [],
  teams: [],
  approvals: [],
  messages: [],
  nodes: [],
};

/** One entry of a helper's journal (host `experience.list`; `body` only from `experience.get`). */
export interface JournalEntry {
  id: number;
  helper: string;
  at: string;
  title: string;
  body?: string;
}

