import { HeartPulse, RefreshCw, ScrollText, Search, X } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";
import { LivenessBadge } from "@/components/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/field";
import { TBody, TD, TH, THead, TR, Table } from "@/components/ui/table";
import { fetchOverview, type AppOverview, type LogQuery } from "@/lib/api";
import { formatAgo, formatDateTime } from "@/lib/format";

function CountCell({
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
  const color = !active
    ? "text-muted-foreground"
    : tone === "danger"
      ? "text-red-600"
      : "text-amber-600";
  return (
    <button
      type="button"
      aria-label={`${label} ${count}`}
      onClick={onClick}
      className={`font-mono text-sm tabular-nums transition-colors hover:underline ${color}`}
    >
      {count}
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
  const [query, setQuery] = useState("");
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

  const keyword = query.trim().toLowerCase();
  const filtered = useMemo(
    () => (keyword ? apps.filter((item) => item.app.toLowerCase().includes(keyword)) : apps),
    [apps, keyword],
  );

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-lg font-semibold">总览</h2>
        <div className="flex items-center gap-2">
          <div className="relative w-64">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              className="pr-8 pl-8"
              value={query}
              placeholder="搜索项目"
              aria-label="搜索项目"
              onChange={(e) => setQuery(e.target.value)}
            />
            {query ? (
              <button
                type="button"
                aria-label="清空搜索"
                onClick={() => setQuery("")}
                className="absolute top-1/2 right-2 -translate-y-1/2 rounded-sm text-muted-foreground transition-colors hover:text-foreground"
              >
                <X className="size-4" />
              </button>
            ) : null}
          </div>
          <Button variant="outline" size="sm" onClick={() => void load()} disabled={loading}>
            <RefreshCw className={loading ? "animate-spin" : ""} />
            刷新
          </Button>
        </div>
      </div>

      {error ? <p className="text-sm text-destructive">加载失败：{error}</p> : null}

      {apps.length === 0 && !error ? (
        <div className="rounded-lg border border-dashed p-10 text-center text-sm text-muted-foreground">
          {loading ? "加载中…" : "暂无应用数据"}
        </div>
      ) : null}

      {apps.length > 0 && filtered.length === 0 ? (
        <div className="rounded-lg border border-dashed p-10 text-center text-sm text-muted-foreground">
          没有匹配「{query.trim()}」的项目
        </div>
      ) : null}

      {filtered.length > 0 ? (
        <Table>
          <THead>
            <TR>
              <TH>项目</TH>
              <TH>版本</TH>
              <TH>在线状态</TH>
              <TH className="text-right">1h 报错</TH>
              <TH className="text-right">24h 报错</TH>
              <TH className="text-right">1h 警告</TH>
              <TH className="text-right">24h 警告</TH>
              <TH>最近日志</TH>
              <TH>最近报错</TH>
              <TH className="text-right">操作</TH>
            </TR>
          </THead>
          <TBody>
            {filtered.map((item) => (
              <TR key={item.app}>
                <TD>
                  <button
                    type="button"
                    className="max-w-48 truncate text-left font-medium hover:underline"
                    onClick={() => onOpenHeartbeats({ app: item.app })}
                  >
                    {item.app}
                  </button>
                </TD>
                <TD>{item.latest_version ? <Badge variant="outline">v{item.latest_version}</Badge> : "—"}</TD>
                <TD>
                  <div className="flex items-center gap-2 whitespace-nowrap">
                    <LivenessBadge
                      state={item.instances_online > 0 ? "online" : item.instances_total > 0 ? "offline" : "stale"}
                    />
                    <span className="text-xs text-muted-foreground">
                      <span className="font-semibold text-foreground">{item.instances_online}</span> / {item.instances_total}
                    </span>
                  </div>
                </TD>
                <TD className="text-right">
                  <CountCell
                    label="1h 报错"
                    count={item.errors_1h}
                    tone="danger"
                    onClick={() => onOpenLogs({ app: item.app, level: "error", from: Date.now() - 3600_000 })}
                  />
                </TD>
                <TD className="text-right">
                  <CountCell
                    label="24h 报错"
                    count={item.errors_24h}
                    tone="danger"
                    onClick={() => onOpenLogs({ app: item.app, level: "error", from: Date.now() - 24 * 3600_000 })}
                  />
                </TD>
                <TD className="text-right">
                  <CountCell
                    label="1h 警告"
                    count={item.warns_1h}
                    tone="warning"
                    onClick={() => onOpenLogs({ app: item.app, level: "warn", from: Date.now() - 3600_000 })}
                  />
                </TD>
                <TD className="text-right">
                  <CountCell
                    label="24h 警告"
                    count={item.warns_24h}
                    tone="warning"
                    onClick={() => onOpenLogs({ app: item.app, level: "warn", from: Date.now() - 24 * 3600_000 })}
                  />
                </TD>
                <TD className="whitespace-nowrap text-muted-foreground">
                  {item.last_log_at ? formatAgo(item.last_log_at) : "暂无日志"}
                </TD>
                <TD>
                  {item.last_error ? (
                    <button
                      type="button"
                      className="flex max-w-72 flex-col text-left transition-colors hover:underline"
                      onClick={() => onOpenLogs({ app: item.app, level: "error" })}
                    >
                      <span className="truncate text-xs text-red-700" title={item.last_error.message}>
                        {item.last_error.message}
                      </span>
                      <span className="truncate text-[11px] text-muted-foreground">
                        {formatDateTime(item.last_error.timestamp)}
                        {item.last_error.version ? ` · v${item.last_error.version}` : ""}
                        {item.last_error.trace_id ? ` · trace ${item.last_error.trace_id}` : ""}
                      </span>
                    </button>
                  ) : (
                    <span className="text-xs text-muted-foreground">暂无报错</span>
                  )}
                </TD>
                <TD>
                  <div className="flex justify-end gap-1">
                    <Button variant="outline" size="sm" onClick={() => onOpenLogs({ app: item.app })}>
                      <ScrollText />
                      日志
                    </Button>
                    <Button variant="outline" size="sm" onClick={() => onOpenHeartbeats({ app: item.app })}>
                      <HeartPulse />
                      心跳
                    </Button>
                  </div>
                </TD>
              </TR>
            ))}
          </TBody>
        </Table>
      ) : null}
    </div>
  );
}
