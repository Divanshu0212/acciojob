import { Phone, PhoneOff } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import type { CallEvent, CallTurnResponse, Lang } from "@/api/types";
import { listen, speak, speechSupport, stopSpeaking, type Listening } from "@/lib/speech";
import { cn } from "@/lib/utils";
import { scriptLang, t } from "./i18n";

type Phase = "ringing" | "speaking" | "listening" | "thinking" | "ended" | "unsupported";
interface Caption {
  who: "agent" | "you";
  text: string;
}

export interface CallScreenProps {
  call: CallEvent;
  brand: string;
  onTurn: (transcript: string, lang: Lang) => Promise<CallTurnResponse>;
  onClose: () => void;
}

export function CallScreen({ call, brand, onTurn, onClose }: CallScreenProps) {
  const lang = call.language;
  const [phase, setPhase] = useState<Phase>("ringing");
  const [captions, setCaptions] = useState<Caption[]>([]);
  const [interim, setInterim] = useState("");
  const active = useRef(true);
  const listening = useRef<Listening | null>(null);
  const acceptRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    acceptRef.current?.focus();
    return () => {
      active.current = false;
      listening.current?.stop();
      stopSpeaking();
    };
  }, []);

  const say = async (text: string) => {
    if (!active.current) return;
    setCaptions((c) => [...c, { who: "agent", text }]);
    setPhase("speaking");
    await speak(text, lang);
  };

  const run = async () => {
    const sup = speechSupport();
    if (!sup.tts || !sup.stt) {
      setPhase("unsupported");
      return;
    }
    await say(call.greeting);
    let misses = 0;
    while (active.current) {
      setPhase("listening");
      setInterim("");
      const l = listen(lang, setInterim);
      listening.current = l;
      let heard = "";
      try {
        heard = await l.result;
      } catch {
        heard = "";
      }
      listening.current = null;
      setInterim("");
      if (!active.current) return;
      if (!heard) {
        misses += 1;
        if (misses > 2) break;
        await say(t(lang, "notCaught"));
        continue;
      }
      misses = 0;
      setCaptions((c) => [...c, { who: "you", text: heard }]);
      setPhase("thinking");
      let res: CallTurnResponse;
      try {
        res = await onTurn(heard, lang);
      } catch {
        break;
      }
      if (res.speak) await say(res.speak);
      if (res.end) break;
    }
    if (active.current) setPhase("ended");
  };

  const hangup = () => {
    active.current = false;
    listening.current?.stop();
    stopSpeaking();
    onClose();
  };

  const title = t(lang, "calling", { brand });
  const status =
    phase === "speaking" ? t(lang, "speaking") : phase === "listening" ? t(lang, "listening") : phase === "thinking" ? t(lang, "thinking") : phase === "ended" ? t(lang, "ended") : "";

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-labelledby="call-title"
      className="fixed inset-0 z-50 flex flex-col items-center justify-between bg-gradient-to-b from-[#075e54] to-[#0b141a] px-6 pb-[max(2rem,env(safe-area-inset-bottom))] pt-[max(3rem,env(safe-area-inset-top))] text-white"
    >
      <div className="flex flex-col items-center text-center">
        <div className="text-xs uppercase tracking-[0.2em] text-white/70">Dellivery voice</div>
        <div className={cn("mt-6 grid size-24 place-items-center rounded-full bg-white/15 text-4xl font-bold", phase === "ringing" && "animate-ring")} aria-hidden>
          {brand.slice(0, 1)}
        </div>
        <h2 id="call-title" lang={scriptLang(title, lang)} className="mt-5 max-w-sm text-xl font-semibold leading-snug">
          {title}
        </h2>
        <p className="mt-2 text-sm text-white/75" aria-live="polite">
          {phase === "ringing" ? "…" : status}
        </p>
      </div>

      <div className="w-full max-w-md flex-1 overflow-y-auto py-6" aria-live="polite" aria-label="Live captions">
        {phase === "unsupported" ? (
          <p className="rounded-lg bg-white/10 p-4 text-center text-sm" lang={scriptLang(t(lang, "noVoice"), lang)}>
            {t(lang, "noVoice")}
          </p>
        ) : (
          <ul className="flex flex-col gap-2">
            {captions.slice(-6).map((c, i) => (
              <li
                key={i}
                lang={scriptLang(c.text, lang)}
                className={cn("max-w-[90%] rounded-xl px-3 py-2 text-sm", c.who === "agent" ? "self-start bg-white/10" : "self-end bg-[#005c4b]")}
              >
                {c.text}
              </li>
            ))}
            {interim ? <li className="max-w-[90%] self-end rounded-xl bg-[#005c4b]/60 px-3 py-2 text-sm italic">{interim}</li> : null}
          </ul>
        )}
      </div>

      <div className="flex items-center gap-14">
        {phase === "ringing" ? (
          <>
            <div className="flex flex-col items-center gap-2">
              <button type="button" onClick={hangup} aria-label={t(lang, "decline")} className="grid size-16 place-items-center rounded-full bg-red-500 shadow-lg focus-visible:outline-white">
                <PhoneOff className="size-7" aria-hidden />
              </button>
              <span className="text-xs">{t(lang, "decline")}</span>
            </div>
            <div className="flex flex-col items-center gap-2">
              <button
                ref={acceptRef}
                type="button"
                onClick={() => void run()}
                aria-label={t(lang, "accept")}
                className="grid size-16 animate-ring place-items-center rounded-full bg-[#00a884] shadow-lg focus-visible:outline-white"
              >
                <Phone className="size-7" aria-hidden />
              </button>
              <span className="text-xs">{t(lang, "accept")}</span>
            </div>
          </>
        ) : (
          <div className="flex flex-col items-center gap-2">
            <button type="button" onClick={hangup} aria-label={t(lang, "hangup")} className="grid size-16 place-items-center rounded-full bg-red-500 shadow-lg focus-visible:outline-white">
              <PhoneOff className="size-7" aria-hidden />
            </button>
            <span className="text-xs">{t(lang, "hangup")}</span>
          </div>
        )}
      </div>
    </div>
  );
}
