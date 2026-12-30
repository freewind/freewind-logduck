import { BookOpen, Bird, HeartPulse, LayoutDashboard, ScrollText, Settings } from "lucide-react";
import { useCallback, useState, type ReactNode } from "react";
import { cn } from "@/lib/utils";
import type { LogQuery } from "@/lib/api";
import { DocsView } from "@/views/DocsView";
import { HeartbeatsView } from "@/views/HeartbeatsView";
import { LogsView } from "@/views/LogsView";
import { OverviewView } from "@/views/OverviewView";
import { SettingsView } from "@/views/SettingsView";

type View = "overview" | "logs" | "heartbeats" | "settings" | "docs";

const views: { key: View; label: string; icon: ReactNode }[] = [
  { key: "overview", label: "总览", icon: <LayoutDashboard /> },
  { key: "logs", label: "日志", icon: <ScrollText /> },
  { key: "heartbeats", label: "心跳", icon: <HeartPulse /> },
  { key: "settings", label: "设置", icon: <Settings /> },
  { key: "docs", label: "API 文档", icon: <BookOpen /> },
];

function initialView(): View {
  if (window.location.pathname === "/docs") return "docs";
  const hash = window.location.hash.replace(/^#\/?/, "").split("?")[0];
  if (hash === "logs" || hash === "heartbeats" || hash === "settings" || hash === "docs") return hash;
  return "overview";
}

export function App() {
  const [view, setView] = useState<View>(initialView);
  const [logSeed, setLogSeed] = useState<Partial<LogQuery>>({});
  const [heartbeatSeed, setHeartbeatSeed] = useState<{ app?: string; status?: string }>({});
  const [seedKey, setSeedKey] = useState(0);

  const navigate = useCallback((next: View) => {
    setView(next);
    window.location.hash = `#/${next}`;
  }, []);

  const openLogs = useCallback(
    (seed: Partial<LogQuery>) => {
      setLogSeed(seed);
      setSeedKey((k) => k + 1);
      navigate("logs");
    },
    [navigate],
  );

  const openHeartbeats = useCallback(
    (seed: { app?: string; status?: string }) => {
      setHeartbeatSeed(seed);
      setSeedKey((k) => k + 1);
      navigate("heartbeats");
    },
    [navigate],
  );

  return (
    <div className="min-h-screen">
      <header className="sticky top-0 z-30 border-b bg-background/90 backdrop-blur">
        <div className="mx-auto flex h-14 max-w-[1440px] items-center gap-6 px-4">
          <div className="flex items-center gap-2 font-semibold tracking-tight">
            <Bird className="size-5" />
            LogDuck
          </div>
          <nav className="flex items-center gap-1">
            {views.map((item) => (
              <button
                key={item.key}
                type="button"
                onClick={() => navigate(item.key)}
                className={cn(
                  "inline-flex h-9 items-center gap-1.5 rounded-md px-3 text-sm font-medium transition-colors [&_svg]:size-4",
                  view === item.key
                    ? "bg-secondary text-foreground"
                    : "text-muted-foreground hover:bg-accent hover:text-foreground",
                )}
              >
                {item.icon}
                {item.label}
              </button>
            ))}
          </nav>
        </div>
      </header>
      <main className="mx-auto max-w-[1440px] px-4 py-5">
        {view === "overview" ? <OverviewView onOpenLogs={openLogs} onOpenHeartbeats={openHeartbeats} /> : null}
        {view === "logs" ? <LogsView key={`logs-${seedKey}`} seed={logSeed} /> : null}
        {view === "heartbeats" ? <HeartbeatsView key={`hb-${seedKey}`} seed={heartbeatSeed} /> : null}
        {view === "settings" ? <SettingsView /> : null}
        {view === "docs" ? <DocsView /> : null}
      </main>
    </div>
  );
}
