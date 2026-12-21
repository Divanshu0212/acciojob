import { CreditCard, ExternalLink, Lock } from "lucide-react";
import type { Card, Lang } from "@/api/types";
import { formatINR } from "@/lib/utils";
import { t } from "./i18n";

export function PayCard({ card, lang }: { card: Card; lang?: Lang }) {
  const amount = formatINR(card.amount_inr);
  return (
    <div className="mt-1.5 overflow-hidden rounded-lg border border-black/10 bg-white/70 dark:border-white/10 dark:bg-black/20" data-testid="pay-card">
      <div className="flex items-center gap-3 px-3 py-2.5">
        <div className="grid size-10 shrink-0 place-items-center rounded-full bg-wa-green/15 text-wa-green">
          <CreditCard className="size-5" aria-hidden />
        </div>
        <div className="min-w-0">
          <div className="text-lg font-semibold tabular-nums text-wa-text">{amount}</div>
          <div className="flex items-center gap-1 text-[11px] text-wa-meta">
            <Lock className="size-3" aria-hidden />
            {t(lang, "payNote")}
          </div>
        </div>
      </div>
      <a
        href={card.url}
        target="_blank"
        rel="noopener noreferrer"
        className="flex items-center justify-center gap-1.5 border-t border-black/10 py-2.5 text-sm font-semibold text-wa-chip-fg hover:bg-black/5 dark:border-white/10 dark:hover:bg-white/5"
      >
        <ExternalLink className="size-4" aria-hidden />
        {t(lang, "pay", { amount })}
      </a>
    </div>
  );
}
