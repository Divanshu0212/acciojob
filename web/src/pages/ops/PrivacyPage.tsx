import { format } from "date-fns";
import { ArrowLeft, ShieldAlert, ShieldCheck } from "lucide-react";
import { Link, useParams } from "react-router";
import { LeadOnly } from "@/components/Layout";
import { useConversation, usePrivacy } from "@/api/hooks";
import { ErrorBox, Loading, PageHeader } from "@/components/states";
import { Badge } from "@/components/ui/badge";
import { scriptLang } from "@/pages/chat/i18n";

export default function PrivacyPage() {
  return (
    <LeadOnly>
      <PrivacyInner />
    </LeadOnly>
  );
}

function PrivacyInner() {
  const { conversationId = "" } = useParams();
  const p = usePrivacy(conversationId);
  const conv = useConversation(conversationId);
  if (p.isPending) return <Loading />;
  if (p.isError) return <ErrorBox error={p.error} />;
  const pass = p.data.pii_canary === "pass";
  const rawMessages = conv.data?.messages.filter((m) => m.direction === "in") ?? [];
  return (
    <div className="flex flex-col gap-4">
      <PageHeader title="Privacy lens" description="What the customer wrote, next to the masked prompts recorded for each LLM call.">
        <Link to={`/ops/c/${conversationId}`} className="inline-flex items-center gap-1 text-sm text-primary underline">
          <ArrowLeft className="size-4" aria-hidden /> Back to conversation
        </Link>
        {p.data.llm_calls.length ? (
          <Badge variant={pass ? "success" : "danger"} className="px-3 py-1 text-xs" title="Looks for this customer's name, phone and address, and anything shaped like PII, in the recorded prompts">
            {pass ? <ShieldCheck className="size-3.5" aria-hidden /> : <ShieldAlert className="size-3.5" aria-hidden />}
            PII canary {pass ? "PASS" : "FAIL"}
          </Badge>
        ) : null}
      </PageHeader>
      {conv.data ? (
        <p className="text-sm text-muted-foreground">
          <span className="font-mono">{conv.data.conversation.awb}</span> · {conv.data.conversation.brand}
        </p>
      ) : null}
      {!p.data.llm_calls.length ? (
        <div className="rounded-xl border border-border bg-card p-4 text-sm text-muted-foreground">
          No LLM call is recorded for this conversation, so no LLM has seen any of its text.
        </div>
      ) : (
        <ol className="flex flex-col gap-3">
          {p.data.llm_calls.map((c, i) => (
            <li key={i} className="rounded-xl border border-border bg-card p-3">
              <div className="mb-2 text-xs text-muted-foreground">
                LLM call #{i + 1} · {format(new Date(c.at), "d MMM HH:mm:ss")}
              </div>
              <div className="grid gap-3 md:grid-cols-2">
                <div className="min-w-0">
                  <div className="mb-1 text-[11px] font-semibold uppercase tracking-wide text-red-700 dark:text-red-400">Raw (stored, ops-only)</div>
                  <pre className="overflow-x-auto whitespace-pre-wrap rounded-md border border-red-500/20 bg-red-500/5 p-2 font-mono text-xs" lang={scriptLang(c.raw_prompt ?? "")}>
                    {c.raw_prompt ?? rawMessages.map((m) => m.text).join("\n") ?? "—"}
                  </pre>
                </div>
                <div className="min-w-0">
                  <div className="mb-1 text-[11px] font-semibold uppercase tracking-wide text-emerald-700 dark:text-emerald-400">Masked (sent to LLM)</div>
                  <pre className="overflow-x-auto whitespace-pre-wrap rounded-md border border-emerald-500/20 bg-emerald-500/5 p-2 font-mono text-xs" lang={scriptLang(c.masked_prompt)}>
                    {c.masked_prompt}
                  </pre>
                </div>
              </div>
              <details className="mt-2 text-xs">
                <summary className="cursor-pointer text-muted-foreground">Response JSON</summary>
                <pre className="mt-1 overflow-x-auto rounded-md bg-muted p-2 font-mono">{JSON.stringify(c.response_json, null, 2)}</pre>
              </details>
            </li>
          ))}
        </ol>
      )}
    </div>
  );
}
