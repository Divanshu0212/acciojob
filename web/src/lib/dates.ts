import type { Lang } from "@/api/types";

const IST_OFFSET_MS = 330 * 60 * 1000;
const DAY_MS = 86_400_000;

/** The IST calendar date of an instant, as YYYY-MM-DD. */
export function istDate(now: Date): string {
  return new Date(now.getTime() + IST_OFFSET_MS).toISOString().slice(0, 10);
}

/**
 * Valid re-attempt dates: today .. today+3 (IST), excluding Sundays.
 * Mirrors the backend validator (IST window + Sunday rule).
 */
export function validReattemptDates(now: Date = new Date(), windowDays = 3): string[] {
  const today = Date.parse(istDate(now) + "T00:00:00Z");
  const out: string[] = [];
  for (let i = 0; i <= windowDays; i++) {
    const d = new Date(today + i * DAY_MS);
    if (d.getUTCDay() === 0) continue;
    out.push(d.toISOString().slice(0, 10));
  }
  return out;
}

export const LOCALE: Record<Lang, string> = {
  en: "en-IN",
  hinglish: "en-IN",
  tanglish: "en-IN",
  hi: "hi-IN",
  ta: "ta-IN",
};

/** "Tue, 22 Dec" / "मंगल, 22 दिस॰" / "செவ்., 22 டிச." */
export function formatDay(date: string, lang: Lang = "en"): string {
  const d = new Date(date + "T00:00:00Z");
  return new Intl.DateTimeFormat(LOCALE[lang], { weekday: "short", day: "numeric", month: "short", timeZone: "UTC" }).format(d);
}

const istTime = new Intl.DateTimeFormat("en-GB", { weekday: "short", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit", hourCycle: "h23", timeZone: "Asia/Kolkata" });

/** "Tue 22 Dec, 14:05": an instant in IST, whatever zone the browser is in. */
export function formatIST(at: string): string {
  const p = Object.fromEntries(istTime.formatToParts(new Date(at)).map((x) => [x.type, x.value]));
  return `${p.weekday} ${p.day} ${p.month}, ${p.hour}:${p.minute}`;
}

/** Label for a day chip relative to today: "Today", "Tomorrow", else the formatted day. */
export function relativeDayLabel(date: string, now: Date = new Date()): string {
  const diff = Math.round((Date.parse(date + "T00:00:00Z") - Date.parse(istDate(now) + "T00:00:00Z")) / DAY_MS);
  const base = formatDay(date);
  if (diff === 0) return `Today · ${base}`;
  if (diff === 1) return `Tomorrow · ${base}`;
  return base;
}
