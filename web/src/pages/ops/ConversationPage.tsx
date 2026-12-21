import { ArrowLeft, Bot, ExternalLink, Hand, PhoneCall, ShieldCheck, Sparkles, Undo2 } from "lucide-react";
import { useState, type FormEvent } from "react";
import { Link, useParams } from "react-router";
import { useAction, useBrands, useConversation, useHandback, useMe, useReply, useStartCall, useTakeover } from "@/api/hooks";
import type { ConversationDetail } from "@/api/types";
import { FlagIcons, LangBadge, ReasonBadge, StateBadge } from "@/components/badges";
import { ErrorBox, Loading } from "@/components/states";
import { Badge } from "@/components/ui/badge";
import { Button, buttonVariants } from "@/components/ui/button";
import { Textarea } from "@/components/ui/input";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { formatINR } from "@/lib/utils";
import { scriptLang } from "@/pages/chat/i18n";
import { QuickActions } from "./conversation/ActionDialogs";
import { TimelineTab } from "./conversation/TimelineTab";
import { TraceTab } from "./conversation/TraceTab";
import { Transcript } from "./conversation/Transcript";
import { WritesTab } from "./conversation/WritesTab";

export default function ConversationPage() {
  const { id = "" } = useParams();
  const q = useConversation(id);
  if (q.isPending) return <Loading />;
  if (q.isError) return <ErrorBox error={q.error} />;
  return <Workbench detail={q.data} />;
}

function Header({ detail }: { detail: ConversationDetail }) {
  const c = detail.conversation;
  const me = useMe();
  const call = useStartCall(c.id);
  return (
    <section aria-label="Shipment" className="rounded-xl border border-border bg-card p-3">
      <div className="flex flex-wrap items-start gap-3">
        <Link to="/ops" className="mt-0.5 rounded-md p-1 text-muted-foreground hover:bg-accent" aria-label="Back to queue">
          <ArrowLeft className="size-4" />
        </Link>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="font-mono text-base font-semibold">{c.awb}</h1>
            <span className="text-sm text-muted-foreground">{c.brand}</span>
            <StateBadge state={c.state} />
            <LangBadge lang={c.language} />
            <Badge variant={c.owner === "human" ? "default" : "muted"}>
              {c.owner === "human" ? <Hand className="size-3" aria-hidden /> : <Bot className="size-3" aria-hidden />}
              {c.owner === "human" ? "Human-owned" : "Agent-owned"}
            </Badge>
            <FlagIcons flags={c.flags} withLabels />
          </div>
          <div className="mt-1.5 flex flex-wrap items-center gap-x-4 gap-y-1 text-sm">
            <span className="inline-flex items-center gap-1.5">
              <ReasonBadge reason={c.reason_code} />
              <span className="text-muted-foreground">“{c.courier_remark}”</span>
            </span>
            <span>
              <span className="text-muted-foreground">COD</span> <b className="tabular-nums">{formatINR(c.cod_amount)}</b>
            </span>
            <span>
              <span className="text-muted-foreground">Attempt</span> <b>{c.attempt_no}</b>
            </span>
            <span className="text-muted-foreground">
              {c.customer_name} · {c.phone_masked}
            </span>
          </div>
          <div className="mt-0.5 text-xs text-muted-foreground">
            {c.items} · {c.address}
          </div>
        </div>
        <div className="flex flex-wrap gap-1.5">
          <a href={c.chat_url} target="_blank" rel="noopener noreferrer" className={buttonVariants({ variant: "outline", size: "sm" })}>
            <ExternalLink /> Open customer chat
          </a>
          <Button variant="outline" size="sm" onClick={() => call.mutate()} disabled={call.isPending || c.state === "OPTED_OUT"}>
            <PhoneCall /> {call.isSuccess ? "Ringing…" : "Call customer"}
          </Button>
          {me.data?.role === "lead" ? (
            <Link to={`/ops/privacy/${c.id}`} className={buttonVariants({ variant: "ghost", size: "sm" })}>
              <ShieldCheck /> Privacy lens
            </Link>
          ) : null}
        </div>
      </div>
      {call.isError ? (
        <p role="alert" className="mt-2 text-xs text-red-600 dark:text-red-400">
          Call failed: {call.error.message}
        </p>
      ) : null}
    </section>
  );
}

function Workbench({ detail }: { detail: ConversationDetail }) {
  const c = detail.conversation;
  const takeover = useTakeover(c.id);
  const handback = useHandback(c.id);
  const reply = useReply(c.id);
  const action = useAction(c.id);
  const brands = useBrands();
  const me = useMe();
  const [draft, setDraft] = useState("");
  const human = c.owner === "human";
  const brand = brands.data?.find((b) => b.brand === c.brand);
  const awaiting = detail.writes.find((w) => w.status === "AWAITING_APPROVAL");
  const city = c.address.match(/,\s*([^,\d]+)\s+\d{6}\s*$/)?.[1]?.trim() ?? "";

  const send = (e?: FormEvent) => {
    e?.preventDefault();
    const text = draft.trim();
    if (!text) return;
    reply.mutate({ text }, { onSuccess: () => setDraft("") });
  };

  return (
    <div className="flex flex-col gap-3">
      <Header detail={detail} />

      <section
        aria-label="Ownership"
        className="flex flex-wrap items-center gap-2 rounded-xl border border-border bg-card p-3"
      >
        <span className="text-sm">
          {human ? (
            <>
              <b>Human-owned.</b> The agent is paused; customer messages come only to you.
            </>
          ) : (
            <>
              <b>Agent is handling this.</b> Take over to reply or act yourself.
            </>
          )}
        </span>
        <div className="ml-auto flex flex-wrap gap-1.5">
          {c.flags.includes("awaiting_approval") && awaiting ? (
            <Button size="sm" onClick={() => action.mutate({ kind: "approve", write_id: awaiting.id })} disabled={action.isPending}>
              Approve {awaiting.action} write
            </Button>
          ) : null}
          {human ? (
            <Button size="sm" variant="secondary" onClick={() => handback.mutate()} disabled={handback.isPending}>
              <Undo2 /> Hand back to agent
            </Button>
          ) : (
            <Button size="sm" onClick={() => takeover.mutate()} disabled={takeover.isPending || c.state === "OPTED_OUT"}>
              <Hand /> Take over
            </Button>
          )}
        </div>
        {takeover.isError || handback.isError ? (
          <p role="alert" className="w-full text-xs text-red-600 dark:text-red-400">
            {(takeover.error ?? handback.error)?.message}
          </p>
        ) : null}
      </section>

      {detail.handoff && (human || c.flags.includes("needs_human")) ? (
        <section aria-label="Handoff card" className="rounded-xl border border-orange-500/30 bg-orange-500/5 p-3">
          <h2 className="mb-1 flex items-center gap-1.5 text-sm font-semibold">
            <Sparkles className="size-4 text-orange-600" aria-hidden /> Handoff summary
          </h2>
          <ul className="list-disc pl-5 text-sm">
            {detail.handoff.summary.split("\n").map((l, i) => (
              <li key={i}>{l}</li>
            ))}
          </ul>
          <div className="mt-2 rounded-lg border border-border bg-card p-2 text-sm">
            <div className="mb-1 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">Suggested reply</div>
            <p lang={scriptLang(detail.handoff.suggested_reply)}>{detail.handoff.suggested_reply}</p>
            <Button size="sm" variant="outline" className="mt-2" disabled={!human} onClick={() => setDraft(detail.handoff!.suggested_reply)} title={human ? undefined : "Take over first"}>
              Use
            </Button>
          </div>
        </section>
      ) : null}

      <div className="grid min-h-0 gap-3 lg:grid-cols-[minmax(0,5fr)_minmax(0,6fr)]">
        <section aria-label="Conversation" className="flex min-h-[420px] flex-col rounded-xl border border-border bg-card lg:h-[calc(100vh-15rem)]">
          <div className="min-h-0 flex-1 overflow-y-auto">
            <Transcript messages={detail.messages} />
          </div>
          {human ? (
            <div className="border-t border-border p-2.5">
              <QuickActions
                onAction={(body, done) => action.mutate(body, { onSuccess: done })}
                pending={action.isPending}
                error={action.error}
                reset={() => action.reset()}
                defaultCity={city}
                allowed={brand?.allowed_actions ?? null}
              />
              <form onSubmit={send} className="mt-2 flex items-end gap-2">
                <label htmlFor="ops-reply" className="sr-only">
                  Reply to customer
                </label>
                <Textarea
                  id="ops-reply"
                  rows={2}
                  value={draft}
                  onChange={(e) => setDraft(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) send();
                  }}
                  placeholder="Reply as the Dellivery team (Ctrl+Enter to send)"
                  lang={scriptLang(draft)}
                />
                <Button type="submit" disabled={reply.isPending || !draft.trim()}>
                  Send
                </Button>
              </form>
              {reply.isError ? (
                <p role="alert" className="mt-1 text-xs text-red-600 dark:text-red-400">
                  {reply.error.message}
                </p>
              ) : null}
            </div>
          ) : null}
        </section>

        <section aria-label="Details" className="min-w-0 rounded-xl border border-border bg-card p-3 lg:h-[calc(100vh-15rem)] lg:overflow-y-auto">
          <Tabs defaultValue="trace">
            <TabsList>
              <TabsTrigger value="timeline">Timeline</TabsTrigger>
              <TabsTrigger value="trace">Decision Trace</TabsTrigger>
              <TabsTrigger value="writes">
                Outcome &amp; Writes
                {detail.writes.length ? <Badge variant="muted">{detail.writes.length}</Badge> : null}
              </TabsTrigger>
            </TabsList>
            <TabsContent value="timeline">
              <TimelineTab detail={detail} />
            </TabsContent>
            <TabsContent value="trace">
              <TraceTab trace={detail.trace} />
            </TabsContent>
            <TabsContent value="writes">
              <WritesTab
                detail={detail}
                approving={action.isPending}
                canApprove={!!me.data}
                onApprove={(write_id) => action.mutate({ kind: "approve", write_id })}
              />
            </TabsContent>
          </Tabs>
        </section>
      </div>
    </div>
  );
}
