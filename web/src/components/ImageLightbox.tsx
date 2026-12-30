import { ChevronLeft, ChevronRight, ExternalLink, X } from "lucide-react";
import { useEffect } from "react";
import { Button } from "@/components/ui/button";
import type { LogImage } from "@/lib/api";
import { formatBytes } from "@/lib/format";

export function ImageLightbox({
  images,
  index,
  onIndexChange,
  onClose,
}: {
  images: LogImage[];
  index: number | null;
  onIndexChange: (next: number) => void;
  onClose: () => void;
}) {
  const isOpen = index !== null && images[index] !== undefined;

  useEffect(() => {
    if (!isOpen || index === null) return;
    const handler = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
      else if (e.key === "ArrowLeft" && images.length > 1) onIndexChange((index - 1 + images.length) % images.length);
      else if (e.key === "ArrowRight" && images.length > 1) onIndexChange((index + 1) % images.length);
    };
    window.addEventListener("keydown", handler);
    return () => window.removeEventListener("keydown", handler);
  }, [isOpen, index, images.length, onIndexChange, onClose]);

  if (!isOpen || index === null) return null;
  const current = images[index];

  return (
    <div
      className="fixed inset-0 z-[70] flex flex-col bg-black/90 text-white"
      role="dialog"
      aria-modal="true"
      aria-label="图片预览"
    >
      <div className="flex items-center justify-between gap-3 px-4 py-3">
        <div className="min-w-0 font-mono text-xs text-white/80">
          {images.length > 1 ? `${index + 1} / ${images.length} · ` : ""}
          {current.mime_type} · {formatBytes(current.size_bytes)}
        </div>
        <div className="flex items-center gap-2">
          <a
            href={current.url}
            target="_blank"
            rel="noreferrer"
            className="inline-flex h-8 items-center gap-1.5 rounded-md bg-white/10 px-2.5 text-xs hover:bg-white/20"
          >
            <ExternalLink className="size-3.5" />
            原图
          </a>
          <Button
            variant="ghost"
            size="icon"
            className="text-white hover:bg-white/20 hover:text-white"
            onClick={onClose}
            aria-label="关闭预览"
          >
            <X />
          </Button>
        </div>
      </div>

      <div className="relative flex min-h-0 flex-1 items-center justify-center p-4" onClick={onClose}>
        {images.length > 1 ? (
          <Button
            variant="ghost"
            size="icon"
            className="absolute left-3 z-10 size-10 rounded-full bg-black/40 text-white hover:bg-black/60 hover:text-white"
            onClick={(e) => {
              e.stopPropagation();
              onIndexChange((index - 1 + images.length) % images.length);
            }}
            aria-label="上一张"
          >
            <ChevronLeft className="size-6" />
          </Button>
        ) : null}

        <img
          src={current.url}
          alt={`附件 ${index + 1}`}
          className="max-h-full max-w-full rounded object-contain select-none"
          onClick={(e) => e.stopPropagation()}
        />

        {images.length > 1 ? (
          <Button
            variant="ghost"
            size="icon"
            className="absolute right-3 z-10 size-10 rounded-full bg-black/40 text-white hover:bg-black/60 hover:text-white"
            onClick={(e) => {
              e.stopPropagation();
              onIndexChange((index + 1) % images.length);
            }}
            aria-label="下一张"
          >
            <ChevronRight className="size-6" />
          </Button>
        ) : null}
      </div>
    </div>
  );
}
