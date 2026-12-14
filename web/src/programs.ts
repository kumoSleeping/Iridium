import { get } from "./api/client";
import type { Agent } from "./api/types.gen";

export type Action = "check" | "install" | "upgrade" | "reinstall" | "uninstall";
export interface Program {
  agent: Agent;
  source: string;
  path?: string;
  version?: string;
  latest?: string;
  actions: Action[] | null;
  running?: Action | "detect";
  idle: number;
  busy: number;
  changed?: number;
  error?: string;
  log?: ("registry" | "preflight" | "execute" | "verify" | "done" | "failed")[];
}

export const programsPath = "/v1/internal/harness";
export const programsQ = { queryKey: ["harness"], staleTime: 5000, queryFn: () => get<Program[]>(programsPath) };
