import { useVirtualizer } from "@tanstack/react-virtual";
import { ArrowDown, Search, SlidersHorizontal, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState, useSyncExternalStore, type KeyboardEvent, type ReactNode } from "react";
import { useNavigate, useSearchParams } from "react-router";
import { changedAt, changesVersion, subscribeChanges } from "@/api/changes";
import { useBrands, useConversations, useQueueStatus } from "@/api/hooks";
import type { ConversationFilters, ConversationSummary, QueueSort, QueueView } from "@/api/types";
import { ReasonBadge } from "@/components/badges";
import { KpiStrip } from "@/components/KpiStrip";
import { ErrorBox } from "@/components/states";
import { Button } from "@/components/ui/button";
import { Input, Label, Select } from "@/components/ui/input";
import { FLAG_LABEL, FLAGS, LANG_LABEL, LANGS, OUTCOME_LABEL, REASON_LABEL, REASONS, STATES } from "@/lib/labels";
import { useMediaQuery } from "@/lib/useMediaQuery";
import { useNow } from "@/lib/useNow";
import { cn, formatINR, formatNumber } from "@/lib/utils";
import { LangCell, NoteCell, RiskCell, SlaCell, StartButton, StateCell } from "./queue/cells";
import { NightDialog, StartBar, StartResult, useStarter, type Starter } from "./queue/StartBar";
import { emptyText, formatAge, SAVED_VIEWS, tabCount, TABS } from "./queue/text";

const SHARED_KEYS = ["reason", "language", "brand", "q"] as const; // the tab counts follow these
const ROW_KEYS = ["state", "flag", "outcome"] as const; // these narrow one tab further
const SORTS: { id: QueueSort; label: string }[] = [
  { id: "priority", label: "₹ at risk" },
  { id: "sla", label: "SLA, due first" },
  { id: "oldest", label: "Oldest attempt" },
  { id: "recent", label: "Latest activity" },
];

interface Column {
  id: string;
  header: string;
  width: string;
  sort?: QueueSort;
  cell: (r: ConversationSummary, now: number, starter: Starter) => ReactNode;
}

// The widths add up to less than a 1280 px screen leaves beside the menu, so
// that the Start button is in view without scrolling sideways.
const COLUMNS: Column[] = [
  {
    id: "awb",
    header: "Shipment",
    width: "156px",
    cell: (r) => (
      <div className="min-w-0">
        <div className="truncate font-mono text-xs font-medium">{r.awb}</div>
        <div className="truncate text-[11px] text-muted-foreground" title={`${r.brand}, attempt ${r.attempt_no}`}>
          {r.brand} · try {r.attempt_no}
        </div>
      </div>
    ),
  },
  { id: "risk", header: "₹ at risk", width: "134px", sort: "priority", cell: (r) => <RiskCell row={r} /> },
  {
    id: "reason",
    header: "Reason",
    width: "128px",
    cell: (r) => (
      <span title={r.courier_remark}>
        <ReasonBadge reason={r.reason_code} />
      </span>
    ),
  },
  { id: "lang", header: "Lang", width: "62px", cell: (r) => <LangCell row={r} /> },
  { id: "state", header: "State", width: "152px", cell: (r) => <StateCell row={r} /> },
  { id: "note", header: "Last message", width: "minmax(150px, 1fr)", sort: "recent", cell: (r) => <NoteCell row={r} /> },
  {
    id: "age",
    header: "Age",
    width: "58px",
    sort: "oldest",
    cell: (r, now) => (
      <span className="whitespace-nowrap text-xs tabular-nums text-muted-foreground" title={`Attempted ${new Date(r.attempted_at).toLocaleString()}`}>
        {formatAge(r.attempted_at, now)}
      </span>
    ),
  },
  { id: "sla", header: "SLA", width: "88px", sort: "sla", cell: (r, now) => <SlaCell row={r} now={now} /> },
  { id: "action", header: "", width: "104px", cell: (r, _now, st) => <StartButton row={r} busy={st.busy.has(r.id)} onStart={st.startRow} /> },
];
const GRID = COLUMNS.map((c) => c.width).join(" ");

export default function QueuePage() {
  const [sp, setSp] = useSearchParams();
  const now = useNow(1000);
  const tab = (TABS.some((t) => t.id === sp.get("tab")) ? sp.get("tab") : "") as QueueView | "";
  const saved = SAVED_VIEWS.find((v) => v.id === sp.get("saved"));
  const sort = (SORTS.find((s) => s.id === sp.get("sort"))?.id ?? "priority") as QueueSort;
  const filters = useMemo(() => {
    const f: ConversationFilters = { ...saved?.filters() };
    for (const k of [...SHARED_KEYS, ...ROW_KEYS]) {
      const v = sp.get(k);
      if (v) f[k] = v;
    }
    if (tab) f.view = tab;
    if (sort !== "priority") f.sort = sort;
    return f;
  }, [sp, saved, tab, sort]);

  const list = useConversations(filters);
  const status = useQueueStatus(filters);
  const starter = useStarter(status.data);
  const rows = useMemo(() => list.data?.pages.flatMap((p) => p.items) ?? [], [list.data]);
  useSyncExternalStore(subscribeChanges, changesVersion);

  // Rows move between Waiting and Scheduled when contact hours open or close.
  const open = status.data?.window?.open;
  const wasOpen = useRef(open);
  const refetch = list.refetch;
  useEffect(() => {
    if (wasOpen.current !== undefined && open !== undefined && open !== wasOpen.current) void refetch();
    wasOpen.current = open;
  }, [open, refetch]);

  const update = (change: (next: URLSearchParams) => void) => {
    const next = new URLSearchParams(sp);
    change(next);
    setSp(next, { replace: true });
  };
  const setFilter = (k: string, v: string) =>
    update((next) => {
      if (v) next.set(k, v);
      else next.delete(k);
      if (!SHARED_KEYS.includes(k as (typeof SHARED_KEYS)[number])) next.delete("saved");
    });
  const pickTab = (id: string) =>
    update((next) => {
      for (const k of [...ROW_KEYS, "saved", "tab"]) next.delete(k);
      if (id) next.set("tab", id);
    });
  const pickSaved = (id: string) =>
    update((next) => {
      for (const k of [...ROW_KEYS, "tab"]) next.delete(k);
      if (saved?.id === id) next.delete("saved");
      else next.set("saved", id);
    });
  const setSort = (id: QueueSort) => update((next) => (id === "priority" ? next.delete("sort") : next.set("sort", id)));

  const narrowed = [...SHARED_KEYS, ...ROW_KEYS].filter((k) => sp.get(k)).length + (saved ? 1 : 0);
  // The page total is patched by live events; the tab count is the server's own.
  const rowFilters = ROW_KEYS.some((k) => sp.get(k)) || saved;
  const total = list.hasNextPage ? (rowFilters ? undefined : tabCount(status.data, tab)) ?? list.data?.pages[0]?.total ?? 0 : rows.length;

  return (
    <div className="flex flex-col gap-3 lg:h-full lg:min-h-0">
      <KpiStrip />

      <section aria-label="Queue" className="flex flex-col gap-2.5 rounded-xl border border-border bg-card p-3">
        <div className="flex flex-wrap items-center gap-1.5" role="group" aria-label="Queue tabs">
          {TABS.map((t) => {
            const n = tabCount(status.data, t.id);
            const on = !saved && tab === t.id;
            return (
              <Button key={t.id} size="sm" variant={on ? "default" : "ghost"} aria-pressed={on} onClick={() => pickTab(t.id)}>
                {t.label}
                <span
                  className={cn(
                    "min-w-5 rounded-full px-1.5 py-0.5 text-center text-[11px] font-semibold leading-none tabular-nums",
                    on ? "bg-white/20" : t.id === "needs_human" && n ? "bg-orange-500/20 text-orange-800 dark:text-orange-300" : "bg-muted text-muted-foreground",
                  )}
                >
                  {n === undefined ? "…" : formatNumber(n)}
                </span>
              </Button>
            );
          })}
          <span className="mx-1 hidden h-5 w-px bg-border sm:block" aria-hidden />
          {SAVED_VIEWS.map((v) => (
            <Button key={v.id} size="sm" variant={saved?.id === v.id ? "default" : "outline"} aria-pressed={saved?.id === v.id} onClick={() => pickSaved(v.id)}>
              {v.label}
            </Button>
          ))}
          {narrowed ? (
            <Button size="sm" variant="ghost" onClick={() => update((n) => [...SHARED_KEYS, ...ROW_KEYS, "saved"].forEach((k) => n.delete(k)))}>
              <X /> Clear filters
            </Button>
          ) : null}
          <span className="ml-auto whitespace-nowrap text-xs tabular-nums text-muted-foreground" title="Shipments loaded, of all in this list. More load as you scroll.">
            {list.isPending ? "Loading…" : `${formatNumber(rows.length)} of ${formatNumber(total)}`}
          </span>
        </div>
        <Filters filters={filters} sort={sort} narrowed={narrowed} onFilter={setFilter} onSort={setSort} />
      </section>

      {status.data && (tab === "waiting" || tab === "scheduled") ? <StartBar status={status.data} rows={rows} starter={starter} /> : null}
      <StartResult starter={starter} />
      <NightDialog starter={starter} status={status.data} />
      {list.isError ? <ErrorBox error={list.error} /> : null}

      <QueueTable
        rows={rows}
        now={now}
        sort={sort}
        onSort={setSort}
        starter={starter}
        loadMore={() => {
          if (list.hasNextPage && !list.isFetchingNextPage) void list.fetchNextPage();
        }}
      >
        {list.isPending ? "Loading queue…" : rows.length === 0 && !list.isError ? emptyText(tab, narrowed > 0, status.data) : null}
      </QueueTable>
    </div>
  );
}

function QueueTable({
  rows,
  now,
  sort,
  onSort,
  starter,
  loadMore,
  children,
}: {
  rows: ConversationSummary[];
  now: number;
  sort: QueueSort;
  onSort: (s: QueueSort) => void;
  starter: Starter;
  loadMore: () => void;
  children: ReactNode;
}) {
  const nav = useNavigate();
  const narrow = useMediaQuery("(max-width: 767px)");
  const scrollRef = useRef<HTMLDivElement>(null);
  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => (narrow ? 128 : 56),
    overscan: 12,
    getItemKey: (i) => rows[i].id,
  });
  useEffect(() => virtualizer.measure(), [narrow, virtualizer]);
  const items = virtualizer.getVirtualItems();
  const lastIndex = items.at(-1)?.index ?? 0;
  useEffect(() => {
    if (rows.length && lastIndex >= rows.length - 20) loadMore();
  }, [lastIndex, rows.length, loadMore]);

  return (
    <div className="h-[70vh] min-h-[320px] overflow-hidden rounded-xl border border-border bg-card lg:h-auto lg:flex-1">
      <div ref={scrollRef} className="h-full overflow-auto" role="table" aria-label="Conversation queue" aria-rowcount={rows.length + 1}>
        {narrow ? null : (
          <div role="rowgroup" className="sticky top-0 z-10 min-w-max border-b border-border bg-muted/95 backdrop-blur">
            <div role="row" className="grid" style={{ gridTemplateColumns: GRID }}>
              {COLUMNS.map((c) => (
                <div
                  key={c.id}
                  role="columnheader"
                  aria-sort={c.sort && c.sort === sort ? (sort === "priority" || sort === "recent" ? "descending" : "ascending") : undefined}
                  className="whitespace-nowrap px-3 py-2 text-left text-[11px] font-semibold uppercase tracking-wide text-muted-foreground"
                >
                  {c.sort ? (
                    <button type="button" onClick={() => onSort(c.sort!)} className={cn("inline-flex items-center gap-1 rounded uppercase tracking-wide hover:text-foreground", c.sort === sort && "text-foreground")}>
                      {c.header}
                      {c.sort === sort ? <ArrowDown className="size-3" aria-hidden /> : null}
                    </button>
                  ) : (
                    c.header || <span className="sr-only">Action</span>
                  )}
                </div>
              ))}
            </div>
          </div>
        )}
        <div role="rowgroup" className={cn("relative", !narrow && "min-w-max")} style={{ height: virtualizer.getTotalSize() }}>
          {items.map((vi) => {
            const r = rows[vi.index];
            const ch = changedAt(r.id);
            const flash = ch !== undefined && now - ch < 2500;
            const openRow = () => nav(`/ops/c/${r.id}`);
            // A waiting NDR has no conversation to open yet.
            const interactive = r.queue
              ? {}
              : {
                  tabIndex: 0,
                  onClick: openRow,
                  onKeyDown: (e: KeyboardEvent) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      openRow();
                    }
                  },
                };
            return (
              <div
                key={r.id + (flash ? `-${ch}` : "")}
                role="row"
                aria-rowindex={vi.index + 2}
                data-index={vi.index}
                {...interactive}
                className={cn(
                  "absolute left-0 top-0 w-full border-b border-border text-sm",
                  r.queue ? "" : "cursor-pointer hover:bg-accent focus-visible:bg-accent",
                  flash && "animate-flash",
                  r.view === "needs_human" && "border-l-2 border-l-orange-500",
                  narrow ? "" : "grid items-center",
                )}
                style={{ transform: `translateY(${vi.start}px)`, height: vi.size, gridTemplateColumns: narrow ? undefined : GRID }}
              >
                {narrow ? (
                  <Card row={r} now={now} starter={starter} />
                ) : (
                  COLUMNS.map((c) => (
                    <div key={c.id} role="cell" className="min-w-0 px-3">
                      {c.cell(r, now, starter)}
                    </div>
                  ))
                )}
              </div>
            );
          })}
        </div>
        {children ? <div className="p-6 text-sm text-muted-foreground">{children}</div> : null}
      </div>
    </div>
  );
}

/** A queue row on a phone. */
function Card({ row: r, now, starter }: { row: ConversationSummary; now: number; starter: Starter }) {
  return (
    <div role="cell" className="flex h-full flex-col justify-center gap-1 px-3">
      <div className="flex items-center justify-between gap-2">
        <span className="min-w-0 truncate">
          <span className="font-mono text-xs font-medium">{r.awb}</span> <span className="text-xs text-muted-foreground">{r.brand}</span>
        </span>
        <span className="shrink-0 font-medium tabular-nums">{formatINR(r.priority)}</span>
      </div>
      <div className="flex items-center gap-1.5">
        <ReasonBadge reason={r.reason_code} />
        <LangCell row={r} />
        <span className="ml-auto shrink-0 text-xs text-muted-foreground">
          {formatAge(r.attempted_at, now)} old
          {r.sla_due_at && r.view !== "done" ? (
            <>
              {" · "}due <SlaCell row={r} now={now} />
            </>
          ) : null}
        </span>
      </div>
      <div className="flex items-center justify-between gap-2">
        <div className="min-w-0">
          <StateCell row={r} />
        </div>
        <StartButton row={r} busy={starter.busy.has(r.id)} onStart={starter.startRow} />
      </div>
      {r.queue ? null : (
        <div className="[&_span]:line-clamp-1">
          <NoteCell row={r} />
        </div>
      )}
    </div>
  );
}

function Filters({
  filters,
  sort,
  narrowed,
  onFilter,
  onSort,
}: {
  filters: ConversationFilters;
  sort: QueueSort;
  narrowed: number;
  onFilter: (k: string, v: string) => void;
  onSort: (s: QueueSort) => void;
}) {
  const brands = useBrands();
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState(filters.q ?? "");
  useEffect(() => setSearch(filters.q ?? ""), [filters.q]);
  return (
    <>
      <Button size="sm" variant="outline" className="self-start md:hidden" aria-expanded={open} aria-controls="queue-filters" onClick={() => setOpen((o) => !o)}>
        <SlidersHorizontal /> Filters and order{narrowed ? ` (${narrowed})` : ""}
      </Button>
      <div id="queue-filters" className={cn("grid-cols-2 gap-2 md:grid md:grid-cols-4 xl:grid-cols-8", open ? "grid" : "hidden")}>
        <form
          className="col-span-2 flex flex-col gap-1 md:col-span-1"
          onSubmit={(e) => {
            e.preventDefault();
            onFilter("q", search.trim());
          }}
        >
          <Label htmlFor="f-q">AWB starts with</Label>
          <div className="relative">
            <Search className="pointer-events-none absolute left-2.5 top-2.5 size-4 text-muted-foreground" aria-hidden />
            <Input id="f-q" value={search} onChange={(e) => setSearch(e.target.value)} onBlur={() => search.trim() !== (filters.q ?? "") && onFilter("q", search.trim())} placeholder="DLV…" className="pl-8 font-mono" />
          </div>
        </form>
        <FilterSelect id="reason" label="Reason" value={filters.reason} onChange={onFilter} options={REASONS.map((r) => [r, REASON_LABEL[r]])} />
        <FilterSelect id="language" label="Language" value={filters.language} onChange={onFilter} options={LANGS.map((l) => [l, LANG_LABEL[l]])} />
        <FilterSelect id="brand" label="Brand" value={filters.brand} onChange={onFilter} options={(brands.data ?? []).map((b) => [b.brand, b.brand])} />
        <FilterSelect id="state" label="State" value={filters.state} onChange={onFilter} options={STATES.map((s) => [s, s.replaceAll("_", " ")])} />
        <FilterSelect id="flag" label="Flag" value={filters.flag} onChange={onFilter} options={FLAGS.map((f) => [f, FLAG_LABEL[f]])} />
        <FilterSelect id="outcome" label="Outcome" value={filters.outcome} onChange={onFilter} options={[["rescued", "Rescued (any)"], ...(Object.entries(OUTCOME_LABEL) as [string, string][])]} />
        <div className="flex min-w-0 flex-col gap-1">
          <Label htmlFor="f-sort">Order by</Label>
          <Select id="f-sort" value={sort} onChange={(e) => onSort(e.target.value as QueueSort)}>
            {SORTS.map((s) => (
              <option key={s.id} value={s.id}>
                {s.label}
              </option>
            ))}
          </Select>
        </div>
      </div>
    </>
  );
}

function FilterSelect({ id, label, value, options, onChange }: { id: string; label: string; value: string | undefined; options: [string, string][]; onChange: (k: string, v: string) => void }) {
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
