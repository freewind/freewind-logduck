import { Eye, HeartPulse, RefreshCw, Trash2 } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";
import { HealthBadge, LivenessBadge, StatusDot } from "@/components/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/field";
import { CodeBlock, CopyButton, Field } from "@/components/ui/misc";
import { ConfirmDialog, Sheet } from "@/components/ui/sheet";
import { TBody, TD, TH, THead, TR, Table } from "@/components/ui/table";
import { deleteHeartbeat, fetchHeartbeats, fetchMeta, type HeartbeatItem } from "@/lib/api";
import { formatAgo, formatDateTime, formatDuration, prettyJSON } from "@/lib/format";

export function HeartbeatsView({ seed }: { seed?: { app?: string; status?: string } }) {
  const [app, setApp] = useState(seed?.app ?? "");
  const [status, setStatus] = useState(seed?.status ?? "");
  const [items, setItems] = useState<HeartbeatItem[]>([]);
  const [apps, setApps] = useState<string[]>([]);
  const [autoRefresh, setAutoRefresh] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [detail, setDetail] = useState<HeartbeatItem | null>(null);
  const [pendingDelete, setPendingDelete] = useState<HeartbeatItem | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const data = await fetchHeartbeats({ app: app || undefined, status: status || undefined });
      setItems(data.items);
      setError(null);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoading(false);
    }
  }, [app, status]);

  useEffect(() => {
    void fetchMeta()
      .then((meta) => setApps(meta.apps))
      .catch(() => undefined);
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    if (!autoRefresh) return;
    const timer = window.setInterval(() => {
      void load();
    }, 5000);
    return () => window.clearInterval(timer);
  }, [autoRefresh, load]);

  const counts = useMemo(() => {
    const result = { online: 0, stale: 0, offline: 0 };
    for (const item of items) result[item.state] += 1;
    return result;
  }, [items]);

  const handleDelete = async () => {
    if (!pendingDelete) return;
    const target = pendingDelete;
    setPendingDelete(null);
    try {
      await deleteHeartbeat(target.app, target.instance_id);
      if (detail?.app === target.app && detail?.instance_id === target.instance_id) setDetail(null);
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-3">
          <h2 className="text-lg font-semibold">心跳</h2>
          <span className="text-xs text-muted-foreground">
            在线 {counts.online} · 滞后 {counts.stale} · 离线 {counts.offline}
          </span>
        </div>
        <div className="flex items-center gap-2">
          <Button
            variant={autoRefresh ? "default" : "outline"}
            size="sm"
            onClick={() => setAutoRefresh((v) => !v)}
          >
            <HeartPulse className={autoRefresh ? "animate-pulse" : ""} />
            自动刷新 {autoRefresh ? "开" : "关"}
          </Button>
          <Button variant="outline" size="sm" onClick={() => void load()} disabled={loading}>
            <RefreshCw className={loading ? "animate-spin" : ""} />
            刷新
          </Button>
        </div>
      </div>

      <div className="flex flex-wrap gap-3 rounded-lg border bg-card p-3">
        <Field label="应用" className="w-48">
          <Select value={app} onChange={(e) => setApp(e.target.value)}>
            <option value="">全部</option>
            {Array.from(new Set([...apps, ...items.map((i) => i.app)])).sort().map((v) => (
              <option key={v} value={v}>
                {v}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="在线状态" className="w-40">
          <Select value={status} onChange={(e) => setStatus(e.target.value)}>
            <option value="">全部</option>
            <option value="online">在线</option>
            <option value="stale">滞后</option>
            <option value="offline">离线</option>
          </Select>
        </Field>
      </div>

      {error ? <p className="text-sm text-destructive">加载失败：{error}</p> : null}

      {items.length === 0 ? (
        <div className="rounded-lg border border-dashed p-10 text-center text-sm text-muted-foreground">
          {loading ? "加载中…" : "暂无心跳记录"}
        </div>
      ) : (
        <Table>
          <THead>
            <TR>
              <TH>状态</TH>
              <TH>应用 / 实例</TH>
              <TH>版本</TH>
              <TH>平台 / 主机</TH>
              <TH>健康</TH>
              <TH>运行时长</TH>
              <TH>最后心跳</TH>
              <TH>周期</TH>
              <TH>消息</TH>
              <TH className="text-right">操作</TH>
            </TR>
          </THead>
          <TBody>
            {items.map((item) => (
              <TR key={`${item.app}/${item.instance_id}`}>
                <TD>
                  <LivenessBadge state={item.state} />
                </TD>
                <TD>
                  <div className="font-medium">{item.app}</div>
                  <div className="text-xs text-muted-foreground">{item.instance_id}</div>
                </TD>
                <TD>{item.version ? <Badge variant="outline">v{item.version}</Badge> : "—"}</TD>
                <TD>
                  <div>{item.platform || "—"}</div>
                  <div className="text-xs text-muted-foreground">{item.host || "—"}</div>
                </TD>
                <TD>
                  <HealthBadge status={item.status} />
                </TD>
                <TD className="whitespace-nowrap">{formatDuration(item.uptime_sec)}</TD>
                <TD className="whitespace-nowrap">
                  <div>{formatAgo(item.last_seen_at)}</div>
                  <div className="text-xs text-muted-foreground">{formatDateTime(item.last_seen_at)}</div>
                </TD>
                <TD className="whitespace-nowrap">{item.interval_sec}s</TD>
                <TD className="max-w-56 truncate" title={item.message}>
                  {item.message || "—"}
                </TD>
                <TD>
                  <div className="flex justify-end gap-1">
                    <Button variant="ghost" size="icon" aria-label="详情" onClick={() => setDetail(item)}>
                      <Eye />
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon"
                      aria-label="删除"
                      onClick={() => setPendingDelete(item)}
                    >
                      <Trash2 />
                    </Button>
                  </div>
                </TD>
              </TR>
            ))}
          </TBody>
        </Table>
      )}

      <Sheet
        open={detail !== null}
        onClose={() => setDetail(null)}
        widthClass="max-w-xl"
        title={
          detail ? (
            <div className="flex items-center gap-2">
              <StatusDot state={detail.state} />
              <span className="font-semibold">{detail.app}</span>
              <span className="text-sm text-muted-foreground">{detail.instance_id}</span>
            </div>
          ) : null
        }
      >
        {detail ? (
          <div className="space-y-4">
            <div className="flex flex-wrap gap-2">
              <Button variant="destructive" size="sm" onClick={() => setPendingDelete(detail)}>
                <Trash2 />
                删除记录
              </Button>
            </div>
            <dl className="grid grid-cols-2 gap-x-4 gap-y-2 rounded-md border p-3 text-xs">
              {[
                ["应用", detail.app],
                ["实例 ID", detail.instance_id],
                ["在线状态", detail.state],
                ["上报健康", detail.status],
                ["版本", detail.version || "—"],
                ["平台", detail.platform || "—"],
                ["主机", detail.host || "—"],
                ["上报周期", `${detail.interval_sec}s`],
                ["运行时长", formatDuration(detail.uptime_sec)],
                ["最后心跳", `${formatDateTime(detail.last_seen_at)} (${detail.last_seen_at})`],
              ].map(([k, v]) => (
                <div key={k} className="min-w-0">
                  <dt className="text-muted-foreground">{k}</dt>
                  <dd className="break-all font-mono">{v}</dd>
                </div>
              ))}
            </dl>
            {detail.message ? (
              <div>
                <div className="mb-1 text-xs font-medium text-muted-foreground">消息</div>
                <p className="rounded-md border bg-muted/40 p-3 text-sm whitespace-pre-wrap break-words">{detail.message}</p>
              </div>
            ) : null}
            {detail.metrics !== null && detail.metrics !== undefined ? (
              <div>
                <div className="mb-1 flex items-center justify-between">
                  <span className="text-xs font-medium text-muted-foreground">Metrics</span>
                  <CopyButton text={prettyJSON(detail.metrics)} />
                </div>
                <CodeBlock code={prettyJSON(detail.metrics)} />
              </div>
            ) : null}
          </div>
        ) : null}
      </Sheet>

      <ConfirmDialog
        open={pendingDelete !== null}
        title="删除这条心跳记录？"
        description={pendingDelete ? `${pendingDelete.app} / ${pendingDelete.instance_id}` : undefined}
        confirmText="删除"
        onConfirm={() => void handleDelete()}
        onCancel={() => setPendingDelete(null)}
      />
    </div>
  );
}
