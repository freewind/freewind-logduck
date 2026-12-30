import { ChevronLeft, ChevronRight, FilterX, Image as ImageIcon, RefreshCw, Search, Trash2, Upload } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ImageLightbox } from "@/components/ImageLightbox";
import { LevelBadge } from "@/components/status";
import { UploadLogSheet } from "@/components/UploadLogSheet";
import { Button } from "@/components/ui/button";
import { Input, Select } from "@/components/ui/field";
import { CodeBlock, CopyButton, Field } from "@/components/ui/misc";
import { ConfirmDialog, Sheet } from "@/components/ui/sheet";
import {
  deleteLog,
  deleteLogsByFilter,
  fetchLogs,
  fetchMeta,
  type LogItem,
  type LogQuery,
  type MetaResponse,
} from "@/lib/api";
import { formatBytes, formatDateTime, formatMilliseconds, formatTime, prettyJSON, toDateTimeLocal } from "@/lib/format";

type Filters = {
  app: string;
  version: string;
  platform: string;
  device_id: string;
  level: string;
  tag: string;
  trace_id: string;
  q: string;
  from: string;
  to: string;
  has_images: boolean;
};

const emptyFilters: Filters = {
  app: "",
  version: "",
  platform: "",
  device_id: "",
  level: "",
  tag: "",
  trace_id: "",
  q: "",
  from: "",
  to: "",
  has_images: false,
};

function filtersFromSeed(seed: Partial<LogQuery>): Filters {
  return {
    ...emptyFilters,
    app: seed.app ?? "",
    version: seed.version ?? "",
    platform: seed.platform ?? "",
    device_id: seed.device_id ?? "",
    level: seed.level ?? "",
    tag: seed.tag ?? "",
    trace_id: seed.trace_id ?? "",
    q: seed.q ?? "",
    from: seed.from ? toDateTimeLocal(seed.from) : "",
    to: seed.to ? toDateTimeLocal(seed.to) : "",
    has_images: Boolean(seed.has_images),
  };
}

function toQuery(filters: Filters, limit: number, offset: number): LogQuery {
  const query: LogQuery = { limit, offset };
  if (filters.app) query.app = filters.app;
  if (filters.version) query.version = filters.version;
  if (filters.platform) query.platform = filters.platform;
  if (filters.device_id) query.device_id = filters.device_id;
  if (filters.level) query.level = filters.level;
  if (filters.tag) query.tag = filters.tag;
  if (filters.trace_id) query.trace_id = filters.trace_id;
  if (filters.q) query.q = filters.q;
  if (filters.from) query.from = new Date(filters.from).getTime();
  if (filters.to) query.to = new Date(filters.to).getTime();
  if (filters.has_images) query.has_images = true;
  return query;
}

export function LogsView({ seed }: { seed?: Partial<LogQuery> }) {
  const [filters, setFilters] = useState<Filters>(() => filtersFromSeed(seed ?? {}));
  const [limit, setLimit] = useState(50);
  const [offset, setOffset] = useState(0);
  const [items, setItems] = useState<LogItem[]>([]);
  const [total, setTotal] = useState(0);
  const [meta, setMeta] = useState<MetaResponse>({ apps: [], versions: [], platforms: [], tags: [] });
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [selected, setSelected] = useState<LogItem | null>(null);
  const [lightboxIndex, setLightboxIndex] = useState<number | null>(null);
  const [uploadOpen, setUploadOpen] = useState(false);
  const [confirmSingle, setConfirmSingle] = useState(false);
  const [confirmBatch, setConfirmBatch] = useState(false);
  const requestId = useRef(0);

  const query = useMemo(() => toQuery(filters, limit, offset), [filters, limit, offset]);

  const loadMeta = useCallback(async () => {
    try {
      setMeta(await fetchMeta());
    } catch {
      // 元数据只影响下拉选项，失败不打断日志列表
    }
  }, []);

  const load = useCallback(async () => {
    const id = ++requestId.current;
    setLoading(true);
    try {
      const data = await fetchLogs(query);
      if (id !== requestId.current) return;
      setItems(data.items);
      setTotal(data.total);
      setError(null);
    } catch (e) {
      if (id !== requestId.current) return;
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      if (id === requestId.current) setLoading(false);
    }
  }, [query]);

  useEffect(() => {
    void loadMeta();
  }, [loadMeta]);

  useEffect(() => {
    const timer = window.setTimeout(() => void load(), 200);
    return () => window.clearTimeout(timer);
  }, [load]);

  const update = (patch: Partial<Filters>) => {
    setFilters((prev) => ({ ...prev, ...patch }));
    setOffset(0);
  };

  const resetFilters = () => {
    setFilters(emptyFilters);
    setOffset(0);
  };

  const hasFilter = Object.values(filters).some((v) => v !== "" && v !== false);

  const handleDeleteSingle = async () => {
    if (!selected) return;
    setConfirmSingle(false);
    try {
      await deleteLog(selected.id);
      setSelected(null);
      await Promise.all([load(), loadMeta()]);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const handleDeleteBatch = async () => {
    setConfirmBatch(false);
    try {
      const result = await deleteLogsByFilter(query);
      setOffset(0);
      await Promise.all([load(), loadMeta()]);
      setError(null);
      window.alert(`已删除 ${result.deleted} 条日志`);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  };

  const viewTrace = (log: LogItem) => {
    setFilters({ ...emptyFilters, app: log.app, trace_id: log.trace_id });
    setOffset(0);
    setSelected(null);
  };

  const pageEnd = Math.min(offset + items.length, total);

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-lg font-semibold">日志</h2>
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="default" size="sm" onClick={() => setUploadOpen(true)}>
            <Upload />
            上传日志
          </Button>
          <Button variant="outline" size="sm" onClick={() => void load()} disabled={loading}>
            <RefreshCw className={loading ? "animate-spin" : ""} />
            刷新
          </Button>
          <Button variant="outline" size="sm" onClick={resetFilters} disabled={!hasFilter}>
            <FilterX />
            重置筛选
          </Button>
          <Button variant="destructive" size="sm" onClick={() => setConfirmBatch(true)} disabled={total === 0}>
            <Trash2 />
            删除当前筛选
          </Button>
        </div>
      </div>

      <div className="grid grid-cols-2 gap-3 rounded-lg border bg-card p-3 md:grid-cols-4 xl:grid-cols-9">
        <Field label="应用">
          <Select value={filters.app} onChange={(e) => update({ app: e.target.value })}>
            <option value="">全部</option>
            {meta.apps.map((app) => (
              <option key={app} value={app}>
                {app}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="版本">
          <Select value={filters.version} onChange={(e) => update({ version: e.target.value })}>
            <option value="">全部</option>
            {meta.versions.map((v) => (
              <option key={v} value={v}>
                {v}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="平台">
          <Select value={filters.platform} onChange={(e) => update({ platform: e.target.value })}>
            <option value="">全部</option>
            {meta.platforms.map((v) => (
              <option key={v} value={v}>
                {v}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="级别（阈值）">
          <Select value={filters.level} onChange={(e) => update({ level: e.target.value })}>
            <option value="">全部</option>
            <option value="debug">debug 及以上</option>
            <option value="info">info 及以上</option>
            <option value="warn">warn 及以上</option>
            <option value="error">仅 error</option>
          </Select>
        </Field>
        <Field label="标签">
          <Select value={filters.tag} onChange={(e) => update({ tag: e.target.value })}>
            <option value="">全部</option>
            {meta.tags.map((v) => (
              <option key={v} value={v}>
                {v}
              </option>
            ))}
          </Select>
        </Field>
        <Field label="设备 ID">
          <Input value={filters.device_id} placeholder="device_id" onChange={(e) => update({ device_id: e.target.value })} />
        </Field>
        <Field label="Trace ID">
          <Input value={filters.trace_id} placeholder="trace_id" onChange={(e) => update({ trace_id: e.target.value })} />
        </Field>
        <Field label="开始时间">
          <Input type="datetime-local" value={filters.from} onChange={(e) => update({ from: e.target.value })} />
        </Field>
        <Field label="结束时间">
          <Input type="datetime-local" value={filters.to} onChange={(e) => update({ to: e.target.value })} />
        </Field>
        <Field label="关键词" className="col-span-2 md:col-span-3 xl:col-span-8">
          <div className="relative">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              className="pl-8"
              value={filters.q}
              placeholder="全文检索 message / stack / extra"
              onChange={(e) => update({ q: e.target.value })}
            />
          </div>
        </Field>
        <Field label="附件">
          <Select
            value={filters.has_images ? "images" : ""}
            onChange={(e) => update({ has_images: e.target.value === "images" })}
          >
            <option value="">全部</option>
            <option value="images">仅带图</option>
          </Select>
        </Field>
      </div>

      {error ? <p className="text-sm text-destructive">加载失败：{error}</p> : null}

      <div className="divide-y rounded-lg border bg-card">
        {items.length === 0 ? (
          <div className="p-10 text-center text-sm text-muted-foreground">{loading ? "加载中…" : "没有符合条件的日志"}</div>
        ) : (
          items.map((log) => (
            <button
              key={log.id}
              type="button"
              onClick={() => setSelected(log)}
              className="flex w-full items-start gap-3 px-3 py-2 text-left transition-colors hover:bg-muted/50"
            >
              <LevelBadge level={log.level} />
              <span className="w-28 shrink-0 font-mono text-xs text-muted-foreground">
                <span className="block">{formatTime(log.timestamp)}</span>
                <span className="block opacity-70">{formatDateTime(log.timestamp).slice(0, 10)}</span>
              </span>
              <span className="min-w-0 flex-1">
                <span className="block truncate text-sm">{log.message}</span>
                <span className="mt-0.5 block truncate font-mono text-[11px] text-muted-foreground">
                  {[log.app, log.version && `v${log.version}`, log.platform, log.device_id, log.tag, log.trace_id && `trace ${log.trace_id}`]
                    .filter(Boolean)
                    .join(" · ")}
                </span>
              </span>
              {log.images && log.images.length > 0 ? (
                <span className="flex shrink-0 items-center gap-1.5">
                  <img
                    src={log.images[0].url}
                    alt=""
                    loading="lazy"
                    className="size-8 rounded border bg-muted object-cover"
                  />
                  {log.images.length > 1 ? (
                    <span className="inline-flex items-center gap-0.5 rounded bg-muted px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground">
                      <ImageIcon className="size-3" />
                      {log.images.length}
                    </span>
                  ) : null}
                </span>
              ) : null}
              {log.duration_ms !== undefined ? (
                <span className="shrink-0 font-mono text-xs text-muted-foreground">{formatMilliseconds(log.duration_ms)}</span>
              ) : null}
            </button>
          ))
        )}
      </div>

      <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
        <div className="text-muted-foreground">
          共 {total} 条{total > 0 ? `，当前 ${offset + 1}–${pageEnd}` : ""}
        </div>
        <div className="flex items-center gap-2">
          <Select
            className="w-24"
            value={String(limit)}
            onChange={(e) => {
              setLimit(Number(e.target.value));
              setOffset(0);
            }}
          >
            {[20, 50, 100, 200].map((n) => (
              <option key={n} value={n}>
                {n} 条/页
              </option>
            ))}
          </Select>
          <Button variant="outline" size="sm" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - limit))}>
            <ChevronLeft />
            上一页
          </Button>
          <Button variant="outline" size="sm" disabled={offset + limit >= total} onClick={() => setOffset(offset + limit)}>
            下一页
            <ChevronRight />
          </Button>
        </div>
      </div>

      <Sheet
        open={selected !== null}
        onClose={() => {
          setSelected(null);
          setLightboxIndex(null);
        }}
        title={
          selected ? (
            <div className="flex items-center gap-2">
              <LevelBadge level={selected.level} />
              <span className="truncate text-sm font-semibold">{selected.app}</span>
              {selected.version ? <span className="text-xs text-muted-foreground">v{selected.version}</span> : null}
            </div>
          ) : null
        }
      >
        {selected ? (
          <div className="space-y-4">
            <div className="flex flex-wrap gap-2">
              {selected.trace_id ? (
                <Button variant="default" size="sm" onClick={() => viewTrace(selected)}>
                  按 trace_id 查看上下文
                </Button>
              ) : null}
              {selected.trace_id ? <CopyButton text={selected.trace_id} label="复制 trace_id" /> : null}
              <Button variant="destructive" size="sm" onClick={() => setConfirmSingle(true)}>
                <Trash2 />
                删除日志
              </Button>
            </div>

            <div>
              <div className="mb-1 text-xs font-medium text-muted-foreground">消息</div>
              <p className="rounded-md border bg-muted/40 p-3 text-sm whitespace-pre-wrap break-words">{selected.message}</p>
            </div>

            {selected.images && selected.images.length > 0 ? (
              <div>
                <div className="mb-1.5 text-xs font-medium text-muted-foreground">
                  图片附件 ({selected.images.length})
                </div>
                <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
                  {selected.images.map((img, idx) => (
                    <button
                      key={img.id}
                      type="button"
                      onClick={() => setLightboxIndex(idx)}
                      className="group relative aspect-video overflow-hidden rounded-md border bg-muted transition hover:ring-2 hover:ring-ring/50"
                    >
                      <img src={img.url} alt={`附件 ${idx + 1}`} loading="lazy" className="size-full object-cover" />
                      <span className="absolute right-0 bottom-0 left-0 truncate bg-black/55 px-1.5 py-0.5 text-right font-mono text-[10px] text-white opacity-90">
                        {formatBytes(img.size_bytes)}
                      </span>
                    </button>
                  ))}
                </div>
              </div>
            ) : null}

            <dl className="grid grid-cols-2 gap-x-4 gap-y-2 rounded-md border p-3 text-xs">
              {[
                ["时间", `${formatDateTime(selected.timestamp)} (${selected.timestamp})`],
                ["接收时间", `${formatDateTime(selected.received_at)} (${selected.received_at})`],
                ["应用", selected.app || "—"],
                ["版本", selected.version || "—"],
                ["平台", selected.platform || "—"],
                ["设备 ID", selected.device_id || "—"],
                ["标签", selected.tag || "—"],
                ["Trace ID", selected.trace_id || "—"],
                ["耗时", selected.duration_ms !== undefined ? formatMilliseconds(selected.duration_ms) : "—"],
                ["日志 ID", String(selected.id)],
              ].map(([k, v]) => (
                <div key={k} className="min-w-0">
                  <dt className="text-muted-foreground">{k}</dt>
                  <dd className="break-all font-mono">{v}</dd>
                </div>
              ))}
            </dl>

            {selected.stack ? (
              <div>
                <div className="mb-1 flex items-center justify-between">
                  <span className="text-xs font-medium text-muted-foreground">Stack</span>
                  <CopyButton text={selected.stack} />
                </div>
                <CodeBlock code={selected.stack} />
              </div>
            ) : null}

            {selected.extra !== null && selected.extra !== undefined ? (
              <div>
                <div className="mb-1 flex items-center justify-between">
                  <span className="text-xs font-medium text-muted-foreground">Extra</span>
                  <CopyButton text={prettyJSON(selected.extra)} />
                </div>
                <CodeBlock code={prettyJSON(selected.extra)} />
              </div>
            ) : null}
          </div>
        ) : null}
      </Sheet>

      <ImageLightbox
        images={selected?.images ?? []}
        index={lightboxIndex}
        onIndexChange={setLightboxIndex}
        onClose={() => setLightboxIndex(null)}
      />

      <UploadLogSheet
        open={uploadOpen}
        apps={meta.apps}
        defaultApp={filters.app || undefined}
        onClose={() => setUploadOpen(false)}
        onUploaded={() => {
          setOffset(0);
          void Promise.all([load(), loadMeta()]);
        }}
      />

      <ConfirmDialog
        open={confirmSingle}
        title="删除这条日志？"
        description={selected ? `#${selected.id} ${selected.message.slice(0, 80)}` : undefined}
        confirmText="删除"
        onConfirm={() => void handleDeleteSingle()}
        onCancel={() => setConfirmSingle(false)}
      />
      <ImageLightbox
        images={selected?.images ?? []}
        index={lightboxIndex}
        onIndexChange={setLightboxIndex}
        onClose={() => setLightboxIndex(null)}
      />

      <UploadLogSheet
        open={uploadOpen}
        apps={meta.apps}
        defaultApp={filters.app || undefined}
        onClose={() => setUploadOpen(false)}
        onUploaded={() => {
          setOffset(0);
          void Promise.all([load(), loadMeta()]);
        }}
      />

      <ConfirmDialog
        open={confirmBatch}
        title={`删除当前筛选的 ${total} 条日志？`}
        description="按当前筛选条件批量删除，不可恢复。"
        confirmText="全部删除"
        onConfirm={() => void handleDeleteBatch()}
        onCancel={() => setConfirmBatch(false)}
      />
    </div>
  );
}
