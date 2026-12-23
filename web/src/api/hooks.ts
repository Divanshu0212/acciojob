import { useCallback, useEffect, useRef } from "react";
import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, qs } from "./client";
import { applyOpsEvent, keys, type ListData } from "./cache";
import { useEventStream } from "./sse";
import type {
  ActionResponse,
  BrandConfig,
  Chaos,
  ConversationDetail,
  ConversationFilters,
  ConversationListResponse,
  ConversationSummary,
  Handoff,
  Incident,
  Insights,
  Kpis,
  Me,
  Message,
  Metrics,
  OpsStreamEvent,
  Privacy,
  QueueStatus,
  Resilience,
  Settings,
  Slot,
  StartBatchResponse,
  TmsTimeline,
} from "./types";

const enc = encodeURIComponent;

// ---------- auth ----------

export function useMe() {
  return useQuery<Me, ApiError>({
    queryKey: keys.me,
    queryFn: () => api.get<Me>("/api/ops/me"),
    retry: false,
    staleTime: 60_000,
  });
}

export function useLogin() {
  const qc = useQueryClient();
  return useMutation<Me, ApiError, { username: string; password: string }>({
    mutationFn: async (body) => {
      await api.post("/api/ops/login", body);
      return api.get<Me>("/api/ops/me");
    },
    onSuccess: (me) => qc.setQueryData(keys.me, me),
  });
}

export function useLogout() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => api.post("/api/ops/logout"),
    onSettled: () => {
      qc.clear();
    },
  });
}

// ---------- conversations ----------

export const PAGE_SIZE = 200;

export function useConversations(filters: ConversationFilters) {
  return useInfiniteQuery<ConversationListResponse, ApiError, ListData, ReturnType<typeof keys.conversations>, string | null>({
    queryKey: keys.conversations(filters),
    queryFn: ({ pageParam }) =>
      api.get<ConversationListResponse>(`/api/ops/conversations${qs({ ...filters, cursor: pageParam, limit: PAGE_SIZE })}`),
    initialPageParam: null,
    getNextPageParam: (last) => last.next_cursor,
  });
}

export function useConversation(id: string) {
  return useQuery<ConversationDetail, ApiError>({
    queryKey: keys.conversation(id),
    queryFn: () => api.get<ConversationDetail>(`/api/ops/conversations/${enc(id)}`),
  });
}

/** The shipment's history as the TMS has it; loads on its own so a slow TMS never holds up the page. */
export function useTmsTimeline(id: string) {
  return useQuery<TmsTimeline, ApiError>({
    queryKey: keys.tmsTimeline(id),
    queryFn: () => api.get<TmsTimeline>(`/api/ops/conversations/${enc(id)}/tms-timeline`),
    refetchInterval: (q) => (q.state.data?.stale ? 20_000 : false),
  });
}

/** The handoff card; asked for only while a person has, or should take, the conversation. */
export function useHandoff(id: string, enabled: boolean) {
  return useQuery<Handoff | null, ApiError>({
    queryKey: keys.handoff(id),
    queryFn: async () => (await api.get<{ handoff: Handoff | null }>(`/api/ops/conversations/${enc(id)}/handoff`)).handoff,
    enabled,
  });
}

/**
 * The "What happened?" report. It comes from our own records at once; when we
 * hold no current copy of the shipment, the TMS is read next and the report is
 * replaced, because the TMS may show something else. Nothing is kept after the
 * page closes: each opening is a request, and so an audit entry.
 */
export function useIncident(id: string) {
  const path = `/api/ops/conversations/${enc(id)}/incident`;
  const own = useQuery<Incident, ApiError>({
    queryKey: keys.incident(id),
    queryFn: () => api.get<Incident>(path),
    staleTime: 0,
    gcTime: 0,
  });
  const tms = useQuery<Incident, ApiError>({
    queryKey: keys.incidentTms(id),
    queryFn: () => api.get<Incident>(`${path}?tms=read`),
    enabled: own.data?.tms.state === "not_read",
    staleTime: Infinity,
    gcTime: 0,
  });
  return {
    report: tms.data ?? own.data,
    error: own.error,
    checkingTms: tms.isFetching,
    tmsError: tms.error,
    checkAgain: () => void tms.refetch(),
  };
}

// ---------- waiting queue ----------

/** Tab counts and intake status, for the filters every tab shares. */
export function useQueueStatus(f: Pick<ConversationFilters, "reason" | "language" | "brand" | "q">) {
  const { reason, language, brand, q } = f;
  return useQuery<QueueStatus, ApiError>({
    queryKey: keys.queueStatus({ reason, language, brand, q }),
    queryFn: () => api.get<QueueStatus>(`/api/ops/queue${qs({ reason, language, brand, q })}`),
    refetchInterval: 60_000, // the contact window opens and closes without an event
    placeholderData: keepPreviousData,
  });
}

/** Errors after which the row is no longer in the queue. */
const LEFT_QUEUE = new Set(["closed_in_tms", "opted_out", "not_found", "not_waiting"]);

export function useStartOne() {
  const qc = useQueryClient();
  return useMutation<ConversationSummary, ApiError, { row: ConversationSummary; outside_window?: boolean }>({
    mutationFn: ({ row, outside_window }) => api.post<ConversationSummary>(`/api/ops/queue/${enc(row.id)}/start`, { outside_window }),
    onSuccess: (s) => applyOpsEvent(qc, { type: "conversation.updated", data: s }),
    onError: (e, { row }) => {
      if (LEFT_QUEUE.has(e.code)) {
        applyOpsEvent(qc, { type: "queue.updated", data: { added: [], starting: [], stopped: [{ id: row.id, reason: e.code, removed: true }] } });
      }
    },
  });
}

export function useStartBatch() {
  const qc = useQueryClient();
  return useMutation<StartBatchResponse, ApiError, { ids: string[]; outside_window?: boolean }>({
    mutationFn: (body) => api.post<StartBatchResponse>("/api/ops/queue/start", body),
    onSuccess: (r) => applyOpsEvent(qc, { type: "queue.updated", data: { added: [], starting: r.accepted, stopped: [] } }),
  });
}

function useSummaryMutation<B>(id: string, path: string) {
  const qc = useQueryClient();
  return useMutation<ConversationSummary, ApiError, B>({
    mutationFn: (body) => api.post<ConversationSummary>(`/api/ops/conversations/${enc(id)}/${path}`, body ?? {}),
    onSuccess: (s) => applyOpsEvent(qc, { type: "conversation.updated", data: s }),
  });
}

export const useTakeover = (id: string) => useSummaryMutation<void>(id, "takeover");
export const useHandback = (id: string) => useSummaryMutation<void>(id, "handback");

export function useReply(id: string) {
  const qc = useQueryClient();
  return useMutation<Message, ApiError, { text: string }>({
    mutationFn: (body) => api.post<Message>(`/api/ops/conversations/${enc(id)}/reply`, body),
    onSuccess: (m) => applyOpsEvent(qc, { type: "message.created", data: { conversation_id: id, message: m } }),
  });
}

export type ActionKind = "reattempt" | "address" | "prepaid" | "rto" | "approve";
export type ActionBody =
  | { kind: "reattempt"; date: string; slot: Slot }
  | { kind: "address"; line1: string; landmark: string; city: string; pincode: string }
  | { kind: "prepaid" }
  | { kind: "rto"; reason: string }
  | { kind: "approve"; write_id: string };

export function useAction(id: string) {
  const qc = useQueryClient();
  return useMutation<ActionResponse, ApiError, ActionBody>({
    mutationFn: ({ kind, ...body }) => {
      const path = kind === "approve" ? "approve" : `actions/${kind}`;
      return api.post<ActionResponse>(`/api/ops/conversations/${enc(id)}/${path}`, body);
    },
    onSuccess: (r) => {
      applyOpsEvent(qc, { type: "conversation.updated", data: r.conversation });
      qc.setQueryData<ConversationDetail>(keys.conversation(id), (d) => {
        if (!d) return d;
        const exists = d.writes.some((w) => w.id === r.write.id);
        return { ...d, writes: exists ? d.writes.map((w) => (w.id === r.write.id ? r.write : w)) : [...d.writes, r.write] };
      });
    },
  });
}

export function useStartCall(id: string) {
  return useMutation<{ call_id: string }, ApiError, void>({
    mutationFn: () => api.post<{ call_id: string }>(`/api/ops/conversations/${enc(id)}/call`),
  });
}

// ---------- metrics / resilience / insights ----------

export function useMetrics(params: { from?: string; to?: string; brand?: string }) {
  return useQuery<Metrics, ApiError>({
    queryKey: keys.metrics(params),
    queryFn: () => api.get<Metrics>(`/api/ops/metrics${qs(params)}`),
  });
}

/** Live KPIs: seeded from /metrics, then replaced by metrics.tick events. */
export function useKpis() {
  return useQuery<Kpis, ApiError>({
    queryKey: keys.kpis,
    queryFn: async () => (await api.get<Metrics>("/api/ops/metrics")).kpis,
    staleTime: Infinity,
  });
}

export function useResilience() {
  return useQuery<Resilience, ApiError>({
    queryKey: keys.resilience,
    queryFn: () => api.get<Resilience>("/api/ops/resilience"),
    staleTime: Infinity,
  });
}

export function useInsights() {
  return useQuery<Insights, ApiError>({ queryKey: keys.insights, queryFn: () => api.get<Insights>("/api/ops/insights") });
}

// ---------- brands / settings ----------

export function useBrands() {
  return useQuery<BrandConfig[], ApiError>({ queryKey: keys.brands, queryFn: () => api.get<BrandConfig[]>("/api/ops/brands") });
}

export function useSaveBrand() {
  const qc = useQueryClient();
  return useMutation<BrandConfig, ApiError, BrandConfig>({
    mutationFn: (b) => api.put<BrandConfig>(`/api/ops/brands/${enc(b.brand)}`, b),
    onSuccess: (b) => {
      qc.setQueryData<BrandConfig[]>(keys.brands, (list) => list?.map((x) => (x.brand === b.brand ? b : x)));
      qc.setQueryData(keys.brand(b.brand), b);
      void qc.invalidateQueries({ queryKey: keys.settings });
    },
  });
}

export function useSettings() {
  return useQuery<Settings, ApiError>({ queryKey: keys.settings, queryFn: () => api.get<Settings>("/api/ops/settings") });
}

export function useKillSwitch() {
  const qc = useQueryClient();
  return useMutation<Settings, ApiError, { brand?: string; enabled: boolean }>({
    mutationFn: (body) => api.post<Settings>("/api/ops/settings/kill-switch", body),
    onSuccess: (s) => {
      qc.setQueryData(keys.settings, s);
      void qc.invalidateQueries({ queryKey: keys.brands });
    },
  });
}

export function useChaos() {
  const qc = useQueryClient();
  return useMutation<Settings, ApiError, Chaos>({
    mutationFn: (body) => api.post<Settings>("/api/ops/settings/chaos", body),
    onSuccess: (s) => {
      qc.setQueryData(keys.settings, s);
      qc.setQueryData<Resilience>(keys.resilience, (r) => (r ? { ...r, chaos: s.chaos } : r));
    },
  });
}

export function useTick() {
  return useMutation<{ fired: number }, ApiError, void>({ mutationFn: () => api.post<{ fired: number }>("/api/ops/tick") });
}

export interface ReconcileResult {
  settled: number;
  succeeded: number;
  failed: number;
  open: number;
}

/** Settle open TMS writes now instead of waiting for the 30 s job. */
export function useReconcile() {
  const qc = useQueryClient();
  return useMutation<ReconcileResult, ApiError, void>({
    mutationFn: () => api.post<ReconcileResult>("/api/ops/reconcile"),
    onSuccess: () => void qc.invalidateQueries({ queryKey: keys.resilience }),
  });
}

export function usePrivacy(id: string) {
  return useQuery<Privacy, ApiError>({
    queryKey: keys.privacy(id),
    queryFn: () => api.get<Privacy>(`/api/ops/privacy/${enc(id)}`),
  });
}

// ---------- live stream ----------

const OPS_EVENTS = ["conversation.updated", "queue.updated", "message.created", "timeline.appended", "metrics.tick", "resilience.tick"];

export function useOpsStream(enabled: boolean) {
  const qc = useQueryClient();
  const onEvent = useCallback(
    (type: string, data: unknown) => applyOpsEvent(qc, { type, data } as OpsStreamEvent),
    [qc],
  );
  const status = useEventStream(enabled ? "/api/ops/stream" : null, OPS_EVENTS, onEvent);
  // After a gap the server replays what it still has; refetch in case it could not.
  const lost = useRef(false);
  useEffect(() => {
    if (status === "reconnecting") lost.current = true;
    if (status === "open" && lost.current) {
      lost.current = false;
      for (const queryKey of [keys.conversationsAll, keys.queueStatusAll, ["conversation"]]) void qc.invalidateQueries({ queryKey });
    }
  }, [status, qc]);
  return status;
}
