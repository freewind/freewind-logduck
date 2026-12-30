import { ImagePlus, Loader2, Upload, X } from "lucide-react";
import { useCallback, useEffect, useRef, useState, type ClipboardEvent, type DragEvent, type FormEvent } from "react";
import { Button } from "@/components/ui/button";
import { Input, Select } from "@/components/ui/field";
import { Field } from "@/components/ui/misc";
import { Sheet } from "@/components/ui/sheet";
import { createLog, uploadImage, type LogLevel } from "@/lib/api";
import { formatBytes } from "@/lib/format";

const MAX_IMAGES = 10;
const MAX_IMAGE_BYTES = 10 * 1024 * 1024;
const ALLOWED_MIME = new Set(["image/png", "image/jpeg", "image/webp", "image/gif"]);
const PREFS_KEY = "logduck_upload_prefs";

type DraftImage = {
  key: string;
  file: File;
  previewUrl: string;
};

type UploadPrefs = {
  app?: string;
  device_id?: string;
  level?: LogLevel;
};

function readPrefs(): UploadPrefs {
  try {
    return JSON.parse(localStorage.getItem(PREFS_KEY) ?? "{}") as UploadPrefs;
  } catch {
    return {};
  }
}

function writePrefs(prefs: UploadPrefs) {
  try {
    localStorage.setItem(PREFS_KEY, JSON.stringify(prefs));
  } catch {
    // 隐私模式下忽略持久化失败
  }
}

function detectPlatform() {
  const ua = navigator.userAgent.toLowerCase();
  if (ua.includes("android")) return "android";
  if (ua.includes("iphone") || ua.includes("ipad")) return "ios";
  return "web";
}

export function UploadLogSheet({
  open,
  apps,
  defaultApp,
  onClose,
  onUploaded,
}: {
  open: boolean;
  apps: string[];
  defaultApp?: string;
  onClose: () => void;
  onUploaded: () => void;
}) {
  const [app, setApp] = useState("");
  const [level, setLevel] = useState<LogLevel>("error");
  const [tag, setTag] = useState("screenshot");
  const [deviceId, setDeviceId] = useState("");
  const [message, setMessage] = useState("");
  const [images, setImages] = useState<DraftImage[]>([]);
  const [dragging, setDragging] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [statusText, setStatusText] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const imagesRef = useRef<DraftImage[]>([]);
  imagesRef.current = images;

  useEffect(() => {
    if (!open) return;
    const prefs = readPrefs();
    setApp(defaultApp || prefs.app || "manual");
    setLevel(prefs.level || "error");
    setDeviceId(prefs.device_id || "");
    setTag("screenshot");
    setMessage("");
    setError(null);
    setStatusText(null);
  }, [open, defaultApp]);

  useEffect(() => {
    return () => {
      for (const img of imagesRef.current) URL.revokeObjectURL(img.previewUrl);
    };
  }, []);

  const clearImages = useCallback(() => {
    setImages((prev) => {
      for (const img of prev) URL.revokeObjectURL(img.previewUrl);
      return [];
    });
  }, []);

  const addFiles = useCallback((fileList: File[]) => {
    if (fileList.length === 0) return;
    setError(null);
    const accepted: DraftImage[] = [];
    const rejected: string[] = [];
    const remaining = Math.max(0, MAX_IMAGES - imagesRef.current.length);
    for (const file of fileList) {
      if (accepted.length >= remaining) {
        rejected.push(`最多只能附加 ${MAX_IMAGES} 张图片`);
        break;
      }
      if (file.type && !ALLOWED_MIME.has(file.type)) {
        rejected.push(`${file.name || "文件"} 格式不支持（仅 png/jpg/webp/gif）`);
        continue;
      }
      if (file.size > MAX_IMAGE_BYTES) {
        rejected.push(`${file.name || "文件"} 超过 10MB`);
        continue;
      }
      accepted.push({
        key: `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        file,
        previewUrl: URL.createObjectURL(file),
      });
    }
    if (accepted.length > 0) setImages((prev) => [...prev, ...accepted]);
    if (rejected.length > 0) setError(rejected.join("；"));
  }, []);

  const removeImage = (key: string) => {
    setImages((prev) => {
      const target = prev.find((it) => it.key === key);
      if (target) URL.revokeObjectURL(target.previewUrl);
      return prev.filter((it) => it.key !== key);
    });
  };

  const handlePaste = (e: ClipboardEvent<HTMLFormElement>) => {
    const files: File[] = [];
    for (const item of Array.from(e.clipboardData.items)) {
      if (item.kind === "file" && item.type.startsWith("image/")) {
        const f = item.getAsFile();
        if (f) files.push(f);
      }
    }
    if (files.length > 0) {
      e.preventDefault();
      addFiles(files);
    }
  };

  const handleDrop = (e: DragEvent<HTMLButtonElement>) => {
    e.preventDefault();
    setDragging(false);
    addFiles(Array.from(e.dataTransfer.files));
  };

  const handleClose = () => {
    if (submitting) return;
    clearImages();
    onClose();
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    const trimmedApp = app.trim();
    if (!trimmedApp) {
      setError("请填写应用名称");
      return;
    }
    const trimmedMsg = message.trim() || (images.length > 0 ? "截图反馈" : "");
    if (!trimmedMsg) {
      setError("请填写日志消息或至少选择一张图片");
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      const imageIds: string[] = [];
      for (let i = 0; i < images.length; i++) {
        setStatusText(`正在上传图片 ${i + 1}/${images.length}…`);
        const uploaded = await uploadImage(images[i].file);
        imageIds.push(uploaded.id);
      }
      setStatusText("正在写入日志…");
      await createLog({
        app: trimmedApp,
        level,
        tag: tag.trim() || undefined,
        device_id: deviceId.trim() || undefined,
        platform: detectPlatform(),
        message: trimmedMsg,
        images: imageIds.length > 0 ? imageIds : undefined,
        timestamp: Date.now(),
      });
      writePrefs({ app: trimmedApp, device_id: deviceId.trim(), level });
      clearImages();
      onUploaded();
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSubmitting(false);
      setStatusText(null);
    }
  };

  return (
    <Sheet open={open} onClose={handleClose} title={<span className="text-sm font-semibold">上传日志 / 截图</span>} widthClass="max-w-lg">
      <form className="space-y-4" onSubmit={(e) => void handleSubmit(e)} onPaste={handlePaste}>
        <div>
          <input
            ref={fileInputRef}
            type="file"
            accept="image/png,image/jpeg,image/webp,image/gif"
            multiple
            className="hidden"
            onChange={(e) => {
              addFiles(Array.from(e.target.files ?? []));
              e.target.value = "";
            }}
          />
          <button
            type="button"
            disabled={submitting || images.length >= MAX_IMAGES}
            onClick={() => fileInputRef.current?.click()}
            onDragOver={(e) => {
              e.preventDefault();
              setDragging(true);
            }}
            onDragLeave={() => setDragging(false)}
            onDrop={handleDrop}
            className={`flex w-full flex-col items-center justify-center gap-1.5 rounded-lg border border-dashed px-4 py-6 text-center transition-colors disabled:opacity-50 ${
              dragging ? "border-primary bg-accent/60" : "border-input bg-muted/30 hover:bg-muted/60"
            }`}
          >
            <ImagePlus className="size-6 text-muted-foreground" />
            <span className="text-sm font-medium">点击选择截图 / 拍照（最多 {MAX_IMAGES} 张）</span>
            <span className="text-xs text-muted-foreground">支持 png / jpg / webp / gif，单张 ≤ 10MB，桌面端可直接粘贴图片</span>
          </button>

          {images.length > 0 ? (
            <div className="mt-3 grid grid-cols-3 gap-2 sm:grid-cols-4">
              {images.map((img) => (
                <div key={img.key} className="group relative aspect-square overflow-hidden rounded-md border bg-muted">
                  <img src={img.previewUrl} alt={img.file.name} className="size-full object-cover" />
                  <button
                    type="button"
                    disabled={submitting}
                    onClick={() => removeImage(img.key)}
                    className="absolute top-1 right-1 inline-flex size-6 items-center justify-center rounded-full bg-black/65 text-white hover:bg-black/85 disabled:opacity-50"
                    aria-label="移除图片"
                  >
                    <X className="size-3.5" />
                  </button>
                  <span className="absolute right-0 bottom-0 left-0 truncate bg-black/55 px-1.5 py-0.5 font-mono text-[10px] text-white">
                    {formatBytes(img.file.size)}
                  </span>
                </div>
              ))}
            </div>
          ) : null}
        </div>

        <Field label="问题描述">
          <textarea
            value={message}
            onChange={(e) => setMessage(e.target.value)}
            rows={4}
            placeholder={images.length > 0 ? "选填，留空默认记录为“截图反馈”" : "描述遇到的问题或日志内容"}
            className="w-full rounded-md border border-input bg-card px-2.5 py-2 text-sm outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring/40"
          />
        </Field>

        <div className="grid grid-cols-2 gap-3">
          <Field label="应用">
            <Input list="logduck-upload-apps" value={app} onChange={(e) => setApp(e.target.value)} placeholder="如 manual / my-app" />
            <datalist id="logduck-upload-apps">
              {apps.map((item) => (
                <option key={item} value={item} />
              ))}
            </datalist>
          </Field>
          <Field label="级别">
            <Select value={level} onChange={(e) => setLevel(e.target.value as LogLevel)}>
              <option value="error">error</option>
              <option value="warn">warn</option>
              <option value="info">info</option>
              <option value="debug">debug</option>
            </Select>
          </Field>
          <Field label="标签">
            <Input value={tag} onChange={(e) => setTag(e.target.value)} placeholder="screenshot" />
          </Field>
          <Field label="设备 ID（选填）">
            <Input value={deviceId} onChange={(e) => setDeviceId(e.target.value)} placeholder="如 iphone-16" />
          </Field>
        </div>

        {error ? <p className="text-sm text-destructive">{error}</p> : null}

        <div className="flex items-center justify-end gap-2 pt-2">
          <Button variant="outline" size="sm" onClick={handleClose} disabled={submitting}>
            取消
          </Button>
          <Button type="submit" size="sm" disabled={submitting}>
            {submitting ? <Loader2 className="animate-spin" /> : <Upload />}
            {statusText || "提交日志"}
          </Button>
        </div>
      </form>
    </Sheet>
  );
}
