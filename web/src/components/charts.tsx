// Shared Recharts styling: recessive grid/axes, themed via CSS variables.
import type { ReactNode } from "react";

export const AXIS = { stroke: "var(--color-chart-axis)", fontSize: 11, tickLine: false, axisLine: false } as const;
export const GRID = { stroke: "var(--color-chart-grid)", strokeDasharray: "0", vertical: false } as const;
export const SERIES = ["var(--color-chart-1)", "var(--color-chart-2)", "var(--color-chart-3)"] as const;
export const TOOLTIP = {
  contentStyle: {
    background: "var(--color-card)",
    border: "1px solid var(--color-border)",
    borderRadius: 8,
    fontSize: 12,
    color: "var(--color-foreground)",
  },
  labelStyle: { color: "var(--color-muted-foreground)", marginBottom: 2 },
  cursor: { fill: "var(--color-muted)", opacity: 0.6 },
} as const;

export function ChartFrame({ title, description, children, height = 240, legend }: { title: string; description?: string; children: ReactNode; height?: number; legend?: ReactNode }) {
  return (
    <figure className="min-w-0 rounded-xl border border-border bg-card p-3">
      <figcaption className="mb-2 flex flex-wrap items-start justify-between gap-2">
        <div>
          <div className="text-sm font-semibold">{title}</div>
          {description ? <div className="text-xs text-muted-foreground">{description}</div> : null}
        </div>
        {legend}
      </figcaption>
      <div style={{ height }} className="w-full">
        {children}
      </div>
    </figure>
  );
}

export function LegendItem({ color, label }: { color: string; label: string }) {
  return (
    <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
      <span className="size-2.5 rounded-sm" style={{ background: color }} aria-hidden />
      {label}
    </span>
  );
}
