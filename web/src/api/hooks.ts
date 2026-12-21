import { useCallback } from "react";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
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
  Insights,
  Kpis,
  Me,
  Message,
  Metrics,
  OpsStreamEvent,
  Privacy,
  Resilience,
  Settings,
  Slot,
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

export function usePrivacy(id: string) {
  return useQuery<Privacy, ApiError>({
    queryKey: keys.privacy(id),
    queryFn: () => api.get<Privacy>(`/api/ops/privacy/${enc(id)}`),
  });
}

// ---------- live stream ----------

const OPS_EVENTS = ["conversation.updated", "message.created", "timeline.appended", "metrics.tick", "resilience.tick"];

export function useOpsStream(enabled: boolean) {
  const qc = useQueryClient();
  const onEvent = useCallback(
    (type: string, data: unknown) => applyOpsEvent(qc, { type, data } as OpsStreamEvent),
    [qc],
  );
  return useEventStream(enabled ? "/api/ops/stream" : null, OPS_EVENTS, onEvent);
}
