export type Tab = 'overview' | 'tuning' | 'input' | 'detail' | 'compare' | 'workers' | 'settings'

export type InputGenerator = {
  name: string
  dir: string
  source: string
}

export type InputParameter = {
  name: string
  constraint: string
}

export type InputGenerateRequest = {
  generator_dir: string
  generator: string
  case_count: number
  seed_start: number
  input_directory: string
  overwrite: boolean
  parameters: InputParameter[]
}

export type InputGenerateResult = {
  output_dir: string
  case_count: number
}

export type RunStatistics = {
  excluded_statuses?: string[]
  case_count: number
  average_score: number
  min_score: number
  q1_score: number
  median_score: number
  q3_score: number
  max_score: number
  variance_score: number
  stddev_score: number
  average_execution_time_ns: number
  max_execution_time_ns: number
}

export type Run = {
  id: string
  run_number: number
  solver_path: string
  input_dir: string
  status: string
  comment: string
  created_at: string
  source_hash?: string
} & Partial<RunStatistics>

export type CaseResult = {
  input_case_id: string
  seed: number
  score: number
  execution_time_ns: number
  status: string
  worker_name?: string
  worker_id?: string
}

export type ConfigData = {
  project: {
    problem: string
    objective: 'max' | 'min'
  }
  paths: {
    solver_dir: string
    tools_dir: string
  }
  execution: {
    default_input_dir: string
    threads: number
    timeout_ms: number
  }
  pahcer: {
    setting_file: string
  }
  score: {
    invalid_score: number
    include_invalid_cases: boolean
  }
  statistics: {
    confidence_level: number
    bootstrap_iterations: number
  }
  tuning: {
    source_target: string
  }
  input_format: {
    variables: InputVariable[]
    features: InputFeatureConfig[]
  }
}

export type InputVariable = {
  name: string
  line: number
  column: number
}

export type InputFeatureConfig = {
  name: string
  source: string
  timeout_ms: number
}

export type InputFeatureDefinition = {
  name: string
  kind: 'position' | 'cpp'
  line?: number
  column?: number
  source?: string
}

export type FeatureCaseValues = {
  input_case_id: string
  values: Record<string, number>
}

export type FeatureData = {
  features: InputFeatureDefinition[]
  cases: FeatureCaseValues[]
}

export type FeatureConditionOperator = '<' | '<=' | '=' | '!=' | '>=' | '>'

export type FeatureCondition = {
  feature: string
  operator: FeatureConditionOperator
  value: number
}

export type DraftCondition = Omit<FeatureCondition, 'value'> & { id: number; value?: number }

export type ComparisonFilter = {
  active: boolean
  conditions: FeatureCondition[]
  original_case_count: number
  matched_case_count: number
}

export type ComparisonPair = {
  input_case_id: string
  a: number
  b: number
  difference: number
}

export type ComparisonWorkerSummary = {
  mismatched_case_count: number
  workers_a: Record<string, number>
  workers_b: Record<string, number>
}

export type Comparison = {
  run_a: string
  run_b: string
  case_count: number
  mean_a: number
  mean_b: number
  mean_improvement: number
  improvement_rate: number
  statistical_method: 'paired_bootstrap_t'
  inference_available: boolean
  inference_note?: string
  p_value: number | null
  confidence_level: number
  confidence_low: number | null
  confidence_high: number | null
  significant: boolean
  filter: ComparisonFilter
  worker_comparison?: ComparisonWorkerSummary
  pairs: ComparisonPair[]
}

export type WorkersGlobalSettings = {
  default_schedule_mode: 'deterministic' | 'dynamic'
  include_local: boolean
  time_scaling: boolean
  local_threads: number
  local_benchmark_score: number
  local_benchmark_at: string
}

export type WorkerNode = {
  id: string
  name: string
  url: string
  has_token: boolean
  threads: number
  enabled: boolean
  group: string
  speed_factor: number
  speed_factor_mode: 'auto' | 'manual'
  benchmark_score: number
  benchmark_threads: number
  benchmark_at: string
  ssh_host: string
  ssh_port: number
  ssh_user: string
  ssh_key_path: string
  deploy_mode: string
  container_name: string
}

export type WorkerHealth = {
  status: string
  version: string
  hostname: string
  os: string
  arch: string
  num_cpu: number
  default_threads: number
  has_pahcer: boolean
  pahcer_version?: string
  has_gxx: boolean
  compiler_version?: string
  has_cargo: boolean
  active_runs: number
  cache_bytes: number
}

export type WorkersState = {
  settings: WorkersGlobalSettings
  workers: WorkerNode[]
  local_cpu: number
}

export type DiscoveredPeer = {
  source: string
  name: string
  host: string
  ip: string
  os: string
  online: boolean
  dns_name?: string
}

export type WorkerActionJob = {
  id: string
  kind: 'setup' | 'uninstall'
  status: 'running' | 'needs_ssh_password' | 'needs_sudo_password' | 'succeeded' | 'failed' | 'cancelled'
  prompt?: string
  logs: string[]
  error?: string
  node?: WorkerNode | null
}

export type WorkerProgressSummary = {
  id: string
  name: string
  is_local: boolean
  threads: number
  speed_factor: number
  time_scale: number
  assigned_cases: number
  completed_cases: number
  status: string
  error?: string
}

export type RunProgress = {
  total_cases: number
  completed_cases: number
  schedule_mode: string
  time_scaling: boolean
  workers: WorkerProgressSummary[]
  warnings?: string[]
}

export type TabDefinition = {
  id: Tab
  label: string
  hint: string
}
