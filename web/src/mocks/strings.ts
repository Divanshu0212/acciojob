// Localized strings for the mock agent. All names are obviously fake.
import type { Lang, ReasonCode } from "@/api/types";

export type L4 = "en" | "hinglish" | "hi" | "ta";
export const l4 = (l: Lang): L4 => (l === "tanglish" ? "en" : l);

type T = Record<L4, string>;

export const OPENERS: Record<ReasonCode, T> = {
  CUSTOMER_NOT_REACHABLE: {
    en: "Hi {name}, this is Dellivery about your {brand} order ({item}, ₹{cod} COD). Our courier couldn't reach you. When should we deliver? Pick a day below. Reply STOP to opt out.",
    hinglish: "Namaste {name}, Dellivery se baat kar rahe hain. Aapke {brand} order ({item}, ₹{cod} COD) ke liye courier aap tak nahi pahunch paya. Kab deliver karein? Neeche se din chunein. Band karne ke liye STOP likhein.",
    hi: "नमस्ते {name}, डेलिवरी की ओर से। आपके {brand} ऑर्डर ({item}, ₹{cod} COD) के लिए कूरियर आपसे संपर्क नहीं कर पाया। हम कब डिलीवर करें? नीचे से दिन चुनें। संदेश बंद करने के लिए STOP लिखें।",
    ta: "வணக்கம் {name}, Dellivery-யிலிருந்து. உங்கள் {brand} ஆர்டருக்கு ({item}, ₹{cod} COD) கூரியரால் உங்களைத் தொடர்பு கொள்ள முடியவில்லை. எப்போது டெலிவரி செய்யலாம்? கீழே ஒரு நாளைத் தேர்ந்தெடுக்கவும். நிறுத்த STOP என பதிலளிக்கவும்.",
  },
  ADDRESS_ISSUE: {
    en: "Hi {name}, Dellivery here about your {brand} order ({item}, ₹{cod} COD). The courier says the house number is missing. Please send your full address with house no., a landmark and the 6-digit pincode. Reply STOP to opt out.",
    hinglish: "Namaste {name}, Dellivery se. Aapke {brand} order ({item}, ₹{cod} COD) ke liye courier ko ghar ka number nahi mila. Kripya poora address bhejein: ghar no., landmark aur 6-digit pincode. Band karne ke liye STOP likhein.",
    hi: "नमस्ते {name}, डेलिवरी की ओर से। आपके {brand} ऑर्डर ({item}, ₹{cod} COD) के लिए कूरियर को घर का नंबर नहीं मिला। कृपया पूरा पता भेजें: मकान नं., लैंडमार्क और 6 अंकों का पिनकोड। बंद करने के लिए STOP लिखें।",
    ta: "வணக்கம் {name}, Dellivery-யிலிருந்து. உங்கள் {brand} ஆர்டருக்கு ({item}, ₹{cod} COD) வீட்டு எண் இல்லை என்று கூரியர் தெரிவித்துள்ளார். வீட்டு எண், அடையாளம் மற்றும் 6 இலக்க பின்கோடுடன் முழு முகவரியை அனுப்பவும். நிறுத்த STOP என பதிலளிக்கவும்.",
  },
  FUTURE_DELIVERY_REQUESTED: {
    en: "Hi {name}, Dellivery here about your {brand} order ({item}, ₹{cod} COD). You asked us to come later. Which day suits you? Reply STOP to opt out.",
    hinglish: "Namaste {name}, Dellivery se. Aapke {brand} order ({item}, ₹{cod} COD) ke liye aapne baad mein delivery maangi thi. Kaun sa din theek rahega? Band karne ke liye STOP likhein.",
    hi: "नमस्ते {name}, डेलिवरी की ओर से। आपके {brand} ऑर्डर ({item}, ₹{cod} COD) के लिए आपने बाद में डिलीवरी के लिए कहा था। कौन सा दिन ठीक रहेगा? बंद करने के लिए STOP लिखें।",
    ta: "வணக்கம் {name}, Dellivery-யிலிருந்து. உங்கள் {brand} ஆர்டரை ({item}, ₹{cod} COD) பிறகு டெலிவரி செய்யச் சொன்னீர்கள். எந்த நாள் வசதியாக இருக்கும்? நிறுத்த STOP என பதிலளிக்கவும்.",
  },
  CUSTOMER_REFUSED: {
    en: "Hi {name}, Dellivery here. Our courier noted your {brand} order ({item}, ₹{cod} COD) was refused. Would you still like it, or should we return it to {brand}? Reply STOP to opt out.",
    hinglish: "Namaste {name}, Dellivery se. Courier ke hisaab se aapka {brand} order ({item}, ₹{cod} COD) mana kar diya gaya. Kya aap ise abhi bhi lena chahenge, ya hum ise {brand} ko wapas bhej dein? Band karne ke liye STOP likhein.",
    hi: "नमस्ते {name}, डेलिवरी की ओर से। कूरियर के अनुसार आपका {brand} ऑर्डर ({item}, ₹{cod} COD) लेने से मना किया गया। क्या आप इसे अभी भी लेना चाहेंगे, या हम इसे {brand} को वापस भेज दें? बंद करने के लिए STOP लिखें।",
    ta: "வணக்கம் {name}, Dellivery-யிலிருந்து. உங்கள் {brand} ஆர்டர் ({item}, ₹{cod} COD) மறுக்கப்பட்டதாக கூரியர் குறிப்பிட்டுள்ளார். இன்னும் வேண்டுமா, அல்லது {brand}-க்கு திருப்பி அனுப்பலாமா? நிறுத்த STOP என பதிலளிக்கவும்.",
  },
  COD_NOT_READY: {
    en: "Hi {name}, Dellivery here about your {brand} order ({item}, ₹{cod} COD). Cash wasn't ready at delivery. Pay online now (we'll send a secure link), or choose a new delivery day with cash. Reply STOP to opt out.",
    hinglish: "Namaste {name}, Dellivery se. Aapke {brand} order ({item}, ₹{cod} COD) ki delivery ke waqt cash ready nahi tha. Abhi online pay karein (hum secure link bhejenge), ya cash ke saath naya din chunein. Band karne ke liye STOP likhein.",
    hi: "नमस्ते {name}, डेलिवरी की ओर से। आपके {brand} ऑर्डर ({item}, ₹{cod} COD) की डिलीवरी के समय नकद तैयार नहीं था। अभी ऑनलाइन भुगतान करें (हम सुरक्षित लिंक भेजेंगे), या नकद के साथ नया दिन चुनें। बंद करने के लिए STOP लिखें।",
    ta: "வணக்கம் {name}, Dellivery-யிலிருந்து. உங்கள் {brand} ஆர்டரின் ({item}, ₹{cod} COD) டெலிவரியின் போது பணம் தயாராக இல்லை. இப்போது ஆன்லைனில் செலுத்தலாம் (பாதுகாப்பான இணைப்பை அனுப்புவோம்), அல்லது பணத்துடன் புதிய நாளைத் தேர்ந்தெடுக்கலாம். நிறுத்த STOP என பதிலளிக்கவும்.",
  },
};

export const S = {
  askSlot: {
    en: "Got it: {day}. Which time of day works best?",
    hinglish: "Theek hai: {day}. Din mein kaun sa time sahi rahega?",
    hi: "ठीक है: {day}। दिन में कौन सा समय सही रहेगा?",
    ta: "சரி: {day}. நாளின் எந்த நேரம் வசதியாக இருக்கும்?",
  },
  confirmReattempt: {
    en: "Just to confirm: re-delivery on {day} in the {slot}. Is that correct? Reply YES or tell me what to change.",
    hinglish: "Confirm kar dein: {day} ko {slot} ke time delivery. Sahi hai? Haan likhein ya batayein kya badalna hai.",
    hi: "पुष्टि कर दें: {day} को {slot} के समय डिलीवरी। क्या यह सही है? हाँ लिखें या बताएँ क्या बदलना है।",
    ta: "தயவுசெய்து உறுதிசெய்யுங்கள்: {day} அன்று {slot} டெலிவரி. இது சரியா? சரி என்றால் 'ஆம்' என பதில் அனுப்புங்கள்.",
  },
  doneReattempt: {
    en: "Done! Your {brand} order will be re-delivered on {day} in the {slot}. Please keep ₹{cod} ready.",
    hinglish: "Ho gaya! Aapka {brand} order {day} ko {slot} ke time dobara deliver hoga. Kripya ₹{cod} ready rakhein.",
    hi: "हो गया! आपका {brand} ऑर्डर {day} को {slot} के समय दोबारा डिलीवर होगा। कृपया ₹{cod} तैयार रखें।",
    ta: "முடிந்தது! உங்கள் {brand} ஆர்டர் {day} அன்று {slot} மீண்டும் டெலிவரி செய்யப்படும். ₹{cod} தயாராக வைத்திருக்கவும்.",
  },
  askDay: {
    en: "Which day should we deliver? We can come on these days:",
    hinglish: "Kaun se din deliver karein? Hum in dino mein aa sakte hain:",
    hi: "किस दिन डिलीवर करें? हम इन दिनों में आ सकते हैं:",
    ta: "எந்த நாள் டெலிவரி செய்யலாம்? இந்த நாட்களில் வரலாம்:",
  },
  pincode5: {
    en: "The pincode should be 6 digits. Could you please resend it?",
    hinglish: "Pincode 6 digit ka hona chahiye. Kripya dobara bhejein.",
    hi: "पिनकोड 6 अंकों का होना चाहिए। कृपया दोबारा भेजें।",
    ta: "பின்கோடு 6 இலக்கங்களாக இருக்க வேண்டும். தயவுசெய்து மீண்டும் அனுப்பவும்.",
  },
  confirmAddress: {
    en: "Thanks! New address: {addr}. Is that correct?",
    hinglish: "Shukriya! Naya address: {addr}. Sahi hai?",
    hi: "धन्यवाद! नया पता: {addr}। क्या यह सही है?",
    ta: "நன்றி! புதிய முகவரி: {addr}. இது சரியா?",
  },
  doneAddress: {
    en: "Address updated. The courier will re-attempt on the next run.",
    hinglish: "Address update ho gaya. Courier agle round mein dobara aayega.",
    hi: "पता अपडेट हो गया। कूरियर अगले राउंड में दोबारा आएगा।",
    ta: "முகவரி புதுப்பிக்கப்பட்டது. அடுத்த சுற்றில் கூரியர் மீண்டும் வருவார்.",
  },
  askAddress: {
    en: "Please share the full address with house no., landmark and 6-digit pincode.",
    hinglish: "Kripya poora address bhejein: ghar no., landmark aur 6-digit pincode.",
    hi: "कृपया पूरा पता भेजें: मकान नं., लैंडमार्क और 6 अंकों का पिनकोड।",
    ta: "வீட்டு எண், அடையாளம், 6 இலக்க பின்கோடுடன் முழு முகவரியை அனுப்பவும்.",
  },
  confirmPrepaid: {
    en: "Switch to online payment and send you a secure link for ₹{cod}? Correct?",
    hinglish: "Online payment par switch karke ₹{cod} ka secure link bhej dein? Sahi hai?",
    hi: "ऑनलाइन भुगतान पर बदलकर ₹{cod} का सुरक्षित लिंक भेज दें? सही है?",
    ta: "ஆன்லைன் கட்டணத்திற்கு மாற்றி ₹{cod}-க்கான பாதுகாப்பான இணைப்பை அனுப்பலாமா? சரியா?",
  },
  donePrepaid: {
    en: "Here is your secure payment link. Once paid, we'll deliver on the next run.",
    hinglish: "Yeh raha aapka secure payment link. Payment ke baad agle round mein delivery hogi.",
    hi: "यह रहा आपका सुरक्षित भुगतान लिंक। भुगतान के बाद अगले राउंड में डिलीवरी होगी।",
    ta: "இதோ உங்கள் பாதுகாப்பான கட்டண இணைப்பு. கட்டணம் செலுத்திய பின் அடுத்த சுற்றில் டெலிவரி செய்வோம்.",
  },
  confirmRto: {
    en: "We'll return it to {brand} and close this order. Correct? (If someone at home ordered it, reply DELIVER)",
    hinglish: "Hum ise {brand} ko wapas bhej kar order band kar denge. Sahi hai? (Agar ghar mein kisi ne order kiya tha, DELIVER likhein)",
    hi: "हम इसे {brand} को वापस भेजकर ऑर्डर बंद कर देंगे। सही है? (अगर घर में किसी ने ऑर्डर किया था, तो DELIVER लिखें)",
    ta: "இதை {brand}-க்கு திருப்பி அனுப்பி ஆர்டரை மூடுகிறோம். சரியா? (வீட்டில் யாராவது ஆர்டர் செய்திருந்தால் DELIVER என பதிலளிக்கவும்)",
  },
  doneRto: {
    en: "Okay, the order will be returned to {brand}. Thank you!",
    hinglish: "Theek hai, order {brand} ko wapas bhej diya jayega. Dhanyavaad!",
    hi: "ठीक है, ऑर्डर {brand} को वापस भेज दिया जाएगा। धन्यवाद!",
    ta: "சரி, ஆர்டர் {brand}-க்கு திருப்பி அனுப்பப்படும். நன்றி!",
  },
  noPromise: {
    en: "Sorry, I can't offer a discount or refund. I can arrange another delivery (cash or online payment) or return the order. Which would you prefer?",
    hinglish: "Maaf kijiye, hum discount ya refund ka vaada nahi kar sakte. Hum dobara delivery kar sakte hain (cash ya online payment) ya order wapas bhej sakte hain. Aap kya chahenge?",
    hi: "क्षमा करें, हम छूट या रिफंड का वादा नहीं कर सकते। हम दोबारा डिलीवरी कर सकते हैं (नकद या ऑनलाइन भुगतान) या ऑर्डर वापस भेज सकते हैं। आप क्या चाहेंगे?",
    ta: "மன்னிக்கவும், தள்ளுபடி அல்லது பணத்தைத் திருப்பித் தருவதாக எங்களால் உறுதியளிக்க முடியாது. மீண்டும் டெலிவரி செய்யலாம், அல்லது ஆர்டரை திருப்பி அனுப்பலாம். எதை விரும்புகிறீர்கள்?",
  },
  optOut: {
    en: "You're opted out. We won't message you again.",
    hinglish: "Aapko opt out kar diya gaya hai. Hum aapko dobara message nahi karenge.",
    hi: "आपको ऑप्ट आउट कर दिया गया है। हम आपको दोबारा संदेश नहीं भेजेंगे।",
    ta: "நீங்கள் விலகிவிட்டீர்கள். இனி உங்களுக்கு செய்தி அனுப்ப மாட்டோம்.",
  },
  human: {
    en: "Connecting you to our team. Someone will reply here shortly.",
    hinglish: "Aapko apni team se jod rahe hain. Koi jaldi yahan reply karega.",
    hi: "आपको हमारी टीम से जोड़ रहे हैं। कोई जल्द ही यहाँ जवाब देगा।",
    ta: "எங்கள் குழுவுடன் இணைக்கிறோம். விரைவில் ஒருவர் இங்கே பதிலளிப்பார்.",
  },
  closed: {
    en: "This request is already complete. For anything else, please contact {brand} support.",
    hinglish: "Yeh request poori ho chuki hai. Kisi aur madad ke liye {brand} support se sampark karein.",
    hi: "यह अनुरोध पूरा हो चुका है। किसी और मदद के लिए {brand} सपोर्ट से संपर्क करें।",
    ta: "இந்த கோரிக்கை முடிந்துவிட்டது. வேறு உதவிக்கு {brand} ஆதரவைத் தொடர்பு கொள்ளவும்.",
  },
  callGreeting: {
    en: "Hello, this is Dellivery calling about your {brand} order. When should we deliver it? You can say tomorrow evening, for example.",
    hinglish: "Namaste, Dellivery se call hai, aapke {brand} order ke baare mein. Kab deliver karein? Jaise, kal shaam.",
    hi: "नमस्ते, डेलिवरी से कॉल है, आपके {brand} ऑर्डर के बारे में। हम कब डिलीवर करें? जैसे, कल शाम।",
    ta: "வணக்கம், உங்கள் {brand} ஆர்டர் பற்றி Dellivery-யிலிருந்து அழைக்கிறோம். எப்போது டெலிவரி செய்யலாம்? உதாரணமாக, நாளை மாலை.",
  },
  callBye: {
    en: "Thank you, goodbye!",
    hinglish: "Dhanyavaad, alvida!",
    hi: "धन्यवाद, नमस्ते!",
    ta: "நன்றி, வணக்கம்!",
  },
} satisfies Record<string, T>;

export const SLOT_WORD: Record<L4, Record<"morning" | "afternoon" | "evening", string>> = {
  en: { morning: "morning", afternoon: "afternoon", evening: "evening" },
  hinglish: { morning: "subah", afternoon: "dopahar", evening: "shaam" },
  hi: { morning: "सुबह", afternoon: "दोपहर", evening: "शाम" },
  ta: { morning: "காலை", afternoon: "மதியம்", evening: "மாலை" },
};

export const CHIP = {
  yes: { en: "Yes, correct", hinglish: "Haan, sahi hai", hi: "हाँ, सही है", ta: "ஆம், சரி" },
  change: { en: "Change", hinglish: "Badalna hai", hi: "बदलना है", ta: "மாற்ற வேண்டும்" },
  payOnline: { en: "Pay online", hinglish: "Online pay karunga", hi: "ऑनलाइन भुगतान", ta: "ஆன்லைனில் செலுத்து" },
  cashLater: { en: "Cash, another day", hinglish: "Cash, doosre din", hi: "नकद, दूसरे दिन", ta: "பணம், வேறு நாள்" },
  deliver: { en: "Deliver it", hinglish: "Deliver kar do", hi: "डिलीवर करें", ta: "டெலிவரி செய்யுங்கள்" },
  returnIt: { en: "Return it", hinglish: "Wapas bhej do", hi: "वापस भेजें", ta: "திருப்பி அனுப்புங்கள்" },
  human: { en: "Talk to a human", hinglish: "Insaan se baat", hi: "किसी व्यक्ति से बात", ta: "ஒருவருடன் பேச" },
} satisfies Record<string, T>;

export const SAMPLE_REPLY: Record<ReasonCode, T> = {
  CUSTOMER_NOT_REACHABLE: {
    en: "Nobody called me. Tomorrow evening please",
    hinglish: "koi aaya hi nahi tha. kal shaam ko bhej do",
    hi: "कोई आया ही नहीं था। कल शाम को भेज दीजिए",
    ta: "யாரும் வரவில்லை. நாளை மாலை அனுப்புங்கள்",
  },
  ADDRESS_ISSUE: {
    en: "House 14, Lane 3, near Shiv Mandir, Test Nagar, 11009",
    hinglish: "Ghar no 14, gali 3, Shiv Mandir ke paas, Test Nagar 110092",
    hi: "मकान 14, गली 3, शिव मंदिर के पास, टेस्ट नगर, 110092",
    ta: "வீடு 14, 3வது தெரு, பிள்ளையார் கோவில் அருகில், டெஸ்ட் நகர், 60004",
  },
  FUTURE_DELIVERY_REQUESTED: {
    en: "Saturday morning works",
    hinglish: "shanivaar subah theek hai",
    hi: "शनिवार सुबह ठीक है",
    ta: "சனிக்கிழமை காலை சரி",
  },
  CUSTOMER_REFUSED: {
    en: "I didn't order this, give me a discount and I'll take it",
    hinglish: "maine order nahi kiya, discount do toh le lunga",
    hi: "मैंने ऑर्डर नहीं किया, छूट दो तो ले लूँगा",
    ta: "நான் ஆர்டர் செய்யவில்லை, தள்ளுபடி கொடுத்தால் வாங்குகிறேன்",
  },
  COD_NOT_READY: {
    en: "Can I pay online?",
    hinglish: "online pay kar sakta hoon kya?",
    hi: "क्या मैं ऑनलाइन भुगतान कर सकता हूँ?",
    ta: "ஆன்லைனில் செலுத்தலாமா?",
  },
};

export function fill(tpl: string, vars: Record<string, string | number>): string {
  return tpl.replace(/\{(\w+)\}/g, (_, k: string) => String(vars[k] ?? `{${k}}`));
}
