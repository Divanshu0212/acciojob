// Thin wrappers over the Web Speech API (Chrome / Edge / Android Chrome).
import type { Lang } from "@/api/types";

/** BCP-47 tag used for both TTS and STT. Roman-script Hinglish/Tanglish use
 * en-IN so the recogniser returns Roman text that the rules NLU understands. */
export const SPEECH_LANG: Record<Lang, string> = {
  en: "en-IN",
  hinglish: "en-IN",
  tanglish: "en-IN",
  hi: "hi-IN",
  ta: "ta-IN",
};

interface RecognitionResultEvent {
  results: ArrayLike<ArrayLike<{ transcript: string }> & { isFinal: boolean }>;
}
interface Recognition {
  lang: string;
  interimResults: boolean;
  continuous: boolean;
  maxAlternatives: number;
  onresult: ((e: RecognitionResultEvent) => void) | null;
  onerror: ((e: { error: string }) => void) | null;
  onend: (() => void) | null;
  start(): void;
  stop(): void;
  abort(): void;
}
type RecognitionCtor = new () => Recognition;

function recognitionCtor(): RecognitionCtor | null {
  const w = globalThis as unknown as { SpeechRecognition?: RecognitionCtor; webkitSpeechRecognition?: RecognitionCtor };
  return w.SpeechRecognition ?? w.webkitSpeechRecognition ?? null;
}

export function speechSupport(): { tts: boolean; stt: boolean } {
  return {
    tts: typeof globalThis.speechSynthesis !== "undefined" && typeof globalThis.SpeechSynthesisUtterance !== "undefined",
    stt: recognitionCtor() !== null,
  };
}

function pickVoice(tag: string): SpeechSynthesisVoice | undefined {
  const voices = globalThis.speechSynthesis?.getVoices() ?? [];
  const lower = tag.toLowerCase();
  return (
    voices.find((v) => v.lang.toLowerCase() === lower) ??
    voices.find((v) => v.lang.toLowerCase().replace("_", "-") === lower) ??
    voices.find((v) => v.lang.toLowerCase().startsWith(lower.slice(0, 2)))
  );
}

/** Speak and resolve when finished (or after a safety timeout). */
export function speak(text: string, lang: Lang): Promise<void> {
  return new Promise((resolve) => {
    if (!speechSupport().tts || !text) return resolve();
    const tag = SPEECH_LANG[lang];
    const u = new SpeechSynthesisUtterance(text);
    u.lang = tag;
    const v = pickVoice(tag);
    if (v) u.voice = v;
    u.rate = 0.98;
    const safety = setTimeout(resolve, Math.min(30_000, 2_000 + text.length * 120));
    u.onend = () => {
      clearTimeout(safety);
      resolve();
    };
    u.onerror = () => {
      clearTimeout(safety);
      resolve();
    };
    speechSynthesis.cancel();
    speechSynthesis.speak(u);
  });
}

export function stopSpeaking(): void {
  if (speechSupport().tts) speechSynthesis.cancel();
}

export interface Listening {
  result: Promise<string>;
  stop(): void;
}

/** Listen for one utterance; onInterim receives live captions. */
export function listen(lang: Lang, onInterim?: (t: string) => void): Listening {
  const Ctor = recognitionCtor();
  if (!Ctor) return { result: Promise.reject(new Error("unsupported")), stop: () => {} };
  const r = new Ctor();
  r.lang = SPEECH_LANG[lang];
  r.interimResults = true;
  r.continuous = false;
  r.maxAlternatives = 1;
  const result = new Promise<string>((resolve, reject) => {
    let finalText = "";
    let latest = "";
    r.onresult = (e) => {
      let interim = "";
      for (let i = 0; i < e.results.length; i++) {
        const res = e.results[i];
        if (res.isFinal) finalText += res[0].transcript;
        else interim += res[0].transcript;
      }
      latest = (finalText + interim).trim();
      onInterim?.(latest);
    };
    r.onerror = (e) => {
      if (e.error === "no-speech" || e.error === "aborted") resolve("");
      else reject(new Error(e.error));
    };
    r.onend = () => resolve((finalText || latest).trim());
  });
  r.start();
  return { result, stop: () => r.stop() };
}
