import { lazy, Suspense } from "react";
import { BrowserRouter, Navigate, Route, Routes } from "react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiError } from "./api/client";
import { OpsLayout } from "./components/Layout";
import { Loading } from "./components/states";
import { TooltipProvider } from "./components/ui/tooltip";

const ChatPage = lazy(() => import("./pages/chat/ChatPage"));
const LoginPage = lazy(() => import("./pages/ops/LoginPage"));
const QueuePage = lazy(() => import("./pages/ops/QueuePage"));
const ConversationPage = lazy(() => import("./pages/ops/ConversationPage"));
const IncidentPage = lazy(() => import("./pages/ops/conversation/IncidentPage"));
const MetricsPage = lazy(() => import("./pages/ops/MetricsPage"));
const ResiliencePage = lazy(() => import("./pages/ops/ResiliencePage"));
const InsightsPage = lazy(() => import("./pages/ops/InsightsPage"));
const BrandsPage = lazy(() => import("./pages/ops/BrandsPage"));
const SettingsPage = lazy(() => import("./pages/ops/SettingsPage"));
const PrivacyPage = lazy(() => import("./pages/ops/PrivacyPage"));

export function makeQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 15_000,
        refetchOnWindowFocus: false,
        retry: (count, err) => !(err instanceof ApiError && err.status >= 400 && err.status < 500) && count < 2,
      },
    },
  });
}

const queryClient = makeQueryClient();

export function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <TooltipProvider delayDuration={200}>
        <BrowserRouter>
          <Suspense fallback={<Loading />}>
            <Routes>
              <Route path="/c/:id" element={<ChatPage />} />
              <Route path="/login" element={<LoginPage />} />
              <Route path="/ops" element={<OpsLayout />}>
                <Route index element={<QueuePage />} />
                <Route path="c/:id" element={<ConversationPage />} />
                <Route path="c/:id/incident" element={<IncidentPage />} />
                <Route path="metrics" element={<MetricsPage />} />
                <Route path="resilience" element={<ResiliencePage />} />
                <Route path="insights" element={<InsightsPage />} />
                <Route path="brands" element={<BrandsPage />} />
                <Route path="settings" element={<SettingsPage />} />
                <Route path="privacy/:conversationId" element={<PrivacyPage />} />
              </Route>
              <Route path="*" element={<Navigate to="/ops" replace />} />
            </Routes>
          </Suspense>
        </BrowserRouter>
      </TooltipProvider>
    </QueryClientProvider>
  );
}
