import * as A from "@radix-ui/react-accordion";
import { ChevronDown } from "lucide-react";
import type { ComponentProps, ReactNode } from "react";
import { cn } from "@/lib/utils";

export const Accordion = A.Root;
export function AccordionItem({ className, ...p }: ComponentProps<typeof A.Item>) {
  return <A.Item className={cn("border-b border-border last:border-0", className)} {...p} />;
}
export function AccordionTrigger({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <A.Header className="flex">
      <A.Trigger className={cn("group flex min-w-0 flex-1 items-center justify-between gap-2 py-3 text-left text-sm font-medium", className)}>
        {children}
        <ChevronDown className="size-4 shrink-0 text-muted-foreground transition-transform group-data-[state=open]:rotate-180" aria-hidden />
      </A.Trigger>
    </A.Header>
  );
}
export function AccordionContent({ className, ...p }: ComponentProps<typeof A.Content>) {
  return <A.Content className={cn("pb-3 text-sm", className)} {...p} />;
}
