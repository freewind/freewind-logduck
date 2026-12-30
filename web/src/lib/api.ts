export type LogLevel = "debug" | "info" | "warn" | "error";

export type LogImage = {
  id: string;
  url: string;
  mime_type: string;
  size_bytes: number;
};

export type LogItem = {
  id: number;
  app: string;
  version: string;
  platform: string;
  device_id: string;
  level: LogLevel;
  tag: string;
  message: string;
  stack: string;
  duration_ms?: number;
  trace_id: string;
  extra: unknown;
  images?: LogImage[];
  timestamp: number;
  received_at: number;
};

export type LogInput = {
  app: string;
  level: LogLevel;
  message: string;
  version?: string;
  platform?: string;
  device_id?: string;
  tag?: string;
  stack?: string;
  duration_ms?: number;
  trace_id?: string;
  extra?: unknown;
  images?: string[];
  timestamp?: number;
};

export type LogListResponse = {
  items: LogItem[];
  total: number;
  limit: number;
  offset: number;
};

export type Liveness = "online" | "stale" | "offline";
export type HealthStatus = "ok" | "degraded" | "error";

export type HeartbeatItem = {
  app: string;
  instance_id: string;
  version: string;
  platform: string;
  host: string;
  status: HealthStatus;
  interval_sec: number;
  uptime_sec: number | null;
  message: string;
  metrics: unknown;
  last_seen_at: number;
  silent_ms: number;
  state: Liveness;
};

export type HeartbeatListResponse = {
  items: HeartbeatItem[];
  total: number;
  generated_at: number;
};

export type LastErrorSummary = {
  id: number;
  message: string;
  tag: string;
  version: string;
  platform: string;
  trace_id: string;
  timestamp: number;
};

export type AppOverview = {
  app: string;
  instances_total: number;
  instances_online: number;
  errors_1h: number;
  warns_1h: number;
  errors_24h: number;
  warns_24h: number;
  latest_version: string;
  last_log_at: number | null;
  last_error: LastErrorSummary | null;
};

export type OverviewResponse = {
  generated_at: number;
  apps: AppOverview[];
};

export type MetaResponse = {
  apps: string[];
  versions: string[];
  platforms: string[];
  tags: string[];
};

export type CleanupSettings = {
  retain_info_days: number;
  retain_error_days: number;
  cleanup_interval_minutes: number;
};

export type CleanupResult = {
  info_deleted: number;
  error_deleted: number;
  orphan_images_deleted: number;
  ran_at: number;
};

export type SettingsResponse = CleanupSettings & {
  images_dir: string;
  images_disk_free_gb: number;
  images_count: number;
  images_size_mb: number;
  last_cleanup: CleanupResult | null;
};

export type LogQuery = {
  app?: string;
  version?: string;
  platform?: string;
  device_id?: string;
  level?: string;
  tag?: string;
  trace_id?: string;
  q?: string;
  from?: number;
  to?: number;
  has_images?: boolean;
  limit?: number;
  offset?: number;
};

function buildQuery(params: Record<string, string | number | boolean | undefined>) {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === "" || value === null || value === false) continue;
    search.set(key, String(value));
  }
  const text = search.toString();
  return text ? `?${text}` : "";
}

async function request<T>(url: string, init?: RequestInit): Promise<T> {
  const isFormData = init?.body instanceof FormData;
  const res = await fetch(url, {
    headers: init?.body && !isFormData ? { "Content-Type": "application/json" } : undefined,
    ...init,
  });
  if (!res.ok) {
    let message = `${res.status} ${res.statusText}`;
    try {
      const data = (await res.json()) as { error?: string };
      if (data.error) message = data.error;
    } catch {
      // 非 JSON 错误响应保留状态码文本
    }
    throw new Error(message);
  }
  return (await res.json()) as T;
}

export function fetchLogs(query: LogQuery) {
  return request<LogListResponse>(`/api/logs${buildQuery({ ...query })}`);
}

export function createLog(payload: LogInput) {
  return request<{ inserted: number }>("/api/logs", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export function uploadImage(file: File) {
  const form = new FormData();
  form.append("file", file);
  return request<LogImage>("/api/images", {
    method: "POST",
    body: form,
  });
}

export function deleteLog(id: number) {
  return request<{ deleted: number }>(`/api/logs/${id}`, { method: "DELETE" });
}

export function deleteLogsByFilter(query: LogQuery) {
  const { limit: _limit, offset: _offset, ...filters } = query;
  return request<{ deleted: number }>(`/api/logs${buildQuery({ ...filters })}`, { method: "DELETE" });
}

export function fetchHeartbeats(params: { app?: string; status?: string; health?: string }) {
  return request<HeartbeatListResponse>(`/api/heartbeats${buildQuery({ ...params })}`);
}

export function deleteHeartbeat(app: string, instanceId: string) {
  return request<{ deleted: number }>(
    `/api/heartbeats/${encodeURIComponent(app)}/${encodeURIComponent(instanceId)}`,
    { method: "DELETE" },
  );
}

export function fetchOverview() {
  return request<OverviewResponse>("/api/overview");
}

export function fetchMeta() {
  return request<MetaResponse>("/api/meta");
}

export function fetchSettings() {
  return request<SettingsResponse>("/api/settings");
}

export function updateSettings(payload: CleanupSettings) {
  return request<SettingsResponse>("/api/settings", {
    method: "PUT",
    body: JSON.stringify(payload),
  });
}

export function runCleanupNow() {
  return request<CleanupResult>("/api/cleanup", {
    method: "POST",
  });
}

export function fetchOpenAPISpec() {
  return request<unknown>("/openapi.json");
}
