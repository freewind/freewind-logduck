import { Badge } from "@/components/ui/badge";
import type { HealthStatus, Liveness, LogLevel } from "@/lib/api";
import { cn } from "@/lib/utils";

const levelTone: Record<LogLevel, "muted" | "info" | "warning" | "danger"> = {
  debug: "muted",
  info: "info",
  warn: "warning",
  error: "danger",
};

export function LevelBadge({ level, className }: { level: LogLevel; className?: string }) {
  return (
    <Badge tone={levelTone[level]} className={cn("w-16 justify-center uppercase", className)}>
      {level}
    </Badge>
  );
}

const livenessColor: Record<Liveness, string> = {
  online: "bg-emerald-500",
  stale: "bg-amber-500",
  offline: "bg-neutral-300",
};

const livenessText: Record<Liveness, string> = {
  online: "在线",
  stale: "滞后",
  offline: "离线",
};

export function StatusDot({ state, className }: { state: Liveness; className?: string }) {
  return <span className={cn("inline-block size-2.5 shrink-0 rounded-full", livenessColor[state], className)} />;
}

export function LivenessBadge({ state }: { state: Liveness }) {
  return (
    <span className="inline-flex items-center gap-1.5 text-xs font-medium">
      <StatusDot state={state} />
      {livenessText[state]}
    </span>
  );
}

const healthTone: Record<HealthStatus, "success" | "warning" | "danger"> = {
  ok: "success",
  degraded: "warning",
  error: "danger",
};

export function HealthBadge({ status }: { status: HealthStatus }) {
  return <Badge tone={healthTone[status]}>{status}</Badge>;
}
