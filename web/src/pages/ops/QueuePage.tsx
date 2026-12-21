import {
  flexRender,
  getCoreRowModel,
  getSortedRowModel,
  useReactTable,
  type ColumnDef,
  type SortingState,
} from "@tanstack/react-table";
import { useVirtualizer } from "@tanstack/react-virtual";
import { formatDistanceToNowStrict } from "date-fns";
import { ArrowDown, ArrowUp, Search, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { useNavigate, useSearchParams } from "react-router";
import { changedAt, changesVersion, subscribeChanges } from "@/api/changes";
import { useBrands, useConversations } from "@/api/hooks";
import type { ConversationFilters, ConversationSummary } from "@/api/types";
import { FlagIcons, LangBadge, ReasonBadge, StateBadge } from "@/components/badges";
import { KpiStrip } from "@/components/KpiStrip";
import { ErrorBox } from "@/components/states";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input, Label, Select } from "@/components/ui/input";
import { istDate } from "@/lib/dates";
import { FLAG_LABEL, FLAGS, LANG_LABEL, LANGS, OUTCOME_LABEL, REASON_LABEL, REASONS, STATES } from "@/lib/labels";
import { useNow } from "@/lib/useNow";
import { cn, formatINR } from "@/lib/utils";

const FILTER_KEYS = ["state", "reason", "language", "brand", "flag", "outcome", "q"] as const;

export const SAVED_VIEWS: { id: string; label: string; filters: ConversationFilters }[] = [
  { id: "needs_human", label: "Needs human", filters: { flag: "needs_human" } },
  { id: "pending_tms", label: "Pending TMS", filters: { flag: "tms_pending" } },
  { id: "rescued_today", label: "Rescued today", filters: { state: "RESOLVED", outcome: "rescued" } },
  { id: "ghost", label: "Ghost attempts", filters: { flag: "ghost_attempt" } },
];

function SlaCell({ due, state, now }: { due: string | null; state: string; now: number }) {
  if (!due || ["RESOLVED", "CLOSED", "OPTED_OUT", "CLOSED_ABUSE"].includes(state)) return <span className="text-muted-foreground">—</span>;
  const diff = Math.round((Date.parse(due) - now) / 1000);
  const abs = Math.abs(diff);
  const h = Math.floor(abs / 3600);
  const m = Math.floor((abs % 3600) / 60);
  const s = abs % 60;
  const txt = h ? `${h}h ${String(m).padStart(2, "0")}m` : `${m}:${String(s).padStart(2, "0")}`;
  return (
    <span
      className={cn(
        "font-mono text-xs tabular-nums",
        diff < 0 ? "font-semibold text-red-600 dark:text-red-400" : diff < 900 ? "text-amber-700 dark:text-amber-400" : "text-muted-foreground",
      )}
      title={`SLA due ${new Date(due).toLocaleString()}`}
    >
      {diff < 0 ? `−${txt}` : txt}
    </span>
  );
}

export default function QueuePage() {
  const [sp, setSp] = useSearchParams();
  const nav = useNavigate();
  const now = useNow(1000);
  const view = sp.get("view");
  const filters = useMemo(() => {
    const f: ConversationFilters = {};
    for (const k of FILTER_KEYS) {
      const v = sp.get(k);
      if (v) f[k] = v;
    }
    return f;
  }, [sp]);
  const [search, setSearch] = useState(filters.q ?? "");
  useEffect(() => setSearch(filters.q ?? ""), [filters.q]);

  const brands = useBrands();
  const list = useConversations(filters);
  useSyncExternalStore(subscribeChanges, changesVersion);

  const rows = useMemo(() => {
    const all = list.data?.pages.flatMap((p) => p.items) ?? [];
    if (view === "rescued_today") {
      const today = istDate(new Date());
      return all.filter((r) => r.resolved_at && istDate(new Date(r.resolved_at)) === today);
    }
    return all;
  }, [list.data, view]);
  const total = list.data?.pages[0]?.total ?? 0;

  const setFilter = (k: string, v: string) => {
    const next = new URLSearchParams(sp);
    if (v) next.set(k, v);
    else next.delete(k);
    next.delete("view");
    setSp(next, { replace: true });
  };
  const applyView = (id: string) => {
    const v = SAVED_VIEWS.find((x) => x.id === id);
    if (!v) return;
    const next = new URLSearchParams();
    for (const [k, val] of Object.entries(v.filters)) if (val) next.set(k, val);
    next.set("view", id);
    setSp(next, { replace: true });
  };

  const [sorting, setSorting] = useState<SortingState>([]);
  const columns = useMemo<ColumnDef<ConversationSummary>[]>(
    () => [
      {
        id: "awb",
        header: "AWB",
        accessorKey: "awb",
        size: 190,
        cell: ({ row: { original: r } }) => (
          <div className="min-w-0">
            <div className="truncate font-mono text-xs font-medium">{r.awb}</div>
            <div className="truncate text-[11px] text-muted-foreground">
              {r.brand} · try {r.attempt_no}
            </div>
          </div>
        ),
      },
      {
        id: "reason",
        header: "Reason",
        accessorKey: "reason_code",
        size: 150,
        cell: ({ row: { original: r } }) => (
          <span title={r.courier_remark}>
            <ReasonBadge reason={r.reason_code} />
          </span>
        ),
      },
      { id: "lang", header: "Lang", accessorKey: "language", size: 64, cell: ({ row }) => <LangBadge lang={row.original.language} /> },
      {
        id: "state",
        header: "State",
        accessorKey: "state",
        size: 140,
        cell: ({ row: { original: r } }) => (
          <span className="inline-flex items-center gap-1">
            <StateBadge state={r.state} />
            {r.owner === "human" ? <Badge variant="outline" title="Human-owned">H</Badge> : null}
          </span>
        ),
      },
      {
        id: "outcome",
        header: "Outcome",
        accessorFn: (r) => r.outcome?.action ?? "",
        size: 120,
        cell: ({ row: { original: r } }) =>
          r.outcome ? (
            <span className="text-xs">
              {OUTCOME_LABEL[r.outcome.action]} <span className="text-muted-foreground">· {r.outcome.status.replace("_", " ")}</span>
            </span>
          ) : (
            <span className="text-muted-foreground">—</span>
          ),
      },
      {
        id: "cod",
        header: "₹ COD",
        accessorKey: "cod_amount",
        size: 84,
        cell: ({ getValue }) => <span className="tabular-nums">{formatINR(getValue<number>())}</span>,
      },
      {
        id: "age",
        header: "Age",
        accessorFn: (r) => Date.parse(r.attempted_at),
        size: 80,
        cell: ({ row }) => <span className="text-xs text-muted-foreground">{formatDistanceToNowStrict(new Date(row.original.attempted_at))}</span>,
      },
      {
        id: "sla",
        header: "SLA",
        accessorFn: (r) => (r.sla_due_at ? Date.parse(r.sla_due_at) : Number.MAX_SAFE_INTEGER),
        size: 84,
        cell: ({ row: { original: r } }) => <SlaCell due={r.sla_due_at} state={r.state} now={now} />,
      },
      { id: "flags", header: "Flags", enableSorting: false, size: 110, cell: ({ row }) => <FlagIcons flags={row.original.flags} /> },
      {
        id: "last",
        header: "Last message",
        enableSorting: false,
        size: 260,
        cell: ({ row }) => (
          <span className="block truncate text-xs text-muted-foreground" lang={/[ऀ-ॿ]/.test(row.original.last_message_preview ?? "") ? "hi" : /[஀-௿]/.test(row.original.last_message_preview ?? "") ? "ta" : undefined}>
            {row.original.last_message_preview ?? "—"}
          </span>
        ),
      },
    ],
    [now],
  );

  const table = useReactTable({
    data: rows,
    columns,
    state: { sorting },
    onSortingChange: setSorting,
    getCoreRowModel: getCoreRowModel(),
    getSortedRowModel: getSortedRowModel(),
    getRowId: (r) => r.id,
  });
  const tableRows = table.getRowModel().rows;

  const scrollRef = useRef<HTMLDivElement>(null);
  const virtualizer = useVirtualizer({
    count: tableRows.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => 52,
    overscan: 12,
  });
  const items = virtualizer.getVirtualItems();
  const lastIndex = items.at(-1)?.index ?? 0;
  useEffect(() => {
    if (lastIndex >= tableRows.length - 20 && list.hasNextPage && !list.isFetchingNextPage) void list.fetchNextPage();
  }, [lastIndex, tableRows.length, list]);

  const gridTemplate = table
    .getVisibleLeafColumns()
    .map((c) => (c.id === "last" ? `minmax(${c.getSize()}px, 1fr)` : `${c.getSize()}px`))
    .join(" ");

  const anyFilter = FILTER_KEYS.some((k) => sp.get(k));

  return (
    <div className="flex h-full min-h-0 flex-col gap-3">
      <KpiStrip />

      <section aria-label="Filters" className="flex flex-col gap-2 rounded-xl border border-border bg-card p-3">
        <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="Saved views">
          <span className="mr-1 text-xs font-medium text-muted-foreground">Views:</span>
          {SAVED_VIEWS.map((v) => (
            <Button key={v.id} size="sm" variant={view === v.id ? "default" : "outline"} aria-pressed={view === v.id} onClick={() => applyView(v.id)}>
              {v.label}
            </Button>
          ))}
          {anyFilter ? (
            <Button size="sm" variant="ghost" onClick={() => setSp(new URLSearchParams(), { replace: true })}>
              <X /> Clear
            </Button>
          ) : null}
          <span className="ml-auto text-xs text-muted-foreground" aria-live="polite">
            {rows.length} of {total} shipments
          </span>
        </div>
        <div className="grid grid-cols-2 gap-2 sm:grid-cols-4 lg:grid-cols-7">
          <form
            className="col-span-2 flex flex-col gap-1 sm:col-span-4 lg:col-span-1"
            onSubmit={(e) => {
              e.preventDefault();
              setFilter("q", search.trim());
            }}
          >
            <Label htmlFor="f-q">AWB search</Label>
            <div className="relative">
              <Search className="pointer-events-none absolute left-2.5 top-2.5 size-4 text-muted-foreground" aria-hidden />
              <Input id="f-q" value={search} onChange={(e) => setSearch(e.target.value)} onBlur={() => setFilter("q", search.trim())} placeholder="DLV…" className="pl-8 font-mono" />
            </div>
          </form>
          <FilterSelect id="state" label="State" value={filters.state} onChange={setFilter} options={STATES.map((s) => [s, s.replaceAll("_", " ")])} />
          <FilterSelect id="reason" label="Reason" value={filters.reason} onChange={setFilter} options={REASONS.map((r) => [r, REASON_LABEL[r]])} />
          <FilterSelect id="language" label="Language" value={filters.language} onChange={setFilter} options={LANGS.map((l) => [l, LANG_LABEL[l]])} />
          <FilterSelect id="brand" label="Brand" value={filters.brand} onChange={setFilter} options={(brands.data ?? []).map((b) => [b.brand, b.brand])} />
          <FilterSelect id="flag" label="Flag" value={filters.flag} onChange={setFilter} options={FLAGS.map((f) => [f, FLAG_LABEL[f]])} />
          <FilterSelect
            id="outcome"
            label="Outcome"
            value={filters.outcome}
            onChange={setFilter}
            options={[["rescued", "Rescued (any)"], ...(Object.entries(OUTCOME_LABEL) as [string, string][])]}
          />
        </div>
      </section>

      {list.isError ? <ErrorBox error={list.error} /> : null}

      <div className="min-h-[320px] flex-1 overflow-hidden rounded-xl border border-border bg-card">
        <div ref={scrollRef} className="h-full overflow-auto" role="table" aria-label="Conversation queue" aria-rowcount={tableRows.length + 1}>
          <div role="rowgroup" className="sticky top-0 z-10 min-w-max border-b border-border bg-muted/95 backdrop-blur">
            {table.getHeaderGroups().map((hg) => (
              <div key={hg.id} role="row" className="grid" style={{ gridTemplateColumns: gridTemplate }}>
                {hg.headers.map((h) => {
                  const sorted = h.column.getIsSorted();
                  return (
                    <div
                      key={h.id}
                      role="columnheader"
                      aria-sort={sorted === "asc" ? "ascending" : sorted === "desc" ? "descending" : undefined}
                      className="px-3 py-2 text-left text-[11px] font-semibold uppercase tracking-wide text-muted-foreground"
                    >
                      {h.column.getCanSort() ? (
                        <button type="button" onClick={h.column.getToggleSortingHandler()} className="inline-flex items-center gap-1 rounded hover:text-foreground">
                          {flexRender(h.column.columnDef.header, h.getContext())}
                          {sorted === "asc" ? <ArrowUp className="size-3" aria-hidden /> : sorted === "desc" ? <ArrowDown className="size-3" aria-hidden /> : null}
                        </button>
                      ) : (
                        flexRender(h.column.columnDef.header, h.getContext())
                      )}
                    </div>
                  );
                })}
              </div>
            ))}
          </div>
          <div role="rowgroup" className="relative min-w-max" style={{ height: virtualizer.getTotalSize() }}>
            {items.map((vi) => {
              const row = tableRows[vi.index];
              const ch = changedAt(row.id);
              const flash = ch !== undefined && now - ch < 2500;
              return (
                <div
                  key={row.id + (flash ? `-${ch}` : "")}
                  role="row"
                  tabIndex={0}
                  aria-rowindex={vi.index + 2}
                  data-index={vi.index}
                  onClick={() => nav(`/ops/c/${row.id}`)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      nav(`/ops/c/${row.id}`);
                    }
                  }}
                  className={cn(
                    "absolute left-0 top-0 grid w-full cursor-pointer items-center border-b border-border text-sm hover:bg-accent focus-visible:bg-accent",
                    flash && "animate-flash",
                    row.original.flags.includes("needs_human") && "border-l-2 border-l-orange-500",
                  )}
                  style={{ transform: `translateY(${vi.start}px)`, height: vi.size, gridTemplateColumns: gridTemplate }}
                >
                  {row.getVisibleCells().map((cell) => (
                    <div key={cell.id} role="cell" className="min-w-0 px-3">
                      {flexRender(cell.column.columnDef.cell, cell.getContext())}
                    </div>
                  ))}
                </div>
              );
            })}
          </div>
          {list.isPending ? <div className="p-6 text-sm text-muted-foreground">Loading queue…</div> : null}
          {!list.isPending && rows.length === 0 ? <div className="p-6 text-sm text-muted-foreground">No shipments match these filters.</div> : null}
        </div>
      </div>
    </div>
  );
}

function FilterSelect({
  id,
  label,
  value,
  options,
  onChange,
}: {
  id: string;
  label: string;
  value: string | undefined;
  options: [string, string][];
  onChange: (k: string, v: string) => void;
}) {
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <Label htmlFor={`f-${id}`}>{label}</Label>
      <Select id={`f-${id}`} value={value ?? ""} onChange={(e) => onChange(id, e.target.value)}>
        <option value="">All</option>
        {options.map(([v, l]) => (
          <option key={v} value={v}>
            {l}
          </option>
        ))}
      </Select>
    </div>
  );
}
