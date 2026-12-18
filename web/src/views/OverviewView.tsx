import { AlertCircle, HeartPulse, RefreshCw, ScrollText } from "lucide-react";
import { useCallback, useEffect, useState } from "react";
import { LivenessBadge } from "@/components/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader } from "@/components/ui/card";
import { fetchOverview, type AppOverview, type LogQuery } from "@/lib/api";
import { formatAgo, formatDateTime } from "@/lib/format";

function CountTile({
  label,
  count,
  tone,
  onClick,
}: {
  label: string;
  count: number;
  tone: "danger" | "warning";
  onClick: () => void;
}) {
  const active = count > 0;
  const color =
    tone === "danger"
      ? active
        ? "text-red-600"
        : "text-muted-foreground"
      : active
        ? "text-amber-600"
        : "text-muted-foreground";
  return (
    <button
      type="button"
      onClick={onClick}
      className="flex flex-col items-start rounded-md border px-2.5 py-1.5 text-left transition-colors hover:bg-accent"
    >
      <span className="text-[11px] text-muted-foreground">{label}</span>
      <span className={`text-lg font-semibold leading-none ${color}`}>{count}</span>
    </button>
  );
}

export function OverviewView({
  onOpenLogs,
  onOpenHeartbeats,
}: {
  onOpenLogs: (seed: Partial<LogQuery>) => void;
  onOpenHeartbeats: (seed: { app?: string }) => void;
}) {
  const [apps, setApps] = useState<AppOverview[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const data = await fetchOverview();
      setApps(data.apps);
      setError(null);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => void load(), 10_000);
    return () => window.clearInterval(timer);
  }, [load]);

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <h2 className="text-lg font-semibold">总览</h2>
        <Button variant="outline" size="sm" onClick={() => void load()} disabled={loading}>
          <RefreshCw className={loading ? "animate-spin" : ""} />
          刷新
        </Button>
      </div>

      {error ? <p className="text-sm text-destructive">加载失败：{error}</p> : null}

      {apps.length === 0 && !error ? (
        <div className="rounded-lg border border-dashed p-10 text-center text-sm text-muted-foreground">暂无应用数据</div>
      ) : null}

      <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
        {apps.map((item) => (
          <Card key={item.app} className="flex flex-col">
            <CardHeader className="flex-row items-start justify-between gap-2">
              <button
                type="button"
                className="truncate text-left text-base font-semibold hover:underline"
                onClick={() => onOpenHeartbeats({ app: item.app })}
              >
                {item.app}
              </button>
              {item.latest_version ? <Badge variant="outline">v{item.latest_version}</Badge> : null}
            </CardHeader>
            <CardContent className="flex flex-1 flex-col gap-3">
              <button
                type="button"
                className="flex items-center justify-between rounded-md border px-3 py-2 text-left transition-colors hover:bg-accent"
                onClick={() => onOpenHeartbeats({ app: item.app })}
              >
                <span className="flex items-center gap-2">
                  <LivenessBadge state={item.instances_online > 0 ? "online" : item.instances_total > 0 ? "offline" : "stale"} />
                </span>
                <span className="text-sm">
                  <span className="font-semibold">{item.instances_online}</span>
                  <span className="text-muted-foreground"> / {item.instances_total} 在线</span>
                </span>
              </button>

              <div className="grid grid-cols-4 gap-2">
                <CountTile
                  label="1h 报错"
                  count={item.errors_1h}
                  tone="danger"
                  onClick={() => onOpenLogs({ app: item.app, level: "error", from: Date.now() - 3600_000 })}
                />
                <CountTile
                  label="24h 报错"
                  count={item.errors_24h}
                  tone="danger"
                  onClick={() => onOpenLogs({ app: item.app, level: "error", from: Date.now() - 24 * 3600_000 })}
                />
                <CountTile
                  label="1h 警告"
                  count={item.warns_1h}
                  tone="warning"
                  onClick={() => onOpenLogs({ app: item.app, level: "warn", from: Date.now() - 3600_000 })}
                />
                <CountTile
                  label="24h 警告"
                  count={item.warns_24h}
                  tone="warning"
                  onClick={() => onOpenLogs({ app: item.app, level: "warn", from: Date.now() - 24 * 3600_000 })}
                />
              </div>

              <div className="text-xs text-muted-foreground">
                {item.last_log_at ? `最近日志 ${formatAgo(item.last_log_at)}` : "暂无日志"}
              </div>

              {item.last_error ? (
                <button
                  type="button"
                  className="mt-auto flex flex-col gap-1 rounded-md border border-red-200 bg-red-50/60 p-2.5 text-left transition-colors hover:bg-red-50"
                  onClick={() => onOpenLogs({ app: item.app, level: "error" })}
                >
                  <span className="flex items-center gap-1.5 text-xs font-medium text-red-700">
                    <AlertCircle className="size-3.5" />
                    最近报错 · {formatDateTime(item.last_error.timestamp)}
                    {item.last_error.version ? ` · v${item.last_error.version}` : ""}
                  </span>
                  <span className="line-clamp-2 text-xs text-foreground">{item.last_error.message}</span>
                  {item.last_error.trace_id ? (
                    <span className="truncate font-mono text-[11px] text-muted-foreground">
                      trace {item.last_error.trace_id}
                    </span>
                  ) : null}
                </button>
              ) : (
                <div className="mt-auto text-xs text-muted-foreground">暂无报错</div>
              )}

              <div className="flex gap-2">
                <Button variant="outline" size="sm" onClick={() => onOpenLogs({ app: item.app })}>
                  <ScrollText />
                  日志
                </Button>
                <Button variant="outline" size="sm" onClick={() => onOpenHeartbeats({ app: item.app })}>
                  <HeartPulse />
                  心跳
                </Button>
              </div>
            </CardContent>
          </Card>
        ))}
      </div>
    </div>
  );
}
