import { Loader2, RefreshCw, Save, Trash2 } from "lucide-react";
import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/field";
import { fetchSettings, runCleanupNow, updateSettings, type SettingsResponse } from "@/lib/api";
import { formatAgo, formatDateTime } from "@/lib/format";

export function SettingsView() {
  const [data, setData] = useState<SettingsResponse | null>(null);
  const [infoDays, setInfoDays] = useState("");
  const [errorDays, setErrorDays] = useState("");
  const [intervalMinutes, setIntervalMinutes] = useState("");
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [cleaning, setCleaning] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  const applyResponse = useCallback((res: SettingsResponse) => {
    setData(res);
    setInfoDays(String(res.retain_info_days));
    setErrorDays(String(res.retain_error_days));
    setIntervalMinutes(String(res.cleanup_interval_minutes));
  }, []);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      applyResponse(await fetchSettings());
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, [applyResponse]);

  useEffect(() => {
    void load();
  }, [load]);

  const handleSave = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    setNotice(null);
    const nextInfo = Number.parseInt(infoDays, 10);
    const nextError = Number.parseInt(errorDays, 10);
    const nextInterval = Number.parseInt(intervalMinutes, 10);
    if (!Number.isFinite(nextInfo) || nextInfo < 1 || nextInfo > 3650) {
      setError("debug / info 保留天数需在 1 ~ 3650 之间");
      return;
    }
    if (!Number.isFinite(nextError) || nextError < 1 || nextError > 3650) {
      setError("warn / error 保留天数需在 1 ~ 3650 之间");
      return;
    }
    if (!Number.isFinite(nextInterval) || nextInterval < 1 || nextInterval > 10080) {
      setError("清理周期需在 1 ~ 10080 分钟（7 天）之间");
      return;
    }
    setSaving(true);
    try {
      const updated = await updateSettings({
        retain_info_days: nextInfo,
        retain_error_days: nextError,
        cleanup_interval_minutes: nextInterval,
      });
      applyResponse(updated);
      setNotice("设置已保存，后台清理定时器已按新周期生效。");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  };

  const handleCleanupNow = async () => {
    setCleaning(true);
    setError(null);
    setNotice(null);
    try {
      const res = await runCleanupNow();
      applyResponse(await fetchSettings());
      setNotice(
        `清理完成：删除 ${res.info_deleted} 条 debug/info、${res.error_deleted} 条 warn/error、${res.orphan_images_deleted} 张孤儿图片。`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setCleaning(false);
    }
  };

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h2 className="text-lg font-semibold">设置</h2>
          <p className="mt-1 text-xs text-muted-foreground">
            管理日志自动清理周期与保留天数；配置持久化在 SQLite，重启后保留。
          </p>
        </div>
        <Button variant="outline" size="sm" onClick={() => void load()} disabled={loading}>
          <RefreshCw className={loading ? "animate-spin" : undefined} />
          刷新
        </Button>
      </div>

      {error ? (
        <div className="rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-sm text-destructive">
          {error}
        </div>
      ) : null}
      {notice ? (
        <div className="rounded-md border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-sm text-emerald-700 dark:text-emerald-300">
          {notice}
        </div>
      ) : null}

      <div className="grid gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle>日志清理策略</CardTitle>
          </CardHeader>
          <CardContent>
            <form onSubmit={(e) => void handleSave(e)} className="space-y-4">
              <div className="space-y-1.5">
                <label className="text-sm font-medium" htmlFor="retain-info-days">
                  debug / info 日志保留天数
                </label>
                <Input
                  id="retain-info-days"
                  type="number"
                  min={1}
                  max={3650}
                  value={infoDays}
                  onChange={(e) => setInfoDays(e.target.value)}
                  disabled={loading || saving}
                />
                <p className="text-xs text-muted-foreground">按服务端接收时间 received_at 判定过期，默认 14 天。</p>
              </div>

              <div className="space-y-1.5">
                <label className="text-sm font-medium" htmlFor="retain-error-days">
                  warn / error 日志保留天数
                </label>
                <Input
                  id="retain-error-days"
                  type="number"
                  min={1}
                  max={3650}
                  value={errorDays}
                  onChange={(e) => setErrorDays(e.target.value)}
                  disabled={loading || saving}
                />
                <p className="text-xs text-muted-foreground">默认 90 天；删日志时会同步删除关联图片文件。</p>
              </div>

              <div className="space-y-1.5">
                <label className="text-sm font-medium" htmlFor="cleanup-interval-minutes">
                  后台清理周期（分钟）
                </label>
                <Input
                  id="cleanup-interval-minutes"
                  type="number"
                  min={1}
                  max={10080}
                  value={intervalMinutes}
                  onChange={(e) => setIntervalMinutes(e.target.value)}
                  disabled={loading || saving}
                />
                <p className="text-xs text-muted-foreground">
                  默认 60 分钟（1 小时）。启动时立即执行一次，之后按此间隔定时清理；未绑定的孤儿图片满 1 小时后自动清理。
                </p>
              </div>

              <div className="flex flex-wrap items-center gap-2 pt-1">
                <Button type="submit" size="sm" disabled={loading || saving}>
                  {saving ? <Loader2 className="animate-spin" /> : <Save />}
                  保存设置
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => void handleCleanupNow()}
                  disabled={loading || cleaning}
                >
                  {cleaning ? <Loader2 className="animate-spin" /> : <Trash2 />}
                  立即清理
                </Button>
              </div>
            </form>

            {data?.last_cleanup ? (
              <div className="mt-5 rounded-md border bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
                <div>
                  上次清理：{formatDateTime(data.last_cleanup.ran_at)}（{formatAgo(data.last_cleanup.ran_at)}）
                </div>
                <div className="mt-1">
                  移除 debug/info {data.last_cleanup.info_deleted} 条 · warn/error {data.last_cleanup.error_deleted} 条 · 孤儿图片{" "}
                  {data.last_cleanup.orphan_images_deleted} 张
                </div>
              </div>
            ) : null}
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>图片存储与压缩</CardTitle>
          </CardHeader>
          <CardContent className="space-y-3 text-sm">
            <div className="flex items-start justify-between gap-4 border-b pb-2.5">
              <span className="text-muted-foreground">保存目录</span>
              <span className="break-all text-right font-mono text-xs">{data?.images_dir ?? "—"}</span>
            </div>
            <div className="flex items-center justify-between gap-4 border-b pb-2.5">
              <span className="text-muted-foreground">所在盘剩余空间</span>
              <span className="font-mono text-xs">
                {data ? `${data.images_disk_free_gb.toFixed(2)} GB` : "—"}
              </span>
            </div>
            <div className="flex items-center justify-between gap-4 border-b pb-2.5">
              <span className="text-muted-foreground">当前图片数量</span>
              <span className="font-mono text-xs">{data ? `${data.images_count} 张` : "—"}</span>
            </div>
            <div className="flex items-center justify-between gap-4 border-b pb-2.5">
              <span className="text-muted-foreground">当前占用空间</span>
              <span className="font-mono text-xs">{data ? `${data.images_size_mb.toFixed(2)} MB` : "—"}</span>
            </div>
            <p className="pt-1 text-xs leading-relaxed text-muted-foreground">
              上传的图片仅在后端统一处理：使用 <code className="font-mono">ffmpeg</code>（Lanczos 重采样）等比缩放至长宽均不超过{" "}
              <strong className="font-medium text-foreground">1080px</strong>（小图不放大），并转为有损{" "}
              <strong className="font-medium text-foreground">WebP（q=80）</strong>；GIF 动图保留动画。
              存储路径由服务端环境变量 <code className="font-mono">LOGDUCK_IMAGES_DIR</code> 指定。
            </p>
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
