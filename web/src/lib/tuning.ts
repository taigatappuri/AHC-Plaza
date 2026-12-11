import type { WorkerProgressSummary } from './types'

export type TuneParameter = {
  name: string; type: string; current: number; low: number | null; high: number | null;
  step: number | null; log: boolean; enabled: boolean; line: number; start: number; end: number; token: string;
}
export type TuneScan = { hash: string; source: string; parameters: TuneParameter[] }
export type TuneStudy = {
  id: string; status: string; error: string; trials: number; completed: number; failed: number;
  elapsed: number; baseline_run: string; baseline_value: number | null;
  best_run: string; best_value: number | null; best_params: Record<string, number>;
}
export type TuneTrial = { number: number; run_id: string; status: string; params: Record<string, number>; value: number | null; reason: string }
export type TuneTrialProgress = {
  is_baseline: boolean
  trial_number?: number
  run_id: string
  phase: 'preparing' | 'running' | string
  completed_cases: number
  total_cases: number
  workers?: WorkerProgressSummary[]
}
export type TuneEnvironment = { available: boolean; ready: boolean; path: string; python: string; optuna: string; compressed_bytes: number; unpacked_bytes: number }
type TuneStudyRequest = {
  solver: string; input_dir: string; threads: number; timeout_ms: number
  distributed?: boolean; include_local?: boolean; worker_ids?: string[]
}
export type TuneDetail = {
  worker_log: string
  study: TuneStudy
  active: boolean
  can_launch: boolean
  usage_bytes: number
  trial_progress?: TuneTrialProgress | null
  manifest: {
    request: TuneStudyRequest
    parameters: TuneParameter[]
    prepared: { config: { File: { project: { objective: string } } }; inputs: unknown[] }
  }
}
