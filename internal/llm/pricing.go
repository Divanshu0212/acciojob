package llm

import "github.com/Divanshu0212/acciojob/internal/config"

// DefaultUSDToINR is the exchange rate behind every ₹ figure: the RBI
// reference rate of 23 Dec 2026 (92.906), rounded. Override with USD_INR.
const DefaultUSDToINR = 92.9

// Model ids.
const (
	ModelHaiku  = "claude-haiku-5-5"  // Anthropic default model
	ModelSonnet = "claude-sonnet-5-5" // escalation + LLM judge
)

// Price is USD per million tokens.
type Price struct {
	InputPerMTok       float64
	OutputPerMTok      float64
	CachedInputPerMTok float64 // cache reads
	CacheWritePerMTok  float64 // cache creation (Anthropic, 5-minute TTL)
}

// Pricing turns Usage into rupees. Models missing from the map cost 0; New
// logs a warning for them.
type Pricing struct {
	USDToINR float64
	Models   map[string]Price
}

// ListPricing returns the providers' paid list prices, before GST. The cost
// meter always uses them: a call made with a free-tier key is billed ₹0 by
// the provider, but the console and the eval report show what the same call
// costs in production.
//
// Read from the official pages on 24 Dec 2026:
//
//	Groq       https://console.groq.com/docs/models (cached input 50% off)
//	Gemini     https://ai.google.dev/gemini-api/docs/pricing (paid tier,
//	           Standard; output includes thinking tokens)
//	Anthropic  Haiku and Sonnet list prices; cache writes 1.25x input
//
// Prices change: update the map and the date together.
func ListPricing() Pricing {
	return Pricing{
		USDToINR: DefaultUSDToINR,
		Models: map[string]Price{
			"openai/gpt-oss-120b":   {InputPerMTok: 0.33, OutputPerMTok: 0.71, CachedInputPerMTok: 0.17},
			"gemini-3.1-flash-lite": {InputPerMTok: 0.25, OutputPerMTok: 1.50, CachedInputPerMTok: 0.025},
			"gemini-3.5-flash-lite": {InputPerMTok: 0.30, OutputPerMTok: 2.50, CachedInputPerMTok: 0.03},
			ModelHaiku:              {InputPerMTok: 0.10, OutputPerMTok: 0.50, CachedInputPerMTok: 0.01, CacheWritePerMTok: 0.125},
			ModelSonnet:             {InputPerMTok: 2.00, OutputPerMTok: 10.00, CachedInputPerMTok: 0.10, CacheWritePerMTok: 2.50},
		},
	}
}

// Has reports whether model has a price.
func (p Pricing) Has(model string) bool {
	_, ok := p.Models[model]
	return ok
}

// CostINR prices u for model.
func (p Pricing) CostINR(model string, u Usage) float64 {
	pr, ok := p.Models[model]
	if !ok {
		return 0
	}
	rate := p.USDToINR
	if rate <= 0 {
		rate = DefaultUSDToINR
	}
	usd := (float64(u.InputTokens)*pr.InputPerMTok +
		float64(u.CachedTokens)*pr.CachedInputPerMTok +
		float64(u.CacheWriteTokens)*pr.CacheWritePerMTok +
		float64(u.OutputTokens)*pr.OutputPerMTok) / 1e6
	return usd * rate
}

// ModelPrice is a configured model's list price in rupees per million
// tokens, before GST (Settings API, Metrics page).
type ModelPrice struct {
	Provider       string  `json:"provider"`
	Model          string  `json:"model"`
	InputINR       float64 `json:"input_inr"`
	CachedInputINR float64 `json:"cached_input_inr"`
	OutputINR      float64 `json:"output_inr"`
}

// ConfiguredPrices lists the price of every model in the failover chain that
// has one, in the order they are tried. Empty when the LLM is off.
func ConfiguredPrices(cfg config.Config) []ModelPrice {
	out := []ModelPrice{}
	if !cfg.LLMEnabled() {
		return out
	}
	p := pricingFor(cfg)
	for _, name := range cfg.LLMChain() {
		if len(cfg.KeysFor(name)) == 0 {
			continue
		}
		model := cfg.ModelFor(name)
		if model == "" {
			model = map[string]string{config.LLMProviderAnthropic: ModelHaiku, config.LLMProviderGemini: GeminiDefaultModel, config.LLMProviderGroq: GroqDefaultModel}[name]
		}
		if pr, ok := p.Models[model]; ok {
			out = append(out, ModelPrice{Provider: name, Model: model, InputINR: pr.InputPerMTok * p.USDToINR,
				CachedInputINR: pr.CachedInputPerMTok * p.USDToINR, OutputINR: pr.OutputPerMTok * p.USDToINR})
		}
	}
	return out
}

// pricingFor is ListPricing at the configured USD_INR rate.
func pricingFor(cfg config.Config) Pricing {
	p := ListPricing()
	if cfg.USDToINR > 0 {
		p.USDToINR = cfg.USDToINR
	}
	return p
}
