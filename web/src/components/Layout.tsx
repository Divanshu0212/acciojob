import { Activity, BarChart3, Building2, Inbox, LogOut, Radar, Settings as SettingsIcon, ShieldCheck } from "lucide-react";
import { Suspense } from "react";
import { Navigate, NavLink, Outlet, useLocation, useNavigate } from "react-router";
import { MOCK } from "@/api/client";
import { useLogout, useMe, useOpsStream, useResilience } from "@/api/hooks";
import type { BreakerState } from "@/api/types";
import { cn } from "@/lib/utils";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Loading } from "./states";

const NAV = [
  { to: "/ops", label: "Queue", icon: Inbox, end: true },
  { to: "/ops/metrics", label: "Metrics", icon: BarChart3 },
  { to: "/ops/resilience", label: "Resilience", icon: Activity },
  { to: "/ops/insights", label: "Insights", icon: Radar },
  { to: "/ops/brands", label: "Brands", icon: Building2 },
  { to: "/ops/settings", label: "Settings", icon: SettingsIcon },
];

function worstBreaker(states: BreakerState[]): BreakerState | null {
  if (!states.length) return null;
  if (states.includes("open")) return "open";
  if (states.includes("half-open")) return "half-open";
  return "closed";
}

export function TmsHealthBadge() {
  const { data } = useResilience();
  const b = worstBreaker(data?.keys.map((k) => k.breaker) ?? []);
  const label = b === null ? "TMS: unknown" : b === "closed" ? "TMS healthy" : b === "half-open" ? "TMS degraded" : "TMS breaker open";
  return (
    <Badge variant={b === "closed" ? "success" : b === "half-open" ? "warning" : b === "open" ? "danger" : "muted"} aria-live="polite" title={b === null ? "No TMS call has been made since the server started" : `Circuit breaker per TMS key: ${data!.keys.map((k) => `${k.key_fp} ${k.breaker}`).join(", ")}`}>
      <span className={cn("size-1.5 rounded-full", b === "closed" ? "bg-emerald-500" : b === "half-open" ? "bg-amber-500" : b === "open" ? "bg-red-500" : "bg-zinc-400")} aria-hidden />
      {label}
    </Badge>
  );
}

export function OpsLayout() {
  const me = useMe();
  const loc = useLocation();
  const nav = useNavigate();
  const logout = useLogout();
  const stream = useOpsStream(!!me.data);

  if (me.isPending) return <Loading label="Checking session…" />;
  if (me.isError || !me.data) {
    return <Navigate to={`/login?next=${encodeURIComponent(loc.pathname + loc.search)}`} replace />;
  }

  return (
    <div className="flex h-full min-h-0">
      <aside className="flex w-14 shrink-0 flex-col border-r border-border bg-card lg:w-52" aria-label="Main navigation">
        <div className="flex h-14 items-center gap-2 border-b border-border px-3">
          <div className="grid size-8 place-items-center rounded-lg bg-primary text-sm font-bold text-primary-foreground" aria-hidden>
            D
          </div>
          <div className="hidden leading-tight lg:block">
            <div className="text-sm font-semibold">Dellivery</div>
            <div className="text-[11px] text-muted-foreground">NDR rescue desk</div>
          </div>
        </div>
        <nav className="flex flex-1 flex-col gap-1 p-2">
          {NAV.map(({ to, label, icon: Icon, end }) => (
            <NavLink
              key={to}
              to={to}
              end={end}
              title={label}
              className={({ isActive }) =>
                cn(
                  "flex items-center gap-3 rounded-md px-2.5 py-2 text-sm text-muted-foreground hover:bg-accent hover:text-foreground",
                  isActive && "bg-primary/10 font-medium text-primary",
                )
              }
            >
              <Icon className="size-4 shrink-0" aria-hidden />
              <span className="sr-only lg:not-sr-only">{label}</span>
            </NavLink>
          ))}
        </nav>
        <div className="hidden p-3 text-[11px] text-muted-foreground lg:block">
          <ShieldCheck className="mr-1 inline size-3" aria-hidden />
          All actions are audited
        </div>
      </aside>
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="flex h-14 shrink-0 items-center justify-between gap-2 border-b border-border bg-card px-3 sm:px-4">
          <div className="flex min-w-0 items-center gap-2">
            <TmsHealthBadge />
            {stream !== "open" ? (
              <Badge variant="warning" aria-live="polite">
                Live: {stream}
              </Badge>
            ) : (
              <Badge variant="muted" className="hidden sm:inline-flex">
                <span className="size-1.5 animate-pulse rounded-full bg-emerald-500" aria-hidden /> Live
              </Badge>
            )}
            {MOCK ? <Badge variant="warning">Mock data</Badge> : null}
          </div>
          <div className="flex items-center gap-2">
            <div className="text-right leading-tight">
              <div className="text-sm font-medium">{me.data.username}</div>
              <div className="text-[11px] uppercase tracking-wide text-muted-foreground">{me.data.role}</div>
            </div>
            <Button
              variant="ghost"
              size="icon"
              aria-label="Log out"
              onClick={() => logout.mutate(undefined, { onSettled: () => nav("/login") })}
            >
              <LogOut />
            </Button>
          </div>
        </header>
        <main className="relative min-h-0 flex-1 overflow-auto p-3 sm:p-4">
          <Suspense fallback={<Loading />}>
            <Outlet />
          </Suspense>
        </main>
      </div>
    </div>
  );
}

export function LeadOnly({ children, fallback }: { children: React.ReactNode; fallback?: React.ReactNode }) {
  const me = useMe();
  if (me.data?.role !== "lead") {
    return (
      <>
        {fallback ?? (
          <div role="note" className="rounded-lg border border-border bg-muted p-3 text-sm text-muted-foreground">
            Lead role required.
          </div>
        )}
      </>
    );
  }
  return <>{children}</>;
}
