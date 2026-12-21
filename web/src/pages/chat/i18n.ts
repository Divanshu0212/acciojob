import type { Lang } from "@/api/types";

type K =
  | "typing"
  | "placeholder"
  | "send"
  | "today"
  | "yesterday"
  | "pay"
  | "payNote"
  | "business"
  | "calling"
  | "accept"
  | "decline"
  | "hangup"
  | "listening"
  | "speaking"
  | "thinking"
  | "ended"
  | "noVoice"
  | "notCaught"
  | "linkError"
  | "sendFailed"
  | "retry";

const en: Record<K, string> = {
  typing: "typing…",
  placeholder: "Type a message",
  send: "Send",
  today: "Today",
  yesterday: "Yesterday",
  pay: "Pay {amount} securely",
  payNote: "Secure payment link · opens in a new tab",
  business: "Official business account",
  calling: "Dellivery is calling about your {brand} order",
  accept: "Accept",
  decline: "Decline",
  hangup: "Hang up",
  listening: "Listening…",
  speaking: "Speaking…",
  thinking: "One moment…",
  ended: "Call ended",
  noVoice: "Voice calls need a browser with speech support (Chrome recommended). You can keep replying here in chat.",
  notCaught: "Sorry, I didn't catch that. Please say it again.",
  linkError: "This chat link is invalid or has expired.",
  sendFailed: "Not sent. Tap to retry.",
  retry: "Retry",
};

const hinglish: Record<K, string> = {
  ...en,
  typing: "type kar rahe hain…",
  placeholder: "Message likhein",
  pay: "{amount} secure tarike se pay karein",
  payNote: "Secure payment link · naye tab mein khulega",
  calling: "Dellivery aapke {brand} order ke baare mein call kar raha hai",
  noVoice: "Voice call ke liye Chrome browser chahiye. Aap yahan chat mein reply kar sakte hain.",
  notCaught: "Maaf kijiye, samajh nahi aaya. Kripya dobara boliye.",
};

const hi: Record<K, string> = {
  typing: "टाइप कर रहे हैं…",
  placeholder: "संदेश लिखें",
  send: "भेजें",
  today: "आज",
  yesterday: "कल",
  pay: "{amount} सुरक्षित रूप से भुगतान करें",
  payNote: "सुरक्षित भुगतान लिंक · नए टैब में खुलेगा",
  business: "आधिकारिक बिज़नेस अकाउंट",
  calling: "डेलिवरी आपके {brand} ऑर्डर के बारे में कॉल कर रहा है",
  accept: "स्वीकार करें",
  decline: "अस्वीकार करें",
  hangup: "कॉल काटें",
  listening: "सुन रहे हैं…",
  speaking: "बोल रहे हैं…",
  thinking: "एक क्षण…",
  ended: "कॉल समाप्त",
  noVoice: "वॉइस कॉल के लिए Chrome ब्राउज़र चाहिए। आप यहाँ चैट में जवाब दे सकते हैं।",
  notCaught: "क्षमा करें, समझ नहीं आया। कृपया दोबारा बोलें।",
  linkError: "यह चैट लिंक अमान्य है या समाप्त हो गया है।",
  sendFailed: "नहीं भेजा गया। दोबारा कोशिश करें।",
  retry: "दोबारा",
};

const ta: Record<K, string> = {
  typing: "தட்டச்சு செய்கிறார்…",
  placeholder: "செய்தியை உள்ளிடவும்",
  send: "அனுப்பு",
  today: "இன்று",
  yesterday: "நேற்று",
  pay: "{amount} பாதுகாப்பாகச் செலுத்துங்கள்",
  payNote: "பாதுகாப்பான கட்டண இணைப்பு · புதிய தாவலில் திறக்கும்",
  business: "அதிகாரப்பூர்வ வணிகக் கணக்கு",
  calling: "உங்கள் {brand} ஆர்டர் பற்றி Dellivery அழைக்கிறது",
  accept: "ஏற்கவும்",
  decline: "நிராகரி",
  hangup: "துண்டி",
  listening: "கேட்கிறோம்…",
  speaking: "பேசுகிறோம்…",
  thinking: "ஒரு நிமிடம்…",
  ended: "அழைப்பு முடிந்தது",
  noVoice: "குரல் அழைப்புக்கு Chrome உலாவி தேவை. இங்கே அரட்டையில் பதிலளிக்கலாம்.",
  notCaught: "மன்னிக்கவும், புரியவில்லை. மீண்டும் சொல்லுங்கள்.",
  linkError: "இந்த அரட்டை இணைப்பு தவறானது அல்லது காலாவதியானது.",
  sendFailed: "அனுப்பப்படவில்லை. மீண்டும் முயற்சிக்கவும்.",
  retry: "மீண்டும்",
};

const TABLE: Record<Lang, Record<K, string>> = { en, hinglish, hi, ta, tanglish: en };

export function t(lang: Lang | undefined, key: K, vars: Record<string, string | number> = {}): string {
  const s = TABLE[lang ?? "en"][key];
  return s.replace(/\{(\w+)\}/g, (_, k: string) => String(vars[k] ?? ""));
}

/** HTML lang attribute for a message language (drives font selection). */
export function htmlLang(lang: Lang | undefined): string {
  return lang === "hi" ? "hi" : lang === "ta" ? "ta" : "en";
}

/** Detect script of arbitrary text so bubbles get the right font. */
export function scriptLang(text: string, fallback?: Lang): string {
  if (/[ऀ-ॿ]/.test(text)) return "hi";
  if (/[஀-௿]/.test(text)) return "ta";
  return htmlLang(fallback === "hi" || fallback === "ta" ? "en" : fallback);
}
