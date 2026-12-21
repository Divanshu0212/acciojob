import * as S from "@radix-ui/react-slider";
import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

export function Slider({ className, "aria-label": ariaLabel, ...p }: ComponentProps<typeof S.Root>) {
  return (
    <S.Root className={cn("relative flex h-5 w-full touch-none select-none items-center", className)} {...p}>
      <S.Track className="relative h-1.5 grow overflow-hidden rounded-full bg-muted">
        <S.Range className="absolute h-full bg-primary" />
      </S.Track>
      <S.Thumb aria-label={ariaLabel} className="block size-4 rounded-full border-2 border-primary bg-card shadow" />
    </S.Root>
  );
}
